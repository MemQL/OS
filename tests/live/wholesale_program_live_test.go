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
	work := maps.Clone(detail)
	work["section"] = "wholesaleWork"
	queue := maps.Clone(work)
	delete(queue, "selection")
	task := func(want string) {
		t.Helper()
		records := page(queue)["records"].([]any)
		if text := fmt.Sprint(records); strings.Contains(text, "@") || strings.Contains(text, "case-") {
			t.Fatal("merchant evidence in list")
		}
		found := 0
		for _, record := range records {
			r := record.(fields)
			if r["id"] == app {
				found++
				if !strings.Contains(fmt.Sprint(r["note"]), want) {
					t.Fatal("wrong task", want)
				}
			}
		}
		if want == "" {
			if found != 0 {
				t.Fatal("completed application still queued")
			}
			refuse("deployableSection", work)
		} else if found != 1 || !strings.Contains(fmt.Sprint(page(work)["facts"]), want) {
			t.Fatal("missing or duplicate task", want)
		}
	}
	task("Review the application")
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
	task("Follow up on missing terms evidence")
	change(work, "followUpFailed", fields{"evidenceKey": "case-1"})
	task("Retry staff follow-up")
	change(detail, "recordFollowUp", fields{"evidenceKey": "case-2"})
	task("Check terms evidence")
	change(work, "recordTerms", fields{"evidenceKey": "case-3"})
	task("Review the application")
	approved := request(detail, "approve", nil)
	change(view, "publishMapPolicy", fields{"versionKey": "MAP v2", "documentKey": "Updated prices"})
	refuse("deployableChange", approved)
	refuse("wholesaleRecordDecision", fields{"applicationId": app, "transition": "approve"})
	task("Follow up on missing terms evidence")
	change(detail, "recordTerms", fields{"evidenceKey": "case-4"})
	change(detail, "approve", nil)
	task("Verify access in the store")
	change(detail, "recordFollowUp", fields{"evidenceKey": "case-5"})
	if facts := fmt.Sprint(page(detail)["facts"]); !strings.Contains(facts, "case-4") || !strings.Contains(facts, "case-5") || !strings.Contains(facts, "Check access in the store") {
		t.Fatal("missing evidence or access changed")
	}
	change(work, "grantFailed", nil)
	task("Retry access setup")
	change(work, "grantRetry", nil)
	task("Verify access in the store")
	change(work, "grantVerified", nil)
	task("Follow up on the decision")
	change(work, "recordFollowUp", fields{"evidenceKey": "case-6"})
	task("")
	change(view, "waiveTerms", nil)
	change(view, "disableFollowUp", nil)
}
