//go:build live

package fleet

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine"

	"github.com/MemQL/Engine/app"
	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

func wsApprovals(p *provider) *touches {
	page := &touches{asked: map[string]app.ApprovalAsk{}, state: map[string]app.ApprovalState{}, by: map[string]string{}}
	p.approvals = page
	p.noPage = func(context.Context) bool { return false }
	p.noProgram = func(context.Context) bool { return false }
	return page
}
func wsPost(t *testing.T, p *provider, path, key string, input any, want int, out any) {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/fleet/v1/"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res := httptest.NewRecorder()
	p.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s got %d want %d", path, res.Code, want)
	}
	if out != nil && json.Unmarshal(res.Body.Bytes(), out) != nil {
		t.Fatalf("invalid %s response", path)
	}
}
func TestWorkstationApprovalLive(t *testing.T) {
	p, p2, clock := newWorkstationTest(t)
	page := wsApprovals(p)
	p2.approvals = page
	p2.noPage = p.noPage
	p2.noProgram = p.noProgram
	a := queue.Actor{Account: "one", Person: "owner"}
	row := wsCall(t, p, a, "workstationReserve", newReservation(1)).Workstation
	target := p.media.bootstrap(row).Target(8)
	var preview ws.Preview
	wsPost(t, p, "workstation/check", "", target, 200, &preview)
	if preview.Hostname != row.Hostname || preview.Rebuild {
		t.Fatal("wrong preflight")
	}
	other := target
	other.Arch = "arm64"
	wsPost(t, p, "workstation/check", "", other, 401, nil)
	key := "flm_" + token(32)
	ask := func() ws.Challenge {
		t.Helper()
		var ch ws.Challenge
		wsPost(t, p, "workstation/request", "", ws.Ask{Target: target, Proof: digest(key)}, 200, &ch)
		if len(ch.Number) != 6 || page.asked[ch.Request].Number != ch.Number || ch.Asked.IsZero() || !strings.Contains(ch.URL, "https://") {
			t.Fatal("no device-bound prompt")
		}
		return ch
	}
	claim := func(c ws.Challenge) ws.Claim {
		return ws.Claim{Target: target, Request: c.Request, Asked: c.Asked, Key: key}
	}
	first := ask()
	var result ws.Added
	wsPost(t, p2, "workstation/claim", "", claim(first), 200, &result)
	if result.ID != "" || result.State == joinAdded {
		t.Fatal("added before approval")
	}
	page.touch(first.Request, "developer")
	wsPost(t, p2, "workstation/claim", "", claim(first), 401, nil)
	next := ask()
	page.touch(next.Request, a.Person)
	stolen := claim(next)
	stolen.Key = "flm_" + token(32)
	wsPost(t, p2, "workstation/claim", "", stolen, 200, &result)
	if result.ID != "" || result.State == joinAdded {
		t.Fatal("stolen approval")
	}
	stolen = claim(next)
	stolen.Target.Memory = 64
	wsPost(t, p2, "workstation/claim", "", stolen, 200, &result)
	if result.ID != "" || result.State == joinAdded {
		t.Fatal("altered facts")
	}
	wsPost(t, p2, "workstation/claim", "", claim(next), 200, &result)
	if result.State != joinAdded || result.ID == "" || result.Hostname != row.Hostname {
		t.Fatal("not added")
	}
	wsPost(t, p, "workstation/claim", "", claim(next), 401, nil)
	wsPost(t, p, "workstation/request", "", ws.Ask{Target: target, Proof: digest(key)}, 401, nil)
	wsPost(t, p, "workstation/check", "", target, 401, nil)
	var details ws.Device
	wsPost(t, p, "workstation/context", key, struct{}{}, 200, &details)
	if details.Machine != result.ID || details.ID != row.ID || !details.Profile.Valid() {
		t.Fatal("no recovery context")
	}
	wsPost(t, p, "workstation/context", "flm_"+token(32), struct{}{}, 401, nil)
	list := wsCall(t, p, a, "workstations", nil)
	if list.Workstations[0].MachineID != result.ID || list.Workstations[0].State != "paired" {
		t.Fatal("missing linked machine")
	}
	wsPost(t, p, "work", "flm_"+token(32), struct{}{}, 401, nil)
	wsPost(t, p, "work", key, map[string]any{"version": "1", "state": "ready", "models": []any{}, "wait": 0}, 200, nil)
	if err := p.open(t.Context(), a, queue.Machines, func(s *session) error {
		machine, ok := s.machine(a, queue.Agent{Account: a.Account, ID: result.ID})
		if !ok || !machine.Mine || !machine.Online {
			t.Fatal("missing heartbeat")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	row = wsCall(t, p, a, "workstationReserve", newReservation(2)).Workstation
	target = p.media.bootstrap(row).Target(8)
	c := ask()
	page.touch(c.Request, a.Person)
	*clock = clock.Add(25 * time.Hour)
	wsPost(t, p, "workstation/claim", "", claim(c), 401, nil)
}

// The client has its own strict JSON decoder and HTTP error vocabulary.
// Exercise the transport in both directions, including the recovery lookup
// that a new Cockpit makes before it asks for an approval.
func TestWorkstationClientLive(t *testing.T) {
	p, _, clock := newWorkstationTest(t)
	*clock = readAt
	page := wsApprovals(p)
	a := queue.Actor{Account: "one", Person: "owner"}
	r := wsCall(t, p, a, "workstationReserve", newReservation(1)).Workstation
	if r == nil {
		t.Fatal("reservation")
	}
	server := httptest.NewTLSServer(p)
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	c, err := machine.New(server.URL, machine.DefaultRuntime, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	key := machine.NewWorkstationKey()
	if _, err := c.WorkstationContext(t.Context(), key); !errors.Is(err, machine.ErrRefused) {
		t.Fatal("unknown key", err)
	}
	target := p.media.bootstrap(r).Target(24)
	if _, err := c.WorkstationCheck(t.Context(), target); err != nil {
		t.Fatal("preview", err)
	}
	if err := c.WorkstationBegin(t.Context(), target); err != nil {
		t.Fatal("first handoff", err)
	}
	if _, err := c.WorkstationContext(t.Context(), key); !errors.Is(err, machine.ErrRefused) {
		t.Fatal("handoff alone cannot enroll a workstation", err)
	}
	if err := c.WorkstationContinuation(t.Context(), target); !errors.Is(err, machine.ErrRefused) {
		t.Fatal("no fresh approval window", err)
	}
	approval, err := c.WorkstationRequest(t.Context(), target, key)
	if err != nil {
		t.Fatal("approval", err)
	}
	result, err := c.WorkstationClaim(t.Context(), target, key, approval)
	if err != nil || result.State != machine.Waiting {
		t.Fatal("waiting", err)
	}
	page.touch(approval.Request, a.Person)
	result, err = c.WorkstationClaim(t.Context(), target, key, approval)
	if err != nil || result.State != machine.Added {
		t.Fatal("claim", err)
	}
	device, err := c.WorkstationContext(t.Context(), key)
	if err != nil || device.Machine != result.ID || device.ID != r.ID || device.Paused || device.Restore != nil {
		t.Fatal("device", err)
	}
	if _, err := c.WorkstationCheck(t.Context(), target); !errors.Is(err, machine.ErrRefused) {
		t.Fatal("replay", err)
	}
	if err := c.WorkstationBegin(t.Context(), target); !errors.Is(err, machine.ErrRefused) {
		t.Fatal("replay handoff after activation", err)
	}
}
