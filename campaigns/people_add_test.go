package campaigns

// people_add_test.go -- campaignAddPerson, over peopleWorld with its list made
// one that asks people to confirm.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// addingWorld is peopleWorld whose list asks people to confirm, through the
// automation that is on.
func addingWorld(t *testing.T) *sendWorld {
	t.Helper()
	sw := peopleWorld(t)
	sw.w.maxAudience = 100
	sw.e.change("audience", "letters", func(row map[string]any) { row["confirmation"] = "required" })
	sw.e.setRow("journey", asksRow(nil))
	return sw
}

// asksRow is the automation that asks who joins letters to confirm, with more
// over it.
func asksRow(more map[string]any) map[string]any {
	row := storedJourneyRow("asks", "self", "active", map[string]any{
		"trigger": map[string]any{"kind": "joined", "audienceId": "letters"},
		"steps": []any{
			map[string]any{"id": "ask", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1"},
			map[string]any{"id": "wait", "kind": "confirm", "timeoutDays": 7},
		},
	})
	maps.Copy(row, more)
	return row
}

func (sw *sendWorld) add(args map[string]any) (map[string]any, error) {
	sw.t.Helper()
	call := map[string]any{"audienceId": "letters", "email": "New.Person@example.test", "displayName": "New"}
	maps.Copy(call, args)
	nodes, err := sw.w.handleAddPerson(ownerCall(), call, 0)
	if err != nil {
		return nil, err
	}
	return commandAnswer(sw.t, nodes), nil
}

func (sw *sendWorld) written() (names []string) {
	for _, s := range sw.e.statements("mutation ") {
		names = append(names, s.name)
	}
	return names
}

// TestAPersonAddedByHandWaitsToConfirm: they are pending, by the id their own
// sign-up would have, with no consent written for them, and once.
func TestAPersonAddedByHandWaitsToConfirm(t *testing.T) {
	sw := addingWorld(t)
	var logged bytes.Buffer
	sw.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	id := newsletterRecipientID(newsletterSignupID("letters", "new.person@example.test"))
	got, err := sw.add(nil)
	if want := map[string]any{"reason": "ok", "audienceId": "letters", "recipientId": id, "added": true, "stands": "pending"}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("answered %v, %v, want %v", got, err, want)
	}
	row := sw.e.row("recipient", id)
	if row["subscriptionStatus"] != "pending" || row["email"] != "new.person@example.test" || row["source"] != "manual" || row["displayName"] != "New" || str(row, "confirmedAt") != "" {
		t.Errorf("the person is %v", row)
	}
	if got, err := sw.add(nil); err != nil || got["added"] != false || got["stands"] != "pending" || got["recipientId"] != id {
		t.Errorf("added again, answered %v, %v", got, err)
	}
	if wrote := sw.written(); !slices.Equal(wrote, []string{"addRecipient"}) {
		t.Errorf("wrote %v, want the person once and no consent", wrote)
	}
	if logged.Len() != 0 {
		t.Errorf("logged %s", logged.String())
	}
}

// TestWhoIsNotAddedByHand: nobody who left, bounced or complained comes back,
// a person on the list stays as they are, and a list that would never ask is
// no list to add to. Nothing is written.
func TestWhoIsNotAddedByHand(t *testing.T) {
	journey := func(more map[string]any) func(*sendWorld) {
		return func(sw *sendWorld) { sw.e.setRow("journey", asksRow(more)) }
	}
	audience := func(field, value string) func(*sendWorld) {
		return func(sw *sendWorld) {
			sw.e.change("audience", "letters", func(row map[string]any) { row[field] = value })
		}
	}
	for name, c := range map[string]struct {
		world   func(*sendWorld)
		email   string
		message string
		stands  string
	}{
		"confirmed already":              {email: "ADA@example.test", stands: "confirmed"},
		"waiting already":                {email: "cam@example.test", stands: "pending"},
		"left the list":                  {email: "dee@example.test", message: addOptedOut},
		"bounced":                        {email: "eli@example.test", message: addOptedOut},
		"complained":                     {email: "fay@example.test", message: addOptedOut},
		"on the shared opt-out list":     {email: "hal@example.test", message: addOptedOut},
		"left another list here":         {world: func(sw *sendWorld) { sw.optOut("new.person@example.test", "unsubscribed", "") }, message: addOptedOut},
		"no address":                     {email: "new person", message: addNeedsAddress},
		"two addresses":                  {email: "a@example.test,b@example.test", message: addNeedsAddress},
		"a list that asks nobody":        {world: audience("confirmation", "none"), message: addNeedsConfirmation},
		"an archived list":               {world: audience("status", "archived"), message: errNewsletterAudience.Error()},
		"a paused automation":            {world: journey(map[string]any{"status": "paused"}), message: addNeedsAutomation},
		"an automation of another list":  {world: journey(map[string]any{"trigger": map[string]any{"kind": "joined", "audienceId": "other"}}), message: addNeedsAutomation},
		"an automation for later people": {world: journey(map[string]any{"trigger": map[string]any{"kind": "confirmed", "audienceId": "letters"}}), message: addNeedsAutomation},
		"an automation that never asks": {world: journey(map[string]any{"steps": []any{
			map[string]any{"id": "hi", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1"}}}), message: addNeedsAutomation},
		"a full list": {world: func(sw *sendWorld) { sw.w.maxAudience = 9 }, message: addListFull},
	} {
		t.Run(name, func(t *testing.T) {
			sw := addingWorld(t)
			if c.world != nil {
				c.world(sw)
			}
			args := map[string]any{}
			if c.email != "" {
				args["email"] = c.email
			}
			got, err := sw.add(args)
			if err != nil {
				t.Fatal(err)
			}
			if c.message != "" && (got["reason"] != "refused" || got["message"] != c.message) || c.message == "" && (got["added"] != false || got["stands"] != c.stands) {
				t.Errorf("answered %v", got)
			}
			if wrote := sw.written(); len(wrote) != 0 {
				t.Errorf("wrote %v", wrote)
			}
		})
	}
}

func TestAddingByHandNeedsTheRightsAndTheLocks(t *testing.T) {
	discoverytest.BothWays(t, testAddingByHandNeedsTheRightsAndTheLocks)
}

func testAddingByHandNeedsTheRightsAndTheLocks(t *testing.T) {
	for _, missing := range toSend(writePart) {
		sw := addingWorld(t)
		sw.w.capable = withoutRight(missing)
		if _, err := sw.add(nil); !errors.Is(err, missing) {
			t.Errorf("without %v it answered %v", missing, err)
		}
		if wrote := sw.written(); len(wrote) != 0 {
			t.Errorf("without %v it wrote %v", missing, wrote)
		}
	}

	// Somebody the form adds while this waits for the list's lock is found
	// under it.
	sw := addingWorld(t)
	take := sw.w.hold
	sw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		row := sendRecipientRow("by-form", "self", "new.person@example.test", "subscribed")
		row["confirmedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
		sw.e.setRow("recipient", row)
		return take(ctx, keys...)
	}
	if got, err := sw.add(nil); err != nil || got["added"] != false || got["stands"] != "confirmed" {
		t.Errorf("answered %v, %v, want the person the form added", got, err)
	}
}

// lostHold is a hold whose session ended after it was taken.
type lostHold struct{ gateHold }

func (lostHold) Verify(context.Context) error { return memql.ErrWriteGateLost }

func TestAnAddWhoseLockIsLostWritesNobody(t *testing.T) {
	sw := addingWorld(t)
	take := sw.w.hold
	sw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		hold, err := take(ctx, keys...)
		return lostHold{hold}, err
	}
	if got, err := sw.add(nil); err != nil || got["reason"] != "refused" || !strings.Contains(str(got, "message"), "Try again") {
		t.Errorf("answered %v, %v, want to be asked to try again", got, err)
	}
	if wrote := sw.written(); len(wrote) != 0 {
		t.Errorf("wrote %v", wrote)
	}
}

func TestTwoAddsOfOneAddressAtOnceLeaveOnePerson(t *testing.T) {
	sw := addingWorld(t)
	before := len(sw.e.rows["recipient"])
	answers := make(chan map[string]any, 2)
	for _, address := range []string{"race@example.test", "Race@Example.test"} {
		go func() {
			nodes, err := sw.w.handleAddPerson(ownerCall(), map[string]any{"audienceId": "letters", "email": address}, 0)
			var got map[string]any
			if err != nil || len(nodes) != 1 || json.Unmarshal(nodes[0].Payload, &got) != nil {
				got = map[string]any{"error": err}
			}
			answers <- got
		}()
	}
	one, two := <-answers, <-answers
	if one["added"] == two["added"] || one["recipientId"] == nil || one["recipientId"] != two["recipientId"] {
		t.Errorf("answered %v and %v, want one to add the person and the other to find them", one, two)
	}
	if n := len(sw.e.rows["recipient"]) - before; n != 1 {
		t.Errorf("%d people were added, want 1", n)
	}
}
