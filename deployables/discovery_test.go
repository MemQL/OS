package deployables

import "testing"

func TestReviewedSectionActions(t *testing.T) {
	tracking := operation{fields: map[string]any{"tracking": struct{}{}}}
	discard := operation{fields: map[string]any{"review": struct{}{}}}
	p := &operationPage{Section: "tracking"}
	if !reviewedSectionAction(p, "", "checkSource", tracking) || reviewedSectionAction(p, "", "unreviewed", tracking) ||
		reviewedSectionAction(p, "", "archiveSource", discard) || reviewedSectionAction(p, "", "discardAnalysis", discard) {
		t.Fatal("a source action crossed its section or review")
	}
	p.Section = "history"
	if !reviewedSectionAction(p, "run", "discardAnalysis", discard) || reviewedSectionAction(p, "", "discardAnalysis", discard) ||
		reviewedSectionAction(p, "run", "restoreSource", tracking) {
		t.Fatal("expected only the selected stale analysis")
	}
	p.Section = "accessPending"
	fields := map[string]any{"applicationId": "app", "transition": "grantFailed", "expectedPosition": "app-3"}
	decision := operation{name: "builtin wholesaleRecordDecision", fields: fields}
	if !reviewedSectionAction(p, "app", "grantFailed", decision) || reviewedSectionAction(p, "other", "grantFailed", decision) ||
		reviewedSectionAction(p, "app", "grantVerified", decision) || reviewedSectionAction(p, "app", "grantFailed", tracking) {
		t.Fatal("decision must match its selected application and planned transition")
	}
	fields["expectedPosition"] = "other-3"
	if reviewedSectionAction(p, "app", "grantFailed", decision) {
		t.Fatal("foreign position accepted")
	}
	delete(fields, "expectedPosition")
	if reviewedSectionAction(p, "app", "grantFailed", decision) {
		t.Fatal("unversioned access change")
	}
}

type manualReview bool

func (r manualReview) Current() bool { return bool(r) }

func TestCancellationNeedsCurrentManualReview(t *testing.T) {
	p := &operationPage{Section: "history"}
	for _, r := range []any{manualReview(true), manualReview(false), struct{}{}, nil} {
		cmd := operation{fields: map[string]any{"review": r}}
		if reviewedSectionAction(p, "attempt", "cancelAnalysis", cmd) != (r == manualReview(true)) || reviewedSectionAction(p, "", "cancelAnalysis", cmd) {
			t.Fatal("unchecked cancellation")
		}
	}
}
