//go:build live

package live

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/uptrace/bun/driver/pgdriver"
)

// failingReads is the database behind the check of the app "probe", and nil
// everywhere but in the test below, where that app is offered to nobody.
var failingReads *sql.DB

// The app reads a table of its own under a holder of its own, as a provider's
// authorization does. No app that ships reads in its check a table that the
// question's own session does not read before it.
func init() {
	discovery.Register(discovery.App{ID: "probe", Domain: "probe", Name: "Probe", Purpose: "Read a table.", Resource: "app:interface",
		Check: func(ctx context.Context, _ discovery.Request) bool {
			if failingReads == nil {
				return false
			}
			ctx, _ = auth.ContextWithReadFailures(ctx)
			_, err := failingReads.ExecContext(ctx, "SELECT count(*) FROM discovery_probe")
			discovery.NoteReadFailure(ctx, err)
			return err == nil
		}})
}

// A read that fails behind a check or an inspection reaches the caller as a
// failure, with which they can ask again: never a shorter list, and never "not held".
func TestDiscoveryFailedReadLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "failed read"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_FLEET_PREVIEW", "")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)

	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	t.Cleanup(func() { db.Close() })
	exec := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			t.Fatal(statement, err)
		}
	}
	exec("CREATE TABLE discovery_probe ()")
	failingReads = db
	t.Cleanup(func() { failingReads = nil })

	// What a refusal reads as here, so that its absence below means something.
	_, refusal := owner.queries.ExecuteNamed(ctx, "appForMe", call(t, "builtin appForMe", map[string]any{"app": "nonexistent"}))
	if refusal == nil || !strings.Contains(refusal.Error(), memql.CodeCapabilityNotHeld) {
		t.Fatal("a refusal reads as", refusal)
	}

	// While table is away, the question fails; then it answers as before. It
	// is the only thing asked in between.
	without := func(table, name string, args map[string]any) {
		t.Helper()
		before := discoveryRead(t, ctx, owner, name, args)
		exec("ALTER TABLE " + table + " RENAME TO " + table + "_away")
		back := func() { exec("ALTER TABLE IF EXISTS " + table + "_away RENAME TO " + table) }
		t.Cleanup(back)
		result, err := owner.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		back()
		switch {
		case err == nil:
			t.Errorf("%s %v answered without %s: %v", name, args, table, result.Rows())
		case strings.Contains(err.Error(), memql.CodeCapabilityNotHeld):
			t.Errorf("%s %v without %s was refused: %v", name, args, table, err)
		case !strings.Contains(err.Error(), "Unavailable"):
			t.Errorf("%s %v without %s is not told to try again: %v", name, args, table, err)
		default:
			t.Logf("%s %v without %s: %v", name, args, table, err)
		}
		if after := discoveryRead(t, ctx, owner, name, args); after != before {
			t.Errorf("%s %v answers %s after, %s before", name, args, after, before)
		}
	}
	if apps := discoveryRead(t, ctx, owner, "myApps", nil); !strings.Contains(apps, `"id":"probe"`) {
		t.Fatal("the app under test is not offered", apps)
	}
	without("discovery_probe", "myApps", nil)
	without("discovery_probe", "appForMe", map[string]any{"app": "probe"})
	// A shipped app's inspection, on its own table: the machine of a record.
	without("fleet_machine", "appForMe", map[string]any{"app": "fleet", "recordId": "missing"})
}
