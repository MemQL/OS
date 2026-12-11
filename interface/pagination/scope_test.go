package pagination_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/pagination"
)

func TestLatePageCannotRestoreRowsAfterPermissionsChange(t *testing.T) {
	session := access.NewSession("initial")
	defer session.SignOut()
	old := session.Scope()
	started := make(chan string, 1)
	replies := make(chan pagination.Page[int], 1)
	fetch := func(_ context.Context, cursor string) (pagination.Page[int], error) {
		started <- cursor
		return <-replies, nil
	}
	id := func(i int) int { return i }
	p := pagination.New(fetch, id)
	replies <- pagination.Page[int]{Rows: []int{1}, NextCursor: "continue"}
	<-p.Open(old.Context())
	if cursor := <-started; cursor != "" {
		t.Fatal("unexpected initial cursor", cursor)
	}
	buffered := p.Snapshot()
	continued := p.Next(old.Context())
	if cursor := <-started; cursor != "continue" {
		t.Fatal("unexpected continuation", cursor)
	}
	session.SetPermissions("reduced")
	replies <- pagination.Page[int]{Rows: []int{2}}
	<-continued
	if got := p.Snapshot(); len(got.Rows) != 0 || got.Err == nil {
		t.Errorf("retired pager still usable: %+v", got)
	}
	if _, err := json.Marshal(buffered); err == nil {
		t.Error("previous page snapshot still publishable")
	}
	// A new access scope starts at the first page of its own query.
	fresh := pagination.New(fetch, id)
	replies <- pagination.Page[int]{Rows: []int{3}}
	<-fresh.Open(session.Scope().Context())
	if cursor := <-started; cursor != "" {
		t.Error("new scope reused cursor", cursor)
	}
	if rows := fresh.Snapshot().Rows; len(rows) != 1 || rows[0] != 3 {
		t.Errorf("new scope got %v", rows)
	}
}

func TestRetiredRequestCannotClaimOrRetireCurrentPager(t *testing.T) {
	session := access.NewSession("previous")
	defer session.SignOut()
	old := session.Scope().Context()
	session.SetPermissions("current")
	current := session.Scope().Context()
	other := access.NewSession("current")
	defer other.SignOut()
	closedOther, closeOther := context.WithCancel(other.Scope().Context())
	closeOther()
	closedCurrent, closeCurrent := context.WithCancel(current)
	closeCurrent()
	var calls []string
	p := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
		calls = append(calls, cursor)
		if cursor == "" {
			return pagination.Page[int]{Rows: []int{1}, NextCursor: "next"}, nil
		}
		return pagination.Page[int]{Rows: []int{2}}, nil
	}, func(i int) int { return i })

	<-p.Next(old)
	<-p.Next(closedOther)
	<-p.Open(current)
	if len(calls) != 1 || calls[0] != "" {
		t.Fatalf("retired request displaced first page: %v", calls)
	}
	<-p.Next(old)
	<-p.Next(closedOther)
	<-p.Next(closedCurrent)
	if got := p.Snapshot(); got.Err != nil || len(got.Rows) != 1 || got.Rows[0] != 1 {
		t.Fatalf("closed caller changed retained page: %+v", got)
	}
	<-p.Next(current)
	if len(calls) != 2 || calls[1] != "next" {
		t.Fatalf("retired request displaced continuation: %v", calls)
	}
	if got := p.Snapshot(); len(got.Rows) != 2 || got.Rows[1] != 2 || !got.Exhausted || got.Err != nil {
		t.Fatalf("current result: %+v", got)
	}

	<-p.Open(other.Scope().Context())
	if got := p.Snapshot(); got.Err == nil || len(got.Rows) != 0 {
		t.Fatal("one pager continued serving rows after use from a second live scope")
	}
}
