//go:build live

package live

// review_invitations_live_test.go -- a buyer is invited, writes and is asked no
// more. The approver of TestReviewCommandsLive turns the invitations on by
// command; the workbench's pass reads the orders through the reader of
// commerceapp, whose shop is a fake; the email goes out through a fake Azure
// resource; and the buyer's link opens the form of the website.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	commerce "github.com/MemQL/OS/commerceapp"
)

// paidShop is a development shop's Admin API: one JSON object for each order.
type paidShop struct {
	mu     sync.Mutex
	orders []string
}

func (s *paidShop) sell(id int, address, title, handle string, daysAgo int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	const money = `{"shopMoney":{"amount":"12.50","currencyCode":"USD"}}`
	s.orders = append(s.orders, fmt.Sprintf(`{"id":"gid://shopify/Order/%d","test":true,"processedAt":%q,"cancelledAt":null,"displayFinancialStatus":"PAID","email":%q,"totalPriceSet":%s,
 "lineItems":{"nodes":[{"title":%q,"isGiftCard":false,"sellingPlan":null,"product":{"handle":%q},"discountedUnitPriceAfterAllDiscountsSet":%s}]}}`,
		id, time.Now().UTC().Add(-time.Duration(daysAgo)*24*time.Hour-time.Hour).Format(time.RFC3339), address, money, title, handle, money))
}

func (s *paidShop) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	body := `{"data":{"orders":{"nodes":[` + strings.Join(s.orders, ",") + `],"pageInfo":{"hasNextPage":false}}}}`
	switch asked := string(raw); {
	case strings.Contains(asked, "StoreIdentity"):
		body = `{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":true}}}}`
	case strings.Contains(asked, "PaidOrder("):
		body = `{"data":{"order":null}}`
		for _, order := range s.orders {
			id, _, _ := strings.Cut(strings.TrimPrefix(order, `{"id":"`), `"`)
			if strings.Contains(asked, `"`+id+`"`) {
				body = `{"data":{"order":` + order + `}}`
			}
		}
	}
	return fakeAnswer(r, http.StatusOK, body), nil
}

// checkReviewInvitations runs on the store of TestReviewCommandsLive, whose
// approver is head, whose ID is person.
func checkReviewInvitations(t *testing.T, ctx context.Context, db *sql.DB, key []byte, public, site, host, person string, head, operator *livePerson,
	run func(*livePerson, string, ...string) map[string]any) {
	t.Helper()
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	// The reader, on the socket it shares with the workbench.
	dir, err := os.MkdirTemp("", "orders") // a socket's name is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, commerce.PaidOrdersSocket))
	if err != nil {
		t.Fatal(err)
	}
	shop := &paidShop{}
	reader := &http.Server{Handler: &commerce.PaidReader{Binding: commerce.Binding{Domain: "sample.myshopify.com", Development: true}, Transport: shop,
		Token: func(context.Context) (string, error) { return "test-token", nil }}}
	go reader.Serve(listener)
	t.Cleanup(func() { reader.Close() })
	for name, value := range map[string]string{"MEMQL_REVIEW_LINKS": "on", "MEMQL_REVIEW_ORDERS_DIR": dir, commerce.PaidOrdersPin: "self/alpha/sample.myshopify.com"} {
		t.Setenv(name, value)
	}
	workbench, _, _ := startSourceTestNode(t, ctx, "workbench")
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "review-invitations-schedule"))
	pass := func() {
		t.Helper()
		if _, err := workbench.Engine().Execute(schedule, "builtin reviewsSendInvitations()"); err != nil {
			t.Fatalf("the pass: %v", err)
		}
	}
	mailed := func(when, address string, want int) []sentMail {
		t.Helper()
		got := acs.sent(address)
		if len(got) != want {
			t.Fatalf("%s: %d emails to %s, want %d", when, len(got), address, want)
		}
		return got
	}

	// The organization's sender and template, and the host its links open on.
	run(operator, "", "email-link-key")
	mails := []string{"reviews/decide", "campaigns/write", "campaigns/set-up"}
	if auth.PlacesDecide() {
		mayToo(t, ctx, operator, person, append(mails, "campaigns/send")...)
	}
	for resource, verb := range map[string]string{"app:campaigns": "read", "app:campaigns/write": "execute", "app:campaigns/send": "execute", "app:campaigns/set-up": "execute"} {
		if auth.PlacesDecide() {
			break
		}
		operator.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": person,
			"verb": verb, "resourceType": resource, "effect": "allow"}))
	}
	run(head, "", "email-links", "--account", "self", "--site", site, "--hostname", host)
	program := t.TempDir()
	if err := os.Mkdir(filepath.Join(program, "templates"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := "https://" + host + "/reviews/write?product={{fields.productHandle}}&t={{fields.reviewToken}}"
	for name, content := range map[string]string{
		"senders.json":         `[{"slug": "news", "address": "news@shop.example.test", "fromName": "Shop"}]`,
		"templates/ask.json":   `{"name": "Ask", "subject": "How is your {{fields.productTitle}}?", "status": "ready"}`,
		"templates/ask.txt":    "Until {{fields.expiresOn}}: " + link + "\n{{unsubscribeUrl}}\n",
		"templates/plain.json": `{"name": "Plain", "subject": "News", "status": "ready"}`,
		"templates/plain.txt":  "News.\n{{unsubscribeUrl}}\n",
	} {
		if err := os.WriteFile(filepath.Join(program, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	for _, item := range run(head, "", "email-apply", "--account", "self", "--dir", program)["items"].([]any) {
		f := item.(map[string]any)
		ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
	}
	start := func(who *livePerson, want, template string) map[string]any {
		t.Helper()
		return run(who, want, "review-settings", "--site", site, "--invite", "21", "--template", ids["template "+template], "--sender", ids["sender news"])
	}

	// Off is where it starts: an order that is due sends nothing.
	const buyer = "buyer@example.test"
	shop.sell(1, buyer, "Sample item", "sample-item", 21)
	shop.sell(6, buyer, "Sample item", "sample-item", 22)
	shop.sell(2, "early@example.test", "Sample item", "sample-item", 20)
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "on")
	pass()
	mailed("before anybody turned them on", buyer, 0)

	// The approver alone turns them on, with a template that carries the link.
	// Whoever owns the instance sees the settings, and turns none on.
	start(operator, "not open to you", "ask")
	start(head, "the invitations were not turned on", "plain")
	if held := start(head, "", "ask"); !strings.Contains(fmt.Sprint(held["policy"]), "On, 21 days after the order") {
		t.Fatalf("the settings show %v", held["policy"])
	}
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "")
	pass()
	mailed("with the instance's switch off", buyer, 0)
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "on")

	// The buyer whose two orders of an item are due gets one email, and only one.
	pass()
	pass()
	mail := mailed("due", buyer, 1)[0]
	mailed("not due yet", "early@example.test", 0)
	if mail.From != "news@shop.example.test" || mail.Subject != "How is your Sample item?" {
		t.Fatalf("sent %+v", mail)
	}
	opened, err := url.Parse(regexp.MustCompile(`https://\S+/reviews/write\S+`).FindString(mail.Text))
	if err != nil || opened.Query().Get("product") != "sample-item" {
		t.Fatalf("the email says %q", mail.Text)
	}

	// One more order of it, which the pass comes to first, brings nothing, and another item its own.
	shop.sell(7, buyer, "Sample item", "sample-item", 23)
	shop.sell(8, buyer, "Third item", "third-item", 21)
	pass()
	if next := mailed("one more order, and another item", buyer, 2)[1]; next.Subject != "How is your Third item?" {
		t.Fatalf("sent %+v", next)
	}

	// While they are on, their email is changed only by somebody who may send.
	maySend := func(effect string) {
		t.Helper()
		if auth.PlacesDecide() {
			may := slices.Clone(mails)
			if effect == "allow" {
				may = append(may, "campaigns/send")
			}
			mayToo(t, ctx, operator, person, may...)
			return
		}
		operator.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": person,
			"verb": "execute", "resourceType": "app:campaigns/send", "effect": effect}))
	}
	ask := filepath.Join(program, "templates", "ask.txt")
	words, err := os.ReadFile(ask)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ask, append([]byte("Hello. "), words...), 0o600); err != nil {
		t.Fatal(err)
	}
	maySend("deny")
	run(head, "the instance refused", "email-apply", "--account", "self", "--dir", program)
	maySend("allow")
	run(head, "", "email-apply", "--account", "self", "--dir", program)

	// Through its link the buyer writes, and the approver reads a verified
	// buyer's review that waits.
	form := url.Values{"requestToken": {opened.Query().Get("t")}, "productHandle": {"sample-item"}, "body": {"It works."}, "title": {"Good"}, "rating": {"2"}, "authorName": {"B."}}
	if a := askSite(t, ctx, public, host, http.MethodPost, "/_memql/forms/reviews/review", form.Encode(),
		map[string]string{"Origin": "https://" + host, "Content-Type": "application/x-www-form-urlencoded"}); a.code != http.StatusSeeOther || a.header.Get("Location") != "/reviews/thank-you" {
		t.Fatalf("the review was answered %d to %s", a.code, a.header.Get("Location"))
	}
	waiting := run(head, "", "reviews", "--site", site, "--state", "waiting")["reviews"].([]any)
	if len(waiting) != 1 {
		t.Fatalf("waiting %v", waiting)
	}
	if seen := run(head, "", "review", "--site", site, "--id", fmt.Sprint(waiting[0].(map[string]any)["id"])); seen["review"] != "It works." || !strings.HasPrefix(fmt.Sprint(seen["verifiedBuyer"]), "Verified") {
		t.Fatalf("the approver reads %v", seen)
	}

	// After one click in the email nobody writes to them again.
	oneClick, err := url.Parse(strings.Trim(mail.Headers["List-Unsubscribe"], "<>"))
	if err != nil || oneClick.Host != host {
		t.Fatalf("the opt-out is %q", mail.Headers["List-Unsubscribe"])
	}
	if a := askSite(t, ctx, public, host, http.MethodPost, oneClick.RequestURI(), "List-Unsubscribe=One-Click", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); a.code != http.StatusOK {
		t.Fatalf("the one-click answered %d", a.code)
	}
	shop.sell(3, buyer, "Other item", "other-item", 21)
	shop.sell(4, "second@example.test", "Other item", "other-item", 22)
	pass()
	mailed("opted out", buyer, 2)
	mailed("another buyer", "second@example.test", 1)

	// Stopped, a due order brings nothing.
	if held := run(head, "", "review-settings", "--site", site, "--invite", "off"); !strings.Contains(fmt.Sprint(held["policy"]), "3 sent · 1 opted out") {
		t.Fatalf("the settings show %v", held["policy"])
	}
	shop.sell(5, "third@example.test", "Sample item", "sample-item", 21)
	pass()
	mailed("stopped", "third@example.test", 0)

	// Nothing the instance keeps names a buyer.
	var kept int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM "MemoryNodes" WHERE payload::text ILIKE '%second@example.test%')
 + (SELECT count(*) FROM deployables_review_invitations i WHERE i::text ILIKE '%example.test%') + (SELECT count(*) FROM deployables_review_requests r WHERE r::text ILIKE '%example.test%')`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("%d rows keep a buyer's address, %v", kept, err)
	}
}
