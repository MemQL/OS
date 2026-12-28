package campaigns

import (
	"context"
	"errors"
	"testing"
)

// organization_test.go -- a step's email names a template, a person and a
// sender, and all three must be of one organization, the one the send is for
// and writes its records in. The app may read every one of them; reading is
// not sending.

func TestRecipientSendCannotMixOrganizationsEvenWhenEveryResourceIsReadable(t *testing.T) {
	for _, resource := range []string{"template", "recipient", "sender", "no sender"} {
		t.Run(resource, func(t *testing.T) {
			sw := newSendWorld(t)
			switch resource {
			case "template":
				sw.e.change("template", "t1", func(r map[string]any) { r["accountId"] = "v1:accounts:account:client-b" })
			case "recipient":
				sw.e.change("recipient", "r1", func(r map[string]any) { r["accountId"] = "v1:accounts:account:client-b" })
			case "sender":
				sw.e.change("senderIdentity", "snd1", func(r map[string]any) { r["accountId"] = "v1:accounts:account:client-b" })
			}
			args := stepArgs(stepRequest)
			if resource == "no sender" {
				delete(args, "senderIdentityId")
			}
			if _, err := sw.stepWith(args, singleSend{}); err == nil {
				t.Fatal("a send across organizations was accepted")
			}
			if calls := sw.m.callsTo(""); len(calls) != 0 {
				t.Fatalf("the sender was called before the organization was checked: %v", calls)
			}
			if writes := sw.e.writes(); len(writes) != 0 {
				t.Errorf("something was written: %v", writes)
			}
		})
	}
}

func TestRecipientSendPersistsOrganizationOnDelivery(t *testing.T) {
	sw := newSendWorld(t)
	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatal(err)
	}
	if sw.m.postCount() != 1 {
		t.Fatal("the organization's send did not go")
	}
	written := sw.e.statements("mutation recordCampaignDelivery")
	if len(written) == 0 {
		t.Fatal("no delivery was written")
	}
	for _, s := range written {
		asTheAppsOwn(t, s, "journeys")
		if s.args["ownerUserId"] != stepOwner {
			t.Errorf("the delivery is on the record of %v, want the owner the send was made for", s.args["ownerUserId"])
		}
		if s.args["accountId"] != "v1:accounts:account:self" {
			t.Errorf("the delivery names the organization %v, want v1:accounts:account:self", s.args["accountId"])
		}
		if s.permit != (permit{mutation: "recordCampaignDelivery", id: singleDeliveryRowID(stepRequest, "r1"), account: "self"}) {
			t.Errorf("the delivery carried the permit %+v", s.permit)
		}
	}
	for _, s := range sw.e.statements("mutation recordCampaignSingleSend") {
		if s.args["accountId"] != "v1:accounts:account:self" || s.permit != (permit{mutation: "recordCampaignSingleSend", id: stepReceiptID(stepRequest), account: "self"}) {
			t.Errorf("the receipt was written with the organization %v and the permit %+v", s.args["accountId"], s.permit)
		}
	}
}

// TestAStepSendsWhateverItsOwnerMayDo: a step's email is the organization's
// own. What the automation's owner may do, who may have left, is never asked.
func TestAStepSendsWhateverItsOwnerMayDo(t *testing.T) {
	sw := newSendWorld(t)
	sw.w.capable = func(_ context.Context, account, verb, resource string) bool {
		t.Errorf("the send asked for a right: %s of %s in %s", verb, resource, account)
		return false
	}
	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatal(err)
	}
	if n := sw.m.postCount(); n != 1 {
		t.Fatalf("%d emails went, want one", n)
	}
}

// TestAClosedOrganizationSendsNothing: nothing goes out for an organization
// that is not active. The step waits for it, spending no attempt; one that is
// not there is refused.
func TestAClosedOrganizationSendsNothing(t *testing.T) {
	for name, close := range map[string]func(e *sendEngine){
		"not active": func(e *sendEngine) {
			e.change("account", "self", func(row map[string]any) { row["status"] = "archived" })
		},
		"not there": func(e *sendEngine) { e.removeRow("account", "self") },
	} {
		t.Run(name, func(t *testing.T) {
			sw := newSendWorld(t)
			close(sw.e)
			_, err := sw.step(stepRequest, singleSend{})
			var held sendHeld
			if waits := errors.As(err, &held); err == nil || waits != (name == "not active") || isUndecided(err) {
				t.Fatalf("err = %v", err)
			}
			if calls := sw.m.callsTo(""); len(calls) != 0 {
				t.Fatalf("the sender was called: %v", calls)
			}
			if writes := sw.e.writes(); len(writes) != 0 {
				t.Errorf("something was written: %v", writes)
			}
		})
	}
}
