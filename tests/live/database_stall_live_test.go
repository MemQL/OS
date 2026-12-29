//go:build live

package live

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/database/dbtest"
	_ "github.com/MemQL/OS/fleet"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
)

// nodeDatabases say of each API and sites node this program started which pool it has now.
var nodeDatabases struct {
	sync.Mutex
	open []func() *bun.DB
}

func init() {
	app.RegisterWiring("database-stall-test", func(w *app.Wiring) error {
		nodeDatabases.Lock()
		defer nodeDatabases.Unlock()
		nodeDatabases.open = append(nodeDatabases.open, w.PluginContext().BunDB)
		return nil
	})
}

// poolsOfNodes are the pools of the nodes that were started after the first ones.
func poolsOfNodes(first int) []*bun.DB {
	nodeDatabases.Lock()
	defer nodeDatabases.Unlock()
	var pools []*bun.DB
	for _, open := range nodeDatabases.open[first:] {
		pools = append(pools, open())
	}
	return pools
}

// TestTheDatabaseStoodStillLive has the database take nobody for a while. Each node then opens
// a new pool of connections and closes the one it had. Whatever works on the database has to
// go on with the new one, without a restart. A machine that was at work goes on with the same
// run, and nobody else is given it.
func TestTheDatabaseStoodStillLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	server := os.Getenv("MEMQL_DATABASE_DSN")
	dsn := dbtest.EmptyDatabase(t, "a database that stands still")
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_FLEET": "on", "MEMQL_FLEET_PREVIEW": "",
		"MEMQL_PUBLIC_REQUEST_HEALTH": "on",
		// A node looks every second, and does not give up while the database is away.
		"MEMORY_NODES_DATABASE_TICKER_INTERVAL_MS": "1000", "MEMORY_NODES_DATABASE_MAX_CONN_RETRIES": "120"} {
		t.Setenv(name, value)
	}
	started := len(poolsOfNodes(0))
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)

	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	db.SetMaxIdleConns(0) // no connection of before is used afterwards
	schema, err := os.ReadFile("deployables/health/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}

	do := func(name string, args fm) (fm, error) {
		res, err := owner.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil {
			return nil, err
		}
		if rows := res.Rows(); len(rows) == 1 {
			return rows[0], nil
		}
		return nil, fmt.Errorf("%s: %d rows", name, len(res.Rows()))
	}
	must := func(name string, args fm) fm {
		t.Helper()
		row, err := do(name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return row
	}
	send := func(path, key string, data fm) (int, fm) {
		body, _ := json.Marshal(data)
		r, _ := http.NewRequestWithContext(ctx, "POST", "http://"+sites+"/fleet/v1/"+path, bytes.NewReader(body))
		r.Host = "os.test"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-Proto", "https")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var answer fm
		_ = json.NewDecoder(res.Body).Decode(&answer)
		return res.StatusCode, answer
	}
	work := fm{"version": "1", "state": "ready", "models": []any{fm{"name": "local:4b", "tested": true, "context": 8192, "speed": 30}}, "wait": 0}
	machine := func(name string) string {
		t.Helper()
		status, paired := send("pair", "", fm{"code": must("fleetPairCode", nil)["code"], "name": name, "chip": "local", "memory": 16, "system": "test", "version": "1"})
		key, _ := paired["key"].(string)
		if status != 200 || key == "" {
			t.Fatalf("pair %s: status %d", name, status)
		}
		return key
	}

	const site = "stall"
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": site, "hostname": "stall.example.test", "accountId": "self", "kind": "static", "bundleRef": "blob://sites/stall/v1/", "status": "live"}))
	health := fm{"accountId": "self", "siteId": site, "metric": "requests"}
	must("deployableHealth", health)
	must("fleetSettings", fm{"models": fm{"small": []any{"local:4b"}}})
	first, second := machine("one"), machine("two")
	if status, _ := send("work", first, work); status != 200 {
		t.Fatal("the first machine is not in touch", status)
	}
	ticket, _ := must("fleetAsk", fm{"request": fm{"purpose": "ui.edit", "reference": "example", "machines": "any", "size": "small", "answerWithin": 300,
		"messages": []any{fm{"role": "user", "text": "an example"}},
		"schema":   fm{"type": "object", "properties": fm{"edit": fm{"type": "string", "enum": []any{"keep"}}}, "required": []any{"edit"}, "additionalProperties": false}}})["ticket"].(string)
	_, run := send("work", first, work)
	if ticket == "" || run["ticket"] != ticket || fmt.Sprint(run["attempt"]) != "1" {
		t.Fatal("the first machine has no run", run["ticket"], run["attempt"])
	}

	// The database takes nobody any more, and those who are in it are put out. A node notices
	// when it next looks, and then goes on until it has a new pool.
	outside := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(server)))
	defer outside.Close()
	outsideDo := func(statement string, args ...any) {
		t.Helper()
		if _, err := outside.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	before := poolsOfNodes(started)
	if len(before) != 2 {
		t.Fatalf("%d nodes with a pool, want the API and the sites node", len(before))
	}
	replaced := func() bool {
		for i, pool := range poolsOfNodes(started) {
			if pool == before[i] {
				return false
			}
		}
		return true
	}
	for stood := 0; !replaced(); stood++ {
		if stood == 5 {
			t.Fatal("a node still has the pool of before")
		}
		outsideDo(fmt.Sprintf(`ALTER DATABASE "%s" ALLOW_CONNECTIONS false`, name))
		outsideDo("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=$1", name)
		time.Sleep(3 * time.Second)
		outsideDo(fmt.Sprintf(`ALTER DATABASE "%s" ALLOW_CONNECTIONS true`, name))
		for until := time.Now().Add(4 * time.Second); !replaced() && time.Now().Before(until); {
			time.Sleep(100 * time.Millisecond)
		}
	}

	// Every part gets a while to come back, and says itself why it does not.
	back := func(what string, works func() error) {
		t.Helper()
		var err error
		for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(250 * time.Millisecond) {
			if err = works(); err == nil {
				return
			}
		}
		t.Errorf("%s does not work again: %v", what, err)
	}
	back("the node itself", func() error {
		_, err := owner.queries.ExecuteNamed(ctx, "currentUser", call(t, "query currentUser", nil))
		return err
	})
	back("Fleet on the API node", func() error { _, err := do("fleetMachines", nil); return err })
	back("the report of a website's requests", func() error { _, err := do("deployableHealth", health); return err })
	path := "calls/" + ticket + "/"
	back("a machine on the sites node", func() error {
		if status, _ := send(path+"alive", first, fm{"attempt": 1, "progress": 1}); status != 200 {
			return fmt.Errorf("status %d", status)
		}
		return nil
	})
	if t.Failed() {
		return
	}

	// The run is still the first machine's, and its first.
	if status, other := send("work", second, work); status != 200 || other["ticket"] != nil {
		t.Errorf("the run was started again on another machine: status %d, ticket %v", status, other["ticket"])
	}
	if status, _ := send(path+"answer", first, fm{"attempt": 1, "json": fm{"edit": "keep"}, "model": run["model"], "tokensIn": 15, "tokensOut": 5, "seconds": 0.3}); status != 200 {
		t.Errorf("the answer of the run: status %d", status)
	}
	if answer := must("fleetAnswer", fm{"ticket": ticket}); answer["state"] != "done" || answer["json"] == nil {
		t.Errorf("the answer: %v %v", answer["state"], answer["refused"])
	}
	var calls, attempts int
	if err := db.QueryRowContext(ctx, "SELECT count(*),max((payload::jsonb->>'attempt')::int) FROM fleet_call").Scan(&calls, &attempts); err != nil || calls != 1 || attempts != 1 {
		t.Errorf("%d calls with %d attempts, want one with one: %v", calls, attempts, err)
	}
}
