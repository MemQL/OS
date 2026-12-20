package discovery

import (
	"context"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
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

// A protected workflow may depend on a reviewed builtin that takes no
// arguments, such as clearing the delivery report receiver. It is pinned to
// its handler and authority like any other, and taking arguments is a change.
func TestProtectedDependencyWithoutArguments(t *testing.T) {
	a := App{ID: "email", Domain: "email", Provider: "email"}
	pinned := func() *memql.Function {
		return &memql.Function{
			Name:               "emailClearFeedbackReceiver",
			Type:               memql.FunctionTypeBuiltin,
			Enabled:            true,
			Executor:           "integration.email.clearFeedbackReceiver",
			RequiresCapability: memql.CapabilityRequirement{Verb: "execute", Resource: "app:email/connection"},
			BuiltinArgs:        &memql.BuiltinArgContract{Profile: memql.BuiltinArgProfileNone},
		}
	}
	if !checkedHandler(a, "emailClearFeedbackReceiver", pinned()) {
		t.Fatal("the reviewed handler was refused")
	}
	for what, change := range map[string]func(f *memql.Function){
		"another handler":    func(f *memql.Function) { f.Executor += "Other" },
		"another authority":  func(f *memql.Function) { f.RequiresCapability.Resource = "app:other" },
		"an object":          func(f *memql.Function) { f.BuiltinArgs.Profile = memql.BuiltinArgProfileObject },
		"a key":              func(f *memql.Function) { f.BuiltinArgs.StringKey = "topic" },
		"open properties":    func(f *memql.Function) { open := true; f.BuiltinArgs.AdditionalProperties = &open },
		"a disabled builtin": func(f *memql.Function) { f.Enabled = false },
	} {
		f := pinned()
		change(f)
		if checkedHandler(a, "emailClearFeedbackReceiver", f) {
			t.Errorf("accepted %s", what)
		}
	}
}
