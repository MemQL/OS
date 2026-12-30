// Package ownersfile gives the Owner the records of an app by license as a file, also while the
// instance does not have the app: a ZIP with one JSON file for each kind of record, and
// contents.json, which says how many there are and what is left out, and why. What is in it
// each app says itself (internal/exporting).
package ownersfile

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/exporting"
)

// rowsAtATime is how many records are in memory together.
const rowsAtATime = 200

type (
	contents struct {
		Apps    []string  `json:"apps"`
		At      string    `json:"at"`
		NotHere []string  `json:"notHere"` // what the file never has
		Files   []part    `json:"files"`
		Left    []leftOut `json:"leftOut"`
	}
	part struct {
		File    string   `json:"file"`
		App     string   `json:"app"`
		Records int      `json:"records"`
		Without int      `json:"withoutAccount"` // how many of them name no account
		Inside  []string `json:"leftOutInside"`  // what is taken out of an object in a record, by its name

		hidden map[string]bool   // all of Inside, also what is only counted
		Left   map[string]string `json:"leftOut"` // a field, and why
	}
	leftOut struct {
		App string `json:"app"`
		Of  string `json:"of"`
		Why string `json:"why"`
	}
)

// NotHere is what is said of every such file, before the download and in it.
func NotHere() []string {
	return []string{exporting.NothingPersonal, exporting.NoUploads, exporting.NoOtherAccounts}
}

// appsOf are the apps that come with a bundle.
func appsOf(bundle string) (apps []string) {
	for app, of := range auth.Bundles() {
		if of == bundle {
			apps = append(apps, app)
		}
	}
	slices.Sort(apps)
	return apps
}

// session is the one session of the database that a file is read in.
type session interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

// write writes the whole file from one snapshot of the database, a few records at a time. When it
// fails the file has no end, so that no program opens it as a whole one.
func write(ctx context.Context, to io.Writer, db session, apps []string, answers map[string]exporting.Answer, now time.Time) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Whoever downloads slowly keeps the transaction waiting between two of its statements.
	if _, err := tx.ExecContext(ctx, `SELECT set_config('statement_timeout', '120000', true), set_config('idle_in_transaction_session_timeout', '120000', true)`); err != nil {
		return err
	}
	file := zip.NewWriter(to)
	is := contents{Apps: []string{}, At: now.UTC().Format(time.RFC3339), NotHere: NotHere(), Files: []part{}, Left: []leftOut{}}
	for _, app := range apps {
		name, _ := discovery.AppName(app)
		is.Apps = append(is.Apps, name)
		answer := answers[app]
		if answer.Nothing != "" {
			is.Left = append(is.Left, leftOut{name, "records", answer.Nothing})
		}
		for _, all := range []struct {
			lines map[string]exporting.Line
			table bool
		}{{answer.Kinds, false}, {answer.Tables, true}} {
			for _, of := range slices.Sorted(maps.Keys(all.lines)) {
				line, short := all.lines[of], of[strings.LastIndex(of, ":")+1:]
				if line.Out != "" {
					is.Left = append(is.Left, leftOut{name, short, line.Out})
					continue
				}
				from := source{of, line, all.table}
				there, err := from.isThere(ctx, tx)
				if err != nil {
					return err
				}
				if !there {
					is.Left = append(is.Left, leftOut{name, short, "this instance never stored any"})
					continue
				}
				one := part{File: app + "/" + short + ".json", App: name, Left: line.Left, Inside: []string{}}
				if one.Left == nil {
					one.Left = map[string]string{}
				}
				entry, err := file.CreateHeader(&zip.FileHeader{Name: one.File, Method: zip.Deflate, Modified: now})
				if err != nil {
					return err
				}
				if err = from.write(ctx, entry, tx, &one); err != nil {
					return fmt.Errorf("the records of %s: %w", of, err)
				}
				if err := file.Flush(); err != nil {
					return err
				}
				one.told()
				is.Files = append(is.Files, one)
			}
		}
	}
	entry, err := file.CreateHeader(&zip.FileHeader{Name: "contents.json", Method: zip.Deflate, Modified: now})
	if err != nil {
		return err
	}
	said := json.NewEncoder(entry)
	said.SetEscapeHTML(false)
	said.SetIndent("", "  ")
	if err := said.Encode(is); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return file.Close()
}

// source is one kind, or one table, and what is taken of it.
type source struct {
	name  string
	line  exporting.Line
	table bool
}

func (s source) isThere(ctx context.Context, tx *sql.Tx) (there bool, err error) {
	if !s.table {
		return true, nil
	}
	err = tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", s.name).Scan(&there)
	return there, err
}

// write writes the records as one list, each on a line of its own, and says in is what they were.
func (s source) write(ctx context.Context, to io.Writer, tx *sql.Tx, is *part) error {
	// The names of tables are the program's own (exporting.Register).
	query, args := `SELECT '', to_jsonb(one) FROM `+s.name+` one`, []any{}
	if !s.table {
		// Of each record the newest version. What was deleted has one that says no more than that.
		query, args = `SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = $1 ORDER BY id, "createdAt" DESC`, []any{s.name}
	}
	if _, err := tx.ExecContext(ctx, "DECLARE owners_file NO SCROLL CURSOR FOR "+query, args...); err != nil {
		return err
	}
	if _, err := io.WriteString(to, "["); err != nil {
		return err
	}
	for {
		records, read, err := s.next(ctx, tx, is)
		if err != nil {
			return err
		}
		for _, record := range records {
			between := ",\n"
			if is.Records == 0 {
				between = "\n"
			}
			if _, err := io.WriteString(to, between); err != nil {
				return err
			}
			if _, err := to.Write(record); err != nil {
				return err
			}
			is.Records++
		}
		if read < rowsAtATime {
			break
		}
	}
	if _, err := tx.ExecContext(ctx, "CLOSE owners_file"); err != nil {
		return err
	}
	_, err := io.WriteString(to, "\n]\n")
	return err
}

// next is what the file has of the next rows, and how many were read.
func (s source) next(ctx context.Context, tx *sql.Tx, is *part) (records [][]byte, read int, err error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("FETCH %d FROM owners_file", rowsAtATime))
	if err != nil {
		return nil, 0, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		read++
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, read, err
		}
		record, err := s.taken(id, data, is)
		if err != nil {
			return nil, read, err
		}
		if record != nil {
			records = append(records, record)
		}
	}
	return records, read, rows.Err()
}

// taken is a record as the file has it, and nil of one that it does not have: one person's own,
// one of another account, or one that was deleted.
func (s source) taken(id string, data []byte, is *part) ([]byte, error) {
	var row map[string]any
	in := json.NewDecoder(bytes.NewReader(data))
	in.UseNumber()
	if err := in.Decode(&row); err != nil {
		return nil, errors.New("a record is no JSON") // without what it says
	}
	account := s.line.Account
	if !s.table {
		if exporting.IsPersonal(s.name, row) {
			return nil, nil
		}
		row["id"], account = id, "accountId"
		if _, has := row[account]; !has && row["deleted"] == true {
			return nil, nil
		}
	}
	without := false
	switch of := row[account].(type) {
	case nil:
		without = true
	case string:
		if without = of == ""; !without && of != "self" && of != "v1:accounts:account:self" {
			return nil, nil
		}
	default:
		return nil, nil // it names something, and nobody can tell what
	}
	var out bytes.Buffer
	text := json.NewEncoder(&out)
	text.SetEscapeHTML(false)
	for _, field := range s.line.In {
		value, has := row[field]
		if !has {
			continue
		}
		if s.line.Whole[field] != "" {
			value = parsed(value)
		}
		value = is.shown(field, value)
		out.WriteString(map[bool]string{true: "{", false: ","}[out.Len() == 0])
		for i, part := range []any{field, value} {
			if err := text.Encode(part); err != nil {
				return nil, err
			}
			out.Truncate(out.Len() - 1) // the encoder ends with a line break
			if i == 0 {
				out.WriteByte(':')
			}
		}
	}
	if out.Len() == 0 {
		return nil, nil
	}
	out.WriteByte('}')
	if without {
		is.Without++
	}
	return out.Bytes(), nil
}

// parsed is a text that has an object or a list in it as that, and any other value as it is.
func parsed(value any) any {
	text, ok := value.(string)
	if !ok || !strings.HasPrefix(strings.TrimSpace(text), "{") && !strings.HasPrefix(strings.TrimSpace(text), "[") {
		return value
	}
	var inside any
	in := json.NewDecoder(strings.NewReader(text))
	in.UseNumber()
	if in.Decode(&inside) != nil || in.More() {
		return value
	}
	return inside
}

// told says at the end of Inside how many names are not in it.
func (p *part) told() {
	if more := len(p.hidden) - len(p.Inside); more > 0 {
		p.Inside = append(p.Inside, fmt.Sprintf("and %d more", more))
	}
}

// mostInside is how many names of a part contents.json has.
const mostInside = 100

// shown is a value without what has a hidden name in it, at any depth. The part keeps the name.
func (p *part) shown(of string, value any) any {
	switch value := value.(type) {
	case []any:
		for i := range value {
			value[i] = p.shown(of, value[i])
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(value)) {
			if !exporting.Hidden(name) {
				value[name] = p.shown(of+"."+name, value[name])
				continue
			}
			delete(value, name)
			if hidden := of + "." + name; !p.hidden[hidden] {
				if p.hidden == nil {
					p.hidden = map[string]bool{}
				}
				if p.hidden[hidden] = true; len(p.Inside) < mostInside {
					p.Inside = append(p.Inside, hidden)
				}
			}
		}
	}
	return value
}
