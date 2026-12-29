//go:build live

package live

// deployment_runs_live_test.go -- whoever has the app Deployables in an account follows
// the runs of its packages on running nodes, stage by stage, and nobody else is told of
// one: neither by asking for them nor on an open stream. A run is read by exactly the
// people its package is.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestDeploymentRunsLive(t *testing.T) {
	discoverytest.RolesDecide(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "who follows a run")
	t.Setenv("MEMQL_DATABASE_DSN", dsn)
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	fixture := sourceFixture(t)
	fixture.advance(t, strings.Repeat("a", 40), map[string]string{
		"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables:\n  - name: web\n    path: web\n    kind: static\n    deployment: {slug: runs}\n    build: {command: sh build.sh, output: dist}\n",
		"web/build.sh":       "set -eu\nmkdir -p dist\necho hello > dist/index.html\n",
	})
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, builder, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+builder)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	one := func(p *livePerson, name string, args fm) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, strings.Fields(name)[1], call(t, name, args))
		if len(rows) != 1 {
			t.Fatalf("%s answers %d rows, want one", name, len(rows))
		}
		return rows[0]
	}

	// Two accounts of clients, beside the company's own.
	apps := func(account string, list ...string) {
		t.Helper()
		revision := one(owner, "builtin accountAccess", fm{"accountId": account})["revision"]
		owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", fm{"accountId": account, "operation": "apps", "apps": list, "revision": revision}))
	}
	for _, account := range []string{"workshop", "studio"} {
		one(owner, "mutation createClientAccount", fm{"accountId": account, "name": account})
		apps(account, "app:interface", "app:deployables", "app:pipelines")
	}

	// In each somebody who has the app and somebody who does not. Of the studio it is the
	// account that has it no more.
	type reader struct {
		*livePerson
		account string
		follows bool
	}
	people := map[string]reader{}
	for _, p := range []struct {
		id, clusterRole, account, role string
		without                        bool
	}{
		{id: "dora-runs", clusterRole: "developer", account: "self", role: "developer"},
		{id: "vic-runs", clusterRole: "viewer", account: "self", role: "viewer"},
		{id: "ana-runs", clusterRole: "user", account: "self", role: "member", without: true},
		{id: "wes-runs", clusterRole: "user", account: "workshop", role: "admin"},
		{id: "pat-runs", clusterRole: "user", account: "workshop", role: "member", without: true},
		{id: "sam-runs", clusterRole: "user", account: "studio", role: "member", without: true},
	} {
		person := enrolAs(t, ctx, signIn, owner, p.id, p.clusterRole)
		giveRoleIn(t, ctx, owner, p.account, p.id, p.role)
		if p.without && p.account != "studio" {
			if one(owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": p.id, "verb": "read", "resourceType": "app:deployables", "effect": "deny"})["ok"] != true {
				t.Fatal("the app could not be taken from", p.id)
			}
		}
		people[p.id] = reader{person, p.account, !p.without}
	}

	// A package for each account, and a run that waits for its confirmation.
	credential := one(owner, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": fixture.token, "label": "sample repository"})
	runs := map[string]string{}
	deploy := func(account string) {
		t.Helper()
		run := one(owner, "builtin packageDeploy", fm{"packageId": account + "-source"})
		if run["status"] != "awaiting_confirm" {
			t.Fatalf("the run for %s is %v, want it to wait for its confirmation", account, run["status"])
		}
		runs[account] = fmt.Sprint(run["deploymentId"])
	}
	for _, account := range []string{"self", "workshop", "studio"} {
		one(owner, "mutation createPackage", fm{"packageId": account + "-source", "accountId": account, "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"]})
	}
	deploy("studio")
	apps("studio", "app:interface")

	for name, p := range people {
		p.signIn(t, ctx, signIn, name)
		p.connect(t, ctx, api)
		if p.account != "self" {
			p.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": p.account}))
			p.connect(t, ctx, api)
		}
	}
	// listen opens a stream of runs for each of them.
	listen := func(t *testing.T, names ...string) map[string]<-chan client.Event {
		t.Helper()
		streams := map[string]<-chan client.Event{}
		for _, name := range names {
			manager := client.NewSubscriptionManager(people[name].conn.Dispatcher())
			id, events, err := manager.SubscribeGraph(ctx, client.GraphSubscribeOptions{Concept: "v1:deployables:packageDeployment"})
			if err != nil {
				t.Fatal(name, err)
			}
			streams[name] = events
			t.Cleanup(func() {
				if err := manager.Unsubscribe(id); err != nil {
					t.Error(name, err)
				}
			})
		}
		return streams
	}
	// hears checks the stages of one run that arrive on a stream, and that nothing else
	// does. Whoever is to hear nothing is asked last: what there was for them has been
	// sent by then.
	hears := func(t *testing.T, name string, events <-chan client.Event, run string, want ...string) {
		t.Helper()
		var stages []string
		for {
			wait := time.Second
			if len(stages) < len(want) {
				wait = 20 * time.Second
			}
			select {
			case event, more := <-events:
				if !more {
					t.Fatal(name, "lost the stream")
				}
				if !strings.HasPrefix(event.Kind, "NODE_") {
					continue
				}
				if told := fmt.Sprint(event.Payload["id"]); memql.BareShortId(told) != memql.BareShortId(run) {
					t.Errorf("%s is told of the run %s, which is another", name, told)
				}
				// Each write is told twice, as a new version and as a change.
				if stage := fmt.Sprint(event.Payload["status"]); len(stages) == 0 || stages[len(stages)-1] != stage {
					stages = append(stages, stage)
				}
				continue
			case <-time.After(wait):
			}
			if !slices.Equal(stages, want) {
				t.Errorf("%s hears %v, want %v", name, stages, want)
			}
			return
		}
	}
	t.Run("a stream follows a run stage by stage", func(t *testing.T) {
		streams := listen(t, "dora-runs", "vic-runs", "wes-runs", "ana-runs", "pat-runs")
		deploy("workshop")
		deploy("self")
		if done := one(owner, "builtin packageDeploy", fm{"packageId": "self-source", "deploymentId": runs["self"], "confirm": true}); done["status"] != "succeeded" {
			t.Fatalf("the confirmed run is %v", done["status"])
		}
		for _, name := range []string{"dora-runs", "vic-runs"} {
			hears(t, name, streams[name], runs["self"], "analyzing", "awaiting_confirm", "analyzing", "building", "publishing", "succeeded")
		}
		hears(t, "wes-runs", streams["wes-runs"], runs["workshop"], "analyzing", "awaiting_confirm")
		for _, name := range []string{"ana-runs", "pat-runs"} {
			hears(t, name, streams[name], "")
		}
	})
	t.Run("a run is read by whoever reads its package", func(t *testing.T) {
		for name, p := range people {
			for account, run := range runs {
				want := 0
				if p.follows && account == p.account {
					want = 1
				}
				for _, asked := range []struct {
					query string
					args  fm
				}{
					{"packageById", fm{"packageId": account + "-source"}},
					{"packageDeployments", fm{"packageId": account + "-source"}},
					{"packageDeployments", fm{"packageId": "v1:deployables:package:" + account + "-source"}},
					{"packageDeploymentById", fm{"deploymentId": run}},
				} {
					rows := p.mustRows(t, ctx, asked.query, call(t, "query "+asked.query, asked.args))
					if len(rows) != want {
						t.Errorf("%s asks for %s %v and gets %d rows, want %d", name, asked.query, asked.args, len(rows), want)
					} else if want == 1 && asked.query == "packageDeploymentById" && rows[0]["report"] == nil {
						t.Errorf("%s gets the run without its report", name)
					}
				}
			}
		}
	})
	t.Run("a stream is silent once the app is taken from its reader", func(t *testing.T) {
		streams := listen(t, "dora-runs", "vic-runs")
		if one(owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": "vic-runs", "verb": "read", "resourceType": "app:deployables", "effect": "deny"})["ok"] != true {
			t.Fatal("the app could not be taken from vic-runs")
		}
		deploy("self")
		hears(t, "dora-runs", streams["dora-runs"], runs["self"], "analyzing", "awaiting_confirm")
		hears(t, "vic-runs", streams["vic-runs"], "")
	})
	// Every part of what deploying asks, and the app aside from them.
	deploys := func(id string) {
		t.Helper()
		for _, part := range []string{"app:pipelines/repositories", "app:deployables/deploy", "app:deployables/preview", "app:deployables/publish"} {
			one(owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": id, "verb": "execute", "resourceType": part, "effect": "allow"})
		}
	}
	t.Run("nobody without the app ends a run", func(t *testing.T) {
		for name, account := range map[string]string{"ana-runs": "self", "pat-runs": "workshop", "sam-runs": "studio"} {
			deploys(name)
			before := one(owner, "query packageDeploymentById", fm{"deploymentId": runs[account]})
			for _, asked := range []struct {
				call string
				args fm
			}{
				{"builtin packageDeploy", fm{"packageId": account + "-source", "deploymentId": runs[account], "confirm": true}},
				{"builtin packageDeploy", fm{"packageId": account + "-source"}},
				{"mutation closePackageDeployment", fm{"deploymentId": runs[account], "status": "cancelled", "finishedAt": time.Now().UTC().Format(time.RFC3339)}},
				{"mutation advancePackageDeployment", fm{"deploymentId": runs[account], "status": "building"}},
			} {
				if _, err := people[name].queries.ExecuteNamed(ctx, strings.Fields(asked.call)[1], call(t, asked.call, asked.args)); err == nil {
					t.Errorf("%s is let through: %s", name, asked.call)
				}
			}
			if after := one(owner, "query packageDeploymentById", fm{"deploymentId": runs[account]}); !reflect.DeepEqual(after, before) {
				t.Errorf("%s changed the run:\n%v\n%v", name, before, after)
			}
			if all := owner.mustRows(t, ctx, "packageDeployments", call(t, "query packageDeployments", fm{"packageId": account + "-source"})); fmt.Sprint(all[0]["id"]) != fmt.Sprint(before["id"]) {
				t.Errorf("%s began a run", name)
			}
		}
	})
	fetching := func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/tarball/") }
	building := func(r *http.Request) bool { return r.Header.Get("X-MemQL-Deployment") != "" }
	t.Run("a run ends whatever happens to its person or its account meanwhile", func(t *testing.T) {
		wes := people["wes-runs"]
		deploys("wes-runs")
		own := one(wes.livePerson, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": fixture.token, "label": "their repository"})
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
		defer db.Close()
		// Each case has an account of its own.
		var account string
		app := func(effect string) {
			one(owner, "builtin grantSet", fm{"subjectKind": "user", "subjectId": "wes-runs", "verb": "read", "resourceType": "app:deployables", "effect": effect})
		}
		archive := func() {
			owner.mustRows(t, ctx, "archiveClientAccount", call(t, "mutation archiveClientAccount", fm{"accountId": account}))
		}
		// No call brings an account back: that is a write of the cluster owner's own.
		restore := func() {
			if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = payload || '{"status": "active"}' WHERE payload->>'status' = 'archived'
				AND (id = $1 OR concept = 'v1:identity:group' AND payload->>'accountId' IN ($1, $2))`, "v1:accounts:account:"+account, account); err != nil {
				t.Fatal(err)
			}
		}
		// Whoever had a place there is given it again, as the source is read with their connection.
		// The places of an archived account are ended by an automation, a moment after the archive, and
		// the group is written last. The person gets a place again only once that is done.
		restoreWithItsPeople := func() {
			for left := 1; left > 0; time.Sleep(20 * time.Millisecond) {
				if err := db.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:identity:group' ORDER BY id, "createdAt" DESC) latest
					WHERE payload->>'accountId' IN ($1, $2) AND payload->>'status' = 'active'`, "v1:accounts:account:"+account, account).Scan(&left); err != nil {
					t.Fatalf("the places in %s have not ended: %v", account, err)
				}
			}
			restore()
			giveRoleIn(t, ctx, owner, account, "wes-runs", "admin")
		}
		// Nothing is asked of anybody between the last stage of a run and its end. So the
		// database archives the account there, with the write that gives the site its files.
		archiveOnceStaged := func() {
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION archive_once_staged() RETURNS trigger AS $$ BEGIN
				UPDATE "MemoryNodes" SET payload = payload || '{"status": "archived"}' WHERE id = 'v1:accounts:account:%s';
				RETURN NEW; END $$ LANGUAGE plpgsql;
				CREATE TRIGGER archive_once_staged AFTER INSERT ON "MemoryNodes" FOR EACH ROW
				WHEN (NEW.concept = 'v1:deployables:site' AND NEW.payload->>'candidateRef' <> '') EXECUTE FUNCTION archive_once_staged()`, account)); err != nil {
				t.Error(err)
			}
		}
		restoreForGood := func() {
			if _, err := db.ExecContext(ctx, `DROP TRIGGER archive_once_staged ON "MemoryNodes"`); err != nil {
				t.Fatal(err)
			}
			restore()
		}
		// A run is one request and keeps the rights it began with, so it goes on without
		// the app. An account that is archived stops it at the next write, and not its end.
		for i, halfway := range []struct {
			name          string
			confirmed     bool // the run is one that was confirmed, and is being built
			happens, back func()
			ends          string
		}{
			{"the app is taken while the source is fetched", false, func() { app("deny") }, func() { app("allow") }, "awaiting_confirm"},
			{"the account is archived while the source is fetched", false, archive, restoreWithItsPeople, "failed"},
			{"the app is taken while it is built", true, func() { app("deny") }, func() { app("allow") }, "succeeded"},
			{"the account is archived while it is built", true, archive, restoreWithItsPeople, "failed"},
			{"the account is archived after its last stage", true, archiveOnceStaged, restoreForGood, "succeeded"},
		} {
			account = fmt.Sprintf("halfway-%d", i)
			pkg := account + "-source"
			one(owner, "mutation createClientAccount", fm{"accountId": account, "name": account})
			apps(account, "app:interface", "app:deployables", "app:pipelines")
			giveRoleIn(t, ctx, owner, account, "wes-runs", "admin")
			one(wes.livePerson, "mutation createPackage", fm{"packageId": pkg, "accountId": account, "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": own["credentialId"]})
			deploy := func(p *livePerson, more fm) (client.Row, error) {
				args := fm{"packageId": pkg}
				maps.Copy(args, more)
				got, err := p.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", args))
				if err != nil {
					return nil, err
				}
				return got.Rows()[0], nil
			}
			confirm := fm{}
			while := fetching
			if halfway.confirmed {
				while = building
				waits, err := deploy(wes.livePerson, nil)
				if err != nil {
					t.Fatal(err)
				}
				confirm = fm{"deploymentId": waits["deploymentId"], "confirm": true, "placements": fm{"web": fm{"hostname": pkg + ".example.test"}}}
			}
			happens := sync.OnceFunc(halfway.happens)
			fixture.watch(func(r *http.Request) {
				if while(r) {
					happens()
				}
			})
			got, err := deploy(wes.livePerson, confirm)
			fixture.watch(nil)
			if (err != nil) != (halfway.ends == "failed") {
				t.Errorf("%s: the run says %v", halfway.name, err)
			}
			afterwards := []fm{nil}
			if got != nil {
				afterwards = append(afterwards, fm{"deploymentId": got["deploymentId"], "confirm": true})
			}
			for _, more := range afterwards {
				if _, err := deploy(wes.livePerson, more); err == nil {
					t.Errorf("%s: they are let through afterwards, with %v", halfway.name, more)
				}
			}
			halfway.back()
			run := one(owner, "query packageDeployments", fm{"packageId": pkg})
			if run["status"] != halfway.ends || (run["finishedAt"] == nil) != (halfway.ends == "awaiting_confirm") {
				t.Errorf("%s: the run is %v, finished at %v, want %s", halfway.name, run["status"], run["finishedAt"], halfway.ends)
			}
			if memql.BareShortId(fmt.Sprint(run["ownerUserId"])) != "wes-runs" || memql.BareShortId(fmt.Sprint(run["accountId"])) != account {
				t.Errorf("%s: the run belongs to %v in %v now", halfway.name, run["ownerUserId"], run["accountId"])
			}
			if sites := owner.mustRows(t, ctx, "sitesForPackage", call(t, "query sitesForPackage", fm{"packageId": pkg})); (len(sites) == 1) != (halfway.ends == "succeeded") {
				t.Errorf("%s: it left %d sites", halfway.name, len(sites))
			}
			// A run that is left open would keep the source from ever being deployed again.
			if next, err := deploy(owner, nil); err != nil || next["status"] != "awaiting_confirm" {
				t.Errorf("%s: the next run is %v: %v", halfway.name, next["status"], err)
			}
		}
	})
	t.Run("a run goes on beside what is noted of its source, and ends when that is another one", func(t *testing.T) {
		instance, err := memql.ContextAsInstance(ctx, "system:source-test")
		if err != nil {
			t.Fatal(err)
		}
		for ends, meanwhile := range map[string]func(pkg string) error{
			"succeeded": func(pkg string) error {
				_, err := node.Engine().Execute(auth.ContextWithInternalOrigin(instance), call(t, "mutation recordPackageUpstreamVersion", fm{
					"packageId": pkg, "latestKnownVersion": strings.Repeat("c", 40), "updateAvailable": true, "versionTime": time.Now().UTC().Format(time.RFC3339Nano)}))
				return err
			},
			"failed": func(pkg string) error {
				_, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf(`insert("v1:deployables:package", id="v1:deployables:package:%s", payload={"repoRef": "second"})`, pkg))
				return err
			},
		} {
			pkg := "noted-" + ends
			one(owner, "mutation createPackage", fm{"packageId": pkg, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"]})
			waits := one(owner, "builtin packageDeploy", fm{"packageId": pkg})
			happened := false
			happens := sync.OnceFunc(func() {
				if err := meanwhile(pkg); err != nil {
					t.Errorf("the run that %s: %v", ends, err)
				}
				happened = true
			})
			fixture.watch(func(r *http.Request) {
				if building(r) {
					happens()
				}
			})
			_, err := owner.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", fm{"packageId": pkg, "deploymentId": waits["deploymentId"], "confirm": true, "placements": fm{"web": fm{"hostname": pkg + ".example.test"}}}))
			fixture.watch(nil)
			run := one(owner, "query packageDeployments", fm{"packageId": pkg})
			if sites := owner.mustRows(t, ctx, "sitesForPackage", call(t, "query sitesForPackage", fm{"packageId": pkg})); !happened || run["status"] != ends || (err == nil) != (ends == "succeeded") || (len(sites) == 1) != (ends == "succeeded") {
				t.Errorf("happened %v: the run is %v with %v, want %s: %v, %d sites", happened, run["status"], run["error"], ends, err, len(sites))
			}
		}
	})
}
