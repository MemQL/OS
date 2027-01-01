//go:build live

package fleet

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Exercise the previous schema and both generations of writers. The first
// read after an upgrade cannot infer a running release from old records.
func TestFleetCockpitReleaseLive(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.EmptyDatabase(t, "Fleet Cockpit releases")
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	p := &provider{db: db}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE fleet_cockpit(one boolean PRIMARY KEY DEFAULT true CHECK (one), included boolean NOT NULL);
 CREATE TABLE fleet_ability(account text NOT NULL,id text NOT NULL,payload text NOT NULL,PRIMARY KEY(account,id));
 INSERT INTO fleet_cockpit(included) VALUES(true);
 INSERT INTO fleet_ability VALUES('a','m','{"system":"linux","models":{"state":"ready"},"workbench":{"state":"ready"}}')`)
	for range 2 {
		if err := p.install(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// A replica starting against a current schema must not wait for readers
	// of Cockpit's release or a machine's report to finish.
	t.Run("restart with active readers", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Rollback()
		if _, err := reader.ExecContext(ctx, "LOCK TABLE fleet_ability, fleet_cockpit IN ACCESS SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		if err := p.install(ctx); err != nil {
			t.Fatal(err)
		}
	})
	see := func(version string, update bool) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rows, err := (&session{tx: tx, account: "a"}).abilities(ctx)
		if err != nil || len(rows) != 1 || !rows["m"].Plain() {
			t.Fatal(rows, err)
		}
		c := rows["m"].Cockpit
		if version == "" {
			if c != nil {
				t.Fatal("unexpected release", c)
			}
			return
		}
		if c == nil || c.Latest != contract.CockpitVersion || c.Running != version || c.Update != update {
			t.Fatal("wrong update notice", c)
		}
	}
	see("", false)
	exec("UPDATE fleet_ability SET cockpit_version='1'")
	see("", false)
	if err := p.writeCockpit(ctx, true); err != nil {
		t.Fatal(err)
	}
	if cockpit.Release() == "" {
		// A source-only checkout has no programs. First verify that the
		// writer leaves the release unknown, then simulate a packaged Sites.
		see("", false)
		exec("UPDATE fleet_cockpit SET published=$1", contract.CockpitVersion)
	}
	see("1", true)
	// The first worker with the v2 wire protocol reports its own release.
	// A newer patch must be visible without re-pairing that worker.
	exec("UPDATE fleet_ability SET cockpit_version='2.0.0'")
	see("2.0.0", true)
	exec("UPDATE fleet_ability SET cockpit_version=$1", contract.CockpitVersion)
	see(contract.CockpitVersion, false)
	if err := p.writeCockpit(ctx, false); err != nil {
		t.Fatal(err)
	}
	see("", false)
	exec("INSERT INTO fleet_cockpit(included) VALUES(true) ON CONFLICT(one) DO UPDATE SET included=excluded.included")
	see("", false)
}
