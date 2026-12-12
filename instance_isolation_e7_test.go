//go:build live && e7

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/sdk/go/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Both clients use the same public commands they use on a single installation.
// The package and page marker are different on each side, so misrouting either
// the API or the site cannot produce a passing read.
func TestTwoInstancesOnSharedPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	var sites [2]installedSite
	var owners [2]*livePerson
	for i, label := range []string{"A", "B"} {
		get := func(key string) string { return requiredTestEnv(t, "I1_"+label+"_"+key) }
		origin := get("IDENTITY_ORIGIN")
		email := "owner-" + strings.ToLower(label) + "@example.test"
		owner := claimOwnerAt(t, ctx, get("IDENTITY_ADDRESS"), origin, email)
		api := get("API_ADDRESS")
		owner.connect(t, ctx, api)
		checkInstanceOwner(t, ctx, owner, email)

		marker := "sample-" + strings.ToLower(label)
		token, err := os.ReadFile(get("SOURCE_TOKEN_FILE"))
		if err != nil {
			t.Fatal(err)
		}
		cmd := testOperator{endpoint: api, bearer: owner.token, sourceToken: string(token)}
		site := cmd.publishSample(t, ctx, marker, get("SITE_DOMAIN"), get("SITES_ADDRESS"), marker)
		sites[i], owners[i] = site, owner
	}
	if sameUser(owners[0].id, owners[1].id) || sites[0].Hostname == sites[1].Hostname {
		t.Fatal("expected a distinct owner and hostname per instance")
	}
	for i, label := range []string{"A", "B"} {
		peer := 1 - i
		api := requiredTestEnv(t, "I1_"+label+"_API_ADDRESS")
		addr := requiredTestEnv(t, "I1_"+label+"_SITES_ADDRESS")
		own, other := sites[i], sites[peer]
		owner := owners[i]
		read := func(s installedSite) []client.Row {
			return owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": s.PackageID}))
		}
		rows := read(own)
		if len(rows) != 1 {
			t.Fatalf("owner %s read %d rows for its own package", label, len(rows))
		}
		// The registration receipt uses a qualified ID. The row projection
		// can return the bare ID even when queried by its qualified form.
		const prefix = "v1:deployables:package:"
		id, _ := rows[0]["id"].(string)
		rowOwner, _ := rows[0]["ownerUserId"].(string)
		if strings.TrimPrefix(id, prefix) != strings.TrimPrefix(own.PackageID, prefix) {
			t.Fatalf("instance %s read package ID %q, expected %q", label, id, own.PackageID)
		}
		if rows[0]["name"] != "sample" || rows[0]["status"] != "active" {
			t.Fatalf("instance %s read package name %v, status %v; expected the active sample manifest", label, rows[0]["name"], rows[0]["status"])
		}
		if !sameUser(rowOwner, owner.id) {
			t.Fatalf("instance %s package belongs to a different owner", label)
		}
		if rows := read(other); len(rows) != 0 {
			t.Fatalf("owner %s can read the other instance's package", label)
		}
		foreign, err := client.Connect(ctx, client.ConnectConfig{Endpoint: api, Token: owners[peer].token})
		if err == nil {
			foreign.Close()
			t.Fatalf("instance %s accepted the other owner's token", label)
		}
		if code := status.Code(err); code != codes.Unauthenticated {
			t.Fatalf("foreign token on %s returned %s, want Unauthenticated", label, code)
		}
		expectSitePage(t, ctx, addr, own.Hostname, 200, own.Marker)
		expectSitePage(t, ctx, addr, other.Hostname, 404, "")
	}
	// This private fixture directory spans the namespace removal between the
	// two test invocations. Only the surviving owner's session is needed.
	state, err := json.Marshal(survivingInstance{OwnerToken: owners[1].token, OwnerID: owners[1].id, Site: sites[1]})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(requiredTestEnv(t, "I1_STATE_DIR"), "surviving-instance.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
}

type survivingInstance struct {
	OwnerToken string
	OwnerID    string
	Site       installedSite
}

func TestRemainingInstanceOnSharedPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	data, err := os.ReadFile(filepath.Join(requiredTestEnv(t, "I1_STATE_DIR"), "surviving-instance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved survivingInstance
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	owner := &livePerson{token: saved.OwnerToken}
	api := requiredTestEnv(t, "I1_B_API_ADDRESS")
	owner.connect(t, ctx, api)
	checkInstanceOwner(t, ctx, owner, "owner-b@example.test")
	if !sameUser(saved.OwnerID, owner.id) {
		t.Fatal("surviving instance changed owners during peer removal")
	}
	cmd := testOperator{endpoint: api, bearer: owner.token}
	cmd.checkLive(t, ctx, saved.Site)
	expectSitePage(t, ctx, requiredTestEnv(t, "I1_B_SITES_ADDRESS"), saved.Site.Hostname, 200, saved.Site.Marker)
}
func checkInstanceOwner(t *testing.T, ctx context.Context, owner *livePerson, email string) {
	t.Helper()
	rows := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(rows) != 1 || rows[0]["role"] != "owner" || rows[0]["primaryEmail"] != email {
		t.Fatal("SDK did not return the claimed instance owner")
	}
	owner.id, _ = rows[0]["id"].(string)
	if owner.id == "" {
		t.Fatal("SDK returned an owner without an ID")
	}
}
