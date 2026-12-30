//go:build live

package live

// owners_file_live_test.go -- the Owner downloads the records of an app that the instance does not
// have any more, from a running API node. Nobody else gets them, and it takes a passkey touched
// just now.

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/OS/discovery/ownersfile"
	"github.com/MemQL/OS/internal/exporting"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestTheOwnersFileLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "the records of an app as a file")
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test"} {
		t.Setenv(name, value)
	}
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_WORKSTATION_IMAGE", "")
	aMasterKey(t)
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = db.Close() })
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, page, api := startSourceTestNode(t, ctx, "bff")
	day := licensedDays(t)
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": "plain", "hostname": "plain.example.test", "accountId": "self", "kind": "static", "bundleRef": "blob://sites/plain/v1", "status": "draft"}))
	owner.mustRows(t, ctx, "createStore", call(t, "mutation createStore", fm{"storeId": "alpha", "domain": "sample.myshopify.com"}))
	const own = "test-only-source-token"
	owner.mustRows(t, ctx, "sourceCredentialCreate", call(t, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": own, "label": "The Owner's own"}))
	member := enrolAs(t, ctx, signIn, owner, "member-one", "user")
	member.signIn(t, ctx, signIn, "live")

	asks := func(p *livePerson, bundle string) (int, []byte) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+page+ownersfile.Path+bundle, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p != nil {
			request.Header.Set("Authorization", "Bearer "+p.token)
		}
		return send(t, liveOrigin, request)
	}
	refuses := func(what string, p *livePerson, bundle string, status int, code string) {
		t.Helper()
		if got, body := asks(p, bundle); got != status || !strings.Contains(string(body), code) {
			t.Errorf("%s: %d %.200s, want %d %s", what, got, body, status, code)
		}
	}
	downloads := func() (n int) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE concept = 'v1:identity:auditEvent' AND payload->>'action' = $1`, ownersfile.LoggedAs).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	day("2030-02-10") // the core alone
	owner.signIn(t, ctx, signIn, "live")
	refuses("nobody", nil, "deployables", http.StatusUnauthorized, "unauthenticated")
	refuses("a member", member, "deployables", http.StatusForbidden, "capability_not_held")
	refuses("a core app", owner, "people", http.StatusNotFound, "not_found")
	if n := downloads(); n != 0 {
		t.Errorf("%d downloads are in the log before the first", n)
	}
	status, body := asks(owner, "deployables")
	if status != http.StatusOK {
		t.Fatalf("the Owner: %d %.300s", status, body)
	}
	if n := downloads(); n != 1 {
		t.Errorf("the log has %d downloads", n)
	}
	var whole int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE concept = 'v1:identity:auditEvent' AND payload->>'action' = $1`, ownersfile.Whole).Scan(&whole); err != nil || whole != 1 {
		t.Errorf("the log says of %d downloads that they were whole, %v", whole, err)
	}
	file, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	for _, one := range file.File {
		in, err := one.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		texts[one.Name] = string(text)
		if strings.Contains(string(text), own) || strings.Contains(string(text), "The Owner's own") {
			t.Errorf("%s has what is the Owner's own", one.Name)
		}
	}
	for name, has := range map[string]string{"deployables/site.json": "plain.example.test", "deployables/store.json": "sample.myshopify.com"} {
		var records []map[string]any
		if err := json.Unmarshal([]byte(texts[name]), &records); err != nil || len(records) != 1 || !strings.Contains(texts[name], has) {
			t.Errorf("%s: %v, %s", name, err, texts[name])
		}
	}
	var contents struct{ NotHere []string }
	if err := json.Unmarshal([]byte(texts["contents.json"]), &contents); err != nil || !slices.Contains(contents.NotHere, exporting.NothingPersonal) || !slices.Contains(contents.NotHere, exporting.NoUploads) {
		t.Errorf("the contents: %v, %s", err, texts["contents.json"])
	}

	// An hour after the touch the session is still good, and not for this.
	if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = jsonb_set(payload, '{firstAuthenticatedAt}', to_jsonb($1::text)) WHERE concept = 'v1:identity:authSession'`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	refuses("a touch of an hour ago", owner, "deployables", http.StatusForbidden, identity.FreshSignInRequiredCode)
	if n := downloads(); n != 1 {
		t.Errorf("whoever was refused is in the log as a download: %d", n)
	}

	// The Owner can keep the organization's workstation profiles. No machine,
	// recovery evidence, download, or shared counter belongs to that account file.
	if _, err := db.ExecContext(ctx, `
        INSERT INTO fleet_account(account) VALUES ('self'),('elsewhere') ON CONFLICT DO NOTHING;
        INSERT INTO fleet_ws_profile(account,id,revision,payload) VALUES
          ('self','studio',1,'{"id":"studio","name":"Studio","network":{"mode":"ethernet"}}'),
          ('elsewhere','field',2,'{"id":"field","name":"Another office"}');`); err != nil {
		t.Fatal(err)
	}
	owner.signIn(t, ctx, signIn, "live")
	status, body = asks(owner, auth.Bundles()["fleet"])
	if status != http.StatusOK {
		t.Fatalf("Fleet export returned %d", status)
	}
	file, err = zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var profiles []struct {
		Account, ID string
		Payload     struct{ Name string }
	}
	for _, one := range file.File {
		switch one.Name {
		case "fleet/fleet_workstation.json", "fleet/fleet_ws_download.json", "fleet/fleet_ws_rebuild.json", "fleet/fleet_ws_counter.json":
			t.Errorf("unexpected entry %s", one.Name)
		case "fleet/fleet_ws_profile.json":
			in, err := one.Open()
			if err != nil {
				t.Fatal(err)
			}
			err = json.NewDecoder(in).Decode(&profiles)
			in.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(profiles) != 1 || profiles[0].Account != "self" || profiles[0].ID != "studio" || profiles[0].Payload.Name != "Studio" {
		t.Error("expected only the organization's own structured workstation profile")
	}
}
