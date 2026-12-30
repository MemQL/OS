// Package erasing is where each app says what becomes of what it stores about somebody who is
// erased, thirty days after they were removed. The Engine takes their personal records and all
// that it keeps itself. For every other kind and every table of an app a line stands here, also
// where nothing goes: nobody is erased while the store has a kind without one.
package erasing

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/MemQL/Engine/component/memql"
)

// Answer is what one app says. Kinds and Tables have a line for each: what goes, or why it
// stays. A personal kind has none, since the Engine deletes it.
type Answer struct {
	Kinds, Tables map[string]string
	Files         bool // Erases also deletes the files that they uploaded
	Erases        memql.Erases
	Names         memql.Names // which settings have an address now, for an app that has such ones
}

var (
	mu      sync.Mutex
	answers = map[string]Answer{}
)

// Register gives the answer of an app. Call it where the app registers its records, so that
// every kind of node has it.
func Register(app string, answer Answer) {
	mu.Lock()
	defer mu.Unlock()
	if _, twice := answers[app]; twice {
		panic(fmt.Sprintf("erasing.Register: %s has answered already", app))
	}
	answers[app] = answer
	memql.RegisterErasing(app, memql.ErasingAnswer{Kinds: slices.Sorted(maps.Keys(answer.Kinds)), Tables: slices.Sorted(maps.Keys(answer.Tables)),
		Files: answer.Files, Erases: answer.Erases, Names: answer.Names})
}

// Answers are those of every app of this program.
func Answers() map[string]Answer {
	mu.Lock()
	defer mu.Unlock()
	return maps.Clone(answers)
}

// UserKind is the kind of a person's own record.
const UserKind = "v1:identity:user"

// Rows deletes from each of these tables the rows whose column names the person, by the bare id
// or the whole one. A table that this instance has not made yet holds nothing.
func Rows(ctx context.Context, tx *sql.Tx, person string, columns map[string]string) error {
	for table, column := range columns {
		there, err := Has(ctx, tx, table)
		if err != nil {
			return err
		}
		if !there {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+column+" IN ($1,$2)", person, UserKind+":"+person); err != nil {
			return fmt.Errorf("the rows of %s: %w", table, err)
		}
	}
	return nil
}

// Has reports whether this instance has a table.
func Has(ctx context.Context, tx *sql.Tx, table string) (there bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&there)
	return there, err
}

// Setting is a kind of record that has an address in some fields because the organization runs by
// it. What it says now stays, and whoever removes somebody is told of it. From what it said
// earlier the address goes.
type Setting struct {
	Kind   string
	Fields []string
	Called func(row map[string]any) string // what a Manager calls it, without an address
}

const newestFirst = `ORDER BY id, "createdAt" DESC`

// Names is the answer of an app with these settings.
func (s Setting) Names(ctx context.Context, db *sql.DB, addresses []string) (names []string, err error) {
	theirs, err := json.Marshal(addresses)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT payload FROM (SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = $1 `+newestFirst+`) newest
		WHERE EXISTS (SELECT FROM jsonb_array_elements_text($2::jsonb) f WHERE lower(trim(payload->>f)) IN (SELECT jsonb_array_elements_text($3::jsonb))) ORDER BY id`,
		s.Kind, s.fields(), string(theirs))
	if err != nil {
		return nil, fmt.Errorf("the settings of %s: %w", s.Kind, err)
	}
	defer rows.Close()
	for rows.Next() {
		var payload []byte
		var row map[string]any
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &row); err != nil {
			return nil, fmt.Errorf("a setting of %s: %w", s.Kind, err)
		}
		names = append(names, s.Called(row))
	}
	return names, rows.Err()
}

// Erases takes the addresses out of every version but the newest one.
func (s Setting) Erases(ctx context.Context, tx *sql.Tx, _ string, addresses []string) error {
	theirs, err := json.Marshal(addresses)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE "MemoryNodes" AS old SET payload = (
			SELECT jsonb_object_agg(key, CASE WHEN key IN (SELECT jsonb_array_elements_text($2::jsonb)) AND lower(trim(value#>>'{}')) IN (SELECT jsonb_array_elements_text($3::jsonb))
				THEN '""'::jsonb ELSE value END) FROM jsonb_each(old.payload))
		WHERE concept = $1 AND EXISTS (SELECT FROM jsonb_array_elements_text($2::jsonb) f WHERE lower(trim(payload->>f)) IN (SELECT jsonb_array_elements_text($3::jsonb)))
			AND EXISTS (SELECT FROM "MemoryNodes" later WHERE later.concept = old.concept AND later.id = old.id AND later."createdAt" > old."createdAt")`,
		s.Kind, s.fields(), string(theirs)); err != nil {
		return fmt.Errorf("the earlier settings of %s: %w", s.Kind, err)
	}
	return nil
}

func (s Setting) fields() string {
	list, _ := json.Marshal(s.Fields)
	return string(list)
}
