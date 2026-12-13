package branding

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/filestore"
)

// memoryRows stands in for the engine behind the catalog: the Branding rows
// by concept and id, written only by a named mutation that carries the permit
// the write guard asks for. A revision row is written once, as the guard
// keeps it.
type memoryRows struct {
	mu     sync.Mutex
	rows   map[string]map[string]map[string]any
	writes []string
}

func newMemoryRows() *memoryRows {
	return &memoryRows{rows: map[string]map[string]map[string]any{kitConcept: {}, defaultConcept: {}, versionConcept: {}}}
}

var mutationRow = map[string]struct{ concept, idArg string }{
	"saveBrandKit":        {kitConcept, "kitId"},
	"saveBrandDefault":    {defaultConcept, "defaultId"},
	"saveBrandKitVersion": {versionConcept, "versionId"},
}

func (m *memoryRows) put(concept, id string, row map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := maps.Clone(row)
	stored["id"] = id
	m.rows[concept][id] = stored
}

func (m *memoryRows) written() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.writes...)
}

func (m *memoryRows) write(ctx context.Context, mutation string, args map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := mutationRow[mutation]
	if !ok {
		return fmt.Errorf("unexpected mutation %s", mutation)
	}
	id := text(args, target.idArg)
	p, ok := ctx.Value(permitKey{}).(permit)
	if !ok || p.mutation != mutation || p.id != id || p.account != text(args, "accountId") {
		return fmt.Errorf("%s of %s without its permit", mutation, id)
	}
	if _, exists := m.rows[target.concept][id]; exists && target.concept == versionConcept {
		return fmt.Errorf("revision %s written twice", id)
	}
	row := maps.Clone(args)
	delete(row, target.idArg)
	row["id"] = id
	m.rows[target.concept][id] = row
	m.writes = append(m.writes, mutation+" "+id)
	return nil
}

func (m *memoryRows) read(_ context.Context, query string, args map[string]any) ([]map[string]any, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	account := text(args, "accountId")
	match := func(concept, id string) []map[string]any {
		if row, ok := m.rows[concept][id]; ok && text(row, "accountId") == account {
			return []map[string]any{maps.Clone(row)}
		}
		return nil
	}
	switch query {
	case "storedBrandKit":
		return match(kitConcept, text(args, "kitId")), "", nil
	case "storedBrandDefault":
		return match(defaultConcept, text(args, "defaultId")), "", nil
	case "storedBrandKitVersion":
		return match(versionConcept, text(args, "versionId")), "", nil
	case "storedAccountKits":
		var out []map[string]any
		for _, row := range m.rows[kitConcept] {
			if text(row, "accountId") == account {
				out = append(out, maps.Clone(row))
			}
		}
		return out, "", nil
	}
	return nil, "", fmt.Errorf("unexpected query %s", query)
}

// memoryFiles keeps files as the instance's store does: once per key, and a
// different value under a used key is refused.
type memoryFiles struct {
	mu    sync.Mutex
	files map[string][]byte
	puts  int
}

func newMemoryFiles() *memoryFiles { return &memoryFiles{files: map[string][]byte{}} }

func (f *memoryFiles) PutImmutable(_ context.Context, key string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	if !filestore.ValidKey(key) || !strings.HasPrefix(key, "branding/") {
		return fmt.Errorf("key %q outside the app's prefix", key)
	}
	if prior, ok := f.files[key]; ok {
		if !bytes.Equal(prior, data) {
			return filestore.ErrKeyConflict
		}
		return nil
	}
	f.files[key] = bytes.Clone(data)
	return nil
}

func (f *memoryFiles) ReadWithLimit(_ context.Context, key string, limit int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", filestore.ErrNotFound, key)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is over the read limit", key)
	}
	return bytes.Clone(data), nil
}

func (f *memoryFiles) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.files))
}

// originals are the keys of the originals stored, without the outputs made
// from them.
func (f *memoryFiles) originals() []string {
	var out []string
	for _, key := range f.keys() {
		if strings.Contains(key, "/originals/") {
			out = append(out, key)
		}
	}
	return out
}

// putCount is how many files were put, whether new or the same again.
func (f *memoryFiles) putCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts
}

// testGate stands in for the account's gate hold.
type testGate struct{ err error }

func (g *testGate) Verify(context.Context) error { return g.err }
