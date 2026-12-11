package pagination_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/pagination"
	"github.com/MemQL/OS/interface/response"
)

func TestPageContinuationAcrossCallers(t *testing.T) {
	for _, first := range []string{"button", "scroll"} {
		t.Run(first+" requests first", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Both callers use the same ordered read. The first continuation
				// is refused; its explicit retry returns an overlapping row.
				refusal := errors.New("read refused")
				release := make(chan struct{})
				defer close(release)
				var cursors []string
				pages := pagination.New(func(ctx context.Context, cursor string) (pagination.Page[int], error) {
					cursors = append(cursors, cursor)
					switch len(cursors) {
					case 1:
						return pagination.Page[int]{Rows: []int{9, 4}, NextCursor: "next"}, nil
					case 2:
						select {
						case <-ctx.Done():
							return pagination.Page[int]{}, ctx.Err()
						case <-release:
							return pagination.Page[int]{Rows: []int{88}}, refusal
						}
					default:
						<-release
						return pagination.Page[int]{Rows: []int{4, 7}}, nil
					}
				}, func(row int) int { return row })
				<-pages.Open(t.Context())
				seen := pages.Snapshot()
				click := pages.Next
				scroll := func(ctx context.Context) <-chan struct{} {
					return pages.ObserveEnd(ctx, pagination.OnScroll, seen, true)
				}
				start, join := click, scroll
				if first == "scroll" {
					start, join = scroll, click
				}
				done := start(t.Context())
				view, closeView := context.WithCancel(t.Context())
				defer closeView()
				if joined := join(view); joined != done {
					t.Fatal("the two triggers did not join the same continuation")
				}
				closeView()
				feedback := pages.Feedback()
				if feedback.Wait(view, 0) != loading.Quiet || feedback.Wait(t.Context(), time.Second) != loading.NextPage {
					t.Fatal("closing the second caller disturbed the first caller's loading feedback")
				}

				release <- struct{}{}
				<-done
				failed := pages.Snapshot()
				if !errors.Is(failed.Err, refusal) || failed.Loading || failed.Exhausted || !slices.Equal(failed.Rows, []int{9, 4}) {
					t.Fatalf("shared refusal: %+v", failed)
				}
				// A delayed notification about the old end cannot retry a refusal.
				select {
				case <-scroll(t.Context()):
				default:
					t.Fatal("scrolling retried a refused continuation")
				}
				publish := func() response.Reply {
					return response.Call(t.Context(), slog.New(slog.DiscardHandler), func(context.Context) (pagination.Snapshot[int], error) {
						return pages.Snapshot(), nil
					})
				}
				if !publish().Failed() {
					t.Fatal("rows were published after the shared refusal")
				}
				retry := click(t.Context())
				if !publish().Failed() {
					t.Fatal("rows were published before the retry settled")
				}
				release <- struct{}{}
				<-retry
				state := pages.Snapshot()
				if !slices.Equal(cursors, []string{"", "next", "next"}) || state.Err != nil || state.Loading ||
					!state.Exhausted || !slices.Equal(state.Rows, []int{9, 4, 7}) || publish().Failed() {
					t.Fatalf("shared recovery: cursors %q, state %+v", cursors, state)
				}
			})
		})
	}
}
