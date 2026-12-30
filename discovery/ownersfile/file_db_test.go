package ownersfile

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/internal/exporting"
	"github.com/uptrace/bun/driver/pgdriver"
)

// A read can take longer than the ten seconds after which the node's own connections end one.
func TestAReadThatTakesTwelveSecondsIsWaitedFor(t *testing.T) {
	dsn := dbtest.EmptyDatabase(t, "a slow read of an app's records")
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE VIEW letters_slow AS SELECT 'self' AS account_id, pg_sleep(12)::text AS slept`); err != nil {
		t.Fatal(err)
	}
	answers := map[string]exporting.Answer{"letters": {Tables: map[string]exporting.Line{"letters_slow": {Account: "account_id", In: []string{"account_id"}, Left: map[string]string{"slept": "nothing"}}}}}
	session, done, err := database.OpenMaintenanceSessionDSN(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var out bytes.Buffer
	if err := write(t.Context(), &out, session, []string{"letters"}, answers, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := opened(t, out.Bytes())["letters/letters_slow.json"]; !strings.Contains(got, `"self"`) {
		t.Errorf("the file has %q", got)
	}
}
