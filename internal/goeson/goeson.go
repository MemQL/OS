// Package goeson is how an app reads what works through somebody, so that whoever takes them off
// the team is told what becomes of it before they do.
package goeson

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/MemQL/Engine/component/memql"
)

// Reader is the database, for reading only.
type Reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Row is a record as it is stored now, with its bare id.
type Row struct {
	ID     string
	Fields map[string]any
}

// Text is a field that has words, and "" when it has none.
func (r Row) Text(name string) string {
	text, _ := r.Fields[name].(string)
	return text
}

// Person is a field that names somebody, by the bare id.
func (r Row) Person(name string) string { return memql.BareShortId(r.Text(name)) }

// Rows are the records of a kind that somebody of people is named in, in one of these fields.
func Rows(ctx context.Context, db Reader, kind string, people []string, fields ...string) ([]Row, error) {
	named, err := json.Marshal(spelled(people))
	if err != nil {
		return nil, err
	}
	in := "false"
	for _, field := range fields {
		in += fmt.Sprintf(" OR payload->>'%s' IN (SELECT jsonb_array_elements_text($2::jsonb))", field)
	}
	rows, err := db.QueryContext(ctx, `SELECT id, payload FROM (SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = $1 ORDER BY id, "createdAt" DESC) newest
		WHERE `+in+` ORDER BY id`, kind, string(named))
	if err != nil {
		return nil, fmt.Errorf("the records of %s: %w", kind, err)
	}
	defer rows.Close()
	var all []Row
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		row := Row{ID: memql.BareShortId(id)}
		if err := json.Unmarshal(payload, &row.Fields); err != nil {
			return nil, fmt.Errorf("a record of %s: %w", kind, err)
		}
		all = append(all, row)
	}
	return all, rows.Err()
}

// Named is one field of one record as it is stored now, and "" for a record that is not there.
func Named(ctx context.Context, db Reader, kind, id, field string) (name string, err error) {
	err = db.QueryRowContext(ctx, `SELECT coalesce(payload->>$3, '') FROM "MemoryNodes" WHERE concept = $1 AND id = $1 || ':' || $2 ORDER BY "createdAt" DESC LIMIT 1`,
		kind, memql.BareShortId(id), field).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// spelled is each person by the bare id and by the whole one, since records have both.
func spelled(people []string) []string {
	all := make([]string, 0, 2*len(people))
	for _, person := range people {
		all = append(all, person, "v1:identity:user:"+person)
	}
	return all
}

// Connection is the kind of a thing that works through somebody's own connection to another
// service. Without them it stands still until somebody else connects it.
const Connection = "connection"

var (
	mu    sync.Mutex
	reads = map[string]func(context.Context, Reader, []string) (map[string][]memql.GoesOn, error){}
)

// Waiting is what of every app stands still because its person has left, by their bare id.
func Waiting(ctx context.Context, db Reader, people []string) (map[string][]memql.GoesOn, error) {
	mu.Lock()
	all := maps.Clone(reads)
	mu.Unlock()
	waits := map[string][]memql.GoesOn{}
	for app, read := range all {
		things, err := read(ctx, db, people)
		if err != nil {
			return nil, fmt.Errorf("what of %s waits: %w", app, err)
		}
		for person, theirs := range things {
			for _, thing := range theirs {
				if thing.Kind == Connection {
					thing.App = app
					waits[person] = append(waits[person], thing)
				}
			}
		}
	}
	return waits, nil
}

// Register says how to read what of an app goes on. Read calls add for each thing and person.
func Register(app string, read func(ctx context.Context, db Reader, people []string, add func(person string, thing memql.GoesOn)) error) {
	whole := func(ctx context.Context, db Reader, people []string) (map[string][]memql.GoesOn, error) {
		all := map[string][]memql.GoesOn{}
		err := read(ctx, db, people, func(person string, thing memql.GoesOn) {
			if slices.Contains(people, person) {
				all[person] = append(all[person], thing)
			}
		})
		if err != nil {
			return nil, err
		}
		return all, nil
	}
	memql.RegisterGoesOn(app, func(ctx context.Context, db *sql.DB, people []string) (map[string][]memql.GoesOn, error) {
		if db == nil {
			return nil, errors.New("this node has no database")
		}
		return whole(ctx, db, people)
	})
	mu.Lock()
	defer mu.Unlock()
	reads[app] = whole
}
