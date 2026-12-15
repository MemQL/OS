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
