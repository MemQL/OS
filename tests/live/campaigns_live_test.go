//go:build live

package live

// campaigns_live_test.go -- the campaigns app on a fresh instance. The
// suppression list is the instance's own: an organization's opt-out recorded
// through one node's Store is found through another's, and the query that
// finds it takes the organization's account in either spelling. Nobody else
// writes the app's rows or reads the list: not the owner, directly or through
// the client, and not another app's code with internal origin. The owner saves
// senders, audiences and templates through the app's builtins; a site's
// borrowed authority reads and writes what a sign-up needs; a template's
// revision is exact across nodes; a journey is saved through one node and
// turned on and paused through another; and a journey that names a
// transactional template is refused. Then the owner's email files are applied
// with os-deploy, as TestDeployCommandLive runs it: twice, the second run
// changing nothing; the journey they hold is turned on only once its short
// wait is allowed, and is not changed by a file while it is on; and the status
// reads what the files made. Then the owner alone makes the instance's link
// key with os-deploy and rotates it, and the status names both keys. Then the
// owner chooses the host an organization's email links open on: only one that
// serves its live site is taken, and the status says whether it still does.
// Last, a step's delivery row is written as a send writes it, under the id its
// request and its person derive, and read back by the instance; and a send
// receipt is written and read by the sending code alone.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestCampaignsLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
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
	bff, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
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

	// 4. The owner saves a sender through the client, with a reply-to and then
	// with an empty one, which clears the stored one. The address is stored
	// lowercased, the same save again writes nothing, and the sender is found
	// by its account in either spelling.
	ownerID := fmt.Sprint(user[0]["id"])
	ownerCtx := auth.ContextWithAccess(auth.ContextWithUserActor(ctx, ownerID), &auth.AccessContext{UserId: ownerID, Role: auth.RoleOwner})
	saveOwn := func(builtin string, args map[string]any) map[string]any {
		t.Helper()
		rows := owner.mustRows(t, ctx, builtin, call(t, "builtin "+builtin, args))
		if len(rows) != 1 {
			t.Fatalf("%s answered %v", builtin, rows)
		}
		return rows[0]
	}
	sender := map[string]any{"senderIdentityId": "live-news", "accountId": "self", "address": "News@Example.test",
		"fromName": "Example News", "replyTo": "reply@example.test"}
	if got := saveOwn("campaignSaveSender", sender); got["saved"] != true || got["status"] != "active" {
		t.Fatalf("the first save of the sender answered %v", got)
	}
	if identity, found, err := worker.SenderIdentityByID(ownerCtx, "live-news"); err != nil || !found ||
		identity.Address != "news@example.test" || identity.ReplyTo != "reply@example.test" || identity.AccountID != "self" || identity.Disabled() {
		t.Fatalf("the saved sender reads %+v %v %v", identity, found, err)
	}
	sender["replyTo"] = ""
	if got := saveOwn("campaignSaveSender", sender); got["saved"] != true {
		t.Fatalf("the save with an empty reply-to answered %v", got)
	}
	senders := owner.mustRows(t, ctx, "senderIdentityById", call(t, "query senderIdentityById", map[string]any{"senderIdentityId": "live-news"}))
	if len(senders) != 1 {
		t.Fatalf("senderIdentityById answered %v", senders)
	}
	if replyTo, _ := senders[0]["replyTo"].(string); replyTo != "" || senders[0]["address"] != "news@example.test" {
		t.Errorf("after a save with an empty reply-to, the sender reads %v", senders[0])
	}
	if got := saveOwn("campaignSaveSender", sender); got["saved"] != false || got["status"] != "active" {
		t.Errorf("the same save again answered %v, want nothing saved", got)
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		rows := owner.mustRows(t, ctx, "senderIdentitiesForAccount", call(t, "query senderIdentitiesForAccount", map[string]any{"accountId": account}))
		if len(rows) != 1 || memql.BareShortId(fmt.Sprint(rows[0]["id"])) != "live-news" {
			t.Errorf("senderIdentitiesForAccount, with the account %s, read %v", account, rows)
		}
	}

	// 5. The owner saves an audience, archives it and restores it, and
	// audiences finds it by its account in either spelling. Three people are
	// added in self through the API node's Store on the owner's access context:
	// subscribed, pending, and subscribed then unsubscribed. The roster counts
	// three and the subscribers one. An unsubscribe that states client-b for
	// one of self's people is refused, and writes nothing.
	audience := map[string]any{"audienceId": "live-letters", "accountId": "self", "name": "Letters"}
	for _, status := range []string{"active", "archived", "active"} {
		audience["status"] = status
		if got := saveOwn("campaignSaveAudience", audience); got["saved"] != true || got["status"] != status {
			t.Fatalf("saving the audience %s answered %v", status, got)
		}
	}
	if a, found, err := worker.AudienceByID(ownerCtx, "live-letters"); err != nil || !found || a.Status != "active" || a.AccountID != "self" ||
		a.Name != "Letters" || a.Confirmation != "none" {
		t.Fatalf("the restored audience reads %+v %v %v", a, found, err)
	}
	if rows := owner.mustRows(t, ctx, "audienceById", call(t, "query audienceById", map[string]any{"audienceId": "live-letters"})); len(rows) != 1 || rows[0]["status"] != "active" {
		t.Errorf("audienceById answered %v", rows)
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		rows := owner.mustRows(t, ctx, "audiences", call(t, "query audiences", map[string]any{"accountId": account}))
		if len(rows) != 1 || memql.BareShortId(fmt.Sprint(rows[0]["id"])) != "live-letters" {
			t.Errorf("audiences, with the account %s, read %v", account, rows)
		}
	}
	for _, person := range []struct{ id, email, status string }{
		{"live-one", "one@example.test", "subscribed"},
		{"live-two", "two@example.test", "pending"},
		{"live-three", "three@example.test", "subscribed"},
	} {
		if err := front.AddRecipient(ownerCtx, person.id, "live-letters", person.email, "", "manual", "self", person.status, nil); err != nil {
			t.Fatalf("adding %s: %v", person.id, err)
		}
	}
	if err := front.SetRecipientSubscription(auth.ContextWithCallAccount(ownerCtx, "self"), "live-three", "unsubscribed", time.Now()); err != nil {
		t.Fatalf("unsubscribing live-three: %v", err)
	}
	count := func(query string) string {
		t.Helper()
		rows := owner.mustRows(t, ctx, query, call(t, "query "+query, map[string]any{"audienceId": "live-letters"}))
		if len(rows) != 1 {
			t.Fatalf("%s answered %v", query, rows)
		}
		return fmt.Sprint(rows[0]["count"])
	}
	if roster, subscribers := count("audienceRosterSize"), count("audienceSubscriberCount"); roster != "3" || subscribers != "1" {
		t.Errorf("the audience holds %s people and %s subscribers, want 3 and 1", roster, subscribers)
	}
	recipientRow := "v1:campaigns:recipient:live-one"
	recipientVersions := versions(recipientRow)
	if recipientVersions == 0 {
		t.Fatalf("live-one is not stored as %s", recipientRow)
	}
	if err := front.SetRecipientSubscription(auth.ContextWithCallAccount(ownerCtx, "client-b"), "live-one", "unsubscribed", time.Now()); err == nil {
		t.Error("an unsubscribe stating client-b changed one of self's people")
	}
	if n := versions(recipientRow); n != recipientVersions {
		t.Errorf("live-one has %d versions after the refused unsubscribe, want %d", n, recipientVersions)
	}
	if r, found, err := front.RecipientByID(ownerCtx, "live-one"); err != nil || !found || r.SubscriptionStatus != "subscribed" {
		t.Errorf("after the refused unsubscribe, live-one reads %+v %v %v", r, found, err)
	}

	// 6. A site's borrowed authority, as the shopper forms surface lends it:
	// the owner's user id with client origin, the call stating self, and self
	// as the unattended account. A sign-up's reads and writes succeed under it:
	// a person joins step 5's audience with their consent, both read back with
	// the audience, and step 2's opt-out is found through the Store. The list
	// itself is not read on that authority, even with internal origin.
	borrowed := auth.ContextWithUserActor(auth.ContextWithClientOrigin(ctx), ownerID)
	borrowed = auth.ContextWithCallAccount(borrowed, "self")
	borrowed = auth.ContextWithUnattendedAccount(borrowed, "self")
	joined := campaigns.EmailDigest("four@example.test")
	if err := front.AddRecipient(borrowed, "live-four", "live-letters", "four@example.test", "", "signup", "self", "pending", nil); err != nil {
		t.Fatalf("a sign-up's recipient, on borrowed authority: %v", err)
	}
	if err := front.RecordConsent(borrowed, campaigns.ConsentGrant, campaigns.ConsentRecord{
		EventID: "live-four-grant", EmailDigest: joined, Source: "signup", RecipientID: "live-four", AccountID: "self", OccurredAt: time.Now(),
	}); err != nil {
		t.Fatalf("a sign-up's consent, on borrowed authority: %v", err)
	}
	if r, found, err := front.RecipientByID(borrowed, "live-four"); err != nil || !found || r.AudienceID != "live-letters" || r.AccountID != "self" {
		t.Errorf("on borrowed authority, the new recipient reads %+v %v %v", r, found, err)
	}
	if a, found, err := front.AudienceByID(borrowed, "live-letters"); err != nil || !found || a.Status != "active" {
		t.Errorf("on borrowed authority, the audience reads %+v %v %v", a, found, err)
	}
	if res, err := bff.Engine().Execute(memql.ContextWithFreshRead(borrowed), call(t, "query consentEventsBySubscriber", map[string]any{"emailDigest": joined})); err != nil {
		t.Errorf("on borrowed authority, consentEventsBySubscriber: %v", err)
	} else if rows := memql.MaterializeRows(res); len(rows) != 1 || rows[0]["kind"] != "grant" {
		t.Errorf("on borrowed authority, consentEventsBySubscriber read %v", rows)
	}
	if sup, found, err := front.SuppressionForSend(borrowed, "self", digest); err != nil || !found || sup.Reason != "unsubscribed" {
		t.Errorf("on borrowed authority, the send read for self answered %+v %v %v", sup, found, err)
	}
	if res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(borrowed)),
		call(t, "query suppressionByDigest", map[string]any{"emailDigest": digest})); err != nil {
		t.Errorf("on borrowed authority with internal origin, suppressionByDigest: %v", err)
	} else if rows := memql.MaterializeRows(res); len(rows) != 0 {
		t.Errorf("on borrowed authority with internal origin, suppressionByDigest read %v", rows)
	}

	// 7. A template saved through the API node is published through the
	// workbench with the revision the API node answered. A stale revision is
	// refused: the client is told InvalidArgument, the fixed sentence and a
	// reference, as the engine answers every refusal; the node's own engine
	// says errTemplateChanged's sentence. Two saves of one revision, one
	// through each node, are one save and one refusal. A transactional
	// template keeps its purpose through a save that names none, an archive
	// and a restore; a save naming marketing changes it.
	const templateChangedSentence = "this template changed; compare the latest revision before saving or publishing"
	templateArgs := func(revision, subject, action string) map[string]any {
		return map[string]any{"templateId": "live-welcome", "accountId": "self", "name": "Welcome", "expectedRevision": revision, "action": action,
			"content": map[string]any{"subject": subject, "textBody": "Hello.\n\nUnsubscribe: {{unsubscribeUrl}}",
				"htmlBody": `<p>Hello.</p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}}
	}
	throughWorkbench := func(args map[string]any) (map[string]any, error) {
		t.Helper()
		res, err := workbench.Engine().Execute(ownerCtx, call(t, "builtin campaignSaveTemplate", args))
		if err != nil {
			return nil, err
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			t.Fatalf("campaignSaveTemplate through the workbench answered %v", rows)
		}
		return rows[0], nil
	}
	first := saveOwn("campaignSaveTemplate", templateArgs("", "First", "save"))
	draft := fmt.Sprint(first["revision"])
	if first["status"] != "draft" || first["saved"] != true || draft == "" {
		t.Fatalf("the first save of the template answered %v", first)
	}
	published, err := throughWorkbench(templateArgs(draft, "First", "publish"))
	if err != nil || published["status"] != "ready" || fmt.Sprint(published["revision"]) == draft {
		t.Fatalf("publishing through the workbench with the API node's revision: %v %v", published, err)
	}
	staleArchive := call(t, "builtin campaignSaveTemplate", templateArgs(draft, "First", "archive"))
	_, err = owner.queries.ExecuteNamed(ctx, "campaignSaveTemplate", staleArchive)
	var refusal *client.QueryError
	if !errors.As(err, &refusal) || refusal.Code != "InvalidArgument" || !engineReference.MatchString(refusal.Reference) ||
		refusal.Message != "Something went wrong. Contact an administrator with this reference." {
		t.Errorf("archiving with a stale revision, through the client: %v", err)
	}
	if _, err := bff.Engine().Execute(ownerCtx, staleArchive); err == nil || !errors.Is(err, memql.ErrInvalidArgument) ||
		!strings.Contains(err.Error(), templateChangedSentence) {
		t.Errorf("archiving with a stale revision, on the API node: %v, want %q", err, templateChangedSentence)
	}
	current := fmt.Sprint(published["revision"])
	throughAPI := call(t, "builtin campaignSaveTemplate", templateArgs(current, "Through the API node", "save"))
	throughWorkbenchToo := call(t, "builtin campaignSaveTemplate", templateArgs(current, "Through the workbench", "save"))
	results := make(chan error, 2)
	go func() {
		_, err := bff.Engine().Execute(ownerCtx, throughAPI)
		results <- err
	}()
	go func() {
		_, err := workbench.Engine().Execute(ownerCtx, throughWorkbenchToo)
		results <- err
	}()
	saves, refusals := 0, 0
	for range 2 {
		switch err := <-results; {
		case err == nil:
			saves++
		case strings.Contains(err.Error(), templateChangedSentence):
			refusals++
		default:
			t.Errorf("a save of one revision: %v", err)
		}
	}
	if saves != 1 || refusals != 1 {
		t.Errorf("two saves of one revision, one through each node: %d saved and %d refused, want one of each", saves, refusals)
	}
	if tmpl, found, err := worker.TemplateByID(ownerCtx, "live-welcome"); err != nil || !found || tmpl.Status != "draft" ||
		!strings.HasPrefix(tmpl.Subject, "Through the ") || !campaignsRevisionAfter(tmpl.Revision, current) {
		t.Errorf("after the two saves, the template reads %+v %v %v", tmpl, found, err)
	}

	receiptArgs := func(revision, subject, action, purpose string) map[string]any {
		args := map[string]any{"templateId": "live-receipt", "accountId": "self", "name": "Application received", "expectedRevision": revision, "action": action,
			"content": map[string]any{"subject": subject, "textBody": "We have it.", "htmlBody": "<p>We have it.</p>"}}
		if purpose != "" {
			args["purpose"] = purpose
		}
		return args
	}
	purposeNow := func(step string) string {
		t.Helper()
		tmpl, found, err := worker.TemplateByID(ownerCtx, "live-receipt")
		if err != nil || !found {
			t.Fatalf("%s: TemplateByID: %v %v", step, found, err)
		}
		if tmpl.Transactional() != (tmpl.Purpose == "transactional") {
			t.Fatalf("%s: Transactional() = %v for the purpose %q", step, tmpl.Transactional(), tmpl.Purpose)
		}
		return tmpl.Purpose
	}
	revision := fmt.Sprint(saveOwn("campaignSaveTemplate", receiptArgs("", "Your application", "save", "transactional"))["revision"])
	if got := purposeNow("the save"); got != "transactional" {
		t.Fatalf("after the save the purpose is %q", got)
	}
	listed := ""
	for _, row := range owner.mustRows(t, ctx, "templates", call(t, "query templates", nil)) {
		if memql.BareShortId(fmt.Sprint(row["id"])) == "live-receipt" {
			listed = fmt.Sprint(row["purpose"])
		}
	}
	if listed != "transactional" {
		t.Errorf("the templates list says the purpose %q", listed)
	}
	firstRevision, err := time.Parse(time.RFC3339Nano, revision)
	if err != nil {
		t.Fatalf("the revision %q: %v", revision, err)
	}
	for _, step := range []struct{ action, purpose, want string }{
		{"save", "", "transactional"},
		{"archive", "", "transactional"},
		{"restore", "", "transactional"},
		{"save", "marketing", "marketing"},
	} {
		saved := saveOwn("campaignSaveTemplate", receiptArgs(revision, "Your application, received", step.action, step.purpose))
		revision = fmt.Sprint(saved["revision"])
		if got := purposeNow(step.action); got != step.want {
			t.Errorf("a %s naming the purpose %q left it %q, want %q", step.action, step.purpose, got, step.want)
		}
	}
	if then, found, err := worker.TemplateAtRevision(ownerCtx, "live-receipt", firstRevision); err != nil || !found ||
		then.Subject != "Your application" || then.Purpose != "transactional" || then.Revision != firstRevision.UTC().Format(time.RFC3339Nano) {
		t.Errorf("the template at its first revision reads %+v %v %v", then, found, err)
	}

	// 8. Step 5's audience now asks its people to confirm, and a journey
	// asks them first: confirm, wait 3 days, send. Saved through the API node
	// while its template is a draft, the journey is saved with what blocks
	// it. Once the template is published, the same journey again saves
	// nothing and answers no issue. Turned on through the workbench with the
	// revision the API node answered, it is active; paused, it is paused. The
	// owner finds it through the client by its account in either spelling.
	audience["confirmation"] = "required"
	if got := saveOwn("campaignSaveAudience", audience); got["saved"] != true {
		t.Fatalf("asking the audience's people to confirm answered %v", got)
	}
	confirmArgs := func(revision, action string) map[string]any {
		return map[string]any{"templateId": "live-confirm", "accountId": "self", "name": "Confirm", "expectedRevision": revision, "action": action,
			"content": map[string]any{"subject": "Please confirm", "textBody": "Confirm: {{confirmUrl}}\n\nUnsubscribe: {{unsubscribeUrl}}",
				"htmlBody": `<p><a href="{{confirmUrl}}">Confirm</a></p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}}
	}
	confirmDraft := fmt.Sprint(saveOwn("campaignSaveTemplate", confirmArgs("", "save"))["revision"])
	journey := map[string]any{"journeyId": "live-journey", "accountId": "self", "name": "Welcome sequence",
		"trigger": map[string]any{"kind": "joined", "audienceId": "live-letters"},
		"steps": []any{
			map[string]any{"id": "ask", "kind": "confirm", "templateId": "live-confirm", "senderIdentityId": "live-news"},
			map[string]any{"id": "rest", "kind": "wait", "days": 3},
			map[string]any{"id": "hello", "kind": "send", "templateId": "live-confirm", "senderIdentityId": "live-news"},
		}}
	issues := func(receipt map[string]any) string {
		t.Helper()
		list, ok := receipt["issues"].([]any)
		if !ok {
			t.Fatalf("the receipt's issues are %#v, want a list", receipt["issues"])
		}
		said := []string{}
		for _, issue := range list {
			fields, _ := issue.(map[string]any)
			said = append(said, fmt.Sprintf("%v: %v", fields["stepId"], fields["text"]))
		}
		return strings.Join(said, " | ")
	}
	saved := saveOwn("campaignSaveJourney", journey)
	const publishConfirm = "Publish “Confirm” before turning this on."
	if want := "ask: " + publishConfirm + " | hello: " + publishConfirm; saved["saved"] != true || saved["status"] != "draft" || issues(saved) != want {
		t.Fatalf("saving the journey with a draft template answered %v, want a draft with the issues %q", saved, want)
	}
	journeyRevision := fmt.Sprint(saved["revision"])
	checkJourney := func(activate, pause bool, rev string) {
		t.Helper()
		view := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "campaigns", "recordType": "journey", "recordId": "live-journey"})
		if strings.Contains(view, "campaignSetJourneyState.activate") != activate || strings.Contains(view, "campaignSetJourneyState.pause") != pause ||
			!strings.Contains(view, "Archive this journey permanently and end it for everyone still in it.") || !strings.Contains(view, "campaignSetJourneyState.archive") || !strings.Contains(view, rev) || strings.Contains(view, "campaignSaveAudience.edit") {
			t.Error("incorrect journey choices or stale revision")
		}
	}
	checkJourney(false, false, journeyRevision)
	if got := saveOwn("campaignSaveTemplate", confirmArgs(confirmDraft, "publish")); got["status"] != "ready" {
		t.Fatalf("publishing the confirmation answered %v", got)
	}
	journey["expectedRevision"] = journeyRevision
	if again := saveOwn("campaignSaveJourney", journey); again["saved"] != false || again["status"] != "draft" || issues(again) != "" ||
		fmt.Sprint(again["revision"]) != journeyRevision {
		t.Fatalf("the same journey again, with its template published, answered %v", again)
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		rows := owner.mustRows(t, ctx, "journeys", call(t, "query journeys", map[string]any{"accountId": account}))
		if len(rows) != 1 || memql.BareShortId(fmt.Sprint(rows[0]["id"])) != "live-journey" || rows[0]["status"] != "draft" {
			t.Errorf("journeys, with the account %s, read %v", account, rows)
		}
	}
	setState := func(action, revision string) map[string]any {
		t.Helper()
		res, err := workbench.Engine().Execute(ownerCtx, call(t, "builtin campaignSetJourneyState",
			map[string]any{"journeyId": "live-journey", "action": action, "expectedRevision": revision}))
		if err != nil {
			t.Fatalf("%s through the workbench: %v", action, err)
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			t.Fatalf("%s through the workbench answered %v", action, rows)
		}
		return rows[0]
	}
	checkJourney(true, false, journeyRevision)
	on := setState("activate", journeyRevision)
	checkJourney(false, true, fmt.Sprint(on["revision"]))
	if on["status"] != "active" || on["saved"] != true || !campaignsRevisionAfter(fmt.Sprint(on["revision"]), journeyRevision) {
		t.Fatalf("turning the journey on answered %v", on)
	}
	if off := setState("pause", fmt.Sprint(on["revision"])); off["status"] != "paused" || !campaignsRevisionAfter(fmt.Sprint(off["revision"]), fmt.Sprint(on["revision"])) {
		t.Fatalf("pausing the journey answered %v", off)
	}
	// Read on the workbench's own engine, which answers ids as they are
	// stored: the account canonical, as the save wrote it.
	if res, err := workbench.Engine().Execute(memql.ContextWithFreshRead(ownerCtx), call(t, "query journeyById", map[string]any{"journeyId": "live-journey"})); err != nil {
		t.Errorf("after the pause, journeyById: %v", err)
	} else if rows := memql.MaterializeRows(res); len(rows) != 1 || rows[0]["status"] != "paused" ||
		!campaignsRevisionAfter(fmt.Sprint(rows[0]["activatedAt"]), journeyRevision) || rows[0]["accountId"] != "v1:accounts:account:self" {
		t.Errorf("after the pause, journeyById read %v", rows)
	}
	// Through the page where a browser is available: the paused journey is
	// turned on and paused again at its current revision, and its runs are
	// counted. Each change moves the revision on.
	if os.Getenv("BROWSER") != "" {
		journeyRow := func() map[string]any {
			rows := owner.mustRows(t, ctx, "journeyById", call(t, "query journeyById", map[string]any{"journeyId": "live-journey"}))
			if len(rows) != 1 {
				t.Fatalf("journeyById read %v", rows)
			}
			return rows[0]
		}
		before := fmt.Sprint(journeyRow()["createdAt"])
		_, sites, _ := startSourceTestNode(t, ctx, "sites")
		for _, mode := range []string{"phone", "desktop"} {
			exerciseBrowser(t, ctx, sites, apiHTTP, owner.token, mode, "test/journeys.live.ts", func() {}, false)
		}
		if after := journeyRow(); after["status"] != "paused" || !campaignsRevisionAfter(fmt.Sprint(after["createdAt"]), before) {
			t.Errorf("after the page's changes, journeyById read %v", after)
		}
	}

	// 9. A journey whose step names a transactional template is refused: the
	// client is told InvalidArgument and a reference, the node's own engine
	// says errTransactionalTemplate's sentence, and no journey is stored.
	const transactionalSentence = "This template is about one person's own request and has no unsubscribe, so it cannot be sent to a list."
	if got := saveOwn("campaignSaveTemplate", map[string]any{"templateId": "live-request", "accountId": "self", "name": "Your request",
		"purpose": "transactional", "content": map[string]any{"subject": "Your request", "textBody": "We have it.", "htmlBody": "<p>We have it.</p>"}}); got["saved"] != true {
		t.Fatalf("saving the transactional template answered %v", got)
	}
	requests := call(t, "builtin campaignSaveJourney", map[string]any{"journeyId": "live-requests", "accountId": "self", "name": "Requests",
		"trigger": map[string]any{"kind": "confirmed", "audienceId": "live-letters"},
		"steps":   []any{map[string]any{"id": "hello", "kind": "send", "templateId": "live-request", "senderIdentityId": "live-news"}}})
	_, err = owner.queries.ExecuteNamed(ctx, "campaignSaveJourney", requests)
	var journeyRefusal *client.QueryError
	if !errors.As(err, &journeyRefusal) || journeyRefusal.Code != "InvalidArgument" || !engineReference.MatchString(journeyRefusal.Reference) ||
		journeyRefusal.Message != "Something went wrong. Contact an administrator with this reference." {
		t.Errorf("a journey naming a transactional template, through the client: %v", err)
	}
	if _, err := bff.Engine().Execute(ownerCtx, requests); err == nil || !errors.Is(err, memql.ErrInvalidArgument) ||
		!strings.Contains(err.Error(), transactionalSentence) {
		t.Errorf("a journey naming a transactional template, on the API node: %v, want %q", err, transactionalSentence)
	}
	if rows := owner.mustRows(t, ctx, "journeyById", call(t, "query journeyById", map[string]any{"journeyId": "live-requests"})); len(rows) != 0 {
		t.Errorf("the refused journey reads %v", rows)
	}
	if n := versions("v1:campaigns:journey:live-requests"); n != 0 {
		t.Errorf("the refused journey is stored: %d versions", n)
	}

	// 10. The owner's email files, in a directory of their own: a sender, an
	// audience that asks its people to confirm, a ready template that asks
	// them, a ready welcome, and a journey that, when somebody joins, asks
	// them to confirm, waits 30 minutes and welcomes them. email-apply
	// creates every item, published templates included, so the journey is
	// saved with nothing keeping it from being turned on. The same files again
	// change nothing.
	dir := t.TempDir()
	for name, content := range map[string]string{
		"senders.json":           `[{"slug": "news", "address": "apply@example.test", "fromName": "Applied News"}]`,
		"audiences.json":         `[{"slug": "members", "name": "Applied members", "confirmation": "required"}]`,
		"templates/confirm.json": `{"name": "Applied confirm", "subject": "Please confirm", "status": "ready"}`,
		"templates/confirm.txt":  "Confirm: {{confirmUrl}}\n",
		"templates/confirm.html": `<p><a href="{{confirmUrl}}">Confirm</a></p>`,
		"templates/welcome.json": `{"name": "Applied welcome", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome.\n",
		"journeys/joined.json": `{"name": "Applied joined", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "soon", "kind": "wait", "minutes": 30},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// osDeploy runs the command as the owner: one JSON object printed, or
	// what it printed to say why it failed.
	osDeploy := func(args ...string) (map[string]any, string, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if strings.Contains(stdout.String(), owner.token) || strings.Contains(stderr.String(), owner.token) {
			t.Fatalf("os-deploy %s printed the owner's token", args[0])
		}
		if err != nil {
			return nil, strings.TrimSpace(stderr.String()), err
		}
		var out map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("os-deploy %s printed %q: %v", args[0], stdout.String(), err)
		}
		return out, "", nil
	}
	apply := func(want string) map[string]string {
		t.Helper()
		out, said, err := osDeploy("email-apply", "--account", "self", "--dir", dir)
		if err != nil {
			t.Fatalf("email-apply: %v: %s", err, said)
		}
		items, _ := out["items"].([]any)
		ids, results := map[string]string{}, []string{}
		for _, item := range items {
			fields, _ := item.(map[string]any)
			ids[fmt.Sprint(fields["kind"], " ", fields["slug"])] = fmt.Sprint(fields["id"])
			results = append(results, fmt.Sprint(fields["kind"], " ", fields["slug"], " ", fields["result"]))
			if issues, ok := fields["issues"].([]any); !ok || len(issues) != 0 {
				t.Errorf("email-apply said of %v %v the issues %#v, want none", fields["kind"], fields["slug"], fields["issues"])
			}
		}
		if got := strings.Join(results, ", "); out["accountId"] != "self" || got != strings.ReplaceAll(
			"sender news R, audience members R, template confirm R, template welcome R, journey joined R", "R", want) {
			t.Fatalf("email-apply printed %v, want every item %s", out, want)
		}
		return ids
	}
	ids := apply("created")
	journeyID := ids["journey joined"]
	if again := apply("unchanged"); fmt.Sprint(again) != fmt.Sprint(ids) {
		t.Errorf("the second email-apply named the ids %v, the first %v", again, ids)
	}
	journeyNow := func() map[string]any {
		t.Helper()
		rows := owner.mustRows(t, ctx, "journeyById", call(t, "query journeyById", map[string]any{"journeyId": journeyID}))
		if len(rows) != 1 {
			t.Fatalf("journeyById read %v", rows)
		}
		return rows[0]
	}

	// 11. The journey waits 30 minutes, so turning it on fails and says why,
	// and it stays a draft; asked with --short-waits, it is on.
	shortWait := "journey " + journeyID + " waits 30 minutes at step soon; a wait under one hour needs --short-waits"
	if out, said, err := osDeploy("email-journey", "--id", journeyID, "--state", "on"); err == nil || said != shortWait {
		t.Errorf("email-journey --state on printed %v and %q, want the failure %q", out, said, shortWait)
	}
	if status := journeyNow()["status"]; status != "draft" {
		t.Errorf("after the refused email-journey, the journey is %v", status)
	}
	turnedOn, said, err := osDeploy("email-journey", "--id", journeyID, "--state", "on", "--short-waits")
	if err != nil || turnedOn["journeyId"] != journeyID || turnedOn["status"] != "active" || fmt.Sprint(turnedOn["waits"]) != "[map[minutes:30 step:soon]]" {
		t.Fatalf("email-journey --state on --short-waits: %v %v %s", turnedOn, err, said)
	}
	activeRevision := fmt.Sprint(turnedOn["revision"])

	// 12. A file that changes the journey while it is on stops email-apply
	// before it calls anything, and says how to pause it; the journey keeps
	// its revision.
	renamed := `{"name": "Applied joined, renamed", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
		{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
		{"id": "soon", "kind": "wait", "minutes": 30},
		{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`
	if err := os.WriteFile(filepath.Join(dir, "journeys", "joined.json"), []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
	pause := "journeys/joined.json changes a journey that is on; pause it first with email-journey --id " + journeyID + " --state paused"
	if out, said, err := osDeploy("email-apply", "--account", "self", "--dir", dir); err == nil || said != pause {
		t.Errorf("email-apply of a renamed journey that is on printed %v and %q, want the failure %q", out, said, pause)
	}
	kept := journeyNow()
	was, errWas := time.Parse(time.RFC3339Nano, activeRevision)
	is, errIs := time.Parse(time.RFC3339Nano, fmt.Sprint(kept["createdAt"]))
	if errWas != nil || errIs != nil || !is.Equal(was) || kept["name"] != "Applied joined" || kept["status"] != "active" {
		t.Errorf("after the refused email-apply, the journey reads %v, want it on at the revision %s", kept, activeRevision)
	}

	// 13. The status reads what the files made: not ready, since this
	// instance has no email connection, the audience with nobody in it, and
	// the journey on. Nobody's run failed, so a retry restarts none.
	const connectSentence = "Connect this instance to ACS with os-deploy email-connection."
	status, said, err := osDeploy("email-status", "--account", "self")
	if err != nil {
		t.Fatalf("email-status: %v: %s", err, said)
	}
	readiness, _ := status["readiness"].(map[string]any)
	connection, present := readiness["connection"].(map[string]any)
	if status["accountId"] != "self" || readiness["ready"] != false || readiness["reason"] != connectSentence || !present || connection["connected"] != false {
		t.Errorf("email-status printed the readiness %v, want not ready, and not connected: %q", status["readiness"], connectSentence)
	}
	if fmt.Sprint(status["more"]) != "map[audiences:false journeys:false]" {
		t.Errorf("email-status printed more %v, want neither list cut short", status["more"])
	}
	found := map[string]map[string]any{}
	for _, list := range []string{"audiences", "journeys"} {
		entries, _ := status[list].([]any)
		for _, entry := range entries {
			fields, _ := entry.(map[string]any)
			found[fmt.Sprint(fields["id"])] = fields
		}
	}
	if members := found[ids["audience members"]]; members == nil || members["name"] != "Applied members" || members["confirmation"] != "required" ||
		members["recipients"] != float64(0) || members["subscribers"] != float64(0) {
		t.Errorf("email-status printed the audience %v, want the files' audience with nobody in it; it printed %v", members, status["audiences"])
	}
	if joined := found[journeyID]; joined == nil || joined["status"] != "active" || joined["lastError"] != "" ||
		fmt.Sprint(joined["enrollments"]) != "map[active:0 completed:0 exited:0 failed:0 waiting:0]" {
		t.Errorf("email-status printed the journey %v, want it on with no runs; it printed %v", joined, status["journeys"])
	}
	if retried, said, err := osDeploy("email-retry", "--journey", journeyID); err != nil || fmt.Sprint(retried) != "map[retried:0 unconfirmed:0]" {
		t.Errorf("email-retry printed %v %v %s, want {\"retried\": 0, \"unconfirmed\": 0}", retried, err, said)
	}

	// 14. The link key is made inside the instance, by its owner alone. A
	// developer's email-link-key fails and makes no key. The owner's prints
	// made and the key's fingerprint: the EMAIL_LINK_KEY row, read as the
	// instance, opens here, under the nodes' master key, to a key of 43
	// characters and 32 bytes whose fingerprint is the one printed. A second
	// run fails with the sentence that says to rotate, and leaves the row as
	// it was. No run prints a key.
	developer := enrol(t, ctx, identity, owner, "developer")
	var printed strings.Builder
	linkKeyRun := func(person *livePerson, args ...string) (map[string]any, string, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		printed.WriteString(stdout.String() + stderr.String())
		for _, token := range []string{owner.token, developer.token} {
			if strings.Contains(stdout.String(), token) || strings.Contains(stderr.String(), token) {
				t.Fatalf("os-deploy %s printed a token", args[0])
			}
		}
		if err != nil {
			return nil, strings.TrimSpace(stderr.String()), err
		}
		var out map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("os-deploy %s printed %q: %v", args[0], stdout.String(), err)
		}
		return out, "", nil
	}
	keyReader, err := memql.ContextAsInstance(ctx, "system:campaigns:link-key")
	if err != nil {
		t.Fatal(err)
	}
	// linkKeyRows are the payloads of the instance's secret rows named name,
	// read fresh on the API node.
	linkKeyRows := func(name string) []map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(keyReader), "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
		if err != nil {
			t.Fatalf("read the instance secrets named %s: %v", name, err)
		}
		var rows []map[string]any
		for _, row := range memql.MaterializeRows(res) {
			payload, ok := row["payload"].(map[string]any)
			if !ok {
				payload = row
			}
			if strings.HasPrefix(fmt.Sprint(row["id"]), "v1:platform:globalSecret:") && row["deleted"] != true && payload["name"] == name {
				rows = append(rows, payload)
			}
		}
		return rows
	}
	// openKey is the key a row seals, which must be a key as the instance
	// makes one.
	openKey := func(row map[string]any) string {
		t.Helper()
		key, err := secret.Decrypt(fmt.Sprint(row["encryptedValue"]))
		if err != nil {
			t.Fatalf("the link key does not open under the nodes' master key: %v", err)
		}
		if raw, err := base64.RawURLEncoding.DecodeString(key); len(key) != 43 || err != nil || len(raw) != 32 {
			t.Fatalf("the link key is %d characters of %d bytes (%v), want 43 characters and 32 bytes", len(key), len(raw), err)
		}
		return key
	}
	// publicCallError's sentences, with a reference or without.
	if out, said, err := linkKeyRun(developer, "email-link-key"); err == nil || !strings.HasPrefix(said, "the instance ") ||
		!strings.Contains(said, "could not complete the operation") {
		t.Errorf("a developer's email-link-key printed %v and %q, want the instance's refusal", out, said)
	}
	if rows := linkKeyRows("EMAIL_LINK_KEY"); len(rows) != 0 {
		t.Fatalf("after a developer's email-link-key the instance holds %d link keys, want none", len(rows))
	}
	made, said, err := linkKeyRun(owner, "email-link-key")
	if err != nil || made["status"] != "made" || len(made) != 2 {
		t.Fatalf("the owner's email-link-key printed %v (%v %s), want made and a fingerprint alone", made, err, said)
	}
	rows := linkKeyRows("EMAIL_LINK_KEY")
	if len(rows) != 1 {
		t.Fatalf("the instance holds %d link keys, want one", len(rows))
	}
	firstKey, firstSealed := openKey(rows[0]), rows[0]["encryptedValue"]
	if fingerprint := secret.Fingerprint(firstKey); made["fingerprint"] != fingerprint || rows[0]["fingerprint"] != fingerprint || rows[0]["kind"] != "signing_key" {
		t.Errorf("email-link-key printed the fingerprint %v, and the row holds %v of the kind %v; want the key's own, %s, of the kind signing_key",
			made["fingerprint"], rows[0]["fingerprint"], rows[0]["kind"], fingerprint)
	}
	exists := "This instance already has a link key (" + fmt.Sprint(made["fingerprint"]) + "). Use --rotate to replace it; the current key is kept as the previous one."
	if out, said, err := linkKeyRun(owner, "email-link-key"); err == nil || said != exists {
		t.Errorf("a second email-link-key printed %v and %q, want the failure %q", out, said, exists)
	}
	if rows := linkKeyRows("EMAIL_LINK_KEY"); len(rows) != 1 || rows[0]["encryptedValue"] != firstSealed {
		t.Errorf("after a second email-link-key the instance holds %d link keys, want the first as it was", len(rows))
	}

	// 15. A rotation keeps the key as the previous one: email-link-key
	// --rotate prints rotated, the new key's fingerprint and step 14's as the
	// previous, and drops nothing. EMAIL_LINK_KEY_PREVIOUS holds step 14's
	// sealed value as it was, and EMAIL_LINK_KEY opens to another key.
	// email-status prints the link key made, with both fingerprints, and read
	// by the API node, and still the connect sentence first.
	rotated, said, err := linkKeyRun(owner, "email-link-key", "--rotate")
	if _, dropped := rotated["dropped"]; err != nil || rotated["status"] != "rotated" || rotated["previous"] != made["fingerprint"] || dropped {
		t.Fatalf("email-link-key --rotate printed %v (%v %s), want rotated, with step 14's key as the previous and nothing dropped", rotated, err, said)
	}
	previousRows := linkKeyRows("EMAIL_LINK_KEY_PREVIOUS")
	if len(previousRows) != 1 || previousRows[0]["encryptedValue"] != firstSealed || previousRows[0]["fingerprint"] != made["fingerprint"] {
		t.Fatalf("after the rotation the instance holds %d previous keys, want one, step 14's sealed value as it was", len(previousRows))
	}
	rows = linkKeyRows("EMAIL_LINK_KEY")
	if len(rows) != 1 {
		t.Fatalf("after the rotation the instance holds %d link keys, want one", len(rows))
	}
	secondKey := openKey(rows[0])
	if secondKey == firstKey || rotated["fingerprint"] != secret.Fingerprint(secondKey) || rows[0]["fingerprint"] != rotated["fingerprint"] {
		t.Errorf("the rotation printed the fingerprint %v, and the row holds %v; want another key's own", rotated["fingerprint"], rows[0]["fingerprint"])
	}
	status, said, err = osDeploy("email-status", "--account", "self")
	if err != nil {
		t.Fatalf("email-status: %v: %s", err, said)
	}
	readiness, _ = status["readiness"].(map[string]any)
	wantKey := map[string]any{"made": true, "fingerprint": rotated["fingerprint"], "previous": made["fingerprint"], "readable": true}
	if linkKey, _ := readiness["linkKey"].(map[string]any); !maps.Equal(linkKey, wantKey) || readiness["reason"] != connectSentence {
		t.Errorf("email-status printed the readiness %v, want the link key %v and still %q", readiness, wantKey, connectSentence)
	}
	for _, key := range []string{firstKey, secondKey} {
		if strings.Contains(printed.String(), key) || strings.Contains(fmt.Sprint(status), key) {
			t.Error("os-deploy printed a link key")
		}
	}

	// 16. A live site, links-shop at links-shop.example.test in self, is made,
	// and www.links-shop.example bound to it, as custom_domain_live_test.go
	// makes them. email-links refuses the site's sandbox host, and the binding
	// while it waits for its DNS records, each with its sentence, and stores
	// nothing: email-status shows no link host, and still the connect sentence
	// first.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const linksSite = "links-shop"
	bundle, err := sites.UploadBundle(ctx, files, linksSite, map[string][]byte{"index.html": []byte("links shop")})
	if err != nil {
		t.Fatal(err)
	}
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", map[string]any{
		"siteId": linksSite, "hostname": "links-shop.example.test", "accountId": "self", "kind": "static", "bundleRef": bundle, "status": "live",
	}))
	added := owner.mustRows(t, ctx, "customDomainAdd", call(t, "builtin customDomainAdd", map[string]any{"siteId": linksSite, "hostname": "www.links-shop.example"}))
	if len(added) != 1 || added[0]["status"] != "pending_dns" || added[0]["domainId"] == nil {
		t.Fatalf("customDomainAdd answered %v", added)
	}
	domainID := fmt.Sprint(added[0]["domainId"])
	const (
		sandboxSentence    = "test--links-shop.example.test is a site's private sandbox. Email links open on the site's production hostname or one of its live custom domains."
		notServingSentence = "www.links-shop.example does not serve the site links-shop.example.test. Use the site's production hostname or one of its live custom domains."
	)
	emailLinks := func(hostname string) (map[string]any, string, error) {
		t.Helper()
		return osDeploy("email-links", "--account", "self", "--site", linksSite, "--hostname", hostname)
	}
	for host, sentence := range map[string]string{"test--links-shop.example.test": sandboxSentence, "www.links-shop.example": notServingSentence} {
		if out, said, err := emailLinks(host); err == nil || said != sentence {
			t.Errorf("email-links --hostname %s printed %v and %q, want the failure %q", host, out, said, sentence)
		}
	}
	// readinessNow is the readiness email-status prints for self.
	readinessNow := func() map[string]any {
		t.Helper()
		status, said, err := osDeploy("email-status", "--account", "self")
		if err != nil {
			t.Fatalf("email-status: %v: %s", err, said)
		}
		readiness, _ := status["readiness"].(map[string]any)
		return readiness
	}
	linksOf := func(readiness map[string]any) map[string]any {
		links, _ := readiness["links"].(map[string]any)
		return links
	}
	noLinks := map[string]any{"hostname": "", "siteId": "", "serving": false}
	if readiness := readinessNow(); !maps.Equal(linksOf(readiness), noLinks) || readiness["reason"] != connectSentence {
		t.Errorf("after the refused hosts, email-status printed the readiness %v, want the links %v and still %q", readiness, noLinks, connectSentence)
	}

	// 17. The site's production hostname is taken, and the same again saves
	// nothing. The row is stored with the account and the site canonical, by
	// the owner, and the instance finds it by the account in either spelling;
	// the owner's client does not read it.
	for _, saved := range []bool{true, false} {
		out, said, err := emailLinks("links-shop.example.test")
		if want := map[string]any{"accountId": "self", "siteId": linksSite, "hostname": "links-shop.example.test", "saved": saved}; err != nil || !maps.Equal(out, want) {
			t.Fatalf("email-links printed %v (%v %s), want %v", out, err, said, want)
		}
	}
	linksReader, err := memql.ContextAsInstance(ctx, "system:campaigns:links")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(linksReader)),
			call(t, "query emailLinksForAccount", map[string]any{"accountId": account}))
		if err != nil {
			t.Fatalf("emailLinksForAccount, with the account %s: %v", account, err)
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 || rows[0]["id"] != "v1:campaigns:emailLinks:self" || rows[0]["accountId"] != "v1:accounts:account:self" ||
			rows[0]["siteId"] != "v1:deployables:site:"+linksSite || rows[0]["hostname"] != "links-shop.example.test" ||
			memql.BareShortId(fmt.Sprint(rows[0]["ownerUserId"])) != memql.BareShortId(ownerID) {
			t.Errorf("emailLinksForAccount, with the account %s, read %v, want self's link host on links-shop, canonical, by the owner", account, rows)
		}
	}
	if rows, err := owner.queries.ExecuteNamed(ctx, "emailLinksForAccount", call(t, "query emailLinksForAccount", map[string]any{"accountId": "self"})); err == nil {
		t.Errorf("the owner read the link host through the client: %v", rows.Rows())
	}

	// 18. Once the binding is verified and live, as the sweep marks it, it is
	// taken, typed in any case and with a final dot, and stored canonical;
	// email-status shows it serving, beside step 15's key. Once the binding is
	// being removed it serves no more: email-status shows the host still
	// chosen and not serving, and email-links refuses it with its sentence.
	// The site's production hostname is then taken again, serving, for the
	// steps that follow.
	domains, err := memql.ContextAsInstance(ctx, "system:deployables:domains")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, mark := range []struct {
		mutation string
		args     map[string]any
	}{
		{"markCustomDomainVerified", map[string]any{"domainId": domainID, "verifiedAt": now, "lastCheckedAt": now}},
		{"markCustomDomainLive", map[string]any{"domainId": domainID, "issuedAt": now, "lastCheckedAt": now}},
	} {
		if _, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(domains), call(t, "mutation "+mark.mutation, mark.args)); err != nil {
			t.Fatalf("%s: %v", mark.mutation, err)
		}
	}
	set, said, err := emailLinks("WWW.Links-Shop.Example.")
	if want := map[string]any{"accountId": "self", "siteId": linksSite, "hostname": "www.links-shop.example", "saved": true}; err != nil || !maps.Equal(set, want) {
		t.Fatalf("email-links with the live binding printed %v (%v %s), want %v", set, err, said, want)
	}
	serving := map[string]any{"hostname": "www.links-shop.example", "siteId": linksSite, "serving": true}
	readiness = readinessNow()
	if linkKey, _ := readiness["linkKey"].(map[string]any); !maps.Equal(linksOf(readiness), serving) || linkKey["fingerprint"] != rotated["fingerprint"] {
		t.Errorf("with the live binding, email-status printed the readiness %v, want the links %v and step 15's key %v", readiness, serving, rotated["fingerprint"])
	}
	if removed := owner.mustRows(t, ctx, "removeCustomDomain", call(t, "mutation removeCustomDomain", map[string]any{"domainId": domainID})); len(removed) != 1 ||
		removed[0]["status"] != "removing" {
		t.Fatalf("removeCustomDomain answered %v", removed)
	}
	stopped := map[string]any{"hostname": "www.links-shop.example", "siteId": linksSite, "serving": false}
	if readiness := readinessNow(); !maps.Equal(linksOf(readiness), stopped) || readiness["ready"] != false {
		t.Errorf("with the binding being removed, email-status printed the readiness %v, want the links %v", readiness, stopped)
	}
	if out, said, err := emailLinks("www.links-shop.example"); err == nil || said != notServingSentence {
		t.Errorf("email-links with the binding being removed printed %v and %q, want the failure %q", out, said, notServingSentence)
	}
	if out, said, err := emailLinks("links-shop.example.test"); err != nil || out["saved"] != true {
		t.Fatalf("email-links back on the site's production hostname printed %v (%v %s), want it saved", out, err, said)
	}
	back := map[string]any{"hostname": "links-shop.example.test", "siteId": linksSite, "serving": true}
	if readiness := readinessNow(); !maps.Equal(linksOf(readiness), back) {
		t.Errorf("back on the site's production hostname, email-status printed the readiness %v, want the links %v", readiness, back)
	}

	// 19. A step's delivery row, written as a send writes it: on step 6's
	// borrowed authority, rec-1 joins step 5's audience, and a sent row is
	// recorded for the request newsletter-abcdefgh, rec-1, step 7's template
	// and step 4's sender. The guard admits it only when the id the mutation's
	// stamp derives from the request and the person is the one its permit
	// names, so a stamp that spelled the person otherwise would be denied.
	// The instance reads the row back by that id, with internal origin: in
	// self, and the owner's.
	const deliveryRequest, deliveryRowID = "newsletter-abcdefgh", "f050471c6208aae326b95e88789aaa908707842e0c548cab049d849479616bab"
	if err := front.AddRecipient(borrowed, "rec-1", "live-letters", "rec-1@example.test", "", "manual", "self", "subscribed", nil); err != nil {
		t.Fatalf("adding rec-1 on borrowed authority: %v", err)
	}
	sentTemplate, readable, err := worker.TemplateByID(ownerCtx, "live-welcome")
	if err != nil || !readable {
		t.Fatalf("step 7's template reads %+v %v %v", sentTemplate, readable, err)
	}
	if err := front.RecordDelivery(borrowed, campaigns.Delivery{
		RequestID: deliveryRequest, RecipientID: "rec-1", Email: "rec-1@example.test", AccountID: "self",
		TemplateID: "live-welcome", TemplateRevision: sentTemplate.Revision, SenderIdentityID: "live-news",
		Status: "sent", Attempts: 1, SentAt: time.Now(),
	}); err != nil {
		t.Fatalf("recording a step's delivery on borrowed authority: %v", err)
	}
	deliveryReader, err := memql.ContextAsInstance(ctx, "system:campaigns:deliveries")
	if err != nil {
		t.Fatal(err)
	}
	res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(deliveryReader)),
		call(t, "query providerDeliveryById", map[string]any{"deliveryId": deliveryRowID}))
	if err != nil {
		t.Fatalf("providerDeliveryById: %v", err)
	}
	if rows := memql.MaterializeRows(res); len(rows) != 1 || memql.BareShortId(fmt.Sprint(rows[0]["accountId"])) != "self" ||
		memql.BareShortId(fmt.Sprint(rows[0]["ownerUserId"])) != memql.BareShortId(ownerID) || rows[0]["status"] != "sent" ||
		rows[0]["requestId"] != deliveryRequest {
		t.Errorf("providerDeliveryById read %v, want rec-1's sent row in self, the owner's", rows)
	}

	// 20. A send receipt is the sending code's alone: the owner's client
	// cannot write one, nor can code on the API node with internal origin and
	// no permit, and the owner's client cannot read one. Nothing is stored.
	forgedReceipt := strings.Repeat("ab", 32)
	forged := map[string]any{"receiptId": forgedReceipt, "accountId": "v1:accounts:account:self", "fingerprint": "forged",
		"status": "complete", "result": map[string]any{"sent": true}, "versionTime": time.Now().UTC().Format(time.RFC3339Nano)}
	if _, err := owner.queries.ExecuteNamed(ctx, "recordCampaignSingleSend", call(t, "mutation recordCampaignSingleSend", forged)); err == nil {
		t.Error("the owner's client wrote a send receipt")
	}
	if _, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(ownerCtx), call(t, "mutation recordCampaignSingleSend", forged)); err == nil ||
		!strings.Contains(err.Error(), "write refused by the concept's guard") {
		t.Errorf("code on the API node wrote a send receipt with internal origin and no permit: %v", err)
	}
	if rows, err := owner.queries.ExecuteNamed(ctx, "campaignSingleSendById", call(t, "query campaignSingleSendById", map[string]any{"receiptId": forgedReceipt})); err == nil {
		t.Errorf("the owner's client read a send receipt: %v", rows.Rows())
	}
	if n := versions("v1:campaigns:singleSendReceipt:" + forgedReceipt); n != 0 {
		t.Errorf("the refused send receipt is stored: %d versions", n)
	}
}

// campaignsRevisionAfter reports whether the revision later is newer than
// earlier, both as a receipt and the Store write them.
func campaignsRevisionAfter(later, earlier string) bool {
	a, errA := time.Parse(time.RFC3339Nano, later)
	b, errB := time.Parse(time.RFC3339Nano, earlier)
	return errA == nil && errB == nil && a.After(b)
}
