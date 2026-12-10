package pagination_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/pagination"
)

func TestNextPagesKeepEveryRecordOnceInServerOrder(t *testing.T) {
	// IDs and labels deliberately use a different order from the server.
	type row struct{ id, label string }
	a, b, c, d := row{"7", "two"}, row{"1", "two"}, row{"9", "one"}, row{"4", "six"}
	pages := map[string]pagination.Page[row]{
		"":         {Rows: []row{a, b}, NextCursor: "r/7+"},
		"r/7+":     {Rows: []row{b, c, c}, NextCursor: "before:3"},
		"before:3": {NextCursor: "last="},
		"last=":    {Rows: []row{c, d}},
	}
	var calls []string
	p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[row], error) {
		calls = append(calls, cursor)
		page, ok := pages[cursor]
		if !ok {
			return page, fmt.Errorf("unexpected cursor %q", cursor)
		}
		return page, nil
	}, func(r row) string { return r.id })

	for i, want := range [][]row{{a, b}, {a, b, c}, {a, b, c}, {a, b, c, d}} {
		<-p.Next(t.Context())
		got := p.Snapshot()
		if got.Err != nil || got.Loading || got.Exhausted != (i == 3) || !slices.Equal(got.Rows, want) {
			t.Fatalf("page %d: got %+v, want rows %v", i+1, got, want)
		}
		got.Rows[0] = d // A caller may reorder its own snapshot.
	}
	<-p.Next(t.Context())
	if want := []string{"", "r/7+", "before:3", "last="}; !slices.Equal(calls, want) {
		t.Errorf("cursor requests: got %q, want %q", calls, want)
	}
}

func TestOverlappingNextCallsShareOnePage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls []string
		p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			calls = append(calls, cursor)
			if cursor == "" {
				return pagination.Page[int]{Rows: []int{6}, NextCursor: "more"}, nil
			}
			<-release
			return pagination.Page[int]{Rows: []int{3}, NextCursor: "after"}, nil
		}, func(n int) int { return n })
		<-p.Open(t.Context())
		first := p.Next(t.Context())
		synctest.Wait()
		second := p.Next(t.Context())
		synctest.Wait()
		got := p.Snapshot()
		if !got.Loading || got.Exhausted || !slices.Equal(got.Rows, []int{6}) {
			t.Errorf("while next page is pending: %+v", got)
		}
		select {
		case <-second:
			t.Error("the second caller finished before the shared page arrived")
		default:
		}
		close(release)
		<-first
		<-second
		got = p.Snapshot()
		if !slices.Equal(calls, []string{"", "more"}) || !slices.Equal(got.Rows, []int{6, 3}) || got.Exhausted || got.Err != nil {
			t.Errorf("after both callers finished: calls=%q snapshot=%+v", calls, got)
		}
	})
}

func TestRepeatedCursorRejectsWholePageAndCanRetry(t *testing.T) {
	for _, repeated := range []string{"current", "earlier"} {
		t.Run(repeated, func(t *testing.T) {
			var calls []string
			p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
				calls = append(calls, cursor)
				switch len(calls) {
				case 1:
					return pagination.Page[int]{Rows: []int{1}, NextCursor: "earlier"}, nil
				case 2:
					return pagination.Page[int]{Rows: []int{2}, NextCursor: "current"}, nil
				case 3:
					return pagination.Page[int]{Rows: []int{99}, NextCursor: repeated}, nil
				default:
					return pagination.Page[int]{Rows: []int{3}}, nil
				}
			}, func(n int) int { return n })
			for range 3 {
				<-p.Next(t.Context())
			}
			if got := p.Snapshot(); got.Err == nil || got.Exhausted || !slices.Equal(got.Rows, []int{1, 2}) {
				t.Errorf("after repeated cursor: %+v", got)
			}
			<-p.Next(t.Context())
			got := p.Snapshot()
			if !slices.Equal(calls, []string{"", "earlier", "current", "current"}) || !got.Exhausted || got.Err != nil || !slices.Equal(got.Rows, []int{1, 2, 3}) {
				t.Errorf("after retry: calls=%q snapshot=%+v", calls, got)
			}
		})
	}
}

func TestFailedFirstPageCanReopenAndConfirmAnEmptyList(t *testing.T) {
	failure := errors.New("page unavailable")
	var calls []string
	p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
		calls = append(calls, cursor)
		if len(calls) == 1 {
			return pagination.Page[int]{Rows: []int{5}, NextCursor: "partial"}, failure
		}
		return pagination.Page[int]{}, nil
	}, func(n int) int { return n })

	<-p.Open(t.Context())
	if got := p.Snapshot(); got.Err != failure || got.Loading || got.Exhausted || len(got.Rows) != 0 {
		t.Errorf("after initial failure: %+v", got)
	}
	<-p.Open(t.Context())
	<-p.Open(t.Context())
	if got := p.Snapshot(); got.Err != nil || got.Loading || !got.Exhausted || len(got.Rows) != 0 {
		t.Errorf("after a successful empty page: %+v", got)
	}
	if !slices.Equal(calls, []string{"", ""}) {
		t.Errorf("requests across failure, retry and reopen: %q", calls)
	}
}
