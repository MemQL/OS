//go:build live

package live

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/sdk/go/client"
	_ "github.com/MemQL/OS/fleet"
	"github.com/uptrace/bun/driver/pgdriver"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type fm = map[string]any

func TestFleetLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "Fleet fresh instance")
	t.Setenv("MEMQL_DATABASE_DSN", dsn)
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_FLEET_PREVIEW", "")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	apiNode, _, api := startSourceTestNode(t, ctx, "bff")
	sitesNode, sites, _ := startSourceTestNode(t, ctx, "sites")
	otherNode, other := startNewsletterSitesNode(t, ctx, "fleet-sites-second")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", fm{"groupId": "acct-self", "userId": "viewer-one"}))
	op := func(who *livePerson, name string, args fm) (fm, error) {
		res, err := who.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil {
			return nil, err
		}
		rows := res.Rows()
		if len(rows) != 1 {
			return nil, fmt.Errorf("row count %d", len(rows))
		}
		return rows[0], nil
	}
	must := func(name string, args fm) fm {
		t.Helper()
		v, e := op(owner, name, args)
		if e != nil {
			t.Fatalf("operation %s failed (%T)", name, e)
		}
		return v
	}
	post := func(addr, host, path, key string, data fm) (int, fm) {
		b, _ := json.Marshal(data)
		r, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/fleet/v1/"+path, bytes.NewReader(b))
		r.Host = host
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-Proto", "https")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		res, e := http.DefaultClient.Do(r)
		if e != nil {
			return 0, nil
		}
		defer res.Body.Close()
		var v fm
		_ = json.NewDecoder(io.LimitReader(res.Body, 131072)).Decode(&v)
		if res.StatusCode == 200 && res.Header.Get("Cache-Control") != "no-store" {
			return 0, nil
		}
		return res.StatusCode, v
	}
	ask := fm{"request": fm{"purpose": "ui.edit", "reference": "example", "machines": "any", "size": "small", "messages": []any{fm{"role": "user", "text": "fleet-synthetic-canary"}}, "schema": fm{"type": "object", "properties": fm{"edit": fm{"type": "string", "enum": []any{"keep"}}}, "required": []any{"edit"}, "additionalProperties": false}}}
	if _, exists := must("interfaceLookRead", fm{"accountId": "self"})["previewRevision"]; exists {
		t.Fatal("preview on by default")
	}
	if must("fleetAsk", ask)["refused"] != "no_machine" {
		t.Fatal("expected immediate no_machine")
	}
	if _, err := op(viewer, "fleetPairCode", nil); err == nil {
		t.Fatal("viewer paired")
	}
	if _, err := op(owner, "fleetPairCode", fm{"accountId": "other"}); err == nil {
		t.Fatal("spoofed account")
	}
	if _, err := op(owner, "fleetPairCode", fm{"owner": "foreign"}); err == nil {
		t.Fatal("spoofed owner")
	}
	if got := must("fleetMachines", nil)["machines"]; fmt.Sprint(got) != "[]" {
		t.Fatal("expected no machines")
	}
	must("fleetSettings", fm{"models": fm{"small": []any{"local:4b"}}})
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	// Simulate expiry and a mistyped suffix without exposing test material.
	expired := must("fleetPairCode", nil)["code"].(string)
	if _, e := db.ExecContext(ctx, "UPDATE fleet_invite SET expires=now()-interval '1 second'"); e != nil {
		t.Fatal(e)
	}
	tryPair := func(code string) int {
		status, _ := post(sites, "os.test", "pair", "", fm{"code": code, "name": "test", "version": "1"})
		return status
	}
	if tryPair(expired) != 401 {
		t.Fatal("expired invitation")
	}
	locked := must("fleetPairCode", nil)["code"].(string)
	for range 5 {
		if tryPair(locked[:7]+"0") != 401 {
			t.Fatal("mistyped invitation")
		}
	}
	if tryPair(locked) != 401 {
		t.Fatal("too many attempts")
	}
	code, _ := must("fleetPairCode", nil)["code"].(string)
	if len(code) != 8 {
		t.Fatal("code")
	}
	pair := fm{"code": code, "name": "stand-in", "chip": "local", "memory": 16, "system": "test", "version": "1"}
	if status, _ := post(sites, "store.test", "pair", "", pair); status == 200 {
		t.Fatal("store accepted pairing")
	}
	var wg sync.WaitGroup
	results := make(chan fm, 2)
	for _, addr := range []string{sites, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, m := post(addr, "os.test", "pair", "", pair)
			if st == 200 {
				results <- m
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatalf("successful pairings %d", len(results))
	}
	machine := <-results
	key, _ := machine["key"].(string)
	id, _ := machine["id"].(string)
	if key == "" || id == "" {
		t.Fatal("no machine")
	}
	checkWorkflows(t, ctx, owner, fm{"app": "fleet", "recordId": id}, "fleet.share")
	if tryPair(code) != 401 {
		t.Fatal("reused code")
	}
	// Even a valid device credential is not a bearer token for the API.
	badCtx, stop := context.WithTimeout(ctx, 4*time.Second)
	if conn, e := client.Connect(badCtx, client.ConnectConfig{Endpoint: api, Token: key}); e == nil {
		_, e = client.NewQueryClient(conn.Dispatcher()).ExecuteNamed(badCtx, "currentUser", call(t, "query currentUser", nil))
		conn.Close()
		if e == nil {
			t.Fatal("device opened application API")
		}
	}
	stop()
	work := fm{"version": "1", "state": "ready", "models": []any{fm{"name": "local:4b", "tested": true, "context": 8192, "speed": 30}}, "wait": 0}
	send := func(addr, path string, data fm) fm {
		t.Helper()
		st, v := post(addr, "os.test", path, key, data)
		if st != 200 {
			t.Fatalf("%s status %d", path, st)
		}
		return v
	}
	if status, _ := post(other, "os.test", "work", "wrong", work); status != 401 {
		t.Fatal("wrong credential")
	}
	send(sites, "work", work)
	if v, e := op(viewer, "fleetAsk", ask); e != nil || v["refused"] != "no_machine" {
		t.Fatal("private machine visible")
	}
	ticket, _ := must("fleetAsk", ask)["ticket"].(string)
	if ticket == "" {
		t.Fatal("no ticket")
	}
	if _, err := op(viewer, "fleetRevoke", fm{"id": id}); err == nil {
		t.Fatal("viewer revoked")
	}
	if v, e := op(viewer, "fleetAnswer", fm{"ticket": ticket}); e == nil && v["refused"] != "not_allowed" {
		t.Fatal("outside collection")
	}
	results = make(chan fm, 2)
	for _, addr := range []string{sites, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, m := post(addr, "os.test", "work", key, work)
			if st == 200 && m["ticket"] == ticket {
				results <- m
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatal("expected exactly one claim")
	}
	job := <-results
	if job["model"] != "local:4b" || job["messages"] == nil || job["schema"] == nil {
		t.Fatal("incomplete work")
	}
	path := "calls/" + ticket + "/"
	send(other, path+"alive", fm{"attempt": job["attempt"], "progress": 2})
	reply := fm{"attempt": job["attempt"], "json": fm{"edit": "keep"}, "model": job["model"], "tokensIn": 15, "tokensOut": 5, "seconds": 0.3}
	send(sites, path+"answer", reply)
	send(other, path+"answer", reply)
	answer := must("fleetAnswer", fm{"ticket": ticket})
	if answer["state"] != "done" || answer["json"] == nil {
		t.Fatal("missing result")
	}
	if must("fleetAnswer", fm{"ticket": ticket})["refused"] != "not_allowed" {
		t.Fatal("second collect")
	}
	var rows int
	if e := db.QueryRowContext(ctx, "SELECT count(*) FROM fleet_call WHERE payload LIKE '%fleet-synthetic-canary%' OR payload LIKE '%example%'").Scan(&rows); e != nil || rows != 0 {
		t.Fatal("content retained")
	}
	canRename := func() bool {
		return strings.Contains(discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "fleet", "recordId": id}), "fleetRename.rename")
	}
	machineTasks := func() string {
		return discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "fleet", "recordId": id})
	}
	if !strings.Contains(machineTasks(), "fleetPause.pause") || strings.Contains(machineTasks(), "fleetPause.resume") || !strings.Contains(machineTasks(), "fleetRevoke") {
		t.Error("incorrect machine controls")
	}
	if !canRename() {
		t.Error("missing own machine rename")
	}
	rename := discovered(t, ctx, owner, fm{"app": "fleet", "recordId": id})["fleetRename.rename"]
	fn, ok := apiNode.Engine().Functions().Lookup("fleetRename")
	if !ok || fn.BuiltinArgs == nil || fn.Description == "" || rename.Effect != fn.Description {
		t.Error("rename review did not use the installed action description")
	} else {
		var hint string
		for _, f := range fn.BuiltinArgs.Fields {
			if f.Name == "name" {
				hint = f.Description
			}
		}
		found := false
		for _, in := range rename.Inputs {
			if in.Name == "name" && in.Source == "input" && hint != "" && in.Description == hint {
				found = true
			}
		}
		if !found {
			t.Error("rename editor did not use the declared name guidance")
		}
	}
	version := formVersion(t, ctx, owner, fm{"app": "fleet", "recordId": id}, "fleetRename.rename")
	must("fleetRename", fm{"id": id, "name": "secondary", "expectedVersion": version})
	if row, err := op(owner, "fleetRename", fm{"id": id, "name": "stale", "expectedVersion": version}); err == nil && row["ok"] == true {
		t.Fatal("stale rename accepted")
	}
	if !strings.Contains(fmt.Sprint(must("fleetMachines", nil)["machines"]), "secondary") {
		t.Fatal("rename")
	}
	must("fleetShare", fm{"id": id, "share": fm{"groups": []any{"acct-self"}}})
	groupJob, e := op(viewer, "fleetAsk", ask)
	if e != nil || groupJob["ticket"] == nil {
		t.Fatal("group sharing")
	}
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", fm{"groupId": "acct-self", "userId": "viewer-one"}))
	if send(sites, "work", work)["ticket"] != nil {
		t.Fatal("membership loss did not stop dispatch")
	}
	if row, e := op(viewer, "fleetAnswer", fm{"ticket": groupJob["ticket"]}); e == nil && row["refused"] != "not_allowed" {
		t.Fatal("membership loss did not stop collection")
	}
	must("fleetPrivate", fm{"id": id})
	// A held request on another node receives only the committed job.
	waited := make(chan fm, 1)
	held := fm{"state": "ready", "models": work["models"], "version": "1", "wait": 5}
	go func() { _, m := post(other, "os.test", "work", key, held); waited <- m }()
	time.Sleep(300 * time.Millisecond)
	started := time.Now()
	bad := must("fleetAsk", ask)["ticket"].(string)
	delivered := <-waited
	if delivered["ticket"] != bad || time.Since(started) > 1800*time.Millisecond {
		t.Fatal("notification did not wake long poll")
	}
	try := delivered["attempt"]
	if st, _ := post(sites, "os.test", "calls/"+bad+"/alive", key, fm{"attempt": 42}); st != 409 {
		t.Fatal("stale attempt")
	}
	send(other, "calls/"+bad+"/answer", fm{"attempt": try, "model": delivered["model"], "json": fm{"edit": "not-listed"}})
	if must("fleetAnswer", fm{"ticket": bad})["refused"] != "model_failed" {
		t.Fatal("unchecked model result")
	}
	// Use the registered provider from the actual API node. A routine
	// without a human caller can use only explicitly account-wide shares.
	plugin, ok := apiNode.Engine().IntegrationByName("fleet").(interface {
		Complete(context.Context, []byte) ([]byte, error)
		Ask(context.Context, []byte) ([]byte, error)
		Cancel(context.Context, string) error
		Collect(context.Context, string) ([]byte, error)
	})
	if !ok {
		t.Fatal("missing completion provider")
	}
	system := auth.ContextWithSystemActor(ctx, "local-test")
	body, _ := json.Marshal(ask["request"])
	raw, e := plugin.Ask(system, body)
	if e != nil || !bytes.Contains(raw, []byte("no_machine")) {
		t.Fatal("private machine accessible by background task")
	}
	must("fleetShare", fm{"id": id, "share": fm{"everyone": true}})
	done := make(chan bool, 1)
	go func() {
		task, end := context.WithTimeout(system, 8*time.Second)
		defer end()
		data, e := plugin.Complete(task, body)
		var reply fm
		done <- e == nil && json.Unmarshal(data, &reply) == nil && reply["state"] == "done" && reply["json"] != nil
	}()
	picked := send(other, "work", held)
	assigned, _ := picked["ticket"].(string)
	if assigned == "" {
		t.Fatal("no system job")
	}
	send(sites, "calls/"+assigned+"/answer", fm{"attempt": picked["attempt"], "json": fm{"edit": "keep"}, "model": picked["model"]})
	if !<-done {
		t.Fatal("background completion")
	}
	short, cancelTask := context.WithTimeout(system, 500*time.Millisecond)
	defer cancelTask()
	_, e = plugin.Complete(short, body)
	if !errors.Is(e, context.DeadlineExceeded) || send(sites, "work", work)["ticket"] != nil {
		t.Fatal("deadline did not cancel")
	}
	must("fleetPrivate", fm{"id": id})
	must("fleetPause", fm{"id": id, "paused": true})
	if strings.Contains(machineTasks(), "fleetPause.pause") || !strings.Contains(machineTasks(), "fleetPause.resume") {
		t.Error("stale machine state")
	}
	if st, _ := post(sites, "os.test", "work", key, work); st != 401 {
		t.Fatal("paused")
	}
	must("fleetPause", fm{"id": id, "paused": false})
	send(other, "work", work)
	// Stop all Fleet processes with a queued job. Disable, upgrade
	// in place, reconnect the person and confirm the outstanding ticket.
	pending := must("fleetAsk", ask)["ticket"].(string)
	owner.conn.Close()
	viewer.conn.Close()
	if sitesNode.Stop(ctx) != nil || otherNode.Stop(ctx) != nil || apiNode.Stop(ctx) != nil {
		t.Fatal("stop")
	}
	t.Setenv("MEMQL_FLEET", "off")
	disabled, off := startNewsletterSitesNode(t, ctx, "fleet-disabled")
	if st, _ := post(off, "os.test", "work", key, work); st == 200 {
		t.Fatal("disabled machine path")
	}
	if disabled.Stop(ctx) != nil {
		t.Fatal("stop disabled")
	}
	t.Setenv("MEMQL_FLEET", "on")
	_, _, api = startSourceTestNode(t, ctx, "bff")
	_, sites = startNewsletterSitesNode(t, ctx, "fleet-upgrade")
	other = sites
	owner.connect(t, ctx, api)
	if send(sites, "work", work)["ticket"] != pending {
		t.Fatal("lost queued job on restart")
	}
	must("fleetCancel", fm{"ticket": pending})
	if must("fleetAnswer", fm{"ticket": pending})["refused"] != "cancelled" {
		t.Fatal("cancellation after restart")
	}
	send(sites, "bye", fm{})
	if must("fleetAsk", ask)["refused"] != "no_machine" {
		t.Fatal("offline machine")
	}
	must("fleetRevoke", fm{"id": id})
	if canRename() || strings.Contains(machineTasks(), "fleetRevoke") {
		t.Error("offered rename after revocation")
	}
	for _, route := range []string{"work", "bye", path + "alive", path + "answer"} {
		if st, _ := post(other, "os.test", route, key, work); st == 200 {
			t.Fatal("revocation")
		}
	}
	for _, pattern := range []string{code, key, "fleet-synthetic-canary"} {
		for _, p := range nodeLogPaths(t) {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), pattern) {
				t.Fatal("payload in log")
			}
		}
	}
}
