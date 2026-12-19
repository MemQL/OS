package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestApplicationReviewScope(t *testing.T) {
	const account = "v1:accounts:account:self"
	const stamp = "2026-12-19T01:23:00Z"
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": account, "binding": map[string]any{"storeId": "shop"}, "createdAt": stamp}
	app := map[string]any{"id": "v1:wholesale:application:lead", "accountId": account, "siteId": "web", "storeId": "shop", "createdAt": stamp, "submittedAt": stamp, "companyName": "Test store", "applicantEmail": "reader@example.test", "sealedDetails": "excluded", "sealedFingerprints": "excluded", "details": map[string]any{"ignored": "excluded"}}
	r := inventoryReader{wholesale: true, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "wholesaleSettingsById":
			return []map[string]any{{"accountId": account, "siteId": "web", "storeId": "shop", "createdAt": stamp}}, nil
		case "applicationById", "applicationsForStore":
			return []map[string]any{app}, nil
		case "applicationDecisionById":
			return nil, nil
		}
		return nil, inventoryDenied
	}}
	args := map[string]any{"section": "applications", "siteId": "web"}
	ctx := context.Background()
	v, err := r.section(ctx, account, args)
	if err != nil || len(v.Records) != 1 || v.Records[0].ID != "lead" || strings.Contains(v.Records[0].Note, "@") {
		t.Fatal("application queue unavailable or overexposed")
	}
	args["selection"] = "lead"
	v, err = r.section(ctx, account, args)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	if !strings.Contains(string(data), "Test store") || strings.Contains(string(data), "excluded") || len(v.Records) != 0 {
		t.Fatal("unsafe detail")
	}
	for key, val := range map[string]string{"storeId": "other", "siteId": "other", "accountId": "other", "id": "v1:wholesale:application:other"} {
		saved := app[key]
		app[key] = val
		if _, err = r.section(ctx, account, args); err == nil {
			t.Fatal("accepted foreign", key)
		}
		app[key] = saved
	}
	r.wholesale = false
	if _, err = r.section(ctx, account, args); err == nil {
		t.Fatal("lost grant")
	}
}

func TestBuildEventsRedactByConstruction(t *testing.T) {
	v := &operationPage{}
	v.buildEvents("npm warn deprecated do-not-show\nprivate-value\nerror TS2339: private-value\nnpm error code ERESOLVE\n✓ built in 2.8s")
	b, _ := json.Marshal(v.Facts)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "do-not-show") || !strings.Contains(string(b), "TypeScript") || !strings.Contains(string(b), "dependency") || !strings.Contains(string(b), "Line 3") {
		t.Fatal("missing safe phase diagnostics")
	}
}
