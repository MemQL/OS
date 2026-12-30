package main

// exporting_gate_test.go -- every kind and every table of an app by license says whether the Owner
// gets it in the file of its records, and so does every field and every column of one that is in.

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/erasing"
	"github.com/MemQL/OS/internal/exporting"
)

// stored is a kind or a table as it is declared: its fields, and those that hold a secret or its name.
type stored struct {
	app      string
	fields   []string
	secret   []string
	objects  []string // that have fields of their own
	personal bool
}

func TestEveryRecordOfAnAppByLicenseIsInTheOwnersFileOrSaysWhyNot(t *testing.T) {
	t.Setenv("MEMQL_DSL_PATH", "")
	if _, _, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]stored{}
	for name, kind := range nodes.All() {
		folder, _, _ := strings.Cut(kind.DeclaredIn, "/")
		app := auth.AppOfFolder(folder)
		if auth.Bundles()[app] == "" {
			continue
		}
		one := stored{app: app, fields: []string{"id"}, personal: memql.IsPersonal(name)}
		data, err := json.Marshal(kind)
		if err != nil {
			t.Fatal(err)
		}
		var declared struct {
			Schemas struct {
				Definition struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"definition"`
			} `json:"schemas"`
		}
		if err := json.Unmarshal(data, &declared); err != nil {
			t.Fatal(err)
		}
		for field, says := range declared.Schemas.Definition.Properties {
			one.fields = append(one.fields, field)
			if hasFields(says) {
				one.objects = append(one.objects, field)
			}
			if says["x-secret"] == true || says["x-secret-name"] == true {
				one.secret = append(one.secret, field)
			}
		}
		if len(one.fields) == 1 {
			t.Errorf("%s: its fields were not found", name)
		}
		kinds[name] = one
	}
	// Whose a table is, is said where the apps say what becomes of a person's rows.
	tables := map[string]stored{}
	columns, objects := columnsMadeIn(t, os.DirFS(repository))
	for app, answer := range erasing.Answers() {
		for table := range answer.Tables {
			if auth.Bundles()[app] != "" {
				tables[table] = stored{app: app, fields: columns[table], objects: objects[table]}
			}
		}
	}
	if len(kinds) < 20 || len(tables) < 20 {
		t.Fatalf("%d kinds and %d tables of apps by license were found", len(kinds), len(tables))
	}
	for _, problem := range notDecided(kinds, tables, exporting.Answers(), slices.Sorted(maps.Keys(auth.Bundles()))) {
		t.Error(problem)
	}
}

var namesASecret = regexp.MustCompile(`(?i)digest|hash|token|secret|fingerprint|credential|password|passcode`)

// hasFields says of a declared type whether a value of it has fields of its own, or a list of it.
func hasFields(declared map[string]any) bool {
	for _, choice := range []string{"anyOf", "oneOf"} {
		if kinds, _ := declared[choice].([]any); kinds != nil {
			return slices.ContainsFunc(kinds, func(kind any) bool { one, _ := kind.(map[string]any); return hasFields(one) })
		}
	}
	items, _ := declared["items"].(map[string]any)
	kind, said := declared["type"]
	return declared != nil && (!said || kind == "object" || items != nil && hasFields(items))
}

// notDecided names what an app stores and the file neither has nor leaves out, what it says of
// something that is not there, and what looks like a secret and is in.
func notDecided(kinds, tables map[string]stored, answers map[string]exporting.Answer, apps []string) (problems []string) {
	add := func(of, says string) { problems = append(problems, of+": "+says) }
	bundle := auth.Bundles()
	for _, app := range apps {
		if answer, said := answers[app]; !said {
			add(app, "it is by license, and does not say what the Owner gets of its records (internal/exporting)")
		} else if len(answer.Kinds)+len(answer.Tables) == 0 && strings.TrimSpace(answer.Nothing) == "" {
			add(app, "it names no record, and does not say why")
		}
	}
	for _, all := range []struct {
		stored map[string]stored
		lines  func(exporting.Answer) map[string]exporting.Line
		tables bool
	}{
		{kinds, func(a exporting.Answer) map[string]exporting.Line { return a.Kinds }, false},
		{tables, func(a exporting.Answer) map[string]exporting.Line { return a.Tables }, true},
	} {
		said := map[string]int{}
		for _, app := range slices.Sorted(maps.Keys(answers)) {
			lines := all.lines(answers[app])
			for _, name := range slices.Sorted(maps.Keys(lines)) {
				line, is := lines[name], all.stored[name]
				said[name]++
				if _, there := all.stored[name]; !there {
					add(name, "no app by license stores it")
					continue
				}
				if !all.tables && bundle[app] != bundle[is.app] {
					add(name, "it is said by "+app+", which comes with other apps than "+is.app)
				}
				if is.personal && !line.Personal {
					add(name, "it is personal, and its line does not say so")
				}
				if line.Out != "" {
					if len(line.In)+len(line.Left) > 0 {
						add(name, "it is left out as a whole, and names fields")
					}
					continue
				}
				if all.tables && line.Account == "" {
					add(name, "it does not say which column has the account")
				}
				for _, field := range is.objects {
					if slices.Contains(line.In, field) && line.Whole[field] == "" {
						add(name+"."+field, "it is an object and goes out whole, and nothing says why")
					}
				}
				for _, field := range slices.Sorted(maps.Keys(line.Whole)) {
					if !slices.Contains(line.In, field) || strings.TrimSpace(line.Whole[field]) == "" {
						add(name+"."+field, "it is named as whole and is not in the file, or without a word")
					}
				}
				for _, field := range line.In {
					if why := exporting.Internal[field]; why != "" {
						add(name+"."+field, "it is internal and in the file: "+why)
					}
					if namesASecret.MatchString(field) || slices.Contains(is.secret, field) {
						add(name+"."+field, "it looks like a secret, and is in the file")
					}
				}
				decided := slices.Concat(line.In, slices.Collect(maps.Keys(line.Left)))
				for _, field := range slices.Sorted(slices.Values(is.fields)) {
					if !slices.Contains(decided, field) {
						add(name+"."+field, "the file neither has it nor says why not")
					}
				}
				slices.Sort(decided)
				for i, field := range decided {
					if !slices.Contains(is.fields, field) {
						add(name+"."+field, "there is no such field")
					}
					if i > 0 && decided[i-1] == field {
						add(name+"."+field, "it is named twice")
					}
				}
				for _, field := range slices.Sorted(maps.Keys(line.Left)) {
					if strings.TrimSpace(line.Left[field]) == "" {
						add(name+"."+field, "it is left out without a word")
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(all.stored)) {
			if said[name] == 0 {
				add(name, "no app says whether the Owner gets it in the file of its records")
			} else if said[name] > 1 {
				add(name, "more than one app says it")
			}
		}
	}
	return problems
}

var (
	addsColumns = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?((?:[a-z_][a-z0-9_]*\.)?[a-z_][a-z0-9_]*)\s+(ADD\s+COLUMN[^;]*);`)
	addsColumn  = regexp.MustCompile(`(?i)ADD\s+COLUMN\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)\s+([a-z]+)`)
	noColumn    = regexp.MustCompile(`(?i)^(PRIMARY|FOREIGN|UNIQUE|CHECK|CONSTRAINT|EXCLUDE|LIKE)\b`)
	sqlComment  = regexp.MustCompile(`--[^\n]*`)
)

// columnsMadeIn are the columns of each table that a file of a program makes or adds to, and those
// of them that hold JSON.
func columnsMadeIn(t *testing.T, root fs.FS) (columns, objects map[string][]string) {
	t.Helper()
	columns, objects = map[string][]string{}, map[string][]string{}
	add := func(table, column, kind string) {
		table = strings.TrimPrefix(table, "public.")
		if !slices.Contains(columns[table], column) {
			columns[table] = append(columns[table], column)
			if strings.HasPrefix(strings.ToLower(kind), "json") {
				objects[table] = append(objects[table], column)
			}
		}
	}
	if err := fs.WalkDir(root, ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "node_modules" || name == "testdata" || name == "tests" || name == "scripts" || file != "." && strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if ext := path.Ext(file); ext != ".sql" && ext != ".go" || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		data, err := fs.ReadFile(root, file)
		text := sqlComment.ReplaceAllString(string(data), "")
		for _, at := range makesATable.FindAllStringSubmatchIndex(text, -1) {
			for _, part := range partsOf(text[at[1]:]) {
				if !noColumn.MatchString(part) {
					add(text[at[2]:at[3]], strings.Trim(strings.Fields(part)[0], `"`), strings.Fields(part + " -")[1])
				}
			}
		}
		for _, alter := range addsColumns.FindAllStringSubmatch(text, -1) {
			for _, one := range addsColumn.FindAllStringSubmatch(alter[2], -1) {
				add(alter[1], one[1], one[2])
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return columns, objects
}

// partsOf are the parts between the commas of a list, up to the bracket that ends it.
func partsOf(text string) (parts []string) {
	depth, from, quoted := 0, 0, false
	for i, c := range text {
		switch {
		case c == '\'':
			quoted = !quoted
		case quoted:
		case c == '(' || c == '[':
			depth++
		case c == ')' && depth == 0, c == ',' && depth == 0:
			if part := strings.TrimSpace(text[from:i]); part != "" {
				parts = append(parts, part)
			}
			if from = i + 1; c == ')' {
				return parts
			}
		case c == ')' || c == ']':
			depth--
		}
	}
	return parts
}

func TestWhatTheOwnersFileDoesNotDecideIsNamed(t *testing.T) {
	kinds := map[string]stored{"v1:notes:note": {app: "fleet", fields: []string{"id", "text", "sealed", "parts", "image"}, secret: []string{"sealed"}, objects: []string{"parts"}}}
	tables := map[string]stored{"notes_read": {app: "fleet", fields: []string{"account", "at"}}}
	whole := func(change func(note, read *exporting.Line)) map[string]exporting.Answer {
		note := exporting.Line{In: []string{"id", "text", "parts"}, Left: map[string]string{"sealed": "a secret", "image": "a program"}, Whole: map[string]string{"parts": "its pages"}}
		read := exporting.Line{In: []string{"account", "at"}, Account: "account"}
		change(&note, &read)
		return map[string]exporting.Answer{"fleet": {Kinds: map[string]exporting.Line{"v1:notes:note": note}, Tables: map[string]exporting.Line{"notes_read": read}}}
	}
	for what, tc := range map[string]struct {
		answers map[string]exporting.Answer
		want    []string
	}{
		"everything is decided": {whole(func(_, _ *exporting.Line) {}), nil},
		"a new field":           {whole(func(note, _ *exporting.Line) { note.In = []string{"id", "parts"} }), []string{"v1:notes:note.text: the file neither"}},
		"a secret is in": {whole(func(note, _ *exporting.Line) {
			note.In, note.Left = []string{"id", "text", "parts", "sealed"}, map[string]string{"image": "a program"}
		}), []string{"v1:notes:note.sealed: it looks like a secret"}},
		"a field that is not":      {whole(func(note, _ *exporting.Line) { note.In = append(note.In, "gone") }), []string{"v1:notes:note.gone: there is no such"}},
		"a field without a word":   {whole(func(note, _ *exporting.Line) { note.Left = map[string]string{"sealed": " ", "image": "a program"} }), []string{"v1:notes:note.sealed: it is left out without"}},
		"an object without a word": {whole(func(note, _ *exporting.Line) { note.Whole = nil }), []string{"v1:notes:note.parts: it is an object"}},
		"whole and not in":         {whole(func(note, _ *exporting.Line) { note.Whole["image"] = "x" }), []string{"v1:notes:note.image: it is named as whole"}},
		"something internal is in": {whole(func(note, _ *exporting.Line) { note.In = append(note.In, "image"); delete(note.Left, "image") }), []string{"v1:notes:note.image: it is internal"}},
		"no account":               {whole(func(_, read *exporting.Line) { read.Account = "" }), []string{"notes_read: it does not say which column"}},
		"left out and named":       {whole(func(_, read *exporting.Line) { read.Out = "counts" }), []string{"notes_read: it is left out as a whole"}},
		"nothing is said": {map[string]exporting.Answer{"fleet": {}}, []string{"fleet: it names no record",
			"v1:notes:note: no app says", "notes_read: no app says"}},
	} {
		got := notDecided(kinds, tables, tc.answers, []string{"fleet"})
		if len(got) != len(tc.want) {
			t.Errorf("%s: %q, want %q", what, got, tc.want)
			continue
		}
		for i := range got {
			if !strings.HasPrefix(got[i], tc.want[i]) {
				t.Errorf("%s: %q, want %q", what, got[i], tc.want[i])
			}
		}
	}
}
