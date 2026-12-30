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
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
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
	return rowsWhere(ctx, db, kind, in, kind, string(named))
}

// Marked are the records of a kind in which a field is not empty.
func Marked(ctx context.Context, db Reader, kind, field string) ([]Row, error) {
	return rowsWhere(ctx, db, kind, "coalesce(payload->>$2, '') <> ''", kind, field)
}

func rowsWhere(ctx context.Context, db Reader, kind, where string, args ...any) ([]Row, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, payload FROM (SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = $1 ORDER BY id, "createdAt" DESC) newest
		WHERE `+where+` ORDER BY id`, args...)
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

// Still is such a thing that stands still, and through whom it worked, by the bare id. Concept is the
// kind of its record: whoever is told of it may read that record.
type Still struct {
	Person  string
	Concept string
	memql.GoesOn
}

var (
	mu     sync.Mutex
	stands = map[string]func(context.Context, Reader, []string) ([]Still, error){}
)

// RegisterStill says how to read what of an app stands still, whoever it worked through and
// whatever they lost. gone are those who are off the team, by the bare id: an app may not have
// noticed yet.
func RegisterStill(app string, read func(ctx context.Context, db Reader, gone []string) ([]Still, error)) {
	mu.Lock()
	defer mu.Unlock()
	if _, twice := stands[app]; twice {
		panic(fmt.Sprintf("goeson.RegisterStill: %s has said so already", app))
	}
	stands[app] = read
}

// StandsStill is what stands still now of every app that is there.
func StandsStill(ctx context.Context, db Reader, gone []string) (all []Still, err error) {
	mu.Lock()
	reads := maps.Clone(stands)
	mu.Unlock()
	for app, read := range reads {
		if !auth.InstanceHas(app) {
			continue
		}
		some, err := read(ctx, db, gone)
		if err != nil {
			return nil, fmt.Errorf("what of %s stands still: %w", app, err)
		}
		for _, one := range some {
			one.App = app
			all = append(all, one)
		}
	}
	return all, nil
}

// Readable are those of the things whose record whoever asks can read. ask runs a statement as they
// would themselves, so the Engine's rule for the kind decides here too, and there is no other.
func Readable(ctx context.Context, ask func(context.Context, string) ([]map[string]any, error), things []Still) ([]Still, error) {
	ids := map[string][]string{}
	for _, one := range things {
		ids[one.Concept] = append(ids[one.Concept], parser.QuoteString(one.Concept+":"+one.ID))
	}
	may := map[string]bool{}
	for concept, all := range ids {
		for some := range slices.Chunk(all, 100) {
			rows, err := ask(ctx, "concept=="+concept+" && id in ["+strings.Join(some, ", ")+"]")
			if err != nil {
				return nil, fmt.Errorf("the records of %s: %w", concept, err)
			}
			for _, row := range rows {
				id, _ := row["id"].(string)
				may[concept+":"+memql.BareShortId(id)] = true
			}
		}
	}
	return slices.DeleteFunc(things, func(one Still) bool { return !may[one.Concept+":"+one.ID] }), nil
}

// Off is the kind of what is said of an app that the instance does not have now. Nothing of it goes
// on, and no record of it is named: its name is the app's.
const Off = "off"

// Register says how to read what of an app goes on. Read calls add for each thing and person.
func Register(app string, read func(ctx context.Context, db Reader, people []string, add func(person string, thing memql.GoesOn)) error) {
	memql.RegisterGoesOn(app, func(ctx context.Context, db *sql.DB, people []string) (map[string][]memql.GoesOn, error) {
		if db == nil {
			return nil, errors.New("this node has no database")
		}
		return ofApp(ctx, app, db, people, read)
	})
}

func ofApp(ctx context.Context, app string, db Reader, people []string, read func(context.Context, Reader, []string, func(string, memql.GoesOn)) error) (map[string][]memql.GoesOn, error) {
	all := map[string][]memql.GoesOn{}
	err := read(ctx, db, people, func(person string, thing memql.GoesOn) {
		if slices.Contains(people, person) {
			all[person] = append(all[person], thing)
		}
	})
	if err != nil {
		return nil, err
	}
	if auth.AppNow(app) == auth.AppOff {
		name, _ := discovery.AppName(app)
		for person := range all {
			all[person] = []memql.GoesOn{{Kind: Off, Name: name, Says: "Not part of this instance now. Nothing that was set up there is deleted now."}}
		}
	}
	return all, nil
}
