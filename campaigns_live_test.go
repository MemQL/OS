//go:build live

package main

// campaigns_live_test.go -- the campaigns app on a fresh instance. The
// suppression list is the instance's own: an organization's opt-out recorded
// through one node's Store is found through another's, and the query that
// finds it takes the organization's account in either spelling. Nobody else
// writes the app's rows or reads the list: not the owner, directly or through
// the client, and not another app's code with internal origin.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/campaigns"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestCampaignsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	// 1. A fresh instance: the sign-in, workbench and API nodes, and the
	// owner. Each node has its own Store.
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "campaigns"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	workbench, build, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	worker, front := campaigns.NewStore(workbench.Engine()), campaigns.NewStore(bff.Engine())

	// 2. self's opt-out of one address, recorded through the API node's Store,
	// is found through the workbench's. It is stored with its account
	// canonical, under the id the server derives from the organization and the
	// digest, and suppressionForOrganization finds it with the account bare, as
	// the Store asks, and canonical.
	digest := campaigns.EmailDigest("reader@example.test")
	if sup, found, err := worker.SuppressionForSend(ctx, "self", digest); err != nil || found {
		t.Fatalf("before any opt-out, the send read for self answered %+v %v %v", sup, found, err)
	}
	if err := front.RecordOrganizationSuppression(ctx, "self", digest, "unsubscribed", "example.test", ""); err != nil {
		t.Fatalf("recording self's opt-out: %v", err)
	}
	sum := sha256.Sum256([]byte("campaigns/organization-suppression\x00self\x00" + digest))
	suppressionID := hex.EncodeToString(sum[:])
	instance, err := memql.ContextAsInstance(ctx, "system:campaigns:suppression")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		res, err := workbench.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)),
			call(t, "query suppressionForOrganization", map[string]any{"suppressionId": suppressionID, "accountId": account}))
		if err != nil {
			t.Fatalf("suppressionForOrganization, with the account %s: %v", account, err)
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 || !strings.HasSuffix(fmt.Sprint(rows[0]["id"]), ":"+suppressionID) || rows[0]["accountId"] != "v1:accounts:account:self" ||
			rows[0]["emailDigest"] != digest || rows[0]["reason"] != "unsubscribed" || rows[0]["domain"] != "example.test" {
			t.Fatalf("suppressionForOrganization, with the account %s, read %v, want self's opt-out, its account canonical", account, rows)
		}
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		if sup, found, err := worker.SuppressionForSend(ctx, account, digest); err != nil || !found || sup.Reason != "unsubscribed" || sup.Digest != digest {
			t.Fatalf("after the opt-out, the send read for %s answered %+v %v %v", account, sup, found, err)
		}
	}
	if sup, found, err := worker.SuppressionForSend(ctx, "client-b", digest); err != nil || found {
		t.Fatalf("self's opt-out stopped client-b's mail: %+v %v %v", sup, found, err)
	}

	// 3. The owner's direct writes of a suppression and of an audience, and
	// the owner's read of the list through the client, are refused; so is a
	// write of the list by another app's code, with internal origin and as
	// the instance but without the app's permit. Every write stores a new
	// version of its row: count them where they are.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	versions := func(id string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatalf("count the versions of %s: %v", id, err)
		}
		return n
	}
	suppressionRow, audienceRow := "v1:campaigns:suppression:"+suppressionID, "v1:campaigns:audience:raw-audience"
	stored := versions(suppressionRow)
	if stored == 0 {
		t.Fatalf("self's opt-out is not stored as %s", suppressionRow)
	}
	user := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(user) != 1 {
		t.Fatalf("the owner reads itself as %v", user)
	}
	insert := func(concept, id, payload string) error {
		_, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)",
			parser.QuoteString(concept), parser.QuoteString(id), payload))
		return err
	}
	if err := insert("v1:campaigns:suppression", suppressionRow,
		fmt.Sprintf(`{"accountId":"v1:accounts:account:self","emailDigest":%q,"reason":"manual","suppressedAt":"2026-12-15T00:00:00Z"}`, digest)); err == nil {
		t.Error("the owner wrote the suppression list directly")
	}
	if err := insert("v1:campaigns:audience", audienceRow,
		fmt.Sprintf(`{"accountId":"v1:accounts:account:self","name":"Written directly","ownerUserId":%q}`, user[0]["id"])); err == nil {
		t.Error("the owner wrote an audience directly")
	}
	if rows, err := owner.queries.ExecuteNamed(ctx, "suppressionByDigest", call(t, "query suppressionByDigest", map[string]any{"emailDigest": digest})); err == nil {
		t.Errorf("the owner read the suppression list through the client: %v", rows.Rows())
	}
	other, err := memql.ContextAsInstance(ctx, "system:other-app")
	if err != nil {
		t.Fatal(err)
	}
	_, err = bff.Engine().Execute(auth.ContextWithInternalOrigin(other), call(t, "mutation recordOrganizationSuppression", map[string]any{
		"suppressionId": suppressionID, "accountId": "v1:accounts:account:self", "emailDigest": digest, "reason": "manual", "domain": "example.test", "note": "",
	}))
	if err == nil || !strings.Contains(err.Error(), "write refused by the concept's guard") {
		t.Errorf("another app's code wrote the suppression list, with internal origin and as the instance: %v", err)
	}
	if n := versions(suppressionRow); n != stored {
		t.Errorf("self's opt-out has %d versions after the refused writes, want %d", n, stored)
	}
	if n := versions(audienceRow); n != 0 {
		t.Errorf("the directly written audience is stored: %d versions", n)
	}
	if sup, found, err := worker.SuppressionForSend(ctx, "self", digest); err != nil || !found || sup.Reason != "unsubscribed" {
		t.Errorf("after the refused writes, the send read for self answered %+v %v %v", sup, found, err)
	}
}
