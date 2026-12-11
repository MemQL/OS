package loading_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/loading"
)

func TestRetiringAccessDropsLoadedAndInFlightResults(t *testing.T) {
	s := access.NewSession("initial")
	defer s.SignOut()
	answers := make(chan int, 1)
	started := make(chan struct{}, 1)
	read := loading.New(func(context.Context, string) (int, error) {
		started <- struct{}{}
		return <-answers, nil // A source can finish after cancellation.
	})
	answers <- 1
	<-read.Load(s.Scope().Context(), "same")
	<-started
	saved := read.Snapshot()
	first := read.Load(s.Scope().Context(), "same")
	<-started
	s.SetPermissions("reduced")
	answers <- 99
	<-first
	if _, err := json.Marshal(saved); err == nil {
		t.Error("snapshot captured under old access could still be sent")
	}
	if got := read.Snapshot(); got.HasValue || got.Value != 0 || got.Key != "" {
		t.Errorf("previous access remains readable: %+v", got)
	}
	answers <- 2
	<-read.Load(s.Scope().Context(), "same")
	<-started
	if got := read.Snapshot(); !got.HasValue || got.Value != 2 {
		t.Errorf("fresh read: %+v", got)
	}
	s.SignOut()
	if got := read.Snapshot(); got.HasValue || got.Key != "" {
		t.Error("a completed read outlived sign-out")
	}
}
