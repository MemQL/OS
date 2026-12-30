package fleet

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

// A reservation belongs to one member in one account. Only the counter and
// the uniqueness constraint on hostnames span accounts in this installation.
const (
	setupLife   = 24 * time.Hour
	maxPending  = 32
	maxProfiles = 32
)

type wsPlatform struct {
	Platform  string `json:"platform"`
	Arch      string `json:"arch"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type wsRow struct {
	ID                       string     `json:"id"`
	Hostname                 string     `json:"hostname"`
	Platform                 string     `json:"platform"`
	Arch                     string     `json:"arch"`
	ProfileID                string     `json:"profileId"`
	Revision                 int        `json:"revision"`
	Network                  ws.Network `json:"network"`
	BackupMode               string     `json:"backupMode"`
	CanResumeEnrollment      bool       `json:"canResumeEnrollment,omitempty"`
	EnrollmentOnly           bool       `json:"enrollmentOnly,omitempty"`
	resumeRequest            string
	Generation               int        `json:"generation"`
	State                    string     `json:"state"`
	CreatedAt                time.Time  `json:"createdAt"`
	ExpiresAt                time.Time  `json:"expiresAt"`
	InstallBy                *time.Time `json:"installBy,omitempty"`
	StartedAt                *time.Time `json:"startedAt,omitempty"`
	MachineID                string     `json:"machineId,omitempty"`
	Blockers                 []string   `json:"blockers"`
	Backup                   wsHealth   `json:"backup"`
	active                   int
	baseline, epoch          int64
	scope                    string
	receipt                  *ws.Proof
	progress                 *wsAttempt
	lastGood                 *time.Time
	account, person, release string
	profile                  ws.Profile
}

type wsResult struct {
	OK           bool         `json:"ok"`
	Code         string       `json:"code,omitempty"`
	Version      int          `json:"version,omitempty"`
	Platforms    []wsPlatform `json:"platforms,omitempty"`
	Profiles     []ws.Profile `json:"profiles,omitempty"`
	Workstations []wsRow      `json:"workstations"`
	Workstation  *wsRow       `json:"workstation,omitempty"`
	Profile      *ws.Profile  `json:"profile,omitempty"`
	Download     *wsDownload  `json:"download,omitempty"`
}

// List fields belong only to reads. Each action always returns the same
// named fields, including nulls, for transports that project the answer.
func (v wsResult) MarshalJSON() ([]byte, error) {
	if v.Version != 0 {
		return json.Marshal(map[string]any{"ok": v.OK, "version": v.Version, "platforms": v.Platforms, "profiles": v.Profiles, "workstations": v.Workstations})
	}
	return json.Marshal(map[string]any{"ok": v.OK, "code": v.Code, "workstation": v.Workstation, "download": v.Download, "profile": v.Profile})
}
func wsProblem(code string) wsResult { return wsResult{Code: code, Workstations: []wsRow{}} }
func wsChanged(r *wsRow) wsResult    { return wsResult{OK: true, Workstation: r, Workstations: []wsRow{}} }

func wsOverview(enabled bool) wsResult {
	r := wsResult{Version: 1, OK: true, Profiles: []ws.Profile{ws.Default()}, Workstations: []wsRow{},
		Platforms: []wsPlatform{{"linux", "x64", enabled, ""}, {"linux", "arm64", false, "Planned for a later release."}, {"windows", "x64", false, "Planned for a later release."}, {"windows", "arm64", false, "Planned for a later release."}, {"macos", "arm64", false, "Planned for a later release."}, {"macos", "x64", false, "Planned for a later release."}}}
	if !enabled {
		r.Platforms[0].Reason = "A release is not configured."
	}
	return r
}

func wsInt(value any) int {
	switch n := value.(type) {
	case int:
		return n
	case int64:
		if n >= 0 && n <= 1_000_000 {
			return int(n)
		}
	case float64:
		if n >= 0 && n <= 1_000_000 && float64(int(n)) == n {
			return int(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return wsInt(i)
		}
	}
	return -1
}
func validRequest(v string) bool {
	id, err := uuid.Parse(v)
	return err == nil && id != uuid.Nil && id.String() == v
}

func (p *provider) canEnrollWorkstation(ctx context.Context) bool {
	if appEnded() || p.media == nil || p.approvals == nil {
		return false
	}
	if p.approvalReady != nil {
		return p.approvalReady(ctx)
	}
	return p.noPage != nil && !p.noPage(ctx)
}

func (p *provider) workstation(ctx context.Context, a queue.Actor, name string, args map[string]any) (wsResult, error) {
	var result wsResult
	area := queue.Machines
	if name == "workstationProfile" {
		area = queue.Manage
	}
	ready := p.canEnrollWorkstation(ctx)
	err := p.open(ctx, a, area, func(s *session) error {
		if p.media == nil {
			result = wsProblem("unavailable")
			if name == "workstations" {
				result = wsOverview(false)
			}
			return nil
		}
		var err error
		if !ready && name != "workstations" && name != "workstationCancel" && name != "workstationProfile" {
			result = wsProblem("unavailable")
			return nil
		}
		switch name {
		case "workstations":
			result, err = s.listWorkstations(ctx, a, p.media, ready)
			if err == nil && !ready {
				result.Platforms[0].Available = false
				result.Platforms[0].Reason = "Device approval is unavailable."
			}
		case "workstationProfile":
			result, err = s.saveProfile(ctx, args)
		case "workstationReserve":
			result, err = s.reserveWorkstation(ctx, a, args, p.media.sha)
		case "workstationCancel", "workstationDownload", "workstationRebuild":
			r, e := s.ownWorkstation(ctx, a, text(args, "id"))
			if e != nil {
				return e
			}
			if r == nil || name != "workstationRebuild" && r.Generation != wsInt(args["generation"]) {
				result = wsProblem("notFound")
				return nil
			}
			switch name {
			case "workstationCancel":
				result, err = s.cancelWorkstation(ctx, r)
			case "workstationDownload":
				// Renewal is an authenticated mutation with an exact generation,
				// never an effect of reading the list or requesting file bytes.
				if r.State == "expired" && r.MachineID == "" {
					result, err = s.renewWorkstation(ctx, a, r, p.media.sha)
				} else if (r.State == "pending" || r.State == "rebuilding") && r.release != p.media.sha {
					result = wsProblem("releaseChanged")
				} else if !s.allowMedia(a, r, p.media) {
					result = wsProblem("notPending")
				} else {
					result = wsChanged(r)
				}
			case "workstationRebuild":
				resume, valid := args["resumeEnrollment"].(bool)
				if _, present := args["resumeEnrollment"]; present && !valid {
					result = wsProblem("invalidRequest")
					return nil
				}
				result, err = s.prepareRebuild(ctx, a, r, text(args, "requestId"), wsInt(args["generation"]), resume, p.media)
			}
		default:
			return denied
		}
		return err
	})
	if err == nil && result.OK && name == "workstationDownload" {
		// Hash the image outside the account transaction. Recheck the reservation
		// before issuing the download and again when servicing each range.
		return p.prepareDownload(ctx, a, result.Workstation)
	}
	return result, err
}

func (s *session) profiles(ctx context.Context) ([]ws.Profile, error) {
	out := []ws.Profile{ws.Default()}
	rows, err := s.tx.QueryContext(ctx, "SELECT payload FROM fleet_ws_profile WHERE account=$1 ORDER BY id", s.account)
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			return nil, unavailable
		}
		p, ok := ws.ParseProfile(raw)
		if !ok {
			return nil, unavailable
		}
		if p.ID == out[0].ID {
			out[0] = p
		} else {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *session) saveProfile(ctx context.Context, args map[string]any) (wsResult, error) {
	raw, err := json.Marshal(args["profile"])
	if input, ok := args["profile"].(string); ok {
		raw = []byte(input)
	}
	rev := wsInt(args["revision"])
	p, ok := ws.ParseProfile(raw)
	if err != nil || !ok || rev < 0 || rev >= 1_000_000 || (p.Revision != 0 && p.Revision != rev) {
		return wsProblem("invalidProfile"), nil
	}
	ps, err := s.profiles(ctx)
	if err != nil {
		return wsResult{}, err
	}
	at := slices.IndexFunc(ps, func(c ws.Profile) bool { return c.ID == p.ID })
	if at < 0 && len(ps) >= maxProfiles {
		return wsProblem("profileLimit"), nil
	}
	if at < 0 && rev != 0 || at >= 0 && ps[at].Revision != rev {
		return wsProblem("staleProfile"), nil
	}
	p.Revision = rev + 1
	data, _ := json.Marshal(p)
	_, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_ws_profile(account,id,revision,payload) VALUES($1,$2,$3,$4)
 ON CONFLICT(account,id) DO UPDATE SET revision=excluded.revision,payload=excluded.payload`, s.account, p.ID, p.Revision, string(data))
	if err != nil {
		return wsResult{}, unavailable
	}
	return wsResult{OK: true, Profile: &p, Workstations: []wsRow{}}, nil
}

const wsSelect = `SELECT id,account,person,hostname,platform,arch,profile,generation,state,created_at,expires_at,COALESCE(machine_id,''),release_sha,active_generation,proof,baseline,scope,progress,last_good,install_started,resume_request,
 COALESCE((SELECT generation FROM fleet_device d WHERE d.id=fleet_workstation.machine_id AND d.account=fleet_workstation.account AND d.digest IS NOT NULL),-1)
 FROM fleet_workstation `

func (s *session) readWorkstation(row interface{ Scan(...any) error }) (*wsRow, error) {
	r := &wsRow{Blockers: []string{}, Backup: wsHealth{State: "never"}}
	var proof, progress []byte
	var raw []byte
	err := row.Scan(&r.ID, &r.account, &r.person, &r.Hostname, &r.Platform, &r.Arch, &raw, &r.Generation, &r.State, &r.CreatedAt, &r.ExpiresAt, &r.MachineID, &r.release, &r.active, &proof, &r.baseline, &r.scope, &progress, &r.lastGood, &r.StartedAt, &r.resumeRequest, &r.epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailable
	}
	if len(proof) > 0 && json.Unmarshal(proof, &r.receipt) != nil {
		return nil, unavailable
	}
	if len(progress) > 0 && (json.Unmarshal(progress, &r.progress) != nil || r.progress == nil || !r.progress.Valid()) {
		return nil, unavailable
	}
	p, ok := ws.ParseProfile(raw)
	if !ok || r.account != s.account {
		return nil, unavailable
	}
	r.profile, r.ProfileID, r.Revision = p, p.ID, p.Revision
	r.Network, r.BackupMode = p.Network, p.Backup.Mode
	r.EnrollmentOnly = r.resumeRequest != ""
	r.CreatedAt, r.ExpiresAt = r.CreatedAt.UTC(), r.ExpiresAt.UTC()
	if r.State == "rebuilding" && r.receipt != nil {
		until := r.receipt.Receipt.CreatedAt.Add(ws.FinalLife)
		r.InstallBy = &until
		if r.StartedAt == nil && !s.now.Before(until) {
			r.State = "expired"
		}
	}
	if (r.State == "pending" || r.State == "rebuilding") && !s.now.Before(r.ExpiresAt) {
		r.State = "expired"
	}
	return r, nil
}
func (s *session) ownWorkstation(ctx context.Context, a queue.Actor, id string) (*wsRow, error) {
	return s.readWorkstation(s.tx.QueryRowContext(ctx, wsSelect+"WHERE account=$1 AND person=$2 AND id=$3", a.Account, a.Person, id))
}
func (s *session) listWorkstations(ctx context.Context, a queue.Actor, media *workstationRelease, ready bool) (wsResult, error) {
	view := wsOverview(true)
	var err error
	if view.Profiles, err = s.profiles(ctx); err != nil {
		return wsResult{}, err
	}
	rows, err := s.tx.QueryContext(ctx, wsSelect+`WHERE account=$1 AND person=$2
 ORDER BY (state IN ('pending','rebuilding') AND expires_at>$3) DESC,created_at DESC,id LIMIT 200`, s.account, a.Person, s.now)
	if err != nil {
		return wsResult{}, unavailable
	}
	defer rows.Close()
	for rows.Next() {
		r, err := s.readWorkstation(rows)
		if err != nil {
			return wsResult{}, err
		}
		s.wsReadiness(a, r, media.verifier)
		r.CanResumeEnrollment = ready && s.mayResumeEnrollment(a, r, media) &&
			(r.MachineID != "" || r.currentProfile(view.Profiles))
		view.Workstations = append(view.Workstations, *r)
	}
	return view, rows.Err()
}

func (s *session) reserveWorkstation(ctx context.Context, a queue.Actor, args map[string]any, release string) (wsResult, error) {
	req, platform, arch, id, rev := text(args, "requestId"), text(args, "platform"), text(args, "arch"), text(args, "profileId"), wsInt(args["revision"])
	if !validRequest(req) || rev <= 0 {
		return wsProblem("invalidRequest"), nil
	}
	r, err := s.readWorkstation(s.tx.QueryRowContext(ctx, wsSelect+"WHERE account=$1 AND person=$2 AND request_id=$3", s.account, a.Person, req))
	if err != nil {
		return wsResult{}, err
	}
	if r != nil {
		if platform != r.Platform || arch != r.Arch || id != r.ProfileID || rev != r.Revision {
			return wsProblem("requestConflict"), nil
		}
		return wsChanged(r), nil
	}
	if platform != "linux" || arch != "x64" {
		return wsProblem("unsupported"), nil
	}
	ps, err := s.profiles(ctx)
	if err != nil {
		return wsResult{}, err
	}
	idx := slices.IndexFunc(ps, func(p ws.Profile) bool { return p.ID == id && p.Revision == rev })
	if idx < 0 {
		return wsProblem("staleProfile"), nil
	}
	if !ps[idx].Supports(platform) {
		return wsProblem("incompatibleProfile"), nil
	}
	if full, err := s.pendingLimit(ctx, a); err != nil {
		return wsResult{}, err
	} else if full {
		return wsProblem("pendingLimit"), nil
	}
	host, err := s.allocateHostname(ctx, platform, arch)
	if err != nil {
		return wsResult{}, err
	}
	if host == "" {
		return wsProblem("exhausted"), nil
	}
	data, _ := json.Marshal(ps[idx])
	wid := token(18)
	_, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_workstation(id,account,person,request_id,hostname,platform,arch,profile,state,created_at,expires_at,release_sha)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,'pending',$9,$10,$11)`, wid, s.account, a.Person, req, host, platform, arch, string(data), s.now, s.now.Add(setupLife), release)
	if err != nil {
		return wsResult{}, unavailable
	}
	r, err = s.ownWorkstation(ctx, a, wid)
	if err != nil || r == nil {
		return wsResult{}, unavailable
	}
	return wsChanged(r), nil
}

func (s *session) pendingLimit(ctx context.Context, a queue.Actor) (bool, error) {
	var count int
	if err := s.tx.QueryRowContext(ctx, `SELECT count(*) FROM fleet_workstation WHERE account=$1 AND person=$2 AND state IN ('pending','rebuilding') AND expires_at>$3`, s.account, a.Person, s.now).Scan(&count); err != nil {
		return false, unavailable
	}
	return count >= maxPending, nil
}

func (r *wsRow) currentProfile(ps []ws.Profile) bool {
	return slices.ContainsFunc(ps, func(p ws.Profile) bool { return p.ID == r.ProfileID && p.Revision == r.Revision })
}

// A fresh download and a first approval extension both occupy a pending
// slot and require a profile the organization still offers.
func (s *session) checkRenewal(ctx context.Context, a queue.Actor, r *wsRow) (wsResult, error) {
	if full, err := s.pendingLimit(ctx, a); err != nil {
		return wsResult{}, err
	} else if full {
		return wsProblem("pendingLimit"), nil
	}
	ps, err := s.profiles(ctx)
	if err != nil {
		return wsResult{}, err
	}
	if !r.currentProfile(ps) {
		return wsProblem("staleProfile"), nil
	}
	return wsResult{OK: true}, nil
}

func (s *session) renewWorkstation(ctx context.Context, a queue.Actor, r *wsRow, release string) (wsResult, error) {
	if result, err := s.checkRenewal(ctx, a, r); err != nil || !result.OK {
		return result, err
	}
	if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_ws_download WHERE workstation=$1", r.ID); err != nil {
		return wsResult{}, unavailable
	}
	if _, err := s.tx.ExecContext(ctx, `UPDATE fleet_workstation SET generation=generation+1,release_sha=$2,expires_at=$3,install_started=NULL,resume_request=''
 WHERE id=$1 AND state='pending' AND machine_id IS NULL`, r.ID, release, s.now.Add(setupLife)); err != nil {
		return wsResult{}, unavailable
	}
	row, err := s.ownWorkstation(ctx, a, r.ID)
	if err != nil || row == nil || row.State != "pending" || row.Generation != r.Generation+1 {
		return wsResult{}, unavailable
	}
	return wsChanged(row), nil
}

func (s *session) allocateHostname(ctx context.Context, platform, arch string) (string, error) {
	var n int64
	// Rows in other accounts can be concurrently reserved under their own
	// locks. Serialize only this allocation, after validation and deduplication.
	err := s.tx.QueryRowContext(ctx, `INSERT INTO fleet_ws_counter(ordinal) VALUES(0)
 ON CONFLICT(singleton) DO UPDATE SET ordinal=fleet_ws_counter.ordinal RETURNING ordinal`).Scan(&n)
	if err != nil {
		return "", unavailable
	}
	rows, err := s.tx.QueryContext(ctx, `SELECT lower(payload::jsonb->>'name') FROM fleet_machine
 WHERE lower(payload::jsonb->>'name') LIKE $1`, ws.Hostname(platform, arch, 1)[:len(ws.Hostname(platform, arch, 1))-3]+"%")
	if err != nil {
		return "", unavailable
	}
	defer rows.Close()
	occupied := map[string]bool{}
	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			return "", unavailable
		}
		occupied[label] = true
	}
	if rows.Err() != nil {
		return "", unavailable
	}
	for n < ws.MaxOrdinal {
		n++
		name := ws.Hostname(platform, arch, n)
		if occupied[name] {
			continue
		}
		if _, err = s.tx.ExecContext(ctx, "UPDATE fleet_ws_counter SET ordinal=$1 WHERE singleton", n); err != nil {
			return "", unavailable
		}
		return name, nil
	}
	return "", nil
}

func (s *session) allowMedia(a queue.Actor, r *wsRow, media *workstationRelease) bool {
	if media == nil || r.EnrollmentOnly {
		return false
	}
	if r.State == "rebuilding" {
		s.wsReadiness(a, r, media.verifier)
		if len(r.Blockers) > 0 {
			return false
		}
	}
	return (r.State == "pending" || r.State == "rebuilding") && r.release == media.sha
}

// A slow install can finish after the short start window. Validate freshness
// at the recorded handoff and recheck the current epoch, signature, pause,
// generation, drain and immutable release before an approval or a claim.
func (s *session) allowPairing(a queue.Actor, r *wsRow, media *workstationRelease) bool {
	if r.State == "pending" && r.EnrollmentOnly {
		return r.MachineID == "" && r.recordedHandoff(s.now, media)
	}
	if r.State != "rebuilding" {
		return s.allowMedia(a, r, media)
	}
	if media == nil || r.release != media.sha || r.StartedAt == nil || r.StartedAt.After(s.now) {
		return false
	}
	s.checkRecovery(a, r, media.verifier, *r.StartedAt)
	return len(r.Blockers) == 0
}

func (s *session) cancelWorkstation(ctx context.Context, r *wsRow) (wsResult, error) {
	if r.State == "cancelled" {
		return wsChanged(r), nil
	}
	if r.State == "paired" {
		return wsProblem("notPending"), nil
	}
	// Remember a real handoff for a possible approval-only recovery.
	// The cancelled generation cannot be used until its owner reopens it.
	r.InstallBy = nil
	r.resumeRequest = ""
	r.EnrollmentOnly = false
	r.State = "cancelled"
	if r.MachineID != "" {
		r.State = "paired"
	}
	if _, err := s.tx.ExecContext(ctx, "UPDATE fleet_workstation SET state=$2,resume_request='' WHERE id=$1", r.ID, r.State); err != nil {
		return wsResult{}, unavailable
	}
	if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_ws_download WHERE workstation=$1", r.ID); err != nil {
		return wsResult{}, unavailable
	}
	return wsChanged(r), nil
}
