//go:build live

package fleet

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

func TestWorkstationRebuildLive(t *testing.T) {
	p, other, now := newWorkstationTest(t)
	a := queue.Actor{Person: "owner", Account: "one"}
	profile := ws.Default()
	profile.Backup = ws.Backup{Mode: "restic", Required: true}
	profile.Storage = ws.Storage{Mode: "local"}
	if !wsCall(t, p, a, "workstationProfile", map[string]any{"profile": profile, "revision": 1}).OK {
		t.Fatal("save")
	}
	req := newReservation(1)
	req["revision"] = 2
	row := wsCall(t, p, a, "workstationReserve", req).Workstation
	var id, key string
	err := p.open(t.Context(), a, queue.Machines, func(s *session) error {
		var err error
		id, key, err = s.add(t.Context(), a.Person, row.Hostname, hardware{Chip: "x64", Memory: 8, System: "Linux", Version: "1"})
		if err != nil {
			return err
		}
		_, err = s.tx.ExecContext(t.Context(), "UPDATE fleet_workstation SET state='paired',machine_id=$1 WHERE id=$2", id, row.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuild := map[string]any{"id": row.ID, "generation": 1, "requestId": newReservation(2)["requestId"]}
	refuse := func() {
		t.Helper()
		if wsCall(t, p, a, "workstationRebuild", rebuild).OK {
			t.Fatal("unsafe rebuild")
		}
	}
	refuse()
	if _, err := p.transact(t.Context(), a, queue.Machines, "pause", map[string]any{"id": id, "paused": true}); err != nil {
		t.Fatal(err)
	}
	refuse()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	p.media.verifier = pub
	var oldDevice ws.Device
	wsPost(t, p, "workstation/context", key, struct{}{}, 200, &oldDevice)
	if !oldDevice.Paused || oldDevice.Restore != nil || oldDevice.Epoch != 1 {
		t.Fatal("no pause boundary")
	}
	receipt := ws.Receipt{Workstation: row.ID, Machine: id, Generation: 1, Epoch: 1, Target: ws.Destination(profile), Scope: ws.BackupScope([]string{"projects"}), Snapshot: strings.Repeat("b", 64), Files: 1500, ExpectedFiles: 1500, Bytes: 8000, Restored: strings.Repeat("c", 64), CreatedAt: now.Add(-time.Minute), CheckedAt: *now, Integrity: true, Complete: true, Separate: true, Recovery: true, Final: true}
	send := func(r ws.Receipt, hash string, ok bool) {
		t.Helper()
		proof, _ := ws.Attest(r, priv)
		b, _ := json.Marshal(proof)
		_, err := p.backupReport(t.Context(), hash, b)
		if (err == nil) != ok {
			t.Fatalf("evidence %v want success %t", err, ok)
		}
	}
	progress := ws.Progress{ID: row.ID, Machine: id, Generation: 1, Epoch: oldDevice.Epoch, Attempt: strings.Repeat("d", 32), State: "running"}
	observe := func(want string) {
		t.Helper()
		got := wsCall(t, p, a, "workstations", nil).Workstations[0]
		if got.Backup.State != want || len(got.Blockers) == 0 {
			t.Fatalf("backup state %+v %v", got.Backup, got.Blockers)
		}
	}
	post := func(v ws.Progress, status int) {
		t.Helper()
		wsPost(t, p, "workstation/progress", key, v, status, nil)
	}
	bad := progress
	bad.State = "verified"
	post(bad, 401)
	bad = progress
	bad.Epoch = 0
	post(bad, 401)
	bad = progress
	bad.ID = ""
	post(bad, 401)
	bad = progress
	bad.Attempt = ""
	post(bad, 401)
	bad = progress
	bad.State = "waiting"
	post(bad, 401)
	wsPost(t, p, "workstation/progress", "flm_"+token(32), progress, 401, nil)
	post(progress, 200)
	post(progress, 200)
	observe("running")
	early := receipt
	early.Attempt = progress.Attempt
	send(early, digest(key), false)
	progress.State = "failed"
	post(progress, 200)
	observe("failed")
	send(early, digest(key), false)
	refuse()
	progress.Attempt = strings.Repeat("e", 32)
	progress.State = "running"
	post(progress, 200)
	bad.State = "failed"
	post(bad, 401)
	progress.State = "waiting"
	post(progress, 200)
	post(progress, 200)
	observe("waiting")
	refuse()
	send(receipt, digest(key), false)
	receipt.Attempt = progress.Attempt
	send(receipt, digest("wrong"), false)
	wrong := receipt
	wrong.Generation = 2
	send(wrong, digest(key), false)
	wrong = receipt
	wrong.Epoch = 0
	send(wrong, digest(key), false)
	wrong = receipt
	wrong.Complete = false
	send(wrong, digest(key), true)
	observe("failed")
	refuse()
	*now = now.Add(time.Second)
	receipt.CheckedAt = *now
	send(receipt, digest(key), true)
	send(wrong, digest(key), false)
	result := wsCall(t, p, a, "workstationRebuild", rebuild)
	if !result.OK || result.Workstation.ID != row.ID || result.Workstation.MachineID != id || result.Workstation.Generation != 2 || result.Workstation.Hostname != row.Hostname {
		t.Fatalf("prepare %+v", result)
	}
	progress.State = "running"
	progress.Attempt = strings.Repeat("a", 32)
	post(progress, 401)
	retry := wsCall(t, other, a, "workstationRebuild", rebuild)
	if !retry.OK || retry.Workstation.Generation != 2 {
		t.Fatal("retry")
	}
	if wsCall(t, p, a, "workstationDownload", map[string]any{"id": row.ID, "generation": 1}).OK {
		t.Fatal("old media")
	}
	if result.Workstation.InstallBy == nil || !result.Workstation.InstallBy.Equal(receipt.CreatedAt.Add(ws.FinalLife)) ||
		!result.Workstation.ExpiresAt.After(now.Add(time.Hour)) {
		t.Fatal("installer and enrollment deadlines must be distinct")
	}
	// Missing the safety window without ever handing control to Ubuntu
	// cannot be cured by asking to enroll directly.
	missed := p.media.bootstrap(result.Workstation).Target(8)
	*now = now.Add(35 * time.Minute)
	wsPost(t, p, "workstation/begin", "", missed, 401, nil)
	wsPost(t, p, "workstation/request", "", ws.Ask{Target: missed, Proof: digest("flm_" + token(32))}, 401, nil)
	if !wsCall(t, p, a, "workstationCancel", map[string]any{"id": row.ID, "generation": 2}).OK {
		t.Fatal("cancel")
	}
	var good bool
	if err := p.db.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT 1 FROM fleet_device WHERE digest=$1)", digest(key)).Scan(&good); err != nil || !good {
		t.Fatal("old machine disconnected")
	}
	*now = now.Add(time.Hour)
	rebuild["generation"] = 2
	rebuild["requestId"] = newReservation(3)["requestId"]
	refuse()

	// A new, independently verified snapshot can replace a cancelled attempt.
	receipt.CreatedAt = now.Add(-time.Minute)
	receipt.CheckedAt = *now
	send(receipt, digest(key), true)
	result = wsCall(t, other, a, "workstationRebuild", rebuild)
	if !result.OK || result.Workstation.Generation != 3 {
		t.Fatal("could not retry", result.Code)
	}
	fresh := result.Workstation
	page := wsApprovals(p)
	target := p.media.bootstrap(fresh).Target(8)
	var view ws.Preview
	wsPost(t, p, "workstation/check", "", target, 200, &view)
	if !view.Rebuild || view.Hostname != row.Hostname {
		t.Fatal("rebuild preview")
	}
	wsPost(t, p, "workstation/check", "", p.media.bootstrap(row).Target(8), 401, nil)
	var ch ws.Challenge
	newKey := "flm_" + token(32)
	wsPost(t, p, "workstation/request", "", ws.Ask{Target: target, Proof: digest(newKey)}, 401, nil)
	wsPost(t, p, "workstation/begin", "", target, 200, nil)
	wsPost(t, other, "workstation/begin", "", target, 200, nil)
	// Slow installs can finish after the final-proof window. A second
	// handoff or a new download cannot start in that same stale window.
	*now = now.Add(time.Hour)
	wsPost(t, p, "workstation/begin", "", target, 401, nil)
	wsPost(t, p, "workstation/check", "", target, 401, nil)
	if wsCall(t, p, a, "workstationDownload", map[string]any{"id": row.ID, "generation": 3}).OK {
		t.Fatal("late download")
	}
	wsPost(t, p, "workstation/request", "", ws.Ask{Target: target, Proof: digest(newKey)}, 200, &ch)
	page.touch(ch.Request, a.Person)
	claim := ws.Claim{Target: target, Key: newKey, Request: ch.Request, Asked: ch.Asked}
	var outcome ws.Added
	wsPost(t, p, "workstation/claim", "", claim, 200, &outcome)
	if outcome.State != joinAdded || outcome.ID != id || outcome.Hostname != row.Hostname {
		t.Fatal("identity changed")
	}
	wsPost(t, p, "workstation/claim", "", claim, 401, nil)
	wsPost(t, p, "workstation/context", key, struct{}{}, 401, nil)
	var current ws.Device
	wsPost(t, p, "workstation/context", newKey, struct{}{}, 200, &current)
	if current.Machine != id || current.Generation != 3 || current.Paused || current.Epoch <= oldDevice.Epoch || current.Restore == nil || current.Restore.Snapshot != receipt.Snapshot || current.Restore.Generation != 1 {
		t.Fatal("missing recovery source")
	}
	wsPost(t, p, "work", newKey, map[string]any{"version": "1", "state": "ready", "models": []any{}, "wait": 0}, 200, nil)
	send(receipt, digest(key), false)
	send(receipt, digest(newKey), false)
	live := wsCall(t, p, a, "workstations", nil)
	if len(live.Workstations) != 1 || live.Workstations[0].State != "paired" || live.Workstations[0].Generation != 3 || live.Workstations[0].Backup.State != "never" {
		t.Fatal("backup or machine duplicated")
	}

	// The new installation inherits both coverage requirements. Even a
	// valid signature cannot lower a previously accepted minimum. Each
	// attempt is read back through the other node.
	next := receipt
	next.Generation, next.Epoch, next.Attempt, next.Final = current.Generation, current.Epoch, "", false
	for i, check := range []struct {
		names []string
		files int64
		state string
	}{
		{[]string{"projects", "Documents"}, 52, "failed"},
		{[]string{"projects", "Documents"}, 1600, "verified"},
		{[]string{"projects"}, 1600, "failed"},
		{[]string{"projects", "exports"}, 1600, "failed"},
		{[]string{"Documents", "projects", "exports"}, 1800, "verified"},
	} {
		*now = now.Add(time.Second)
		next.CheckedAt, next.CreatedAt = *now, *now
		next.Scope, next.Files, next.ExpectedFiles = ws.BackupScope(check.names), check.files, check.files
		next.Snapshot = strings.Repeat(string("01234"[i]), 64)
		send(next, digest(newKey), true)
		got := wsCall(t, other, a, "workstations", nil).Workstations[0]
		if got.Backup.State != check.state {
			t.Fatalf("after replacement, roots %v and %d files gave %q, want %q", check.names, check.files, got.Backup.State, check.state)
		}
	}
}
