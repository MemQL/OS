package deployables

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/app"
)

// A custom domain's host resolves to its site only while the binding is live.
func TestAliasSiteServesOnlyALiveBinding(t *testing.T) {
	const (
		domainID = CustomDomainConcept + ":d1"
		siteID   = "v1:deployables:site:s1"
	)
	holders := map[string]string{"www.example.com": domainID, "sample.example.test": siteID}
	rows := map[string]app.Row{
		domainID: {ID: domainID, Fields: map[string]any{"hostname": "www.example.com", "siteId": "s1", "status": "live"}},
		siteID:   {ID: siteID, Fields: map[string]any{"hostname": "sample.example.test", "status": "live"}},
	}
	holder := func(_ context.Context, host string) (string, bool, error) {
		id, ok := holders[host]
		return id, ok, nil
	}
	get := func(_ context.Context, concept, id string) (app.Row, bool, error) {
		row, ok := rows[id]
		if ok && len(id) <= len(concept) {
			t.Fatalf("read %s under %s", id, concept)
		}
		return row, ok, nil
	}
	resolve := func(host string) (app.Row, bool) {
		t.Helper()
		row, ok, err := aliasSite(context.Background(), holder, get, host)
		if err != nil {
			t.Fatal(err)
		}
		return row, ok
	}
	if row, ok := resolve("www.example.com"); !ok || row.ID != siteID {
		t.Fatalf("a live binding: got %v %v, want its site", row.ID, ok)
	}
	if _, ok := resolve("sample.example.test"); ok {
		t.Fatal("a site's own host is not an alias")
	}
	if _, ok := resolve("other.example.com"); ok {
		t.Fatal("a host nothing holds is not an alias")
	}
	for _, status := range []string{"pending_dns", "verifying", "issuing", "removing", "removed"} {
		rows[domainID].Fields["status"] = status
		if _, ok := resolve("www.example.com"); ok {
			t.Errorf("a %s binding answered", status)
		}
	}
	rows[domainID].Fields["status"] = "live"
	rows[domainID].Fields["deleted"] = true
	if _, ok := resolve("www.example.com"); ok {
		t.Error("a deleted binding answered")
	}
	delete(rows[domainID].Fields, "deleted")
	rows[domainID].Fields["hostname"] = "shop.example.com"
	if _, ok := resolve("www.example.com"); ok {
		t.Error("a binding for another host answered")
	}
	rows[domainID].Fields["hostname"] = "www.example.com"
	delete(rows, siteID)
	if _, ok := resolve("www.example.com"); ok {
		t.Error("a binding whose site is gone answered")
	}
}

func TestAliasSiteReportsARegisterFailure(t *testing.T) {
	holder := func(context.Context, string) (string, bool, error) { return "", false, errors.New("down") }
	get := func(context.Context, string, string) (app.Row, bool, error) { return app.Row{}, false, nil }
	if _, _, err := aliasSite(context.Background(), holder, get, "www.example.com"); err == nil {
		t.Fatal("a register failure was not reported")
	}
}
