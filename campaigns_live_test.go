//go:build live

package main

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
// transactional template is refused.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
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
	on := setState("activate", journeyRevision)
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
}

// campaignsRevisionAfter reports whether the revision later is newer than
// earlier, both as a receipt and the Store write them.
func campaignsRevisionAfter(later, earlier string) bool {
	a, errA := time.Parse(time.RFC3339Nano, later)
	b, errB := time.Parse(time.RFC3339Nano, earlier)
	return errA == nil && errB == nil && a.After(b)
}
