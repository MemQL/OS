package campaigns

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// fakeEngine stands in for the engine behind a Store. It records each
// statement with the context it ran on, and answers a statement by the longest
// prefix it has an answer for, with no rows when it has none.
type fakeEngine struct {
	mu      sync.Mutex
	calls   []engineCall
	answers map[string]fakeAnswer
}

// engineCall is one statement the engine was given, and the context it was
// given on.
type engineCall struct {
	ctx       context.Context
	statement string
}

// fakeAnswer is the engine's answer to a statement: its rows, or its error.
// A page also says whether more follow, and where they start.
type fakeAnswer struct {
	rows    []map[string]any
	hasMore bool
	cursor  string
	err     error
}

func (e *fakeEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, engineCall{ctx: ctx, statement: statement})
	prefix, found := "", false
	for p := range e.answers {
		if strings.HasPrefix(statement, p) && (!found || len(p) > len(prefix)) {
			prefix, found = p, true
		}
	}
	answer := e.answers[prefix]
	if !found {
		answer = fakeAnswer{}
	}
	if answer.err != nil {
		return nil, answer.err
	}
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

// callsWithPrefix is every statement e was given that starts with prefix, in
// the order it was given.
func callsWithPrefix(e *fakeEngine, prefix string) []engineCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	var found []engineCall
	for _, call := range e.calls {
		if strings.HasPrefix(call.statement, prefix) {
			found = append(found, call)
		}
	}
	return found
}

// byID answers a read of one row by its id, as the app's by-id queries ask
// for it: <concept>ById takes <concept>Id, and journeyEnrollmentById takes
// enrollmentId. The savingEngine answers its reads, and its guard's, through
// it; its callers hold e.mu.
func (e *savingEngine) byID(query string, args map[string]any) []map[string]any {
	concept := strings.TrimSuffix(query, "ById")
	arg := concept + "Id"
	if concept == "journeyEnrollment" {
		arg = "enrollmentId"
	}
	if row, ok := e.rows["v1:campaigns:"+concept+":"+bare(str(args, arg))]; ok {
		return []map[string]any{maps.Clone(row)}
	}
	return nil
}

// failedEnrollments answers failedEnrollmentsForJourney: the failed runs of
// one journey, in the order of their ids, on one page. Its caller holds e.mu.
func (e *savingEngine) failedEnrollments(args map[string]any) []any {
	var rows []any
	for _, id := range slices.Sorted(maps.Keys(e.rows)) {
		row := e.rows[id]
		if strings.HasPrefix(id, "v1:campaigns:journeyEnrollment:") && str(row, "status") == "failed" &&
			bare(str(row, "journeyId")) == bare(str(args, "journeyId")) {
			rows = append(rows, maps.Clone(row))
		}
	}
	return rows
}

// storedJourneyRow is a journey as journeyById answers it, saved at
// templateStored by owner-1: by default the one journeyArgs saves, when
// somebody joins letters, send them welcome from news. more replaces fields.
func storedJourneyRow(id, account, status string, more map[string]any) map[string]any {
	row := map[string]any{
		"id":          "v1:campaigns:journey:" + id,
		"ownerUserId": "v1:identity:user:owner-1",
		"accountId":   "v1:accounts:account:" + account,
		"name":        "Welcome",
		"description": "",
		"trigger":     map[string]any{"kind": "joined", "audienceId": "letters"},
		"steps":       []any{map[string]any{"id": "hello", "kind": "send", "templateId": "welcome", "senderIdentityId": "news"}},
		"status":      status,
		"lastError":   "",
		"createdAt":   templateStored.Format(time.RFC3339Nano),
	}
	maps.Copy(row, more)
	return row
}

// recipientRow is a person in the audience letters, as recipientById answers
// it.
func recipientRow(id, account string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:recipient:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"audienceId": "v1:campaigns:audience:letters", "email": id + "@example.test", "subscriptionStatus": "subscribed",
	}
}

// enrollmentRow is one run of a journey for one recipient, at the step hello,
// as journeyEnrollmentById answers it: the drain wrote it last at
// templateStored. more replaces fields.
func enrollmentRow(id, account, journey, recipient, status string, more map[string]any) map[string]any {
	row := map[string]any{
		"id":          "v1:campaigns:journeyEnrollment:" + id,
		"ownerUserId": "v1:identity:user:owner-1",
		"accountId":   "v1:accounts:account:" + account,
		"journeyId":   "v1:campaigns:journey:" + journey,
		"recipientId": "v1:campaigns:recipient:" + recipient,
		"emailDigest": EmailDigest(recipient + "@example.test"),
		"stepId":      "hello",
		"stepIndex":   0,
		"nextAt":      templateStored.Format(time.RFC3339Nano),
		"status":      status,
		"exitReason":  "",
		"enrolledAt":  templateStored.Format(time.RFC3339Nano),
		"triggeredAt": templateStored.Format(time.RFC3339Nano),
		"completedAt": "",
		"lastError":   "",
		"attempts":    0,
		"createdAt":   templateStored.Format(time.RFC3339Nano),
	}
	maps.Copy(row, more)
	return row
}

// audienceRow is an active audience that asks no confirmation, as audienceById
// answers it: by default letters, named Letters. more replaces fields.
func audienceRow(id, account string, more map[string]any) map[string]any {
	row := map[string]any{
		"id": "v1:campaigns:audience:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"name": "Letters", "description": "", "status": "active", "confirmation": "none", "createdAt": templateStored.Format(time.RFC3339Nano),
	}
	maps.Copy(row, more)
	return row
}

// refusedAs fails the test unless err is the refusal of sentence: its words,
// and memql.ErrInvalidArgument to errors.Is, so the caller is told
// InvalidArgument and the node logs a refusal (see refusal).
func refusedAs(t *testing.T, err error, sentence string) {
	t.Helper()
	if err == nil || err.Error() != sentence {
		t.Fatalf("error = %v, want %q", err, sentence)
	}
	if !errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("%q is not told as a refusal: invalid argument %v, permission %v", sentence,
			errors.Is(err, memql.ErrInvalidArgument), errors.Is(err, memql.ErrCapabilityNotHeld))
	}
}

// The link host fixture: site s1 in self, live, at shop.example.test, with
// two custom domains, d1 at www.shop.example, live, and d2 at
// old.shop.example, removing; site s2 in self, live, at other.example.test;
// site s3 in client-b, live, at b-shop.example.test; and site s4 in self, a
// draft, at draft.example.test. The register holds each of those hosts for its
// row, and nowhere.example.test for none. It also holds three names that serve
// nothing, as the register does not follow the rows: former.shop.example.test
// for s1, and alias.shop.example for d1, each of which carries another
// hostname, and gone.shop.example for d9, a binding that was never written.
// Site s3 has one custom domain, d3 at news.example.test, live, which the
// register holds for d3.

// linkHostSite is a site as siteById answers it.
func linkHostSite(id, account, hostname, status string) map[string]any {
	return map[string]any{
		"id": "v1:deployables:site:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"hostname": hostname, "kind": "static", "status": status,
	}
}

// linkHostDomain is a custom domain of a site as customDomainById answers it.
func linkHostDomain(id, site, account, hostname, status string) map[string]any {
	return map[string]any{
		"id": "v1:deployables:customDomain:" + id, "siteId": "v1:deployables:site:" + site, "accountId": "v1:accounts:account:" + account,
		"hostname": hostname, "status": status,
	}
}

// answerLinkHostRows makes e answer the read of each site and custom domain
// given, by the whole statement: a site's by siteById, a custom domain's by
// customDomainById, each with its full id, as the instance reads them.
func answerLinkHostRows(t *testing.T, e *fakeEngine, rows ...map[string]any) {
	t.Helper()
	for _, row := range rows {
		read := rendered(t, "query siteById", map[string]any{"siteId": str(row, "id")})
		if strings.HasPrefix(str(row, "id"), "v1:deployables:customDomain:") {
			read = rendered(t, "query customDomainById", map[string]any{"domainId": str(row, "id")})
		}
		e.answers[read] = fakeAnswer{rows: []map[string]any{maps.Clone(row)}}
	}
}

// answerLinkHosts makes e answer the fixture's site and custom domain reads.
func answerLinkHosts(t *testing.T, e *fakeEngine) {
	t.Helper()
	answerLinkHostRows(t, e,
		linkHostSite("s1", "self", "shop.example.test", "live"),
		linkHostDomain("d1", "s1", "self", "www.shop.example", "live"),
		linkHostDomain("d2", "s1", "self", "old.shop.example", "removing"),
		linkHostSite("s2", "self", "other.example.test", "live"),
		linkHostSite("s3", "client-b", "b-shop.example.test", "live"),
		linkHostSite("s4", "self", "draft.example.test", "draft"),
		linkHostDomain("d3", "s3", "client-b", "news.example.test", "live"),
	)
}

// linkHostRegister is the fixture's hostname register: each host, to the full
// id of the row that holds it.
func linkHostRegister() map[string]string {
	return map[string]string{
		"shop.example.test":        "v1:deployables:site:s1",
		"www.shop.example":         "v1:deployables:customDomain:d1",
		"old.shop.example":         "v1:deployables:customDomain:d2",
		"other.example.test":       "v1:deployables:site:s2",
		"b-shop.example.test":      "v1:deployables:site:s3",
		"draft.example.test":       "v1:deployables:site:s4",
		"former.shop.example.test": "v1:deployables:site:s1",
		"gone.shop.example":        "v1:deployables:customDomain:d9",
		"alias.shop.example":       "v1:deployables:customDomain:d1",
		"news.example.test":        "v1:deployables:customDomain:d3",
	}
}

// registerHolder answers who holds a host from register, as the instance's
// register does (memql.Hostnames.Holder): false for a name nobody holds.
func registerHolder(register map[string]string) func(context.Context, string) (string, bool, error) {
	return func(_ context.Context, host string) (string, bool, error) {
		holder, held := register[host]
		return holder, held, nil
	}
}

// emailLinksRow is an organization's link host as emailLinksForAccount answers
// it: on the site, at the host.
func emailLinksRow(account, site, hostname string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:emailLinks:" + account, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"siteId": "v1:deployables:site:" + site, "hostname": hostname,
	}
}

// answerEmailLinks makes e answer the read of an organization's link host with
// its row: on the site, at the host.
func answerEmailLinks(t *testing.T, e *fakeEngine, account, site, hostname string) {
	t.Helper()
	e.answers[rendered(t, "query emailLinksForAccount", map[string]any{"accountId": account})] = fakeAnswer{rows: []map[string]any{emailLinksRow(account, site, hostname)}}
}
