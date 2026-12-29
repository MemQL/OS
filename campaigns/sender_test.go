package campaigns

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// sender_test.go -- campaignSaveSender: one of an organization's sending
// identities, saved as the owner's files describe it, on the savingEngine of
// template_test.go.

const (
	senderAddressRule = "Use one email address, like news@example.test, as the sender's address."
	senderNameMissing = "Name the sender."
	senderNameRule    = "Use a sender name of 100 characters or fewer."
	senderReplyRule   = "Use one email address as the reply-to address, or leave it empty."
	chooseSender      = "choose an organization and a sender id (up to 160 letters, digits, - and _)"
	senderStatusRule  = "choose the sender's status: active or disabled"
	senderMoved       = "a sender cannot move between organizations; create another instead"
	noSendAuthority   = "campaign send requires write permission in this organization"
)

// saveSenderArgs is a call that saves the sender news of self; each mutate
// changes the arguments.
func saveSenderArgs(mutate ...func(map[string]any)) map[string]any {
	args := map[string]any{
		"senderIdentityId": "news",
		"accountId":        "self",
		"address":          "news@example.test",
		"fromName":         "Example News",
	}
	for _, m := range mutate {
		m(args)
	}
	return args
}

// savedSender is the receipt a caller reads.
type savedSender struct {
	SenderIdentityID string `json:"senderIdentityId"`
	Status           string `json:"status"`
	Saved            bool   `json:"saved"`
}

// saveSender runs campaignSaveSender as the owner.
func (sw *saveWorld) saveSender(args map[string]any) (savedSender, error) {
	sw.t.Helper()
	nodes, err := sw.w.handleSaveSender(ownerCall(), args, 0)
	if err != nil {
		return savedSender{}, err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignSenderSaved" {
		sw.t.Fatalf("expected one campaignSenderSaved node, got %+v", nodes)
	}
	var out savedSender
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		sw.t.Fatalf("decoding the receipt: %v", err)
	}
	return out, nil
}

// savedSenderOK is saveSender for a call that must succeed.
func (sw *saveWorld) savedSenderOK(args map[string]any) savedSender {
	sw.t.Helper()
	receipt, err := sw.saveSender(args)
	if err != nil {
		sw.t.Fatalf("campaignSaveSender: %v", err)
	}
	return receipt
}

// mutations are the names of the mutations e was given since the first
// `from` writes, in order.
func (e *savingEngine) mutations(from int) []string {
	var names []string
	for _, w := range e.writes()[from:] {
		_, name, _ := parseRenderedCall(w.statement)
		names = append(names, name)
	}
	return names
}

func TestSaveSenderHoldsItsRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		mutate func(map[string]any)
		want   string
	}{
		{"no sender id", ownerCall(), func(a map[string]any) { a["senderIdentityId"] = "" }, chooseSender},
		{"a sender id with a space", ownerCall(), func(a map[string]any) { a["senderIdentityId"] = "my sender" }, chooseSender},
		{"a sender id over 160 characters", ownerCall(), func(a map[string]any) { a["senderIdentityId"] = strings.Repeat("a", 161) }, chooseSender},
		{"no organization", ownerCall(), func(a map[string]any) { a["accountId"] = " " }, chooseSender},
		{"nobody is signed in", context.Background(), func(map[string]any) {}, chooseSender},
		{"no address", ownerCall(), func(a map[string]any) { a["address"] = "" }, senderAddressRule},
		{"an address that is not one", ownerCall(), func(a map[string]any) { a["address"] = "news at example.test" }, senderAddressRule},
		{"an address with a name", ownerCall(), func(a map[string]any) { a["address"] = "Example News <news@example.test>" }, senderAddressRule},
		{"two addresses", ownerCall(), func(a map[string]any) { a["address"] = "news@example.test, other@example.test" }, senderAddressRule},
		{"an address carrying a header", ownerCall(), func(a map[string]any) { a["address"] = "news@example.test\r\nBcc: other@example.test" }, senderAddressRule},
		{"no name", ownerCall(), func(a map[string]any) { a["fromName"] = "  " }, senderNameMissing},
		{"a name of 101 characters", ownerCall(), func(a map[string]any) { a["fromName"] = strings.Repeat("é", 101) }, senderNameRule},
		{"a name with a line break", ownerCall(), func(a map[string]any) { a["fromName"] = "Example\nNews" }, senderNameRule},
		{"a reply-to that is not an address", ownerCall(), func(a map[string]any) { a["replyTo"] = "the office" }, senderReplyRule},
		{"a reply-to with a name", ownerCall(), func(a map[string]any) { a["replyTo"] = "Office <reply@example.test>" }, senderReplyRule},
		{"a status outside the two", ownerCall(), func(a map[string]any) { a["status"] = "retired" }, senderStatusRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			_, err := sw.w.handleSaveSender(tc.ctx, saveSenderArgs(tc.mutate), 0)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.calls) != 0 {
				t.Fatalf("a refused sender took the lock or reached the engine: lock %v, calls %v", keys, sw.engine.calls)
			}
		})
	}

	t.Run("the address is stored as one lowercase mailbox", func(t *testing.T) {
		sw := newSaveWorld(t)
		receipt := sw.savedSenderOK(saveSenderArgs(func(a map[string]any) {
			a["address"], a["fromName"], a["replyTo"] = " News@Example.TEST ", strings.Repeat("é", 100), " reply@example.test "
		}))
		if receipt != (savedSender{SenderIdentityID: "news", Status: "active", Saved: true}) {
			t.Errorf("receipt = %+v", receipt)
		}
		writes := sw.engine.writes()
		if len(writes) != 1 {
			t.Fatalf("writes = %v, want the creation alone", writes)
		}
		_, name, args := parseRenderedCall(writes[0].statement)
		if name != "createSenderIdentity" || args["address"] != "news@example.test" || args["replyTo"] != "reply@example.test" ||
			args["fromName"] != strings.Repeat("é", 100) || args["accountId"] != "v1:accounts:account:self" || args["senderIdentityId"] != "news" {
			t.Errorf("%s(%v)", name, args)
		}
		if _, named := args["notes"]; named {
			t.Errorf("a sender with no notes wrote notes %v", args["notes"])
		}
		if p, ok := writes[0].ctx.Value(permitKey{}).(permit); !ok || p != (permit{mutation: "createSenderIdentity", id: "news", account: "self"}) ||
			!auth.OriginFromContext(writes[0].ctx).IsInternal() {
			t.Errorf("the creation carried the permit %+v (%v) and internal origin %v", p, ok, auth.OriginFromContext(writes[0].ctx).IsInternal())
		}
		stored := sw.engine.row("senderIdentity", "news")
		if stored["address"] != "news@example.test" || stored["status"] != "active" {
			t.Errorf("stored %v", stored)
		}
	})

	t.Run("a sender cannot move between organizations", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(senderRow("news", "client-b", "news@example.test", "B News", "active"))
		if _, err := sw.saveSender(saveSenderArgs()); err == nil || err.Error() != senderMoved {
			t.Fatalf("error = %v, want %q", err, senderMoved)
		}
		if writes := sw.engine.writes(); len(writes) != 0 {
			t.Errorf("wrote another organization's sender: %v", writes)
		}
	})

	t.Run("an organization that is not active", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setAccountStatus("self", "archived")
		if _, err := sw.saveSender(saveSenderArgs()); err == nil || err.Error() != notAccessible {
			t.Fatalf("error = %v, want %q", err, notAccessible)
		}
		if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.writes()) != 0 {
			t.Errorf("took the lock %v or wrote", keys)
		}
	})
}

func TestSaveSenderIsInertWhenNothingChanged(t *testing.T) {
	sw := newSaveWorld(t)
	first := sw.savedSenderOK(saveSenderArgs(func(a map[string]any) { a["replyTo"] = "reply@example.test" }))
	if !first.Saved || first.Status != "active" {
		t.Fatalf("first save = %+v", first)
	}

	// The same values again, the address in another case, and the status it
	// has: nothing is written, and the receipt says so.
	for name, mutate := range map[string]func(map[string]any){
		"the same call":            func(a map[string]any) { a["replyTo"] = "reply@example.test" },
		"the address in uppercase": func(a map[string]any) { a["replyTo"], a["address"] = "reply@example.test", "NEWS@example.test" },
		"the status it has":        func(a map[string]any) { a["replyTo"], a["status"] = "reply@example.test", "active" },
	} {
		before := len(sw.engine.writes())
		again := sw.savedSenderOK(saveSenderArgs(mutate))
		if again != (savedSender{SenderIdentityID: "news", Status: "active", Saved: false}) {
			t.Errorf("%s: receipt = %+v", name, again)
		}
		if got := sw.engine.mutations(before); len(got) != 0 {
			t.Errorf("%s: wrote %v", name, got)
		}
	}

	// What changed is written, and only that.
	for _, step := range []struct {
		name   string
		mutate func(map[string]any)
		want   []string
		status string
	}{
		{"a new name", func(a map[string]any) { a["replyTo"], a["fromName"] = "reply@example.test", "Example Letters" }, []string{"updateSenderIdentity"}, "active"},
		{"no reply-to", func(a map[string]any) { a["fromName"] = "Example Letters" }, []string{"updateSenderIdentity"}, "active"},
		{"turned off", func(a map[string]any) { a["fromName"], a["status"] = "Example Letters", "disabled" }, []string{"setSenderIdentityStatus"}, "disabled"},
		{"no status keeps it off", func(a map[string]any) { a["fromName"] = "Example Letters" }, nil, "disabled"},
		{"turned on with notes", func(a map[string]any) {
			a["fromName"], a["status"], a["notes"] = "Example Letters", "active", "The shop's letters."
		},
			[]string{"updateSenderIdentity", "setSenderIdentityStatus"}, "active"},
	} {
		before := len(sw.engine.writes())
		receipt := sw.savedSenderOK(saveSenderArgs(step.mutate))
		got := sw.engine.mutations(before)
		if strings.Join(got, ",") != strings.Join(step.want, ",") || receipt.Status != step.status || receipt.Saved != (len(step.want) > 0) {
			t.Errorf("%s: wrote %v with receipt %+v, want %v and status %s", step.name, got, receipt, step.want, step.status)
		}
	}
	stored := sw.engine.row("senderIdentity", "news")
	if stored["replyTo"] != "" || stored["fromName"] != "Example Letters" || stored["status"] != "active" || stored["notes"] != "The shop's letters." {
		t.Errorf("stored %v: an empty reply-to clears the stored one", stored)
	}
	// An update names the row's own account in its permit, and so does a
	// change of status.
	for _, w := range sw.engine.writes()[1:] {
		_, name, _ := parseRenderedCall(w.statement)
		if p, _ := w.ctx.Value(permitKey{}).(permit); p != (permit{mutation: name, id: "news", account: "self"}) {
			t.Errorf("%s carried the permit %+v", name, p)
		}
	}

	// A sender saved turned off is created, then turned off.
	off := newSaveWorld(t)
	receipt := off.savedSenderOK(saveSenderArgs(func(a map[string]any) { a["status"] = "disabled" }))
	if got := off.engine.mutations(0); strings.Join(got, ",") != "createSenderIdentity,setSenderIdentityStatus" || receipt.Status != "disabled" {
		t.Errorf("wrote %v with receipt %+v", got, receipt)
	}

	// The lock is the sender's, taken once a save and given back.
	if keys, held := sw.gate.snapshot(); held != 0 || len(keys) == 0 || keys[0] != "campaign-sender:news" {
		t.Errorf("locks taken %v, %d still held", keys, held)
	}
	for _, r := range sw.engine.statements("query senderIdentityById") {
		if !memql.FreshReadFromContext(r.ctx) || auth.OriginFromContext(r.ctx).IsInternal() {
			t.Error("the sender is not read fresh as the caller")
		}
	}
}

func TestSaveSenderNeedsSendAuthority(t *testing.T) {
	discoverytest.BothWays(t, testSaveSenderNeedsSendAuthority)
}

func testSaveSenderNeedsSendAuthority(t *testing.T) {
	sw := newSaveWorld(t)
	sw.capable = func(string, string, string) bool { return false }
	if _, err := sw.saveSender(saveSenderArgs()); !errors.Is(err, without(errNoSendAuthority, "see")) {
		t.Fatalf("error = %v, want %q", err, without(errNoSendAuthority, "see"))
	}
	if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
		t.Errorf("took the lock %v", keys)
	}
	if got := sw.engine.statements("query senderIdentityById"); len(got) != 0 || len(sw.engine.writes()) != 0 {
		t.Errorf("read the sender or wrote: %v %v", got, sw.engine.writes())
	}
	if len(sw.asked) != 1 || sw.asked[0] != firstAsked() {
		t.Errorf("asked %+v, want %+v", sw.asked, firstAsked())
	}
}
