package discovery

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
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
	// A step that no operation takes says on which page a person takes it, and
	// one that names both would say two things.
	onAPage := valid
	onAPage.Operations, onAPage.Page = "", "/badges"
	validateProtected(App{Domain: "identity", Protected: []Protected{onAPage}})
	onAPage.Operations = valid.Operations
	invalid(App{Domain: "identity", Protected: []Protected{onAPage}})
	// The page is one of the sign-in node, so an address of another host is none.
	onAPage.Operations = ""
	for _, elsewhere := range []string{"https://elsewhere.example/badges", "//elsewhere.example/badges"} {
		onAPage.Page = elsewhere
		invalid(App{Domain: "identity", Protected: []Protected{onAPage}})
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

// A person goes through a ceremony over their own session's messages and never
// calls the mutation behind it, so its step is told also when that mutation is
// the server's alone. That holds for the ceremony's own step. Any other step
// with an operation of the server's alone is one nobody can take.
func TestACeremonysMutationMayBeTheServersAlone(t *testing.T) {
	mutation := func(operation string, alone bool) *memql.Function {
		return &memql.Function{Name: operation, Enabled: true, ServerOnly: alone, FunctionKind: "mutation", Origin: "unified:identity/mutations.memql:" + operation}
	}
	e := knowing(t, mutation("revokeAuthSession", true), mutation("scheduleAccountDeletion", true), mutation("updateMyProfile", false))
	step := func(id, operation string) Protected {
		return Protected{ID: id, Title: "Manage " + id, Operations: operation, Check: func(context.Context, Request) bool { return true }}
	}
	// The person is in their own session, with the role their sign-in read and
	// in an account they may write in. So the one thing that keeps an operation
	// from them is that it is the server's.
	claims := map[string]any{"sub": thePerson, "sid": "s1"}
	stored := auth.QueryRunnerFunc(func(context.Context, string) (any, error) { return map[string]any{"role": "owner"}, nil })
	person, err := auth.NewIdentityResolver(stored, nil).LoadFromClaims(context.Background(), claims)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), claims), person)
	ctx = auth.ContextWithSessionAccount(ctx, thePerson, auth.SessionAccount{Account: "self", SetBy: auth.SessionAccountChosen})
	told := workflows(ctx, App{ID: "identity", Domain: "identity", Protected: []Protected{
		step("sessions", "revokeAuthSession"), step("badges", "revokeAuthSession"),
		step("deletion", "scheduleAccountDeletion"), step("profile", "updateMyProfile"),
	}}, Request{Engine: e})
	if want := []Workflow{{"identity.sessions", "Manage sessions"}, {"identity.profile", "Manage profile"}}; !slices.Equal(told, want) {
		t.Errorf("the steps told are %v, want %v", told, want)
	}
}
