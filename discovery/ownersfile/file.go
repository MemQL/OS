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
	"github.com/MemQL/OS/internal/nodedb"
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
		File    string            `json:"file"`
		App     string            `json:"app"`
		Records int               `json:"records"`
		Left    map[string]string `json:"leftOut"` // a field, and why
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

// write writes the whole file from one snapshot of the database, a few records at a time. When it
// fails the file has no end, so that no program opens it as a whole one.
func write(ctx context.Context, to io.Writer, db nodedb.DB, apps []string, answers map[string]exporting.Answer, now time.Time) error {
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
				one := part{File: app + "/" + short + ".json", App: name, Left: line.Left}
				if one.Left == nil {
					one.Left = map[string]string{}
				}
				entry, err := file.CreateHeader(&zip.FileHeader{Name: one.File, Method: zip.Deflate, Modified: now})
				if err != nil {
					return err
				}
				if one.Records, err = from.write(ctx, entry, tx); err != nil {
					return fmt.Errorf("the records of %s: %w", of, err)
				}
				if err := file.Flush(); err != nil {
					return err
				}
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

// write writes the records as one list, each on a line of its own, and counts them.
func (s source) write(ctx context.Context, to io.Writer, tx *sql.Tx) (count int, err error) {
	// The names of tables are the program's own (exporting.Register).
	query, args := `SELECT '', to_jsonb(one) FROM `+s.name+` one`, []any{}
	if !s.table {
		// Of each record the newest version. What was deleted has one that says no more than that.
		query, args = `SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = $1 ORDER BY id, "createdAt" DESC`, []any{s.name}
	}
	if _, err := tx.ExecContext(ctx, "DECLARE owners_file NO SCROLL CURSOR FOR "+query, args...); err != nil {
		return 0, err
	}
	if _, err := io.WriteString(to, "["); err != nil {
		return 0, err
	}
	for {
		records, read, err := s.next(ctx, tx)
		if err != nil {
			return count, err
		}
		for _, record := range records {
			between := ",\n"
			if count == 0 {
				between = "\n"
			}
			if _, err := io.WriteString(to, between); err != nil {
				return count, err
			}
			if _, err := to.Write(record); err != nil {
				return count, err
			}
			count++
		}
		if read < rowsAtATime {
			break
		}
	}
	if _, err := tx.ExecContext(ctx, "CLOSE owners_file"); err != nil {
		return count, err
	}
	_, err = io.WriteString(to, "\n]\n")
	return count, err
}

// next is what the file has of the next rows, and how many were read.
func (s source) next(ctx context.Context, tx *sql.Tx) (records [][]byte, read int, err error) {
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
		record, err := s.taken(id, data)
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
func (s source) taken(id string, data []byte) ([]byte, error) {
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
	if of, _ := row[account].(string); of != "" && of != "self" && of != "v1:accounts:account:self" {
		return nil, nil
	}
	var out bytes.Buffer
	text := json.NewEncoder(&out)
	text.SetEscapeHTML(false)
	for _, field := range s.line.In {
		value, has := row[field]
		if !has {
			continue
		}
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
	return out.Bytes(), nil
}
