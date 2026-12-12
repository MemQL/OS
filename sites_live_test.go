//go:build live

package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/OS/deployables/sites"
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
	get("unknown.example.test", 404, "")
	b := put("version B")
	mut("setSiteCandidate", map[string]any{"siteId": id, "candidateRef": b})
	get(host, 200, "version A")
	name := "promoteSiteCandidate"
	_, err = p.queries.ExecuteNamed(ctx, name, call(t, "mutation "+name, map[string]any{"siteId": id, "candidateRef": a}))
	if err == nil {
		t.Fatal("stale candidate promoted")
	}
	get(host, 200, "version A")
	mut(name, map[string]any{"siteId": id, "candidateRef": b})
	get(host, 200, "version B")
}
