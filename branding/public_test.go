package branding

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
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
