package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/wholesale/decisions"
)

func TestAccessReview(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const account = "v1:accounts:account:self"
	const when = "2026-12-01T00:00:00Z"
	site := map[string]any{"id": "v1:deployables:site:web", "ownerUserId": "v1:identity:user:owner", "accountId": account, "binding": map[string]any{"storeId": "shop"}, "createdAt": when, "status": "live"}
	app := func(id string) map[string]any {
		return map[string]any{"id": "v1:wholesale:application:" + id, "ownerUserId": "v1:identity:user:owner", "accountId": account, "siteId": "web", "storeId": "shop", "createdAt": when, "companyName": "Shop " + id, "applicantEmail": "not-in-list@example.test", "sealedFingerprints": "excluded"}
	}
	events := map[string][]string{"waiting": {"approve"}, "failed": {"approve", "grantFailed"}, "removed": {"approve", "revoke", "removalVerified"}, "new": nil}
	wrongStore := false
	rows := func() map[string]map[string]any {
		m := map[string]map[string]any{}
		for id, history := range events {
			for pos, e := range history {
				key := decisions.Key(id, pos)
				m[key] = map[string]any{"id": decisions.Concept + ":" + key, "accountId": account, "siteId": "web", "storeId": "shop", "applicationId": id, "transition": e, "decidedAt": when, "decidedBy": "excluded"}
				if wrongStore {
					m[key]["storeId"] = "other"
				}
			}
		}
		return m
	}
	allowed := true
	r := inventoryReader{wholesale: true, canCreate: true, can: func(resource string) bool { return allowed && resource == decisions.Part },
		applications: func(_ context.Context, acc, id, store, after string) ([]map[string]any, string, error) {
			if site["status"] == "archived" || acc != account || id != "web" || store != "shop" {
				t.Fatal("unscoped queue")
			}
			if after == "failed" {
				return []map[string]any{app("removed"), app("new")}, "", nil
			}
			return []map[string]any{app("waiting"), app("failed")}, "failed", nil
		},
		read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
			switch name {
			case "siteById":
				return []map[string]any{site}, nil
			case "wholesaleSettingsById":
				settings := app("program")
				settings["id"] = "v1:wholesale:wholesaleSettings:shop"
				return []map[string]any{settings}, nil
			case "wholesaleProgramEvents":
				return nil, nil
			case "applicationById":
				return []map[string]any{app(args["applicationId"].(string))}, nil
			case "applicationDecisionById":
				if row, ok := rows()[args["decisionId"].(string)]; ok {
					return []map[string]any{row}, nil
				}
				return nil, nil
			case "applicationDecisionsByIds":
				out := []map[string]any{}
				for _, id := range args["decisionIds"].([]string) {
					if row, ok := rows()[strings.TrimPrefix(id, decisions.Concept+":")]; ok {
						out = append(out, row)
					}
				}
				return out, nil
			}
			t.Fatalf("unexpected read %s", name)
			return nil, nil
		}}
	ac := &auth.AccessContext{UserId: "reader", Role: "user"}
	ctx := auth.ContextWithAccess(context.Background(), ac)
	read := func(section, id, after string) (*operationPage, error) {
		return r.section(ctx, account, map[string]any{"siteId": "web", "section": section, "selection": id, "after": after})
	}
	page := func(section, id string) *operationPage {
		v, err := read(section, id, "")
		if err != nil {
			t.Fatalf("%s: %v", section, err)
		}
		return v
	}
	for section, id := range map[string]string{"accessPending": "waiting", "accessFailed": "failed"} {
		v := page(section, "")
		data, _ := json.Marshal(v)
		if len(v.Records) != 1 || v.Records[0].ID != id || v.Next != "failed" || strings.Contains(string(data), "@") || strings.Contains(string(data), "excluded") {
			t.Fatal("incorrect queue", string(data))
		}
		tail, err := read(section, "", "failed")
		if err != nil || len(tail.Records) != 0 || tail.Next != "" || len(tail.Facts) == 0 {
			t.Fatal("wrong continuation")
		}
	}
	if _, err := read("accessFailed", "waiting", ""); err == nil {
		t.Fatal("forged filter")
	}
	v := page("accessPending", "waiting")
	if v.changes["prepareGrant"].name != programBuiltin || v.changes["prepareApprovalNotice"].name != "" || !strings.Contains(fmt.Sprint(v.Facts), "held") {
		t.Fatal("pending work must not trigger a notice")
	}
	if _, err := v.apply(ctx, map[string]any{"operation": "prepareGrant", "revision": v.Revision, "evidenceKey": "forged"}, nil); err == nil {
		t.Fatal("forged preparation")
	}
	if page("accessFailed", "failed").changes["prepareGrant"].name != "" {
		t.Fatal("failed access needs a separate retry")
	}
	rec := v.changes["grantVerified"]
	if rec.name != "builtin wholesaleRecordDecision" || rec.fields["expectedPosition"] != "waiting-2" || !strings.Contains(fmt.Sprint(v.Facts), "Buyer access") || !strings.Contains(fmt.Sprint(v.Records), "No store access or email changes.") {
		t.Fatal("missing confirmation", v.Records)
	}
	events["waiting"] = append(events["waiting"], "grantFailed", "grantRetry")
	after := page("accessPending", "waiting")
	if after.Revision == v.Revision {
		t.Fatal("stale replay after retry")
	}
	if _, err := after.apply(ctx, map[string]any{"operation": "grantVerified", "revision": v.Revision}, nil); err == nil {
		t.Fatal("stale verification")
	}
	if _, err := after.apply(ctx, map[string]any{"operation": "grantVerified", "entry": "forged", "revision": after.Revision}, nil); err == nil {
		t.Fatal("arbitrary input")
	}
	ac.Role = auth.RoleOwner
	if len(page("accessPending", "").Records) == 0 || page("accessPending", "waiting").changes["grantVerified"].name == "" {
		t.Fatal("whoever owns the instance decides nothing")
	}
	ac.Role = "user"
	for _, deny := range []func(){func() { allowed = false }, func() { r.canCreate = false }, func() { ac.Role = auth.RoleDeveloper }, func() { ac.Role = auth.RoleAdmin }, func() { site["status"] = "archived" }} {
		deny()
		if _, err := read("accessPending", "", ""); err == nil {
			t.Fatal("ungranted queue")
		}
		if len(page("applications", "waiting").Records) != 0 {
			t.Fatal("ungranted actions")
		}
		allowed = true
		r.canCreate = true
		ac.Role = "user"
		site["status"] = "live"
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if v := page("accessPending", "waiting"); len(v.Records) != 0 || len(v.changes) != 0 || !strings.Contains(fmt.Sprint(v.Facts), "Buyer access") {
		t.Fatal("disabled writes must preserve readback")
	}
	wrongStore = true
	if _, err := read("accessPending", "", ""); err == nil {
		t.Fatal("cross-store queue")
	}
	if _, err := read("applications", "waiting", ""); err == nil {
		t.Fatal("cross-store history")
	}
}
