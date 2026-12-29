package deployables

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/wholesale/decisions"
)

func TestWholesaleProgramReview(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const account = "v1:accounts:account:self"
	const stamp = "2026-12-01T00:00:00Z"
	const owner = "v1:identity:user:owner"
	type row = map[string]any
	site := row{"id": "v1:deployables:site:web", "ownerUserId": owner, "accountId": account, "binding": row{"storeId": "shop"}, "createdAt": stamp, "status": "live"}
	settings := row{"id": "v1:wholesale:wholesaleSettings:shop", "accountId": account, "ownerUserId": owner, "storeId": "shop", "siteId": "web", "createdAt": stamp}
	allowed := true
	reads := 0
	r := inventoryReader{wholesale: true, canCreate: true, can: func(part string) bool { return allowed && part == decisions.Part }, read: func(ctx context.Context, name string, args row) ([]row, error) {
		switch name {
		case "siteById":
			return []row{site}, nil
		case "wholesaleSettingsById":
			return []row{settings}, nil
		case "applicationsForStore":
			return nil, nil
		case "wholesaleProgramEvents":
			reads++
			if !auth.OriginFromContext(ctx).IsInternal() || len(args) != 1 || len(fmt.Sprint(args["streamId"])) != 64 {
				t.Fatal("unscoped stream")
			}
			return nil, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	ac := &auth.AccessContext{UserId: "merchant", Role: "user"}
	ctx := auth.ContextWithAccess(context.Background(), ac)
	section := func() (*operationPage, error) {
		return r.section(ctx, account, row{"siteId": "web", "section": "wholesale"})
	}
	page := func() *operationPage {
		v, err := section()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := page()
	if len(v.Records) != 4 || !strings.Contains(fmt.Sprint(v.Facts), "manual") || v.changes["publishTerms"].name != "builtin wholesaleUpdateProgram" || reads != 5 {
		t.Fatal("missing program controls")
	}
	for _, a := range []row{
		{"operation": "publishTerms", "documentKey": "no version"},
		{"operation": "publishMapPolicy", "documentKey": "a\tb", "versionKey": "one"},
		{"operation": "publishPriceSheet", "versionKey": "one", "documentKey": "content", "evidenceKey": "other"},
		{"operation": "enableFollowUp", "entry": "forged"},
		{"operation": "enableFollowUp", "evidenceKey": "forged"},
	} {
		a["revision"] = v.Revision
		if _, err := v.apply(ctx, a, nil); err == nil {
			t.Fatal("invalid input", a["operation"])
		}
	}
	ac.UserId = "other"
	if page().Revision == v.Revision {
		t.Fatal("review survives actor change")
	}
	reads = 0
	allowed = false
	if len(page().Records) != 0 || reads != 0 {
		t.Fatal("no grant")
	}
	allowed = true
	for _, role := range []auth.Role{auth.RoleDeveloper, auth.RoleAdmin} {
		ac.Role = role
		if len(page().Records) != 0 || reads != 0 {
			t.Fatal("operator", role)
		}
	}
	ac.Role = auth.RoleOwner
	if len(page().Records) != 4 || reads != 5 {
		t.Fatal("whoever owns the instance", reads)
	}
	reads = 0
	ac.Role = "user"
	settings["ownerUserId"] = "v1:identity:user:other"
	if _, err := section(); err == nil || reads != 0 {
		t.Fatal("owner mismatch")
	}
}

// Whoever is not shown a store's merchant records is told that they are left
// out, so a copy of what they read is not taken for the whole.
func TestAnOperatorIsToldWhatTheyAreNotShown(t *testing.T) {
	discoverytest.BothWays(t, testAnOperatorIsToldWhatTheyAreNotShown)
}

func testAnOperatorIsToldWhatTheyAreNotShown(t *testing.T) {
	const account, stamp, owner = "v1:accounts:account:self", "2026-12-01T00:00:00Z", "v1:identity:user:owner"
	type row = map[string]any
	site := row{"id": "v1:deployables:site:web", "ownerUserId": owner, "accountId": account, "binding": row{"storeId": "shop"}, "createdAt": stamp, "status": "live"}
	settings := row{"id": "v1:wholesale:wholesaleSettings:shop", "accountId": account, "ownerUserId": owner, "storeId": "shop", "siteId": "web", "createdAt": stamp}
	app := row{"id": "v1:wholesale:application:app-1", "accountId": account, "ownerUserId": owner, "storeId": "shop", "siteId": "web", "createdAt": stamp}
	// Where places decide it is somebody who may see wholesale, and not decide.
	may := func(part string) bool { return !auth.PlacesDecide() || part != decisions.Part }
	r := inventoryReader{wholesale: true, canCreate: true, can: may, read: func(_ context.Context, name string, _ row) ([]row, error) {
		switch name {
		case "siteById":
			return []row{site}, nil
		case "wholesaleSettingsById":
			return []row{settings}, nil
		case "applicationById":
			return []row{app}, nil
		}
		return nil, nil
	}}
	operator := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "someone", Role: auth.RoleAdmin})
	for _, args := range []row{{"siteId": "web", "section": "wholesale"}, {"siteId": "web", "section": "applications", "selection": "app-1"}} {
		v, err := r.section(operator, account, args)
		if err != nil {
			t.Fatal(err)
		}
		if shown := fmt.Sprint(v.Facts); !strings.Contains(shown, NotShownLabel) {
			t.Errorf("%v shows only %s", args["section"], shown)
		}
	}
}

// An application's page holds only the latest checks of access, and says so.
func TestAPageWithOlderChecksLeftOutSaysSo(t *testing.T) {
	const account, stamp, owner = "v1:accounts:account:self", "2026-12-01T00:00:00Z", "v1:identity:user:owner"
	type row = map[string]any
	site := row{"id": "v1:deployables:site:web", "ownerUserId": owner, "accountId": account, "binding": row{"storeId": "shop"}, "createdAt": stamp, "status": "live"}
	settings := row{"id": "v1:wholesale:wholesaleSettings:shop", "accountId": account, "ownerUserId": owner, "storeId": "shop", "siteId": "web", "createdAt": stamp}
	app := row{"id": "v1:wholesale:application:app-1", "accountId": account, "ownerUserId": owner, "storeId": "shop", "siteId": "web", "createdAt": stamp}
	log := []string{"approve"}
	for range 5 {
		log = append(log, "grantFailed", "grantRetry")
	}
	r := inventoryReader{wholesale: true, read: func(_ context.Context, name string, args row) ([]row, error) {
		switch name {
		case "siteById":
			return []row{site}, nil
		case "wholesaleSettingsById":
			return []row{settings}, nil
		case "applicationById":
			return []row{app}, nil
		case "applicationDecisionById":
			for i, event := range log {
				if key := decisions.Key("app-1", i); key == args["decisionId"] {
					return []row{{"id": decisions.Concept + ":" + key, "applicationId": "app-1", "siteId": "web", "storeId": "shop", "accountId": account, "transition": event, "decidedAt": stamp}}, nil
				}
			}
		}
		return nil, nil
	}}
	v, err := r.section(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "someone", Role: auth.RoleOwner}), account, row{"siteId": "web", "section": "applications", "selection": "app-1"})
	if err != nil {
		t.Fatal(err)
	}
	if shown := fmt.Sprint(v.Facts); !strings.Contains(shown, "Earlier checks not shown") {
		t.Errorf("checks were left out unsaid: %s", shown)
	}
}
