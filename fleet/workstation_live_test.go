//go:build live

package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun/driver/pgdriver"
)

const testOrigin = "https://fleet.example.test"

func newWorkstationTest(t *testing.T) (first, other *provider, clock *time.Time) {
	t.Helper()
	dsn := dbtest.EmptyDatabase(t, "Workstation identities")
	data := bytes.Repeat([]byte{0x23}, 1024*1024)
	copy(data[65536:], ws.Blank())
	file := filepath.Join(t.TempDir(), "test.iso")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, signer, _ := ed25519.GenerateKey(rand.Reader)
	media, err := openRelease(testOrigin, "ubuntu-1", file, fmt.Sprintf("%x", sha256.Sum256(data)), 65536, signer)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	open := func() *provider {
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
		t.Cleanup(func() { db.Close() })
		p := &provider{db: db, media: media, now: func() time.Time { return now }, resolve: func(_ context.Context, a queue.Actor) (queue.Access, error) {
			switch a.Person {
			case "owner":
				return queue.Access{Role: "owner"}, nil
			case "developer":
				return queue.Access{Role: "developer"}, nil
			}
			return queue.Access{}, nil
		}}
		if err := p.install(t.Context()); err != nil {
			t.Fatal(err)
		}
		wsApprovals(p)
		return p
	}
	return open(), open(), &now
}

func newReservation(i int) map[string]any {
	return map[string]any{"requestId": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "platform": "linux", "arch": "x64", "profileId": "standard", "revision": 1}
}

func wsCall(t *testing.T, p *provider, a queue.Actor, name string, args map[string]any) wsResult {
	t.Helper()
	result, err := p.workstation(t.Context(), a, name, args)
	if err != nil {
		t.Fatal(name, err)
	}
	return result
}

func TestWorkstationIdentitiesLive(t *testing.T) {
	p, p2, clock := newWorkstationTest(t)
	a := queue.Actor{Account: "one", Person: "owner"}
	b := queue.Actor{Account: "two", Person: "owner"}
	first := wsCall(t, p, a, "workstationReserve", newReservation(0))
	if !first.OK || first.Workstation == nil || first.Workstation.Hostname != "lnx-x64-001" {
		t.Fatalf("first %+v", first)
	}
	row := first.Workstation
	var wg sync.WaitGroup
	results := make(chan wsResult, 24)
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			node := []*provider{p, p2}[i%2]
			actor := []queue.Actor{a, b}[(i/2)%2]
			v, err := node.workstation(t.Context(), actor, "workstationReserve", newReservation(1+i/2))
			if err != nil {
				t.Error(err)
			}
			results <- v
		}()
	}
	wg.Wait()
	close(results)
	names := map[string]string{}
	for r := range results {
		if !r.OK || r.Workstation == nil {
			t.Fatalf("reserve: %+v", r)
		}
		v := r.Workstation
		if id := names[v.Hostname]; id != "" && id != v.ID {
			t.Fatal("collision", v.Hostname)
		}
		names[v.Hostname] = v.ID
	}
	if len(names) != 12 || names["lnx-x64-013"] == "" {
		t.Fatal("allocation", names)
	}
	retry := wsCall(t, p2, a, "workstationReserve", newReservation(0))
	if !retry.OK || retry.Workstation.ID != row.ID {
		t.Fatal("retry")
	}
	changed := newReservation(0)
	changed["arch"] = "arm64"
	if wsCall(t, p, a, "workstationReserve", changed).OK {
		t.Fatal("reused request")
	}
	args := map[string]any{"id": row.ID, "generation": row.Generation}
	for _, actor := range []queue.Actor{b, {Account: a.Account, Person: "developer"}} {
		if wsCall(t, p, actor, "workstationCancel", args).OK {
			t.Fatal("foreign cancel")
		}
		if wsCall(t, p, actor, "workstationDownload", args).OK {
			t.Fatal("foreign download")
		}
	}
	if _, err := p.workstation(t.Context(), queue.Actor{Account: "one", Person: "revoked"}, "workstations", nil); !errors.Is(err, denied) {
		t.Fatal("missing access", err)
	}
	for range 2 {
		if !wsCall(t, p, a, "workstationCancel", args).OK {
			t.Fatal("cancel")
		}
	}
	if wsCall(t, p2, a, "workstationDownload", args).OK {
		t.Fatal("download after cancel")
	}
	*clock = clock.Add(25 * time.Hour)
	view := wsCall(t, p2, b, "workstations", nil)
	if len(view.Workstations) != 6 || view.Workstations[0].State != "expired" {
		t.Fatalf("list %+v", view)
	}
	// Only an explicit prepare can renew an unused reservation. The old
	// generation and download are invalid even if the caller retained them.
	expired := view.Workstations[0]
	old := map[string]any{"id": expired.ID, "generation": expired.Generation}
	renewed := wsCall(t, p, b, "workstationDownload", old)
	if !renewed.OK || renewed.Workstation == nil || renewed.Workstation.ID != expired.ID || renewed.Workstation.Generation != 2 || renewed.Workstation.Hostname != expired.Hostname || renewed.Download == nil {
		t.Fatal("failed renewal", renewed.Code)
	}
	if wsCall(t, p2, b, "workstationDownload", old).OK {
		t.Fatal("renewed twice")
	}
	if got := wsCall(t, p, a, "workstationReserve", newReservation(99)); !got.OK || got.Workstation.Hostname != "lnx-x64-014" {
		t.Fatal("reuse", got)
	}
}

func TestWorkstationProfilesLive(t *testing.T) {
	p, _, _ := newWorkstationTest(t)
	a := queue.Actor{Person: "owner", Account: "one"}
	dev := queue.Actor{Person: "developer", Account: "one"}
	pm := ws.Default()
	pm.Name = "Development"
	pm.Storage = ws.Storage{Mode: "nas", Host: "nas.example.test", Share: "data"}
	pm.Backup = ws.Backup{Mode: "restic", Required: true}
	args := map[string]any{"profile": pm, "revision": 1}
	if _, err := p.workstation(t.Context(), dev, "workstationProfile", args); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	r := wsCall(t, p, a, "workstationProfile", args)
	if !r.OK || r.Profile.Revision != 2 {
		t.Fatalf("save %+v", r)
	}
	if wsCall(t, p, a, "workstationProfile", args).OK {
		t.Fatal("stale profile")
	}
	req := newReservation(1)
	if wsCall(t, p, dev, "workstationReserve", req).OK {
		t.Fatal("stale settings")
	}
	req["revision"] = 2
	if !wsCall(t, p, dev, "workstationReserve", req).OK {
		t.Fatal("current profile refused")
	}
	req["platform"] = "windows"
	req["requestId"] = newReservation(2)["requestId"]
	if wsCall(t, p, dev, "workstationReserve", req).OK {
		t.Fatal("unsupported platform")
	}
	p.media = nil
	if v := wsCall(t, p, dev, "workstations", nil); v.Platforms[0].Available {
		t.Fatal("missing media")
	}
}

// Use the app's real provider adapter and the DSL admission path backed by
// two nodes' PostgreSQL storage. A bare storage call would miss this boundary.
func TestWorkstationAdapterLive(t *testing.T) {
	backend, _, _ := newWorkstationTest(t)
	p, _ := withOneMachine(t)
	p.db = backend.db
	p.media = backend.media
	p.now = backend.now
	wsApprovals(p)
	ctx := ownersCall(nil)
	assistant := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)

	action := func(name string, input map[string]any) map[string]any {
		t.Helper()
		if got, err := p.run(assistant, name, input); err == nil || len(got) != 0 {
			t.Fatal("assistant received private action", name)
		}
		reply, err := p.run(ctx, name, input)
		if err != nil || len(reply) != 1 {
			t.Fatal("adapter", name, err)
		}
		var fields map[string]any
		if json.Unmarshal(reply[0].Payload, &fields) != nil {
			t.Fatal(name)
		}
		if name != "workstations" {
			for _, key := range []string{"ok", "code", "workstation", "download", "profile"} {
				if _, ok := fields[key]; !ok {
					t.Fatal(name, "missing", key)
				}
			}
		}
		return fields
	}
	view := action("workstations", nil)
	if view["ok"] != true || view["version"] != float64(1) || len(view["workstations"].([]any)) != 0 {
		t.Fatal("invalid initial list")
	}
	profile := ws.Default()
	profile.Tools = []string{"podman", "docker"}
	raw, _ := json.Marshal(profile)
	saved := action("workstationProfile", map[string]any{"revision": float64(1), "profile": string(raw)})
	if saved["ok"] != true || saved["profile"].(map[string]any)["revision"] != float64(2) {
		t.Fatal("profile write")
	}
	req := newReservation(100)
	req["revision"] = float64(2)
	reserved := action("workstationReserve", req)
	if reserved["ok"] != true {
		t.Fatal("reservation failed", reserved["code"])
	}
	r := reserved["workstation"].(map[string]any)
	params := map[string]any{"id": r["id"], "generation": r["generation"]}
	if dl := action("workstationDownload", params); dl["ok"] != true || dl["download"] == nil {
		t.Fatal("download", dl["code"])
	}
	if reply := action("workstationRebuild", map[string]any{"id": r["id"], "generation": r["generation"], "requestId": newReservation(101)["requestId"]}); reply["ok"] != false {
		t.Fatal("unpaired rebuild")
	}
	if cancel := action("workstationCancel", params); cancel["ok"] != true {
		t.Fatal("cancellation refused")
	}
	p.noPage = func(context.Context) bool { return true }
	if action("workstations", nil)["platforms"].([]any)[0].(map[string]any)["available"] != false {
		t.Fatal("no identity approval page but available")
	}
	if action("workstationReserve", newReservation(102))["code"] != "unavailable" {
		t.Fatal("issued when approval unavailable")
	}
}
