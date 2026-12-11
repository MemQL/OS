package pagination_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/pagination"
)

func TestInterruptedNextPageRetriesSameCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cursors []string
		release := make(chan struct{}, 1)
		defer close(release)
		pager := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			cursors = append(cursors, cursor)
			switch len(cursors) {
			case 1:
				return pagination.Page[int]{Rows: []int{1}, NextCursor: "later"}, nil
			case 2:
				<-release // The source completes after cancellation and retry.
				return pagination.Page[int]{Rows: []int{99}}, nil
			default:
				return pagination.Page[int]{Rows: []int{2}}, nil
			}
		}, func(row int) int { return row })

		<-pager.Open(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := pager.Next(ctx)
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("a canceled next page still waits for the source")
		}
		got := pager.Snapshot()
		if !errors.Is(got.Err, context.Canceled) || got.Loading || got.Exhausted || !slices.Equal(got.Rows, []int{1}) {
			t.Errorf("after interruption: %+v", got)
		}
		<-pager.Next(t.Context())
		release <- struct{}{}
		synctest.Wait()
		if !slices.Equal(cursors, []string{"", "later", "later"}) {
			t.Errorf("cursors on retry: %q", cursors)
		}
		got = pager.Snapshot()
		if got.Err != nil || got.Loading || !got.Exhausted || !slices.Equal(got.Rows, []int{1, 2}) {
			t.Errorf("after retry and late return: %+v", got)
		}
	})
}

func TestReopenRetainsPagesAcrossIndependentReads(t *testing.T) {
	records := []string{"first", "middle", "last"}
	var cursors []string
	browse := pagination.New(func(_ context.Context, cursor string) (pagination.Page[string], error) {
		cursors = append(cursors, cursor)
		switch cursor {
		case "":
			return pagination.Page[string]{Rows: records[:1], NextCursor: "next"}, nil
		case "next":
			return pagination.Page[string]{Rows: records[1:2], NextCursor: "final"}, nil
		case "final":
			return pagination.Page[string]{Rows: records[2:]}, nil
		default:
			return pagination.Page[string]{}, errors.New("unknown continuation")
		}
	}, func(row string) string { return row })

	view, closeView := context.WithCancel(t.Context())
	<-browse.Open(view)
	<-browse.Next(view)
	closeView()

	// A search and a direct lookup can reach a row the browse has yet to load.
	search := pagination.New(func(_ context.Context, _ string) (pagination.Page[string], error) {
		return pagination.Page[string]{Rows: records[2:]}, nil
	}, func(row string) string { return row })
	<-search.Open(t.Context())
	if got := search.Snapshot(); !slices.Equal(got.Rows, []string{"last"}) {
		t.Errorf("independent search: %+v", got)
	}
	lookup := loading.New(func(_ context.Context, id string) (string, error) {
		if i := slices.Index(records, id); i >= 0 {
			return records[i], nil
		}
		return "", errors.New("unknown record")
	})
	<-lookup.Load(t.Context(), "last")
	if got := lookup.Snapshot(); !got.HasValue || got.Value != "last" {
		t.Errorf("independent lookup: %+v", got)
	}

	<-browse.Open(t.Context())
	if got := browse.Snapshot(); got.Exhausted || !slices.Equal(got.Rows, records[:2]) {
		t.Errorf("on reopening the retained browse: %+v", got)
	}
	<-browse.Next(t.Context())
	if got := browse.Snapshot(); !got.Exhausted || !slices.Equal(got.Rows, records) {
		t.Errorf("last page after reopening: %+v", got)
	}
	if !slices.Equal(cursors, []string{"", "next", "final"}) {
		t.Errorf("browse calls across close, search, lookup and reopen: %q", cursors)
	}
}

func TestPublicRowsStayWithheldThroughPageRetry(t *testing.T) {
	type result struct {
		page pagination.Page[int]
		err  error
	}
	results := make(chan result)
	p := pagination.New(func(ctx context.Context, _ string) (pagination.Page[int], error) {
		select {
		case r := <-results:
			return r.page, r.err
		case <-ctx.Done():
			return pagination.Page[int]{}, ctx.Err()
		}
	}, func(row int) int { return row })
	read := p.Open(t.Context())
	results <- result{page: pagination.Page[int]{Rows: []int{1}, NextCursor: "more"}}
	<-read

	requirePublic := func(want bool) {
		t.Helper()
		_, err := json.Marshal(p.Snapshot())
		if (err == nil) != want {
			t.Fatalf("public snapshot available = %v, want %v", err == nil, want)
		}
	}
	read = p.Next(t.Context())
	requirePublic(true)
	results <- result{err: errors.New("unavailable")}
	<-read
	requirePublic(false)

	retry := func() <-chan struct{} {
		t.Helper()
		done := p.Next(t.Context())
		s := p.Snapshot()
		if !s.Loading || s.Err != nil || !slices.Equal(s.Rows, []int{1}) {
			t.Fatalf("local snapshot during retry: %+v", s)
		}
		requirePublic(false)
		return done
	}
	read = retry()
	results <- result{page: pagination.Page[int]{Rows: []int{99}, NextCursor: "more"}}
	<-read
	requirePublic(false)

	read = retry()
	results <- result{page: pagination.Page[int]{Rows: []int{2}}}
	<-read
	var published struct {
		Rows      []int
		Exhausted bool
	}
	data, err := json.Marshal(p.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &published); err != nil || !published.Exhausted || !slices.Equal(published.Rows, []int{1, 2}) {
		t.Fatalf("after a valid page: %s, error %v", data, err)
	}
}

func TestCancellationDuringPagePreparationPreservesCursor(t *testing.T) {
	ctx, closeCaller := context.WithCancel(t.Context())
	defer closeCaller()
	var cursors []string
	p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
		cursors = append(cursors, cursor)
		switch len(cursors) {
		case 1:
			return pagination.Page[int]{Rows: []int{1}, NextCursor: "next"}, nil
		case 2:
			return pagination.Page[int]{Rows: []int{2}}, nil
		default:
			return pagination.Page[int]{Rows: []int{3}}, nil
		}
	}, func(row int) int {
		if row == 2 {
			// The caller closes after the fetch succeeds, while the pager
			// is identifying the rows for publication.
			closeCaller()
		}
		return row
	})

	<-p.Open(t.Context())
	<-p.Next(ctx)
	if got := p.Snapshot(); !errors.Is(got.Err, context.Canceled) || got.Exhausted || !slices.Equal(got.Rows, []int{1}) {
		t.Fatalf("canceled page changed the retained result: %+v", got)
	}
	<-p.Next(t.Context())
	got := p.Snapshot()
	if !slices.Equal(cursors, []string{"", "next", "next"}) || got.Err != nil || !got.Exhausted || !slices.Equal(got.Rows, []int{1, 3}) {
		t.Fatalf("retry used cursors %q and returned %+v", cursors, got)
	}
}
