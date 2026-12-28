//go:build live

package live

// abandoned_runs_live_test.go -- a node that goes away in the middle of a run leaves the run
// open, and an open run keeps its source from being published again. The poll closes a run that
// has said nothing for twenty minutes, and the source goes on by itself. A run that takes long
// says once a minute that it is alive, and nobody closes it.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestAbandonedRunsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "runs whose node is gone")
	t.Setenv("MEMQL_DATABASE_DSN", dsn)
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	fixture := sourceFixture(t)
	version := func(c string) string { return strings.Repeat(c, 40) }
	advance := func(c string) {
		t.Helper()
		fixture.advance(t, version(c), map[string]string{
			"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables:\n  - {name: desk, path: desk, kind: static}\n  - name: web\n    path: web\n    kind: static\n" +
				fmt.Sprintf("    assets:\n      - path: release/sample.txt\n        source: https://github.com/example/sample/releases/download/v1/sample.txt\n        sha256: %x\n        size: %d\n", sha256.Sum256([]byte(sampleReleaseAsset)), len(sampleReleaseAsset)),
			"desk/dist/index.html": "desk " + c, "web/dist/index.html": "web " + c,
		})
	}
	advance("a")
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	worker, _, _ := startSourceTestNode(t, ctx, "workbench")
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	rows := func(p *livePerson, name string, args fm) []client.Row {
		t.Helper()
		return p.mustRows(t, ctx, strings.Fields(name)[1], call(t, name, args))
	}
	source := func(p *livePerson, id string) {
		t.Helper()
		credential := rows(p, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": fixture.token, "label": id})[0]["credentialId"]
		rows(p, "mutation createPackage", fm{"packageId": id, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential})
	}
	deploy := func(source string, more fm) (client.Row, error) {
		args := fm{"packageId": source}
		for k, v := range more {
			args[k] = v
		}
		got, err := owner.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", args))
		if err != nil {
			return nil, err
		}
		return got.Rows()[0], nil
	}
	confirmed := func(source string) fm {
		t.Helper()
		waits, err := deploy(source, nil)
		if err != nil || waits["status"] != "awaiting_confirm" {
			t.Fatalf("the first run of %s: %v, %v", source, waits["status"], err)
		}
		return fm{"deploymentId": waits["deploymentId"], "confirm": true, "placements": fm{
			"desk": fm{"hostname": source + "-desk.example.test"}, "web": fm{"hostname": source + "-web.example.test"}}}
	}
	runsOf := func(source string) []client.Row {
		t.Helper()
		return rows(owner, "query packageDeployments", fm{"packageId": source})
	}
	run := func(id any) client.Row {
		t.Helper()
		return rows(owner, "query packageDeploymentById", fm{"deploymentId": id})[0]
	}
	candidates := func(source string) map[string]string {
		t.Helper()
		staged := map[string]string{}
		for _, site := range rows(owner, "query sitesForPackage", fm{"packageId": source}) {
			staged[fmt.Sprint(site["packageDeployableName"])] = fmt.Sprint(site["candidateRef"], " ", site["createdAt"])
		}
		return staged
	}
	schedule, err := memql.ContextAsInstance(ctx, "system:source-test")
	if err != nil {
		t.Fatal(err)
	}
	schedule = auth.ContextWithInternalOrigin(schedule)
	poll := func(node *app.Node) client.Row {
		r, err := node.Engine().Execute(schedule, "builtin packagePollUpstream()")
		if err != nil {
			t.Error(err)
			return nil
		}
		return memql.MaterializeRows(r.OutputPayload())[0]
	}
	pollAtOnce := func() {
		var both sync.WaitGroup
		for _, n := range []*app.Node{worker, node} {
			both.Go(func() { poll(n) })
		}
		both.Wait()
	}
	// says writes on a run what its node writes on it.
	says := func(name string, args fm) {
		t.Helper()
		if _, err := node.Engine().Execute(schedule, call(t, "mutation "+name, args)); err != nil {
			t.Fatal(name, err)
		}
	}
	alive := func(run any) {
		t.Helper()
		says("heartbeatPackageDeployment", fm{"deploymentId": run, "heartbeatAt": time.Now().UTC().Format(time.RFC3339Nano)})
	}
	whole := func(run any) string { return "v1:deployables:packageDeployment:" + memql.BareShortId(fmt.Sprint(run)) }
	// earlier moves everything that was written of a run into the past.
	earlier := func(run any, by time.Duration) {
		t.Helper()
		const rest = `"createdBy", schema, payload, metadata, "type", concept, provenance`
		moved, err := db.ExecContext(ctx, `WITH moved AS (DELETE FROM "MemoryNodes" WHERE id = $1 RETURNING *)
			INSERT INTO "MemoryNodes" (id, "createdAt", `+rest+`) SELECT id, "createdAt" - make_interval(secs => $2), `+rest+` FROM moved`, whole(run), by.Seconds())
		if err != nil {
			t.Fatal(err)
		}
		if n, err := moved.RowsAffected(); err != nil || n == 0 {
			t.Fatalf("nothing was written of the run %v: %v", run, err)
		}
	}
	const silent, heard = 21 * time.Minute, 19 * time.Minute
	// closed checks that a run ended because nothing was heard of its node, and says so.
	closed := func(t *testing.T, run client.Row, stage string) {
		t.Helper()
		why, _ := run["error"].(fm)
		if run["status"] != "abandoned" || run["finishedAt"] == nil || why["code"] != "deployment_abandoned" || why["scope"] != stage || !strings.Contains(fmt.Sprint(why["message"]), "20 minutes") {
			t.Errorf("the run is %v, finished at %v, because of %v", run["status"], run["finishedAt"], run["error"])
		}
	}

	t.Run("a run that nobody has heard of is closed, whoever the source belongs to and whether GitHub answers or not", func(t *testing.T) {
		gone := enrol(t, ctx, signIn, owner, "developer")
		gone.connect(t, ctx, api)
		cases := []struct {
			source, stage   string
			started, silent time.Duration // since when, and for how long it has said nothing
			owner           *livePerson
			closed          bool
		}{
			{"analyzed", "analyzing", silent, silent, owner, true},
			{"built", "building", 3 * time.Hour, silent, owner, true},
			{"staged", "publishing", 3 * time.Hour, silent, owner, true},
			{"of-nobody", "building", silent, silent, gone, true},
			{"slow", "building", 3 * time.Hour, heard, owner, false},
			{"waiting", "awaiting_confirm", 90 * time.Hour, 90 * time.Hour, owner, false},
		}
		runs := map[string]string{}
		for _, c := range cases {
			source(c.owner, c.source)
			id := whole("left-" + c.source)
			runs[c.source] = id
			says("openPackageDeployment", fm{"deploymentId": id, "packageId": "v1:deployables:package:" + c.source, "requestedBy": "somebody", "accountId": "self",
				"startedAt": time.Now().Add(-c.started).UTC().Format(time.RFC3339Nano)})
			if c.stage != "analyzing" {
				says("advancePackageDeployment", fm{"deploymentId": id, "status": c.stage})
			}
			if c.started > c.silent {
				earlier(id, c.started-c.silent)
				alive(id)
			}
			earlier(id, c.silent)
		}
		if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = payload || '{"active": false}' WHERE id = 'v1:identity:user:developer-one'`); err != nil {
			t.Fatal(err)
		}
		before := map[string]client.Row{}
		for name, id := range runs {
			before[name] = run(id)
		}
		token := fixture.token
		fixture.token = "another token"
		if told := poll(worker); fmt.Sprint(told["checked"], told["failed"]) != "6 5" {
			t.Errorf("the poll says %v, want that of six sources none could be read but the one it leaves in peace", told)
		}
		fixture.token = token
		for _, c := range cases {
			after := run(runs[c.source])
			if !c.closed {
				if !reflect.DeepEqual(after, before[c.source]) {
					t.Errorf("%s: the run was changed:\n%v\n%v", c.source, before[c.source], after)
				}
				continue
			}
			t.Run(c.source, func(t *testing.T) { closed(t, after, c.stage) })
			if c.owner == gone {
				// Their connection ended with them, so whoever owns the instance connects the source
				// with one of their own.
				if next, err := deploy(c.source, nil); err == nil {
					t.Errorf("%s: with the connection of somebody who is gone it is %v", c.source, next["status"])
				}
				own := rows(owner, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": fixture.token, "label": "instead"})[0]["credentialId"]
				if _, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf(`insert("v1:deployables:package", id=%q, payload={"credentialId": %q})`, "v1:deployables:package:"+c.source, own)); err != nil {
					t.Fatal(err)
				}
			}
			if next, err := deploy(c.source, nil); err != nil || next["status"] != "awaiting_confirm" {
				t.Errorf("%s: the next run is %v: %v", c.source, next["status"], err)
			}
		}
		if _, err := deploy("slow", nil); err == nil || len(runsOf("slow")) != 1 {
			t.Errorf("beside a run that is alive another is begun: %v", err)
		}
	})

	// halt lets the next run that is being built stand still, until goOn is called.
	halt := func() (halted <-chan struct{}, goOn func()) {
		stands, resume := make(chan struct{}), make(chan struct{})
		var once atomic.Bool
		fixture.watch(func(r *http.Request) {
			if strings.Contains(r.URL.Path, "/releases/assets/") && once.CompareAndSwap(false, true) {
				close(stands)
				<-resume
			}
		})
		goOn = sync.OnceFunc(func() { close(resume) })
		t.Cleanup(goOn)
		return stands, goOn
	}
	// begun starts a run and waits until it stands still. ended says what came of it.
	begun := func(t *testing.T, begin func() error) (goOn func(), ended <-chan error) {
		t.Helper()
		halted, goOn := halt()
		end := make(chan error, 1)
		go func() { end <- begin() }()
		select {
		case <-halted:
		case err := <-end:
			t.Fatalf("the run ended before it was built: %v", err)
		}
		// A run holds the lock of its source. The database takes it away when it was not used for
		// five minutes, by ending its session, and another node gets to the source.
		if _, err := db.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database()
			AND state = 'idle in transaction' AND pid IN (SELECT pid FROM pg_locks WHERE locktype = 'advisory')`); err != nil {
			t.Fatal(err)
		}
		return goOn, end
	}

	t.Run("a run that comes back after it was closed publishes nothing", func(t *testing.T) {
		source(owner, "back")
		confirm := confirmed("back")
		id := confirm["deploymentId"]
		goOn, ended := begun(t, func() error { _, err := deploy("back", confirm); return err })
		earlier(id, silent)
		pollAtOnce()
		after := run(id)
		closed(t, after, "building")
		goOn()
		if err := <-ended; err == nil {
			t.Error("the closed run says that it is through")
		}
		if now := run(id); !reflect.DeepEqual(now, after) {
			t.Errorf("the closed run was changed:\n%v\n%v", after, now)
		}
		if staged := candidates("back"); len(staged) != 0 {
			t.Errorf("the closed run made the websites %v", staged)
		}
		confirm = confirmed("back")
		if next, err := deploy("back", confirm); err != nil || next["status"] != "succeeded" || len(candidates("back")) != 2 {
			t.Errorf("the next run is %v with the websites %v: %v", next["status"], candidates("back"), err)
		}
	})

	t.Run("a run that is closed between two of its websites leaves the second as it is", func(t *testing.T) {
		source(owner, "halfway")
		confirm := confirmed("halfway")
		id := confirm["deploymentId"]
		// The database closes the run in the same moment in which the first website gets its files.
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION close_once_staged() RETURNS trigger AS $$ BEGIN
			INSERT INTO "MemoryNodes" (id, "createdAt", "createdBy", schema, payload, metadata, "type", concept, provenance)
				SELECT id, "createdAt" + interval '1 millisecond', "createdBy", schema, payload || '{"status": "abandoned"}', metadata, "type", concept, provenance
				FROM "MemoryNodes" WHERE id = '%s' ORDER BY "createdAt" DESC LIMIT 1;
			RETURN NEW; END $$ LANGUAGE plpgsql;
			CREATE TRIGGER close_once_staged AFTER INSERT ON "MemoryNodes" FOR EACH ROW
			WHEN (NEW.concept = 'v1:deployables:site' AND NEW.payload->>'candidateRef' <> '') EXECUTE FUNCTION close_once_staged()`, whole(id))); err != nil {
			t.Fatal(err)
		}
		_, err := deploy("halfway", confirm)
		if _, dropped := db.ExecContext(ctx, `DROP TRIGGER close_once_staged ON "MemoryNodes"`); dropped != nil {
			t.Fatal(dropped)
		}
		if err == nil {
			t.Error("the closed run says that it is through")
		}
		if staged := candidates("halfway"); len(staged) != 1 || staged["desk"] == "" {
			t.Errorf("the run made the websites %v, want the first alone", staged)
		}
		if now := run(id); now["status"] != "abandoned" {
			t.Errorf("the closed run is %v now", now["status"])
		}
	})

	t.Run("a slow run that says it is alive goes on to its end", func(t *testing.T) {
		source(owner, "long")
		confirm := confirmed("long")
		id := confirm["deploymentId"]
		goOn, ended := begun(t, func() error { _, err := deploy("long", confirm); return err })
		earlier(id, 3*time.Hour)
		alive(id)
		pollAtOnce()
		if now := run(id); now["status"] != "building" {
			t.Errorf("the run is %v, want it to be built still", now["status"])
		}
		goOn()
		if err := <-ended; err != nil {
			t.Errorf("the run ended with %v", err)
		}
		if now := run(id); now["status"] != "succeeded" || len(candidates("long")) != 2 {
			t.Errorf("the run is %v with the websites %v", now["status"], candidates("long"))
		}
	})

	t.Run("of two nodes that poll at once one closes the run, and one begins the version again", func(t *testing.T) {
		source(owner, "itself")
		if first, err := deploy("itself", confirmed("itself")); err != nil || first["status"] != "succeeded" {
			t.Fatalf("the first run is %v: %v", first["status"], err)
		}
		rows(owner, "builtin packageSetAutoDeploy", fm{"packageId": "itself", "autoDeploy": true})
		advance("b")
		goOn, ended := begun(t, func() error { poll(worker); return nil })
		runs := runsOf("itself")
		if len(runs) != 2 || runs[0]["status"] != "building" || runs[0]["automatic"] != true || runs[0]["sourceVersion"] != version("b") {
			t.Fatalf("the poll began no run of the new version: %d runs, the newest %v", len(runs), runs[0]["status"])
		}
		id := runs[0]["id"]
		earlier(id, silent)
		pollAtOnce()
		lost := run(id)
		closed(t, lost, "building")
		var closings int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE id = $1 AND payload->>'status' = 'abandoned'`, whole(id)).Scan(&closings); err != nil || closings != 1 {
			t.Errorf("the run was closed %d times: %v", closings, err)
		}
		if runs = runsOf("itself"); len(runs) != 3 || runs[0]["status"] != "succeeded" || runs[0]["automatic"] != true || runs[0]["sourceVersion"] != version("b") {
			t.Errorf("the version was not begun again once: %d runs, the newest %v of %v", len(runs), runs[0]["status"], runs[0]["sourceVersion"])
		}
		staged := candidates("itself")
		goOn()
		<-ended
		if now := run(id); !reflect.DeepEqual(now, lost) {
			t.Errorf("the closed run was changed:\n%v\n%v", lost, now)
		}
		if now := candidates("itself"); !reflect.DeepEqual(now, staged) {
			t.Errorf("the closed run changed the websites from %v to %v", staged, now)
		}
	})

	t.Run("an automatic build is nobody's, and none is begun with a connection that has ended", func(t *testing.T) {
		person := enrolAs(t, ctx, signIn, owner, "developer-two", "developer")
		person.connect(t, ctx, api)
		source(person, "theirs")
		if first, err := deploy("theirs", confirmed("theirs")); err != nil || first["status"] != "succeeded" {
			t.Fatalf("the first run is %v: %v", first["status"], err)
		}
		rows(person, "builtin packageSetAutoDeploy", fm{"packageId": "theirs", "autoDeploy": true})
		// No other source builds by itself meanwhile.
		rows(owner, "builtin packageSetAutoDeploy", fm{"packageId": "itself", "autoDeploy": false})
		site := memql.BareShortId(fmt.Sprint(rows(owner, "query sitesForPackage", fm{"packageId": "theirs"})[0]["id"]))
		says := func() string {
			t.Helper()
			return fmt.Sprint(rows(owner, "builtin deployableSection", fm{"accountId": "self", "siteId": site, "section": "source"})[0]["facts"])
		}
		becomes := func(role string) {
			t.Helper()
			reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
				RequestId: "becomes-" + role,
				Request:   &memqlv1.IdentityAdminMsg_SetUserRole{SetUserRole: &memqlv1.SetUserRoleRequest{UserId: "developer-two", Role: role}},
			}}})
			if err != nil || !reply.GetIdentityAdminResult().GetOk() {
				t.Fatalf("the role %s: %v", role, err)
			}
		}
		// built is whether there are so many runs, and the newest built this version by itself.
		built := func(runs []client.Row, many int, c string) bool {
			return len(runs) == many && runs[0]["status"] == "succeeded" && runs[0]["automatic"] == true && runs[0]["sourceVersion"] == version(c)
		}
		// They lose their role during a build. It is the instance's own, and goes on to its end.
		advance("c")
		staged := candidates("theirs")
		goOn, ended := begun(t, func() error { poll(worker); return nil })
		becomes("viewer")
		goOn()
		<-ended
		if runs := runsOf("theirs"); !built(runs, 2, "c") || reflect.DeepEqual(candidates("theirs"), staged) || strings.Contains(says(), "Ended") {
			t.Errorf("a role lost during the build: %d runs, the newest %v of %v because of %v, and the page says %s", len(runs), runs[0]["status"], runs[0]["sourceVersion"], runs[0]["error"], says())
		}
		// The next one would be read with their connection, which counts no more.
		advance("d")
		staged = candidates("theirs")
		poll(worker)
		if runs := runsOf("theirs"); !built(runs, 2, "c") || !reflect.DeepEqual(candidates("theirs"), staged) || !strings.Contains(says(), "Ended: whoever connected it no longer has a technical role") {
			t.Errorf("without their role: %d runs, the newest %v of %v, and the page says %s", len(runs), runs[0]["status"], runs[0]["sourceVersion"], says())
		}
		becomes("developer")
		poll(worker)
		if runs := runsOf("theirs"); !built(runs, 3, "d") || reflect.DeepEqual(candidates("theirs"), staged) || strings.Contains(says(), "Ended") {
			t.Errorf("once they have it again: %d runs, the newest %v of %v, and the page says %s", len(runs), runs[0]["status"], runs[0]["sourceVersion"], says())
		}
	})
}
