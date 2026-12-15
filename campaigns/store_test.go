package campaigns

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// TestStoreWritesCarryAPermitAndInternalOrigin: a write runs as campaigns' own,
// with a permit for that one mutation, row and account and with internal
// origin, both on the one statement and neither on the caller's context. Reads
// are fresh, server-only reads carry internal origin, and a page names a next
// one only when the engine says more follow. A page that says more follow and
// not where they start is refused, not taken for the last one: a scan would
// stop short of rows it never read.
func TestStoreWritesCarryAPermitAndInternalOrigin(t *testing.T) {
	engine := &fakeEngine{}
	store := NewStore(engine)
	ctx := context.Background()

	args := map[string]any{"audienceId": "a-1", "accountId": "v1:accounts:account:self", "name": "Readers"}
	if err := store.write(ctx, "createAudience", "v1:campaigns:audience:a-1", "v1:accounts:account:self", args); err != nil {
		t.Fatal(err)
	}
	if len(engine.calls) != 1 || !strings.HasPrefix(engine.calls[0].statement, "mutation createAudience(") {
		t.Fatalf("the write sent %v, want one createAudience", engine.calls)
	}
	written := engine.calls[0].ctx
	if !auth.OriginFromContext(written).IsInternal() {
		t.Error("the write did not carry internal origin")
	}
	if p, ok := written.Value(permitKey{}).(permit); !ok || p != (permit{mutation: "createAudience", id: "a-1", account: "self"}) {
		t.Errorf("the write carried the permit %+v (%v), want createAudience of a-1 in self", p, ok)
	}
	if auth.OriginFromContext(ctx).IsInternal() || ctx.Value(permitKey{}) != nil {
		t.Error("the caller's context was given internal origin or a permit")
	}

	engine.answers = map[string]fakeAnswer{"query audienceById(": {rows: []map[string]any{{"id": "a-1"}}}}
	rows, err := store.rows(ctx, "audienceById", map[string]any{"audienceId": "a-1"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows answered %v, %v; want the audience", rows, err)
	}
	read := callsWithPrefix(engine, "query audienceById(")
	if len(read) != 1 || !memql.FreshReadFromContext(read[0].ctx) {
		t.Errorf("the read was not fresh: %v", read)
	}
	if auth.OriginFromContext(read[0].ctx).IsInternal() {
		t.Error("an ordinary read carried internal origin")
	}

	engine.answers = map[string]fakeAnswer{"query journeyEnrollmentById(": {rows: []map[string]any{{"id": "e-1"}}}}
	if _, err := store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": "e-1"}); err != nil {
		t.Fatal(err)
	}
	server := callsWithPrefix(engine, "query journeyEnrollmentById(")
	if len(server) != 1 || !memql.FreshReadFromContext(server[0].ctx) || !auth.OriginFromContext(server[0].ctx).IsInternal() {
		t.Errorf("a server-only read was not fresh with internal origin: %v", server)
	}
	if auth.OriginFromContext(ctx).IsInternal() {
		t.Error("the caller's context was given internal origin")
	}

	engine.answers = map[string]fakeAnswer{"query activeJourneys(": {rows: []map[string]any{{"id": "j-1"}}, cursor: "after-j-1"}}
	page, next, err := store.serverPage(ctx, "activeJourneys", nil, "")
	if err != nil || len(page) != 1 || next != "" {
		t.Errorf("the last page answered %v, next %q, %v; want its row and no next page", page, next, err)
	}
	engine.answers = map[string]fakeAnswer{"query activeJourneys(": {rows: []map[string]any{{"id": "j-1"}}, hasMore: true, cursor: "after-j-1"}}
	page, next, err = store.serverPage(ctx, "activeJourneys", nil, "")
	if err != nil || len(page) != 1 || next != "after-j-1" {
		t.Errorf("a page with more after it answered %v, next %q, %v; want its row and the engine's cursor", page, next, err)
	}
	engine.answers = map[string]fakeAnswer{"query activeJourneys(": {rows: []map[string]any{{"id": "j-1"}}, hasMore: true, cursor: ""}}
	page, next, err = store.serverPage(ctx, "activeJourneys", nil, "")
	if err == nil || !strings.Contains(err.Error(), "an incomplete page has no continuation cursor") || page != nil || next != "" {
		t.Errorf("a page with more after it and no cursor answered %v, next %q, %v; want it refused", page, next, err)
	}
	for _, call := range callsWithPrefix(engine, "query activeJourneys(") {
		if !memql.FreshReadFromContext(call.ctx) || !auth.OriginFromContext(call.ctx).IsInternal() {
			t.Errorf("a server-only page was not fresh with internal origin: %q", call.statement)
		}
	}
}

// recipientOfSelf is an engine that holds one recipient, r-1 of the audience
// a-1, both in self, and runs the app's guard on every write to it as the
// engine does: over the stored row merged with the write, before anything is
// stored. A write the guard refuses is answered with its error and stores
// nothing.
type recipientOfSelf struct {
	fakeEngine
	sent, stored []string
}

func (e *recipientOfSelf) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	e.sent = append(e.sent, statement)
	call, write := strings.CutPrefix(statement, "mutation ")
	if !write {
		return e.fakeEngine.Execute(ctx, statement)
	}
	mutation, _, _ := strings.Cut(call, "(")
	row := map[string]any{"id": "v1:campaigns:recipient:r-1", "accountId": "v1:accounts:account:self", "audienceId": "v1:campaigns:audience:a-1"}
	audience := &referenceRows{rows: map[string]map[string]any{"audienceById a-1": {"id": "v1:campaigns:audience:a-1", "accountId": "v1:accounts:account:self"}}}
	p, permitted := ctx.Value(permitKey{}).(permit)
	ac, _ := auth.AccessFromContext(ctx)
	if err := checkWrite(ctx, guarded{
		Concept: "v1:campaigns:recipient", Mutation: mutation, ID: str(row, "id"), Prior: row, Row: row,
		Permit: p, Permitted: permitted, Internal: auth.OriginFromContext(ctx).IsInternal(), Instance: ac != nil && ac.Synthetic,
		Holds: func(string, string) bool { return false }, Read: audience.read,
	}); err != nil {
		return nil, err
	}
	e.stored = append(e.stored, statement)
	return e.fakeEngine.Execute(ctx, statement)
}

// TestARecipientUpdateWritesOnlyInTheAccountTheCallStates: an update of a
// recipient names no account, so it writes in the one the call states. A call
// that states none is refused before anything is read or written; one that
// states another account than the recipient's is refused by the guard, and
// nothing is stored.
func TestARecipientUpdateWritesOnlyInTheAccountTheCallStates(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		mutation string
		update   func(context.Context, *Store) error
	}{
		{"setRecipientSubscription", func(ctx context.Context, s *Store) error {
			return s.SetRecipientSubscription(ctx, "r-1", "unsubscribed", at)
		}},
		{"confirmRecipientSubscription", func(ctx context.Context, s *Store) error { return s.ConfirmRecipient(ctx, "r-1", at) }},
		{"restartRecipientMembership", func(ctx context.Context, s *Store) error { return s.RejoinRecipient(ctx, "r-1", "pending", at) }},
	} {
		t.Run(tc.mutation, func(t *testing.T) {
			engine := &recipientOfSelf{}
			store := NewStore(engine)
			if err := tc.update(context.Background(), store); err == nil {
				t.Error("an update in no stated account was made")
			}
			if len(engine.sent) != 0 {
				t.Errorf("an update in no stated account sent %q, want nothing read or written", engine.sent)
			}
			if err := tc.update(auth.ContextWithCallAccount(context.Background(), "client-b"), store); !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("an update stating client-b, of a recipient of self, answered %v, want it refused", err)
			}
			if len(engine.stored) != 0 {
				t.Errorf("an update stating client-b stored %q", engine.stored)
			}
			for _, account := range []string{"self", "v1:accounts:account:self"} {
				if err := tc.update(auth.ContextWithCallAccount(context.Background(), account), store); err != nil {
					t.Errorf("an update stating %s answered %v", account, err)
				}
			}
			if len(engine.stored) != 2 || !strings.HasPrefix(engine.stored[0], "mutation "+tc.mutation+"(") {
				t.Errorf("stored %q, want two %s, one for each spelling of self", engine.stored, tc.mutation)
			}
		})
	}
}

// TestRejoinRecipientStartsANewMembership: a renewed opt-in is pending or
// subscribed, and its membership starts at the time given; a subscribed one is
// confirmed then too. Any other state is refused before anything is sent.
func TestRejoinRecipientStartsANewMembership(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 0, 0, 123, time.UTC)
	self := auth.ContextWithCallAccount(context.Background(), "self")
	engine := &fakeEngine{}
	store := NewStore(engine)
	if err := store.RejoinRecipient(self, "r-1", "unsubscribed", at); err == nil || len(engine.calls) != 0 {
		t.Errorf("a renewal to unsubscribed answered %v and sent %d statements, want it refused with none", err, len(engine.calls))
	}
	for _, status := range []string{"pending", "subscribed"} {
		engine.calls = nil
		if err := store.RejoinRecipient(self, "v1:campaigns:recipient:r-1", status, at); err != nil {
			t.Fatal(err)
		}
		confirmed := ""
		if status == "subscribed" {
			confirmed = at.Format(time.RFC3339Nano)
		}
		want := rendered(t, "mutation restartRecipientMembership", map[string]any{
			"recipientId": "r-1", "subscriptionStatus": status, "joinedAt": at.Format(time.RFC3339Nano), "confirmedAt": confirmed,
		})
		if len(engine.calls) != 1 || engine.calls[0].statement != want {
			t.Errorf("a %s renewal sent %v, want %s", status, engine.calls, want)
		}
	}
}

// TestWritersNameTheirAccountCanonically: a recipient needs its account, and is
// refused before the engine without one. Every writer names the account
// canonically, as the engine stores a person's write, and its permit names the
// account it was given.
func TestWritersNameTheirAccountCanonically(t *testing.T) {
	engine := &fakeEngine{}
	store := NewStore(engine)
	ctx := context.Background()
	if err := store.AddRecipient(ctx, "r-1", "a-1", "reader@example.test", "", "", " ", "", nil); err == nil || len(engine.calls) != 0 {
		t.Errorf("a recipient with no account answered %v and sent %d statements, want it refused with none", err, len(engine.calls))
	}
	if err := store.AddRecipient(ctx, "r-1", "a-1", "reader@example.test", "Reader", "signup", "self", "pending", map[string]string{"Company Name": "Example"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordConsent(ctx, ConsentGrant, ConsentRecord{EventID: "e-1", EmailDigest: EmailDigest("reader@example.test"), Source: "signup", RecipientID: "r-1", AccountID: "self"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		mutation string
		args     map[string]any
		permit   permit
	}{
		{"addRecipient", map[string]any{
			"recipientId": "r-1", "audienceId": "a-1", "email": "reader@example.test", "displayName": "Reader", "source": "signup",
			"accountId": "v1:accounts:account:self", "subscriptionStatus": "pending", "fields": map[string]string{"Company Name": "Example"},
		}, permit{mutation: "addRecipient", id: "r-1", account: "self"}},
		{"recordConsentGrant", map[string]any{
			"eventId": "e-1", "emailDigest": EmailDigest("reader@example.test"), "source": "signup", "recipientId": "r-1",
			"accountId": "v1:accounts:account:self",
		}, permit{mutation: "recordConsentGrant", id: "e-1", account: "self"}},
	} {
		sent := callsWithPrefix(engine, "mutation "+want.mutation+"(")
		if statement := rendered(t, "mutation "+want.mutation, want.args); len(sent) != 1 || sent[0].statement != statement {
			t.Errorf("%s sent %v, want %s", want.mutation, sent, statement)
			continue
		}
		if p, ok := sent[0].ctx.Value(permitKey{}).(permit); !ok || p != want.permit {
			t.Errorf("%s carried the permit %+v (%v), want %+v", want.mutation, p, ok, want.permit)
		}
	}
}

// rosterCountEngine answers each statement with the next of its answers, in
// order: a roster page's cursor rides on its context, not its statement, so
// pages are told apart by when they are asked.
type rosterCountEngine struct {
	answers    []fakeAnswer
	statements []string
}

func (e *rosterCountEngine) Execute(_ context.Context, statement string) (*memql.ExecuteResult, error) {
	e.statements = append(e.statements, statement)
	if len(e.answers) == 0 {
		return nil, errors.New("no answer is left for " + statement)
	}
	answer := e.answers[0]
	e.answers = e.answers[1:]
	rows := make([]any, len(answer.rows))
	for i, row := range answer.rows {
		rows[i] = row
	}
	result := memql.NewResultWithOutput(rows)
	if answer.hasMore || answer.cursor != "" {
		result.Meta = &memql.ResultMeta{HasMore: answer.hasMore, Cursor: answer.cursor}
	}
	return result, nil
}

func TestRosterSizeIsExactPastTheCountWindow(t *testing.T) {
	// page is a page of n people, with the cursor of the next, "" for the
	// last.
	page := func(n int, next string) fakeAnswer {
		rows := make([]map[string]any, n)
		for i := range rows {
			rows[i] = recipientRow("roster", "self")
		}
		return fakeAnswer{rows: rows, hasMore: next != "", cursor: next}
	}
	count := func(n int, atLeast bool) fakeAnswer {
		return fakeAnswer{rows: []map[string]any{{"count": n, "atLeast": atLeast}}}
	}
	const counted, walked = `query audienceRosterSize(audienceId: "aud-1")`, `query audienceRosterForSend(audienceId: "aud-1")`

	t.Run("under the window", func(t *testing.T) {
		e := &rosterCountEngine{answers: []fakeAnswer{count(3, false)}}
		n, err := NewStore(e).RosterSize(context.Background(), "v1:campaigns:audience:aud-1")
		if err != nil || n != 3 {
			t.Fatalf("the size is %d, %v; want 3", n, err)
		}
		if len(e.statements) != 1 || e.statements[0] != counted {
			t.Errorf("the size asked %v, want the count alone", e.statements)
		}
	})
	t.Run("past it", func(t *testing.T) {
		e := &rosterCountEngine{answers: []fakeAnswer{count(5000, true), page(500, "after-500"), page(500, "after-1000"), page(7, "")}}
		n, err := NewStore(e).RosterSize(context.Background(), "aud-1")
		if err != nil || n != 1007 {
			t.Fatalf("the size is %d, %v; want 1007", n, err)
		}
		if want := []string{counted, walked, walked, walked}; strings.Join(e.statements, "\n") != strings.Join(want, "\n") {
			t.Errorf("the size asked %v, want the count and three pages", e.statements)
		}
	})
	t.Run("a cursor that repeats", func(t *testing.T) {
		e := &rosterCountEngine{answers: []fakeAnswer{count(5000, true), page(500, "after-500"), page(500, "after-500")}}
		if n, err := NewStore(e).RosterSize(context.Background(), "aud-1"); err == nil || !strings.Contains(err.Error(), "audience count pagination repeated a cursor") {
			t.Fatalf("the size is %d, %v; want the walk refused for its repeated cursor", n, err)
		}
	})
}
