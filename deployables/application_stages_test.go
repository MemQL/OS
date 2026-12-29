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

func TestApplicationStages(t *testing.T) {
	discoverytest.BothWays(t, testApplicationStages)
}

func testApplicationStages(t *testing.T) {
	const account = "v1:accounts:account:self"
	const when = "2026-12-01T00:00:00Z"
	const owner = "v1:identity:user:owner"
	site := map[string]any{"ownerUserId": owner, "id": "v1:deployables:site:web", "accountId": account, "binding": map[string]any{"storeId": "shop"}, "createdAt": when, "status": "live"}
	app := func(id string) map[string]any {
		return map[string]any{"ownerUserId": owner, "id": "v1:wholesale:application:" + id, "accountId": account, "storeId": "shop", "siteId": "web", "companyName": "Store " + id, "submittedAt": when, "applicantEmail": "hidden@example.test", "details": "excluded"}
	}
	var rows []map[string]any
	for i := 54; i > 0; i-- {
		rows = append(rows, app(fmt.Sprintf("a%02d", i)))
	}
	history := map[string][]string{"a54": {"approve", "grantFailed"}, "a53": {"approve", "revoke"}, "a52": {"reject"}, "a51": {"approve", "grantVerified"}}
	events := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for id, es := range history {
			for i, e := range es {
				key := decisions.Concept + ":" + decisions.Key(id, i)
				out[key] = map[string]any{"id": key, "applicationId": id, "accountId": account, "siteId": "web", "storeId": "shop", "transition": e, "decidedAt": when, "decidedBy": "excluded"}
			}
		}
		return out
	}
	authorized := true
	r := inventoryReader{wholesale: true, canCreate: true, can: func(part string) bool { return part == decisions.Part && authorized }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "wholesaleSettingsById":
			program := app("program")
			program["id"] = "v1:wholesale:wholesaleSettings:shop"
			return []map[string]any{program}, nil
		case "wholesaleProgramEvidence":
			if len(args["streamIds"].([]string)) > 100 {
				t.Fatal("unbounded evidence")
			}
			return nil, nil
		case "wholesaleProgramEvents":
			return nil, nil
		case "applicationsForStore":
			return rows[:1], nil
		case "applicationsForStages", "applicationsForWork":
			if !authorized || args["accountId"] != account || args["storeId"] != "shop" || args["siteId"] != "web" {
				t.Fatal("scope")
			}
			return rows, nil
		case "applicationDecisionsByIds":
			keys := args["decisionIds"].([]string)
			if len(keys) > 50 {
				t.Fatal("unbounded decision read")
			}
			choices := events()
			var log []map[string]any
			for _, key := range keys {
				if e := choices[key]; e != nil {
					log = append(log, e)
				}
			}
			return log, nil
		}
		t.Fatalf("unexpected read %s", name)
		return nil, nil
	}}
	ac := &auth.AccessContext{UserId: "merchant", Role: "user"}
	ctx := auth.ContextWithAccess(context.Background(), ac)
	page := func(stage, after string) (*operationPage, error) {
		args := map[string]any{"siteId": "web", "section": "applications", "after": after}
		if stage == "work" {
			args["section"] = "wholesaleWork"
		} else if stage != "" {
			args["stage"] = stage
		}
		return r.section(ctx, account, args)
	}
	get := func(stage, after string) *operationPage {
		v, err := page(stage, after)
		if err != nil {
			t.Fatalf("read %s: %v", stage, err)
		}
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "excluded") || strings.Contains(string(b), "@") {
			t.Fatal("sensitive projection")
		}
		return v
	}
	work := get("work", "")
	if len(work.Records) != 25 || work.Records[0].ID != "a53" || work.Records[1].ID != "a54" || work.Records[2].ID != "a01" || work.Next == "" {
		t.Fatal("missing removal, failure or decision priority")
	}
	if next := get("work", work.Next); len(next.Records) != 25 || next.Records[0].ID != "a24" || len(get("work", next.Next).Records) != 2 {
		t.Fatal("lost or duplicate tasks")
	}
	history["a23"] = []string{"approve"}
	if _, err := page("work", work.Next); err == nil {
		t.Fatal("changed task accepted as cursor")
	}
	delete(history, "a23")
	rows[0]["ownerUserId"] = "v1:identity:user:other"
	if _, err := page("work", ""); err == nil {
		t.Fatal("mismatched owner")
	}
	rows[0]["ownerUserId"] = owner
	first := get("ready", "")
	if len(first.Records) != 25 || first.Records[0].ID != "a01" || first.Next == "" || !strings.Contains(fmt.Sprint(first.Facts), "50 ready") || !strings.Contains(fmt.Sprint(first.Facts), "2 approved") {
		t.Fatal("missing filtered totals or oldest-first page")
	}
	second := get("ready", first.Next)
	if len(second.Records) != 25 || second.Records[0].ID != "a26" || second.Next != "" {
		t.Fatal("missing second page")
	}
	approved := get("approved", "")
	if len(approved.Records) != 2 || approved.Records[0].ID != "a54" || !strings.Contains(approved.Records[0].Note, "failed") || !strings.Contains(approved.Records[1].Note, "verified") {
		t.Fatal("approval and actual access must stay distinct")
	}
	for stage, key := range map[string]string{"rejected": "a52", "revoked": "a53"} {
		if list := get(stage, ""); len(list.Records) != 1 || list.Records[0].ID != key {
			t.Fatal(stage)
		}
	}
	for _, pair := range [][2]string{{"work", first.Next}, {"ready", work.Next}, {"approved", first.Next}, {"ready", "a25"}, {"ready", first.Next + "x"}, {"unknown", ""}} {
		if _, err := page(pair[0], pair[1]); err == nil {
			t.Fatal("invalid stage or cursor")
		}
	}
	for _, other := range []map[string]any{{"section": "applications", "selection": "a01"}, {"section": "accessFailed"}, {"section": "history"}} {
		other["siteId"], other["stage"] = "web", "ready"
		if _, err := r.section(ctx, account, other); err == nil {
			t.Fatal("stage allowed outside list")
		}
	}
	ac.Role = auth.RoleOwner
	if len(get("approved", "").Records) != 2 {
		t.Fatal("whoever owns the instance reads less")
	}
	ac.Role = "user"
	denies := []func(){func() { authorized = false }, func() { site["status"] = "archived" }}
	if !auth.PlacesDecide() { // where the permission is all it takes, whoever they are
		denies = append(denies, func() { r.canCreate = false }, func() { ac.Role = auth.RoleDeveloper }, func() { ac.Role = auth.RoleAdmin })
	}
	for _, deny := range denies {
		deny()
		if _, err := page("work", ""); err == nil {
			t.Fatal("ungranted work queue")
		}
		if _, err := page("approved", ""); err == nil {
			t.Fatal("ungranted merchant filter")
		}
		if v := get("", ""); len(v.Records) != 1 || v.Records[0].ID != "a54" {
			t.Fatal("ordinary list changed")
		}
		authorized = true
		r.canCreate = true
		ac.Role = "user"
		site["status"] = "live"
	}
	history["a25"] = []string{"reject"}
	if _, err := page("ready", first.Next); err == nil {
		t.Fatal("stale anchor")
	}
	for _, key := range []string{"siteId", "storeId", "accountId", "id"} {
		old := rows[2][key]
		rows[2][key] = "other"
		if _, err := page("ready", ""); err == nil {
			t.Fatal("scope drift", key)
		}
		rows[2][key] = old
	}
	rows = rows[:0]
	for i := 1001; i > 0; i-- {
		rows = append(rows, app(fmt.Sprintf("b%04d", i)))
	}
	limited := get("ready", "")
	if len(limited.Records) != 25 || limited.Records[0].ID != "b0002" || !strings.Contains(fmt.Sprint(limited.Facts), "older submissions") {
		t.Fatal("missing coverage limit")
	}
}
