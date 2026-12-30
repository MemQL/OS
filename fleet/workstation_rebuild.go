package fleet

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

// A rebuild is prepared only from a paused device. Hide Resume until
// cancellation, claim, or the applicable deadline. The catalogue and the
// mutation both use this read, without ever starting a queue in discovery.
func workstationLocked(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id queue.Agent, now time.Time) (bool, error) {
	var started bool
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT install_started IS NOT NULL,proof FROM fleet_workstation
 WHERE account=$1 AND machine_id=$2 AND state='rebuilding' AND expires_at>$3`, id.Account, id.ID, now).Scan(&started, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if started {
		return true, nil
	}
	var proof ws.Proof
	if err := json.Unmarshal(raw, &proof); err != nil {
		return false, err
	}
	return now.Before(proof.Receipt.CreatedAt.Add(ws.FinalLife)), nil
}

type wsHealth struct {
	State      string     `json:"state"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
	CheckedAt  *time.Time `json:"checkedAt,omitempty"`
	LastGoodAt *time.Time `json:"lastGoodAt,omitempty"`
	Files      int64      `json:"files,omitempty"`
	Bytes      int64      `json:"bytes,omitempty"`
	Final      bool       `json:"final,omitempty"`
}

type wsAttempt struct {
	ws.Progress
	At time.Time
}

// Access to a paused machine's backup path is deliberately separate from
// permission to take work. Authenticate again under the account lock. A
// replacement in progress freezes its restore point until claim or cancel.
func (p *provider) backupSession(ctx context.Context, hash, id, machine string, generation int, epoch int64, change func(*session, *wsRow, bool) error) (any, error) {
	if p.db == nil || p.media == nil {
		return nil, denied
	}
	var a queue.Actor
	err := p.db.QueryRowContext(ctx, `SELECT account,person FROM fleet_workstation WHERE id=$1 AND machine_id=$2`, id, machine).Scan(&a.Account, &a.Person)
	if err != nil {
		return nil, denied
	}
	err = p.open(ctx, a, queue.Machines, func(s *session) error {
		r, err := s.ownWorkstation(ctx, a, id)
		if err != nil {
			return err
		}
		if r == nil || r.State != "paired" || r.MachineID != machine || generation != r.active || r.profile.Backup.Mode == "none" || r.epoch != epoch {
			return denied
		}
		var valid bool
		if s.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fleet_device WHERE account=$1 AND id=$2 AND digest=$3 AND generation=$4 AND revoked_at IS NULL)`, a.Account, machine, hash, epoch).Scan(&valid) != nil || !valid {
			return denied
		}
		m, ok := s.machine(a, queue.Agent{Account: a.Account, ID: machine})
		if !ok || !m.Mine {
			return denied
		}
		return change(s, r, s.q.Drained(a, m.Agent))
	})
	if err != nil {
		return nil, err
	}
	return done, nil
}

func (p *provider) backupProgress(ctx context.Context, hash string, body []byte) (any, error) {
	var event ws.Progress
	if !ws.Strict(body, &event) || !event.Valid() {
		return nil, denied
	}
	return p.backupSession(ctx, hash, event.ID, event.Machine, event.Generation, event.Epoch, func(s *session, r *wsRow, _ bool) error {
		prior := r.progress
		if r.receipt != nil && r.receipt.Receipt.Attempt == event.Attempt {
			return denied
		}
		if prior != nil && prior.Attempt == event.Attempt && prior.Epoch == r.epoch {
			if prior.State == event.State {
				return nil
			}
			if prior.State != "running" {
				return denied
			}
		} else if event.State != "running" {
			return denied
		}
		payload, _ := json.Marshal(wsAttempt{event, s.now})
		if _, err := s.tx.ExecContext(ctx, "UPDATE fleet_workstation SET progress=$2,install_started=NULL WHERE id=$1", r.ID, string(payload)); err != nil {
			return unavailable
		}
		return nil
	})
}

// Progress may block recovery, but it is never evidence. Only a verifier
// independent of the workstation can sign a successful result.
func (p *provider) backupReport(ctx context.Context, hash string, body []byte) (any, error) {
	var proof ws.Proof
	if p.media == nil || !ws.Strict(body, &proof) || !proof.Signed(p.media.verifier) {
		return nil, denied
	}
	rec := proof.Receipt
	return p.backupSession(ctx, hash, rec.Workstation, rec.Machine, rec.Generation, rec.Epoch, func(s *session, r *wsRow, drained bool) error {
		if rec.Target != ws.Destination(r.profile) || rec.CheckedAt.After(s.now) || rec.CheckedAt.IsZero() || rec.CreatedAt.After(rec.CheckedAt) || rec.Files < 0 || rec.Bytes < 0 || rec.Final && !drained {
			return denied
		}
		if prior := r.progress; prior != nil && prior.Epoch == r.epoch && (prior.State != "waiting" || rec.Attempt != prior.Attempt || rec.CheckedAt.Before(prior.At)) {
			return denied
		}
		if r.receipt != nil && !rec.CheckedAt.After(r.receipt.Receipt.CheckedAt) {
			return denied
		}
		// A failed check remains visible without lowering the coverage bar.
		if rec.Health(s.now, r.profile, r.baseline, r.scope) == "" {
			r.baseline = max(r.baseline, rec.Files)
			r.scope = rec.Scope
			r.lastGood = &rec.CheckedAt
		}
		data, _ := json.Marshal(proof)
		if _, err := s.tx.ExecContext(ctx, `UPDATE fleet_workstation SET proof=$2,baseline=$3,scope=$4,progress='',last_good=$5,install_started=NULL WHERE id=$1`, r.ID, string(data), r.baseline, r.scope, r.lastGood); err != nil {
			return unavailable
		}
		return nil
	})
}

// A reservation alone cannot authorize a wipe. Recheck actual evidence at
// preparation, download and replacement, even if a client saw "verified".
func (s *session) wsReadiness(a queue.Actor, r *wsRow, verifier ed25519.PublicKey) {
	s.checkRecovery(a, r, verifier, s.now)
}

func (s *session) checkRecovery(a queue.Actor, r *wsRow, verifier ed25519.PublicKey, at time.Time) {
	r.Blockers = []string{}
	r.Backup = wsHealth{State: "never", LastGoodAt: r.lastGood}
	if r.MachineID == "" {
		return
	}
	machine, ok := s.machine(a, queue.Agent{Account: a.Account, ID: r.MachineID})
	if !ok || !machine.Mine {
		r.Blockers = append(r.Blockers, "unavailable")
	} else if !machine.Paused {
		r.Blockers = append(r.Blockers, "pauseRequired")
	} else if !s.q.Drained(a, machine.Agent) {
		r.Blockers = append(r.Blockers, "activeWork")
	}
	if r.profile.Backup.Mode == "none" {
		r.Blockers = append(r.Blockers, "backupRequired")
		return
	}
	if len(verifier) != ed25519.PublicKeySize {
		r.Blockers = append(r.Blockers, "noVerifier")
	}
	if v := r.progress; v != nil && v.Epoch == r.epoch {
		r.Backup.State = v.State
		r.Backup.UpdatedAt = &v.At
		if !s.now.Before(v.At.Add(ws.RegularLife)) {
			r.Backup.State = "stale"
		}
		r.Blockers = append(r.Blockers, "backupRequired")
		return
	}
	if r.receipt == nil {
		r.Blockers = append(r.Blockers, "backupRequired")
		return
	}
	rec := r.receipt.Receipt
	if !r.receipt.Signed(verifier) || rec.Generation != r.active || rec.Machine != r.MachineID || rec.Workstation != r.ID || rec.Epoch != r.epoch {
		r.Backup.State = "stale"
		r.Blockers = append(r.Blockers, "stale")
		return
	}
	r.Backup = wsHealth{State: "verified", LastGoodAt: r.lastGood, CheckedAt: &rec.CheckedAt, Files: rec.Files, Bytes: rec.Bytes, Final: rec.Final}
	var reason string
	if rec.Final {
		reason = rec.Readiness(at, r.profile, r.baseline, r.scope)
	} else {
		reason = rec.Health(at, r.profile, r.baseline, r.scope)
	}
	if reason != "" {
		r.Backup.State = "failed"
		if reason == "stale" {
			r.Backup.State = "stale"
		}
		r.Blockers = append(r.Blockers, reason)
	} else if !rec.Final {
		r.Blockers = append(r.Blockers, "finalRequired")
	}
}

func (r *wsRow) recordedHandoff(now time.Time, media *workstationRelease) bool {
	return media != nil && r.release == media.sha && r.StartedAt != nil &&
		!r.StartedAt.Before(r.CreatedAt) && !r.StartedAt.After(now) && r.StartedAt.Before(r.ExpiresAt)
}

// Only the owner may reopen an interrupted enrollment after the handoff.
// Recheck its exact proof at that handoff, not as permission to wipe now.
// A later backup attempt clears the handoff, and any resume of the old
// computer invalidates the proof by changing its device epoch.
func (s *session) mayResumeEnrollment(a queue.Actor, r *wsRow, media *workstationRelease) bool {
	if r.MachineID == "" {
		// Cancelling an unpaired reservation is final. Only an expiry
		// following an actual handoff qualifies for approval alone.
		return r.State == "expired" && r.recordedHandoff(s.now, media)
	}
	if r.StartedAt == nil || r.Generation <= r.active || (r.State != "expired" && r.State != "paired") {
		return false
	}
	// Keep today's backup health visible on the original row.
	candidate := *r
	candidate.State = "rebuilding"
	return s.allowPairing(a, &candidate, media)
}

func (s *session) prepareRebuild(ctx context.Context, a queue.Actor, r *wsRow, request string, generation int, resume bool, media *workstationRelease) (wsResult, error) {
	if !validRequest(request) || generation <= 0 {
		return wsProblem("invalidRequest"), nil
	}
	var prior string
	var started int
	var wasResume bool
	err := s.tx.QueryRowContext(ctx, `SELECT workstation,generation,enrollment_only FROM fleet_ws_rebuild WHERE account=$1 AND person=$2 AND request_id=$3`, a.Account, a.Person, request).Scan(&prior, &started, &wasResume)
	if err == nil {
		same := !resume && !r.EnrollmentOnly && r.Generation == started+1 ||
			resume && r.Generation == started && r.resumeRequest == request
		windowOpen := r.State == "rebuilding" || resume && r.State == "pending" && r.MachineID == ""
		if prior == r.ID && generation == started && resume == wasResume && same && windowOpen {
			return wsChanged(r), nil
		}
		return wsProblem("requestConflict"), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return wsResult{}, unavailable
	}
	if r.Generation != generation || (!resume && r.MachineID == "") {
		return wsProblem("notPaired"), nil
	}
	if resume {
		if !s.mayResumeEnrollment(a, r, media) {
			return wsProblem("blocked"), nil
		}
		if r.MachineID == "" {
			if result, err := s.checkRenewal(ctx, a, r); err != nil || !result.OK {
				return result, err
			}
		}
	} else {
		if r.State != "paired" {
			return wsProblem("notPaired"), nil
		}
		s.wsReadiness(a, r, media.verifier)
		if len(r.Blockers) > 0 {
			v := wsProblem("blocked")
			v.Workstation = r
			return v, nil
		}
	}
	if _, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_ws_rebuild(account,person,request_id,workstation,generation,enrollment_only) VALUES($1,$2,$3,$4,$5,$6)`, a.Account, a.Person, request, r.ID, r.Generation, resume); err != nil {
		return wsResult{}, unavailable
	}
	until := s.now.Add(setupLife)
	if resume {
		// Keep the existing signed installation and generation. No new image
		// can be issued and the old one cannot start a second installation.
		state := "rebuilding"
		if r.MachineID == "" {
			state = "pending"
		}
		_, err = s.tx.ExecContext(ctx, `UPDATE fleet_workstation SET state=$4,expires_at=$2,resume_request=$3 WHERE id=$1`, r.ID, until, request, state)
	} else {
		_, err = s.tx.ExecContext(ctx, `UPDATE fleet_workstation SET generation=generation+1,state='rebuilding',expires_at=$2,release_sha=$3,install_started=NULL,resume_request='' WHERE id=$1`, r.ID, until, media.sha)
	}
	if err != nil {
		return wsResult{}, unavailable
	}
	updated, err := s.ownWorkstation(ctx, a, r.ID)
	if err != nil || updated == nil {
		return wsResult{}, unavailable
	}
	s.wsReadiness(a, updated, media.verifier)
	return wsChanged(updated), nil
}
