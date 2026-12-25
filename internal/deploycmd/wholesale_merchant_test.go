package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/wholesale/program"
)

type row = map[string]any

// appPage names the page of an application of the site s1.
func appPage(id string) row {
	return row{"accountId": "v1:accounts:account:self", "siteId": "s1", "section": "applications", "selection": id}
}

// facts and offeredSteps are a page's lists as the SDK reads them: decoded JSON.
func facts(pairs ...string) []any {
	var out []any
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, row{"id": "0", "label": pairs[i], "note": pairs[i+1]})
	}
	return out
}

func offeredSteps(ids ...string) []any {
	out := []any{}
	for _, id := range ids {
		out = append(out, row{"id": id, "label": "A step", "note": "What it does."})
	}
	return out
}

// approvedPage is an approved application's page: what its row tells too, a
// field the store declares, and one decision.
func approvedPage() row {
	return row{"id": "s1", "section": "applications", "revision": "r2", "records": offeredSteps("revoke", "grantVerified", "grantFailed"),
		"facts": facts("Decision", "Approved", "Buyer access", "Check access in the store", "Business", "Example Co", "Applied", "2026-12-15T09:30:00Z",
			"Contact", "Ada Example", "Email (unverified)", "ada@example.test", "segment", "A", "Approved", "2026-12-16T10:00:00Z")}
}

// An application whose page cannot be read, as on a site that serves another
// store by now, is shown all the same, and says so.
func TestAnApplicationIsShownWithoutItsPage(t *testing.T) {
	call := func(_ context.Context, op string, _ map[string]any) ([]map[string]any, error) {
		switch op {
		case "query applicationById":
			return []map[string]any{application("app-1")}, nil
		case "query applicationNoticeById", "query applicantEmailsByIds":
			return nil, nil
		}
		return nil, errors.New("refused")
	}
	out, err := WholesaleApplication(context.Background(), call, "app-1", "")
	if err != nil || out["companyName"] != "Example Co" || out["reviewUnread"] != "refused" || out["decision"] != nil {
		t.Fatalf("answered %v, %v", out, err)
	}
}

// just names one step, whichever are open.
func just(step string) func([]string) string { return func([]string) string { return step } }

// A step goes to the instance only when the page offers it, with the revision of
// that page; a refusal says which are open.
func TestAStepIsTakenOnlyWhenItsPageOffersIt(t *testing.T) {
	at := appPage("app-1")
	var seen []recorded
	call := fakeCall(map[string][]row{"builtin deployableSection": {approvedPage()}, "builtin deployableChange": {{"id": "s1", "applied": "revoke"}}}, &seen)
	if err := takeStep(context.Background(), call, at, just("revoke"), row{"evidenceKey": "case-1"}); err != nil {
		t.Fatal(err)
	}
	want := row{"accountId": "v1:accounts:account:self", "siteId": "s1", "section": "applications", "selection": "app-1",
		"revision": "r2", "operation": "revoke", "evidenceKey": "case-1"}
	if len(seen) != 2 || !reflect.DeepEqual(seen[1], recorded{"builtin deployableChange", want}) || len(at) != 4 {
		t.Fatalf("called %v", seen)
	}
	seen = nil
	if err := takeStep(context.Background(), call, at, just("approve"), nil); err == nil || !strings.Contains(err.Error(), "open are revoke, grantVerified, grantFailed") || len(seen) != 1 {
		t.Fatalf("approve: %v after %v", err, seen)
	}
	seen = nil
	closed := fakeCall(map[string][]row{"builtin deployableSection": {{"revision": "r2", "records": []any{}}}}, &seen)
	if err := takeStep(context.Background(), closed, at, just("revoke"), nil); err == nil || !strings.Contains(err.Error(), "no step is open to you here") || len(seen) != 1 {
		t.Fatalf("an operator's page: %v after %v", err, seen)
	}
	other := fakeCall(map[string][]row{"builtin deployableSection": {approvedPage()}, "builtin deployableChange": {{"applied": "grantFailed"}}}, &seen)
	if err := takeStep(context.Background(), other, at, just("revoke"), nil); err == nil {
		t.Fatal("an answer for another step was taken")
	}
}

// A decision and a record each take the one step they stand for, and answer the
// application as the instance holds it then.
func TestADecisionAndARecordTakeTheirStep(t *testing.T) {
	revoked := row{"revision": "r3", "records": offeredSteps("removalVerified", "removalFailed"), "facts": facts("Decision", "Revoked")}
	for name, tc := range map[string]struct {
		page   row
		do     func(Call) (map[string]any, error)
		step   string
		values row
	}{
		"revoke": {approvedPage(), func(c Call) (map[string]any, error) {
			return WholesaleDecide(context.Background(), c, "app-1", "revoke")
		}, "revoke", nil},
		"access given": {approvedPage(), func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "access-verified", "")
		}, "grantVerified", nil},
		"access gone": {revoked, func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "access-verified", "")
		}, "removalVerified", nil},
		"terms": {row{"revision": "r1", "records": offeredSteps("recordTerms", "reject")}, func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "terms-checked", "case-7")
		}, "recordTerms", row{"evidenceKey": "case-7"}},
	} {
		var seen []recorded
		out, err := tc.do(fakeCall(map[string][]row{"query applicationById": {application("app-1")}, "builtin deployableSection": {tc.page},
			"builtin deployableChange": {{"applied": tc.step}}}, &seen))
		if err != nil || len(seen) != 4 {
			t.Fatalf("%s: %v after %v", name, err, seen)
		}
		want := appPage("app-1")
		want["revision"], want["operation"] = tc.page["revision"], tc.step
		maps.Copy(want, tc.values)
		if !reflect.DeepEqual(seen[2], recorded{"builtin deployableChange", want}) {
			t.Errorf("%s: sent %v, want %v", name, seen[2], want)
		}
		if out["applicationId"] != "app-1" || out["companyName"] != "Example Co" || out["steps"] == nil {
			t.Errorf("%s: answered %v", name, out)
		}
	}
	for name, do := range map[string]func(Call) (map[string]any, error){
		"another word": func(c Call) (map[string]any, error) {
			return WholesaleDecide(context.Background(), c, "app-1", "grantVerified")
		},
		"no reference": func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "terms-checked", "")
		},
		"a reference not asked for": func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "access-failed", "case-1")
		},
		"an address for a reference": func(c Call) (map[string]any, error) {
			return WholesaleRecord(context.Background(), c, "app-1", "contacted", "ada@example.test")
		},
	} {
		var seen []recorded
		if _, err := do(fakeCall(nil, &seen)); err == nil || len(seen) != 0 {
			t.Errorf("%s: %v after %v", name, err, seen)
		}
	}
}

// A document is saved from a file as the instance takes it, and answered by the
// digest the instance shows for it then. One it would refuse is not sent.
func TestADocumentIsSavedFromAFile(t *testing.T) {
	const text = "# Terms\n\nOne line, ñ."
	digest := program.Digest(text)
	site := boundSite("store-live", "")
	site["accountId"] = "v1:accounts:account:self"
	page := row{"revision": "r1", "records": offeredSteps("publishTerms", "publishMapPolicy", "publishPriceSheet"), "facts": facts("Terms", "2026-12 · today", "SHA-256", digest)}
	var seen []recorded
	call := fakeCall(map[string][]row{"query siteById": {site}, "builtin deployableSection": {page}, "builtin deployableChange": {{"applied": "publishTerms"}}}, &seen)
	out, err := WholesaleDocument(context.Background(), call, "s1", "terms", "2026-12", "\ufeff"+strings.ReplaceAll(text, "\n", "\r\n")+"\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := (row{"siteId": "s1", "document": "terms", "version": "2026-12", "bytes": len(text), "sha256": digest}); !reflect.DeepEqual(out, want) {
		t.Fatalf("answered %v, want %v", out, want)
	}
	want := row{"accountId": "v1:accounts:account:self", "siteId": "s1", "section": "wholesale", "revision": "r1", "operation": "publishTerms", "versionKey": "2026-12", "documentKey": text}
	if len(seen) != 4 || !reflect.DeepEqual(seen[2].args, want) {
		t.Fatalf("called %v", seen)
	}
	page["facts"] = facts("SHA-256", "another")
	if out, err := WholesaleDocument(context.Background(), call, "s1", "terms", "2026-12", text); err == nil {
		t.Fatalf("a version the instance does not show was answered as %v", out)
	}
	for name, tc := range map[string][3]string{"another kind": {"contract", "v1", text}, "a tab": {"terms", "v1", "a\tb"}, "nothing": {"map", "v1", " \n"}, "no label": {"map", "", text}} {
		seen = nil
		if _, err := WholesaleDocument(context.Background(), call, "s1", tc[0], tc[1], tc[2]); err == nil || len(seen) != 0 {
			t.Errorf("%s: %v after %v", name, err, seen)
		}
	}
}

// The program shows its documents and rules; a rule that is named is set first,
// and a word it does not know sends nothing.
func TestTheProgramIsShownAndItsRulesSet(t *testing.T) {
	page := row{"revision": "r1", "records": offeredSteps("requireTerms", "enableFollowUp"), "facts": facts("Terms verification", "Optional")}
	var seen []recorded
	done := ""
	call := func(ctx context.Context, op string, args row) ([]row, error) {
		if op == "builtin deployableChange" {
			done = args["operation"].(string)
		}
		return fakeCall(map[string][]row{"query siteById": {boundSite("store-live", "")}, "builtin deployableSection": {page},
			"builtin deployableChange": {{"applied": done}}}, &seen)(ctx, op, args)
	}
	out, err := WholesaleProgram(context.Background(), call, "s1", "", "")
	if want := (row{"siteId": "s1", "steps": []string{"requireTerms", "enableFollowUp"}, "program": []row{{"what": "Terms verification", "note": "Optional"}}}); err != nil || !reflect.DeepEqual(out, want) || len(seen) != 2 {
		t.Fatalf("answered %v, %v after %v", out, err, seen)
	}
	seen = nil
	if _, err := WholesaleProgram(context.Background(), call, "s1", "checked", "on"); err != nil || len(seen) != 6 ||
		seen[2].args["operation"] != "requireTerms" || seen[4].args["operation"] != "enableFollowUp" {
		t.Fatalf("%v after %v", err, seen)
	}
	seen = nil
	if _, err := WholesaleProgram(context.Background(), call, "s1", "checked", "maybe"); err == nil || len(seen) != 0 {
		t.Fatalf("a rule was set beside one that is not a rule: %v after %v", err, seen)
	}
}

// pages answers a section a page at a time, two records each.
func pages(ids ...string) func(args row) row {
	return func(args row) row {
		from := 0
		if after, ok := args["after"].(string); ok {
			from = slices.Index(ids, after) + 1
		}
		to := min(from+2, len(ids))
		page := row{"revision": "r1", "records": offeredSteps(ids[from:to]...), "facts": facts("Next steps", "3 open")}
		if to < len(ids) {
			page["next"] = ids[to-1]
		}
		return page
	}
}

// The work list and the export read to the last page. An application the export
// cannot read whole ends it.
func TestTheWorkListAndTheExportReadEveryPage(t *testing.T) {
	list := pages("app-1", "app-2", "app-3")
	unread := ""
	call := func(_ context.Context, op string, args row) ([]row, error) {
		switch op {
		case "query siteById":
			return []row{boundSite("store-live", "")}, nil
		case "query applicationById":
			return []row{application(args["applicationId"].(string))}, nil
		case "query applicationNoticeById", "query applicantEmailsByIds":
			return nil, nil
		case "builtin deployableSection":
			if args["selection"] != nil {
				if args["selection"] == unread {
					return nil, errors.New("refused")
				}
				return []row{approvedPage()}, nil
			}
			if args["section"] == "wholesale" {
				return []row{{"facts": facts("Terms", "2026-12", "Not shown", "The terms are left out")}}, nil
			}
			return []row{list(args)}, nil
		}
		return nil, errors.New("unexpected " + op)
	}
	work, err := WholesaleWork(context.Background(), call, "s1")
	if err != nil || len(work["work"].([]row)) != 3 || len(work["summary"].([]row)) != 1 ||
		!reflect.DeepEqual(work["work"].([]row)[2], row{"applicationId": "app-3", "companyName": "A step", "next": "What it does."}) {
		t.Fatalf("the work list answered %v, %v", work, err)
	}
	out, err := WholesaleExport(context.Background(), call, "s1")
	if err != nil || len(out["applications"].([]row)) != 3 || out["applications"].([]row)[2]["decision"] != "Approved" || out["program"] == nil {
		t.Fatalf("the export answered %v, %v", out, err)
	}
	if out["notShown"] != "The terms are left out" {
		t.Errorf("the export does not say what it leaves out: %v", out["notShown"])
	}
	if printed, _ := json.Marshal(out); strings.Contains(string(printed), "private-value") {
		t.Fatalf("the export holds a sealed value: %s", printed)
	}
	unread = "app-2"
	if out, err := WholesaleExport(context.Background(), call, "s1"); err == nil {
		t.Fatalf("an application that cannot be read was left out: %v", out)
	}
	stuck := func(ctx context.Context, op string, args row) ([]row, error) {
		if op == "builtin deployableSection" {
			return []row{{"next": "same"}}, nil
		}
		return call(ctx, op, args)
	}
	if _, err := WholesaleWork(context.Background(), stuck, "s1"); err == nil {
		t.Fatal("a page that names itself as the next was followed for good")
	}
}
