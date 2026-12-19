package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReadOnlyInventory(t *testing.T) {
	ctx := context.Background()
	const account = "v1:accounts:account:self"
	rows := []map[string]any{}
	for i := 0; i < 51; i++ {
		rows = append(rows, map[string]any{"accountId": account, "id": fmt.Sprintf("v1:deployables:site:s%d", i), "hostname": fmt.Sprintf("site%02d.example.test", i), "settings": "private", "status": "live"})
	}
	p := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "sitesInAccount":
			return rows, nil
		case "siteById":
			return rows[:1], nil
		case "customDomainsForSite":
			return []map[string]any{{"accountId": "self", "siteId": args["siteId"], "hostname": "shop.example.test", "status": "live"}, {"accountId": "other", "siteId": args["siteId"], "hostname": "other.example.test", "status": "live"}}, nil
		}
		t.Fatalf("unexpected read %s", name)
		return nil, nil
	}}
	page, err := p.list(ctx, account, "")
	if err != nil || len(page.Records) != 50 || page.Next != "site49.example.test" {
		t.Fatalf("inventory %v %v", page, err)
	}
	data, _ := json.Marshal(page)
	if strings.Contains(string(data), "private") {
		t.Fatal("settings in result")
	}
	rows[0]["bundleRef"] = "blob://sites/s0/release/"
	details, err := p.one(ctx, account, "s0", "")
	if err != nil || details["production"] != "release" || details["domains"] != "shop.example.test" {
		t.Fatalf("%v %v", details, err)
	}
	if _, err := p.one(ctx, account, "s1", ""); err == nil {
		t.Fatal("wrong record")
	}
	rows[0]["accountId"] = "v1:accounts:account:other"
	if _, err := p.list(ctx, account, ""); err == nil {
		t.Fatal("other account")
	}
	if _, err := p.one(ctx, account, "s0", "requests"); err == nil {
		t.Fatal("other account statistics")
	}
}

func TestStoreViewRequiresSameAccountAndNoSecretReferences(t *testing.T) {
	const account = "v1:accounts:account:self"
	owner := "self"
	r := inventoryReader{can: func(s string) bool { return s == partPrefix+"store" }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		if name == "siteById" {
			return []map[string]any{{"id": "v1:deployables:site:web", "accountId": account, "binding": map[string]any{"storeId": "store"}}}, nil
		}
		return []map[string]any{{"id": "v1:deployables:store:store", "accountId": owner, "domain": "store.example", "storefrontTokenRef": "excluded"}}, nil
	}}
	args := map[string]any{"section": "stores", "siteId": "web"}
	v, err := r.section(context.Background(), account, args)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	if strings.Contains(string(data), "excluded") || !strings.Contains(string(data), "store.example") {
		t.Fatal("wrong projection")
	}
	owner = "other"
	if _, err := r.section(context.Background(), account, args); err == nil {
		t.Fatal("other account")
	}
}
