package machine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

func TestWorkstationFlow(t *testing.T) {
	s := aStudio(t)
	target := ws.Target{ID: "000000000000000000000001", Hostname: "lnx-x64-001", Generation: 1, Platform: "linux", Arch: "x64", Memory: 8}
	key := NewWorkstationKey()
	machine := "111111111111111111111111"
	if !validKey.MatchString(key) || key == NewWorkstationKey() {
		t.Fatal("bad key")
	}
	s.answer = func(path string, v map[string]any) (int, string) {
		b, _ := json.Marshal(v)
		if path != "workstation/claim" && strings.Contains(string(b), key) {
			t.Error("key in public request")
		}
		switch path {
		case "workstation/continuation":
			if v["id"] != target.ID {
				t.Fatal("continuation target")
			}
			return 200, `{"ok":true}`
		case "workstation/check":
			return 200, `{"hostname":"lnx-x64-001","storage":"none","backup":{"mode":"none","required":false},"tools":[]}`
		case "workstation/request":
			if v["proof"] != fmt.Sprintf("%x", sha256.Sum256([]byte(key))) {
				t.Error("proof")
			}
			return asksWell(path, v)
		case "workstation/claim":
			if v["key"] != key || v["request"] != "abc" {
				t.Error("claim")
			}
			return 200, fmt.Sprintf(`{"state":"added","id":%q,"hostname":"lnx-x64-001"}`, machine)
		case "workstation/context":
			raw, _ := json.Marshal(ws.Device{ID: target.ID, Machine: machine, Hostname: target.Hostname, Generation: 1, Profile: ws.Default()})
			return 200, string(raw)
		case "workstation/backup":
			return 200, `{"ok":true}`
		}
		return 401, ""
	}
	ctx := t.Context()
	if preview, e := s.c.WorkstationCheck(ctx, target); e != nil || preview.Hostname != target.Hostname {
		t.Fatal(e)
	}
	if err := s.c.WorkstationContinuation(ctx, target); err != nil {
		t.Fatal(err)
	}
	ch, e := s.c.WorkstationRequest(ctx, target, key)
	if e != nil || ch.URL != approveAt || ch.Expires.Sub(ch.Asked) <= time.Second {
		t.Fatal("challenge", e)
	}
	if got, e := s.c.WorkstationClaim(ctx, target, key, ch); e != nil || got.ID != machine {
		t.Fatal("claim", e)
	}
	if _, e := s.c.WorkstationContext(ctx, key); e != nil {
		t.Fatal(e)
	}
	if e := s.c.WorkstationBackup(ctx, key, ws.Proof{}); e != nil {
		t.Fatal(e)
	}
	s.answer = func(path string, v map[string]any) (int, string) {
		code, body := asksWell(path, v)
		return code, strings.Replace(body, "https:", "http:", 1)
	}
	if _, e := s.c.WorkstationRequest(ctx, target, key); e == nil {
		t.Fatal("accepted insecure approval page")
	}
}
