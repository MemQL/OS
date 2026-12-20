package discovery

import (
	"context"
	"strings"
	"testing"
)

// The original cross-operation review is pinned independently of the
// registration table. Direct projections must lead to an actual binding.
// Internal prerequisites and protected operations may never become an
// additional generic mutation solely because a visible workflow uses them.
func TestRelatedOperationBoundaries(t *testing.T) {
	cases := []struct{ domain, through, ops string }{
		{"campaigns", "senderIdentitiesForAccount", "senderIdentities"},
		{"deployables", "deployableDetails", "siteById packageById"},
		{"deployables", "deployableInventory", "sitesInAccount"},
		{"deployables", "deployableSection", "customDomainsForSite packageDeploymentById packageDeployments storeById"},
		{"deployables", "deployableChange", "customDomainAdd removeCustomDomain packageDeploy packagePublishSiteVersion packageSetAutoDeploy updateSiteBundle updateSiteStatus updateSitePreviewBinding updateSiteStoreBinding updateSiteSandboxSettings updateSiteSettings updateSiteShopperForms"},
		{"wholesale", "deployableSection", "applicationById applicationDecisionById"},
		{"wholesale", "deployableChange", "wholesaleRecordDecision"},
		{"deployables", "protected", "bindSitePreviewStoreIfUnbound bindSiteStoreIfUnbound customDomainDNSGuidance updateSiteStoreSettings"},
		{"deployables", "backing", "promoteSiteCandidate setPackageAutoDeploy setSiteCandidate customDomainById sitesBoundToStore sitesForPackage storeByDomain"},
	}
	seen := map[string]bool{}
	for _, test := range cases {
		for _, op := range strings.Fields(test.ops) {
			if seen[op] {
				t.Fatal("duplicate route", op)
			}
			seen[op] = true
			g := gap(test.domain, op, "unreviewed task")
			reason, through := "authorized projection", test.through
			switch through {
			case "backing":
				reason, through = "backing operation", ""
			case "protected":
				reason, through = "dedicated handler required", ""
			}
			if g.Reason != reason || g.Through != through || g.Audience == "" || g.Via == "" || g.Via == "review required" {
				t.Errorf("%s has wrong route %+v", op, g)
			}
			if gap("different", op, "unreviewed task").Through != "" || gap(test.domain, op, "internal or disabled").Through != "" {
				t.Errorf("scope widened for %s", op)
			}
		}
	}
	if len(seen) != 34 {
		t.Fatal(len(seen))
	}
}

func TestProtectedRegistrationRefusesInvalidDependencies(t *testing.T) {
	valid := Protected{ID: "badge", Title: "Manage badges", Operations: "createBadgeIdentity", Check: func(context.Context, Request) bool { return true }}
	a := App{Domain: "identity", Protected: []Protected{valid}}
	validateProtected(a)
	invalid := func(a App) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Error("accepted unsafe protected registration")
			}
		}()
		validateProtected(a)
	}
	for _, op := range []string{"", "notRegistered", "createAccessRequest", "approveDeviceCode", "createAuthCode", "createBadgeIdentity createBadgeIdentity"} {
		b := valid
		b.Operations = op
		invalid(App{Domain: "identity", Protected: []Protected{b}})
	}
	invalid(App{Domain: "identity", Protected: []Protected{valid, valid}})
	a.Tasks = []Binding{{Operation: "createBadgeIdentity"}}
	invalid(a)
	a.Tasks = nil
	a.Protected[0].Check = nil
	invalid(a)
}
