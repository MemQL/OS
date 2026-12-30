//go:build live

package fleet

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

type handoff struct {
	p, other *provider
	now      *time.Time
	a        queue.Actor
	row      *wsRow
	target   ws.Target
	key      string
}

// Start from a real, paused device and a fresh independent receipt. Use
// two nodes of one installation so a lock in the process cannot suffice.
func handoffReady(t *testing.T) handoff {
	t.Helper()
	p, other, now := newWorkstationTest(t)
	standin, _ := withOneMachine(t)
	p.engine, p.resolve, other.resolve = standin.engine, standin.resolve, standin.resolve
	if err := p.engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	a, err := p.actor(callOf("v1:identity:user:u1", nil))
	if err != nil || a.Person != "u1" {
		t.Fatal("person", err)
	}
	profile := ws.Default()
	profile.Backup = ws.Backup{Mode: "restic", Required: true}
	profile.Storage = ws.Storage{Mode: "local"}
	if !wsCall(t, p, a, "workstationProfile", map[string]any{"profile": profile, "revision": 1}).OK {
		t.Fatal("profile")
	}
	req := newReservation(1)
	req["revision"] = 2
	r := wsCall(t, p, a, "workstationReserve", req).Workstation
	var id string
	key := "flm_" + token(32)
	err = p.open(t.Context(), a, queue.Machines, func(s *session) error {
		var e error
		id, e = s.activateWorkstation(t.Context(), a, r, 8, digest(key))
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.transact(t.Context(), a, queue.Machines, "pause", map[string]any{"id": id, "paused": true}); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	p.media.verifier = pub
	proof, err := ws.Attest(ws.Receipt{Workstation: r.ID, Machine: id, Generation: 1, Epoch: 1, Target: ws.Destination(profile), Scope: strings.Repeat("a", 64), Snapshot: strings.Repeat("b", 64), Files: 2, ExpectedFiles: 2, Bytes: 83, Restored: strings.Repeat("c", 64), CreatedAt: now.Add(-time.Minute), CheckedAt: *now, Integrity: true, Complete: true, Separate: true, Recovery: true, Final: true}, priv)
	if err != nil {
		t.Fatal(err)
	}
	wsPost(t, p, "workstation/backup", key, proof, 200, nil)
	reply := wsCall(t, p, a, "workstationRebuild", map[string]any{"id": r.ID, "generation": 1, "requestId": newReservation(2)["requestId"]})
	if !reply.OK {
		t.Fatal("prepare", reply.Code)
	}
	return handoff{p, other, now, a, reply.Workstation, p.media.bootstrap(reply.Workstation).Target(8), key}
}

func (h handoff) current() map[string]any { return map[string]any{"id": h.row.ID, "generation": 2} }
func (h handoff) reopen(t *testing.T, n int) wsResult {
	t.Helper()
	args := h.current()
	args["resumeEnrollment"] = true
	args["requestId"] = newReservation(n)["requestId"]
	return wsCall(t, h.other, h.a, "workstationRebuild", args)
}

func wsField(t *testing.T, r *wsRow, field string) any {
	t.Helper()
	b, err := json.Marshal(r)
	var m map[string]any
	if err != nil || json.Unmarshal(b, &m) != nil {
		t.Fatal("workstation row")
	}
	return m[field]
}

func TestWorkstationPauseLockLive(t *testing.T) {
	h := handoffReady(t)
	ctx := callOf("v1:identity:user:u1", nil)
	offered := func() bool {
		facts := inspectMachine(ctx, discovery.Request{Engine: h.p.engine, Target: discovery.Target{Kind: "machine", ID: h.row.MachineID}, Session: memql.DiscoverySession{Person: h.a.Person, Account: memql.PersonAccount{AccountID: h.a.Account}}})
		if !ownsMachine(ctx, discovery.Request{Facts: facts}) {
			t.Fatal("lost owner")
		}
		return len(pauseChoice(ctx, discovery.Request{Facts: facts})) > 0
	}
	if offered() {
		t.Error("resume offered during replacement")
	}
	change := func(paused bool) error {
		_, err := h.other.transact(t.Context(), h.a, queue.Machines, "pause", map[string]any{"id": h.row.MachineID, "paused": paused})
		return err
	}
	wsPost(t, h.p, "bye", h.key, struct{}{}, 401, nil)
	if change(true) == nil || change(false) == nil {
		t.Error("pause or resume during replacement")
	}
	wsPost(t, h.p, "workstation/begin", "", h.target, 200, nil)
	*h.now = h.now.Add(time.Hour)
	if offered() || change(false) == nil {
		t.Fatal("lost protection during a slow install")
	}
	if !wsCall(t, h.p, h.a, "workstationCancel", h.current()).OK || !offered() || change(false) != nil {
		t.Fatal("old machine cannot resume after cancellation")
	}
	if h.reopen(t, 3).OK {
		t.Fatal("a different epoch resumed enrollment")
	}
}

func TestWorkstationMissedStartLive(t *testing.T) {
	h := handoffReady(t)
	*h.now = h.now.Add(ws.FinalLife)
	if h.reopen(t, 3).OK {
		t.Fatal("no handoff took place")
	}
	if _, err := h.p.transact(t.Context(), h.a, queue.Machines, "pause", map[string]any{"id": h.row.MachineID, "paused": false}); err != nil {
		t.Fatal("expired before start", err)
	}
}

func TestWorkstationResumeEnrollmentLive(t *testing.T) {
	h := handoffReady(t)
	if h.reopen(t, 3).OK {
		t.Fatal("cannot extend unstarted replacement")
	}
	wsPost(t, h.p, "workstation/begin", "", h.target, 200, nil)
	if h.reopen(t, 4).OK {
		t.Fatal("cannot extend an active replacement")
	}
	page := wsApprovals(h.p)
	key := "flm_" + token(32)
	ask := ws.Ask{Target: h.target, Proof: digest(key)}
	var old ws.Challenge
	wsPost(t, h.p, "workstation/request", "", ask, 200, &old)
	page.touch(old.Request, h.a.Person)
	*h.now = h.now.Add(time.Minute)
	if !wsCall(t, h.p, h.a, "workstationCancel", h.current()).OK {
		t.Fatal("cancel after handoff")
	}
	wsPost(t, h.p, "workstation/request", "", ask, 401, nil)
	wantResume := func(want bool) {
		t.Helper()
		r := wsCall(t, h.p, h.a, "workstations", nil).Workstations[0]
		if (wsField(t, &r, "canResumeEnrollment") == true) != want {
			t.Fatal("wrong recovery offer", r.State)
		}
	}
	wantResume(true)
	verify := h.p.media.verifier
	h.p.media.verifier = nil
	wantResume(false)
	if h.reopen(t, 5).OK {
		t.Fatal("no verifier")
	}
	h.p.media.verifier = verify
	sha := h.p.media.sha
	h.p.media.sha = strings.Repeat("0", 64)
	wantResume(false)
	if h.reopen(t, 5).OK {
		t.Fatal("changed release")
	}
	h.p.media.sha = sha
	opened := h.reopen(t, 5)
	if !opened.OK || opened.Workstation.Generation != 2 || opened.Workstation.StartedAt == nil || wsField(t, opened.Workstation, "enrollmentOnly") != true {
		t.Fatal("no enrollment-only window", opened.Code)
	}
	if got := h.reopen(t, 5); !got.OK || got.Workstation.Generation != 2 || !opened.Workstation.ExpiresAt.Equal(got.Workstation.ExpiresAt) {
		t.Fatal("retry changed window")
	}
	wantResume(false)
	wsPost(t, h.p, "workstation/claim", "", ws.Claim{Target: h.target, Request: old.Request, Asked: old.Asked, Key: key}, 401, nil)
	wsPost(t, h.p, "workstation/check", "", h.target, 401, nil)
	wsPost(t, h.p, "workstation/begin", "", h.target, 401, nil)
	if wsCall(t, h.p, h.a, "workstationDownload", h.current()).OK {
		t.Fatal("a second disk operation became possible")
	}
	if _, err := h.p.transact(t.Context(), h.a, queue.Machines, "pause", map[string]any{"id": h.row.MachineID, "paused": false}); err == nil {
		t.Fatal("resumed original during enrollment")
	}
	*h.now = h.now.Add(25 * time.Hour)
	wsPost(t, h.p, "workstation/request", "", ask, 401, nil)
	wsPost(t, h.p, "workstation/continuation", "", h.target, 401, nil)
	if h.reopen(t, 5).OK {
		t.Fatal("a replay extended the prior approval window")
	}
	wantResume(true)
	if !h.reopen(t, 6).OK {
		t.Fatal("could not finish after expiry")
	}
	if h.reopen(t, 5).OK {
		t.Fatal("an older request matched a different enrollment window")
	}
	wsPost(t, h.p, "workstation/continuation", "", h.target, 200, nil)
	*h.now = h.now.Add(time.Second)
	var ch ws.Challenge
	wsPost(t, h.p, "workstation/request", "", ask, 200, &ch)
	page.touch(ch.Request, h.a.Person)
	var added ws.Added
	wsPost(t, h.p, "workstation/claim", "", ws.Claim{Target: h.target, Request: ch.Request, Asked: ch.Asked, Key: key}, 200, &added)
	if added.ID != h.row.MachineID || added.Hostname != h.row.Hostname {
		t.Fatal("lost identity")
	}
	var d ws.Device
	wsPost(t, h.p, "workstation/context", key, struct{}{}, 200, &d)
	if d.Generation != 2 || d.Restore == nil || d.Restore.Generation != 1 || d.Restore.Snapshot != strings.Repeat("b", 64) {
		t.Fatal("lost restore point")
	}
	wsPost(t, h.p, "workstation/context", h.key, struct{}{}, 401, nil)
	wsPost(t, h.p, "workstation/continuation", "", h.target, 401, nil)
	wantResume(false)
	if h.reopen(t, 7).OK {
		t.Fatal("already claimed")
	}
}

func TestWorkstationHandoffRaceLive(t *testing.T) {
	h := handoffReady(t)
	wsPost(t, h.p, "workstation/begin", "", h.target, 200, nil)
	page := wsApprovals(h.p)
	key := "flm_" + token(32)
	var old ws.Challenge
	wsPost(t, h.p, "workstation/request", "", ws.Ask{Target: h.target, Proof: digest(key)}, 200, &old)
	page.touch(old.Request, h.a.Person)
	cancel := func() {
		t.Helper()
		if !wsCall(t, h.p, h.a, "workstationCancel", h.current()).OK {
			t.Fatal("cancel")
		}
	}
	cancel()
	args := func(i int) map[string]any {
		v := h.current()
		v["requestId"] = newReservation(i)["requestId"]
		v["resumeEnrollment"] = true
		return v
	}
	for _, actor := range []queue.Actor{{Account: h.a.Account, Person: "other"}, {Person: h.a.Person, Account: "other"}} {
		if grant := wsCall(t, h.p, actor, "workstationRebuild", args(7)); grant.OK || grant.Code != "notFound" {
			t.Fatal("cross-owner recovery")
		}
	}
	malformed := args(8)
	malformed["resumeEnrollment"] = "yes"
	if grant := wsCall(t, h.p, h.a, "workstationRebuild", malformed); grant.OK || grant.Code != "invalidRequest" {
		t.Fatal("invalid recovery flag fell through to a new installer")
	}
	type reply struct {
		value wsResult
		err   error
	}
	replies := make(chan reply, 2)
	for i, node := range []*provider{h.p, h.other} {
		go func() {
			res, err := node.workstation(t.Context(), h.a, "workstationRebuild", args(10+i))
			replies <- reply{res, err}
		}()
	}
	a, b := <-replies, <-replies
	if a.err != nil || b.err != nil || a.value.OK == b.value.OK {
		t.Fatal("two nodes must issue exactly one approval window")
	}
	// Clocks did not move. Timestamp checks alone cannot invalidate an
	// approval from the previous window on the very same generation.
	var denied ws.Added
	wsPost(t, h.p, "workstation/claim", "", ws.Claim{Target: h.target, Request: old.Request, Asked: old.Asked, Key: key}, 200, &denied)
	if denied.State == joinAdded || denied.ID != "" {
		t.Fatal("cancelled approval revived")
	}
	cancel()
	// If the original device starts a different backup, the install handoff
	// can no longer identify exactly which recovery point was approved.
	wsPost(t, h.p, "workstation/progress", h.key, ws.Progress{ID: h.row.ID, Machine: h.row.MachineID, Generation: 1, Epoch: 1, Attempt: strings.Repeat("f", 32), State: "running"}, 200, nil)
	if h.reopen(t, 12).OK {
		t.Fatal("reopened after backup changed")
	}
}
