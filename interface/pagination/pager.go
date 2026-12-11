// Package pagination retains the ordered pages of an on-demand read.
package pagination

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/internal/snapshotjson"
	"github.com/MemQL/OS/interface/loading"
)

// Page is one server response in server order. An empty NextCursor marks the
// end, even when the response contains a full page of rows.
type Page[T any] struct {
	Rows       []T
	NextCursor string
}

// Snapshot holds the loaded rows and the status of the latest page request.
type Snapshot[T any] struct {
	Rows      []T
	Loading   bool
	Exhausted bool
	Err       error
	end       *pageEnd
	withheld  bool
	scope     *access.Scope
}

// MarshalJSON withholds rows after a failure until the next page is validated.
func (s Snapshot[T]) MarshalJSON() ([]byte, error) {
	type plain Snapshot[T]
	return snapshotjson.Marshal(plain(s), s.Err != nil || s.withheld, s.scope)
}

// Each successful continuation has its own identity, even when two queries
// receive the same cursor or an empty page leaves the row count unchanged.
type pageEnd struct{ cursor string }

// A Pager belongs to one query in one session. Retain it when a caller
// closes. Use a separate pager when the caller, effective permissions, filter
// or order changes. A continuation only validates the next page. For a
// protected query, pass the same access scope on every page request.
type Pager[T any, ID comparable] struct {
	read *loading.Loader[string, Page[T]]
	id   func(T) ID

	mu        sync.Mutex
	bound     bool // The first page fixes the scope for the whole query.
	scope     *access.Scope
	rows      []T
	seenIDs   map[ID]struct{}
	cursors   map[string]struct{}
	end       *pageEnd
	pending   chan struct{}
	admitted  chan struct{} // Closed once the loader is observing the caller's context.
	exhausted bool
	err       error
	withheld  bool // Keep the last failure in effect while a new page is pending.
}

// New creates a pager for fetch, which accepts an empty cursor for the first
// page and a server-issued cursor thereafter. id must return a stable unique
// key per record. Overlapping pages retain the first occurrence in server order.
func New[T any, ID comparable](fetch func(context.Context, string) (Page[T], error), id func(T) ID) *Pager[T, ID] {
	return &Pager[T, ID]{
		read:    loading.New(fetch),
		id:      id,
		seenIDs: make(map[ID]struct{}),
		cursors: make(map[string]struct{}),
	}
}

// Snapshot returns a copy of the row slice. Treat the records as immutable.
func (p *Pager[T, ID]) Snapshot() Snapshot[T] {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retired() {
		return Snapshot[T]{Err: context.Canceled, scope: p.scope}
	}
	return Snapshot[T]{
		Rows:      slices.Clone(p.rows),
		Loading:   p.pending != nil,
		Exhausted: p.exhausted,
		Err:       p.err,
		end:       p.end,
		withheld:  p.withheld,
		scope:     p.scope,
	}
}

// Feedback observes page requests. Changed signals when an idle pager starts
// a read or a pending page publishes its rows or error. An exhausted pager
// has no further requests to observe.
func (p *Pager[T, ID]) Feedback() loading.Feedback {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exhausted || p.retired() {
		return loading.Feedback{}
	}
	if p.pending == nil {
		return p.read.Feedback()
	}
	select {
	case <-p.admitted:
	default:
		return loading.Feedback{Changed: p.admitted}
	}
	f := p.read.Feedback()
	if p.end != nil && f.WhenSlow == loading.InitialLoad {
		f.WhenSlow = loading.NextPage
	}
	f.Changed = p.pending
	return f
}

// Open loads the first page if needed. Reopening a loaded pager keeps its
// current rows and cursor.
func (p *Pager[T, ID]) Open(ctx context.Context) <-chan struct{} {
	return p.load(ctx, true, nil)
}

// Next requests one page, starting with the first. Overlapping calls share a
// request and its completion channel. The context that starts the fetch controls
// its lifetime. After a failure, call Next again to retry the same cursor.
func (p *Pager[T, ID]) Next(ctx context.Context) <-chan struct{} {
	return p.load(ctx, false, nil)
}

func (p *Pager[T, ID]) load(ctx context.Context, firstOnly bool, observed *pageEnd) <-chan struct{} {
	scope := access.FromContext(ctx)
	closed := ctx.Done()
	p.mu.Lock()
	select {
	case <-closed:
		p.mu.Unlock()
		return completed
	default:
	}
	if scope != nil && !scope.Valid() {
		p.mu.Unlock()
		return completed
	}
	if !p.bound {
		p.scope, p.bound = scope, true
	} else if p.scope != scope {
		// Rows from two access lifetimes cannot form one query result.
		p.scope = new(access.Scope)
	}
	if p.retired() {
		p.mu.Unlock()
		return completed
	}
	if p.exhausted || (firstOnly && p.end != nil) || (observed != nil && (p.end != observed || p.err != nil)) {
		p.mu.Unlock()
		return completed
	}
	if p.pending != nil {
		done := p.pending
		p.mu.Unlock()
		return done
	}
	done := make(chan struct{})
	cursor := ""
	if p.end != nil {
		cursor = p.end.cursor
	}
	admitted := make(chan struct{})
	p.pending, p.admitted, p.err = done, admitted, nil
	p.mu.Unlock()
	ready := p.read.Load(ctx, cursor)
	close(admitted)
	go p.finish(ctx, ready, done)
	return done
}

func (p *Pager[T, ID]) finish(ctx context.Context, ready <-chan struct{}, done chan struct{}) {
	<-ready
	result := p.read.Snapshot()
	p.read.Clear()
	page := result.Value
	ids := make([]ID, len(page.Rows))
	for i, row := range page.Rows {
		ids[i] = p.id(row)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = result.Err
	if err := ctx.Err(); err != nil {
		p.err = err
	}
	if p.retired() {
		p.err = context.Canceled
		p.rows, p.seenIDs, p.cursors, p.end = nil, nil, nil, nil
	}
	if p.err == nil {
		p.err = p.appendPage(page, ids)
	}
	p.withheld = p.err != nil
	p.pending, p.admitted = nil, nil
	close(done)
}

// Called under p.mu.
func (p *Pager[T, ID]) retired() bool { return p.scope != nil && !p.scope.Valid() }

func (p *Pager[T, ID]) appendPage(page Page[T], ids []ID) error {
	if page.NextCursor != "" {
		if _, seen := p.cursors[page.NextCursor]; seen {
			return errors.New("pagination: the source returned a repeated cursor")
		}
		p.cursors[page.NextCursor] = struct{}{}
		p.end = &pageEnd{cursor: page.NextCursor}
	} else {
		p.end = nil
	}
	for i, id := range ids {
		if _, seen := p.seenIDs[id]; seen {
			continue
		}
		p.seenIDs[id] = struct{}{}
		p.rows = append(p.rows, page.Rows[i])
	}
	p.exhausted = page.NextCursor == ""
	return nil
}
