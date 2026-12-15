package campaigns

import (
	"context"
	"strings"
	"testing"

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
