//go:build live

package live

// answers_history_live_test.go -- what a call leaves behind, for answers_live_test.go. The
// store itself writes down what is written, whichever table it is in, and has it stand as
// before when the next one is asked.

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// theRecords is the table of every record. The other tables are the parts' own.
const theRecords = "MemoryNodes"

// keptForItself are the tables that a node keeps for itself, whoever calls.
var keptForItself = []string{"account_required_list", "account_required_state", "automation_execution_claims", "memory_node_schemas"}

// byItself is true of what a node writes with nobody asking: how it is, and that it stops.
const byItself = `(now->>'createdBy' IN ('system:node-self-status-writer', 'system:node-status-writer', 'system:topology-reconciler') AND now->>'concept' LIKE 'v1:cluster:%'
	OR now->'provenance'->>'kind' = 'automation' AND now->'provenance'->>'name' = 'deregisterNode') IS TRUE`

// stopsTheClocks has nothing begin by itself at a certain time, such as a look at each repository
// every ten minutes, which would change a record or come between a question and its answer. The
// node that does what a clock says holds a lock for it, and here the test holds them all. A node
// looks every ten seconds, for two at most, whether it still holds its own, and what it has begun
// by then is done a moment later. So the records are made from still on.
func (w *answering) stopsTheClocks(t *testing.T) {
	t.Helper()
	holder, err := w.db.Conn(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Close() })
	const locks = `FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	rows, err := holder.QueryContext(w.ctx, `SELECT classid::bigint << 32 | objid::bigint `+locks)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []int64
	for rows.Next() {
		var key int64
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil || len(keys) == 0 {
		t.Fatalf("no node holds a lock for what a clock starts: %v", err)
	}
	if _, err := holder.ExecContext(w.ctx, `SELECT pg_terminate_backend(pid) FROM (SELECT DISTINCT pid `+locks+`) AS held`); err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, err := holder.ExecContext(w.ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
			t.Fatal(err)
		}
	}
	w.still = time.Now().Add(13 * time.Second)
}

// filesNothing has the job that files records under accounts be done with every kind, and wait.
// The nodes read again every few seconds how far it is, so this comes before the rest.
func (w *answering) filesNothing(t *testing.T) {
	t.Helper()
	w.runs(t, `CREATE FUNCTION stays_unmarked() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`)
	w.runs(t, `CREATE TRIGGER stays_unmarked BEFORE UPDATE ON account_follow_tasks FOR EACH ROW EXECUTE FUNCTION stays_unmarked()`)
	for _, c := range w.kinds {
		w.runs(t, `INSERT INTO account_assignment_progress (concept, next_at, verified_through) VALUES ($1, $2, clock_timestamp())
			ON CONFLICT (concept) DO UPDATE SET next_at = EXCLUDED.next_at, verified_through = EXCLUDED.verified_through`, c.Name, laterOn)
	}
}

// writesDown has the store write down what happens to it from here on.
func (w *answering) writesDown(t *testing.T) {
	t.Helper()
	run := func(statement string) {
		t.Helper()
		w.runs(t, statement)
	}
	run(`CREATE TABLE written (seq bigserial PRIMARY KEY, what text, was jsonb, now jsonb)`)
	run(`CREATE FUNCTION write_down() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO written (what, was, now) VALUES (TG_ARGV[0],
			CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END, CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END);
		RETURN NULL;
	END $$`)
	// As a replica, the store neither writes this down nor asks which line needs which other.
	run(`CREATE FUNCTION put_back(after bigint) RETURNS void LANGUAGE plpgsql AS $$ DECLARE one record; BEGIN
		PERFORM set_config('session_replication_role', 'replica', true);
		FOR one IN SELECT * FROM written WHERE seq > after AND NOT ` + byItself + ` ORDER BY seq DESC LOOP
			IF one.now IS NOT NULL AND one.what = '` + theRecords + `' THEN
				DELETE FROM "` + theRecords + `" WHERE id = one.now->>'id' AND "createdAt" = (one.now->>'createdAt')::timestamptz;
			ELSIF one.now IS NOT NULL THEN
				EXECUTE format('DELETE FROM %I t WHERE to_jsonb(t) = $1', one.what) USING one.now;
			END IF;
			IF one.was IS NOT NULL THEN
				EXECUTE format('INSERT INTO %1$I SELECT * FROM jsonb_populate_record(NULL::%1$I, $1)', one.what) USING one.was;
			END IF;
		END LOOP;
		DELETE FROM written WHERE seq > after;
	END $$`)
	var tables []string
	rows, err := w.db.QueryContext(w.ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'written' ORDER BY tablename`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if !slices.Contains(keptForItself, table) {
			run(fmt.Sprintf(`CREATE TRIGGER write_down AFTER INSERT OR UPDATE OR DELETE ON "%s" FOR EACH ROW EXECUTE FUNCTION write_down('%s')`, table, table))
		}
	}
	w.settles(t)
}

// marks says up to where the store has written down what happened.
func (w *answering) marks(t *testing.T) int64 {
	t.Helper()
	var mark int64
	if err := w.db.QueryRowContext(w.ctx, `SELECT coalesce(max(seq), 0) FROM written`).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	return mark
}

// change is one version of a record, or one line of another table.
type change struct {
	what, id string // for a line of another table the name of that table, and no id
	is       map[string]any
}

// written is what was written after that mark, but for what a node writes by itself. What
// somebody has started may go on when they have their answer, so where something is written
// it waits for that.
func (w *answering) written(t *testing.T, after int64) []change {
	t.Helper()
	read := func() (out []change) {
		rows, err := w.db.QueryContext(w.ctx, `SELECT seq, what, coalesce(now, was) FROM written WHERE seq > $1 AND NOT `+byItself+` ORDER BY seq`, after)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var one change
			var line []byte
			if err := rows.Scan(&w.upTo, &one.what, &line); err != nil {
				t.Fatal(err)
			}
			mustJSON(t, line, &one.is)
			if one.what == theRecords {
				one.what, one.id = fmt.Sprint(one.is["concept"]), fmt.Sprint(one.is["id"])
				one.is, _ = one.is["payload"].(map[string]any)
			}
			out = append(out, one)
		}
		return out
	}
	found := read()
	if len(found) > 0 {
		w.settles(t)
		found = read()
	}
	return found
}

// putBack has everything stand as it did at that mark, and the nodes read it again.
func (w *answering) putBack(t *testing.T, after int64, changes []change) {
	t.Helper()
	if len(changes) == 0 {
		return
	}
	if _, err := w.db.ExecContext(w.ctx, `SELECT put_back($1)`, after); err != nil {
		t.Fatal(err)
	}
	w.readsAgain(t, changes)
}

// readsAgain has every node forget what it holds of these.
func (w *answering) readsAgain(t *testing.T, changes []change) {
	t.Helper()
	kinds := map[string]bool{}
	for _, one := range changes {
		if one.id != "" {
			kinds[one.what] = true
		}
	}
	for _, n := range w.nodes {
		for kind := range kinds {
			n.Engine().InvalidateCacheForConcept(kind)
		}
		if kinds[roleKind] || kinds[rightKind] {
			if err := n.Engine().ReloadCapabilityCatalog(w.ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// settles waits until the nodes have done what somebody's write started.
func (w *answering) settles(t *testing.T) {
	t.Helper()
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		still := beingTold()
		maps.DeleteFunc(still, func(id string, _ bool) bool { return w.telling[id] })
		if len(still) == 0 {
			return
		}
		if time.Now().After(until) {
			t.Fatal("the nodes go on with what somebody's write started")
		}
	}
}

// beingTold are the goroutines in which a node's bus tells somebody of something, and the
// one in which a node reads its roles again.
func beingTold() map[string]bool {
	stacks := make([]byte, 1<<20)
	for {
		length := runtime.Stack(stacks, true)
		if length < len(stacks) {
			stacks = stacks[:length]
			break
		}
		stacks = make([]byte, 2*len(stacks))
	}
	out := map[string]bool{}
	for one := range strings.SplitSeq(string(stacks), "\n\n") {
		if strings.Contains(one, "created by github.com/MemQL/Engine/component/events.(*Bus).Publish") ||
			strings.Contains(one, "created by github.com/MemQL/Engine/component/memql.(*coalescedReloader).request") {
			id, _, _ := strings.Cut(one, " [")
			out[id] = true
		}
	}
	return out
}
