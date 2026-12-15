package main

// campaigns_dsl_test.go -- the access contract of the campaigns rows: only
// server code writes one; the rows a sign-up reads and writes on a site's
// borrowed authority belong to an organization and ask no rank of it; the
// private receipt is its writer's; and only the instance reads the
// suppression list.

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestCampaignsRowContract(t *testing.T) {
	for _, name := range []string{"audience", "recipient", "template", "senderIdentity", "consentEvent",
		"delivery", "newsletterBinding", "newsletterSignup", "journey", "journeyEnrollment"} {
		annotations, fields := appDecl(t, "campaigns", "concepts", "concept "+name)
		slices.Sort(annotations)
		if want := []string{"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId", clusterOwner, account="accountId")`, "@serverWritten"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", name, annotations, want)
		}
		if !slices.Contains(fields, "accountId string!") {
			t.Errorf("%s has the fields %v, want a required accountId string", name, fields)
		}
	}
	for name, want := range map[string][]string{
		"singleSendReceipt": {"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId")`, "@serverWritten"},
		"suppression":       {"@belongsTo(account, shared, stated)", "@rowAuthz(clusterOwner)", "@serverWritten"},
	} {
		annotations, _ := appDecl(t, "campaigns", "concepts", "concept "+name)
		slices.Sort(annotations)
		if !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", name, annotations, want)
		}
	}

	raw, err := os.ReadFile("campaigns/mutations.memql")
	if err != nil {
		t.Fatal(err)
	}
	mutations := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		header, ok := strings.CutSuffix(line, " {")
		if !ok || !strings.HasPrefix(header, "mutation ") {
			continue
		}
		mutations++
		if annotations, _ := appDecl(t, "campaigns", "mutations", header); !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s is annotated %v, want @serverOnly among them", header, annotations)
		}
	}
	if mutations == 0 {
		t.Error("campaigns/mutations.memql declares no mutation")
	}

	for _, query := range []string{"query suppression suppressionByDigest", "query suppression suppressionForOrganization"} {
		annotations, body := appDecl(t, "campaigns", "queries", query)
		if !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s is annotated %v, want @serverOnly among them", query, annotations)
		}
		filtered := false
		for _, line := range body {
			filtered = filtered || strings.HasPrefix(line, "filter ") && strings.Contains(line, "actor.isClusterOwner == true")
		}
		if !filtered {
			t.Errorf("%s does not filter on actor.isClusterOwner == true: %v", query, body)
		}
	}

	raw, err = os.ReadFile("campaigns/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	var seeds []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		seeds = append(seeds, strings.Join(strings.Fields(line), " "))
	}
	for _, want := range []string{
		`seed capability cap-owner-read-app-campaigns { roleSlug: "owner" verb: "read" resourceType: "app:campaigns" predefined: true }`,
		`seed capability cap-developer-read-app-campaigns { roleSlug: "developer" verb: "read" resourceType: "app:campaigns" predefined: true }`,
		`seed capability cap-owner-execute-app-campaigns-manage { roleSlug: "owner" verb: "execute" resourceType: "app:campaigns/manage" predefined: true }`,
	} {
		if !slices.Contains(seeds, want) {
			t.Errorf("campaigns/seeds.memql lacks %s", want)
		}
	}
}

// The owner's builtins run for who holds the campaigns manage part, and
// readiness for who may read the app; each takes the arguments its handler
// reads, and says what it does.
func TestCampaignsBuiltinContracts(t *testing.T) {
	const manage = `@requiresCapability("execute", "app:campaigns/manage")`
	for _, tc := range []struct{ name, capability, body string }{
		{"campaignSaveTemplate", "saveTemplate",
			"templateId string! accountId string! name string! content object! expectedRevision string action string purpose string"},
		{"campaignSaveSender", "saveSender",
			`senderIdentityId string! accountId string! address string! fromName string! replyTo string status enum("active", "disabled") notes string`},
		{"campaignSaveAudience", "saveAudience",
			`audienceId string! accountId string! name string! description string confirmation enum("none", "required") status enum("active", "archived")`},
		{"campaignSaveJourney", "saveJourney",
			"journeyId string! accountId string! name string! description string trigger object! steps []object! expectedRevision string"},
		{"campaignSetJourneyState", "setJourneyState",
			`journeyId string! action enum("activate", "pause", "archive")! expectedRevision string!`},
		{"campaignRetryEnrollments", "retryEnrollments",
			"journeyId string! enrollmentIds []string"},
	} {
		annotations, body := appDecl(t, "campaigns", "builtins", "builtin "+tc.name)
		want := []string{"@sdk", `@executor("integration.campaigns.` + tc.capability + `")`, manage}
		if !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", tc.name, annotations, want)
		}
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s takes %q, want %q", tc.name, got, tc.body)
		}
	}
	// Whoever may read an organization's email may ask whether it can send;
	// the handler then asks for the right to send there.
	annotations, body := appDecl(t, "campaigns", "builtins", "builtin campaignSendingReadiness")
	if want := []string{"@sdk", `@executor("integration.campaigns.sendingReadiness")`, `@requiresCapability("read", "app:campaigns")`}; !slices.Equal(annotations, want) {
		t.Errorf("campaignSendingReadiness is annotated %v, want %v", annotations, want)
	}
	if got, want := strings.Join(body, " "), "accountId string! senderIdentityId string"; got != want {
		t.Errorf("campaignSendingReadiness takes %q, want %q", got, want)
	}

	raw, err := os.ReadFile("campaigns/builtins.memql")
	if err != nil {
		t.Fatal(err)
	}
	described := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "@description(") && strings.HasSuffix(line, `")`) && len(line) > len(`@description("")`):
			described = true
		case strings.HasPrefix(line, "builtin "):
			if !described {
				t.Errorf("%s has no @description", strings.TrimSuffix(line, " {"))
			}
			described = false
		case strings.Contains(line, "@description(") || strings.Contains(line, "@default("):
			t.Errorf("an argument is described or defaulted: %s", line)
		}
	}
}
