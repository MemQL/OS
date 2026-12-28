//go:build live

package live

// newsletters_live_test.go -- an organization's newsletters by command, on a
// fresh instance whose ACS resource is a fake: the test email, the list and
// where each person stands, one newsletter shown, confirmed, sent once by two
// nodes that sweep at once, judged again for each person and read back with
// what the provider reported of it; a second one stopped and gone on with, and
// a third cancelled; and a person added by hand, who is asked and confirms. A
// Viewer of the instance, who works for the organization, does it all once
// granted the campaigns parts, and none of it before.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	identitypkg "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/email"
)

func TestNewslettersLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "newsletters"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	// Ten at once on each node: what the test sends waits for nothing.
	t.Setenv("MEMQL_CAMPAIGNS_NEWSLETTER_RATE_PER_HOUR", "600")
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	other, sitesAddress, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner, viewer}}
	as := func(person *livePerson, args ...string) map[string]any {
		t.Helper()
		out, said, err := nl.osDeploy(t, ctx, person, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, said)
		}
		return out
	}
	deploy := func(args ...string) map[string]any { t.Helper(); return as(owner, args...) }
	refused := func(person *livePerson, want string, args ...string) {
		t.Helper()
		out, said, err := nl.osDeploy(t, ctx, person, args...)
		if err == nil || !strings.Contains(said, want) {
			t.Fatalf("os-deploy %s printed %v, %v %q, want refused with %q", args[0], out, err, said, want)
		}
	}
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}

	// 1. The connection, the link key, a site whose host the links open on, a
	// sender, a list, two emails and an automation that is on.
	connect := exec.CommandContext(ctx, binary, "email-connection", "--endpoint", "https://"+liveACSHost)
	connect.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}
	if out, err := connect.CombinedOutput(); err != nil {
		t.Fatalf("email-connection: %v: %s", err, out)
	}
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := sites.UploadBundle(ctx, files, "shop", map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	const host = "shop.example.test"
	mutate("createSite", map[string]any{"siteId": "shop", "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"})
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	write("senders.json", `[{"slug": "news", "address": "news@shop.example.test", "fromName": "Shop News"}]`)
	write("audiences.json", `[{"slug": "news", "name": "News", "confirmation": "none"}, {"slug": "club", "name": "Club", "confirmation": "required"}]`)
	for slug, subject := range map[string]string{"december": "December", "january": "January", "february": "February", "march": "March", "welcome": "Welcome"} {
		write("templates/"+slug+".json", `{"name": "`+subject+`", "subject": "`+subject+` news", "status": "ready"}`)
		write("templates/"+slug+".txt", subject+" for {{displayName}}.\n\nLeave the list: {{unsubscribeUrl}}\n")
	}
	write("journeys/welcome.json", `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)
	write("templates/confirm.json", `{"name": "Confirm", "subject": "Please confirm", "status": "ready"}`)
	write("templates/confirm.txt", "Confirm: {{confirmUrl}}\n\nLeave the list: {{unsubscribeUrl}}\n")
	write("journeys/club.json", `{"name": "Club", "trigger": {"kind": "joined", "audience": "club"}, "steps": [{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"}]}`)
	ids := map[string]string{}
	applied := func() {
		t.Helper()
		items, _ := deploy("email-apply", "--account", "self", "--dir", dir)["items"].([]any)
		for _, item := range items {
			f, _ := item.(map[string]any)
			ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
		}
	}
	applied()
	news, sender, december, january := ids["audience news"], ids["sender news"], ids["template december"], ids["template january"]

	// 2. The people: ada, ben, cam and gus confirmed; dan did not have to;
	// eve has not yet; fay confirmed and complained.
	ownerCtx := auth.ContextWithCallAccount(nl.ownerContext(ctx), "self")
	front := campaigns.NewStore(bff.Engine())
	address := func(name string) string { return name + "@example.test" }
	joins := func(name, status string, confirmed bool) {
		t.Helper()
		if err := front.AddRecipient(ownerCtx, name, news, address(name), "", "manual", "self", status, nil); err != nil {
			t.Fatalf("adding %s: %v", name, err)
		}
		if confirmed {
			if err := front.ConfirmRecipient(ownerCtx, name, time.Now()); err != nil {
				t.Fatalf("confirming %s: %v", name, err)
			}
		}
	}
	for _, name := range []string{"ada", "ben", "cam", "gus", "fay"} {
		joins(name, "subscribed", true)
	}
	joins("dan", "subscribed", false)
	joins("eve", "pending", false)
	if err := front.RecordOrganizationSuppression(ctx, "self", campaigns.EmailDigest(address("fay")), "complaint", "example.test", ""); err != nil {
		t.Fatalf("fay's complaint: %v", err)
	}

	// The sweep of both nodes at once, as two nodes' schedules would.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-journeys-schedule"))
	sweep := func() {
		t.Helper()
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, node := range []*app.Node{bff, other} {
			wg.Go(func() { _, errs[i] = node.Engine().Execute(schedule, "builtin campaignJourneySweep()") })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("the sweeps: %v", err)
		}
	}
	mailed := func(subject string) []string {
		acs.mu.Lock()
		defer acs.mu.Unlock()
		var to []string
		for _, m := range acs.mail {
			if m.Subject == subject {
				to = append(to, strings.TrimSuffix(m.To, "@example.test"))
			}
		}
		slices.Sort(to)
		return to
	}

	// 3. Before the instance can make its links nothing is sent, and it says
	// why.
	shown := []string{"newsletter-send", "--template", december, "--audience", news, "--sender", sender}
	refused(owner, "link key", shown...)
	deploy("email-link-key")
	deploy("email-links", "--account", "self", "--site", "shop", "--hostname", host)

	// 4. The list, counted, read and written to a file its owner alone reads.
	count := deploy("email-people", "--audience", news, "--count")
	counts, _ := count["counts"].(map[string]any)
	if fmt.Sprint(count["total"]) != "7" || fmt.Sprint(counts["confirmed"]) != "4" || fmt.Sprint(counts["unconfirmed"]) != "1" ||
		fmt.Sprint(counts["pending"]) != "1" || fmt.Sprint(counts["blocked"]) != "1" {
		t.Fatalf("email-people --count printed %v", count)
	}
	if out := deploy("email-people", "--audience", news, "--stands", "blocked"); len(out["people"].([]any)) != 1 || out["people"].([]any)[0].(map[string]any)["email"] != address("fay") {
		t.Fatalf("the blocked are %v, want fay", out)
	}
	export := filepath.Join(t.TempDir(), "people.jsonl")
	if out := deploy("email-people", "--audience", news, "--file", export); fmt.Sprint(out["written"]) != "7" {
		t.Fatalf("the export printed %v", out)
	}
	if info, err := os.Stat(export); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the export is %v, %v, want it 0600", info, err)
	}

	// 5. The email to oneself.
	if out := deploy("email-test", "--template", december, "--sender", sender, "--to", address("me")); out["subject"] != "[Test] December news" {
		t.Fatalf("email-test printed %v", out)
	}
	if got := acs.sent(address("me")); len(got) != 1 || strings.Contains(got[0].Text, "{{") {
		t.Fatalf("the test email is %v", got)
	}

	// 6. The newsletter is shown and nothing goes; one more person makes what
	// was shown void.
	first := deploy(shown...)
	if first["status"] != "not started" || fmt.Sprint(first["people"]) != "4" || first["sender"] != "Shop News <news@shop.example.test>" || first["subject"] != "December news" {
		t.Fatalf("newsletter-send printed %v", first)
	}
	look := exec.CommandContext(ctx, binary, shown...)
	look.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token}
	if printed, err := look.Output(); err != nil || !strings.Contains(string(printed), "Shop News <news@shop.example.test>") {
		t.Errorf("who it goes out as is printed as %s (%v), want it as it is written", printed, err)
	}
	joins("hal", "subscribed", true)
	refused(owner, "no longer what you confirmed", append(slices.Clone(shown), "--confirm", fmt.Sprint(first["confirm"]))...)
	second := deploy(shown...)
	if fmt.Sprint(second["people"]) != "5" || second["confirm"] == first["confirm"] {
		t.Fatalf("with hal, newsletter-send printed %v", second)
	}
	sweep()
	if got := mailed("December news"); len(got) != 0 {
		t.Fatalf("before it was confirmed it went to %v", got)
	}

	// 7. Confirmed, it starts, once, however often the command is run. gus
	// leaves before their email goes. The email saved again since is not what
	// goes out.
	started := deploy(append(slices.Clone(shown), "--confirm", fmt.Sprint(second["confirm"]))...)
	id := fmt.Sprint(started["journeyId"])
	if started["status"] != "sending" || fmt.Sprint(started["people"]) != "5" {
		t.Fatalf("confirmed, newsletter-send printed %v", started)
	}
	if out := deploy("newsletter-status", "--id", id); out["status"] != "sending" || fmt.Sprint(out["waiting"]) != "5" || fmt.Sprint(out["sent"]) != "0" {
		t.Fatalf("started, newsletter-status printed %v", out)
	}
	if err := front.SetRecipientSubscription(ownerCtx, "gus", "unsubscribed", time.Now()); err != nil {
		t.Fatal(err)
	}
	write("templates/december.txt", "Rewritten.\n\nLeave the list: {{unsubscribeUrl}}\n")
	applied()
	for range 3 {
		sweep()
		if out := deploy(append(slices.Clone(shown), "--confirm", fmt.Sprint(second["confirm"]))...); out["again"] != true || out["journeyId"] != id {
			t.Fatalf("run again, newsletter-send printed %v", out)
		}
	}
	if got := mailed("December news"); !slices.Equal(got, []string{"ada", "ben", "cam", "hal"}) {
		t.Fatalf("it went to %v, want ada, ben, cam and hal, once each", got)
	}
	for _, m := range acs.sent(address("ada")) {
		if !strings.HasPrefix(m.Text, "December for") || !strings.Contains(m.Headers["List-Unsubscribe"], "https://"+host+"/") || m.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" || !m.Untracked {
			t.Errorf("ada was sent %v", m)
		}
	}

	// 8. What the provider reports of it is counted: ada's was delivered.
	const (
		bearer = "live-newsletters-bearer-0123456789abcdef"
		topic  = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
	)
	receiver := exec.CommandContext(ctx, binary, "email-feedback", "--account", "self", "--subscription", "live-newsletters", "--topic", topic)
	receiver.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_FEEDBACK_SECRET=" + bearer}
	if out, err := receiver.CombinedOutput(); err != nil {
		t.Fatalf("email-feedback: %v: %s", err, out)
	}
	messageOf := func(name, subject string) string { // the provider's id of the last such message
		acs.mu.Lock()
		defer acs.mu.Unlock()
		id := ""
		for i, m := range acs.mail {
			if m.To == address(name) && m.Subject == subject {
				id = acs.operations[i]
			}
		}
		return id
	}
	home, err := url.Parse(identitypkg.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	reported := func(event string, data map[string]any) {
		t.Helper()
		data["sender"] = "news@shop.example.test"
		body, err := json.Marshal([]map[string]any{{"id": "live-event", "topic": topic, "eventType": "Microsoft.Communication." + event, "eventTime": at, "data": data}})
		if err != nil {
			t.Fatal(err)
		}
		if a := askSite(t, ctx, sitesAddress, home.Hostname(), http.MethodPost, email.FeedbackPath, string(body), map[string]string{
			"Content-Type": "application/json", "Authorization": "Bearer " + bearer, "X-Memql-Email-Account": "self",
			"Aeg-Subscription-Name": "live-newsletters", "Aeg-Event-Type": "Notification"}); a.code != http.StatusNoContent {
			t.Fatalf("%s answered %d", event, a.code)
		}
	}
	reported("EmailDeliveryReportReceived", map[string]any{"recipient": address("ada"), "messageId": messageOf("ada", "December news"), "status": "Delivered", "deliveryAttemptTimeStamp": at})
	out := deploy("newsletter-status", "--id", id)
	if out["status"] != "finished" || fmt.Sprint(out["people"]) != "5" || fmt.Sprint(out["sent"]) != "4" || fmt.Sprint(out["waiting"]) != "0" ||
		fmt.Sprint(out["skipped"]) != "map[unsubscribed:1]" || fmt.Sprint(out["reports"]) != "map[delivered:1 noReport:3]" {
		t.Errorf("finished, newsletter-status printed %v", out)
	}
	report := deploy("email-report", "--account", "self")
	if emails, _ := report["emails"].([]any); len(emails) != 1 || emails[0].(map[string]any)["templateId"] != december || fmt.Sprint(emails[0].(map[string]any)["sent"]) != "4" {
		t.Errorf("email-report printed %v", report)
	}
	status := deploy("email-status", "--account", "self")
	if list, _ := status["newsletters"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != id || len(status["journeys"].([]any)) != 2 {
		t.Errorf("email-status printed the newsletters %v and the journeys %v", status["newsletters"], status["journeys"])
	}

	// 9. A Viewer of the instance reads and sends nothing, a member of the
	// organization or not, until they are granted the campaigns parts: then
	// they do all of it, in their organization.
	shown[2] = january
	const byTheInstance = "the instance refused or could not complete the operation"
	refused(viewer, byTheInstance, "email-people", "--audience", news, "--count")
	refused(viewer, byTheInstance, shown...)
	for _, part := range []struct{ verb, resource string }{{"read", "app:campaigns"}, {"execute", "app:campaigns/write"}, {"execute", "app:campaigns/send"}, {"execute", "app:campaigns/set-up"}} {
		if granted := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{
			"subjectKind": "user", "subjectId": "viewer-one", "verb": part.verb, "resourceType": part.resource, "effect": "allow"})); len(granted) != 1 || granted[0]["ok"] != true {
			t.Fatalf("grantSet answered %v", granted)
		}
	}
	refused(viewer, "There is no audience", "email-people", "--audience", news, "--count")
	refused(viewer, "There is no", shown...)
	access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", map[string]any{"accountId": "self"}))
	owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", map[string]any{
		"accountId": "self", "operation": "members", "role": "admin", "userIds": []string{"viewer-one"}, "revision": access[0]["revision"]}))
	// Joining an organization ends the sign-in.
	viewer.signIn(t, ctx, identity, "newsletters")
	viewer.connect(t, ctx, api)
	if out := as(viewer, "email-people", "--audience", news, "--count"); fmt.Sprint(out["total"]) != "8" {
		t.Errorf("granted, the viewer counts %v", out)
	}
	untracked := as(viewer, shown...)
	shown = append(shown, "--track")
	theirs := as(viewer, shown...)
	if untracked["tracked"] != false || theirs["tracked"] != true || theirs["confirm"] == untracked["confirm"] {
		t.Errorf("with --track, newsletter-send printed %v, and without %v", theirs, untracked)
	}
	begun := as(viewer, append(slices.Clone(shown), "--confirm", fmt.Sprint(theirs["confirm"]))...)
	if begun["status"] != "sending" || fmt.Sprint(begun["people"]) != "4" {
		t.Fatalf("the viewer's newsletter printed %v", begun)
	}

	// 10. Stopped it sends nothing; it goes on where it was; one cancelled is
	// never sent.
	stands := func(newsletter any, state, status string, sent int) {
		t.Helper()
		as(viewer, "email-journey", "--id", fmt.Sprint(newsletter), "--state", state)
		sweep()
		if out := as(viewer, "newsletter-status", "--id", fmt.Sprint(newsletter)); out["status"] != status || fmt.Sprint(out["sent"]) != fmt.Sprint(sent) {
			t.Errorf("%s, newsletter-status printed %v, want %s with %d sent", state, out, status, sent)
		}
	}
	stands(begun["journeyId"], "paused", "stopped", 0)
	stands(begun["journeyId"], "on", "finished", 4)
	if got := mailed("January news"); !slices.Equal(got, []string{"ada", "ben", "cam", "hal"}) {
		t.Errorf("the viewer's newsletter went to %v", got)
	}
	// It is tracked: ada opened it twice, followed a link and unsubscribed,
	// and ben opened it. December's was not, and counts nothing.
	for _, a := range []struct{ who, kind, link string }{
		{"ada", "view", ""}, {"ada", "view", ""}, {"ada", "click", "https://shop.example.test/new"},
		{"ada", "click", "https://" + host + campaigns.UnsubscribePath + "?token=x"}, {"ben", "View", ""},
		{"ben", "Click", "https://" + host + campaigns.PreferencesPath + "?token=x"},
	} {
		reported("EmailEngagementTrackingReportReceived", map[string]any{"messageId": messageOf(a.who, "January news"), "userActionTimeStamp": at, "engagementType": a.kind, "engagementContext": a.link, "userAgent": "Example/1.0"})
	}
	if out := as(viewer, "newsletter-status", "--id", fmt.Sprint(begun["journeyId"])); out["tracked"] != true || fmt.Sprint(out["opened"]) != "2" || fmt.Sprint(out["clicked"]) != "1" {
		t.Errorf("opened by two and followed by one, newsletter-status printed %v", out)
	}
	if got := acs.sent(address("ada")); got[len(got)-1].Subject != "January news" || got[len(got)-1].Untracked {
		t.Errorf("the tracked newsletter went out as %v", got[len(got)-1])
	}
	shown[2] = ids["template february"]
	last := as(viewer, append(slices.Clone(shown), "--confirm", fmt.Sprint(as(viewer, shown...)["confirm"]))...)
	stands(last["journeyId"], "archived", "cancelled", 0)
	if out := as(viewer, append(slices.Clone(shown), "--confirm", "0123456789abcdef")...); out["again"] != true {
		t.Errorf("cancelled and run again, newsletter-send printed %v", out)
	}
	sweep()
	if got := mailed("February news"); len(got) != 0 {
		t.Errorf("cancelled, it went to %v", got)
	}

	// 11. Added by hand, zoe is asked by the list's own automation, and only
	// their own confirmation puts them on a newsletter.
	club := ids["audience club"]
	add := []string{"email-add", "--audience", club, "--email", address("zoe"), "--name", "Zoe"}
	refused(viewer, "does not ask people to confirm", "email-add", "--audience", news, "--email", address("zoe"))
	refused(viewer, "No automation that is on", add...)
	deploy("email-journey", "--id", ids["journey club"], "--state", "on")
	if out := as(viewer, add...); out["added"] != true || out["stands"] != "pending" {
		t.Fatalf("email-add printed %v", out)
	}
	if out := as(viewer, add...); out["added"] != false || out["stands"] != "pending" {
		t.Errorf("added again, email-add printed %v", out)
	}
	refused(viewer, "nobody can add it", "email-add", "--audience", club, "--email", address("fay"))
	sweep()
	sweep()
	asked := acs.sent(address("zoe"))
	if len(asked) != 1 || asked[0].Subject != "Please confirm" {
		t.Fatalf("zoe was sent %v", asked)
	}
	march := []string{"newsletter-send", "--template", ids["template march"], "--audience", club, "--sender", sender}
	refused(viewer, "Nobody on this list has confirmed", march...)
	_, after, _ := strings.Cut(asked[0].Text, "Confirm: ")
	confirm, err := url.Parse(strings.Fields(after)[0])
	if err != nil {
		t.Fatal(err)
	}
	pressed := url.Values{"token": {confirm.Query().Get("token")}, "action": {"confirm"}}.Encode()
	if a := askSite(t, ctx, sitesAddress, host, http.MethodPost, confirm.RequestURI(), pressed, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); a.code != http.StatusOK {
		t.Fatalf("zoe's confirmation answered %d", a.code)
	}
	if out := as(viewer, "email-people", "--audience", club, "--stands", "confirmed"); len(out["people"].([]any)) != 1 || out["people"].([]any)[0].(map[string]any)["source"] != "manual" {
		t.Errorf("once zoe confirmed, email-people printed %v", out)
	}
	if out := as(viewer, march...); fmt.Sprint(out["people"]) != "1" {
		t.Errorf("once zoe confirmed, newsletter-send printed %v", out)
	}
	if grants := nl.readFresh(t, ctx, "consentEventsBySubscriber", map[string]any{"emailDigest": campaigns.EmailDigest(address("zoe"))}); len(grants) != 1 || grants[0]["source"] != "double_opt_in" {
		t.Errorf("zoe's consent events are %v, want their confirmation alone", grants)
	}

	// 12. No node logged an address.
	for _, path := range nodeLogPaths(t) {
		log, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(log), "\n") {
			for _, name := range []string{"ada", "ben", "cam", "dan", "eve", "fay", "gus", "hal", "me", "zoe"} {
				if strings.Contains(line, address(name)) {
					var record map[string]any
					_ = json.Unmarshal([]byte(line), &record)
					t.Errorf("a node logged an address: %v", record["msg"])
				}
			}
		}
	}
}
