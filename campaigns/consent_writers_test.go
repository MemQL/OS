package campaigns

import (
	"context"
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
