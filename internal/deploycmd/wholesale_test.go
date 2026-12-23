package deploycmd

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The command sets the store up through the builtin, then reads the store's
// settings row back and reports it as the instance holds it.
func TestWholesaleSettingsCallsTheBuiltinAndReadsTheRowBack(t *testing.T) {
	for _, tc := range []struct {
		store string
		open  bool
	}{{"store-live", true}, {"v1:deployables:store:store-live", false}} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin wholesaleSetSettings": {{"settingsId": "store-live", "storeId": "store-live", "siteId": "s1", "accountId": "self", "applicationsOpen": tc.open}},
			"query wholesaleSettingsById": {{"id": "store-live", "ownerUserId": "owner-1", "storeId": "store-live", "siteId": "s1",
				"accountId": "self", "applicationsOpen": tc.open, "createdAt": "2026-12-15T09:30:00Z"}},
			"query wholesaleTeamById": nil,
		}, &seen)
		out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: tc.store, Open: tc.open})
		if err != nil {
			t.Fatal(err)
		}
		want := []recorded{
			{"builtin wholesaleSetSettings", map[string]any{"siteId": "v1:deployables:site:s1", "storeId": "store-live", "applicationsOpen": tc.open}},
			{"query wholesaleSettingsById", map[string]any{"settingsId": "store-live"}},
			{"query wholesaleTeamById", map[string]any{"teamId": "store-live"}},
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatalf("%s: called %v, want %v", tc.store, seen, want)
		}
		// A row that declares no fields answers an empty list of them, and a store
		// with no team says that nobody is told.
		if answer := map[string]any{"settingsId": "store-live", "storeId": "store-live", "siteId": "s1", "accountId": "self", "applicationsOpen": tc.open,
			"fields": []map[string]any{}, "teamEmail": "", "teamSenderId": ""}; !reflect.DeepEqual(out, answer) {
			t.Fatalf("%s: answered %v, want %v", tc.store, out, answer)
		}
	}
}

func TestWholesaleSettingsRefusesABadSiteOrStore(t *testing.T) {
	for _, tc := range [][2]string{
		{"", "store-live"}, {"a/b", "store-live"}, {"v1:deployables:site:", "store-live"},
		{"s1", ""}, {"s1", "a/b"}, {"s1", "v1:deployables:store:"}, {"s1", " store-live"},
	} {
		var seen []recorded
		if _, err := WholesaleSettings(context.Background(), fakeCall(nil, &seen), WholesaleSettingsInput{SiteID: tc[0], StoreID: tc[1], Open: true}); err == nil || len(seen) != 0 {
			t.Errorf("site %q, store %q: err %v, calls %v", tc[0], tc[1], err, seen)
		}
	}
}

// A read-back that is not the store's settings row is refused, not reported.
func TestWholesaleSettingsRefusesAnotherRowReadBack(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{
		"builtin wholesaleSetSettings": {{"settingsId": "store-live"}},
		"query wholesaleSettingsById":  {{"id": "store-other", "storeId": "store-other", "applicationsOpen": true}},
	}, &seen)
	if out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true}); err == nil {
		t.Fatalf("reported %v", out)
	}
}

// A set-up that names fields sends them, and one that names none sends no
// fields, so the store keeps the ones it holds. The answer shows the fields
// the row holds once the write is done.
func TestWholesaleSettingsSendsFieldsOnlyWhenGiven(t *testing.T) {
	declared := []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
	}
	// The row as the SDK reads it back: decoded JSON.
	held := []any{
		map[string]any{"name": "segment", "required": true, "enum": []any{"A", "B"}},
		map[string]any{"name": "branches", "numeric": true, "minimum": float64(1), "maximum": float64(9999)},
	}
	for _, tc := range []struct {
		name   string
		fields []map[string]any
		sent   any
	}{
		{"no fields named", nil, nil},
		{"fields named", declared, declared},
		{"an empty list", []map[string]any{}, []map[string]any{}},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin wholesaleSetSettings": {{"settingsId": "store-live"}},
			"query wholesaleSettingsById": {{"id": "v1:wholesale:wholesaleSettings:store-live", "storeId": "store-live", "siteId": "s1",
				"accountId": "self", "applicationsOpen": true, "applicationFields": held}},
			"query wholesaleTeamById": nil,
		}, &seen)
		out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true, Fields: tc.fields})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		args := map[string]any{"siteId": "v1:deployables:site:s1", "storeId": "store-live", "applicationsOpen": true}
		if tc.sent != nil {
			args["fields"] = tc.sent
		}
		if len(seen) != 3 || !reflect.DeepEqual(seen[0], recorded{"builtin wholesaleSetSettings", args}) {
			t.Fatalf("%s: called %v, want the builtin with %v", tc.name, seen, args)
		}
		if !reflect.DeepEqual(out["fields"], declared) {
			t.Fatalf("%s: answered the fields %v, want %v", tc.name, out["fields"], declared)
		}
	}
}

// A set-up that names where the store's team is told names it once the store is
// set up, the address and the sender together, both empty to clear them. One
// that names neither leaves the team as it is. The answer shows the team the
// instance holds once that is done.
func TestWholesaleSettingsNamesTheTeamOnlyWhenGiven(t *testing.T) {
	set := recorded{"builtin wholesaleSetSettings", map[string]any{"siteId": "v1:deployables:site:s1", "storeId": "store-live", "applicationsOpen": true}}
	read := []recorded{{"query wholesaleSettingsById", map[string]any{"settingsId": "store-live"}}, {"query wholesaleTeamById", map[string]any{"teamId": "store-live"}}}
	for name, tc := range map[string]struct {
		team *WholesaleTeam
		want []recorded
	}{
		"no team named": {nil, nil},
		"a team named": {&WholesaleTeam{Email: "team@example.test", SenderID: "sender-1"}, []recorded{{"builtin wholesaleSetTeam",
			map[string]any{"storeId": "store-live", "email": "team@example.test", "senderId": "sender-1"}}}},
		"the team is cleared": {&WholesaleTeam{}, []recorded{{"builtin wholesaleSetTeam", map[string]any{"storeId": "store-live", "email": "", "senderId": ""}}}},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin wholesaleSetSettings": {{"settingsId": "store-live"}},
			"builtin wholesaleSetTeam":     {{"storeId": "store-live"}},
			"query wholesaleSettingsById":  {{"id": "store-live", "storeId": "store-live", "applicationsOpen": true}},
			"query wholesaleTeamById":      {{"id": "store-live", "storeId": "store-live", "email": "held@example.test", "senderId": "sender-held"}},
		}, &seen)
		out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true, Team: tc.team})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := slices.Concat([]recorded{set}, tc.want, read); !reflect.DeepEqual(seen, want) {
			t.Fatalf("%s: called %v, want %v", name, seen, want)
		}
		if out["teamEmail"] != "held@example.test" || out["teamSenderId"] != "sender-held" {
			t.Fatalf("%s: answered the team %v and the sender %v, want those the instance holds", name, out["teamEmail"], out["teamSenderId"])
		}
	}
}

// The store is set up before its team is named, so a team that is refused is
// answered with what is done and what is not.
func TestATeamThatIsRefusedSaysTheStoreIsSetUp(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"builtin wholesaleSetSettings": {{"settingsId": "store-live"}}}, &seen)
	_, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true,
		Team: &WholesaleTeam{Email: "team@example.test", SenderID: "sender-1"}})
	if err == nil || !strings.Contains(err.Error(), "the store's settings are written, but not where its team is told: unexpected builtin wholesaleSetTeam") {
		t.Fatalf("answered %v", err)
	}
}

// An instance on a version that knows no team and no notices still sets a store
// up and lists its applications: the answer says that the rest could not be
// read, never that there is none.
func TestAnInstanceThatKnowsNoTeamStillAnswers(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{
		"builtin wholesaleSetSettings": {{"settingsId": "store-live"}},
		"query wholesaleSettingsById":  {{"id": "store-live", "storeId": "store-live", "applicationsOpen": true}},
		"query siteById":               {boundSite("store-live", "")},
		"query applicationsForStore":   {application("app-1")},
		"query applicationById":        {application("app-1")},
	}, &seen)
	set, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, named := set["teamEmail"]; named || set["applicationsOpen"] != true || set["teamUnread"] != "unexpected query wholesaleTeamById" {
		t.Errorf("the settings answered %v", set)
	}
	list, err := WholesaleApplications(context.Background(), call, "s1", "store-live", 50)
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := list["applications"].([]map[string]any)
	if len(listed) != 1 || listed[0]["companyName"] != "Example Co" || list["noticesUnread"] != "unexpected query applicationNoticesForStore" {
		t.Fatalf("the listing answered %v", list)
	}
	if _, shown := listed[0]["notice"]; shown {
		t.Errorf("the listing says what became of a notice nobody could read: %v", listed[0])
	}
	one, err := WholesaleApplication(context.Background(), call, "app-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, shown := one["notice"]; shown || one["companyName"] != "Example Co" || one["noticeUnread"] != "unexpected query applicationNoticeById" ||
		one["emails"] != nil || one["emailsUnread"] != "unexpected query applicantEmailsByIds" {
		t.Errorf("the application answered %v", one)
	}
}

// noticeRow is an application's notice as the SDK reads it.
func noticeRow(application, status, reason string) map[string]any {
	return map[string]any{"id": "v1:wholesale:applicationNotice:" + application + "-received", "applicationId": application, "storeId": "store-live",
		"ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:self", "status": status, "reason": reason,
		"appliedAt": "2026-12-15T09:30:00.000000000Z", "statusAt": "2026-12-15T09:31:00.000000000Z", "sentAt": "2026-12-15T09:30:40.000000000Z",
		"nextLookAt": "2026-12-15T09:33:00.000000000Z"}
}

// application is a row of applicationsForStore as the SDK reads it, holding
// what the listing must never show.
func application(id string) map[string]any {
	return map[string]any{"id": "v1:wholesale:application:" + id, "storeId": "store-live", "siteId": "s1", "source": "storefront",
		"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "ada@example.test",
		"submittedAt": "2026-12-15T09:30:00.000000000Z", "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:self",
		"details":            map[string]any{"segment": "A", "branches": float64(12)},
		"sealedDetails":      map[string]any{"taxId": "private-value"},
		"sealedFingerprints": map[string]any{"taxId": "...6789"},
	}
}

// boundSite is the site s1 as siteById reads it, its binding naming a store.
func boundSite(binding, preview string) map[string]any {
	site := map[string]any{"id": "v1:deployables:site:s1"}
	if binding != "" {
		site["binding"] = map[string]any{"storeId": binding}
	}
	if preview != "" {
		site["previewBinding"] = map[string]any{"storeId": preview}
	}
	return site
}

// The listing shows each application's details, the fingerprints of its sealed
// fields, never a sealed value, and its notice; the first limit of them, and
// whether the store holds more. A site that does not serve the store is refused.
func TestTheListingShowsDetailsAndFingerprintsOnly(t *testing.T) {
	page := make([]map[string]any, 51)
	for i := range page {
		page[i] = application(fmt.Sprintf("app-%d", i+1))
	}
	bare := application("app-52")
	for _, k := range []string{"details", "sealedDetails", "sealedFingerprints"} {
		delete(bare, k)
	}
	for _, tc := range []struct {
		name  string
		site  map[string]any
		rows  []map[string]any
		limit int
		count int
		more  bool
	}{
		{"a full page", boundSite("v1:deployables:store:store-live", ""), page, 50, 50, true},
		{"a short page", boundSite("", "store-live"), page[:3], 50, 3, false},
		{"a page past the limit", boundSite("store-live", ""), page[:3], 2, 2, true},
		{"an application with no details", boundSite("store-live", ""), []map[string]any{bare}, 1, 1, false},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"query siteById":                   {tc.site},
			"query applicationsForStore":       tc.rows,
			"query applicationNoticesForStore": {noticeRow("app-2", "held", "sender"), noticeRow("app-1", "delivered", "")},
		}, &seen)
		out, err := WholesaleApplications(context.Background(), call, "s1", "v1:deployables:store:store-live", tc.limit)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		want := []recorded{
			{"query siteById", map[string]any{"siteId": "v1:deployables:site:s1"}},
			{"query applicationsForStore", map[string]any{"storeId": "store-live"}},
			{"query applicationNoticesForStore", map[string]any{"storeId": "store-live"}},
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatalf("%s: called %v, want %v", tc.name, seen, want)
		}
		listed, _ := out["applications"].([]map[string]any)
		if out["siteId"] != "s1" || out["storeId"] != "store-live" || len(listed) != tc.count || out["more"] != tc.more {
			t.Fatalf("%s: answered %d applications of %v, more %v", tc.name, len(listed), out["storeId"], out["more"])
		}
		printed, _ := json.Marshal(out)
		if strings.Contains(string(printed), "private-value") || strings.Contains(string(printed), "sealedDetails") {
			t.Fatalf("%s: the listing shows a sealed value: %s", tc.name, printed)
		}
		first := map[string]any{"applicationId": "app-1", "submittedAt": "2026-12-15T09:30:00.000000000Z", "siteId": "s1",
			"source": "storefront", "companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "ada@example.test",
			"details": map[string]any{"segment": "A", "branches": float64(12)}, "sealed": map[string]any{"taxId": "...6789"},
			"notice": map[string]any{"status": "delivered", "reason": "", "statusAt": "2026-12-15T09:31:00.000000000Z", "sentAt": "2026-12-15T09:30:40.000000000Z"}}
		if tc.name == "an application with no details" {
			// Nor a notice: no team was named when it arrived.
			first["applicationId"], first["details"], first["sealed"], first["notice"] = "app-52", map[string]any{}, map[string]any{}, map[string]any{}
		}
		if !reflect.DeepEqual(listed[0], first) {
			t.Fatalf("%s: listed\n%v\nwant\n%v", tc.name, listed[0], first)
		}
		if len(listed) > 1 {
			if second, _ := listed[1]["notice"].(map[string]any); second["status"] != "held" || second["reason"] != "sender" {
				t.Fatalf("%s: the second application's notice is %v", tc.name, second)
			}
		}
	}

	for name, site := range map[string]map[string]any{
		"a site serving another store": boundSite("store-other", "store-preview"),
		"a site serving no store":      boundSite("", ""),
		"another site":                 {"id": "v1:deployables:site:s2", "binding": map[string]any{"storeId": "store-live"}},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{"query siteById": {site}, "query applicationsForStore": page}, &seen)
		if out, err := WholesaleApplications(context.Background(), call, "s1", "store-live", 50); err == nil || len(seen) != 1 {
			t.Errorf("%s: answered %v, %v after %v, want a refusal before the store's applications are read", name, out, err, seen)
		}
	}
	for _, tc := range []struct {
		site, store string
		limit       int
	}{{"s1", "store-live", 0}, {"s1", "store-live", 51}, {"", "store-live", 50}, {"s1", "", 50}, {"a/b", "store-live", 50}, {"s1", "v1:deployables:store:", 50}} {
		var seen []recorded
		if _, err := WholesaleApplications(context.Background(), fakeCall(nil, &seen), tc.site, tc.store, tc.limit); err == nil || len(seen) != 0 {
			t.Errorf("site %q, store %q, limit %d: err %v, calls %v", tc.site, tc.store, tc.limit, err, seen)
		}
	}
}

// One application shows what the listing shows, its notice too, and its store;
// asked to, it reveals one sealed field through the reveal builtin, and no
// other.
func TestWholesaleApplicationRevealsOneField(t *testing.T) {
	listed := map[string]any{"applicationId": "app-1", "storeId": "store-live", "submittedAt": "2026-12-15T09:30:00.000000000Z",
		"siteId": "s1", "source": "storefront", "companyName": "Example Co", "applicantName": "Ada Example",
		"applicantEmail": "ada@example.test", "details": map[string]any{"segment": "A", "branches": float64(12)},
		"sealed":   map[string]any{"taxId": "...6789"},
		"notice":   map[string]any{"status": "undelivered", "reason": "bounced", "statusAt": "2026-12-15T09:31:00.000000000Z", "sentAt": "2026-12-15T09:30:40.000000000Z"},
		"decision": "Approved", "access": "Check access in the store", "steps": []string{"revoke", "grantVerified", "grantFailed"},
		"record": []map[string]any{{"what": "Approved", "note": "2026-12-16T10:00:00Z"}},
		"emails": []map[string]any{{"email": "terms", "attempt": float64(2), "status": "delivered", "reason": "", "statusAt": "2026-12-15T10:00:00Z", "sentAt": "2026-12-15T09:59:00Z"}}}
	read := []recorded{
		{"query applicationById", map[string]any{"applicationId": "app-1"}},
		{"query applicationNoticeById", map[string]any{"noticeId": "app-1-received"}},
		{"query applicantEmailsByIds", map[string]any{"emailIds": []string{"v1:wholesale:applicantEmail:app-1-terms", "v1:wholesale:applicantEmail:app-1-approved",
			"v1:wholesale:applicantEmail:app-1-rejected", "v1:wholesale:applicantEmail:app-1-revoked"}}},
		{"builtin deployableSection", appPage("app-1")},
	}
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"query applicationById": {application("app-1")},
		"query applicationNoticeById": {noticeRow("app-1", "undelivered", "bounced")}, "builtin deployableSection": {approvedPage()},
		"query applicantEmailsByIds": {{"id": "v1:wholesale:applicantEmail:app-1-terms", "kind": "terms", "attempt": float64(2), "requestedBy": "v1:identity:user:u1",
			"status": "delivered", "statusAt": "2026-12-15T10:00:00Z", "sentAt": "2026-12-15T09:59:00Z"}}}, &seen)
	out, err := WholesaleApplication(context.Background(), call, "v1:wholesale:application:app-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, listed) || !reflect.DeepEqual(seen, read) {
		t.Fatalf("answered %v after %v", out, seen)
	}

	seen = nil
	call = fakeCall(map[string][]map[string]any{
		"query applicationById":       {application("app-1")},
		"query applicationNoticeById": nil,
		"query applicantEmailsByIds":  nil,
		"builtin deployableSection":   {approvedPage()},
		"builtin wholesaleRevealApplicationField": {{"id": "wholesale:field:revealed@x", "concept": "wholesale:field:revealed",
			"applicationId": "app-1", "field": "taxId", "value": "revealed-value"}},
	}, &seen)
	out, err = WholesaleApplication(context.Background(), call, "app-1", "taxId")
	if err != nil {
		t.Fatal(err)
	}
	want := append(slices.Clone(read), recorded{"builtin wholesaleRevealApplicationField", map[string]any{"applicationId": "app-1", "field": "taxId"}})
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("called %v, want %v", seen, want)
	}
	if !reflect.DeepEqual(out["notice"], map[string]any{}) {
		t.Fatalf("an application nobody was told of shows the notice %v", out["notice"])
	}
	if !reflect.DeepEqual(out["revealed"], map[string]any{"field": "taxId", "value": "revealed-value"}) {
		t.Fatalf("revealed %v", out["revealed"])
	}
	if printed, _ := json.Marshal(out); strings.Contains(string(printed), "private-value") {
		t.Fatalf("the answer shows a sealed value it was not asked for: %s", printed)
	}

	for name, receipt := range map[string]map[string]any{
		"another field":       {"applicationId": "app-1", "field": "permit", "value": "x"},
		"another application": {"applicationId": "app-2", "field": "taxId", "value": "x"},
		"no value":            {"applicationId": "app-1", "field": "taxId"},
	} {
		seen = nil
		call = fakeCall(map[string][]map[string]any{"query applicationById": {application("app-1")}, "query applicationNoticeById": nil,
			"builtin wholesaleRevealApplicationField": {receipt}}, &seen)
		if out, err := WholesaleApplication(context.Background(), call, "app-1", "taxId"); err == nil {
			t.Errorf("%s: answered %v", name, out)
		}
	}

	seen = nil
	call = fakeCall(map[string][]map[string]any{"query applicationById": {application("app-2")}}, &seen)
	if out, err := WholesaleApplication(context.Background(), call, "app-1", "taxId"); err == nil || len(seen) != 1 {
		t.Fatalf("another application read back: answered %v, %v after %v, want a refusal and no reveal", out, err, seen)
	}
	for _, id := range []string{"", "a/b", "v1:wholesale:application:", " app-1"} {
		seen = nil
		if _, err := WholesaleApplication(context.Background(), fakeCall(nil, &seen), id, ""); err == nil || len(seen) != 0 {
			t.Errorf("id %q: err %v, calls %v", id, err, seen)
		}
	}
}
