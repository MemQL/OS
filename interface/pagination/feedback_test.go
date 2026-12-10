package pagination_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/pagination"
)

// A tracing context may call application code while a read attaches to it.
type attachingContext struct {
	context.Context
	once   sync.Once
	attach func()
}

func (c *attachingContext) Done() <-chan struct{} {
	c.once.Do(c.attach)
	return c.Context.Done()
}

func TestFeedbackIsObservableWhileAPageAttachesToItsCaller(t *testing.T) {
	attaching, resume := make(chan struct{}), make(chan struct{})
	ctx := &attachingContext{Context: t.Context(), attach: func() { close(attaching); <-resume }}
	p := pagination.New(func(context.Context, string) (pagination.Page[int], error) {
		return pagination.Page[int]{Rows: []int{1}}, nil
	}, func(n int) int { return n })
	done := make(chan struct{})
	go func() { <-p.Open(ctx); close(done) }()
	<-attaching
	got := make(chan loading.Feedback, 1)
	go func() { got <- p.Feedback() }()
	select {
	case f := <-got:
		if f.WhenSlow != loading.Quiet || f.Changed == nil {
			t.Errorf("before fetch: %+v", f)
		}
	case <-time.After(time.Second):
		t.Error("attaching the caller blocked observation of the page")
	}
	close(resume)
	<-done
}

func TestSlowPageFeedbackFollowsTheContinuation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pages := make(chan pagination.Page[int], 1)
		defer close(pages)
		failure := errors.New("read interrupted")
		p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			page := <-pages
			if cursor == "last" {
				return page, failure
			}
			return page, nil
		}, func(row int) int { return row })
		first := p.Open(t.Context())
		initial := p.Feedback()
		if initial.Changed != first || initial.Wait(t.Context(), time.Second) != loading.InitialLoad {
			t.Fatalf("initial page feedback: %+v", initial)
		}
		pages <- pagination.Page[int]{NextCursor: "middle"}
		<-first
		idle := p.Feedback()
		if got := idle.Wait(t.Context(), 0); got != loading.Quiet {
			t.Fatalf("between pages: %v", got)
		}
		select {
		case <-idle.Changed:
			t.Error("idle pager signaled before a continuation")
		default:
		}
		next := p.ObserveEnd(t.Context(), pagination.OnScroll, p.Snapshot(), true)
		select {
		case <-idle.Changed:
		default:
			t.Error("scroll continuation did not wake the idle observer")
		}
		feedback := p.Feedback()
		if feedback.Changed != next || feedback.Wait(t.Context(), time.Second) != loading.NextPage {
			t.Fatalf("continuation following an empty page: %+v", feedback)
		}
		pages <- pagination.Page[int]{Rows: []int{7}, NextCursor: "last"}
		<-next
		p.Next(t.Context())
		last := p.Feedback()
		if last.Wait(t.Context(), time.Second) != loading.NextPage {
			t.Fatal("continuation with existing rows requested initial-load feedback")
		}
		if got := p.Snapshot(); !got.Loading || !slices.Equal(got.Rows, []int{7}) {
			t.Errorf("retained rows during a slow continuation: %+v", got)
		}
		pages <- pagination.Page[int]{}
		<-last.Changed
		if got := p.Snapshot(); got.Loading || got.Err != failure || !slices.Equal(got.Rows, []int{7}) {
			t.Errorf("settled continuation: %+v", got)
		}
		if got := p.Feedback(); got.WhenSlow != loading.Quiet {
			t.Error("a failed page kept its loading feedback")
		}
	})
}
