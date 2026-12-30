package fleet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

func workstationDigest(origin, proof string, asked time.Time, t ws.Target, window string) string {
	raw, _ := json.Marshal(struct {
		Origin, Proof string
		Asked         int64
		Target        ws.Target
	}{origin, proof, asked.UnixMicro(), t})
	if window != "" {
		// A cancelled or expired challenge cannot cross an enrollment window,
		// even if clocks on two different nodes disagree.
		return digest("fleet.workstation.continuation.1\n" + window + "\n" + string(raw))
	}
	return digest("fleet.workstation.1\n" + string(raw))
}

func stationKey(raw string) bool {
	return strings.HasPrefix(raw, "flm_") && joinSecret.MatchString(raw[4:])
}

// No account or person ever comes from the installer. This outer lookup is
// only a hint. The inner account transaction rechecks both and the generation.
func (p *provider) onTarget(ctx context.Context, t ws.Target, person string, pairing bool, fn func(*session, queue.Actor, *wsRow) error) error {
	if len(t.ID) != 24 || t.Memory < 1 || t.Memory > 1<<14 {
		return denied
	}
	var a queue.Actor
	if err := p.db.QueryRowContext(ctx, "SELECT account,person FROM fleet_workstation WHERE id=$1", t.ID).Scan(&a.Account, &a.Person); err != nil || person != "" && a.Person != person {
		return denied
	}
	return p.open(ctx, a, queue.Machines, func(s *session) error {
		r, err := s.ownWorkstation(ctx, a, t.ID)
		if err != nil {
			return err
		}
		if r == nil || p.media.bootstrap(r).Target(t.Memory) != t {
			return denied
		}
		if pairing && !s.allowPairing(a, r, p.media) || !pairing && !s.allowMedia(a, r, p.media) {
			return denied
		}
		return fn(s, a, r)
	})
}

func (p *provider) workstationHTTP(r *http.Request, path string, body []byte) (any, error) {
	if p.db == nil || p.media == nil {
		return nil, notHere
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if path == "workstation/backup" || path == "workstation/progress" || path == "workstation/context" {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(r.Header.Values("Authorization")) != 1 || !stationKey(key) {
			return nil, denied
		}
		if path == "workstation/progress" {
			return p.backupProgress(ctx, digest(key), body)
		}
		if path == "workstation/backup" {
			return p.backupReport(ctx, digest(key), body)
		}
		if !ws.Strict(body, &struct{}{}) {
			return nil, denied
		}
		return p.workstationContext(ctx, digest(key))
	}
	if r.Header.Get("Authorization") != "" {
		return nil, denied
	}
	limit := joinsPerMinute
	if path == "workstation/claim" {
		limit = claimsPerMinute
	}
	if good, err := p.attempt(ctx, "workstation "+path+" "+visitor(r), limit); err != nil || !good {
		return nil, orBusy(err)
	}
	if !p.canEnrollWorkstation(ctx) {
		return nil, notHere
	}
	switch path {
	case "workstation/continuation":
		// Only the installed client needs this after local slot expiry.
		// This cannot reopen a window, grant approval or refresh a disk.
		var t ws.Target
		if !ws.Strict(body, &t) {
			return nil, denied
		}
		err := p.onTarget(ctx, t, "", true, func(_ *session, _ queue.Actor, r *wsRow) error {
			if !r.EnrollmentOnly || (r.State != "rebuilding" && r.State != "pending") {
				return denied
			}
			return nil
		})
		return done, err
	case "workstation/begin":
		// This records a locally reported handoff to Ubuntu. It
		// cannot start a disk operation or grant a machine credential.
		var t ws.Target
		if !ws.Strict(body, &t) {
			return nil, denied
		}
		err := p.onTarget(ctx, t, "", false, func(s *session, _ queue.Actor, r *wsRow) error {
			if r.State != "rebuilding" && r.State != "pending" {
				return denied
			}
			if r.StartedAt != nil {
				return nil
			}
			if _, err := s.tx.ExecContext(ctx, "UPDATE fleet_workstation SET install_started=$2 WHERE id=$1", r.ID, s.now); err != nil {
				return unavailable
			}
			return nil
		})
		return done, err
	case "workstation/check":
		var t ws.Target
		if !ws.Strict(body, &t) {
			return nil, denied
		}
		var result ws.Preview
		err := p.onTarget(ctx, t, "", false, func(_ *session, _ queue.Actor, row *wsRow) error {
			result = ws.Preview{Hostname: row.Hostname, Rebuild: row.State == "rebuilding", Storage: row.profile.Storage.Mode, Backup: row.profile.Backup, Tools: row.profile.Tools}
			return nil
		})
		return result, err
	case "workstation/request":
		var req ws.Ask
		if !ws.Strict(body, &req) || !joinProof.MatchString(req.Proof) {
			return nil, denied
		}
		return p.askWorkstation(ctx, req)
	case "workstation/claim":
		var claim ws.Claim
		if !ws.Strict(body, &claim) || !stationKey(claim.Key) || !joinRequest.MatchString(claim.Request) || claim.Asked.IsZero() {
			return nil, denied
		}
		return p.claimWorkstation(ctx, claim)
	default:
		return nil, denied
	}
}

func (p *provider) askWorkstation(ctx context.Context, req ws.Ask) (any, error) {
	what := "Add"
	var window string
	err := p.onTarget(ctx, req.Target, "", true, func(_ *session, _ queue.Actor, row *wsRow) error {
		window = row.resumeRequest
		if row.State == "rebuilding" {
			what = "Replace"
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, unavailable
	}
	number, now := fmt.Sprintf("%06d", n), stored(p.now())
	question, err := p.approvals.AskAnyone(ctx, app.ApprovalAsk{
		Says:    what + " " + req.Target.Hostname + " in Fleet",
		Details: []string{fmt.Sprintf("Ubuntu, x64, %d GB of memory", req.Target.Memory), "Only approve the number shown on the workstation you are setting up."},
		Digest:  workstationDigest(p.media.origin, req.Proof, now, req.Target, window), Subject: "fleet.fleetWorkstationReserve", Number: number,
	})
	if err != nil {
		return nil, unavailable
	}
	return ws.Challenge{Request: question.ID, URL: question.URL, Number: number, Asked: now, Expires: question.Expires.UTC()}, nil
}

func (p *provider) claimWorkstation(ctx context.Context, c ws.Claim) (any, error) {
	var window string
	err := p.onTarget(ctx, c.Target, "", true, func(_ *session, _ queue.Actor, r *wsRow) error {
		if r.EnrollmentOnly && c.Asked.Before(r.ExpiresAt.Add(-setupLife)) {
			return denied
		}
		window = r.resumeRequest
		return nil
	})
	if err != nil {
		return nil, err
	}
	state, by, err := p.approvals.TakeAnyone(ctx, c.Request, workstationDigest(p.media.origin, digest(c.Key), c.Asked, c.Target, window))
	if err != nil {
		return nil, unavailable
	}
	if state != app.ApprovalApproved {
		return ws.Added{State: string(state)}, nil
	}
	person := memql.BareShortId(by)
	if person == "" {
		return nil, denied
	}
	var result ws.Added
	err = p.onTarget(ctx, c.Target, person, true, func(s *session, a queue.Actor, r *wsRow) error {
		if r.resumeRequest != window || c.Asked.Before(r.CreatedAt) || c.Asked.After(s.now) {
			return denied
		}
		id, err := s.activateWorkstation(ctx, a, r, c.Target.Memory, digest(c.Key))
		if err != nil {
			return err
		}
		result = ws.Added{State: joinAdded, ID: id, Hostname: r.Hostname}
		return nil
	})
	return result, err
}

func (s *session) activateWorkstation(ctx context.Context, a queue.Actor, r *wsRow, memory int, hash string) (string, error) {
	id := queue.Agent{Account: a.Account, ID: r.MachineID}
	h, _ := json.Marshal(device{hardware{Chip: "Intel or AMD processor", Memory: memory, System: "Linux", Version: "1"}, s.now})
	switch r.State {
	case "pending":
		id.ID = token(18)
		if r.MachineID != "" || !s.q.PairNamed(a, id, r.Hostname) {
			return "", denied
		}
		if _, err := s.tx.ExecContext(ctx, `INSERT INTO fleet_device(account,id,digest,hardware) VALUES($1,$2,$3,$4)`, a.Account, id.ID, hash, string(h)); err != nil {
			return "", unavailable
		}
	case "rebuilding":
		// The old machine was paused and the epoch was proved under this lock.
		// It only loses its credential in the same commit as the new one.
		if !s.q.Pause(a, id, false) {
			return "", denied
		}
		changed, err := s.tx.ExecContext(ctx, `UPDATE fleet_device SET digest=$3,hardware=$4,generation=generation+1
 WHERE account=$1 AND id=$2 AND digest<>$3 AND generation=$5 AND revoked_at IS NULL`, a.Account, id.ID, hash, string(h), r.epoch)
		if err != nil {
			return "", unavailable
		}
		if n, _ := changed.RowsAffected(); n != 1 {
			return "", denied
		}
	default:
		return "", denied
	}
	var recoverFrom string
	if r.State == "rebuilding" {
		if r.receipt == nil {
			return "", denied
		}
		rec := r.receipt.Receipt
		raw, err := json.Marshal(ws.RecoveryPoint{Snapshot: rec.Snapshot, Scope: rec.Scope, Generation: rec.Generation})
		if err != nil {
			return "", unavailable
		}
		recoverFrom = string(raw)
	}
	if _, err := s.tx.ExecContext(ctx, `UPDATE fleet_workstation SET state='paired',machine_id=$2,active_generation=generation,proof='',progress='',last_good=NULL,install_started=NULL,resume_request='',restore_from=$3 WHERE id=$1`, r.ID, id.ID, recoverFrom); err != nil {
		return "", unavailable
	}
	if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_ws_download WHERE workstation=$1", r.ID); err != nil {
		return "", unavailable
	}
	s.notify = true
	return id.ID, nil
}

func (p *provider) workstationContext(ctx context.Context, hash string) (any, error) {
	var a queue.Actor
	var id string
	if err := p.db.QueryRowContext(ctx, `SELECT w.account,w.person,w.id FROM fleet_workstation w
 JOIN fleet_device d ON d.account=w.account AND d.id=w.machine_id WHERE d.digest=$1 AND d.revoked_at IS NULL`, hash).Scan(&a.Account, &a.Person, &id); err != nil {
		return nil, denied
	}
	var result ws.Device
	err := p.open(ctx, a, queue.Machines, func(s *session) error {
		r, err := s.ownWorkstation(ctx, a, id)
		if err != nil {
			return err
		}
		if r == nil || r.epoch < 0 {
			return denied
		}
		var valid bool
		if s.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fleet_device WHERE account=$1 AND id=$2 AND digest=$3)`, a.Account, r.MachineID, hash).Scan(&valid) != nil || !valid {
			return denied
		}
		m, ok := s.machine(a, queue.Agent{Account: a.Account, ID: r.MachineID})
		if !ok || !m.Mine {
			return denied
		}
		result = ws.Device{ID: id, Machine: r.MachineID, Hostname: r.Hostname, Generation: r.active, Epoch: r.epoch, Profile: r.profile, Paused: m.Paused}
		var recovered string
		if err := s.tx.QueryRowContext(ctx, "SELECT restore_from FROM fleet_workstation WHERE id=$1", r.ID).Scan(&recovered); err != nil {
			return unavailable
		}
		if recovered != "" && json.Unmarshal([]byte(recovered), &result.Restore) != nil {
			return unavailable
		}
		return nil
	})
	return result, err
}
