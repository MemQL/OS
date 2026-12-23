package program

import (
	"strings"
	"testing"
	"time"
)

func TestManualProgramChoices(t *testing.T) {
	v := Review{Scope: Scope{Account: "v1:accounts:account:self", Site: "shop", Store: "store", Owner: "v1:identity:user:merchant"}}
	if v.Allows("requireTerms") || !v.Allows("publishTerms") || !v.Allows("enableFollowUp") {
		t.Fatal("missing policies should not be enforceable")
	}
	v.Terms = Event{ID: "one", Digest: Digest("terms")}
	if v.Allows("requireTerms") {
		t.Fatal("missing MAP policy")
	}
	v.Map = Event{ID: "two", Digest: Digest("map")}
	if !v.Allows("requireTerms") {
		t.Fatal("valid documents unavailable")
	}
	v.Rule.Action = "requireTerms"
	v.Follow.Action = "enableFollowUp"
	v.Application = "application"
	v.Decision = "Submitted"
	v.Position = "application-1"
	if !v.Waiting() || !v.Allows("recordTerms") || !v.Allows("recordFollowUp") || v.Allows("waiveTerms") {
		t.Fatal("wrong eligible actions")
	}
	v.Contact = Event{Action: "recordFollowUp", Basis: v.Basis("recordFollowUp")}
	if v.Allows("recordFollowUp") || v.Allows("followUpFailed") {
		t.Fatal("duplicated completed follow-up")
	}
	v.Check = Event{Action: "recordTerms", Basis: v.Basis("recordTerms")}
	if v.Waiting() || v.Allows("recordTerms") || v.Allows("recordFollowUp") {
		t.Fatal("ignored manual check")
	}
	v.Price.ID = "unrelated"
	if v.Waiting() {
		t.Fatal("price change invalidated terms evidence")
	}
	v.Map.ID = "new"
	if !v.Waiting() || !v.Allows("recordFollowUp") {
		t.Fatal("missed new MAP version")
	}
	v.Decision = "Approved"
	v.Position = "application-2"
	if v.Waiting() || v.Allows("recordTerms") || !v.Allows("recordFollowUp") {
		t.Fatal("changed prior approval or hid follow-up")
	}
	v.Contact = Event{Action: "followUpFailed", Basis: v.Basis("recordFollowUp")}
	if !v.Allows("recordFollowUp") {
		t.Fatal("lost retry")
	}
}

func TestManualProgramInputs(t *testing.T) {
	if !ValidInput("publishTerms", "Version (1)", "Line ñ\nMore text", "") || !ValidInput("recordTerms", "", "", "REF-101_2") || !ValidInput("requireTerms", "", "", "") {
		t.Fatal("valid inputs rejected")
	}
	for _, bad := range [][4]string{
		{"unknown", "", "", ""}, {"recordTerms", "", "", ""}, {"recordTerms", "", "", "one@example.invalid"},
		{"followUpFailed", "", "", "https://example.test/secret"}, {"recordFollowUp", "text", "", "ref"},
		{"publishTerms", "one", "a\r\nb", ""}, {"publishTerms", "", "body", ""}, {"publishTerms", "v1 ", "body", ""},
		{"publishTerms", "title", " left", ""}, {"publishMapPolicy", "v", "a\tb", ""}, {"publishMapPolicy", "v", "a\u200db", ""},
		{"publishTerms", "v", "a\ufffd", ""}, {"publishPriceSheet", "v", strings.Repeat("ñ", MaxDocument/2+1), ""}, {"waiveTerms", "", "", "injected"},
	} {
		if ValidInput(bad[0], bad[1], bad[2], bad[3]) {
			t.Fatalf("accepted invalid %s", bad[0])
		}
	}
}

// A merchant's own terms are longer than a page of text, and come from a file.
func TestADocumentIsSavedAsItsFileSaysIt(t *testing.T) {
	long := strings.Repeat("A line of the terms, ñ.\n", MaxDocument/26)
	if text := DocumentText("\ufeff  " + strings.ReplaceAll(long, "\n", "\r\n") + "\r\n"); text != strings.TrimSpace(long) || DocumentFault("v1", text) != "" {
		t.Fatalf("a file of %d bytes: %s", len(long), DocumentFault("v1", text))
	}
	for says, text := range map[string]string{
		"empty": "", "at most 32768 fit": strings.Repeat("a", MaxDocument+1), "line 3 ": "one\ntwo\n\tthree", "begins or ends": "a ",
		"not UTF-8": "a\xffb",
	} {
		if fault := DocumentFault("v1", text); !strings.Contains(fault, says) {
			t.Errorf("%.20q: %q does not say %q", text, fault, says)
		}
	}
	if fault := DocumentFault("v/1", "text"); !strings.Contains(fault, "label") {
		t.Errorf("a label: %q", fault)
	}
}

func TestManualProgramRowScope(t *testing.T) {
	account, owner := "v1:accounts:account:self", "v1:identity:user:merchant"
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": account, "ownerUserId": owner, "binding": map[string]any{"storeId": "live"}}
	settings := map[string]any{"id": "v1:wholesale:wholesaleSettings:live", "accountId": account, "ownerUserId": owner, "siteId": "web", "storeId": "live"}
	app := map[string]any{"id": "v1:wholesale:application:x", "accountId": account, "ownerUserId": owner, "siteId": "web", "storeId": "live"}
	ok := func() bool { return (Scope{account, "web", "live", owner}).Bound(site, settings, app, "x") }
	if !ok() {
		t.Fatal("missing valid scope")
	}
	for _, tc := range []struct {
		row    map[string]any
		k, bad string
	}{{site, "ownerUserId", "v1:other:user:merchant"}, {site, "id", "v1:deployables:site:other"}, {settings, "accountId", "v1:accounts:account:other"}, {settings, "siteId", "other"}, {settings, "storeId", "preview"}, {app, "storeId", "preview"}, {app, "ownerUserId", "v1:identity:user:someone"}, {app, "id", "v1:wholesale:application:other"}, {site["binding"].(map[string]any), "storeId", "preview"}} {
		old := tc.row[tc.k]
		tc.row[tc.k] = tc.bad
		if ok() {
			t.Fatalf("accepted changed %s", tc.k)
		}
		tc.row[tc.k] = old
	}
}

func TestManualProgramIntegrity(t *testing.T) {
	type row = map[string]any
	scope := Scope{"v1:accounts:account:self", "shop", "live", "v1:identity:user:merchant"}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	actor := "v1:identity:user:staff"
	log := map[string][]row{}
	read := func(app string) (Review, error) {
		decision, position := "", ""
		if app != "" {
			decision, position = "Submitted", app+"-1"
		}
		return Read(scope, app, decision, position, func(stream string) ([]row, error) {
			rows := log[stream]
			return rows[:min(4, len(rows))], nil
		})
	}
	get := func(app string) Review {
		t.Helper()
		v, err := read(app)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	appendEvent := func(v Review, op, ver, text, ref string) row {
		t.Helper()
		entry, err := v.Append(op, ver, text, ref, actor, at)
		if err != nil {
			t.Fatal(op, err)
		}
		entry["id"] = Concept + ":" + entry["eventId"].(string)
		stream := entry["streamId"].(string)
		log[stream] = append([]row{entry}, log[stream]...)
		return entry
	}
	first := get("")
	e := appendEvent(first, "publishTerms", "v1", "First", "")
	if get("").Revision(actor, at, at, time.Time{}) == first.Revision(actor, at, at, time.Time{}) {
		t.Fatal("stale confirmation")
	}
	for _, pair := range [][2]string{{"v1", "Second"}, {"v2", "First"}} {
		if _, err := get("").Append("publishTerms", pair[0], pair[1], "", actor, at); err == nil {
			t.Fatal("accepted duplicate")
		}
	}
	for _, k := range []string{"ownerUserId", "accountId", "siteId", "storeId", "id", "operation", "documentKey", "digest", "position", "applicationId", "recordedBy", "recordedAt"} {
		prior := e[k]
		e[k] = "unexpected"
		if _, err := read(""); err == nil {
			t.Fatal("accepted corrupt row", k)
		}
		e[k] = prior
	}
	appendEvent(get(""), "publishTerms", "v2", "Second", "")
	stream := e["streamId"].(string)
	rows := log[stream]
	log[stream] = rows[:1]
	if _, err := read(""); err == nil {
		t.Fatal("missing recent entry")
	}
	log[stream] = rows
	appendEvent(get(""), "publishTerms", "v3", "Third", "")
	appendEvent(get(""), "publishTerms", "v4", "Fourth", "")
	appendEvent(get(""), "publishTerms", "v5", "Fifth", "")
	if v := get(""); v.Terms.Document != "Fifth" || len(v.History) != 3 || v.History[0].Version != "v4" {
		t.Fatal("wrong history")
	}
	appendEvent(get(""), "publishMapPolicy", "v1", "Policy", "")
	appendEvent(get(""), "requireTerms", "", "", "")
	proof := appendEvent(get("submission"), "recordTerms", "", "", "CASE-1")
	if get("submission").Waiting() || !get("other").Waiting() {
		t.Fatal("application boundaries")
	}
	proof["mapHash"] = Digest("wrong")
	if _, err := read("submission"); err == nil {
		t.Fatal("invalid evidence")
	}
	proof["mapHash"] = Digest("Policy")
	appendEvent(get(""), "publishMapPolicy", "v2", "New policy", "")
	if !get("submission").Waiting() {
		t.Fatal("changed policy retained evidence")
	}
}
