package shopper

import (
	"context"
	"testing"
)

// The evidence rides the context, so only server code can set it: a context
// with none answers false, and the value set is the value read.
func TestEvidenceRidesTheContext(t *testing.T) {
	if _, ok := EvidenceFrom(context.Background()); ok {
		t.Fatal("a bare context carries evidence")
	}
	ev := Evidence{ClientAddress: "198.51.100.7", UserAgent: "Example Browser/1.0"}
	got, ok := EvidenceFrom(ContextWithEvidence(context.Background(), ev))
	if !ok || got != ev {
		t.Fatalf("the context carries %+v (%v), want %+v", got, ok, ev)
	}
}

func TestPrivateInputDoesNotEnterStatement(t *testing.T) {
	fields := map[string]any{"body": "sensitive", "requestToken": "private"}
	site := Site{ID: "shop", StoreID: "store"}
	ctx, args := privateInput(t.Context(), site, "submit", fields, true)
	args["siteId"] = site.ID
	if len(args) != 1 {
		t.Fatal("private input reached engine arguments")
	}
	if _, _, ok := PrivateInput(ctx, "read"); ok {
		t.Fatal("wrong construct")
	}
	bound, v, ok := PrivateInput(ctx, "submit")
	if !ok || bound.ID != "shop" || v["body"] != "sensitive" || len(v) != 2 {
		t.Fatal("private input not scoped")
	}
}
