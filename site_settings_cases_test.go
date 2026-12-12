package main

// site_settings_cases_test.go -- the cases of the first live read and change of a site.
//
// Live, each case's caller sends updateSiteSandboxSettings, or a direct write
// of the site's sandboxSettings, then every caller that can read the site reads
// it back with siteById. A refused change leaves
// the settings unchanged, and its public error reference leads to the matching
// private log entry. Until a node built here can run them, this file holds the
// cases and checks them against what they rest on: the capability rows, the
// site's row tier, the read and the rules on a setting.

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type siteCase struct {
	caller  string            // one signed-in person holding this role
	site    string            // a key of caseSites
	send    map[string]string // the settings sent, which replace the old ones whole
	refused string            // "" for accepted; else what refuses: "capability" or "settings key"
	after   map[string]string // what siteById shows afterwards to every caller that can read the site
	direct  bool              // sent as a direct write of the row rather than the named mutation
}

// Each site is created by the person holding the role named, in the instance's
// own account, and starts with startSettings.
var (
	caseSites     = map[string]string{"site-of-owner": "owner", "site-of-developer": "developer"}
	startSettings = map[string]string{"apiBase": "https://api.example.test/v1", "displayLabel": "start"}
	siteCases     = []siteCase{
		// admin holds every data verb and reads the app, but not its preview part.
		{"admin", "site-of-owner", apiBase("admin"), "capability", startSettings, false},
		{"admin", "site-of-developer", apiBase("admin"), "capability", startSettings, false},
		{"owner", "site-of-owner", apiBase("owner"), "", apiBase("owner"), false},
		{"developer", "site-of-developer", apiBase("developer"), "", apiBase("developer"), false},
		// Both sites are in the instance's own account, so the account admits the developer.
		{"developer", "site-of-owner", apiBase("developer-on-owner"), "", apiBase("developer-on-owner"), false},
		// The owner is the cluster owner.
		{"owner", "site-of-developer", apiBase("owner-on-developer"), "", apiBase("owner-on-developer"), false},
		{"owner", "site-of-owner", map[string]string{"display-label": "x"}, "settings key", apiBase("developer-on-owner"), false},
		// A direct write has no named mutation in front of it to refuse admin,
		// so the site's guard is what refuses it.
		{"admin", "site-of-owner", apiBase("admin-direct"), "capability", apiBase("developer-on-owner"), true},
		{"developer", "site-of-owner", apiBase("developer-direct"), "", apiBase("developer-direct"), true},
	}
)

func apiBase(path string) map[string]string {
	return map[string]string{"apiBase": "https://api.example.test/" + path}
}

// TestSiteSettingsCasesFollowTheGrants: exactly the callers whose role holds
// no row for the preview part are refused by the capability.
func TestSiteSettingsCasesFollowTheGrants(t *testing.T) {
	seeds, err := os.ReadFile("deployables/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	roleSlug := regexp.MustCompile(`roleSlug:\s*"([^"]+)"`)
	holds := map[string]bool{}
	for _, row := range capabilityRow.FindAllStringSubmatch(string(seeds), -1) {
		verb, res, role := rowVerb.FindStringSubmatch(row[1]), rowResource.FindStringSubmatch(row[1]), roleSlug.FindStringSubmatch(row[1])
		if verb != nil && res != nil && role != nil && verb[1] == "execute" && res[1] == "app:deployables/preview" {
			holds[role[1]] = true
		}
	}
	for i, c := range siteCases {
		if !holds[c.caller] != (c.refused == "capability") {
			t.Errorf("case %d: %s holds the preview part: %v, but the case says refused by %q", i+1, c.caller, holds[c.caller], c.refused)
		}
	}
}

// TestSiteSettingsCasesReadBackWhatTheyWrote plays the cases in order: an
// accepted change replaces the settings whole, a refused one leaves them, and
// only a broken setting is refused by the rules on a setting.
func TestSiteSettingsCasesReadBackWhatTheyWrote(t *testing.T) {
	if !validSettings(startSettings) {
		t.Fatal("the starting settings break a rule on a setting")
	}
	now := map[string]map[string]string{}
	for site := range caseSites {
		now[site] = startSettings
	}
	for i, c := range siteCases {
		if _, ok := now[c.site]; !ok {
			t.Fatalf("case %d: no site %q", i+1, c.site)
		}
		if validSettings(c.send) == (c.refused == "settings key") {
			t.Errorf("case %d: settings %v valid: %v, but the case says refused by %q", i+1, c.send, validSettings(c.send), c.refused)
		}
		if c.refused == "" {
			now[c.site] = c.send
		}
		if !maps.Equal(c.after, now[c.site]) {
			t.Errorf("case %d: after %v, want %v", i+1, c.after, now[c.site])
		}
	}
}

// validSettings holds a setting to the rules the engine checks beside the
// write, which decide: a key a bundle can read, not ending in Ref, a plain
// string of at most 2048 characters, at most 64 keys.
func validSettings(s map[string]string) bool {
	key := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
	for k, v := range s {
		if !key.MatchString(k) || strings.HasSuffix(k, "Ref") || len([]rune(v)) > 2048 {
			return false
		}
	}
	return len(s) <= 64
}

// TestSiteSettingsCasesRestOnTheSiteAndItsRead: the cross cases hold only under
// the site's row tier, and every caller reads back only through siteById,
// which asks no capability and returns the settings and whose they are.
func TestSiteSettingsCasesRestOnTheSiteAndItsRead(t *testing.T) {
	annotations, _ := sandboxDecl(t, "concepts", "concept site")
	for _, want := range []string{`@rowAuthz(owner="ownerUserId", clusterOwner, account="accountId")`, `@belongsTo(account, shared, stated)`} {
		if !slices.Contains(annotations, want) {
			t.Errorf("site lacks %s", want)
		}
	}
	annotations, body := sandboxDecl(t, "queries", "query site siteById")
	if !slices.Contains(annotations, "@actor") || slices.ContainsFunc(annotations, func(a string) bool { return strings.HasPrefix(a, "@requiresCapability") }) {
		t.Errorf("siteById annotations %v: want @actor and no capability", annotations)
	}
	if got, want := strings.Join(body, " "), "args { siteId string! } filter row => row.id == args.siteId && isNotDeleted(row) shape siteFull"; got != want {
		t.Errorf("siteById body %q, want %q", got, want)
	}
	_, projection := sandboxDecl(t, "shapes", "shape site siteFull")
	for _, field := range []string{"sandboxSettings", "ownerUserId", "accountId"} {
		if !slices.Contains(projection, field) {
			t.Errorf("siteFull lacks %s", field)
		}
	}
}
