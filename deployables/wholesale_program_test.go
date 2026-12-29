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
