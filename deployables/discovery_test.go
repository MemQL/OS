package deployables

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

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

// Every action the wholesale planner can offer is reviewed at the level
// program.Review allows it, for the selected application only, and has a
// static public effect. A new planner action fails here until reviewed.
func TestWholesaleProgramActionsAreReviewed(t *testing.T) {
	settings := map[string]bool{"publishTerms": true, "publishMapPolicy": true, "publishPriceSheet": true,
		"requireTerms": true, "requireSignedTerms": true, "waiveTerms": true, "enableFollowUp": true, "disableFollowUp": true}
	effects := map[string]string{}
	for _, op := range merchantOperations {
		effects[op.id] = op.note
	}
	for _, op := range wholesaleTaskActions {
		effects[op.id] = changeEffects[op.id]
	}
	for key, effect := range effects {
		if effect == "" {
			t.Errorf("%s has no public effect", key)
		}
		fields := map[string]any{"operation": key, "siteId": "site", "programRevision": "rev"}
		cmd := operation{name: programBuiltin, fields: fields}
		settingsPage := &operationPage{ID: "site", Section: "wholesale"}
		if settings[key] {
			if !reviewedSectionAction(settingsPage, "", key, cmd) || reviewedSectionAction(settingsPage, "app", key, cmd) {
				t.Errorf("%s is not reviewed for the program settings", key)
			}
			fields["applicationId"] = "app"
			if reviewedSectionAction(settingsPage, "", key, cmd) {
				t.Errorf("%s accepted an application", key)
			}
			continue
		}
		fields["applicationId"] = "app"
		for _, section := range []string{"applications", "wholesaleWork", "accessPending", "accessFailed"} {
			p := &operationPage{ID: "site", Section: section}
			if !reviewedSectionAction(p, "app", key, cmd) || reviewedSectionAction(p, "other", key, cmd) || reviewedSectionAction(p, "", key, cmd) {
				t.Errorf("%s is not reviewed for the selected application in %s", key, section)
			}
		}
		if reviewedSectionAction(settingsPage, "app", key, cmd) || reviewedSectionAction(settingsPage, "", key, cmd) {
			t.Errorf("%s crossed into the program settings", key)
		}
		p := &operationPage{ID: "site", Section: "applications"}
		for name, wrong := range map[string]map[string]any{
			"another operation": {"operation": "withdrawTask"},
			"another site":      {"siteId": "other"},
			"no revision":       {"programRevision": ""},
		} {
			changed := operation{name: programBuiltin, fields: map[string]any{}}
			for k, v := range fields {
				changed.fields[k] = v
			}
			for k, v := range wrong {
				changed.fields[k] = v
			}
			if key != wrong["operation"] && reviewedSectionAction(p, "app", key, changed) {
				t.Errorf("%s accepted %s", key, name)
			}
		}
	}
}

// Review export, writer erasure and sandbox store registration are described
// only where the planner offers them, with their static public effect.
func TestPrivacyAndSandboxActionsAreReviewed(t *testing.T) {
	moderate := func(context.Context, string) error { return nil }
	plain := operation{}
	settings := &operationPage{ID: "site", Section: "reviewSettings", moderate: moderate}
	if !reviewedSectionAction(settings, "", "exportReviews", plain) || reviewedSectionAction(settings, "focus", "exportReviews", plain) ||
		reviewedSectionAction(&operationPage{ID: "site", Section: "reviewSettings"}, "", "exportReviews", plain) {
		t.Error("export must stay with the moderated review settings")
	}
	reviews := &operationPage{ID: "site", Section: "reviews", moderate: moderate}
	if !reviewedSectionAction(reviews, "focus", "eraseReviewer", plain) || reviewedSectionAction(reviews, "", "eraseReviewer", plain) ||
		reviewedSectionAction(settings, "focus", "eraseReviewer", plain) ||
		reviewedSectionAction(&operationPage{ID: "site", Section: "reviews"}, "focus", "eraseReviewer", plain) {
		t.Error("erasure must stay with one selected, moderated review")
	}
	// The planner names the full site ID. The page keeps the caller's form.
	ensure := operation{name: "builtin shopifySandboxStoreEnsure", fields: map[string]any{"siteId": "v1:deployables:site:site", "candidateRef": "ref", "domain": "shop.example"}}
	stores := &operationPage{ID: "site", Section: "stores"}
	if !reviewedSectionAction(stores, "", "registerTestStore", ensure) || reviewedSectionAction(stores, "store", "registerTestStore", ensure) ||
		reviewedSectionAction(&operationPage{ID: "other", Section: "stores"}, "", "registerTestStore", ensure) ||
		reviewedSectionAction(&operationPage{ID: "site", Section: "release"}, "", "registerTestStore", ensure) ||
		reviewedSectionAction(stores, "", "registerTestStore", operation{name: ensure.name, fields: map[string]any{"siteId": "site"}}) {
		t.Error("sandbox registration must stay with its own site's stores and staged candidate")
	}
	for _, key := range []string{"exportReviews", "eraseReviewer", "registerTestStore"} {
		if changeEffects[key] == "" {
			t.Errorf("%s has no public effect", key)
		}
	}
}

// A literal planner action without a reviewed effect would silently drop out
// of discovery. Each one is described, or this test names it.
func TestPlannerActionsHaveEffects(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no sources", err)
	}
	literal := regexp.MustCompile(`v\.change\([^,]+, "([A-Za-z]+)(\.?)"`)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range literal.FindAllStringSubmatch(string(src), -1) {
			key := m[1]
			if m[2] == "." && key == "remove" {
				key = "removeDomain"
			}
			seen++
			if changeEffects[key] == "" {
				t.Errorf("planner action %s in %s has no reviewed effect", key, f)
			}
		}
	}
	if seen < 10 {
		t.Fatal("planner actions not found", seen)
	}
}

// What emails buyers, names who removes reviews or shows them to the public is
// never described to an assistant: a signed-in person confirms it by command.
func TestReviewPolicyActionsAreNotDescribed(t *testing.T) {
	page := &operationPage{ID: "site", Section: "reviewPolicy", moderate: func(context.Context, string) error { return nil }}
	for _, key := range []string{"showReviews", "setApprover", "startInvitations", "stopInvitations"} {
		if reviewedSectionAction(page, "", key, operation{}) {
			t.Errorf("%s is described", key)
		}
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
