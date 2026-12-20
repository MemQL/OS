//go:build live

package live

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestSiteAccessLive(t *testing.T) {
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dbtest.EmptyDatabase(t, "site access"))))
	defer db.Close()
	schema, err := os.ReadFile("deployables/siteaccess/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	p := &siteaccess.Policy{Binding: siteaccess.Binding{Site: "sample"}, Scope: "sample", Gates: []string{"reports"}}
	store := siteaccess.Store{DB: db, Policy: p}
	check := func(context.Context) error { return nil }
	ctx := t.Context()
	raw := strings.Repeat("b", 64)
	issue := siteaccess.Change{Action: "issueAccess", Gate: "reports", Minutes: 3000, Label: "Test", Digest: siteaccess.Digest(raw)}
	if err := store.Edit(ctx, "author", 0, issue, func(context.Context) error { return context.Canceled }); err == nil {
		t.Fatal("lost grant")
	}
	if err := store.Edit(ctx, "author", 0, issue, check); err != nil {
		t.Fatal(err)
	}
	if err := store.Edit(ctx, "author", 0, issue, check); err == nil {
		t.Fatal("replayed")
	}
	h := siteaccess.Handler{Store: store, Host: "example.test", Limits: shopper.NewLimits(100, 100)}
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+h.Host+"/_memql/access"+path, strings.NewReader(body))
		req.Header.Set("Origin", "https://"+h.Host)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != want || strings.Contains(out.Body.String(), raw) || strings.Contains(out.Body.String(), issue.Digest) || !strings.Contains(out.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s %s: status %d, check privacy", method, path, out.Code)
		}
		return out
	}
	request("POST", "", `{"code":"wrong"}`, nil, 403)
	request("POST", "/guest", "{}", nil, 403)
	out := request("POST", "", `{"code":"`+raw+`"}`, nil, 200)
	cookie := out.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.Domain != "" || cookie.SameSite != http.SameSiteStrictMode || cookie.Expires.After(time.Now().Add(24*time.Hour)) {
		t.Fatal("cookie bounds")
	}
	active := func(want bool) {
		t.Helper()
		if strings.Contains(request("GET", "", "", cookie, 200).Body.String(), `"active":true`) != want {
			t.Fatal("session state")
		}
	}
	active(true)
	h.Host = "alias.test"
	active(false)
	h.Host = "example.test"
	p.Scope = "other"
	active(false)
	p.Scope = "sample"
	p.Gates = nil
	active(false)
	p.Gates = []string{"reports"}
	request("POST", "/call", `{"call":"admin","args":{}}`, cookie, 403)
	state, err := store.List(ctx)
	if err != nil || state.Revision != 1 || len(state.Codes) != 1 || state.Codes[0].Hash != "" || state.Codes[0].LastUsed.IsZero() {
		t.Fatal("listing", err)
	}
	var persisted string
	if err := db.QueryRow("SELECT codes::text || token_digest FROM deployables_site_access JOIN deployables_access_sessions USING(scope)").Scan(&persisted); err != nil || strings.Contains(persisted, raw) || strings.Contains(persisted, cookie.Value) {
		t.Fatal("raw secret persisted or missing state")
	}
	id := state.Codes[0].ID
	raw2 := strings.Repeat("a", 64)
	if err := store.Edit(ctx, "author", 1, siteaccess.Change{Action: "rotateAccess", ID: id, Digest: siteaccess.Digest(raw2)}, check); err != nil {
		t.Fatal(err)
	}
	active(false)
	request("POST", "", `{"code":"`+raw+`"}`, nil, 403)
	cookie = request("POST", "", `{"code":"`+raw2+`"}`, nil, 200).Result().Cookies()[0]
	active(true)
	if err := store.Edit(ctx, "author", 2, siteaccess.Change{Action: "accessExpiry", ID: id, Minutes: 1}, check); err != nil {
		t.Fatal(err)
	}
	active(false)
	cookie = request("POST", "", `{"code":"`+raw2+`"}`, nil, 200).Result().Cookies()[0]
	if cookie.Expires.After(time.Now().Add(time.Minute)) {
		t.Fatal("expiry not bounded")
	}
	if err := store.Edit(ctx, "author", 3, siteaccess.Change{Action: "revokeAccess", ID: id}, check); err != nil {
		t.Fatal(err)
	}
	active(false)
	if err := store.Edit(ctx, "author", 4, siteaccess.Change{Action: "issueGuest", Gate: "reports", Minutes: 1}, check); err != nil {
		t.Fatal(err)
	}
	cookie = request("POST", "/guest", "{}", nil, 200).Result().Cookies()[0]
	active(true)
	request("POST", "/leave", "{}", cookie, 200)
	active(false)
	cookie = request("POST", "/guest", "{}", nil, 200).Result().Cookies()[0]
	active(true)
	guests, err := store.List(ctx)
	if err != nil || len(guests.Codes) != 1 {
		t.Fatal(err)
	}
	if err := store.Edit(ctx, "author", 5, siteaccess.Change{Action: "revokeAccess", ID: guests.Codes[0].ID}, check); err != nil {
		t.Fatal(err)
	}
	request("POST", "/guest", "{}", nil, 403)
	active(false)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM deployables_access_events").Scan(&n); err != nil || n != 6 {
		t.Fatal("audit")
	}
}
