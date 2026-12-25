//go:build live

package live

// sealed_values_live_test.go -- which sealed values of a database a key opens,
// found out without the instance: every table is read here, and what could be a
// sealed value is opened by the library alone. So it can find a value that the
// instance itself leaves out.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/secretbox"
)

// couldBeSealed is what a sealed value looks like: 24 bytes of its own and the
// sealed text, which is 16 bytes longer than the text itself, all in base64.
var couldBeSealed = regexp.MustCompile(`[A-Za-z0-9+/]{55,}={0,2}`)

// opened is a value that a key opened: the table it stands in, its row, and
// what it says. What it says is never told: a value goes by its record.
type opened struct {
	table, json string // the row as the server writes it
	row         map[string]any
	plain       string
}

// record is what people call the record of a value, its kind when that has no
// name, or its table when it is no record.
func (o opened) record() string {
	payload, _ := o.row["payload"].(map[string]any)
	for _, called := range []any{payload["name"], payload["label"], o.row["concept"]} {
		if called, _ := called.(string); called != "" {
			return called
		}
	}
	return o.table
}

// place is where a value stands, and what it says.
func (o opened) place() string {
	return fmt.Sprint(o.table, " ", o.row["id"], " ", o.row["createdAt"], " ", o.plain)
}

// placesOf says where values stand, each table and record once.
func placesOf(values []opened) string {
	var places []string
	for _, value := range values {
		places = append(places, value.table+": "+value.record())
	}
	slices.Sort(places)
	return strings.Join(slices.Compact(places), "\n")
}

// openedBy is every value in the database that a key opens. It reads each table
// there is, those of the extension that keeps the records too, and leaves out
// the server's own alone. Of every row it reads each column, whatever its type:
// the server writes the row as JSON.
func openedBy(t *testing.T, ctx context.Context, db *sql.DB, key string) (found []opened) {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT c.oid::regclass::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil || len(tables) == 0 {
		t.Fatalf("the tables of the database: %d, %v", len(tables), err)
	}
	for _, table := range tables {
		found = append(found, openedIn(t, ctx, db, key, table, `SELECT row_to_json(r)::text FROM `+table+` r`)...)
	}
	return found
}

// openedIn is every value that a key opens in the rows that a query answers as
// JSON.
func openedIn(t *testing.T, ctx context.Context, db *sql.DB, key, table, query string, args ...any) (found []opened) {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("reading %s: %v", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		var row map[string]any
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("reading %s: %v", table, err)
		}
		if err := json.Unmarshal([]byte(text), &row); err != nil {
			t.Fatalf("a row of %s: %v", table, err)
		}
		eachText(row, func(in string) {
			for _, plain := range opensIn(t, in, key) {
				found = append(found, opened{table, text, row, plain})
			}
		})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading %s: %v", table, err)
	}
	return found
}

// eachText goes through every text in a value of JSON, and in any JSON that is
// kept as a text the texts are found where they stand.
func eachText(value any, do func(string)) {
	switch value := value.(type) {
	case string:
		do(value)
	case []any:
		for _, one := range value {
			eachText(one, do)
		}
	case map[string]any:
		for name, one := range value {
			do(name)
			eachText(one, do)
		}
	}
}

// opensIn is what a key opens in a text. The letters right before a value, as
// those of an escape are in a JSON that is kept as a text, look like its first,
// so it is tried from each of the next letters on as well. A column of bytes is
// read as the bytes, and as the text that they may be.
func opensIn(t *testing.T, text, key string) (plain []string) {
	t.Helper()
	var secret [32]byte
	if n, err := hex.Decode(secret[:], []byte(key)); err != nil || n != len(secret) {
		t.Fatal("this is no master key")
	}
	open := func(sealed []byte) {
		if len(sealed) < 24+secretbox.Overhead {
			return
		}
		if said, ok := secretbox.Open(nil, sealed[24:], (*[24]byte)(sealed), &secret); ok {
			plain = append(plain, string(said))
		}
	}
	if digits, ok := strings.CutPrefix(text, `\x`); ok {
		if kept, err := hex.DecodeString(digits); err == nil {
			open(kept)
			text = string(kept)
		}
	}
	for _, run := range couldBeSealed.FindAllString(text, -1) {
		for from := range 8 {
			if sealed, err := base64.StdEncoding.DecodeString(run[min(from, len(run)):]); err == nil {
				open(sealed)
			}
		}
	}
	return plain
}

// notOpened fails the test when a key opens anything in the database, and says
// where, by table and name.
func notOpened(t *testing.T, ctx context.Context, db *sql.DB, key, what string) {
	t.Helper()
	if left := openedBy(t, ctx, db, key); len(left) > 0 {
		t.Fatalf("%s still opens something, %d in all:\n%s", what, len(left), placesOf(left))
	}
}

// nothingSealedLogged fails the test when a node's log holds a sealed value that
// one of the keys opens.
func nothingSealedLogged(t *testing.T, logs []string, keys ...string) {
	t.Helper()
	for _, path := range logs {
		log, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if found := len(opensIn(t, string(log), key)); found > 0 {
				t.Errorf("%s holds %d sealed values that the key %s opens", filepath.Base(path), found, markOf(t, key))
			}
		}
	}
}
