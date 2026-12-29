package email

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// The owner's builtins that seal the delivery report receiver as an instance
// secret, and clear it.

// receiverArgs are the builtin's arguments for the tests' receiver.
func receiverArgs() map[string]any {
	return map[string]any{"accountId": feedbackAccount, "secret": feedbackBearer, "subscription": feedbackSubscription, "topic": feedbackTopic}
}

// runReceiver runs the email plug-in's capability name as ctx with args, and
// returns the reply its one node carries.
func (f *connectionFixture) runReceiver(t *testing.T, ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	t.Helper()
	for _, capability := range f.service.Capabilities() {
		if capability.Name != name {
			continue
		}
		nodes, err := capability.Handler(ctx, args, 0)
		if err != nil {
			return nil, err
		}
		if len(nodes) != 1 || nodes[0].Concept != "integration:email:result" {
			t.Fatalf("%s answered %+v, want one node of integration:email:result", name, nodes)
		}
		var reply map[string]any
		if err := json.Unmarshal(nodes[0].Payload, &reply); err != nil {
			t.Fatalf("%s answered %s: %v", name, nodes[0].Payload, err)
		}
		return reply, nil
	}
	t.Fatalf("the email plug-in has no capability %s", name)
	return nil, nil
}

// opened is the receiver the i-th write sealed, opened.
func (f *connectionFixture) opened(t *testing.T, i int) map[string]string {
	t.Helper()
	plain, err := secret.Decrypt(f.written[i]["encryptedValue"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var receiver map[string]string
	if err := json.Unmarshal([]byte(plain), &receiver); err != nil {
		t.Fatalf("the sealed receiver is not a JSON object: %v", err)
	}
	return receiver
}

// TestReceiverNeedsTheClusterOwner: only a signed-in cluster owner sets or
// clears the receiver. Anyone else is refused before anything is held, looked
// up or written.
func TestReceiverNeedsTheClusterOwner(t *testing.T) {
	discoverytest.BothWays(t, testReceiverNeedsTheClusterOwner)
}

func testReceiverNeedsTheClusterOwner(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), "system:email:receiver-test")
	if err != nil {
		t.Fatal(err)
	}
	as := func(ac *auth.AccessContext) context.Context {
		return auth.ContextWithClaims(auth.ContextWithAccess(context.Background(), ac), map[string]any{"sub": ac.UserId})
	}
	for name, ctx := range map[string]context.Context{
		"no access":         context.Background(),
		"a developer":       as(&auth.AccessContext{UserId: "developer-1", Role: auth.RoleDeveloper}),
		"a synthetic owner": as(&auth.AccessContext{UserId: "owner-1", Role: auth.RoleOwner, Synthetic: true}),
		"the instance":      instance,
	} {
		for _, capability := range []string{"setFeedbackReceiver", "clearFeedbackReceiver"} {
			f := newConnectionFixture(t)
			f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
			reply, err := f.runReceiver(t, ctx, capability, receiverArgs())
			if !errors.Is(err, memql.ErrCapabilityNotHeld) || reply != nil {
				t.Errorf("%s by %s answered %v (%v), want a refusal of a capability not held", capability, name, reply, err)
			}
			if len(f.events) != 0 {
				t.Errorf("%s by %s made %v, want nothing", capability, name, f.events)
			}
		}
	}
}

// TestNeitherABadgeNorAProgramChangesAConnection: the connection and the receiver
// last longer than a badge at a shared terminal or a program that runs for a person.
// So neither sets one of them or clears the receiver for an owner, whatever role the
// terminal leaves them. Both are told that the owner does it signed in as themselves,
// before anything is held, asked, looked up or written.
func TestNeitherABadgeNorAProgramChangesAConnection(t *testing.T) {
	discoverytest.BothWays(t, testNeitherABadgeNorAProgramChangesAConnection)
}

func testNeitherABadgeNorAProgramChangesAConnection(t *testing.T) {
	for who, claims := range map[string]map[string]any{
		"a badge limited to owner":     {"class": "badge", "role_ceiling": "owner"},
		"a badge limited to developer": {"class": "badge", "role_ceiling": "developer"},
		"a program":                    {"class": "app_session"},
	} {
		claims["sub"], claims["role"] = "owner-1", "owner"
		ctx := auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(claims))
		for capability, args := range map[string]map[string]any{
			"setConnection":         {"endpoint": connectionEndpoint, "accessKey": connectionKey},
			"setFeedbackReceiver":   receiverArgs(),
			"clearFeedbackReceiver": nil,
		} {
			f := newConnectionFixture(t)
			f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
			reply, err := f.runReceiver(t, ctx, capability, args)
			if !auth.IsPersonSessionRequired(err) || reply != nil {
				t.Errorf("%s by %s answered %v (%v), want its refusal", capability, who, reply, err)
			}
			if len(f.events) != 0 {
				t.Errorf("%s by %s made %v, want nothing", capability, who, f.events)
			}
		}
	}
}

// TestReceiverSealsTheReceiver: the owner's receiver is sealed as one instance
// secret, EMAIL_ACS_FEEDBACK, under its hold, written as the owner: the
// account, the secret, the subscription and the topic, opened only by the
// master key. The row carries the secret's fingerprint, and the reply the
// receiver without its secret. A second receiver is written over the row it
// finds.
func TestReceiverSealsTheReceiver(t *testing.T) {
	discoverytest.BothWays(t, testReceiverSealsTheReceiver)
}

func testReceiverSealsTheReceiver(t *testing.T) {
	f := newConnectionFixture(t)
	reply, err := f.runReceiver(t, connectionOwnerContext(), "setFeedbackReceiver", receiverArgs())
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := secret.Fingerprint(feedbackBearer)
	want := map[string]any{"reason": "ok", "accountId": feedbackAccount, "subscription": feedbackSubscription, "topic": feedbackTopic, "fingerprint": fingerprint}
	if !maps.Equal(reply, want) {
		t.Errorf("the receiver answered %v, want %v", reply, want)
	}
	if printed, _ := json.Marshal(reply); strings.Contains(string(printed), feedbackBearer) {
		t.Error("the reply holds the secret")
	}
	if want := []string{"hold email:feedback", "find " + FeedbackSecret, "write " + FeedbackSecret, "release email:feedback"}; !slices.Equal(f.events, want) {
		t.Errorf("the receiver made %v, want %v", f.events, want)
	}
	row := f.written[0]
	if row["fingerprint"] != fingerprint || row["addedBy"] != "owner-1" || f.writers[0] != writesTheConnection() || row["active"] != true || strings.Contains(row["encryptedValue"].(string), feedbackBearer) {
		t.Errorf("the receiver was written as %s with %v, want the owner's sealed row with the secret's fingerprint", f.writers[0], row)
	}
	if got := f.opened(t, 0); !maps.Equal(got, map[string]string{"accountId": feedbackAccount, "secret": feedbackBearer, "subscription": feedbackSubscription, "topic": feedbackTopic}) {
		t.Errorf("the sealed receiver opens as %v", got)
	}
	if !f.fresh[0] {
		t.Error("the receiver's row was looked up from a cache")
	}

	f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
	if _, err := f.runReceiver(t, connectionOwnerContext(), "setFeedbackReceiver", receiverArgs()); err != nil {
		t.Fatal(err)
	}
	if id := f.written[1]["id"]; id != "receiver-row" {
		t.Errorf("a second receiver was written to the row %v, want the one found", id)
	}
}

// TestReceiverRefusesWhatEventGridCannotSend: an account that is not a bare
// id, a secret of fewer than 32 characters or of any but a bearer token's
// characters, a subscription name Event Grid does not take and a topic that
// is not an ACS resource's id are refused by their reason, with nothing held,
// looked up or written. Two rows of the receiver's name are refused too, and
// nothing is written.
func TestReceiverRefusesWhatEventGridCannotSend(t *testing.T) {
	discoverytest.BothWays(t, testReceiverRefusesWhatEventGridCannotSend)
}

func testReceiverRefusesWhatEventGridCannotSend(t *testing.T) {
	for name, c := range map[string]struct {
		field, value, reason string
	}{
		"no account":                   {"accountId", "", "account_invalid"},
		"a canonical account":          {"accountId", "v1:accounts:account:self", "account_invalid"},
		"an account with a slash":      {"accountId", "self/x", "account_invalid"},
		"a short secret":               {"secret", strings.Repeat("s", 31), "secret_invalid"},
		"a secret with a space":        {"secret", feedbackBearer + " x", "secret_invalid"},
		"a secret with a comma":        {"secret", feedbackBearer + ",x", "secret_invalid"},
		"a secret over 256 characters": {"secret", strings.Repeat("s", 257), "secret_invalid"},
		"no subscription":              {"subscription", "", "subscription_invalid"},
		"a subscription with a dot":    {"subscription", "feedback.test", "subscription_invalid"},
		"a subscription of 2":          {"subscription", "ab", "subscription_invalid"},
		"no topic":                     {"topic", "", "topic_invalid"},
		"a topic of another provider":  {"topic", strings.Replace(feedbackTopic, "Microsoft.Communication", "Microsoft.Storage", 1), "topic_invalid"},
		"a topic with a space":         {"topic", feedbackTopic + " x", "topic_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConnectionFixture(t)
			args := receiverArgs()
			args[c.field] = c.value
			reply, err := f.runReceiver(t, connectionOwnerContext(), "setFeedbackReceiver", args)
			if err != nil || !maps.Equal(reply, map[string]any{"reason": c.reason}) {
				t.Errorf("the receiver answered %v (%v), want only the reason %s", reply, err, c.reason)
			}
			if len(f.events) != 0 {
				t.Errorf("a refused receiver made %v, want nothing", f.events)
			}
		})
	}
	f := newConnectionFixture(t)
	f.found = map[string][]string{FeedbackSecret: {"row-a", "row-b"}}
	for _, capability := range []string{"setFeedbackReceiver", "clearFeedbackReceiver"} {
		reply, err := f.runReceiver(t, connectionOwnerContext(), capability, receiverArgs())
		if err != nil || !maps.Equal(reply, map[string]any{"reason": "secret_name_ambiguous"}) {
			t.Errorf("%s with two rows answered %v (%v), want secret_name_ambiguous", capability, reply, err)
		}
	}
	if len(f.written) != 0 {
		t.Errorf("with two rows %d were written, want none", len(f.written))
	}
}

// TestReceiverClears: clearing seals an empty receiver over the row it finds,
// inactive, which takes no report; with no row it writes nothing. Either way
// it answers ok.
func TestReceiverClears(t *testing.T) { discoverytest.BothWays(t, testReceiverClears) }

func testReceiverClears(t *testing.T) {
	f := newConnectionFixture(t)
	f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
	reply, err := f.runReceiver(t, connectionOwnerContext(), "clearFeedbackReceiver", nil)
	if err != nil || !maps.Equal(reply, map[string]any{"reason": "ok", "cleared": true}) {
		t.Fatalf("clearing answered %v (%v), want ok and cleared", reply, err)
	}
	if want := []string{"hold email:feedback", "find " + FeedbackSecret, "write " + FeedbackSecret, "release email:feedback"}; !slices.Equal(f.events, want) {
		t.Errorf("clearing made %v, want %v", f.events, want)
	}
	if row := f.written[0]; row["id"] != "receiver-row" || row["active"] != false || len(f.opened(t, 0)) != 0 {
		t.Errorf("clearing wrote %v opening as %v, want the row found, inactive, sealing an empty receiver", row, f.opened(t, 0))
	}
	f = newConnectionFixture(t)
	reply, err = f.runReceiver(t, connectionOwnerContext(), "clearFeedbackReceiver", nil)
	if err != nil || !maps.Equal(reply, map[string]any{"reason": "ok", "cleared": false}) || len(f.written) != 0 {
		t.Errorf("clearing with no receiver answered %v (%v) and wrote %d rows, want ok, not cleared, and none", reply, err, len(f.written))
	}
}

// TestReceiverWritesNothingOnceItsHoldIsLost: a receiver whose hold is lost
// before its write writes nothing.
func TestReceiverWritesNothingOnceItsHoldIsLost(t *testing.T) {
	discoverytest.BothWays(t, testReceiverWritesNothingOnceItsHoldIsLost)
}

func testReceiverWritesNothingOnceItsHoldIsLost(t *testing.T) {
	for _, capability := range []string{"setFeedbackReceiver", "clearFeedbackReceiver"} {
		f := newConnectionFixture(t)
		f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
		f.lostAt = 1
		if reply, err := f.runReceiver(t, connectionOwnerContext(), capability, receiverArgs()); !errors.Is(err, memql.ErrWriteGateLost) || reply != nil {
			t.Errorf("%s with its hold lost answered %v (%v), want the loss", capability, reply, err)
		}
		if len(f.written) != 0 {
			t.Errorf("%s with its hold lost wrote %d rows", capability, len(f.written))
		}
	}
}
