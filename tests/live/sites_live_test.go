//go:build live

package live

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Through the production SDK and the sites node, prove that a staged version
// never displaces the serving one and that a stale promotion changes nothing.
func verifyLiveSiteVersions(t *testing.T, ctx context.Context, p *livePerson, id string) {
	t.Helper()
	host := id + ".example.test"
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	put := func(text string) string {
		t.Helper()
		ref, err := sites.UploadBundle(ctx, files, id, map[string][]byte{"index.html": []byte(text)})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	mut := func(name string, args map[string]any) {
		t.Helper()
		p.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	get := func(host string, status int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+os.Getenv("LIVE_SITES_HTTP")+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || status == 200 && string(body) != want {
			t.Fatalf("hostname %s: HTTP %d body %q error %v", host, res.StatusCode, body, err)
		}
	}
	a := put("version A")
	mut("createSite", map[string]any{"siteId": id, "hostname": host, "accountId": "self", "kind": "static", "bundleRef": a, "status": "live"})
	get(host, 200, "version A")
	for _, name := range []string{"deployableInventory", "deployableDetails", "deployableHealth"} {
		args := map[string]any{"accountId": "self"}
		if name != "deployableInventory" {
			args["siteId"] = id
		}
		if name == "deployableHealth" {
			args["metric"] = "requests"
		}
		rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s: expected one result", name)
		}
		if name == "deployableInventory" {
			if rows[0]["records"] == nil {
				t.Fatal("missing inventory")
			}
		} else if rows[0]["hostname"] != host || rows[0]["id"] != id || rows[0]["settings"] != nil {
			t.Fatalf("unexpected %s projection", name)
		}
		args["accountId"] = "other"
		if _, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args)); err == nil {
			t.Fatalf("%s leaked another account", name)
		}
	}
	_, err = p.queries.ExecuteNamed(ctx, "createSite", call(t, "mutation createSite", map[string]any{
		"siteId": id + "-other", "hostname": host, "accountId": "self", "kind": "static", "bundleRef": "",
	}))
	requireLiveValidationError(t, err)
	get(host, 200, "version A")
	get("unknown.example.test", 404, "")
	// A site created by the earlier release predates the hostname register.
	// Model that starting state, then make an ordinary write through the SDK.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	result, err := db.ExecContext(ctx, "DELETE FROM instance_hostnames WHERE hostname = $1 AND holder = $2", host, sites.SiteConcept+":"+id)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("expected one existing hostname claim, got %d: %v", count, err)
	}
	get(host, 404, "")
	mut("updateSiteStatus", map[string]any{"siteId": id, "status": "live"})
	get(host, 200, "version A")
	b := put("version B")
	mut("setSiteCandidate", map[string]any{"siteId": id, "candidateRef": b})
	get(host, 200, "version A")
	name := "promoteSiteCandidate"
	_, err = p.queries.ExecuteNamed(ctx, name, call(t, "mutation "+name, map[string]any{"siteId": id, "candidateRef": a}))
	requireLiveValidationError(t, err)
	get(host, 200, "version A")
	mut(name, map[string]any{"siteId": id, "candidateRef": b})
	get(host, 200, "version B")
}

func verifyStorefrontSite(t *testing.T, ctx context.Context, owner *livePerson, id string) {
	t.Helper()
	host := id + ".example.test"
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := sites.UploadBundle(ctx, files, id, map[string][]byte{"index.html": []byte("storefront fixture")})
	if err != nil {
		t.Fatal(err)
	}
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", map[string]any{
		"siteId": id, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": ref, "status": "live",
	}))
	verifyLiveStorefront(t, ctx, owner, os.Getenv("LIVE_SITES_HTTP"), id, host)
}

func requireLiveValidationError(t *testing.T, err error) {
	t.Helper()
	var reply *client.QueryError
	if !errors.As(err, &reply) || reply.Code != "InvalidArgument" || !engineReference.MatchString(reply.Reference) {
		t.Fatalf("expected a validation refusal with a public reference, got %v", err)
	}
}
