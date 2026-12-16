package campaigns

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
)

// delivery_id_test.go -- the drift gate on a derivation the DSL owns and Go
// derives again. A send names its delivery row before the row is written
// (the permit of its write, and the delivery id handed to the sender), so
// singleDeliveryRowID reproduces recordCampaignDelivery's `id:` expression. If
// the two diverge, the guard refuses every delivery write the send makes, and
// the email has already gone. The check is against the DSL source: the id
// expression is read out of campaigns/mutations.memql and evaluated by the
// engine's own evaluator.

// TestDeliveryIdDerivationMatchesTheMutation reads the mutation, asserts the
// expression's shape, and then evaluates it: the expression as the file
// writes it derives the ids singleDeliveryRowID derives, and one is pinned as
// a literal so the two cannot move together.
func TestDeliveryIdDerivationMatchesTheMutation(t *testing.T) {
	block := mutationBlock(t, campaignsDSL(t, "mutations.memql"), "mutation delivery recordCampaignDelivery")
	const want = `id: hash(hash(args.requestId) + hash(canonicalId(args.recipientId, "recipient")))`
	if got := collapsedExprAt(t, block, "id:"); got != want {
		t.Fatalf("recordCampaignDelivery's derived id has changed.\n got: %s\nwant: %s\n\n"+
			"campaigns/delivery_id.go derives this id again in Go, for the permit of a delivery's write and "+
			"the delivery id a send hands the sender. Update singleDeliveryRowID to match.", got, want)
	}

	derive := deliveryIDFromTheMutation(t)
	for _, c := range []struct{ request, recipient string }{
		{"newsletter-abcdefgh", "rec-1"},
		{"newsletter-abcdefgh", "v1:campaigns:recipient:rec-1"},
		{"journey-" + strings.Repeat("ab", 32) + "-welcome", "r1"},
	} {
		args := map[string]any{"requestId": c.request, "recipientId": c.recipient}
		if got, want := derive(args), singleDeliveryRowID(c.request, c.recipient); got != want {
			t.Errorf("for request %q and recipient %q the mutation derives %s and singleDeliveryRowID derives %s",
				c.request, c.recipient, got, want)
		}
	}
	// Computed outside this package (sha256 of sha256("newsletter-abcdefgh")
	// then sha256("v1:campaigns:recipient:rec-1")), so the two derivations
	// cannot drift together.
	const pinned = "f050471c6208aae326b95e88789aaa908707842e0c548cab049d849479616bab"
	if got := singleDeliveryRowID("newsletter-abcdefgh", "rec-1"); got != pinned {
		t.Errorf("singleDeliveryRowID(newsletter-abcdefgh, rec-1) = %s, want %s", got, pinned)
	}
}

// deliveryIDFromTheMutation parses the id expression out of the DSL source of
// recordCampaignDelivery and returns the function that evaluates it over a
// call's arguments with the engine's own evaluator: what the engine stamps as
// the row's id for those arguments. canonicalId builds the id as the engine
// does (canonicalizeIdValue): a blank value is blank, a bare one is put under
// the concept, one already under it is kept, and one under another concept is
// an error.
func deliveryIDFromTheMutation(t *testing.T) func(args map[string]any) string {
	t.Helper()
	block := mutationBlock(t, campaignsDSL(t, "mutations.memql"), "mutation delivery recordCampaignDelivery")
	idExpr := collapsedExprAt(t, block, "id:")
	expr, err := parser.ParseV1Expression(strings.TrimPrefix(idExpr, "id: "))
	if err != nil {
		t.Fatalf("the id expression does not parse: %v", err)
	}
	concepts := map[string]string{"recipient": recipientConcept, recipientConcept: recipientConcept}
	opts := memql.EvalOptions{CanonicalID: func(_ context.Context, value any, concept string) (string, error) {
		c, ok := concepts[concept]
		if !ok {
			return "", fmt.Errorf("canonicalId: unknown concept %q", concept)
		}
		v := strings.TrimSpace(fmt.Sprint(value))
		switch {
		case v == "":
			return "", nil
		case !strings.Contains(v, ":"):
			return id.BuildNodeId(c, v), nil
		case strings.HasPrefix(v, c+":"):
			return v, nil
		}
		return "", fmt.Errorf("canonicalId: id %q is not under %q", v, c)
	}}
	return func(args map[string]any) string {
		t.Helper()
		v, err := memql.EvalExpr(context.Background(), expr, memql.MapScope{"args": args}, opts)
		if err != nil {
			t.Fatalf("evaluating the id for %v: %v", args, err)
		}
		derived, ok := v.(string)
		if !ok {
			t.Fatalf("the id for %v is %T, not text", args, v)
		}
		return derived
	}
}

// TestSingleDeliveryRowIdIsPerRequestAndPerRecipient: two requests to one
// person are two rows, one request to two people are two rows, and the id is
// a hex sha256.
func TestSingleDeliveryRowIdIsPerRequestAndPerRecipient(t *testing.T) {
	a := singleDeliveryRowID("newsletter-aaaaaaaa", "rec-1")
	if b := singleDeliveryRowID("journey-bbbbbbbb-step1", "rec-1"); a == b {
		t.Error("two requests to one person share a ledger row")
	}
	if b := singleDeliveryRowID("newsletter-aaaaaaaa", "rec-2"); a == b {
		t.Error("one request to two people shares a ledger row")
	}
	if b := singleDeliveryRowID("newsletter-aaaaaaaa", "v1:campaigns:recipient:rec-1"); a != b {
		t.Errorf("a bare recipient id and its canonical spelling derived different rows (%s vs %s)", a, b)
	}
	if len(a) != 64 {
		t.Errorf("the id is %d characters, want 64 (hex sha256)", len(a))
	}
}

// TestDeliveryRowIdIsPerPartHashed pins the property the derivation exists
// for: no separator inside an id can make two different (request, recipient)
// pairs land on one row. Concatenating the raw ids and hashing once would be
// a collision surface.
func TestDeliveryRowIdIsPerPartHashed(t *testing.T) {
	// Two pairs whose raw concatenations are identical and whose per-part
	// hashes are not.
	if singleDeliveryRowID("request-ab", "c") == singleDeliveryRowID("request-a", "bc") {
		t.Error("two different (request, recipient) pairs derived the same delivery id. The parts are " +
			"hashed before they are joined precisely so no id can forge a collision")
	}
}

func TestDeliveryRowIdIsStableAndCanonicalizing(t *testing.T) {
	bareID := singleDeliveryRowID("newsletter-abcdefgh", "rec-1")
	canonical := singleDeliveryRowID("newsletter-abcdefgh", "v1:campaigns:recipient:rec-1")
	if bareID != canonical {
		t.Errorf("a bare recipient id and its canonical spelling derived different delivery ids (%s vs %s). "+
			"canonicalId() normalizes both to the tagged form, so the Go must too: the send holds bare ids "+
			"and the mutation is handed the same ones", bareID, canonical)
	}
	if canonicalIDFor(recipientConcept, "  ") != "" || canonicalIDFor(recipientConcept, " rec-1 ") != "v1:campaigns:recipient:rec-1" {
		t.Error("canonicalIDFor does not trim, or gives a blank id a concept")
	}
	if singleDeliveryRowID("newsletter-abcdefgh", "rec-1") != bareID {
		t.Error("the derivation is not deterministic")
	}
}
