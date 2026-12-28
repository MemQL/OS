package campaigns

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// consent_writers_test.go -- the writers of v1:campaigns:consentEvent. Each
// kind is its own mutation, which stamps the kind, so the append-only stream
// can answer the one question it exists for: on whose authority did this
// person's consent change.

// TestASuppressWithNoReasonIsRefusedBeforeTheEngine: the mutation would
// refuse it anyway, but refusing here names the CALLER rather than the
// construct, which is what an operator reading the log needs.
func TestASuppressWithNoReasonIsRefusedBeforeTheEngine(t *testing.T) {
	engine := &fakeEngine{}
	store := NewStore(engine)

	err := store.RecordConsent(context.TODO(), ConsentSuppress, ConsentRecord{
		EventID: "e-1", EmailDigest: strings.Repeat("a", 64), Source: "operator",
	})
	if err == nil {
		t.Fatal("a suppress event with no reason was rendered")
	}
	if n := len(callsWithPrefix(engine, "mutation recordConsentSuppress")); n != 0 {
		t.Error("the call was issued anyway")
	}
}

func TestAnUnknownConsentKindIsRefused(t *testing.T) {
	store := NewStore(&fakeEngine{})
	if err := store.RecordConsent(context.TODO(), "shrugged", ConsentRecord{EventID: "e-1"}); err == nil {
		t.Error("an unknown consent kind was accepted; the three mutations each STAMP their kind, which " +
			"is what keeps the append-only stream trustworthy without a validation step")
	}
}

// TestEveryConsentKindHasAWriter pins the map to the kinds the app writes:
// grant, withdraw and suppress. A provider's bounce and complaint are kinds of
// the stream with no writer here: they come with the provider's feedback.
func TestEveryConsentKindHasAWriter(t *testing.T) {
	for _, kind := range []string{ConsentGrant, ConsentWithdraw, ConsentSuppress} {
		if consentMutations[kind] == "" {
			t.Errorf("consent kind %q has no mutation", kind)
		}
	}
	if len(consentMutations) != 3 {
		t.Errorf("consentMutations has %d entries, want 3", len(consentMutations))
	}
}

// TestTheUnsubscribeEndpointAppendsAWithdrawEvent -- the person's own act,
// one_click, on the record of the owner the token carries, under an id the person
// and their membership decide, so a repeat finds it. The opt-out and the
// person's state are what stop the mail: a withdraw that cannot be written is
// a warning, and the next POST writes it alone.
func TestTheUnsubscribeEndpointAppendsAWithdrawEvent(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	id := withdrawID("r1", pageJoined)
	withdraws := e.statements("mutation recordConsentWithdraw")
	if len(withdraws) != 1 || str(withdraws[0].args, "eventId") != id || str(withdraws[0].args, "source") != "one_click" {
		t.Fatalf("withdraws = %v, want one, one_click, under %s", withdraws, id)
	}
	asTheAppsOwn(t, withdraws[0], "links")
	if withdraws[0].args["ownerUserId"] != stepOwner {
		t.Errorf("the withdraw is on the record of %v, want the token's owner %q", withdraws[0].args["ownerUserId"], stepOwner)
	}
	if e.row("consentEvent", id) == nil {
		t.Error("no withdraw is stored under its id")
	}

	w, e, _, logs := pageWorker(t)
	e.failOnce("mutation recordConsentWithdraw", errors.New("storage unavailable"))
	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
		t.Fatalf("with the withdraw failing: %d, want 200", rr.Code)
	}
	warned := false
	for _, record := range recordsAt(t, logs, "WARN") {
		if record["msg"] == "campaigns: recorded an unsubscribe but not its consent event" && record["error"] != nil {
			warned = true
		}
	}
	if !warned {
		t.Errorf("a failed withdraw was not warned of: %s", logs)
	}
	if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "unsubscribed" {
		t.Errorf("r1 is %q, want unsubscribed with the withdraw failing", status)
	}
	before := len(e.writes())
	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
		t.Fatalf("the repeat: %d", rr.Code)
	}
	if again := e.writes()[before:]; len(again) != 1 || again[0].name != "recordConsentWithdraw" || str(again[0].args, "eventId") != id {
		t.Errorf("the repeat wrote %v, want the withdraw alone", again)
	}
}

// TestTheUnsubscribeEndpointResolvesTheAddressWithoutTheCampaign -- the
// token's account and mailbox are the opt-out's whole scope, and the person
// is read by id: no campaign is read for them, and no audience is walked.
// A token naming a campaign writes what one naming none writes.
func TestTheUnsubscribeEndpointResolvesTheAddressWithoutTheCampaign(t *testing.T) {
	for _, campaign := range []string{"", "camp-1"} {
		w, e, _, _ := pageWorker(t)
		token := mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{
			OwnerUserID: stepOwner, RecipientID: "r1", CampaignID: campaign, AccountID: "self", EmailDigest: pageDigest("r1"),
		})
		if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
			t.Fatalf("campaign %q: status = %d", campaign, rr.Code)
		}
		var names []string
		for _, s := range e.writes() {
			names = append(names, s.name)
		}
		if want := []string{"recordOrganizationSuppression", "recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(names, want) {
			t.Errorf("campaign %q: writes = %v, want %v", campaign, names, want)
		}
		if sup := e.statements("mutation recordOrganizationSuppression"); len(sup) != 1 || str(sup[0].args, "emailDigest") != pageDigest("r1") {
			t.Errorf("campaign %q: the opt-out is %v, want r1's mailbox", campaign, sup)
		}
		if len(e.statements("query recipientById")) != 1 {
			t.Errorf("campaign %q: the person was not read by id, once", campaign)
		}
		if walked := e.statements("query audienceRosterForSend"); len(walked) != 0 {
			t.Errorf("campaign %q: an audience was walked to find one person", campaign)
		}
	}
}
