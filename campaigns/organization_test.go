package campaigns

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// organization_test.go -- a step's email names a template, a person and a
// sender, and all three must be of one organization, the one the send writes
// its records in. The owner may read every one of them; reading is not
// sending.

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
		if s.user != stepOwner || s.synthetic {
			t.Errorf("the delivery was written as %q (instance %v), want the owner the send was made for", s.user, s.synthetic)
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

// TestReadableOrganizationCannotSendWithoutCurrentWriteAuthority: every row
// stays readable while the right to send is taken away. Reading never
// suffices to send mail.
func TestReadableOrganizationCannotSendWithoutCurrentWriteAuthority(t *testing.T) {
	sw := newSendWorld(t)
	var mu sync.Mutex
	var checked []string
	sw.w.capable = func(_ context.Context, account, _, _ string) bool {
		mu.Lock()
		defer mu.Unlock()
		checked = append(checked, account)
		return false
	}

	_, err := sw.step(stepRequest, singleSend{})
	if !errors.Is(err, errNoSendAuthority) || !strings.Contains(err.Error(), "write permission") {
		t.Fatalf("err = %v, want %v", err, errNoSendAuthority)
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Fatal("mail went without the right to send")
	}
	if !slices.Equal(checked, []string{"self"}) {
		t.Fatalf("the send asked for the right to send in %v, want self once", checked)
	}
}
