package deploycmd

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The emails are shown as the instance holds them, and a change names only what it
// changes: the instance takes them whole, so the rest is sent as it stands.
func TestAChangeOfTheEmailsKeepsTheRest(t *testing.T) {
	site := boundSite("v1:deployables:store:store-live", "")
	site["accountId"] = "v1:accounts:account:self"
	held := row{"id": "v1:wholesale:wholesaleEmails:store-live", "storeId": "store-live", "senderId": "desk", "statement": "I accept.",
		"emails": []any{row{"kind": "terms", "templateId": "t1", "since": "2026-12-01T00:00:00Z"}, row{"kind": "rejected", "templateId": "t3", "since": "2026-12-01T00:00:00Z"}}}
	shown := row{"siteId": "s1", "storeId": "store-live", "senderId": "desk", "statement": "I accept.", "emails": []row{
		{"email": "terms", "templateId": "t1", "since": "2026-12-01T00:00:00Z"}, {"email": "rejected", "templateId": "t3", "since": "2026-12-01T00:00:00Z"}}}
	for name, tc := range map[string]struct {
		in   WholesaleEmailsInput
		sent row // beside the site's; nil when nothing is
	}{
		"shown": {WholesaleEmailsInput{}, nil},
		"one more and one less": {WholesaleEmailsInput{Templates: map[string]string{"approved": "t2", "rejected": "none"}},
			row{"senderId": "desk", "statement": "I accept.", "termsTemplateId": "t1", "approvedTemplateId": "t2", "rejectedTemplateId": ""}},
		"the usual statement": {WholesaleEmailsInput{Statement: "none", SenderID: "other"},
			row{"senderId": "other", "statement": "", "termsTemplateId": "t1", "rejectedTemplateId": "t3"}},
		"nobody": {WholesaleEmailsInput{SenderID: "none"}, row{"senderId": "", "statement": "I accept."}},
	} {
		var seen []recorded
		tc.in.SiteID = "s1"
		out, err := WholesaleEmails(context.Background(), fakeCall(map[string][]row{"query siteById": {site}, "query wholesaleEmailsById": {held},
			"builtin wholesaleSetEmails": {{"saved": true, "storeId": "store-live"}}}, &seen), tc.in)
		if err != nil || !reflect.DeepEqual(out, shown) {
			t.Fatalf("%s: answered %v, %v", name, out, err)
		}
		if tc.sent == nil {
			if len(seen) != 2 {
				t.Errorf("%s: called %v", name, seen)
			}
			continue
		}
		tc.sent["accountId"], tc.sent["siteId"], tc.sent["storeId"] = "v1:accounts:account:self", "s1", "store-live"
		if len(seen) != 4 || !reflect.DeepEqual(seen[2], recorded{"builtin wholesaleSetEmails", tc.sent}) {
			t.Errorf("%s: called %v", name, seen)
		}
	}
	for says, in := range map[string]WholesaleEmailsInput{
		"expected an email": {SiteID: "s1", Templates: map[string]string{"contacted": "t1"}},
		"takes no template": {SiteID: "s1", SenderID: "none", Templates: map[string]string{"terms": "t1"}},
		"expected a site":   {},
	} {
		var seen []recorded
		if _, err := WholesaleEmails(context.Background(), fakeCall(map[string][]row{"query siteById": {site}, "query wholesaleEmailsById": nil}, &seen), in); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%v was answered %v, want %q", in, err, says)
		}
	}
}

// Where places decide, whoever may only decide on applications is shown no website. The page is asked
// for in the one organization there is, and the store has to be named.
func TestWhoeverIsShownNoWebsiteNamesTheStore(t *testing.T) {
	for _, tc := range []struct {
		name, store string
		sites       []row
		says        string
	}{
		{"named", "store-live", nil, ""},
		{"not named", "", nil, "--store"},
		{"another store than the website's", "store-other", []row{boundSite("store-live", "")}, "does not serve that store"},
	} {
		var seen []recorded
		out, err := WholesaleEmails(context.Background(), fakeCall(map[string][]row{"query siteById": tc.sites, "query wholesaleEmailsById": nil,
			"builtin wholesaleSetEmails": {{"saved": true, "storeId": "store-live"}}}, &seen), WholesaleEmailsInput{SiteID: "s1", StoreID: tc.store, SenderID: "desk"})
		if tc.says != "" {
			if err == nil || !strings.Contains(err.Error(), tc.says) || len(seen) != 1 {
				t.Errorf("%s: answered %v, %v after %v", tc.name, out, err, seen)
			}
			continue
		}
		want := recorded{"builtin wholesaleSetEmails", row{"accountId": "self", "siteId": "s1", "storeId": "store-live", "senderId": "desk", "statement": "", "readAt": "none"}}
		if err != nil || out["storeId"] != "store-live" || !slices.ContainsFunc(seen, func(r recorded) bool { return reflect.DeepEqual(r, want) }) {
			t.Errorf("%s: answered %v, %v after %v", tc.name, out, err, seen)
		}
	}
	var seen []recorded
	at, err := programPage(context.Background(), fakeCall(map[string][]row{"query siteById": nil}, &seen), "s1")
	if want := (row{"accountId": "self", "siteId": "s1", "section": "wholesale"}); err != nil || !reflect.DeepEqual(at, want) {
		t.Errorf("the page is %v, %v, want %v", at, err, want)
	}
}

func TestAnEmailIsAskedForByItsApplication(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]row{"builtin wholesaleSendEmail": {{"saved": true, "applicationId": "app-1", "email": "terms", "attempt": float64(2)}}}, &seen)
	out, err := WholesaleSend(context.Background(), call, "v1:wholesale:application:app-1")
	if want := (row{"applicationId": "app-1", "email": "terms", "attempt": float64(2)}); err != nil || !reflect.DeepEqual(out, want) || !reflect.DeepEqual(seen[0].args, row{"applicationId": "app-1"}) {
		t.Fatalf("answered %v, %v after %v", out, err, seen)
	}
	why := fakeCall(map[string][]row{"builtin wholesaleSendEmail": {{"saved": false, "issues": []any{"no template is chosen"}}}}, &seen)
	if out, err := WholesaleSend(context.Background(), why, "app-1"); err == nil || !strings.Contains(err.Error(), "no template is chosen") {
		t.Errorf("a refusal was answered %v, %v", out, err)
	}
	for _, id := range []string{"", "app-2"} {
		if out, err := WholesaleSend(context.Background(), call, id); err == nil {
			t.Errorf("%q was answered %v", id, out)
		}
	}
}

// A change is made to the emails as they were read: the instance is told which
// version that was, so it can refuse one that would undo another's.
func TestAChangeOfTheEmailsNamesWhatWasRead(t *testing.T) {
	site := boundSite("v1:deployables:store:store-live", "")
	site["accountId"] = "v1:accounts:account:self"
	for want, held := range map[string][]row{
		"2026-12-01T00:00:00.5Z": {{"storeId": "store-live", "createdAt": "2026-12-01T00:00:00.5Z"}},
		"none":                   nil,
	} {
		var seen []recorded
		if _, err := WholesaleEmails(context.Background(), fakeCall(map[string][]row{"query siteById": {site}, "query wholesaleEmailsById": held,
			"builtin wholesaleSetEmails": {{"saved": true}}}, &seen), WholesaleEmailsInput{SiteID: "s1", SenderID: "desk", Templates: map[string]string{"terms": "t1"}}); err != nil {
			t.Fatal(err)
		}
		if got := seen[2].args["readAt"]; got != want {
			t.Errorf("the change names %v, want %s", got, want)
		}
	}
}
