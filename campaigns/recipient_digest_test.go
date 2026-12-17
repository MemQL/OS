package campaigns

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// recipient_digest_test.go -- the digest recipient rows carry, so a sign-up
// finds the rows a mailbox holds by that key instead of walking the audience.
//
// One normalization is written twice: here (EmailDigest) and in the DSL
// (addRecipient's `hash(lower(trim(args.email)))`). They are held together by a
// test rather than by a shared import, because a disagreement is not an error
// anywhere: it is a sign-up that fails to find the member who is there, and a
// second membership for a mailbox that already has one.

// mutationBlock is the text of one mutation of the tree, from its header to
// the next mutation's.
func mutationBlock(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("%q is not in campaigns/mutations.memql -- it was renamed or removed, and the Go "+
			"that re-implements what it stamps is now pointing at nothing", header)
	}
	rest := src[i+len(header):]
	if end := strings.Index(rest, "\nmutation "); end > 0 {
		rest = rest[:end]
	}
	return rest
}

var whitespaceRun = regexp.MustCompile(`\s+`)

// collapsedExprAt extracts the line beginning with `marker` and everything
// up to its balanced close, with runs of whitespace collapsed to one space so
// the assertion survives re-indentation.
func collapsedExprAt(t *testing.T, block, marker string) string {
	t.Helper()
	i := strings.Index(block, marker)
	if i < 0 {
		t.Fatalf("no %q in the mutation block", marker)
	}
	rest := block[i:]
	depth := 0
	end := len(rest)
	for j, ch := range rest {
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = j + 1
			}
		case '\n':
			if depth == 0 {
				end = j
			}
		}
		if end != len(rest) {
			break
		}
	}
	return strings.TrimSpace(whitespaceRun.ReplaceAllString(rest[:end], " "))
}

// TestAddRecipientStampsTheDigestTheGoFunctionComputes: the DSL stamp and
// EmailDigest agree on every address either can use, evaluated off the
// mutation's own source.
func TestAddRecipientStampsTheDigestTheGoFunctionComputes(t *testing.T) {
	block := mutationBlock(t, campaignsDSL(t, "mutations.memql"), "mutation recipient addRecipient")
	stamp := collapsedExprAt(t, block, "emailDigest:")
	const want = `emailDigest: hash(lower(trim(args.email)))`
	if stamp != want {
		t.Fatalf("addRecipient's digest stamp has changed.\n got: %s\nwant: %s\n\nEmailDigest computes the SHA-256 of the "+
			"trimmed, lower-cased address; if this expression stops doing that, every sign-up misses the members "+
			"the stamp wrote", stamp, want)
	}
	expr, err := parser.ParseV1Expression(strings.TrimPrefix(stamp, "emailDigest: "))
	if err != nil {
		t.Fatalf("the stamp expression does not parse: %v", err)
	}
	// Addresses either side can use: the stamp is the lookup key.
	for _, addr := range []string{" Foo@Example.TEST ", "ÄBC@x.test", "person@example.test", "Person+News@Example.Test", " nbsp@example.test "} {
		v, err := memql.EvalExpr(context.Background(), expr, memql.MapScope{"args": map[string]any{"email": addr}}, memql.EvalOptions{})
		if err != nil {
			t.Fatalf("evaluating the stamp for %q: %v", addr, err)
		}
		if got, want := v, EmailDigest(addr); got != want || want == "" {
			t.Errorf("addRecipient stamps %v for %q, EmailDigest says %q", got, addr, want)
		}
	}
	// Text that cannot be a mailbox is stamped by the mutation with the digest of
	// the text as given, trimmed and lower-cased, and has none in EmailDigest
	// because nothing looks it up.
	for _, text := range []string{"", "   ", "no-at-sign", " No-At-Sign\n", "a b@c.test", "@leading", "trailing@", "line\nbreak@example.test", "ÄBC", " nbsp "} {
		v, err := memql.EvalExpr(context.Background(), expr, memql.MapScope{"args": map[string]any{"email": text}}, memql.EvalOptions{})
		if err != nil {
			t.Fatalf("evaluating the stamp for %q: %v", text, err)
		}
		sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(text))))
		if got, want := v, hex.EncodeToString(sum[:]); got != want {
			t.Errorf("addRecipient stamps %v for the text %q, want the digest of the text as given, %q", got, text, want)
		}
		if EmailDigest(text) != "" {
			t.Errorf("EmailDigest(%q) = %q: this list is of texts that are not addresses", text, EmailDigest(text))
		}
	}
}

func mailboxRow(short, email, status string) map[string]any {
	return map[string]any{"id": "v1:campaigns:recipient:" + short, "email": email, "subscriptionStatus": status}
}

// byDigest answers the read of an audience's rows by digest with rows.
func byDigest(rows ...map[string]any) *fakeEngine {
	return &fakeEngine{answers: map[string]fakeAnswer{"query recipientInAudienceByDigest(": {rows: rows}}}
}

func TestDigestLookupRefusesAPartialMailbox(t *testing.T) {
	const address = "member@example.test"
	rows := make([]map[string]any, digestWindow)
	for i := range rows {
		rows[i] = mailboxRow(fmt.Sprintf("sibling-%d", i), address, "subscribed")
	}
	store := NewStore(byDigest(rows...))
	// Another duplicate may have opted out beyond this first page. Both the
	// preflight and the locked recheck must refuse to use a partial answer.
	if _, err := store.MailboxMembers(context.Background(), "aud-1", address); !errors.Is(err, ErrMailboxUndecidable) {
		t.Fatalf("mailbox preflight accepted a full digest page: %v", err)
	}
	if _, err := store.RecipientsInAudienceByDigest(context.Background(), "aud-1", EmailDigest(address)); !errors.Is(err, ErrMailboxUndecidable) {
		t.Fatalf("locked digest lookup accepted a full page: %v", err)
	}
	store = NewStore(byDigest(rows[:digestWindow-1]...))
	if got, err := store.MailboxMembers(context.Background(), "aud-1", address); err != nil || len(got) != digestWindow-1 {
		t.Fatalf("complete digest page: got %d members, error %v", len(got), err)
	}
}

func ids(rs []Recipient) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

// TestRecipientsInAudienceByDigestReturnsEveryMatchAndNeverAsksForNothing: one
// fresh read, every row of the window in the engine's oldest-first order, and
// no read at all for a digest that is not one.
func TestRecipientsInAudienceByDigestReturnsEveryMatchAndNeverAsksForNothing(t *testing.T) {
	digest := EmailDigest("member@example.test")
	engine := byDigest(
		map[string]any{"id": "v1:campaigns:recipient:older", "accountId": "v1:accounts:account:self", "email": " Member@Example.test ", "subscriptionStatus": "subscribed"},
		map[string]any{"id": "v1:campaigns:recipient:newer", "email": "member@example.test", "subscriptionStatus": "unsubscribed"},
	)
	store := NewStore(engine)

	got, err := store.RecipientsInAudienceByDigest(context.Background(), "aud-1", digest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "older" || got[0].AccountID != "self" || got[1].ID != "newer" || got[1].SubscriptionStatus != "unsubscribed" {
		t.Errorf("got %+v, want both rows, the older first: the second one is the one that opted out", got)
	}
	if len(engine.calls) != 1 || engine.calls[0].statement != `query recipientInAudienceByDigest(audienceId: "aud-1", emailDigest: "`+digest+`")` {
		t.Errorf("asked %v, want one read of the audience by digest", engine.calls)
	} else if !memql.FreshReadFromContext(engine.calls[0].ctx) {
		t.Error("the read was not fresh: it decides a write")
	}

	engine.calls = nil
	for _, none := range []string{"", EmailDigest("no-at-sign")} {
		if got, err := store.RecipientsInAudienceByDigest(context.Background(), "aud-1", none); len(got) != 0 || err != nil {
			t.Errorf("digest %q: %v %v", none, got, err)
		}
	}
	if len(engine.calls) != 0 {
		t.Errorf("a digest of nothing was sent to the engine as %v: an empty digest could match every row that has none", engine.calls)
	}
}

// TestMailboxMembersChecksEachRowsOwnAddress: the digest is a key, not proof. A
// row that carries this mailbox's digest and another address is not this
// mailbox. The lookup by digest is the one read.
func TestMailboxMembersChecksEachRowsOwnAddress(t *testing.T) {
	engine := byDigest(
		mailboxRow("forged", "someone-else@example.test", "unsubscribed"),
		mailboxRow("real", " Member@Example.TEST ", "subscribed"),
	)
	got, err := NewStore(engine).MailboxMembers(context.Background(), "aud-1", "member@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"real"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("members %v, want %v: the row that merely carries the digest is someone else's", ids(got), want)
	}
	if len(engine.calls) != 1 {
		t.Errorf("the mailbox was looked up in %d reads, want the one by digest", len(engine.calls))
	}
}

// TestMailboxVerdict: ANY row that opted out refuses the mailbox, whichever the
// list puts first; otherwise the first row is the member; none is a new mailbox.
func TestMailboxVerdict(t *testing.T) {
	subscribed := Recipient{ID: "s1", SubscriptionStatus: "subscribed"}
	unstated := Recipient{ID: "unstated"} // a row with no state is subscribed
	for _, tc := range []struct {
		name          string
		members       []Recipient
		wantID        string
		found, refuse bool
	}{
		{"nobody", nil, "", false, false},
		{"one subscribed", []Recipient{subscribed}, "s1", true, false},
		{"the first is the member", []Recipient{subscribed, {ID: "s2", SubscriptionStatus: "subscribed"}}, "s1", true, false},
		{"a row with no state is subscribed", []Recipient{unstated}, "unstated", true, false},
		{"the opted-out row is second", []Recipient{subscribed, {ID: "u", SubscriptionStatus: "unsubscribed"}}, "u", true, true},
		{"the opted-out row is first", []Recipient{{ID: "b", SubscriptionStatus: "bounced"}, subscribed}, "b", true, true},
		{"complained", []Recipient{subscribed, {ID: "c", SubscriptionStatus: "complained"}}, "c", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member, found, refuse := mailboxVerdict(tc.members)
			if member.ID != tc.wantID || found != tc.found || refuse != tc.refuse {
				t.Errorf("got (%q, found=%v, refuse=%v), want (%q, %v, %v)", member.ID, found, refuse, tc.wantID, tc.found, tc.refuse)
			}
		})
	}
}

// TestTheReadWindowsMirrorTheirQueries: the Go constant and the `paginate` of
// the query it mirrors are one number. digestWindow and journeysPage decide
// when a page is full.
func TestTheReadWindowsMirrorTheirQueries(t *testing.T) {
	queries := campaignsDSL(t, "queries.memql")
	for name, want := range map[string]int{"recipient recipientInAudienceByDigest": digestWindow, "journey journeys": journeysPage} {
		i := strings.Index(queries, "query "+name+" {")
		if i < 0 {
			t.Fatalf("query %s is not in queries.memql", name)
		}
		rest := queries[i:]
		if end := strings.Index(rest, "\n}\n"); end > 0 {
			rest = rest[:end]
		}
		m := regexp.MustCompile(`paginate\s+(\d+)`).FindStringSubmatch(rest)
		if m == nil {
			t.Fatalf("query %s declares no paginate", name)
		}
		if got, _ := strconv.Atoi(m[1]); got != want {
			t.Errorf("%s paginates %d, the Go constant says %d", name, got, want)
		}
	}
}
