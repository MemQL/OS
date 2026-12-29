package deploycmd

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	readRevision  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	laterRevision = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// shown is a fact, an action or a row as the SDK reads one back.
func shown(id, label, note string) any {
	return map[string]any{"id": id, "label": label, "note": note}
}

// reviewInstance answers the site, then its review pages in turn, the last one
// from then on, and any change as applied.
func reviewInstance(seen *[]recorded, pages ...map[string]any) Call {
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		*seen = append(*seen, recorded{op, args})
		switch op {
		case "query siteById":
			return []map[string]any{{"id": "v1:deployables:site:s1", "accountId": "v1:accounts:account:shop"}}, nil
		case "query currentUser":
			return []map[string]any{{"id": "v1:identity:user:person-1"}}, nil
		case "builtin deployableSection":
			page := pages[0]
			if len(pages) > 1 {
				pages = pages[1:]
			}
			return []map[string]any{page}, nil
		case "builtin deployableChange":
			return []map[string]any{{"id": "s1", "applied": args["operation"], "document": `{"format":"memql.reviews.export/v1","reviews":[{}],"decisions":[]}`}}, nil
		}
		return nil, errors.New("unexpected " + op)
	}
}

func reviewPageAt(revision, status string) map[string]any {
	return map[string]any{"id": "s1", "section": "reviews", "revision": revision,
		"facts": []any{
			shown("0", "Public display", "Off"), shown("1", "Verified buyer", "Verified purchase request submitted"),
			shown("2", "Status", status), shown("3", "Revision", "2"), shown("4", "Product", "sample-item"),
			shown("5", "Submitted", "2026-12-20T09:00:00Z"), shown("6", "Display name", "Reader"), shown("7", "Rating", "1 of 5"),
			shown("8", "Title", "Not for me"), shown("9", "Review", "First line\nSecond & last <line>"),
			shown("10", "Flag for attention", "2026-12-21T09:00:00Z · revision 1 · person-2 "),
			shown("11", "Flag for attention", "2026-12-20T10:00:00Z · revision 1 · person-1 "),
		},
		"records": []any{
			shown("escalate", "Flag for attention", "Flag for follow-up."), shown("publishReview", "Publish review", "Record approval."),
			shown("declineReview.unrelated", "Decline · unrelated", "Does not concern the product."),
			shown("declineReview.profanity", "Decline · profanity", "Uses offensive language."),
			shown("askToFix.unrelated", "Record requested correction · unrelated", "Does not concern the product."),
			shown("eraseReviewer", "Permanently erase writer data", "This cannot be undone."),
		}}
}

func sectionRead(section, key, value string) recorded {
	args := map[string]any{"accountId": "shop", "siteId": "s1", "section": section}
	if key != "" {
		args[key] = value
	}
	return recorded{"builtin deployableSection", args}
}

var siteRead = recorded{"query siteById", map[string]any{"siteId": "v1:deployables:site:s1"}}

// Every state is a list of its own on the server, read in the site's own
// organization, a page at a time.
func TestReviewsListsAState(t *testing.T) {
	for state, section := range map[string]string{"": "waitingReviews", "waiting": "waitingReviews", "published": "publishedReviews",
		"declined": "declinedReviews", "removed": "removedReviews", "follow-up": "reviewFollowup", "next": "reviewWork", "all": "reviews"} {
		var seen []recorded
		call := reviewInstance(&seen, map[string]any{"id": "s1", "section": section, "next": "f.cursor", "revision": readRevision,
			"facts":   []any{shown("0", "Public display", "Off"), shown("1", "Reviews", "1 total · 1 waiting")},
			"records": []any{shown("rev-1", "Not for me", "sample-item · 1 of 5")}})
		out, err := Reviews(context.Background(), call, "s1", state, "", "")
		if err != nil {
			t.Fatalf("%q: %v", state, err)
		}
		if want := []recorded{siteRead, sectionRead(section, "", "")}; !reflect.DeepEqual(seen, want) {
			t.Errorf("%q: called %v, want %v", state, seen, want)
		}
		want := map[string]any{"siteId": "s1", "facts": []map[string]any{{"label": "Public display", "note": "Off"}, {"label": "Reviews", "note": "1 total · 1 waiting"}},
			"reviews": []map[string]any{{"id": "rev-1", "label": "Not for me", "note": "sample-item · 1 of 5"}}, "next": "f.cursor"}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("%q: answered %v, want %v", state, out, want)
		}
	}
	var seen []recorded
	call := reviewInstance(&seen, map[string]any{"id": "s1", "section": "reviews"})
	if _, err := Reviews(context.Background(), call, "s1", "all", "soap", "f.cursor"); err != nil {
		t.Fatal(err)
	}
	if args := seen[1].args; args["searchKey"] != "soap" || args["after"] != "f.cursor" {
		t.Errorf("the search and the page were not asked for: %v", args)
	}
	seen = nil
	if _, err := Reviews(context.Background(), call, "s1", "lost", "", ""); err == nil || len(seen) != 0 {
		t.Errorf("an unknown state: err %v, calls %v", err, seen)
	}
}

// Where places decide, whoever may only decide on reviews is shown no website. The page is asked for
// in the one organization there is.
func TestReviewsAreReadByWhoeverIsShownNoWebsite(t *testing.T) {
	var seen []recorded
	shows := reviewInstance(&seen, map[string]any{"id": "s1", "section": "reviews"})
	call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		if op == "query siteById" {
			return nil, nil
		}
		return shows(ctx, op, args)
	}
	if _, err := Reviews(context.Background(), call, "s1", "all", "", ""); err != nil || len(seen) != 1 || seen[0].args["accountId"] != "self" || seen[0].args["siteId"] != "s1" {
		t.Fatalf("called %v, %v", seen, err)
	}
}

// One review shows its words as they were written, its history with the newest
// decision first, the decisions open to this person and the revision a decision
// has to bring back.
func TestReviewShowsTheWordsAndTheRevision(t *testing.T) {
	var seen []recorded
	out, err := Review(context.Background(), reviewInstance(&seen, reviewPageAt(readRevision, "waiting")), "s1", "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []recorded{siteRead, sectionRead("reviews", "selection", "rev-1")}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("called %v, want %v", seen, want)
	}
	want := map[string]any{
		"siteId": "s1", "id": "rev-1", "revision": readRevision, "publicDisplay": "Off", "status": "waiting", "textRevision": "2",
		"product": "sample-item", "submitted": "2026-12-20T09:00:00Z", "author": "Reader", "rating": "1 of 5", "title": "Not for me",
		"review": "First line\nSecond & last <line>", "verifiedBuyer": "Verified purchase request submitted",
		"history": []map[string]any{
			{"label": "Flag for attention", "note": "2026-12-21T09:00:00Z · revision 1 · person-2 "},
			{"label": "Flag for attention", "note": "2026-12-20T10:00:00Z · revision 1 · person-1 "}},
		"decisions": map[string]any{"concern": []string{}, "publish": []string{}, "decline": []string{"unrelated", "profanity"},
			"ask-to-fix": []string{"unrelated"}, "erase": []string{}},
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("answered %v, want %v", out, want)
	}
}

// A decision names the operation the server offers, brings back the revision
// that was read, and reports the review as the instance holds it afterwards.
func TestReviewDecideBringsTheRevisionBack(t *testing.T) {
	for _, tc := range []struct{ decision, reason, operation string }{
		{"publish", "", "publishReview"}, {"decline", "unrelated", "declineReview.unrelated"},
		{"ask-to-fix", "unrelated", "askToFix.unrelated"}, {"concern", "", "escalate"}, {"erase", "", "eraseReviewer"},
	} {
		var seen []recorded
		call := reviewInstance(&seen, reviewPageAt(readRevision, "waiting"), reviewPageAt(laterRevision, "published"))
		out, err := ReviewDecide(context.Background(), call, "s1", "rev-1", readRevision, tc.decision, tc.reason)
		if err != nil {
			t.Fatalf("%s: %v", tc.decision, err)
		}
		want := []recorded{siteRead, sectionRead("reviews", "selection", "rev-1"),
			{"builtin deployableChange", map[string]any{"accountId": "shop", "siteId": "s1", "section": "reviews", "selection": "rev-1",
				"operation": tc.operation, "revision": readRevision}},
			sectionRead("reviews", "selection", "rev-1")}
		if !reflect.DeepEqual(seen, want) {
			t.Errorf("%s: called %v, want %v", tc.decision, seen, want)
		}
		if out["applied"] != tc.decision || out["status"] != "published" || out["id"] != "rev-1" || out["publicDisplay"] != "Off" {
			t.Errorf("%s: answered %v", tc.decision, out)
		}
	}
}

// Nobody decides on words they have not read: a review that changed since is
// refused before anything is written, and the refusal says what to do.
func TestReviewDecideRefusesWhatChangedSince(t *testing.T) {
	var seen []recorded
	_, err := ReviewDecide(context.Background(), reviewInstance(&seen, reviewPageAt(laterRevision, "waiting")), "s1", "rev-1", readRevision, "publish", "")
	if err == nil || !strings.Contains(err.Error(), "changed since you read it") || len(seen) != 2 {
		t.Fatalf("err %v, calls %v", err, seen)
	}
}

// What the server does not offer this person is refused with what it does
// offer, and a decision that cannot be one asks the server nothing.
func TestReviewDecideRefusesWhatIsNotOffered(t *testing.T) {
	var seen []recorded
	_, err := ReviewDecide(context.Background(), reviewInstance(&seen, reviewPageAt(readRevision, "waiting")), "s1", "rev-1", readRevision, "remove", "unrelated")
	if err == nil || !strings.Contains(err.Error(), "not open to you") || !strings.Contains(err.Error(), "ask-to-fix, concern, decline, erase, publish") || len(seen) != 2 {
		t.Fatalf("err %v, calls %v", err, seen)
	}
	for _, tc := range [][5]string{
		{"", "rev-1", readRevision, "publish", ""}, {"s1", "", readRevision, "publish", ""}, {"s1", "a/b", readRevision, "publish", ""},
		{"s1", "rev-1", "2", "publish", ""}, {"s1", "rev-1", readRevision, "like", ""}, {"s1", "rev-1", readRevision, "publish", "unrelated"},
		{"s1", "rev-1", readRevision, "decline", ""}, {"s1", "rev-1", readRevision, "decline", "low rating"},
	} {
		seen = nil
		if _, err := ReviewDecide(context.Background(), reviewInstance(&seen, reviewPageAt(readRevision, "waiting")), tc[0], tc[1], tc[2], tc[3], tc[4]); err == nil || len(seen) != 0 {
			t.Errorf("%v: err %v, calls %v", tc, err, seen)
		}
	}
}

// A person who may only read is told so, not that the review changed.
func TestReviewDecideSaysWhenNothingIsOpen(t *testing.T) {
	var seen []recorded
	page := reviewPageAt(readRevision, "waiting")
	page["records"] = []any{}
	_, err := ReviewDecide(context.Background(), reviewInstance(&seen, page), "s1", "rev-1", readRevision, "publish", "")
	if err == nil || !strings.Contains(err.Error(), "you can read this review but not decide on it") {
		t.Fatalf("err %v", err)
	}
}

// The log lists every decision of the store, and shows one with who took it.
func TestReviewLog(t *testing.T) {
	var seen []recorded
	call := reviewInstance(&seen, map[string]any{"id": "s1", "section": "reviewLog", "facts": []any{shown("0", "Decision log", "1 decision")},
		"records": []any{shown("7", "Publish review", "sample-item · decision on revision 1")}})
	out, err := ReviewLog(context.Background(), call, "s1", "publish", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []recorded{siteRead, sectionRead("reviewLog", "searchKey", "publish")}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("called %v, want %v", seen, want)
	}
	if rows, _ := out["log"].([]map[string]any); len(rows) != 1 || rows[0]["id"] != "7" {
		t.Fatalf("answered %v", out)
	}
	seen = nil
	if _, err := ReviewLog(context.Background(), call, "s1", "", "", "7"); err != nil || !reflect.DeepEqual(seen[1], sectionRead("reviewLog", "selection", "7")) {
		t.Fatalf("err %v, called %v", err, seen)
	}
}

func reviewSettingsPage(display string, actions ...any) map[string]any {
	return map[string]any{"id": "s1", "section": "reviewSettings", "revision": readRevision,
		"facts": []any{shown("0", "Public display", display), shown("1", "Removal authority", "You approve removals")}, "records": actions}
}

// The record goes to the caller as the server wrote it, with what it counts.
func TestReviewExport(t *testing.T) {
	var seen []recorded
	call := reviewInstance(&seen, reviewSettingsPage("Off", shown("exportReviews", "Download review records", "")))
	document, out, err := ReviewExport(context.Background(), call, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if document != `{"format":"memql.reviews.export/v1","reviews":[{}],"decisions":[]}` || !reflect.DeepEqual(out, map[string]any{"siteId": "s1", "reviews": 1, "decisions": 0}) {
		t.Fatalf("answered %q and %v", document, out)
	}
	if args := seen[2].args; args["operation"] != "exportReviews" || args["revision"] != readRevision || args["section"] != "reviewSettings" {
		t.Fatalf("asked %v", args)
	}
	seen = nil
	if _, _, err := ReviewExport(context.Background(), reviewInstance(&seen, reviewSettingsPage("Off")), "s1"); err == nil || !strings.Contains(err.Error(), "not open to you") || len(seen) != 2 {
		t.Fatalf("err %v, calls %v", err, seen)
	}
}

// The settings are read from the store's policy and readiness, changed one at a
// time through the operation the server offers, and reported as they are held
// afterwards.
func TestReviewSettings(t *testing.T) {
	policy := func(display string, offered ...any) map[string]any {
		return map[string]any{"id": "s1", "section": "reviewPolicy", "revision": readRevision,
			"facts": []any{shown("0", "Public display", display), shown("1", "Removal approver", "person-1")}, "records": offered}
	}
	const on, off = "Enabled for published reviews", "Off"
	show, name := shown("showReviews", "Show published reviews", ""), shown("setApprover", "Name the removal approver", "")
	start, stop := shown("startInvitations", "Invite buyers to review", ""), shown("stopInvitations", "Stop inviting buyers", "")
	invite := ReviewSettingsInput{Invite: "21", Template: "v1:campaigns:template:ask", Sender: "news"}
	readBoth := []recorded{sectionRead("reviewPolicy", "", ""), sectionRead("reviewSettings", "", "")}
	change := func(section, operation, entry string) recorded {
		args := map[string]any{"accountId": "shop", "siteId": "s1", "section": section, "operation": operation, "revision": readRevision}
		if entry != "" {
			args["entry"] = entry
		}
		return recorded{"builtin deployableChange", args}
	}
	for title, tc := range map[string]struct {
		in    ReviewSettingsInput
		pages []map[string]any
		want  []recorded
	}{
		"read": {ReviewSettingsInput{}, []map[string]any{policy(off), reviewSettingsPage(off)}, readBoth},
		"show": {ReviewSettingsInput{Display: "on"}, []map[string]any{policy(off, show, name), policy(on), reviewSettingsPage(on)},
			append([]recorded{sectionRead("reviewPolicy", "", ""), change("reviewPolicy", "showReviews", "")}, readBoth...)},
		"hide": {ReviewSettingsInput{Display: "off"}, []map[string]any{reviewSettingsPage(on, shown("hideReviews", "", "")), policy(off), reviewSettingsPage(off)},
			append([]recorded{sectionRead("reviewSettings", "", ""), change("reviewSettings", "hideReviews", "")}, readBoth...)},
		"shown already": {ReviewSettingsInput{Display: "on"}, []map[string]any{policy(on, name), policy(on), reviewSettingsPage(on)},
			append([]recorded{sectionRead("reviewPolicy", "", "")}, readBoth...)},
		"an approver": {ReviewSettingsInput{Approver: "v1:identity:user:person-2"}, []map[string]any{policy(off, name), policy(off), reviewSettingsPage(off)},
			append([]recorded{sectionRead("reviewPolicy", "", ""), change("reviewPolicy", "setApprover", "person-2")}, readBoth...)},
		"the caller": {ReviewSettingsInput{Approver: "me"}, []map[string]any{policy(off, name), policy(off), reviewSettingsPage(off)},
			append([]recorded{{"query currentUser", nil}, sectionRead("reviewPolicy", "", ""), change("reviewPolicy", "setApprover", "person-1")}, readBoth...)},
		"invite": {invite, []map[string]any{policy(off, start), policy(off), reviewSettingsPage(off)},
			append([]recorded{sectionRead("reviewPolicy", "", ""), change("reviewPolicy", "startInvitations", "21 ask news")}, readBoth...)},
		"invite no more": {ReviewSettingsInput{Invite: "off"}, []map[string]any{policy(off, start, stop), policy(off), reviewSettingsPage(off)},
			append([]recorded{sectionRead("reviewPolicy", "", ""), change("reviewPolicy", "stopInvitations", "")}, readBoth...)},
	} {
		var seen []recorded
		out, err := ReviewSettings(context.Background(), reviewInstance(&seen, tc.pages...), "s1", tc.in)
		if err != nil {
			t.Errorf("%s: %v", title, err)
			continue
		}
		if want := append([]recorded{siteRead}, tc.want...); !reflect.DeepEqual(seen, want) {
			t.Errorf("%s: called %v, want %v", title, seen, want)
		}
		if facts, _ := out["policy"].([]map[string]any); out["siteId"] != "s1" || len(facts) != 2 || facts[1]["note"] != "person-1" || len(out["readiness"].([]map[string]any)) != 2 {
			t.Errorf("%s: answered %v", title, out)
		}
	}
	var seen []recorded
	for _, in := range []ReviewSettingsInput{{Display: "on"}, {Approver: "person-2"}, invite, {Invite: "off"}} {
		seen = nil
		if _, err := ReviewSettings(context.Background(), reviewInstance(&seen, policy(off)), "s1", in); err == nil || !strings.Contains(err.Error(), "not open to you") || len(seen) != 2 {
			t.Errorf("%v: err %v, calls %v", in, err, seen)
		}
	}
	for _, in := range []ReviewSettingsInput{{Display: "maybe"}, {Approver: "a/b"}, {Display: "on", Approver: "person-2"},
		{Invite: "21"}, {Invite: "0", Template: "ask", Sender: "news"}, {Invite: "57", Template: "ask", Sender: "news"}, {Invite: "soon", Template: "ask", Sender: "news"},
		{Invite: "21", Template: "a/b", Sender: "news"}, {Invite: "off", Template: "ask", Sender: "news"}, {Template: "ask", Sender: "news"}, {Invite: "off", Display: "on"}} {
		seen = nil
		if _, err := ReviewSettings(context.Background(), reviewInstance(&seen, policy(off)), "s1", in); err == nil || len(seen) != 0 {
			t.Errorf("%v: err %v, calls %v", in, err, seen)
		}
	}
}
