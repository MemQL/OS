//go:build live

package live

// erasing_tables_live_test.go -- every table of a running instance says what becomes of it when
// somebody is erased, and its columns are the ones that this was said of. A new column that names
// somebody would otherwise keep them, and nobody would know.

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/OS/internal/erasing"
)

// theColumns has a line for each table of the apps, with its columns. COLUMNS_WRITE=1 writes it:
// read which are new, and say in the app's erasing.go what becomes of them.
const theColumns = "tests/live/app_columns.txt"

func TestEveryTableSaysWhatBecomesOfItLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "the tables of a running instance")
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_FLEET": "on"} {
		t.Setenv(setting, value)
	}
	aMasterKey(t)
	nodes := map[string]*app.Node{}
	var signIn string
	nodes["identity"], signIn, _ = startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	for _, kind := range []string{"workbench", "bff", "sites"} {
		nodes[kind], _, _ = startSourceTestNode(t, ctx, kind)
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	// An instance gets these by hand, when it wants what they are for.
	for _, file := range []string{"deployables/reviews.sql", "deployables/health/schema.sql", "deployables/health/audience.sql", "deployables/health/history.sql",
		"deployables/siteaccess/schema.sql", "pipelines/hosted_queue.sql", "pipelines/hosted_notifications.sql"} {
		schema, err := os.ReadFile(file)
		if err == nil {
			_, err = db.ExecContext(ctx, string(schema))
		}
		if err != nil {
			t.Fatal(file, err)
		}
	}
	for kind, node := range nodes {
		if err := node.Engine().TablesWithoutAnswer(ctx); err != nil {
			t.Errorf("on the %s node: %v", kind, err)
		}
	}
	var tables []string
	for _, answer := range erasing.Answers() {
		tables = append(tables, slices.Collect(maps.Keys(answer.Tables))...)
	}
	slices.Sort(tables)
	var has strings.Builder
	for _, table := range tables {
		var columns sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT string_agg(attname, ' ' ORDER BY attname) FROM pg_attribute WHERE attrelid = to_regclass($1) AND attnum > 0 AND NOT attisdropped`, table).Scan(&columns); err != nil {
			t.Fatal(err)
		}
		if !columns.Valid {
			t.Errorf("no node made %s, so nobody knows its columns", table)
		}
		has.WriteString(table + ": " + columns.String + "\n")
	}
	if os.Getenv("COLUMNS_WRITE") != "" {
		if err := os.WriteFile(theColumns, []byte(has.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	known, err := os.ReadFile(theColumns)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for line := range strings.Lines(has.String()) {
		if !strings.Contains("\n"+string(known), "\n"+line) {
			t.Errorf("nobody has said of all these columns what becomes of them. Look at the app's erasing.go, then write the file with COLUMNS_WRITE=1:\n%s", line)
		}
	}
	if len(known) != has.Len() && !t.Failed() {
		t.Errorf("%s has tables that are no more", theColumns)
	}
}
