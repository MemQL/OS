//go:build live

package live

// wholesale_notice_live_test.go -- a store's team is told of each wholesale
// application, by one email, on a fresh instance whose Azure resource is a
// fake. Two nodes run the pass at once every time, and two take the posts. An
// application that waited, one posted twice, one made again after a rejection,
// one of a day Azure is out of reach, refuses or goes quiet, and one posted
// after the organization is somebody else's each bring the team one email. The
// applicant gets none, and nor does another store's team.

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/wholesale"
	"github.com/uptrace/bun/driver/pgdriver"
)

// What becomes of a message posted to the fake Azure resource.
const (
	azureTakes     int32 = iota
	azureUnreached       // no connection to it is made
	azureRefuses         // it answers 400 and keeps nothing
	azureQuiet           // it keeps the message, and its answer is lost
	azureFails           // it takes the message, and cannot process it
)

// noticeACS is endToEndACS with days on which a POST does not go well.
type noticeACS struct {
	*endToEndACS
	nobody http.RoundTripper // a network on which nobody listens
	day    atomic.Int32
	failed sync.Map // the operations it could not process
}

func (f *noticeACS) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != liveACSHost || r.Method != http.MethodPost {
		operation := strings.TrimPrefix(r.URL.Path, "/emails/operations/")
		if _, failed := f.failed.Load(operation); failed && r.URL.Host == liveACSHost {
			return fakeAnswer(r, http.StatusOK, fmt.Sprintf(`{"id":%q,"status":"Failed"}`, operation)), nil
		}
		return f.endToEndACS.RoundTrip(r)
	}
	switch f.day.Load() {
	case azureUnreached:
		return f.nobody.RoundTrip(r)
	case azureRefuses:
		return fakeAnswer(r, http.StatusBadRequest, `{"error":{"code":"BadRequest"}}`), nil
	case azureQuiet:
		if _, err := f.endToEndACS.RoundTrip(r); err != nil {
			return nil, err
		}
		return nil, errors.New("the answer to the POST was lost")
	case azureFails:
		f.failed.Store(r.Header.Get("Operation-Id"), true)
	}
	return f.endToEndACS.RoundTrip(r)
}

func TestWholesaleNoticeLive(t *testing.T) { eachWay(t, testWholesaleNoticeLive) }

func testWholesaleNoticeLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()

	// A fresh instance: its sign-in and API nodes and two sites nodes. No
	// workbench runs before step 9: until then only the test runs the pass.
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	nobodyThere := sourceAddress(t)
	acs := &noticeACS{endToEndACS: &endToEndACS{key: key, next: http.DefaultTransport},
		nobody: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, nobodyThere)
		}}}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	for name, value := range map[string]string{
		"MEMQL_DATABASE_DSN":                  dbtest.EmptyDatabase(t, "wholesale notices"),
		"MEMQL_FILE_STORAGE_DIR":              t.TempDir(),
		"MEMQL_DOMAIN":                        "example.test",
		"MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin,
		"MEMQL_SHOPPER_FORM_RATE_PER_MINUTE":  "100", // the steps post more often than one client may by default
		"MEMQL_GENERATED_CHANGES":             "on",  // a merchant may record a decision
		secret.EnvMasterKey:                   hex.EncodeToString(master),
	} {
		t.Setenv(name, value)
	}
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	nodeA, publicA, _ := startSourceTestNode(t, ctx, "sites")
	_, publicB := startNewsletterSitesNode(t, ctx, "source-test-sites-b")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)

	// A person of the organization who may decide on its applications.
	merchant := enrol(t, ctx, signIn, owner, "user")
	if !auth.PlacesDecide() {
		for _, part := range []struct{ verb, resource string }{{"read", "app:wholesale"}, {"read", "data"}, {"create", "data"}, {"execute", "app:deployables/wholesale"}} {
			owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": "user-one",
				"verb": part.verb, "resourceType": part.resource, "effect": "allow"}))
		}
	}
	joins(t, ctx, owner, "user-one", "wholesale/decide")
	merchant.signIn(t, ctx, signIn, "merchant")
	merchant.connect(t, ctx, api)

	// Two shops, each with a store of its own.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const shop, otherShop = "notice-shop", "other-shop"
	hostOf := func(site string) string { return site + ".example.test" }
	for _, site := range []string{shop, otherShop} {
		bundle, err := sites.UploadBundle(ctx, files, site, map[string][]byte{"index.html": []byte("shop")})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name string
			args map[string]any
		}{
			{"createSite", map[string]any{"siteId": site, "hostname": hostOf(site), "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"}},
			{"createStore", map[string]any{"storeId": site + "-store", "domain": site + "-store.example.test"}},
			{"updateSiteStoreBinding", map[string]any{"siteId": site, "storeId": site + "-store"}},
			{"updateSiteShopperForms", map[string]any{"siteId": site, "shopperForms": true}},
		} {
			owner.mustRows(t, ctx, c.name, call(t, "mutation "+c.name, c.args))
		}
	}

	// deploy runs os-deploy as the owner, with env added.
	deploy := func(env []string, args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = append([]string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token}, env...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("os-deploy %s: %v: %s", args[0], err, stderr.String())
		}
		var out map[string]any
		mustJSON(t, stdout.Bytes(), &out)
		return out
	}
	settings := func(site string, more ...string) map[string]any {
		t.Helper()
		return deploy(nil, append([]string{"wholesale-settings", "--site", site, "--store", site + "-store", "--applications", "open"}, more...)...)
	}

	// What the visitors post, and what the instance holds of it, read in the
	// node as the instance and fresh.
	const taxID, notes = "98-7654321", "Two shops and a stall."
	appliesAt := func(step, public, site, address string) {
		t.Helper()
		form := url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {address}, "taxId": {taxID}, "notes": {notes}}
		a := askSite(t, ctx, public, hostOf(site), http.MethodPost, "/_memql/forms/wholesale/application", form.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + hostOf(site)})
		if a.code != http.StatusSeeOther || a.header.Get("Location") != "/wholesale/thank-you" {
			t.Errorf("%s: the application of %s answered %d to %q", step, address, a.code, a.header.Get("Location"))
		}
	}
	applies := func(step, public, address string) {
		t.Helper()
		appliesAt(step, public, shop, address)
	}
	instance, err := memql.ContextAsInstance(ctx, "system:wholesale-notice-test")
	if err != nil {
		t.Fatal(err)
	}
	fields := func(row map[string]any) map[string]any {
		if payload, ok := row["payload"].(map[string]any); ok {
			return payload
		}
		return row
	}
	held := func(concept string) map[string]map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(instance), "concept=="+concept)
		if err != nil {
			t.Fatalf("read the %s rows: %v", concept, err)
		}
		rows := map[string]map[string]any{}
		for _, row := range memql.MaterializeRows(res) {
			if id := fmt.Sprint(row["id"]); strings.HasPrefix(id, concept+":") && row["deleted"] != true {
				rows[memql.BareShortId(id)] = fields(row)
			}
		}
		return rows
	}
	// applicationsOf are the applications held for an address, the oldest first.
	applicationsOf := func(step, address string, want int) []string {
		t.Helper()
		rows := held("v1:wholesale:application")
		var ids []string
		for id, row := range rows {
			if row["applicantEmail"] == address {
				ids = append(ids, id)
			}
		}
		if len(ids) != want {
			t.Fatalf("%s: %d applications are held for %s, want %d", step, len(ids), address, want)
		}
		slices.SortFunc(ids, func(a, b string) int {
			return strings.Compare(fmt.Sprint(rows[a]["submittedAt"]), fmt.Sprint(rows[b]["submittedAt"]))
		})
		return ids
	}
	rejects := func(id string) {
		t.Helper()
		merchant.mustRows(t, ctx, "wholesaleRecordDecision", call(t, "builtin wholesaleRecordDecision", map[string]any{"applicationId": id, "transition": "reject"}))
	}

	// passes runs the pass on two nodes at once, as two schedules would after
	// the lease has moved, or on the one named.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "wholesale-notices-schedule"))
	passes := func(step string, on ...*app.Node) {
		t.Helper()
		if len(on) == 0 {
			on = []*app.Node{bff, nodeA}
		}
		errs := make([]error, len(on))
		var wg sync.WaitGroup
		for i, node := range on {
			wg.Go(func() {
				res, err := node.Engine().Execute(schedule, "builtin wholesaleNotifyTeam()")
				if err != nil {
					errs[i] = err
				} else if rows := memql.MaterializeRows(res); len(rows) != 1 || fmt.Sprint(fields(rows[0])["failed"]) != "0" {
					errs[i] = fmt.Errorf("the pass answered %v", rows)
				}
			})
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("%s: the passes: %v", step, err)
		}
	}
	// due moves the time to look at an application's notice again to now.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	due := func(application string) {
		t.Helper()
		done, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = jsonb_set(payload, '{nextLookAt}', to_jsonb($2::text)) WHERE id = $1`,
			"v1:wholesale:applicationNotice:"+application+"-received", time.Now().UTC().Add(-time.Second).Format("2006-01-02T15:04:05.000000000Z07:00"))
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := done.RowsAffected(); n == 0 {
			t.Fatalf("no notice of %s is held", application)
		}
	}
	stands := func(step, application, status, reason string) {
		t.Helper()
		row := held("v1:wholesale:applicationNotice")[application+"-received"]
		if got, _ := row["status"].(string); got != status {
			t.Fatalf("%s: the notice of %s is %q (%v), want %q", step, application, got, row["reason"], status)
		}
		if got, _ := row["reason"].(string); got != reason {
			t.Fatalf("%s: the notice of %s is %s for %q, want %q", step, application, status, got, reason)
		}
	}
	// hears asserts the emails the team has had: those it had, and one more for
	// each of these applicants, in order.
	const sender = "shop@example.test"
	team, heard := "team@example.test", []string(nil)
	applicantOf := func(m sentMail) string {
		_, rest, _ := strings.Cut(m.Text, "\nEmail: ")
		address, _, _ := strings.Cut(rest, "\n")
		return address
	}
	hears := func(step string, more ...string) {
		t.Helper()
		heard = append(heard, more...)
		var got []string
		for _, m := range acs.sent(team) {
			got = append(got, applicantOf(m))
		}
		if !slices.Equal(got, heard) {
			t.Fatalf("%s: the team was told of %v, want %v", step, got, heard)
		}
	}

	// 1. (Nobody to tell.) The store takes applications, with a sealed field
	// and a plain one of its own, and names no team. Two people apply, and the
	// merchant rejects one of them. The passes tell nobody and record nothing.
	declared := filepath.Join(t.TempDir(), "fields.json")
	if err := os.WriteFile(declared, []byte(`[{"name": "taxId", "maxLength": 20, "sealed": true}, {"name": "notes", "maxLength": 400}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := settings(shop, "--fields", declared); out["teamEmail"] != "" || out["teamSenderId"] != "" {
		t.Fatalf("step 1: wholesale-settings printed %v, want no team", out)
	}
	applies("step 1", publicA, "decided@example.test")
	applies("step 1", publicB, "waiting@example.test")
	decided, waiting := applicationsOf("step 1", "decided@example.test", 1)[0], applicationsOf("step 1", "waiting@example.test", 1)[0]
	rejects(decided)
	passes("step 1")
	hears("step 1")
	if rows := held("v1:wholesale:applicationNotice"); len(rows) != 0 {
		t.Fatalf("step 1: %d notices are held with nobody to tell", len(rows))
	}

	// 2. (Those who waited.) The owner connects Azure, applies a sender and
	// names the team. The application that waited is told of, once, by an email
	// that says who applied and nothing of the store's own fields; the decided
	// one is not. More passes send nothing.
	if out := deploy([]string{"MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}, "email-connection", "--endpoint", "https://"+liveACSHost); out["status"] != "connected" {
		t.Fatalf("email-connection printed %v", out)
	}
	program := t.TempDir()
	if err := os.WriteFile(filepath.Join(program, "senders.json"), []byte(`[{"slug": "shop", "address": "`+sender+`", "fromName": "Example Shop"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	senderID := ""
	for _, item := range deploy(nil, "email-apply", "--account", "self", "--dir", program)["items"].([]any) {
		senderID = fmt.Sprint(item.(map[string]any)["id"])
	}
	if out := settings(shop, "--team-email", team, "--team-sender", senderID); out["teamEmail"] != team || out["teamSenderId"] != senderID || len(out["fields"].([]any)) != 2 {
		t.Fatalf("step 2: wholesale-settings printed %v, want the team, sender %s and the two fields kept", out, senderID)
	}
	passes("step 2")
	hears("step 2", "waiting@example.test")
	stands("step 2", waiting, "sent", "")
	stands("step 2", decided, "notNeeded", "")
	if m := acs.sent(team)[0]; m.From != sender || m.Subject != "A new wholesale application" || m.HTML != "" ||
		!strings.Contains(m.Text, "\nCompany: Example Co\nName: Ada Example\nEmail: waiting@example.test\nApplied: "+time.Now().UTC().Format("2 January 2006")) ||
		!strings.Contains(m.Text, "\nApplication: "+waiting+"\n") || strings.Contains(m.Text, taxID) || strings.Contains(m.Text, notes) {
		t.Fatalf("step 2: the team was sent %+v", m)
	}
	due(waiting)
	passes("step 2, again")
	hears("step 2, again")

	// 3. (Two posts at once.) One person's two posts reach two nodes at the
	// same moment: both are thanked, one application is held, and the team is
	// told once. Nothing can be written until one post waits for the other, so
	// two that did not take turns would each have seen no application.
	writes, err := db.BeginTx(ctx, nil)
	if err == nil {
		_, err = writes.ExecContext(ctx, `LOCK TABLE "MemoryNodes" IN SHARE MODE`)
	}
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, public := range []string{publicA, publicB} {
		wg.Go(func() { applies("step 3", public, []string{"twice@example.test", " Twice@Example.TEST "}[i]) })
	}
	waits := 0 // on the engine's write gate, whose locks have this class; for less time than a write may take
	for deadline := time.Now().Add(8 * time.Second); waits == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		err = errors.Join(err, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = 1296387409 AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waits))
	}
	if err := errors.Join(err, writes.Rollback()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if waits == 0 {
		t.Fatal("step 3: neither of two posts at once waited for the other")
	}
	twice := ""
	for id, row := range held("v1:wholesale:application") {
		if strings.EqualFold(fmt.Sprint(row["applicantEmail"]), "twice@example.test") {
			if twice != "" {
				t.Fatal("step 3: two posts at once made two applications")
			}
			twice = id
		}
	}
	passes("step 3")
	if n := len(acs.sent(team)); n != 2 {
		t.Fatalf("step 3: the team has %d emails, want one more", n)
	}
	heard = append(heard, applicantOf(acs.sent(team)[1]))
	stands("step 3", twice, "sent", "")

	// 4. (Again.) The same address applies again: thanked, nothing written and
	// nobody told. Once the merchant has rejected the application, it applies
	// again, and the team is told of the new one.
	applies("step 4", publicB, "waiting@example.test")
	applicationsOf("step 4", "waiting@example.test", 1)
	passes("step 4")
	hears("step 4")
	rejects(waiting)
	applies("step 4", publicB, "waiting@example.test")
	again := applicationsOf("step 4", "waiting@example.test", 2)[1]
	passes("step 4, after the rejection")
	hears("step 4, after the rejection", "waiting@example.test")
	stands("step 4", again, "sent", "")

	// 5. (Azure's bad days.) Out of reach, then refusing: each application is
	// safe, its notice says why it is held, and the team is told once Azure
	// takes mail again and the time to look again has come, not before.
	for _, bad := range []struct {
		day             int32
		address, reason string
	}{{azureUnreached, "outage@example.test", "unavailable"}, {azureRefuses, "refused@example.test", "refused"}} {
		acs.day.Store(bad.day)
		applies("step 5", publicA, bad.address)
		id := applicationsOf("step 5", bad.address, 1)[0]
		passes("step 5, " + bad.reason)
		hears("step 5, " + bad.reason)
		stands("step 5", id, "held", bad.reason)
		acs.day.Store(azureTakes)
		passes("step 5, not due")
		hears("step 5, not due")
		due(id)
		passes("step 5, due")
		hears("step 5, due", bad.address)
		stands("step 5", id, "sent", "")
	}

	// 6. (A lost answer, and a lost email.) Azure takes an email and its answer
	// is lost: the notice may have gone, and is not sent again. It takes another
	// and cannot process it. The email app's own sweep asks Azure what became of
	// them: the first is then known as sent, and the second is sent once more.
	acs.day.Store(azureFails)
	applies("step 6", publicA, "broken@example.test")
	broken := applicationsOf("step 6", "broken@example.test", 1)[0]
	passes("step 6, to fail")
	hears("step 6, to fail", "broken@example.test")
	stands("step 6", broken, "sent", "")
	acs.day.Store(azureQuiet)
	applies("step 6", publicB, "quiet@example.test")
	quiet := applicationsOf("step 6", "quiet@example.test", 1)[0]
	passes("step 6")
	hears("step 6", "quiet@example.test") // the fake kept it
	stands("step 6", quiet, "unknown", "")
	acs.day.Store(azureTakes)
	due(quiet)
	passes("step 6, in doubt")
	stands("step 6, in doubt", quiet, "unknown", "")
	is := func(application, status string) bool {
		return held("v1:wholesale:applicationNotice")[application+"-received"]["status"] == status
	}
	for deadline := time.Now().Add(time.Minute); is(quiet, "unknown") || is(broken, "sent"); time.Sleep(2 * time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("step 6: a minute on, nobody knows what became of the two emails")
		}
		if _, err := bff.Engine().Execute(schedule, "builtin emailOperationSweep()"); err != nil {
			t.Fatal(err)
		}
		for application, before := range map[string]string{quiet: "unknown", broken: "sent"} {
			if is(application, before) {
				due(application)
			}
		}
		passes("step 6, asked")
	}
	hears("step 6, asked")
	stands("step 6, asked", quiet, "sent", "")
	stands("step 6, asked", broken, "held", "unprocessed")
	due(broken)
	passes("step 6, once more")
	hears("step 6, once more", "broken@example.test")
	stands("step 6, once more", broken, "sent", "unprocessed")

	// 7. (Azure's reports.) One email is reported delivered and one bounced:
	// the notices say so, and the owner's commands print it.
	const bearer, subscription = "live-notice-bearer-0123456789abcdefghijk", "live-notices"
	const topic = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
	if out := deploy([]string{"MEMQL_ACS_FEEDBACK_SECRET=" + bearer}, "email-feedback", "--account", "self", "--subscription", subscription, "--topic", topic); out["status"] != "set" {
		t.Fatalf("email-feedback printed %v", out)
	}
	home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
	if err != nil || home.Hostname() == "" {
		t.Fatalf("the interface's host is not known: %v", err)
	}
	reports := func(application, status string) {
		t.Helper()
		acs.mu.Lock()
		message := acs.operations[slices.IndexFunc(acs.mail, func(m sentMail) bool { return strings.Contains(m.Text, "\nApplication: "+application+"\n") })]
		acs.mu.Unlock()
		at := time.Now().UTC().Truncate(time.Millisecond)
		body, err := json.Marshal([]map[string]any{{"id": "live-" + application, "topic": topic, "eventType": "Microsoft.Communication.EmailDeliveryReportReceived", "eventTime": at,
			"data": map[string]any{"sender": sender, "recipient": team, "messageId": message, "status": status, "deliveryAttemptTimeStamp": at}}})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+publicA+email.FeedbackPath, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = home.Hostname()
		for name, value := range map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + bearer, "X-Memql-Email-Account": "self",
			"Aeg-Subscription-Name": subscription, "Aeg-Event-Type": "Notification"} {
			req.Header.Set(name, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if answer, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("step 7: the %s report answered %d %q", status, resp.StatusCode, answer)
		}
		due(application)
	}
	reports(waiting, "Delivered")
	reports(again, "Bounced")
	passes("step 7")
	hears("step 7")
	stands("step 7", waiting, "delivered", "")
	stands("step 7", again, "undelivered", "bounced")
	if out := deploy(nil, "wholesale-application", "--id", again); fmt.Sprint(out["notice"].(map[string]any)["status"], out["notice"].(map[string]any)["reason"]) != "undeliveredbounced" {
		t.Fatalf("step 7: wholesale-application printed the notice %v", out["notice"])
	}
	listed := map[string]any{}
	for _, item := range deploy(nil, "wholesale-applications", "--site", shop, "--store", shop+"-store")["applications"].([]any) {
		one := item.(map[string]any)
		listed[fmt.Sprint(one["applicationId"])] = one["notice"].(map[string]any)["status"]
	}
	if len(listed) != 8 || listed[decided] != "notNeeded" || listed[waiting] != "delivered" || listed[again] != "undelivered" || listed[quiet] != "sent" {
		t.Fatalf("step 7: wholesale-applications printed the notices %v", listed)
	}

	// 8. (The way back, and another store.) One notice is held back when the
	// address is cleared, and one more person applies then: both applications are
	// saved and nobody is told. The other store's team hears of its own
	// applicant, who has an open application at the first store too, and nothing
	// of the first store's. Then the store names another address: that one is told
	// of both, by one email a pass and in their order, and the first one of
	// nothing more.
	acs.day.Store(azureRefuses)
	applies("step 8", publicA, "between@example.test")
	between := applicationsOf("step 8", "between@example.test", 1)[0]
	passes("step 8")
	acs.day.Store(azureTakes)
	if out := settings(shop, "--team-email", "none"); out["teamEmail"] != "" || out["teamSenderId"] != "" {
		t.Fatalf("step 8: wholesale-settings printed %v, want no team", out)
	}
	applies("step 8", publicB, "cleared@example.test")
	applicationsOf("step 8", "cleared@example.test", 1)
	const otherTeam = "others@example.test"
	settings(otherShop, "--team-email", otherTeam, "--team-sender", senderID)
	appliesAt("step 8", publicA, otherShop, "quiet@example.test")
	due(between)
	passes("step 8, cleared")
	hears("step 8, cleared")
	firstTeam, told := team, len(heard)
	team, heard = "desk@example.test", nil
	settings(shop, "--team-email", team, "--team-sender", senderID)
	passes("step 8, set again", bff)
	hears("step 8, set again", "between@example.test")
	passes("step 8, the next", nodeA)
	hears("step 8, the next", "cleared@example.test")
	if n := len(acs.sent(firstTeam)); n != told {
		t.Fatalf("step 8: the first address has %d emails, want the %d it had", n, told)
	}
	if mail := acs.sent(otherTeam); len(mail) != 1 || applicantOf(mail[0]) != "quiet@example.test" {
		t.Fatalf("step 8: the other store's team was sent %+v, want one email about its own applicant", mail)
	}

	// 9. (The schedule, and another owner.) The owner hands the organization to
	// somebody else. A workbench starts, and somebody applies: with no pass
	// from the test, the schedule tells the team, once, and more passes send
	// nothing. Only the schedule runs the pass.
	hosted := separateOwnerRoles(t, ctx, "https://"+liveACSHost)
	owner.signIn(t, ctx, hosted, "owners")
	owner.connect(t, ctx, api)
	const nextOwner = "next@example.test"
	next := &livePerson{passkey: newPasskey(t, liveOrigin)}
	handOver(t, ctx, hosted, owner, next, nextOwner, "Next Owner", func() string {
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if letters := acs.sent(nextOwner); len(letters) > 0 {
				return letters[0].Text
			}
		}
		return ""
	})
	first := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]
	if auth.PlacesDecide() {
		owner = next // there is one Owner
	}
	owner.signIn(t, ctx, hosted, "owners")
	owner.connect(t, ctx, api)
	if organization := owner.mustRows(t, ctx, "clientAccountById", call(t, "query clientAccountById", map[string]any{"accountId": "v1:accounts:account:self"}))[0]; organization["ownerUserId"] == nil || organization["ownerUserId"] == first {
		t.Fatalf("step 9: the organization was not handed over: %v", organization)
	}
	startSourceTestNode(t, ctx, "workbench")
	applies("step 9", publicB, "handed@example.test")
	for deadline := time.Now().Add(3 * time.Minute); len(acs.sent(team)) == len(heard); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("step 9: three minutes on, the schedule has not told the team")
		}
	}
	passes("step 9")
	hears("step 9", "handed@example.test")
	_, err = owner.queries.ExecuteNamed(ctx, "wholesaleNotifyTeam", call(t, "builtin wholesaleNotifyTeam", nil))
	var refusal *client.QueryError
	if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || refusal.ProtocolCode != "capability_not_held" {
		t.Errorf("step 9: the owner's call of the pass answered %v, want PermissionDenied capability_not_held", err)
	}

	// Nobody but the two teams and the next owner was sent anything. The nodes'
	// logs have one line for a person per notice that needs one, and nothing
	// that was typed into the form.
	acs.mu.Lock()
	mail := slices.Clone(acs.mail)
	acs.mu.Unlock()
	for _, m := range mail {
		if !slices.Contains([]string{firstTeam, team, otherTeam, nextOwner}, m.To) {
			t.Errorf("an email %q went to somebody else", m.Subject)
		}
	}
	lines := map[string]int{}
	for _, path := range nodeLogPaths(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			for _, typed := range []string{taxID, notes, "Ada Example", "Example Co", "waiting@", "twice@", "outage@", "refused@", "broken@", "quiet@", "between@", "cleared@", "handed@", firstTeam, team, otherTeam} {
				if strings.Contains(line, typed) {
					t.Errorf("a node logged %q: %s", typed, line)
				}
			}
			var record map[string]any
			if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == wholesale.NoticeNotSentLine {
				lines[fmt.Sprint(record["status"], " ", record["reason"])]++
			}
		}
	}
	if fmt.Sprint(lines) != "map[held refused:2 undelivered bounced:1]" {
		t.Errorf("the lines for a person are %v, want one for each refused email and one for the bounced one", lines)
	}
}
