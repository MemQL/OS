package campaigns

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// rendered is the statement the Store sends for one call.
func rendered(t *testing.T, construct string, args map[string]any) string {
	t.Helper()
	statement, err := parser.RenderCall(construct, args)
	if err != nil {
		t.Fatal(err)
	}
	return statement
}

// sharedRead is the read of the list every organization shares, for one
// address; organizationRead is the read of one organization's opt-out of it.
func sharedRead(t *testing.T, digest string) string {
	t.Helper()
	return rendered(t, "query suppressionByDigest", map[string]any{"emailDigest": digest})
}

func organizationRead(t *testing.T, account, digest string) string {
	t.Helper()
	return rendered(t, "query suppressionForOrganization", map[string]any{"accountId": account, "suppressionId": organizationSuppressionID(account, digest)})
}

// BlockingSuppression is the read for a message about one person's own
// request: an unsubscribe, from every organization or from the organization,
// does not stop it.
func TestBlockingSuppressionIgnoresAnUnsubscribe(t *testing.T) {
	digest := EmailDigest("applicant@example.test")
	e := &fakeEngine{answers: map[string]fakeAnswer{
		sharedRead(t, digest):               {rows: []map[string]any{{"id": "v1:campaigns:suppression:" + digest, "reason": "unsubscribed"}}},
		organizationRead(t, "self", digest): {rows: []map[string]any{{"accountId": "v1:accounts:account:self", "reason": "unsubscribed"}}},
	}}
	if sup, blocked, err := NewStore(e).BlockingSuppression(context.Background(), "self", digest); err != nil || blocked {
		t.Fatalf("an unsubscribe blocked a message about the person's own request: %+v %v %v", sup, blocked, err)
	}
	// The marketing read still honours both.
	if _, suppressed, err := NewStore(e).SuppressionForSend(context.Background(), "self", digest); err != nil || !suppressed {
		t.Fatalf("the marketing read stopped honouring an unsubscribe: %v %v", suppressed, err)
	}
}

// The shared row is read first, and an unsubscribe there does not hide the
// organization's bounce behind it.
func TestBlockingSuppressionFindsAnOrganizationBounceBehindAClusterUnsubscribe(t *testing.T) {
	digest := EmailDigest("applicant@example.test")
	for _, reason := range []string{"hard_bounce", "complaint", "manual"} {
		organization := map[string]any{"accountId": "v1:accounts:account:self", "reason": reason}
		e := &fakeEngine{answers: map[string]fakeAnswer{
			sharedRead(t, digest):               {rows: []map[string]any{{"id": "v1:campaigns:suppression:" + digest, "reason": "unsubscribed"}}},
			organizationRead(t, "self", digest): {rows: []map[string]any{organization}},
		}}
		sup, blocked, err := NewStore(e).BlockingSuppression(context.Background(), "self", digest)
		if err != nil || !blocked || sup.Reason != reason {
			t.Fatalf("%s behind a shared unsubscribe: %+v %v %v", reason, sup, blocked, err)
		}
		// A lifted organization row blocks nothing.
		organization["liftedAt"] = "2026-11-01T00:00:00Z"
		if _, blocked, _ := NewStore(e).BlockingSuppression(context.Background(), "self", digest); blocked {
			t.Fatalf("a lifted %s blocked the message", reason)
		}
	}
	// A shared bounce blocks on its own.
	e := &fakeEngine{answers: map[string]fakeAnswer{
		sharedRead(t, digest): {rows: []map[string]any{{"id": "v1:campaigns:suppression:" + digest, "reason": "hard_bounce"}}},
	}}
	if sup, blocked, _ := NewStore(e).BlockingSuppression(context.Background(), "self", digest); !blocked || sup.Reason != "hard_bounce" {
		t.Fatalf("a shared bounce: %+v %v", sup, blocked)
	}
}

// TestSuppressionIsReadAndWrittenAsTheInstance: a site's form or link borrows
// its owner's authority, at writer rank, from a client, in one account. Under
// it, every statement the suppression methods send runs as the instance's own
// system:campaigns:suppression, synthetic, with internal origin, reads fresh,
// and the caller's context is left as it was.
func TestSuppressionIsReadAndWrittenAsTheInstance(t *testing.T) {
	borrowed := auth.ContextWithUserActor(auth.ContextWithClientOrigin(context.Background()), "v1:identity:user:owner-1")
	borrowed = auth.ContextWithUnattendedAccount(auth.ContextWithCallAccount(borrowed, "self"), "self")
	digest := EmailDigest("reader@example.test")
	engine := &fakeEngine{}
	store := NewStore(engine)

	if _, _, err := store.SuppressionByDigest(borrowed, digest); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SuppressionForSend(borrowed, "self", digest); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.BlockingSuppression(borrowed, "self", digest); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordOrganizationSuppression(borrowed, "self", digest, "unsubscribed", "example.test", ""); err != nil {
		t.Fatal(err)
	}

	reads, writes := callsWithPrefix(engine, "query "), callsWithPrefix(engine, "mutation ")
	if len(reads) != 6 || len(writes) != 1 {
		t.Fatalf("the suppression methods sent %d reads and %d writes, want 6 and 1", len(reads), len(writes))
	}
	for _, call := range append(reads, writes...) {
		ac, ok := auth.AccessFromContext(call.ctx)
		if !ok || ac.UserId != "system:campaigns:suppression" || !ac.Synthetic {
			t.Errorf("%q ran as %+v, want the instance's system:campaigns:suppression", call.statement, ac)
		}
		if !auth.OriginFromContext(call.ctx).IsInternal() {
			t.Errorf("%q ran without internal origin", call.statement)
		}
	}
	for _, read := range reads {
		if !memql.FreshReadFromContext(read.ctx) {
			t.Errorf("%q was not a fresh read", read.statement)
		}
	}
	want := permit{mutation: "recordOrganizationSuppression", id: organizationSuppressionID("self", digest), account: "self"}
	if p, ok := writes[0].ctx.Value(permitKey{}).(permit); !ok || p != want {
		t.Errorf("the write carried the permit %+v (%v), want %+v", p, ok, want)
	}
	if ac, ok := auth.AccessFromContext(borrowed); !ok || ac.UserId != "v1:identity:user:owner-1" || ac.Synthetic || auth.OriginFromContext(borrowed).IsInternal() {
		t.Errorf("the caller's context changed: %+v", ac)
	}
}

// TestOrganizationSuppressionIsPerOrganization: an organization's opt-out is
// found for that organization, in either spelling of its account, and not for
// another; recording one names its organization.
func TestOrganizationSuppressionIsPerOrganization(t *testing.T) {
	digest := EmailDigest("reader@example.test")
	if organizationSuppressionID("self", digest) == organizationSuppressionID("client-b", digest) {
		t.Fatal("two organizations share the id of one address's opt-out")
	}
	if organizationSuppressionID("v1:accounts:account:self", digest) != organizationSuppressionID("self", digest) {
		t.Fatal("the two spellings of one account name two opt-outs")
	}
	engine := &fakeEngine{answers: map[string]fakeAnswer{
		organizationRead(t, "self", digest): {rows: []map[string]any{{"accountId": "v1:accounts:account:self", "emailDigest": digest, "reason": "unsubscribed", "liftedAt": ""}}},
	}}
	store := NewStore(engine)
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		if sup, found, err := store.SuppressionForSend(context.Background(), account, digest); err != nil || !found || sup.Reason != "unsubscribed" || sup.Digest != digest {
			t.Errorf("self's opt-out, asked for as %s: %+v %v %v", account, sup, found, err)
		}
	}
	if sup, found, err := store.SuppressionForSend(context.Background(), "client-b", digest); err != nil || found {
		t.Errorf("self's opt-out stopped client-b's mail: %+v %v %v", sup, found, err)
	}
	if asked := callsWithPrefix(engine, organizationRead(t, "client-b", digest)); len(asked) != 1 {
		t.Errorf("client-b's read was not of client-b's own opt-out: %d reads of it", len(asked))
	}

	for _, missing := range [][2]string{{"", digest}, {"self", ""}} {
		if err := store.RecordOrganizationSuppression(context.Background(), missing[0], missing[1], "unsubscribed", "", ""); err == nil {
			t.Errorf("an opt-out of organization %q and digest %q was recorded", missing[0], missing[1])
		}
	}
	if writes := callsWithPrefix(engine, "mutation "); len(writes) != 0 {
		t.Errorf("an opt-out with no organization or no address was sent: %d writes", len(writes))
	}
}

// TestAFailedSuppressionReadPreventsMail: a read of either list that fails is
// an error, never "not suppressed", and an unsubscribe whose stored row cannot
// be read writes nothing over it.
func TestAFailedSuppressionReadPreventsMail(t *testing.T) {
	digest := EmailDigest("reader@example.test")
	for _, failing := range []string{"query suppressionByDigest(", "query suppressionForOrganization("} {
		engine := &fakeEngine{answers: map[string]fakeAnswer{failing: {err: errors.New("storage unavailable")}}}
		store := NewStore(engine)
		if sup, found, err := store.SuppressionForSend(context.Background(), "self", digest); err == nil || found {
			t.Errorf("%s failed, and the send read answered %+v %v %v", failing, sup, found, err)
		}
		if sup, blocked, err := store.BlockingSuppression(context.Background(), "self", digest); err == nil || blocked {
			t.Errorf("%s failed, and the blocking read answered %+v %v %v", failing, sup, blocked, err)
		}
	}
	engine := &fakeEngine{answers: map[string]fakeAnswer{"query suppressionForOrganization(": {err: errors.New("storage unavailable")}}}
	if err := NewStore(engine).RecordOrganizationSuppression(context.Background(), "self", digest, "unsubscribed", "example.test", ""); err == nil {
		t.Error("an unsubscribe was recorded over a stored row nobody could read")
	}
	if writes := callsWithPrefix(engine, "mutation "); len(writes) != 0 {
		t.Errorf("an unsubscribe over an unread row was written: %d writes", len(writes))
	}
}

// TestAnUnsubscribeNeverWeakensAStoredBounce: an organization's unlifted
// bounce, complaint or operator's block stays when the person unsubscribes:
// the unsubscribe writes nothing. Over a lifted one, or none, it is written.
func TestAnUnsubscribeNeverWeakensAStoredBounce(t *testing.T) {
	digest := EmailDigest("reader@example.test")
	for _, reason := range []string{"hard_bounce", "complaint", "manual"} {
		stored := map[string]any{"accountId": "v1:accounts:account:self", "reason": reason, "liftedAt": ""}
		engine := &fakeEngine{answers: map[string]fakeAnswer{organizationRead(t, "self", digest): {rows: []map[string]any{stored}}}}
		store := NewStore(engine)
		if err := store.RecordOrganizationSuppression(context.Background(), "self", digest, "unsubscribed", "example.test", ""); err != nil {
			t.Fatal(err)
		}
		if writes := callsWithPrefix(engine, "mutation "); len(writes) != 0 {
			t.Errorf("an unsubscribe was written over a stored %s", reason)
		}
		stored["liftedAt"] = "2026-11-01T00:00:00Z"
		if err := store.RecordOrganizationSuppression(context.Background(), "self", digest, "unsubscribed", "example.test", ""); err != nil {
			t.Fatal(err)
		}
		if writes := callsWithPrefix(engine, "mutation recordOrganizationSuppression("); len(writes) != 1 {
			t.Errorf("an unsubscribe over a lifted %s was written %d times, want once", reason, len(writes))
		}
	}
	engine := &fakeEngine{}
	if err := NewStore(engine).RecordOrganizationSuppression(context.Background(), "self", digest, "unsubscribed", "example.test", ""); err != nil {
		t.Fatal(err)
	}
	want := rendered(t, "mutation recordOrganizationSuppression", map[string]any{
		"suppressionId": organizationSuppressionID("self", digest), "accountId": "v1:accounts:account:self",
		"emailDigest": digest, "reason": "unsubscribed", "domain": "example.test", "note": "",
	})
	if writes := callsWithPrefix(engine, "mutation "); len(writes) != 1 || writes[0].statement != want {
		t.Errorf("a first unsubscribe sent %v, want %s", writes, want)
	}
}

// TestAnEmptyAccountOrDigestIsAnErrorNotAnOpenList: a send read that is given
// no organization or no address answers an error and sends no statement; it
// never answers "not suppressed" for a list it did not read. The same holds for
// the blocking read's organization read.
func TestAnEmptyAccountOrDigestIsAnErrorNotAnOpenList(t *testing.T) {
	digest := EmailDigest("reader@example.test")
	for name, args := range map[string][2]string{
		"no account": {"", digest},
		"no digest":  {"self", ""},
		"neither":    {"", ""},
	} {
		engine := &fakeEngine{}
		store := NewStore(engine)
		if sup, found, err := store.SuppressionForSend(context.Background(), args[0], args[1]); err == nil || found {
			t.Errorf("%s: the send read answered %+v %v %v", name, sup, found, err)
		}
		if calls := callsWithPrefix(engine, ""); len(calls) != 0 {
			t.Errorf("%s: the send read sent %d statements", name, len(calls))
		}
		if row, err := store.organizationSuppression(context.Background(), args[0], args[1]); err == nil || row != nil {
			t.Errorf("%s: the organization read answered %v %v", name, row, err)
		}
		if calls := callsWithPrefix(engine, "query suppressionForOrganization("); len(calls) != 0 {
			t.Errorf("%s: the organization read sent %d statements", name, len(calls))
		}
	}
	engine := &fakeEngine{}
	if sup, blocked, err := NewStore(engine).BlockingSuppression(context.Background(), "", digest); err == nil || blocked {
		t.Errorf("a blocking read with no organization answered %+v %v %v", sup, blocked, err)
	}
}

// organizationOptOut is what an organization's unsubscribe link carries: the
// owner, the recipient, the campaign, the organization self and the mailbox's
// digest.
func organizationOptOut() UnsubscribePayload {
	return UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign,
		AccountID: "self", EmailDigest: EmailDigest("leaving@example.test")}
}

// TestUnsubscribeScopeCannotBeSwappedInTransit: the owner, the recipient, the
// campaign, the organization and the mailbox's digest are sealed together, so
// a link cannot be aimed at another organization or mailbox. Under one key the
// parts there are to swap are another genuine token's nonce, ciphertext and
// tag, and no mix of the two tokens' parts opens.
func TestUnsubscribeScopeCannotBeSwappedInTransit(t *testing.T) {
	keys := []string{testSecret}
	elsewhere := organizationOptOut()
	elsewhere.AccountID = "another-organization"
	elsewhere.EmailDigest = EmailDigest("someone-else@example.test")
	mine, theirs := mustMintUnsubscribe(t, testSecret, organizationOptOut()), mustMintUnsubscribe(t, testSecret, elsewhere)

	parts := splitLinkToken(t, mine)
	ours, other := decodeLinkSegment(t, parts[2]), decodeLinkSegment(t, splitLinkToken(t, theirs)[2])
	// nonce, ciphertext and tag of each token.
	pieces := func(sealed []byte) [3][]byte {
		return [3][]byte{sealed[:12], sealed[12 : len(sealed)-16], sealed[len(sealed)-16:]}
	}
	from := [2][3][]byte{pieces(ours), pieces(other)}
	names := [3]string{"nonce", "ciphertext", "tag"}
	for mix := 1; mix < 7; mix++ {
		var spliced [][]byte
		var taken []string
		for piece := range 3 {
			source := (mix >> piece) & 1
			spliced = append(spliced, from[source][piece])
			if source == 1 {
				taken = append(taken, names[piece])
			}
		}
		payload, err := ParseUnsubscribeToken(keys, rejoinLinkToken(parts, slices.Concat(spliced...)))
		if !errors.Is(err, errBadToken) {
			t.Errorf("my token with their %v: err = %v, want errBadToken", taken, err)
		}
		if payload != (UnsubscribePayload{}) {
			t.Errorf("my token with their %v: returned payload %+v", taken, payload)
		}
	}

	// Control: each token, whole, opens as its own.
	for token, want := range map[string]UnsubscribePayload{mine: organizationOptOut(), theirs: elsewhere} {
		if got, err := ParseUnsubscribeToken(keys, token); err != nil || got != want {
			t.Errorf("a genuine token: %+v, %v, want %+v", got, err, want)
		}
	}
}

// TestUnsubscribeBindsOrganizationAndMailboxEvenAfterRecipientChanges -- the
// token seals the account and the mailbox the message went to, and the
// opt-out is theirs whatever the person has become since: moved to another
// account, given another address or deleted, and whether or not they can be
// read now. Only a person who still matches the token is withdrawn and
// unsubscribed. One who cannot be read is not taken for one who does not
// match: the page asks to be tried again, and the repeat, finding the opt-out
// stored, withdraws and unsubscribes them. A person moved to another account
// while the page decides is not changed there: the page's write states the
// token's account, which the guard holds to the row's.
func TestUnsubscribeBindsOrganizationAndMailboxEvenAfterRecipientChanges(t *testing.T) {
	digest := pageDigest("r1")
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	for _, changed := range []string{"unchanged", "organization", "email", "deleted", "unreadable", "moved while deciding"} {
		t.Run(changed, func(t *testing.T) {
			w, e, _, logs := pageWorker(t)
			toClientB := func(row map[string]any) { row["accountId"] = "v1:accounts:account:client-b" }
			switch changed {
			case "organization":
				e.change("recipient", "r1", toClientB)
			case "email":
				e.change("recipient", "r1", func(row map[string]any) {
					row["email"], row["emailDigest"] = "replacement@example.test", EmailDigest("replacement@example.test")
				})
			case "deleted":
				e.removeRow("recipient", "r1")
			case "unreadable":
				e.failOnce("query recipientById", errors.New("storage unavailable"))
			case "moved while deciding":
				e.after("mutation recordConsentWithdraw", func(context.Context, string) { e.change("recipient", "r1", toClientB) })
			}
			rr := oneClick(t, w, token, selfSite)

			suppressions := e.statements("mutation recordOrganizationSuppression")
			if len(suppressions) != 1 || str(suppressions[0].args, "suppressionId") != organizationSuppressionID("self", digest) ||
				bare(str(suppressions[0].args, "accountId")) != "self" || str(suppressions[0].args, "emailDigest") != digest {
				t.Fatalf("the opt-out lost the token's account and mailbox: %v", suppressions)
			}
			domain := ""
			if changed == "unchanged" || changed == "moved while deciding" {
				domain = "example.test"
			}
			if got := str(suppressions[0].args, "domain"); got != domain {
				t.Errorf("domain = %q, want %q", got, domain)
			}
			withdraws, subscriptions := e.statements("mutation recordConsentWithdraw"), e.statements("mutation setRecipientSubscription")
			switch changed {
			case "unchanged":
				if rr.Code != http.StatusOK || len(withdraws) != 1 || len(subscriptions) != 1 {
					t.Errorf("%d, %d withdraws, %d subscription writes, want 200, 1 and 1", rr.Code, len(withdraws), len(subscriptions))
				}
			case "moved while deciding":
				if rr.Code != http.StatusServiceUnavailable || len(subscriptions) != 1 || subscriptions[0].account != "self" {
					t.Fatalf("%d with subscription writes %v, want 503 and one write stating self", rr.Code, subscriptions)
				}
				if row := e.row("recipient", "r1"); str(row, "subscriptionStatus") != "subscribed" || bare(str(row, "accountId")) != "client-b" {
					t.Errorf("client-b's person is %v, want them left subscribed", row)
				}
			case "unreadable":
				if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
					rr.Body.String() != pageDocument("Unsubscribe", unsubscribeRetryCopy) || len(withdraws) != 0 || len(subscriptions) != 0 {
					t.Fatalf("%d, Retry-After %q, %d withdraws, %d subscription writes\n%s\nwant 503, 30, the retry page and no change to the person yet",
						rr.Code, rr.Header().Get("Retry-After"), len(withdraws), len(subscriptions), rr.Body)
				}
				if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["page"] != "unsubscribe" || records[0]["error"] != "failed" {
					t.Errorf("logged %v at ERROR, want one record for the unsubscribe page whose error is the class failed", records)
				}
				before := len(e.writes())
				if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
					t.Fatalf("the repeat: %d\n%s", rr.Code, rr.Body)
				}
				var again []string
				for _, s := range e.writes()[before:] {
					again = append(again, s.name)
				}
				if want := []string{"recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(again, want) {
					t.Errorf("the repeat wrote %v, want %v", again, want)
				}
				if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "unsubscribed" {
					t.Errorf("r1 is %q after the repeat, want unsubscribed", status)
				}
			default:
				if rr.Code != http.StatusOK || len(withdraws) != 0 || len(subscriptions) != 0 {
					t.Errorf("%d, %d withdraws, %d subscription writes, want 200 and no change to the person", rr.Code, len(withdraws), len(subscriptions))
				}
			}
		})
	}
}

// TestFailedUnsubscribeDoesNotClaimSuccess -- an opt-out that could not be
// read or recorded is never answered as done: the page asks to be tried
// again, and nothing is written after the failure.
func TestFailedUnsubscribeDoesNotClaimSuccess(t *testing.T) {
	for _, failing := range []string{"query suppressionForOrganization", "mutation recordOrganizationSuppression"} {
		w, e, _, _ := pageWorker(t)
		e.failOnce(failing, errors.New("storage unavailable"))
		rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
			rr.Body.String() != pageDocument("Unsubscribe", unsubscribeRetryCopy) || strings.Contains(rr.Body.String(), "<h1>Unsubscribed") {
			t.Errorf("%s failing: %d, Retry-After %q\n%s\nwant 503, 30 and the retry page", failing, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
		}
		if n := len(e.statements("mutation recordConsentWithdraw")) + len(e.statements("mutation setRecipientSubscription")); n != 0 {
			t.Errorf("%s failing: %d writes after it", failing, n)
		}
	}
}

// TestLiftingTouchesOnlyTheAccountsOwnOptOut -- subscribing again lifts the
// account's own opt-out of the mailbox when it is an unsubscribe: one write,
// as the instance's system:campaigns:suppression whoever asks, under the
// permit of that row and account, versioned after the row it changes. A
// bounce, a complaint or an operator's block is never lifted from here, a
// lifted opt-out is not lifted again, and with none there is nothing to lift.
func TestLiftingTouchesOnlyTheAccountsOwnOptOut(t *testing.T) {
	borrowed := auth.ContextWithUserActor(auth.ContextWithClientOrigin(context.Background()), "v1:identity:user:owner-1")
	borrowed = auth.ContextWithUnattendedAccount(auth.ContextWithCallAccount(borrowed, "self"), "self")
	digest := EmailDigest("reader@example.test")
	id := organizationSuppressionID("self", digest)
	made := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	stored := func(reason, lifted string) map[string]any {
		return map[string]any{
			"id": "v1:campaigns:suppression:" + id, "accountId": "v1:accounts:account:self", "emailDigest": digest,
			"reason": reason, "suppressedAt": made.Format(time.RFC3339Nano), "liftedAt": lifted, "createdAt": made.Format(time.RFC3339Nano),
		}
	}

	e := &fakeEngine{answers: map[string]fakeAnswer{organizationRead(t, "self", digest): {rows: []map[string]any{stored("unsubscribed", "")}}}}
	if err := NewStore(e).LiftOrganizationSuppression(borrowed, "self", digest, at); err != nil {
		t.Fatal(err)
	}
	writes := callsWithPrefix(e, "mutation ")
	if len(writes) != 1 {
		t.Fatalf("%d writes, want the one lift", len(writes))
	}
	version := memql.VersionTimeAfter(made, at)
	want := rendered(t, "mutation liftOrganizationSuppression", map[string]any{
		"suppressionId": id, "accountId": "v1:accounts:account:self", "liftedAt": at.Format(time.RFC3339Nano), "versionTime": version.Format(time.RFC3339Nano),
	})
	if writes[0].statement != want {
		t.Errorf("the lift is %q, want %q", writes[0].statement, want)
	}
	if !version.After(made) {
		t.Errorf("the lift is versioned %s, not after the row's %s", version, made)
	}
	ac, ok := auth.AccessFromContext(writes[0].ctx)
	if !ok || ac.UserId != "system:campaigns:suppression" || !ac.Synthetic || !auth.OriginFromContext(writes[0].ctx).IsInternal() {
		t.Errorf("the lift ran as %+v, want the instance's system:campaigns:suppression with internal origin", ac)
	}
	if p, ok := writes[0].ctx.Value(permitKey{}).(permit); !ok || p != (permit{mutation: "liftOrganizationSuppression", id: id, account: "self"}) {
		t.Errorf("the lift carried the permit %+v (%v)", p, ok)
	}

	for name, rows := range map[string][]map[string]any{
		"a bounce":             {stored("hard_bounce", "")},
		"a complaint":          {stored("complaint", "")},
		"an operator's block":  {stored("manual", "")},
		"a lifted unsubscribe": {stored("unsubscribed", made.Add(time.Hour).Format(time.RFC3339Nano))},
		"no opt-out":           nil,
	} {
		e := &fakeEngine{answers: map[string]fakeAnswer{organizationRead(t, "self", digest): {rows: rows}}}
		if err := NewStore(e).LiftOrganizationSuppression(borrowed, "self", digest, at); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if writes := callsWithPrefix(e, "mutation "); len(writes) != 0 {
			t.Errorf("%s was lifted: %q", name, writes[0].statement)
		}
	}
}
