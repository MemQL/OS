package pagination_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/pagination"
)

func TestExplicitPaginationWaitsForARequest(t *testing.T) {
	var calls []string
	p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
		calls = append(calls, cursor)
		if cursor == "" {
			return pagination.Page[int]{Rows: []int{1}, NextCursor: "more"}, nil
		}
		return pagination.Page[int]{Rows: []int{2}}, nil
	}, func(n int) int { return n })
	<-p.Open(t.Context())
	view := p.Snapshot()
	<-p.ObserveEnd(t.Context(), pagination.Explicit, view, true)
	if !slices.Equal(calls, []string{""}) {
		t.Errorf("visibility requested a page in explicit mode: %q", calls)
	}
	<-p.Next(t.Context())
	if got := p.Snapshot(); !got.Exhausted || !slices.Equal(got.Rows, []int{1, 2}) {
		t.Errorf("after explicit request: %+v", got)
	}
}

func TestScrollRequestsOncePerObservedEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls []string
		p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			calls = append(calls, cursor)
			switch cursor {
			case "":
				return pagination.Page[int]{Rows: []int{1}, NextCursor: "first"}, nil
			case "first":
				<-release
				return pagination.Page[int]{NextCursor: "second"}, nil
			default:
				return pagination.Page[int]{Rows: []int{2}}, nil
			}
		}, func(n int) int { return n })
		observe := func(view pagination.Snapshot[int], visible bool) <-chan struct{} {
			return p.ObserveEnd(t.Context(), pagination.OnScroll, view, visible)
		}
		<-observe(p.Snapshot(), true)
		if len(calls) != 0 {
			t.Error("scroll started an unopened list")
		}
		<-p.Open(t.Context())
		view := p.Snapshot()
		<-observe(view, false)
		first := observe(view, true)
		synctest.Wait()
		again := observe(view, true)
		close(release)
		<-first
		<-again
		<-observe(view, true) // A delayed notification for the previous end.
		if !slices.Equal(calls, []string{"", "first"}) {
			t.Errorf("repeated observations: %q", calls)
		}

		// The cursor advanced through an empty page. Only a fresh observation
		// can say whether the end of that page is still visible.
		<-observe(p.Snapshot(), true)
		<-observe(p.Snapshot(), true)
		got := p.Snapshot()
		if !slices.Equal(calls, []string{"", "first", "second"}) || !got.Exhausted || !slices.Equal(got.Rows, []int{1, 2}) {
			t.Errorf("through the last page: calls=%q state=%+v", calls, got)
		}
	})
}

func TestScrollIgnoresOtherListsAndWaitsForExplicitRetry(t *testing.T) {
	failure := errors.New("read interrupted")
	newList := func() (*pagination.Pager[int, int], *[]string) {
		var calls []string
		p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			calls = append(calls, cursor)
			switch len(calls) {
			case 1:
				return pagination.Page[int]{Rows: []int{1}, NextCursor: "same"}, nil
			case 2:
				return pagination.Page[int]{}, failure
			default:
				return pagination.Page[int]{Rows: []int{2}}, nil
			}
		}, func(n int) int { return n })
		return p, &calls
	}
	previous, _ := newList()
	current, calls := newList()
	<-previous.Open(t.Context())
	<-current.Open(t.Context())
	view := current.Snapshot()
	<-current.ObserveEnd(t.Context(), pagination.OnScroll, previous.Snapshot(), true)
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	<-current.ObserveEnd(expired, pagination.OnScroll, view, true)
	if len(*calls) != 1 || current.Snapshot().Err != nil {
		t.Fatalf("an obsolete observation disturbed the current list: %q %+v", *calls, current.Snapshot())
	}
	<-current.ObserveEnd(t.Context(), pagination.OnScroll, view, true)
	<-current.ObserveEnd(t.Context(), pagination.OnScroll, view, true)
	<-current.ObserveEnd(t.Context(), pagination.OnScroll, current.Snapshot(), true)
	if got := current.Snapshot(); got.Err != failure || !slices.Equal(*calls, []string{"", "same"}) {
		t.Errorf("scroll retried after failure: %q %+v", *calls, got)
	}
	<-current.Next(t.Context())
	if got := current.Snapshot(); got.Err != nil || !got.Exhausted || !slices.Equal(got.Rows, []int{1, 2}) || !slices.Equal(*calls, []string{"", "same", "same"}) {
		t.Errorf("explicit retry: %q %+v", *calls, got)
	}
}
