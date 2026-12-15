package branding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
)

// rowsReader stands in for the instance's reader: it reads the Branding rows
// the catalog's own operations wrote, by concept and id, and answers with
// their fields without the id, as the reader may.
type rowsReader struct {
	rows *memoryRows
	err  error
}

func (r rowsReader) Get(_ context.Context, concept, id string) (app.Row, bool, error) {
	if r.err != nil {
		return app.Row{}, false, r.err
	}
	r.rows.mu.Lock()
	defer r.rows.mu.Unlock()
	row, ok := r.rows.rows[concept][id]
	if !ok {
		return app.Row{}, false, nil
	}
	fields := maps.Clone(row)
	delete(fields, "id")
	return app.Row{ID: id, Fields: fields}, true, nil
}

// Find answers with the rows of the concept whose field holds the value, as
// the reader does, in no particular order.
func (r rowsReader) Find(_ context.Context, concept, field, value string) ([]app.Row, error) {
	if r.err != nil {
		return nil, r.err
	}
	r.rows.mu.Lock()
	defer r.rows.mu.Unlock()
	var out []app.Row
	for id, row := range r.rows.rows[concept] {
		if v, ok := row[field].(string); ok && v == value {
			fields := maps.Clone(row)
			delete(fields, "id")
			out = append(out, app.Row{ID: id, Fields: fields})
		}
	}
	return out, nil
}

var (
	harborLight = map[string]any{"background": "#f7f9fc", "text": "#101828", "accent": "#1d4ed8", "onAccent": "#ffffff"}
	harborDark  = map[string]any{"background": "#0b1220", "text": "#e6eaf2", "accent": "#7aa2ff", "onAccent": "#0b1220"}
)

// newKit makes a kit named name in the catalog's account, through the
// catalog's own operation.
func (c *catalog) newKit(t *testing.T, name string) kit {
	t.Helper()
	made, err := c.create(map[string]any{"accountId": c.starter.AccountID, "name": name, "light": harborLight, "dark": harborDark})
	if err != nil {
		t.Fatal(err)
	}
	return made[0]
}

// choose makes k the account's default, through the catalog's own operation.
func (c *catalog) choose(t *testing.T, k kit) {
	t.Helper()
	if _, err := c.selectDefault(map[string]any{"accountId": c.starter.AccountID, "kitId": k.ID, "expectedDefaultId": c.selected}); err != nil {
		t.Fatal(err)
	}
}

// give uploads a mark of kind and mode to k and returns the kit after it.
func (c *catalog) give(t *testing.T, k kit, kind, mode string, data []byte) kit {
	t.Helper()
	return c.mustUpload(t, k.ID, k.Revision, map[string]any{"kind": kind, "mode": mode, "description": "Mark"}, data)
}

func publicService(rows *memoryRows, files *memoryFiles) *service {
	s := &service{reader: rowsReader{rows: rows}}
	if files != nil {
		s.files = files
	}
	return s
}

// largeSVG is an SVG of exactly n bytes.
func largeSVG(t *testing.T, n int) []byte {
	t.Helper()
	head, tail := `<svg `+svgNS+` viewBox="0 0 64 64"><path d="M0 0h1v1z`, `"/></svg>`
	pad := n - len(head) - len(tail)
	if pad < 0 {
		t.Fatal("too small")
	}
	return []byte(head + strings.Repeat(" ", pad) + tail)
}

func TestPublicDefaultOfAChosenKit(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	symbol := svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)
	k := c.give(t, c.newKit(t, "Harbor"), "symbol", "any", symbol)
	c.choose(t, k)
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), "self")
	if err != nil || !ok {
		t.Fatalf("ok %v, err %v", ok, err)
	}
	want := `{"name":"Harbor","light":{"background":"#f7f9fc","text":"#101828","accent":"#1d4ed8","onAccent":"#ffffff"},"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"},"mark":{"mediaType":"image/svg+xml","data":"` + b64(symbol) + `"}}`
	if string(doc) != want {
		t.Fatalf("got  %s\nwant %s", doc, want)
	}
}

func TestPublicDefaultWithNoChoice(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.newKit(t, "Harbor")
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
	if doc != nil || ok || err != nil {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultOfAKitThatCannotBeShown(t *testing.T) {
	const other = "v1:accounts:account:other"
	for _, tc := range []struct {
		name  string
		setUp func(t *testing.T, c *catalog, rows *memoryRows)
	}{
		{"an archived kit", func(t *testing.T, c *catalog, rows *memoryRows) {
			k := c.newKit(t, "Harbor")
			c.choose(t, k)
			c.choose(t, c.newKit(t, "Example"))
			if _, err := c.remove(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision}); err != nil {
				t.Fatal(err)
			}
			rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": testAccount, "kitId": k.ID})
		}},
		{"a missing kit", func(t *testing.T, c *catalog, rows *memoryRows) {
			rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": testAccount, "kitId": kitConcept + ":gone"})
		}},
		{"a kit of another account", func(t *testing.T, _ *catalog, rows *memoryRows) {
			theirs, _, _ := newTestCatalog(t, other)
			theirs.rows = rows
			k := theirs.newKit(t, "Harbor")
			rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": testAccount, "kitId": k.ID})
		}},
		{"a default row of another account", func(t *testing.T, c *catalog, rows *memoryRows) {
			k := c.newKit(t, "Harbor")
			rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": other, "kitId": k.ID})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rows, files := newTestCatalog(t, testAccount)
			tc.setUp(t, c, rows)
			doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
			if doc != nil || ok || err != nil {
				t.Fatalf("got %s, %v, %v", doc, ok, err)
			}
		})
	}
}

func TestPublicDefaultKeepsToItsAccount(t *testing.T) {
	const other = "v1:accounts:account:other"
	mine, rows, files := newTestCatalog(t, testAccount)
	theirs := &catalog{ctx: t.Context(), rows: rows, files: files, hold: &testGate{}, starter: starterKit(other, "Example")}
	if err := theirs.loadDefault(); err != nil {
		t.Fatal(err)
	}
	theirs.choose(t, theirs.newKit(t, "Harbor"))
	s := publicService(rows, files)
	if doc, ok, err := s.PublicDefault(context.Background(), testAccount); doc != nil || ok || err != nil {
		t.Fatalf("account A read B's kit: %s, %v, %v", doc, ok, err)
	}
	mine.choose(t, mine.newKit(t, "Example"))
	doc, ok, err := s.PublicDefault(context.Background(), testAccount)
	if err != nil || !ok || !strings.HasPrefix(string(doc), `{"name":"Example",`) {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
	doc, ok, err = s.PublicDefault(context.Background(), other)
	if err != nil || !ok || !strings.HasPrefix(string(doc), `{"name":"Harbor",`) {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultColoursAsStored(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	var got struct{ Light, Dark map[string]any }
	if err := json.Unmarshal(doc, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Light, harborLight) || !reflect.DeepEqual(got.Dark, harborDark) {
		t.Errorf("the colours are not as stored: %s", doc)
	}
}

func TestPublicDefaultPicksTheMark(t *testing.T) {
	svg := func(body string) []byte { return svgDoc("0 0 64 64", body) }
	symbol, logo, icon := svg(`<path d="M0 0h1v1z"/>`), svg(`<path d="M0 0h2v2z"/>`), svg(`<path d="M0 0h3v3z"/>`)
	wordmark := svgDoc("0 0 120 40", `<path d="M0 0h4v4z"/>`)
	pngIcon := encodePNG(t, 1024, 1024)
	if len(pngIcon) > 65536 {
		t.Fatalf("the PNG icon is %d bytes, over the limit", len(pngIcon))
	}
	small := svg(`<path d="M0 0h5v5z"/>`)
	large := largeSVG(t, 70000)
	type upload struct {
		kind, mode string
		data       []byte
	}
	for _, tc := range []struct {
		name      string
		uploads   []upload
		lose      []byte // a file taken from the store after the uploads
		wantType  string
		wantBytes []byte
	}{
		{"only a wordmark", []upload{{"wordmark", "any", wordmark}}, nil, "", nil},
		{"a logo and a symbol", []upload{{"logo", "any", logo}, {"symbol", "any", symbol}}, nil, "image/svg+xml", symbol},
		{"a symbol for light and an icon", []upload{{"symbol", "light", symbol}, {"icon", "any", icon}}, nil, "image/svg+xml", icon},
		{"a symbol too large and a logo", []upload{{"symbol", "any", large}, {"logo", "any", small}}, nil, "image/svg+xml", small},
		{"a symbol whose file is gone", []upload{{"symbol", "any", symbol}}, symbol, "", nil},
		{"a png icon", []upload{{"icon", "any", pngIcon}}, nil, "image/png", pngIcon},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rows, files := newTestCatalog(t, testAccount)
			k := c.newKit(t, "Harbor")
			for _, u := range tc.uploads {
				k = c.give(t, k, u.kind, u.mode, u.data)
			}
			c.choose(t, k)
			if tc.lose != nil {
				files.mu.Lock()
				delete(files.files, originalKey(testAccount, sum(tc.lose)))
				files.mu.Unlock()
			}
			doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if tc.wantType == "" {
				if bytes.Contains(doc, []byte(`"mark"`)) {
					t.Fatalf("expected no mark: %s", doc)
				}
				return
			}
			want := `"mark":{"mediaType":"` + tc.wantType + `","data":"` + b64(tc.wantBytes) + `"}}`
			if !strings.HasSuffix(string(doc), want) {
				t.Fatalf("expected the mark %s, got %.300s", tc.wantType, doc)
			}
		})
	}
}

func TestPublicDefaultNeedsNoSession(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.give(t, c.newKit(t, "Harbor"), "symbol", "any", svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)))
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
	if err != nil || !ok || !bytes.Contains(doc, []byte(`"mark"`)) {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultRefusesAMalformedAccount(t *testing.T) {
	s := publicService(newMemoryRows(), newMemoryFiles())
	for _, bad := range []string{"", "self ", "v1:deployables:site:self", testAccount + ":other"} {
		doc, ok, err := s.PublicDefault(context.Background(), bad)
		if !errors.Is(err, memql.ErrInvalidArgument) || ok || doc != nil {
			t.Errorf("%q: %s, %v, %v", bad, doc, ok, err)
		}
	}
}

func TestPublicDefaultWhenAReadFails(t *testing.T) {
	failure := errors.New("storage unavailable")
	s := &service{reader: rowsReader{rows: newMemoryRows(), err: failure}}
	doc, ok, err := s.PublicDefault(context.Background(), testAccount)
	if !errors.Is(err, failure) || ok || doc != nil {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultWithoutAReader(t *testing.T) {
	doc, ok, err := (&service{}).PublicDefault(context.Background(), testAccount)
	if err == nil || !strings.Contains(err.Error(), "reader") || ok || doc != nil {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
	c, rows, _ := newTestCatalog(t, testAccount)
	c.choose(t, c.give(t, c.newKit(t, "Harbor"), "symbol", "any", svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)))
	doc, ok, err = publicService(rows, nil).PublicDefault(context.Background(), testAccount)
	if err != nil || !ok || bytes.Contains(doc, []byte(`"mark"`)) {
		t.Fatalf("with no file store: %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultOfAKitWithALongName(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	name := strings.Repeat("Harbor ", 28) + "Harb" // 200 characters
	if len([]rune(name)) != 200 {
		t.Fatalf("the name is %d characters", len([]rune(name)))
	}
	c.choose(t, c.newKit(t, name))
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
	if err != nil || !ok {
		t.Fatalf("ok %v, err %v", ok, err)
	}
	var got struct{ Name string }
	if err := json.Unmarshal(doc, &got); err != nil || got.Name != name {
		t.Fatalf("the name came back as %q (%v)", got.Name, err)
	}
}

func TestPublicDefaultOfAKitItsOwnChecksRefuse(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	k := c.newKit(t, "Harbor")
	c.choose(t, k)
	row := maps.Clone(rows.rows[kitConcept][k.ID])
	light := maps.Clone(row["light"].(map[string]any))
	light["accent"] = "blue"
	row["light"] = light
	rows.put(kitConcept, k.ID, row)
	doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
	if err == nil || ok || doc != nil {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}

func TestPublicDefaultOfADefaultRowWithAMalformedKitID(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	for _, bad := range []string{"", kitConcept + ":", "v1:branding:brandKit:a:b", " padded"} {
		rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": testAccount, "kitId": bad})
		doc, ok, err := publicService(rows, files).PublicDefault(context.Background(), testAccount)
		if err == nil || ok || doc != nil {
			t.Errorf("kit id %q: got %s, %v, %v", bad, doc, ok, err)
		}
	}
}

// renamingReader answers a read of the default row with a row under another
// id, as a reader that matched loosely would.
type renamingReader struct{ rowsReader }

func (r renamingReader) Get(ctx context.Context, concept, id string) (app.Row, bool, error) {
	row, found, err := r.rowsReader.Get(ctx, concept, id)
	if concept == defaultConcept && found {
		row.ID = defaultConcept + ":other"
	}
	return row, found, err
}

func TestPublicDefaultOfADefaultRowUnderAnotherID(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	s := publicService(rows, files)
	s.reader = renamingReader{rowsReader{rows: rows}}
	doc, ok, err := s.PublicDefault(context.Background(), testAccount)
	if doc != nil || ok || err != nil {
		t.Fatalf("got %s, %v, %v", doc, ok, err)
	}
}
