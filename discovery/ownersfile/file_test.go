package ownersfile

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/exporting"
	_ "github.com/MemQL/OS/pipelines" // it has a kind that is personal
)

// stored is a database with these rows, by the kind or the table. It answers what write asks.
type stored struct {
	rows   map[string][][2]string // id and JSON
	breaks string                 // of this one a read fails after the first rows
	mu     sync.Mutex
	open   string
	left   [][2]string
	most   int // the most rows that were given at once
	begun  driver.TxOptions
	waits  chan struct{} // closed when a file is begun, which then waits until it is cut
}

func (s *stored) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (*stored) Driver() driver.Driver                          { return nil }
func (*stored) Close() error                                   { return nil }
func (*stored) Prepare(string) (driver.Stmt, error)            { return nil, errors.New("not used") }
func (*stored) Begin() (driver.Tx, error)                      { return nil, errors.New("not used") }
func (*stored) Commit() error                                  { return nil }
func (*stored) Rollback() error                                { return nil }
func (s *stored) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	if s.waits != nil {
		close(s.waits)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s.begun = options
	return s, nil
}

func (s *stored) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(query, "DECLARE") {
		if s.open != "" {
			return nil, errors.New("a cursor is open")
		}
		if len(args) > 0 {
			s.open = args[0].Value.(string)
		} else {
			s.open = strings.Fields(query[strings.Index(query, " FROM ")+6:])[0]
		}
		s.left = s.rows[s.open]
	}
	if strings.HasPrefix(query, "CLOSE") {
		s.open = ""
	}
	return driver.RowsAffected(0), nil
}

func (s *stored) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.Contains(query, "to_regclass") {
		_, there := s.rows[args[0].Value.(string)]
		return &given{rows: [][]driver.Value{{there}}, columns: 1}, nil
	}
	var n int
	if _, err := fmt.Sscanf(query, "FETCH %d FROM", &n); err != nil {
		return nil, err
	}
	out := &given{columns: 2}
	for len(s.left) > 0 && len(out.rows) < n {
		out.rows = append(out.rows, []driver.Value{s.left[0][0], []byte(s.left[0][1])})
		s.left = s.left[1:]
	}
	if s.most = max(s.most, len(out.rows)); s.open == s.breaks && len(out.rows) < n {
		return nil, errors.New("the database went away")
	}
	return out, nil
}

type given struct {
	rows    [][]driver.Value
	columns int
}

func (g *given) Columns() []string { return make([]string, g.columns) }
func (*given) Close() error        { return nil }
func (g *given) Next(to []driver.Value) error {
	if len(g.rows) == 0 {
		return io.EOF
	}
	copy(to, g.rows[0])
	g.rows = g.rows[1:]
	return nil
}

var notes = map[string]exporting.Answer{
	"letters": {
		Kinds: map[string]exporting.Line{
			"v1:letters:letter": {In: []string{"id", "accountId", "subject", "parts"}, Left: map[string]string{"sealed": "a secret"}, Whole: map[string]string{"parts": "its pages"}},
			"v1:letters:draft":  {Out: "one person's", Personal: true},
		},
		Tables: map[string]exporting.Line{
			"letters_sent":  {Account: "account_id", In: []string{"account_id", "count"}, Left: map[string]string{"digest": "a mark"}},
			"letters_never": {Account: "account_id", In: []string{"account_id"}},
		},
	},
	"stamps": {Nothing: "it stores nothing"},
}

func opened(t *testing.T, data []byte) map[string]string {
	t.Helper()
	file, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, one := range file.File {
		in, err := one.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		files[one.Name] = string(text)
	}
	return files
}

func TestTheFileHasWhatTheAppsSayAndNothingElse(t *testing.T) {
	db := &stored{rows: map[string][][2]string{
		"v1:letters:letter": {
			{"v1:letters:letter:a", `{"id":"a","accountId":"v1:accounts:account:self","subject":"Tea & <cake>","sealed":"hidden-1","new":"hidden-2","big":12345678901234567890}`},
			{"v1:letters:letter:b", `{"accountId":"v1:accounts:account:other","subject":"hidden-3"}`},
			{"v1:letters:letter:c", `{"id":"c","deleted":true}`},
			{"v1:letters:letter:d", `{"accountId":"self","subject":null,"deleted":true}`},
			{"v1:letters:letter:e", `{"subject":"nobody's"}`},
			{"v1:letters:letter:f", `{"accountId":"","subject":"nobody's too"}`},
			{"v1:letters:letter:g", `{"accountId":7,"subject":"hidden-6"}`},
			{"v1:letters:letter:h", `{"accountId":["self"],"subject":"hidden-7"}`},
			{"v1:letters:letter:i", `{"accountId":"self","parts":[{"page":1,"apiKey":"hidden-8","bundleRef":"hidden-9","image":"a cat","archive":"2026","writer":"Ana","keyboard":{"accessToken":"hidden-10","of":12345678901234567890}}]}`},
			{"v1:letters:letter:j", `{"accountId":"self","parts":"{\"page\":2,\"KEY_ID\":\"hidden-11\"}"}`},
		},
		"v1:letters:draft": {{"v1:letters:draft:a", `{"text":"hidden-4"}`}},
		"letters_sent":     {{"", `{"account_id":"self","count":12345678901234567890,"digest":"hidden-5"}`}, {"", `{"account_id":"other","count":2}`}},
	}}
	var out bytes.Buffer
	if err := write(t.Context(), &out, sql.OpenDB(db), []string{"letters", "stamps"}, notes, time.Date(2027, 3, 10, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	files := opened(t, out.Bytes())
	for name, want := range map[string]string{
		"letters/letter.json": "[\n" + `{"id":"v1:letters:letter:a","accountId":"v1:accounts:account:self","subject":"Tea & <cake>"}` + ",\n" +
			`{"id":"v1:letters:letter:d","accountId":"self","subject":null}` + ",\n" +
			`{"id":"v1:letters:letter:e","subject":"nobody's"}` + ",\n" + `{"id":"v1:letters:letter:f","accountId":"","subject":"nobody's too"}` + ",\n" +
			`{"id":"v1:letters:letter:i","accountId":"self","parts":[{"archive":"2026","image":"a cat","keyboard":{"of":12345678901234567890},"page":1,"writer":"Ana"}]}` + ",\n" +
			`{"id":"v1:letters:letter:j","accountId":"self","parts":{"page":2}}` + "\n]\n",
		"letters/letters_sent.json": "[\n" + `{"account_id":"self","count":12345678901234567890}` + "\n]\n",
	} {
		if files[name] != want {
			t.Errorf("%s: %q", name, files[name])
		}
	}
	if len(files) != 3 {
		t.Errorf("the file has %d parts", len(files))
	}
	for name, text := range files {
		if !json.Valid([]byte(text)) || strings.Contains(text, "hidden") {
			t.Errorf("%s: %s", name, text)
		}
	}
	var is contents
	if err := json.Unmarshal([]byte(files["contents.json"]), &is); err != nil {
		t.Fatal(err)
	}
	if is.At != "2027-03-10T09:00:00Z" || len(is.Files) != 2 || is.Files[0].Records != 6 || is.Files[0].Without != 2 || is.Files[1].Without != 0 ||
		!slices.Equal(is.Files[0].Inside, []string{"parts.apiKey", "parts.bundleRef", "parts.keyboard.accessToken", "parts.KEY_ID"}) || is.Files[0].Left["sealed"] != "a secret" || is.Files[1].Records != 1 {
		t.Errorf("the contents say %+v", is)
	}
	if want := []leftOut{{"letters", "draft", "one person's"}, {"letters", "letters_never", "this instance never stored any"}, {"stamps", "records", "it stores nothing"}}; !slices.Equal(is.Left, want) {
		t.Errorf("left out: %+v", is.Left)
	}
	for _, says := range []string{exporting.NothingPersonal, exporting.NoUploads, exporting.NoOtherAccounts} {
		if !slices.Contains(is.NotHere, says) {
			t.Errorf("the contents do not say %q", says)
		}
	}
	if !db.begun.ReadOnly || sql.IsolationLevel(db.begun.Isolation) != sql.LevelRepeatableRead {
		t.Errorf("read in %+v", db.begun)
	}
}

func TestTheFileIsReadAFewRecordsAtATimeAndABrokenOneHasNoEnd(t *testing.T) {
	db := &stored{rows: map[string][][2]string{}}
	const all = 20*rowsAtATime + 7
	for i := range all {
		db.rows["v1:letters:letter"] = append(db.rows["v1:letters:letter"], [2]string{fmt.Sprint(i), fmt.Sprintf(`{"subject":"%x"}`, sha256.Sum256([]byte{byte(i), byte(i >> 8)}))})
	}
	var out bytes.Buffer
	if err := write(t.Context(), &out, sql.OpenDB(db), []string{"letters"}, notes, time.Now()); err != nil {
		t.Fatal(err)
	}
	var letters []map[string]any
	if err := json.Unmarshal([]byte(opened(t, out.Bytes())["letters/letter.json"]), &letters); err != nil || len(letters) != all || db.most != rowsAtATime {
		t.Errorf("%v: %d letters, at most %d at a time", err, len(letters), db.most)
	}
	out.Reset()
	db.breaks, db.open = "v1:letters:letter", ""
	if err := write(t.Context(), &out, sql.OpenDB(db), []string{"letters"}, notes, time.Now()); err == nil {
		t.Error("a read that failed is not told")
	}
	if _, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len())); err == nil || out.Len() == 0 {
		t.Errorf("half a file of %d bytes opens as a whole one", out.Len())
	}
}

// Nobody gets another person's own records, whatever the line of their kind says, and the file
// does not say that there were some.
func TestWhatIsOnePersonsOwnIsNeverInTheFile(t *testing.T) {
	t.Setenv("MEMQL_DSL_PATH", "")
	if _, _, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	const kind = "v1:pipelines:sourceCredential"
	db := &stored{rows: map[string][][2]string{kind: {{kind + ":a", `{"ownerUserId":"somebody","label":"theirs"}`}}}}
	answers := map[string]exporting.Answer{"letters": {Kinds: map[string]exporting.Line{kind: {In: []string{"id", "label"}}}}}
	var out bytes.Buffer
	if err := write(t.Context(), &out, sql.OpenDB(db), []string{"letters"}, answers, time.Now()); err != nil {
		t.Fatal(err)
	}
	files := opened(t, out.Bytes())
	if files["letters/sourceCredential.json"] != "[\n]\n" || !strings.Contains(files["contents.json"], `"records": 0`) {
		t.Errorf("%q", files)
	}
}

func TestManyNamesThatAreTakenOutAreCounted(t *testing.T) {
	is, inside := part{Inside: []string{}}, map[string]any{}
	for i := range mostInside + 7 {
		inside[fmt.Sprintf("token%03d", i)] = i
	}
	for range 2 { // of a second record with the same names nothing is counted again
		is.shown("parts", maps.Clone(inside))
	}
	is.told()
	if len(is.Inside) != mostInside+1 || is.Inside[mostInside] != "and 7 more" || is.Inside[0] != "parts.token000" {
		t.Errorf("%d names, and at last %q", len(is.Inside), is.Inside[len(is.Inside)-1])
	}
}
