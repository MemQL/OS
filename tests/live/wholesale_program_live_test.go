//go:build live

package live

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// This runs on the existing isolated intake fixture, after its tests for
// revocation, duplicate submissions and sealed fields have completed.
func exerciseWholesaleProgram(t *testing.T, ctx context.Context, member *livePerson, site, app string,
	merchant, operator func(string, map[string]any) map[string]any) {
	t.Helper()
	type fields = map[string]any
	view := fields{"section": "wholesale", "siteId": site, "accountId": "self"}
	detail := fields{"section": "applications", "selection": app, "siteId": site, "accountId": "self"}
	page := func(a fields) fields { return merchant("deployableSection", a) }
	request := func(a fields, op string, values fields) fields {
		t.Helper()
		p := page(a)
		if !strings.Contains(fmt.Sprint(p["records"]), op) {
			t.Fatal("action not offered", op)
		}
		checkProjection(t, ctx, member, a, p["revision"], op)
		target := fm{"app": "deployables", "recordId": site, "section": a["section"]}
		if a["selection"] != nil {
			target["selection"] = a["selection"]
		}
		description := discoveryRead(t, ctx, member, "appForMe", target)
		for _, s := range []string{"documentKey", "evidenceKey", "versionKey", "programRevision", "First line", "case-3", "Minimum prices", "Updated prices"} {
			if strings.Contains(description, s) {
				t.Fatal("private merchant field or content in discovery")
			}
		}
		cmd := maps.Clone(a)
		cmd["revision"], cmd["operation"] = p["revision"], op
		maps.Copy(cmd, values)
		return cmd
	}
	refuse := func(name string, a fields) {
		t.Helper()
		if _, err := member.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, a)); err == nil {
			t.Fatal("unreviewed operation accepted", name)
		}
	}
	change := func(a fields, op string, values fields) {
		t.Helper()
		cmd := request(a, op, values)
		if merchant("deployableChange", cmd)["applied"] != op {
			t.Fatal("update failed", op)
		}
		refuse("deployableChange", cmd)
	}
	if strings.Contains(fmt.Sprint(page(view)["records"]), "requireTerms") {
		t.Fatal("policy without documents")
	}
	change(view, "publishTerms", fields{"versionKey": "Terms v1", "documentKey": "First line\nSecond line ñ \"quoted\""})
	change(view, "publishMapPolicy", fields{"versionKey": "MAP v1", "documentKey": "Minimum prices"})
	change(view, "publishPriceSheet", fields{"versionKey": "Price v1", "documentKey": "Current prices"})
	if text := fmt.Sprint(page(view)["facts"]); !strings.Contains(text, "First line\nSecond line ñ \"quoted\"") || !strings.Contains(text, "MAP v1") {
		t.Fatal("text roundtrip")
	}
	if text := fmt.Sprint(operator("deployableSection", view)); strings.Contains(text, "First line") || strings.Contains(text, "publishTerms") {
		t.Fatal("operator saw merchant content")
	}
	change(view, "enableFollowUp", nil)
	stale := request(detail, "approve", nil)
	change(view, "requireTerms", nil)
	refuse("deployableChange", stale)
	refuse("wholesaleRecordDecision", fields{"applicationId": app, "transition": "approve"})
	if strings.Contains(fmt.Sprint(page(detail)["records"]), "Approve application") {
		t.Fatal("approval offered before evidence")
	}
	bad := request(detail, "recordTerms", fields{"evidenceKey": "invalid email@example.test"})
	refuse("deployableChange", bad)
	change(detail, "followUpFailed", fields{"evidenceKey": "case-1"})
	change(detail, "recordFollowUp", fields{"evidenceKey": "case-2"})
	change(detail, "recordTerms", fields{"evidenceKey": "case-3"})
	approved := request(detail, "approve", nil)
	change(view, "publishMapPolicy", fields{"versionKey": "MAP v2", "documentKey": "Updated prices"})
	refuse("deployableChange", approved)
	refuse("wholesaleRecordDecision", fields{"applicationId": app, "transition": "approve"})
	change(detail, "recordTerms", fields{"evidenceKey": "case-4"})
	change(detail, "approve", nil)
	change(detail, "recordFollowUp", fields{"evidenceKey": "case-5"})
	if facts := fmt.Sprint(page(detail)["facts"]); !strings.Contains(facts, "case-4") || !strings.Contains(facts, "case-5") || !strings.Contains(facts, "Check access in the store") {
		t.Fatal("missing evidence or access changed")
	}
	change(view, "waiveTerms", nil)
	change(view, "disableFollowUp", nil)
}
