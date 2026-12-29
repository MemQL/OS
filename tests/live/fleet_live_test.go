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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fm = map[string]any

// timeOut is a context whose deadline comes when out is closed.
type timeOut struct {
	context.Context
	out   chan struct{}
	asked *atomic.Int64 // how often somebody asked whether it came
}

func (c timeOut) Deadline() (time.Time, bool) { return time.Now().Add(time.Hour), true }
func (c timeOut) Done() <-chan struct{}       { c.asked.Add(1); return c.out }
func (c timeOut) Err() error {
	select {
	case <-c.out:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestFleetLive(t *testing.T) { eachWay(t, testFleetLive) }

func testFleetLive(t *testing.T) {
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
	joins(t, ctx, owner, "viewer-one", "fleet/see", "fleet/use")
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
	checkWorkflows(t, ctx, owner, fm{"app": "fleet", "recordId": id}, "fleet.pair", "!fleet.share")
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
	if !strings.Contains(machineTasks(), "fleetPause.pause") || strings.Contains(machineTasks(), "fleetPause.resume") || !strings.Contains(machineTasks(), "fleetRemove.remove") || !strings.Contains(machineTasks(), "fleetLend.share") {
		t.Error("incorrect machine controls")
	}
	if !canRename() {
		t.Error("missing own machine rename")
	}
	rename := discovered(t, ctx, owner, fm{"app": "fleet", "recordId": id})["fleetRename.rename"]
	fn, ok := apiNode.Engine().Functions().Lookup("fleetRename")
	if !ok || fn.BuiltinArgs == nil || rename.Effect == "" || rename.Confirm {
		t.Error("rename is not offered at once")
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
	must("fleetRename", fm{"id": id, "name": "secondary"})
	if !strings.Contains(fmt.Sprint(must("fleetMachines", nil)["machines"]), "secondary") {
		t.Fatal("rename")
	}
	if auth.PlacesDecide() {
		enrolAs(t, ctx, identity, owner, "peer-one", "user")
	}
	lendsOneAtATime(t, ctx, db, owner, viewer, id, ask, func() any { return send(sites, "work", work)["ticket"] })
	share := fm{"groups": []any{"acct-self"}}
	if auth.PlacesDecide() { // where nothing is lent to a group
		share = fm{"people": []any{"viewer-one"}}
	}
	must("fleetShare", fm{"id": id, "share": share})
	groupJob, e := op(viewer, "fleetAsk", ask)
	if e != nil || groupJob["ticket"] == nil {
		t.Fatal("group sharing")
	}
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, "viewer-one", "fleet/see")
	} else {
		leaves(t, ctx, owner, "viewer-one")
	}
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
	// The time of the task runs out once its call waits for a machine, however long that takes.
	waiting := func() (calls int, err error) {
		err = db.QueryRowContext(ctx, "SELECT count(*) FROM fleet_call WHERE finished IS NULL").Scan(&calls)
		return calls, err
	}
	before, e := waiting()
	if e != nil {
		t.Fatal(e)
	}
	short := timeOut{system, make(chan struct{}), new(atomic.Int64)}
	go func() {
		defer close(short.out)
		for {
			calls, err := waiting()
			if err != nil {
				t.Error(err)
				return
			}
			if calls > before {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		// It is stored. Once the time is asked for again, whoever asked has its ticket.
		for asked := short.asked.Load(); ctx.Err() == nil && short.asked.Load() == asked; {
			time.Sleep(20 * time.Millisecond)
		}
	}()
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
	if canRename() || strings.Contains(machineTasks(), "fleetRemove") {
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

// lendsOneAtATime lends the owner's machine to somebody and takes it back, with
// the Engine's own people, groups and rights. ask is a request for inference,
// and works has the machine say that it is ready. It returns the ticket of the
// job that the machine gets, or nil.
func lendsOneAtATime(t *testing.T, ctx context.Context, db *sql.DB, owner, viewer *livePerson, id string, ask fm, works func() any) {
	t.Helper()
	op := func(who *livePerson, name string, args fm) (fm, error) {
		result, err := who.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil {
			return nil, err
		}
		if len(result.Rows()) != 1 {
			return nil, fmt.Errorf("%d rows", len(result.Rows()))
		}
		return result.Rows()[0], nil
	}
	must := func(who *livePerson, name string, args fm) fm {
		t.Helper()
		row, err := op(who, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return row
	}
	// list is the machine as somebody is told of it, or nil.
	list := func(who *livePerson) fm {
		t.Helper()
		rows, _ := must(who, "fleetMachines", nil)["machines"].([]any)
		for _, row := range rows {
			if row := row.(fm); row["agent"].(fm)["ID"] == id {
				return row
			}
		}
		return nil
	}
	shares := func() string {
		t.Helper()
		said, _ := json.Marshal(list(owner)["capabilities"].([]any)[0].(fm)["shares"])
		return string(said)
	}
	to := func(kind, who string) fm {
		return fm{"id": id, "capability": "inference", "kind": kind, "who": who}
	}
	works()

	second, secondKnown := to("group", "acct-self"), "group.acct-self Example Organization 2 people"
	both := `[{"id":"viewer-one","kind":"person","name":"viewer"},{"id":"acct-self","kind":"group","name":"Example Organization"}]`
	if auth.PlacesDecide() { // where nothing is lent to a group
		second, secondKnown = to("person", "peer-one"), "person.peer-one peer-one peer-one@example.test"
		both = `[{"id":"peer-one","kind":"person","name":"peer-one"},{"id":"viewer-one","kind":"person","name":"viewer"}]`
	}
	var known []string
	for _, row := range must(owner, "fleetRecipients", nil)["recipients"].([]any) {
		row := row.(fm)
		known = append(known, fmt.Sprint(row["id"], " ", row["name"], " ", row["detail"]))
	}
	if want := []string{"person.viewer-one viewer viewer@example.test", secondKnown}; !slices.Equal(slices.Sorted(slices.Values(known)), slices.Sorted(slices.Values(want))) {
		t.Errorf("a machine can be lent to %q, want %q", known, want)
	}
	if _, err := op(viewer, "fleetRecipients", nil); err == nil {
		t.Error("a viewer is told who is in the account")
	}

	// What a machine never shares, and what it cannot yet, for its own owner.
	for _, never := range []string{"commands", "computer_use", "apps", "workbench"} {
		for _, name := range []string{"fleetLend", "fleetLendSays", "fleetUnlend"} {
			args := to("person", "viewer-one")
			args["capability"] = never
			if row, err := op(owner, name, args); err == nil {
				t.Errorf("%s of %s is answered %v", name, never, row)
			}
		}
	}
	for what, args := range map[string]fm{"nobody": to("person", "nobody"), "another account's group": to("group", "acct-other"), "the owner": to("person", "owner")} {
		if row, err := op(owner, "fleetLend", args); err == nil {
			t.Errorf("the machine is lent to %s: %v", what, row)
		}
	}
	if got := shares(); got != "[]" {
		t.Fatalf("after what was refused it is lent to %s", got)
	}

	// Lending, as the person who is lent to has it.
	says := must(owner, "fleetLendSays", to("person", "viewer-one"))
	if says["says"] != `Let "viewer" use inference on "secondary".` || fmt.Sprint(says["details"]) != `[It was added on `+time.Now().UTC().Format("2 January 2006")+`, and has "local" and 16 GiB. This is "viewer@example.test". No app uses shared machines yet. When one does, their requests run here. You can take this back at any time.]` {
		t.Errorf("the owner approves %v", says)
	}
	if got := shares(); got != "[]" {
		t.Errorf("asking for the words lent it to %s", got)
	}
	if gone := must(owner, "fleetRemoveSays", fm{"id": id}); gone["says"] != `Remove your machine "secondary" from the fleet.` || gone["details"].([]any)[0] != says["details"].([]any)[0] {
		t.Errorf("the owner approves %v", gone)
	}
	if row, err := op(viewer, "fleetLend", to("person", "viewer-one")); err == nil {
		t.Errorf("a viewer lends it to themselves: %v", row)
	}
	if got := must(viewer, "fleetAsk", ask)["refused"]; got != "no_machine" {
		t.Errorf("before it is lent, a viewer's request is refused %v", got)
	}
	must(owner, "fleetLend", to("person", "viewer-one"))
	ticket, _ := must(viewer, "fleetAsk", ask)["ticket"].(string)
	if ticket == "" {
		t.Fatal("the machine does not work for whom it is lent to")
	}
	must(owner, "fleetUnlend", to("person", "viewer-one"))
	// What waits already may still go to another machine, and not to this one.
	if got := works(); got != nil {
		t.Errorf("once it is taken back, the machine gets the request %v, and the viewer's is %s", got, ticket)
	}
	must(viewer, "fleetCancel", fm{"ticket": ticket})
	if got := must(viewer, "fleetAsk", ask)["refused"]; got != "no_machine" {
		t.Errorf("once it is taken back, a viewer's request is refused %v", got)
	}

	// Two at once, each on a connection of its own, keep both.
	var lent sync.WaitGroup
	failed := make(chan error, 2)
	for _, args := range []fm{to("person", "viewer-one"), second} {
		lent.Go(func() {
			_, err := op(owner, "fleetLend", args)
			failed <- err
		})
	}
	lent.Wait()
	close(failed)
	for err := range failed {
		if err != nil {
			t.Error(err)
		}
	}
	got := shares()
	if auth.PlacesDecide() && strings.HasPrefix(got, `[{"id":"viewer-one"`) { // of two people, whoever came first
		both = `[{"id":"viewer-one","kind":"person","name":"viewer"},{"id":"peer-one","kind":"person","name":"peer-one"}]`
	}
	if got != both {
		t.Errorf("it is lent to %s, want %s", got, both)
	}

	// An entry whose person is gone has no name, and can still be taken back.
	if _, err := db.ExecContext(ctx, "UPDATE fleet_machine SET payload=replace(payload,'viewer-one','somebody-gone') WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if got, want := shares(), strings.Replace(both, `"viewer-one","kind":"person","name":"viewer"`, `"somebody-gone","kind":"person","name":null`, 1); got != want {
		t.Errorf("it is lent to %s, want %s", got, want)
	}
	must(owner, "fleetUnlend", to("person", "somebody-gone"))
	must(owner, "fleetUnlend", second)
	if got := shares(); got != "[]" {
		t.Errorf("after everything was taken back it is lent to %s", got)
	}

	// A model that the machine has, for another size and back.
	for _, size := range []string{"large", "small"} {
		must(owner, "fleetModelUse", fm{"size": size, "model": "local:4b", "chosen": true})
		if got := fmt.Sprint(list(owner)["models"]); got != "[map[name:local:4b sizes:["+size+"]]]" {
			t.Errorf("the machine has the models %s, want the one for %s", got, size)
		}
	}

	// Waiting for a change holds nothing, and ends with it.
	mark := func(after fm) string {
		t.Helper()
		rows, _ := must(owner, "fleetChanges", after)["changes"].([]any)
		if len(rows) != 1 {
			t.Fatalf("a change is %v", rows)
		}
		return rows[0].(fm)["mark"].(string)
	}
	was := mark(nil)
	type answered struct {
		mark string
		err  error
		took time.Duration
	}
	changed := make(chan answered, 1)
	go func() {
		began := time.Now()
		row, err := op(owner, "fleetChanges", fm{"after": was})
		got := answered{err: err, took: time.Since(began)}
		if rows, _ := row["changes"].([]any); len(rows) == 1 {
			got.mark, _ = rows[0].(fm)["mark"].(string)
		}
		changed <- got
	}()
	for range 6 {
		time.Sleep(500 * time.Millisecond)
		var held int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()
 AND xact_start < now()-interval '400 milliseconds' AND query ILIKE '%fleet_%'`).Scan(&held); err != nil || held != 0 {
			t.Errorf("%d transactions of Fleet are open while somebody waits (%v)", held, err)
		}
	}
	must(owner, "fleetRename", fm{"id": id, "name": "third"})
	if got := <-changed; got.err != nil || got.mark == "" || got.mark == was || got.took < 3*time.Second || got.took > 8*time.Second {
		t.Errorf("a new name after three seconds is answered %+v, and the mark was %s", got, was)
	}
	must(owner, "fleetRename", fm{"id": id, "name": "secondary"})
	if got := mark(fm{"after": "another"}); got != was {
		t.Errorf("with its old name back the mark is %s, want %s", got, was)
	}
	works()
}
