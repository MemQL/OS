// Package erasing is where each app says what becomes of what it stores about somebody who is
// erased, thirty days after they were removed. The Engine takes their personal records and all
// that it keeps itself. For every other kind and every table of an app a line stands here, also
// where nothing goes: nobody is erased while the store has a kind without one.
package erasing

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"sync"

	"github.com/MemQL/Engine/component/memql"
)

// Answer is what one app says. Kinds and Tables have a line for each: what goes, or why it
// stays. A personal kind has none, since the Engine deletes it.
type Answer struct {
	Kinds, Tables map[string]string
	Files         bool // Erases also deletes the files that they uploaded
	Erases        memql.Erases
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
	if len(answer.Kinds) == 0 && answer.Erases == nil {
		return // it has tables that name nobody
	}
	told := memql.ErasingAnswer{Files: answer.Files, Erases: answer.Erases}
	for kind := range answer.Kinds {
		told.Kinds = append(told.Kinds, kind)
	}
	memql.RegisterErasing(app, told)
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
