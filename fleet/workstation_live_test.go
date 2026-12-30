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
	open, clock := workstationStore(t, testOrigin)
	return open(), open(), clock
}

func workstationStore(t *testing.T, origin string) (func() *provider, *time.Time) {
	t.Helper()
	dsn := dbtest.EmptyDatabase(t, "Workstation identities")
	data := bytes.Repeat([]byte{0x23}, 1024*1024)
	copy(data[65536:], ws.Blank())
	file := filepath.Join(t.TempDir(), "test.iso")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, signer, _ := ed25519.GenerateKey(rand.Reader)
	media, err := openRelease(origin, "ubuntu-1", file, fmt.Sprintf("%x", sha256.Sum256(data)), 65536, signer)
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
	return open, &now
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
	t.Run("upgrade older workstation tables", func(t *testing.T) {
		// Start with this test's empty schema, before handoff, progress and
		// enrollment-only support. The other node must add every missing field.
		ctx := t.Context()
		if _, err := p.db.ExecContext(ctx, `ALTER TABLE fleet_workstation
 DROP COLUMN install_started, DROP COLUMN resume_request, DROP COLUMN last_good,
 DROP COLUMN progress, DROP COLUMN restore_from;
 ALTER TABLE fleet_ws_rebuild DROP COLUMN enrollment_only`); err != nil {
			t.Fatal(err)
		}
		if err := p2.install(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := p.db.ExecContext(ctx, `SELECT install_started,resume_request,last_good,progress,restore_from FROM fleet_workstation LIMIT 0;
 SELECT enrollment_only FROM fleet_ws_rebuild LIMIT 0`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("restart during workstation reads", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		reader, err := p.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Rollback()
		if _, err := reader.ExecContext(ctx, "LOCK TABLE fleet_workstation, fleet_ws_rebuild IN ACCESS SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		if err := p2.install(ctx); err != nil {
			t.Fatal("installation waited for a workstation reader", err)
		}
	})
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

func TestWorkstationInstancesLive(t *testing.T) {
	// Use separate stores with identical people, account names, request IDs
	// and image bytes. Only one company chose a wireless network and a NAS.
	open, _ := workstationStore(t, testOrigin)
	second, _ := workstationStore(t, "https://second.example.test")
	p, q := open(), second()
	a := queue.Actor{Account: "one", Person: "owner"}
	profile := ws.Default()
	profile.Network = ws.Network{Mode: "wifi", SSID: "Office"}
	profile.Storage = ws.Storage{Mode: "nas", Host: "nas.example.test", Share: "backup"}
	profile.Backup = ws.Backup{Mode: "restic", Required: true}
	saved := wsCall(t, p, a, "workstationProfile", map[string]any{"profile": profile, "revision": 1})
	if !saved.OK || saved.Profile.Revision != 2 {
		t.Fatal("profile was not saved")
	}
	req := newReservation(1)
	req["revision"] = 2
	left := wsCall(t, p, a, "workstationReserve", req).Workstation
	right := wsCall(t, q, a, "workstationReserve", newReservation(1)).Workstation
	if left == nil || right == nil || left.ID == right.ID || left.Hostname != "lnx-x64-001" || left.Hostname != right.Hostname {
		t.Fatal("instance identifiers or sequence")
	}
	updated := ws.Default()
	updated.Revision = 2
	if !wsCall(t, p, a, "workstationProfile", map[string]any{"profile": updated, "revision": 2}).OK {
		t.Fatal("update profile")
	}
	listed := wsCall(t, p, a, "workstations", nil).Workstations
	if len(listed) != 1 {
		t.Fatal("expected one reservation")
	}
	for _, r := range []*wsRow{left, &listed[0]} {
		v, _ := wsField(t, r, "network").(map[string]any)
		if v["mode"] != "wifi" || v["ssid"] != "Office" || wsField(t, r, "backupMode") != "restic" || wsField(t, r, "storage") != nil {
			t.Fatal("missing or excessive pinned settings")
		}
	}
	x, y := p.media.bootstrap(left), q.media.bootstrap(right)
	if x.Origin != testOrigin || y.Origin != "https://second.example.test" || x.Network != profile.Network || y.Network != ws.Default().Network {
		t.Fatal("setup details crossed stores")
	}
	var preview ws.Preview
	wsPost(t, p, "workstation/check", "", y.Target(8), 401, nil)
	wsPost(t, p, "workstation/check", "", x.Target(8), 200, &preview)
	if !preview.Backup.Required || preview.Storage != "nas" {
		t.Fatal("missing network storage policy")
	}
	args := map[string]any{"id": left.ID, "generation": 1}
	if wsCall(t, q, a, "workstationDownload", args).OK {
		t.Fatal("a reservation from another instance was accepted")
	}
	image := wsCall(t, p, a, "workstationDownload", args).Download
	if image == nil {
		t.Fatal("instance issued no image")
	}
	if err := p.db.(*sql.DB).Close(); err != nil {
		t.Fatal(err)
	}
	// Start a new provider and run schema installation again on the original store.
	p = open()
	retry := wsCall(t, p, a, "workstationReserve", req).Workstation
	fresh := wsCall(t, p, a, "workstationDownload", args).Download
	if retry == nil || retry.ID != left.ID || fresh == nil || fresh.SHA256 != image.SHA256 || fresh.URL == image.URL {
		t.Fatal("restart lost the reservation or changed its bytes")
	}
	rows := wsCall(t, q, a, "workstations", nil)
	if len(rows.Workstations) != 1 || rows.Workstations[0].ID != right.ID || len(rows.Profiles) != 1 || rows.Profiles[0].Storage.Mode != "none" {
		t.Fatal("another instance changed the default profile or rows")
	}
}

func TestWorkstationCounterLive(t *testing.T) {
	p, _, _ := newWorkstationTest(t)
	a := queue.Actor{Account: "one", Person: "owner"}
	other := queue.Actor{Account: "two", Person: "owner"}
	if err := p.with(t.Context(), other.Account, func(s *session) error {
		for _, name := range []string{"LNX-X64-999", "lnx-x64-1000"} {
			if !s.q.PairNamed(other, queue.Agent{Account: other.Account, ID: name}, name) {
				return errors.New("existing machine fixture")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.db.ExecContext(t.Context(), "INSERT INTO fleet_ws_counter(ordinal) VALUES(998)"); err != nil {
		t.Fatal(err)
	}
	next := wsCall(t, p, a, "workstationReserve", newReservation(1)).Workstation
	if next == nil || next.Hostname != "lnx-x64-1001" {
		t.Fatal("existing machine collision at width change")
	}
	if _, err := p.db.ExecContext(t.Context(), "UPDATE fleet_ws_counter SET ordinal=$1", ws.MaxOrdinal-1); err != nil {
		t.Fatal(err)
	}
	last := wsCall(t, p, a, "workstationReserve", newReservation(2)).Workstation
	if last == nil || last.Hostname != "lnx-x64-99999" {
		t.Fatal("last ordinal")
	}
	if got := wsCall(t, p, a, "workstationReserve", newReservation(3)); got.Code != "exhausted" || got.OK {
		t.Fatal("counter wrapped")
	}
	if got := wsCall(t, p, a, "workstationReserve", newReservation(2)); !got.OK || got.Workstation.ID != last.ID {
		t.Fatal("exhaustion blocked a retry")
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
