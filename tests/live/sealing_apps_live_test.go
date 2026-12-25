//go:build live

package live

// sealing_apps_live_test.go -- every app that seals something, used as people
// use it while their instance gets a new master key (master_key_live_test.go).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing/fstest"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/internal/deploycmd"
)

// storesInEveryApp uses every app of the instance that seals something, for the
// first time.
func (m *keyedInstance) storesInEveryApp() {
	m.t.Helper()
	call := m.through(0)
	// A storefront from a repository. The token of its store is stored twice, so an
	// older version of its record holds another one.
	m.repository = m.storesRepositoryToken(0)
	m.publishesTheShop()
	m.connectsTheStore(0)
	m.connectsTheStore(1)
	m.did("the shop's forms")(deploycmd.ShopperForms(m.ctx, call, m.site, true))
	m.did("the form for applications")(deploycmd.WholesaleSettings(m.ctx, call, deploycmd.WholesaleSettingsInput{
		SiteID: m.site, StoreID: keyedStore, Open: true, Fields: []map[string]any{{"name": "taxId", "maxLength": 20, "sealed": true}}}))
	m.takesAnApplication()
	// Its newsletter. The key of the links is made, and replaced after a mail.
	m.connectsTheMail(0)
	m.setsTheReports(0)
	m.did("the key of the links")(deploycmd.EmailLinkKey(m.ctx, call, false))
	m.signs, m.opens = 1, 1
	m.setsTheNewsletterUp()
	m.mailsSomebody()
	m.did("another key of the links")(deploycmd.EmailLinkKey(m.ctx, call, true))
	m.signs = 2
	m.keeps(m.apis[0], keyedLinkKey, "") // nobody is ever told that key
	m.keeps(m.apis[0], keyedLinkKey+"_PREVIOUS", "")
	m.mailsSomebody()
	m.linksOpen()
	m.remindsSomebodyLater()
}

// everyAppIsUsed has each API node store something for every app, and other nodes
// open it. What was stored before is opened as well.
//
// Of the store's token, the mail connection and the secret of the delivery
// reports, the apps read the version that was stored last. They are stored anew
// only while the API node that stores last still seals with the first key. So the
// replacement seals the version in use again, and the apps work with that one to
// the end.
func (m *keyedInstance) everyAppIsUsed() {
	m.t.Helper()
	anew := m.apis[1].given[secret.EnvMasterKey] == m.first
	for one, other := range [2]int{1, 0} {
		m.opensRepository(other, m.storesRepositoryToken(one))
		if anew {
			m.connectsTheStore(one)
			m.connectsTheMail(one)
			m.setsTheReports(one)
		}
		m.hasALinkKey(one)
		m.mailsSomebody()
	}
	m.servesTheStore()
	m.takesReports()
	m.takesAnApplication()
	m.linksOpen()
}

// everythingStoredIsOfUse uses in every app what it had stored before the nodes
// lost the old key.
func (m *keyedInstance) everythingStoredIsOfUse() {
	m.t.Helper()
	// Every link opens that a mail before had, and another mail goes out.
	m.linksOpen()
	m.mailsSomebody()
	// The mail service reports that one of the mails has come, and says on being
	// asked what became of all the others. Both are looked up in the receipts.
	m.takesReports()
	reported := m.mails[1]
	at := time.Now().UTC().Truncate(time.Millisecond)
	if answer := m.isTold("Notification", "Microsoft.Communication.EmailDeliveryReportReceived", fm{"sender": keyedSeller, "recipient": reported.to,
		"messageId": reported.operation, "status": "Delivered", "deliveryAttemptTimeStamp": at}); answer.code != http.StatusNoContent {
		m.t.Fatalf("the report on a mail was answered %d", answer.code)
	}
	due := 0 // the app asks for a mail once that is on its way for a quarter of a minute
	for _, mail := range m.mails {
		if mail.operation != reported.operation && time.Since(mail.at) > 15*time.Second {
			due++
		}
	}
	pass := m.passes("email-operations-schedule", "builtin emailOperationSweep()")
	if checked, _ := pass["checked"].(float64); int(checked) < due || fmt.Sprint(pass["failed"]) != "0" {
		m.t.Fatalf("at least %d mails are under way, and the pass has asked for %v; %v failed", due, pass["checked"], pass["failed"])
	}
	// The repository and the store take the tokens that were stored before.
	for one := range m.apis {
		m.opensRepository(one, m.repository)
	}
	m.servesTheStore()
	// Whoever may, reads what is sealed in an application.
	for id := range m.taxes {
		m.showsApplication(id)
		admin := *m.admin
		admin.connect(m.t, m.ctx, m.apis[1].stream)
		_, err := admin.queries.ExecuteNamed(m.ctx, "wholesaleRevealApplicationField", call(m.t, "builtin wholesaleRevealApplicationField", map[string]any{"applicationId": id, "field": "taxId"}))
		if refused := (*client.QueryError)(nil); !errors.As(err, &refused) || refused.Code != "PermissionDenied" {
			m.t.Fatalf("an admin asks for the sealed field of an application, and is answered %v", err)
		}
	}
	// The reminder goes out. Its app waits a while before it tries again, and the
	// test does not.
	m.changes(`UPDATE deployables_review_invitations SET retry_at = clock_timestamp() - interval '1 minute'`)
	m.reminder.taken = true
	m.reminds(reviewdue.Result{Sent: 1})
}

// storesRepositoryToken has an API node store a new token for the repository.
func (m *keyedInstance) storesRepositoryToken(api int) repositoryToken {
	m.t.Helper()
	m.number++
	kept := repositoryToken{label: fmt.Sprintf("Repository token %d", m.number), token: newSecret(m.t, "repository's token")}
	kept.credential, _ = m.did("storing a repository's token")(deploycmd.Credential(m.ctx, m.through(api), kept.label, kept.token))["credentialId"].(string)
	m.keeps(m.apis[api], kept.label, kept.token)
	return kept
}

// opensRepository has an API node read the repository with a token it has stored:
// the repository takes no other one now.
func (m *keyedInstance) opensRepository(api int, kept repositoryToken) {
	m.t.Helper()
	m.number++
	m.out.source.takes(kept.token)
	m.did("reading a repository with the stored token")(deploycmd.Register(m.ctx, m.through(api), fmt.Sprintf("key-package-%d", m.number), "self", m.out.source.repoURL, "main", kept.credential))
}

// takes has the repository accept one token, and no other.
func (u *sourceUpstream) takes(token string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.token = token
}

// publishesTheShop publishes the storefront in the repository.
func (m *keyedInstance) publishesTheShop() {
	m.t.Helper()
	call := m.through(0)
	m.out.source.advance(m.t, strings.Repeat("a", 40), map[string]string{
		"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables:\n  - name: shop\n    path: shop\n    kind: shopify_storefront\n" +
			"    deployment: {slug: key-shop}\n    binding: {store: " + keyedStore + ".myshopify.com}\n",
		"shop/dist/index.html": "storefront",
	})
	m.out.source.takes(m.repository.token)
	m.did("the repository")(deploycmd.Register(m.ctx, call, keyedPackage, "self", m.out.source.repoURL, "main", m.repository.credential))
	run, _ := m.did("looking at the repository")(deploycmd.Analyze(m.ctx, call, keyedPackage))["deploymentId"].(string)
	m.did("the storefront's files")(deploycmd.Confirm(m.ctx, call, keyedPackage, run, nil))
	shop := m.did("publishing the storefront")(deploycmd.Publish(m.ctx, call, keyedPackage, run, "shop"))
	m.site, _ = shop["siteId"].(string)
	if shop["hostname"] != keyedHost || m.site == "" {
		m.t.Fatalf("the storefront is at %v, want %s", shop["hostname"], keyedHost)
	}
}

// connectsTheStore has an API node store a new token for the shop's store, and
// the sites node give it to the shop's pages.
func (m *keyedInstance) connectsTheStore(api int) {
	m.t.Helper()
	m.storeToken = newSecret(m.t, "store's token")
	m.out.tokens[keyedStore+".myshopify.com"] = m.storeToken
	m.did("the store's token")(deploycmd.Store(m.ctx, m.through(api), m.site, keyedStore+".myshopify.com", "2026-07", m.storeToken))
	m.keeps(m.apis[api], "SHOPIFY_"+strings.ToUpper(keyedStore)+"_STOREFRONT_TOKEN", m.storeToken)
	m.servesTheStore()
}

// servesTheStore fails unless the shop's pages are given the store's token. The
// sites node hears of a new one at once while it is connected to the others. When
// the node that it is connected through restarts, it is alone for some seconds.
// What is stored then it finds out after a minute, when it forgets what it has
// read.
func (m *keyedInstance) servesTheStore() {
	m.t.Helper()
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		answer := m.asksShop(http.MethodGet, "/runtime-config.json", "", nil)
		var page struct {
			Storefront struct{ ConnectionState, StorefrontToken string }
		}
		if answer.code == http.StatusOK && json.Unmarshal(answer.body, &page) == nil && page.Storefront.StorefrontToken == m.storeToken {
			return
		}
		if time.Now().After(deadline) {
			m.t.Fatalf("the shop's pages do not get the token that was stored: %d, and the store is %q", answer.code, page.Storefront.ConnectionState)
		}
	}
}

// asksShop asks the sites node for something of the shop.
func (m *keyedInstance) asksShop(method, target, body string, header map[string]string) shopperAnswer {
	m.t.Helper()
	return askSite(m.t, m.ctx, m.sites.http, keyedHost, method, target, body, header)
}

// sendsForm sends one of the shop's forms as a visitor's browser does.
func (m *keyedInstance) sendsForm(path string, values url.Values, leadsTo string) {
	m.t.Helper()
	answer := m.asksShop(http.MethodPost, path, values.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + keyedHost})
	if answer.code != http.StatusSeeOther || answer.header.Get("Location") != leadsTo {
		m.t.Fatalf("the form at %s was answered %d and leads to %q (%s), want %s", path, answer.code, answer.header.Get("Location"), answer.header.Get("X-Memql-Shopper-Refusal"), leadsTo)
	}
}

// takesAnApplication has a business apply through the shop's form, which the
// sites node takes. Each API node shows the owner what is sealed in it.
func (m *keyedInstance) takesAnApplication() {
	m.t.Helper()
	m.number++
	from, taxID := fmt.Sprintf("buyer-%d@example.test", m.number), newSecret(m.t, "tax id")[:20]
	connectionSecret("tax id", taxID)
	m.sendsForm("/_memql/forms/wholesale/application", url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {from}, "taxId": {taxID}}, "/wholesale/thank-you")
	m.keeps(m.sites, "v1:wholesale:application", taxID)
	rows, err := m.through(0)(m.ctx, "query applicationsForStore", map[string]any{"storeId": keyedStore})
	if err != nil {
		m.t.Fatalf("the applications: %v", err)
	}
	at := slices.IndexFunc(rows, func(row map[string]any) bool { return row["applicantEmail"] == from })
	if at < 0 {
		m.t.Fatalf("the application is not among the %d of the store", len(rows))
	}
	id, _ := rows[at]["id"].(string)
	m.taxes[id] = taxID
	m.showsApplication(id)
}

// showsApplication fails unless each API node shows the owner the sealed field of
// an application as it was sent.
func (m *keyedInstance) showsApplication(id string) {
	m.t.Helper()
	for one := range m.apis {
		shown, _ := m.did("an application's sealed field")(deploycmd.WholesaleApplication(m.ctx, m.through(one), id, "taxId"))["revealed"].(map[string]any)
		if shown["value"] != m.taxes[id] {
			m.t.Fatalf("%s shows another value than was sent", m.apis[one].id)
		}
	}
}

// connectsTheMail has an API node store the connection to the mail service.
func (m *keyedInstance) connectsTheMail(api int) {
	m.t.Helper()
	key := base64.StdEncoding.EncodeToString(m.out.mail.key)
	connectionSecret("mail service's key", key)
	m.did("the mail connection")(deploycmd.EmailConnection(m.ctx, m.through(api), "https://"+liveACSHost, key))
	m.keeps(m.apis[api], "EMAIL_ACS_ENDPOINT", "https://"+liveACSHost)
	m.keeps(m.apis[api], "EMAIL_ACS_ACCESS_KEY", key)
}

// setsTheReports has an API node store a new secret for the delivery reports. The
// sites node then takes what the mail service sends with it.
func (m *keyedInstance) setsTheReports(api int) {
	m.t.Helper()
	m.reports = newSecret(m.t, "secret of the delivery reports")
	m.did("the secret of the delivery reports")(deploycmd.EmailFeedback(m.ctx, m.through(api), "self", keyedReports, keyedTopic, m.reports))
	m.keeps(m.apis[api], "EMAIL_ACS_FEEDBACK", m.reports)
	m.takesReports()
}

// takesReports fails unless the mail service gets the answer to its first
// message, with which it finds out whether its reports are wanted.
func (m *keyedInstance) takesReports() {
	m.t.Helper()
	if answer := m.isTold("SubscriptionValidation", "Microsoft.EventGrid.SubscriptionValidationEvent", fm{"validationCode": "key-code"}); answer.code != http.StatusOK || !bytes.Contains(answer.body, []byte("key-code")) {
		m.t.Fatalf("the mail service's first message was answered %d", answer.code)
	}
}

// isTold is a message of the mail service to the instance.
func (m *keyedInstance) isTold(kind, event string, data fm) shopperAnswer {
	m.t.Helper()
	home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
	if err != nil {
		m.t.Fatal(err)
	}
	m.number++
	body, err := json.Marshal([]fm{{"id": fmt.Sprintf("key-event-%d", m.number), "topic": keyedTopic, "eventType": event, "eventTime": time.Now().UTC(), "data": data}})
	if err != nil {
		m.t.Fatal(err)
	}
	return askSite(m.t, m.ctx, m.sites.http, home.Hostname(), http.MethodPost, email.FeedbackPath, string(body), map[string]string{
		"Content-Type": "application/json", "Authorization": "Bearer " + m.reports, "X-Memql-Email-Account": "self",
		"Aeg-Subscription-Name": keyedReports, "Aeg-Event-Type": kind})
}

// setsTheNewsletterUp has the shop take sign-ups, each of which is mailed at once.
func (m *keyedInstance) setsTheNewsletterUp() {
	m.t.Helper()
	call, files := m.through(0), fstest.MapFS{}
	for name, content := range map[string]string{
		"senders.json":           `[{"slug": "news", "address": "` + keyedSeller + `", "fromName": "News"}]`,
		"audiences.json":         `[{"slug": "newsletter", "name": "Newsletter", "confirmation": "none"}]`,
		"templates/welcome.json": `{"name": "Welcome", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome.",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "newsletter"},
			"steps": [{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"}]}`,
	} {
		files[name] = &fstest.MapFile{Data: []byte(content)}
	}
	ids := map[any]string{}
	items, _ := m.did("the newsletter's files")(deploycmd.EmailApply(m.ctx, call, "self", files))["items"].([]map[string]any)
	for _, item := range items {
		ids[item["kind"]], _ = item["id"].(string)
	}
	m.did("the newsletter's journey")(deploycmd.EmailJourney(m.ctx, call, ids["journey"], "on", false))
	m.revision, _ = m.did("the newsletter's form")(deploycmd.Newsletter(m.ctx, call, m.site, ids["audience"], "", "Yes, email me news.", true))["revision"].(string)
	m.did("where the links open")(deploycmd.EmailLinks(m.ctx, call, "self", m.site, keyedHost))
}

// mailsSomebody has somebody sign up, and the sites node mail them. That takes
// the mail connection and the key of the links, and leaves a receipt. Nobody asks
// the mail service what became of the mail before the end of the test, so that the
// receipt stays one of a mail under way.
func (m *keyedInstance) mailsSomebody() {
	m.t.Helper()
	m.number++
	to := fmt.Sprintf("reader-%d@example.test", m.number)
	m.sendsForm("/_memql/forms/campaigns/subscribe", url.Values{"email": {to}, "consent": {"yes"}, "consentRevision": {m.revision}}, "/newsletter/thank-you")
	for range 2 { // one pass takes the person up, the next one mails them
		m.passes("email-journeys-schedule", "builtin campaignJourneySweep()")
	}
	service := m.out.mail
	service.mu.Lock()
	defer service.mu.Unlock()
	at := slices.IndexFunc(service.mail, func(mail sentMail) bool { return mail.To == to })
	if at < 0 {
		m.t.Fatalf("no mail went out to %s", to)
	}
	mail := keptMail{to: to, link: strings.Trim(service.mail[at].Headers["List-Unsubscribe"], "<>"), operation: service.operations[at], signedBy: m.signs, at: time.Now()}
	link, err := url.Parse(mail.link)
	if err != nil || link.Host != keyedHost || link.Query().Get("token") == "" {
		m.t.Fatalf("the mail to %s has no link that ends it", to)
	}
	connectionSecret("link's token", link.Query().Get("token"))
	m.mails = append(m.mails, mail)
	m.keeps(m.sites, "v1:email:sendOperation", mail.operation)
}

// passes makes one pass of a schedule on the sites node, as a workbench does.
func (m *keyedInstance) passes(schedule, pass string) map[string]any {
	m.t.Helper()
	answer, err := m.sites.node.Engine().Execute(auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(m.ctx, schedule)), pass)
	if err != nil {
		m.t.Fatalf("%s: %v", pass, err)
	}
	rows := memql.MaterializeRows(answer)
	if len(rows) != 1 {
		m.t.Fatalf("%s answered %d rows", pass, len(rows))
	}
	said, _ := rows[0]["payload"].(map[string]any)
	return said
}

// linksOpen fails unless the link in each mail opens that is signed by the key in
// use or by the one before it, and no other link does.
func (m *keyedInstance) linksOpen() {
	m.t.Helper()
	for _, mail := range m.mails {
		link, err := url.Parse(mail.link)
		if err != nil {
			m.t.Fatal("a mail's link is no address")
		}
		want := http.StatusOK
		if mail.signedBy < m.opens {
			want = http.StatusBadRequest
		}
		if got := m.asksShop(http.MethodGet, link.RequestURI(), "", nil).code; got != want {
			m.t.Fatalf("the link in the mail to %s, which link key %d of %d signed, is answered %d, want %d", mail.to, mail.signedBy, m.signs, got, want)
		}
	}
}

// hasALinkKey fails unless an API node can read the key of the links.
func (m *keyedInstance) hasALinkKey(api int) {
	m.t.Helper()
	rows, err := m.through(api)(m.ctx, "builtin campaignSendingReadiness", map[string]any{"accountId": "self"})
	if err != nil || len(rows) != 1 {
		m.t.Fatalf("whether the newsletter can be sent: %d rows, %v", len(rows), err)
	}
	if key, _ := rows[0]["linkKey"].(map[string]any); rows[0]["ready"] != true || key["made"] != true || key["readable"] != true {
		m.t.Fatalf("%s cannot send the newsletter: %v; the key of the links is made: %v, readable: %v", m.apis[api].id, rows[0]["reason"], key["made"], key["readable"])
	}
}

// lateReminder stands in for the orders of the shop, and for the service that
// mails a reminder, which does not take it until the end of the test. No node
// sends reminders so far. So the app's own code runs in this process, with the
// keys of the sites node.
type lateReminder struct {
	testInvitations
	taken bool
}

func (r *lateReminder) Dispatch(_ context.Context, m reviewdue.Message) (reviewdue.Receipt, error) {
	r.sends++
	if r.sends > 1 && m != r.first {
		return reviewdue.Receipt{}, errors.New("this is not the reminder that was put off")
	}
	r.first = m
	if !r.taken {
		return reviewdue.Receipt{Key: m.Key, State: "failed"}, nil
	}
	return reviewdue.Receipt{Key: m.Key, State: "sent"}, nil
}

// remindsSomebodyLater has a reminder fail, which its app keeps and sends again.
func (m *keyedInstance) remindsSomebodyLater() {
	m.t.Helper()
	tables, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		m.t.Fatal(err)
	}
	m.changes(string(tables))
	scope := reviewdue.Scope{Account: "v1:accounts:account:self", Site: m.site, Store: keyedStore}
	to := reviewdue.Digest{3}
	order := reviewdue.Order{Scope: scope, Key: reviewdue.Digest{1}, Recipient: to, Subscriber: reviewdue.Digest{2}, Processed: time.Now().Add(-reviewdue.DefaultDelay - time.Hour),
		Financial: "PAID", Reachable: true, Total: 25, Lines: []reviewdue.Line{{Product: sha256.Sum256([]byte("example")), Amount: 25, Subscription: true}}}
	m.reminder = &lateReminder{testInvitations: testInvitations{
		binding: reviewdue.Binding{Policy: reviewdue.Policy{Scope: scope, Enabled: true, Delay: reviewdue.DefaultDelay}, Identity: reviewdue.Digest{8}, Merchant: true, Approved: true, Live: true},
		buyer:   reviewdue.Buyer{Order: order, Recipient: to, Permission: "allowed", ProductHandle: "example"},
	}}
	m.reminds(reviewdue.Result{Failed: 1})
	connectionSecret("reminder's token", m.reminder.first.Token)
	m.keeps(m.sites, "deployables_review_invitations", m.reminder.first.Token)
}

func (m *keyedInstance) reminds(want reviewdue.Result) {
	m.t.Helper()
	got, err := reviewdue.Run(auth.ContextWithInternalOrigin(m.ctx), m.db, m.reminder.binding.Scope, m.reminder)
	if err != nil || got != want {
		m.t.Fatalf("the reminders: %+v, want %+v, %v", got, want, err)
	}
}
