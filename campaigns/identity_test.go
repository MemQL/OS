package campaigns

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// identity_test.go -- which mailbox a send goes out as, and the refusals.
//
// The tests worth reading twice are the refusals. A sender that is not named,
// is missing, is turned off or is another organization's has an obvious wrong
// answer: send from some other mailbox. That is a send that looks entirely
// successful and mails one organization's list from a mailbox it never chose,
// and nothing downstream could tell: the delivery would read like any other.

// senderRow is a sending identity as senderIdentityById answers it.
func senderRow(id, account, address, fromName, status string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:senderIdentity:" + id, "ownerUserId": "v1:identity:user:owner-1",
		"accountId": "v1:accounts:account:" + account, "address": address, "fromName": fromName, "status": status,
	}
}

// identityWorker is a worker whose Store answers senderIdentityById for the
// rows given, by their bare ids.
func identityWorker(t *testing.T, rows ...map[string]any) (*Worker, *fakeEngine) {
	t.Helper()
	engine := &fakeEngine{answers: map[string]fakeAnswer{}}
	for _, row := range rows {
		read := rendered(t, "query senderIdentityById", map[string]any{"senderIdentityId": bare(str(row, "id"))})
		engine.answers[read] = fakeAnswer{rows: []map[string]any{row}}
	}
	return &Worker{store: NewStore(engine)}, engine
}

func TestNamedIdentityResolvesToItsMailbox(t *testing.T) {
	row := senderRow("news", "self", "News@Example.test", "Example News", "active")
	row["replyTo"] = " reply@example.test "
	w, _ := identityWorker(t, row)

	for _, account := range []string{"self", "v1:accounts:account:self"} {
		got, refusal := w.resolveSendIdentityFor(context.Background(), account, "news")
		if refusal.refused() {
			t.Fatalf("refused for %s: %s", account, refusal.Reason)
		}
		if got.SendAs.Address != "News@Example.test" {
			t.Errorf("SendAs.Address = %q, want the identity's address as it was declared: the mailbox is named "+
				"as the owner wrote it", got.SendAs.Address)
		}
		if got.SendAs.FromName != "Example News" {
			t.Errorf("SendAs.FromName = %q, want the identity's fromName", got.SendAs.FromName)
		}
		if got.SendAs.AccountID != "self" {
			t.Errorf("SendAs.AccountID = %q, want the organization the send is for, bare", got.SendAs.AccountID)
		}
		if got.ReplyTo != "reply@example.test" {
			t.Errorf("ReplyTo = %q, want the identity's reply-to, trimmed", got.ReplyTo)
		}
	}
}

// TestAnUnnamedSenderIsRefusedInEveryAccount: the instance has no default
// sender, so a send that names none is refused, in the instance's own
// organization as in any other, before anything is read.
func TestAnUnnamedSenderIsRefusedInEveryAccount(t *testing.T) {
	for _, account := range []string{"self", "v1:accounts:account:self", "client-b"} {
		for _, sender := range []string{"", "  "} {
			w, engine := identityWorker(t)
			got, refusal := w.resolveSendIdentityFor(context.Background(), account, sender)
			if refusal.Reason != "choose a sending identity belonging to this organization" || !refusal.Terminal || refusal.Held != "" {
				t.Errorf("%s, sender %q: refusal %+v, want the terminal choose-a-sender refusal", account, sender, refusal)
			}
			if got != (resolvedIdentity{}) {
				t.Errorf("%s, sender %q: a refused send resolved to %+v", account, sender, got)
			}
			if len(engine.calls) != 0 {
				t.Errorf("%s, sender %q: read %d statements for a sender nobody named", account, sender, len(engine.calls))
			}
		}
	}
}

func TestMissingIdentityIsATerminalRefusal(t *testing.T) {
	w, _ := identityWorker(t)

	_, refusal := w.resolveSendIdentityFor(context.Background(), "self", "gone")
	if !refusal.refused() {
		t.Fatal("a send naming an identity that does not resolve was ACCEPTED: the wrong answer here is any " +
			"other mailbox, which mails an organization's list from a sender nobody chose")
	}
	if !refusal.Terminal {
		t.Errorf("a missing identity was classified as an ENVIRONMENT problem. Nothing about the instance "+
			"changes it, so retrying is a send that spins for ever without saying what to fix.\n  reason: %s", refusal.Reason)
	}
	if refusal.Held != "The sender of this email no longer exists. Choose another sender to send it." {
		t.Errorf("Held = %q", refusal.Held)
	}
	if strings.Contains(refusal.Reason, "default") {
		t.Errorf("the refusal names a fallback mailbox, and there is none: %s", refusal.Reason)
	}
}

func TestDisabledIdentityIsATerminalRefusal(t *testing.T) {
	w, _ := identityWorker(t, senderRow("retired", "self", "old@example.test", "Example", "disabled"))

	_, refusal := w.resolveSendIdentityFor(context.Background(), "self", "retired")
	if !refusal.refused() || !refusal.Terminal {
		t.Fatalf("a disabled identity must be a terminal refusal, got refused=%v terminal=%v (%s)",
			refusal.refused(), refusal.Terminal, refusal.Reason)
	}
	if strings.Contains(refusal.Reason, "old@example.test") {
		t.Errorf("the reason echoes the full mailbox address into a string that is stored and logged: %s", refusal.Reason)
	}
	if strings.Contains(refusal.Reason, "default") {
		t.Errorf("the refusal names a fallback mailbox, and there is none: %s", refusal.Reason)
	}
	if refusal.Held != "The sender old@example.test is turned off. Turn it on to send this email." {
		t.Errorf("Held = %q", refusal.Held)
	}
}

// TestAnIdentityWithNoStatusIsActive covers the absent-default trap: a
// concept's default is never applied on insert, so a row written without a
// status carries none. Reading that as "disabled" would refuse the send
// TERMINALLY, an answer nobody can recover from, made from a missing key.
func TestAnIdentityWithNoStatusIsActive(t *testing.T) {
	row := senderRow("news", "self", "news@example.test", "Example News", "")
	delete(row, "status")
	w, _ := identityWorker(t, row)

	if _, refusal := w.resolveSendIdentityFor(context.Background(), "self", "news"); refusal.refused() {
		t.Fatalf("an identity row with no status was refused: %s", refusal.Reason)
	}
}

func TestAnUnreadableIdentityIsAnEnvironmentRefusal(t *testing.T) {
	engine := &fakeEngine{answers: map[string]fakeAnswer{"query senderIdentityById(": {err: errors.New("engine not ready")}}}
	w := &Worker{store: NewStore(engine)}

	_, refusal := w.resolveSendIdentityFor(context.Background(), "self", "news")
	if !refusal.refused() {
		t.Fatal("a failed identity read was treated as a sender that resolved")
	}
	if refusal.Terminal {
		t.Errorf("a failed READ was classified as an authoring problem, so one slow query ends a send "+
			"nobody can recover without choosing its sender again.\n  reason: %s", refusal.Reason)
	}
}

// TestASenderOfAnotherOrganizationIsRefused: being able to read two
// organizations' senders never lets one organization's mail leave from the
// other's mailbox.
func TestASenderOfAnotherOrganizationIsRefused(t *testing.T) {
	w, _ := identityWorker(t, senderRow("b-news", "client-b", "news@example.test", "B News", "active"))

	_, refusal := w.resolveSendIdentityFor(context.Background(), "self", "b-news")
	if refusal.Reason != "campaign and sending identity must belong to the same organization" || !refusal.Terminal {
		t.Errorf("client-b's sender, named for self: refusal %+v, want the terminal same-organization refusal", refusal)
	}
	for _, account := range []string{"client-b", "v1:accounts:account:client-b"} {
		if got, refusal := w.resolveSendIdentityFor(context.Background(), account, "b-news"); refusal.refused() || got.SendAs.Address != "news@example.test" {
			t.Errorf("client-b's sender, named for %s: %+v %+v", account, got, refusal)
		}
	}
}
