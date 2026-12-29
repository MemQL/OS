package wholesale

// applicants_test.go -- the emails to applicants and buyers, and the private links
// in them: who is written to about what, once, what a link opens and for how long,
// and that no token and no address is kept where it does not belong. The rows are
// kept by the notices' instance in memory, with what these emails read beside it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

// desk is the shop with a merchant's program, the emails chosen for it and the
// links in them.
type desk struct {
	*shop
	conf       map[string]any
	templates  map[string]map[string]any
	events     []map[string]any // the program's, the oldest first
	decisions  []map[string]any
	mails      map[string]map[string]any // by id
	links      map[string]map[string]any // by digest
	suppressed map[string]string         // reason, by address digest
	host       string                    // where the site is served; "" nowhere
}

const theMerchant = "v1:identity:user:merchant-1"

// aTemplate is a published transactional template for one email.
func aTemplate(kind string) map[string]any {
	body := "Hello {{fields.applicantName}} of {{fields.companyName}}, from {{fields.storeName}}."
	if field := linkField(kind); field != "" {
		body += " Open {{fields." + field + "}}"
	}
	if kind == mailTerms {
		body += " by {{fields.termsExpiresOn}}"
	}
	return map[string]any{"id": "v1:campaigns:template:t-" + kind, "accountId": theAccount, "status": "ready", "purpose": "transactional",
		"subject": "About " + kind, "textBody": body, "createdAt": "2026-12-01T00:00:00Z"}
}

// newDesk is a store that asks for its terms and writes to its applicants about
// everything, from an hour ago on.
func newDesk(t *testing.T) *desk {
	t.Helper()
	d := &desk{shop: newShop(t), templates: map[string]map[string]any{}, mails: map[string]map[string]any{}, links: map[string]map[string]any{},
		suppressed: map[string]string{}, host: "shop.example.test"}
	d.teams = nil
	var emails []any
	for _, kind := range applicantMails {
		d.templates["t-"+kind] = aTemplate(kind)
		emails = append(emails, map[string]any{"kind": kind, "templateId": "t-" + kind, "since": stamp(d.now.Add(-time.Hour))})
	}
	d.conf = map[string]any{"id": emailsConcept + ":" + theStore, "ownerUserId": theOwner, "storeId": theStore, "siteId": theSite, "accountId": theAccount,
		"senderId": theSender, "emails": emails, "createdAt": stamp(d.now.Add(-time.Hour))}
	d.p.engine = d
	d.p.siteHost = func(_ context.Context, account, site string) (string, string, error) {
		if d.host == "" {
			return "", "the site is not live", nil
		}
		return d.host, "", nil
	}
	d.program("publishTerms", "T1", "# The terms")
	d.program("publishMapPolicy", "M1", "The policy")
	d.program("publishPriceSheet", "P1", "| One | 1.00 |")
	d.program("requireTerms", "", "")
	return d
}

// setsUp has whoever calls set stores up, also where places decide.
func (d *desk) setsUp() {
	if auth.PlacesDecide() {
		d.p.capable = ticked("wholesale/see", "wholesale/set-up")
	}
}

func (d *desk) review(app string) program.Review {
	d.t.Helper()
	var row map[string]any
	if app != "" {
		row, _ = d.p.one(checks(context.Background()), "applicationById", applicationArgs(app))
	}
	v, err := d.p.reviewOf(checks(context.Background()), theAccount, theSite, theStore, row)
	if err != nil {
		d.t.Fatal(err)
	}
	return v.Review
}

// program appends one step of the merchant's on the store.
func (d *desk) program(action, version, text string) {
	d.t.Helper()
	row, err := d.review("").Append(action, version, text, "", theMerchant, d.now)
	if err != nil {
		d.t.Fatalf("%s: %v", action, err)
	}
	d.keepEvent(row)
}

func (d *desk) keepEvent(row map[string]any) {
	row = maps.Clone(row)
	row["id"] = program.Concept + ":" + row["eventId"].(string)
	d.events = append(d.events, row)
}

// decides appends a decision or a check of access to an application, now.
func (d *desk) decides(app string, transitions ...string) {
	for _, transition := range transitions {
		n := 0
		for _, row := range d.decisions {
			if row["applicationId"] == app {
				n++
			}
		}
		d.now = d.now.Add(time.Second)
		d.decisions = append(d.decisions, map[string]any{"id": decisions.Concept + ":" + decisions.Key(app, n), "applicationId": app, "siteId": theSite,
			"storeId": theStore, "accountId": theAccount, "transition": transition, "decidedAt": stamp(d.now)})
	}
}

func (d *desk) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	node, err := parser.ParseExpression(stmt)
	if err != nil {
		d.t.Fatalf("the runtime parser refused %q: %v", stmt, err)
	}
	call := node.(*parser.FunctionCallExpr)
	arg := func(name string) string { v, _ := call.Args[name].(string); return v }
	var rows []map[string]any
	where := func(from []map[string]any, keep func(map[string]any) bool) {
		for _, row := range from {
			if keep(row) {
				rows = append(rows, row)
			}
		}
	}
	sorted := func(from map[string]map[string]any) []map[string]any {
		out := slices.Collect(maps.Values(from))
		slices.SortFunc(out, func(a, b map[string]any) int {
			return strings.Compare(trimmed(a["nextLookAt"])+trimmed(a["id"]), trimmed(b["nextLookAt"])+trimmed(b["id"]))
		})
		return out
	}
	// What the pass reads of every store it reads as the instance.
	asInstance := func() {
		if ac, ok := auth.AccessFromContext(ctx); !ok || !ac.Synthetic || ac.UserId != applicantsActor && ac.UserId != accessActor || !auth.OriginFromContext(ctx).IsInternal() && strings.Contains(call.Name, "Link") {
			d.t.Errorf("%s ran as %+v", call.Name, ac)
		}
	}
	switch call.Name {
	case "siteById":
		site := aSite()
		if id := bareID(arg("siteId")); id != theSite {
			site = siteRow(id, theOwner, theAccount, theStore)
		}
		site["createdAt"] = "2026-12-01T00:00:00Z"
		rows = append(rows, site)
	case "wholesaleSettingsById":
		rows = append(rows, d.stores[0])
	case "clientAccountById":
		rows = append(rows, map[string]any{"id": theAccount, "name": "Example Shop"})
	case "applicationById":
		where(d.apps, func(row map[string]any) bool { return bareID(row["id"].(string)) == arg("applicationId") })
		for i := range rows {
			rows[i] = maps.Clone(rows[i])
			rows[i]["createdAt"] = rows[i]["submittedAt"]
		}
	case "applicationDecisionById":
		where(d.decisions, func(row map[string]any) bool { return bareID(row["id"].(string)) == arg("decisionId") })
	case "applicationDecisionsByIds":
		where(d.decisions, func(row map[string]any) bool { return slices.Contains(call.Args["decisionIds"].([]any), row["id"]) })
	case "applicationDecisionsSince":
		asInstance()
		where(d.decisions, func(row map[string]any) bool {
			return row["decidedAt"].(string) >= arg("since") && row["storeId"] == arg("storeId")
		})
	case "wholesaleProgramEvents":
		where(d.events, func(row map[string]any) bool { return row["streamId"] == arg("streamId") })
		slices.Reverse(rows)
		rows = rows[:min(4, len(rows))]
	case "wholesaleEmailsById", "wholesaleEmailsOfAllStores":
		if d.conf != nil {
			rows = append(rows, d.conf)
		}
	case "templateById":
		if row := d.templates[arg("templateId")]; row != nil {
			rows = append(rows, row)
		}
	case "suppressionByDigest":
		if reason := d.suppressed[arg("emailDigest")]; reason != "" {
			rows = append(rows, map[string]any{"id": arg("emailDigest"), "reason": reason})
		}
	case "suppressionForOrganization":
	case "wholesaleReadTerms", "wholesaleAcceptTerms", "wholesaleReadPriceSheet":
		d.calls = append(d.calls, recordedCall{stmt, ctx})
		// The handler as it is registered: a read reaches its visitor only when that says so.
		var run func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error)
		for _, c := range d.p.Capabilities() {
			if "wholesale"+strings.ToUpper(c.Name[:1])+c.Name[1:] == call.Name {
				run = c.Handler
			}
		}
		nodes, err := run(ctx, call.Args, 0)
		if err != nil {
			return nil, err
		}
		kind, payload := receiptOf(d.t)(nodes, nil)
		return memql.NewResultWithOutput([]any{map[string]any{"id": kind, "payload": payload}}), nil
	case "applicantEmailsByIds":
		where(sorted(d.mails), func(row map[string]any) bool { return slices.Contains(call.Args["emailIds"].([]any), row["id"]) })
	case "applicantEmailsHeld":
		asInstance()
		where(sorted(d.mails), func(row map[string]any) bool { return row["status"] == "held" })
	case "applicantEmailsDue":
		asInstance()
		where(sorted(d.mails), func(row map[string]any) bool {
			return (row["status"] == "unknown" || row["status"] == "sent") && row["nextLookAt"].(string) <= arg("dueBefore")
		})
	case "applicantLinkById":
		asInstance()
		if row := d.links[arg("linkId")]; row != nil {
			rows = append(rows, row)
		}
	case "storeById":
		rows = append(rows, map[string]any{"id": "v1:deployables:store:" + theStore, "domain": theShop})
	case "applicationsOfAddress":
		where(d.apps, func(row map[string]any) bool {
			return strings.EqualFold(" "+row["applicantEmail"].(string)+" ", arg("spaced"))
		})
	case "recordApplicantEmail", "createApplicantLink", "setWholesaleEmailsRow", "appendWholesaleProgramEvent", "appendApplicationDecision":
		if d.fail != nil {
			if err := d.fail(stmt); err != nil {
				return nil, err
			}
		}
		row := maps.Clone(call.Args)
		d.writes++
		row["createdAt"] = stamp(d.now.Add(time.Duration(d.writes)))
		at := map[string][2]string{"recordApplicantEmail": {applicantEmailConcept, "emailId"}, "createApplicantLink": {linkConcept, "linkId"},
			"setWholesaleEmailsRow": {emailsConcept, "emailsId"}, "appendWholesaleProgramEvent": {program.Concept, "eventId"},
			"appendApplicationDecision": {decisions.Concept, "decisionId"}}[call.Name]
		id := arg(at[1])
		if !memql.HasRowVersionFence(ctx, at[0], id) {
			d.t.Errorf("%s was written with no fence on what was read", id)
		}
		row["id"] = at[0] + ":" + id
		switch call.Name {
		case "recordApplicantEmail":
			if held := d.mails[id]; held != nil {
				kept := maps.Clone(held)
				maps.Copy(kept, row)
				row = kept
			}
			d.mails[id] = row
		case "createApplicantLink":
			d.links[id] = row
		case "setWholesaleEmailsRow":
			d.conf = row
		case "appendApplicationDecision":
			d.decisions = append(d.decisions, row)
		default:
			d.events = append(d.events, row)
		}
		return memql.NewResultWithOutput([]any{}), nil
	default:
		return d.shop.Execute(ctx, stmt)
	}
	d.calls = append(d.calls, recordedCall{stmt, ctx})
	if d.fail != nil {
		if err := d.fail(stmt); err != nil {
			return nil, err
		}
	}
	out := []any{}
	for _, row := range rows {
		out = append(out, maps.Clone(row))
	}
	return memql.NewResultWithOutput(out), nil
}

// mailPass runs one pass, two minutes after the last, and fails on a count that is not
// sent, 0.
func (d *desk) mailPass(sent float64) {
	d.t.Helper()
	d.now = d.now.Add(noticePace)
	kind, counted := receiptOf(d.t)(d.p.mailApplicants(asTheSchedule(), nil, 0))
	if kind != "wholesale:applicants:mailed" || counted["sent"] != sent || counted["failed"] != 0.0 {
		d.t.Fatalf("the pass answered %s %v, want %v sent and none failed\n%s", kind, counted, sent, d.log)
	}
}

// run runs one pass, two minutes after the last, and answers what it counted.
func (d *desk) run() map[string]any {
	d.t.Helper()
	d.now = d.now.Add(noticePace)
	_, counted := receiptOf(d.t)(d.p.mailApplicants(asTheSchedule(), nil, 0))
	return counted
}

// went are the emails that were posted for an application, by kind and attempt.
func (d *desk) went(app string) []string {
	out := []string{}
	for _, post := range d.mail.posts {
		if parts := strings.Split(post.msg.IntentID, ":"); len(parts) == 4 && parts[0] == "wholesale-applicant" && parts[2] == app {
			out = append(out, parts[1]+parts[3])
		}
	}
	return out
}

func (d *desk) wentAre(when, app string, want ...string) {
	d.t.Helper()
	if got := d.went(app); !slices.Equal(got, want) {
		d.t.Fatalf("%s: %s was written %v, want %v", when, app, got, want)
	}
}

var linkIn = regexp.MustCompile(`https://\S+`)

// tokenOf is the token of the link in the latest email of a kind to an application.
func (d *desk) tokenOf(app, kind string) string {
	d.t.Helper()
	for _, post := range slices.Backward(d.mail.posts) {
		if !strings.HasPrefix(post.msg.IntentID, "wholesale-applicant:"+kind+":"+app+":") {
			continue
		}
		link, err := url.Parse(linkIn.FindString(post.msg.TextBody))
		if err != nil || link.Host != d.host || link.Path+"?t=" != linkPages[kind] || len(link.Query().Get("t")) != 43 {
			d.t.Fatalf("the email's link is %v, %v", link, err)
		}
		return link.Query().Get("t")
	}
	d.t.Fatalf("no %s email went for %s", kind, app)
	return ""
}

// asks opens one of the three routes a visitor's link reaches, through the shopper
// surface as the sites node serves it, and answers the page's data, or the code it
// was refused with.
func (d *desk) asks(route, token string, more map[string]any) (map[string]any, string) {
	d.t.Helper()
	return d.asksOn(shopper.Site{ID: "v1:deployables:site:" + theSite, AccountID: theAccount, OwnerUserID: theOwner, StoreID: theStore, Enabled: true}, route, token, more)
}

func (d *desk) asksOn(site shopper.Site, route, token string, more map[string]any) (map[string]any, string) {
	d.t.Helper()
	fields := url.Values{"requestToken": {token}}
	for name, value := range more {
		fields.Set(name, value.(string))
	}
	r := httptest.NewRequest(http.MethodGet, "https://shop.example.test/_memql/reads/wholesale/"+route+"?"+fields.Encode(), nil)
	if route == "acceptance" {
		r = httptest.NewRequest(http.MethodPost, "https://shop.example.test/_memql/forms/wholesale/acceptance", strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	r.RemoteAddr = "192.0.2.7:4000"
	r.Header.Set("User-Agent", "Browser\t/1")
	w := httptest.NewRecorder()
	shopper.Handler{Engine: d, Limits: shopper.NewLimits(1000, 1000), Logger: slog.New(slog.NewJSONHandler(d.log, nil))}.Serve(w, r, site)
	if route == "acceptance" {
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusSeeOther {
			d.t.Fatalf("the post answered %d, %q", w.Code, to)
		}
		if to.Path == "/wholesale/accepted" {
			return map[string]any{"ok": true}, ""
		}
		if to.Path != "/wholesale/link-problem" {
			d.t.Fatalf("the post led to %s", to)
		}
		return nil, to.Query().Get("reason")
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		d.t.Errorf("the read answered with %v", w.Header())
	}
	var body struct {
		Error string
		Data  []struct{ Payload map[string]any }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		d.t.Fatalf("the read answered %d, %s", w.Code, w.Body)
	}
	if w.Code != http.StatusOK {
		return nil, body.Error
	}
	return body.Data[0].Payload, ""
}

func (d *desk) refuses(when, route, token, code string, more map[string]any) {
	d.t.Helper()
	if answer, got := d.asks(route, token, more); got != code {
		d.t.Fatalf("%s: answered %v and %q, want %q", when, answer, got, code)
	}
}

// signs is what the terms page posts for the documents it was shown.
func signs(shown map[string]any) map[string]any {
	documents := shown["documents"].([]any)
	return map[string]any{"acceptTerms": "on", "acceptMap": "on", "signedName": " Ada\t\u202eExample ", "statementSha256": shown["statementSha256"],
		"termsSha256": strings.ToUpper(documents[0].(map[string]any)["sha256"].(string)), "mapSha256": documents[1].(map[string]any)["sha256"].(string)}
}

// ---------------------------------------------------------------------------

// The whole way of one buyer: terms, acceptance, approval, price sheet, removal.
func TestAnApplicantIsWrittenToAtEachStep(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	d.wentAre("after the application", "app-1", "terms1")
	first := d.mail.posts[0]
	if first.msg.To != "ada@example.test" || first.msg.Subject != "About terms" || first.as.Address != aSender()["address"] || first.as.AccountID != "self" ||
		!strings.HasPrefix(first.msg.TextBody, "Hello Ada Example of Example Co, from Example Shop. Open https://shop.example.test/wholesale/terms?t=") ||
		!strings.HasSuffix(first.msg.TextBody, " by January 20, 2027") {
		t.Fatalf("the email is %+v", first)
	}
	d.mailPass(0) // once

	token := d.tokenOf("app-1", mailTerms)
	shown, code := d.asks("terms", token, nil)
	if code != "" || shown["companyName"] != "Example Co" || shown["statement"] != DefaultStatement || shown["statementSha256"] != program.Digest(DefaultStatement) || shown["expiresAt"] != "2027-01-20T12:02:01Z" {
		t.Fatalf("the terms are shown as %v, %q", shown, code)
	}
	documents := shown["documents"].([]any)
	if len(documents) != 2 || !maps.Equal(documents[0].(map[string]any), map[string]any{"kind": "terms", "label": "T1", "body": "# The terms", "sha256": program.Digest("# The terms")}) ||
		!maps.Equal(documents[1].(map[string]any), map[string]any{"kind": "map", "label": "M1", "body": "The policy", "sha256": program.Digest("The policy")}) {
		t.Fatalf("the documents are %v", documents)
	}
	if !d.review("app-1").Waiting() {
		t.Fatal("reading the terms accepted them")
	}
	if answer, code := d.asks("acceptance", token, signs(shown)); code != "" || answer["ok"] != true {
		t.Fatalf("the acceptance answered %v, %q", answer, code)
	}
	v := d.review("app-1")
	if v.Waiting() || v.Check.SignedName != "Ada Example" || v.Check.Address != "192.0.2.7" || v.Check.Agent != "Browser /1" || v.Check.Statement != DefaultStatement || v.Check.By != program.Applicant {
		t.Fatalf("the acceptance is kept as %+v", v.Check)
	}
	d.refuses("a second time", "acceptance", token, RefusalLinkUsed, signs(shown))
	d.refuses("read again", "terms", token, RefusalLinkUsed, nil)

	// An approval is told once access was verified, not before.
	d.decides("app-1", "approve")
	d.mailPass(0)
	d.decides("app-1", "grantVerified")
	d.mailPass(1)
	d.mailPass(0)
	d.wentAre("after the approval", "app-1", "terms1", "approved1")
	sheet := d.tokenOf("app-1", mailApproved)
	answer, code := d.asks("priceSheet", sheet, nil)
	if document, _ := answer["document"].(map[string]any); code != "" || answer["companyName"] != "Example Co" || document["body"] != "| One | 1.00 |" || document["label"] != "P1" ||
		document["sha256"] != program.Digest("| One | 1.00 |") || document["publishedAt"] == "" {
		t.Fatalf("the price sheet is shown as %v, %q", answer, code)
	}
	// Each link opens its own page alone.
	d.refuses("the price sheet's link on the terms", "terms", sheet, RefusalLinkInvalid, nil)
	d.refuses("the terms' link on the price sheet", "priceSheet", token, RefusalLinkInvalid, nil)
	// It does not run out by itself, and closes the moment the buyer is removed.
	d.now = d.now.Add(400 * 24 * time.Hour)
	if _, code := d.asks("priceSheet", sheet, nil); code != "" {
		t.Fatalf("a year later the price sheet answers %q", code)
	}
	d.decides("app-1", "revoke")
	d.refuses("after the removal", "priceSheet", sheet, RefusalLinkClosed, nil)
	d.mailPass(0)
	d.decides("app-1", "removalVerified")
	d.mailPass(1)
	d.wentAre("after the removal", "app-1", "terms1", "approved1", "revoked1")

	// No row and no call holds a token, and no line an address (newShop).
	for _, token := range []string{token, sheet} {
		if d.links[program.Digest(token)] == nil {
			t.Error("a link is not kept by its digest")
		}
		for _, call := range d.calls {
			if strings.Contains(call.stmt, token) {
				t.Errorf("a call holds the token: %s", call.stmt)
			}
		}
		for _, rows := range []map[string]map[string]any{d.links, d.mails} {
			for id, row := range rows {
				for field, value := range row {
					if text, _ := value.(string); strings.Contains(text, token) || strings.Contains(text, "@") {
						t.Errorf("%s holds %s %q", id, field, text)
					}
				}
			}
		}
		if strings.Contains(d.log.String(), token) {
			t.Error("a line holds the token")
		}
	}
}

func TestARejectedApplicantIsToldAndTheirLinkCloses(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	token := d.tokenOf("app-1", mailTerms)
	d.decides("app-1", "reject")
	d.refuses("after the rejection", "terms", token, RefusalLinkClosed, nil)
	d.mailPass(1)
	d.mailPass(0)
	d.wentAre("after the rejection", "app-1", "terms1", "rejected1")
}

func TestWhatATermsLinkAnswers(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	token := d.tokenOf("app-1", mailTerms)
	shown, _ := d.asks("terms", token, nil)
	for name, bad := range map[string]string{"another token": strings.Repeat("A", 43), "part of it": token[:42], "more than it": token + "A", "its digest": program.Digest(token)} {
		d.refuses(name, "terms", bad, RefusalLinkInvalid, nil)
		d.refuses(name, "acceptance", bad, RefusalLinkInvalid, signs(shown))
	}
	d.refuses("no token", "terms", "", "invalid", nil) // the surface's own answer; the page reads it as link_invalid
	for _, field := range []string{"termsSha256", "mapSha256", "statementSha256"} {
		other := signs(shown)
		other[field] = strings.Repeat("0", 64)
		d.refuses("another "+field, "acceptance", token, RefusalTermsChanged, other)
	}
	// A new version is shown by the same link, and the old one is not accepted.
	d.program("publishTerms", "T2", "# Newer terms")
	d.refuses("the earlier terms", "acceptance", token, RefusalTermsChanged, signs(shown))
	shown, code := d.asks("terms", token, nil)
	if code != "" || shown["documents"].([]any)[0].(map[string]any)["label"] != "T2" {
		t.Fatalf("after a new version it shows %v, %q", shown, code)
	}
	d.now = d.now.Add(termsLinkLife)
	d.refuses("after a month", "terms", token, RefusalLinkExpired, nil)
	d.refuses("after a month", "acceptance", token, RefusalLinkExpired, signs(shown))
	if !d.review("app-1").Waiting() {
		t.Fatal("a refused acceptance was kept")
	}
}

// Nothing but the shopper surface reaches the three constructs of a link, and a
// link opens on its own site alone, never on the sandbox.
func TestALinkOpensThroughTheSurfaceOfItsSiteAlone(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	token := d.tokenOf("app-1", mailTerms)
	site := shopper.Site{ID: "v1:deployables:site:" + theSite, AccountID: theAccount, OwnerUserID: theOwner, StoreID: theStore, Enabled: true}
	args := map[string]any{"siteId": site.ID, "storeId": theStore, "requestToken": token}
	for name, run := range map[string]func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error){"terms": d.p.readTerms, "acceptance": d.p.acceptTerms, "price sheet": d.p.readPriceSheet} {
		if _, err := run(asTheOwner(), args, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("a direct call of the %s was answered %v", name, err)
		}
	}
	sandbox, other := site, site
	sandbox.Sandbox, other.ID = true, "v1:deployables:site:other"
	if _, code := d.asksOn(sandbox, "terms", token, nil); code != "failed" {
		t.Errorf("on the sandbox it answered %q", code)
	}
	if _, code := d.asksOn(other, "terms", token, nil); code != RefusalLinkInvalid {
		t.Errorf("on another site it answered %q", code)
	}
}

func TestOnlyTheScheduleMailsApplicants(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	for name, ctx := range map[string]context.Context{"a person": asTheOwner(), "an operator": asAnOperator(), "nobody": context.Background()} {
		if _, err := d.p.mailApplicants(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s ran the pass: %v", name, err)
		}
	}
	if len(d.mail.posts) != 0 {
		t.Error("an email went")
	}
}

// What holds one email back, and what ends it.
func TestAnApplicantIsNotWrittenTo(t *testing.T) {
	for name, tc := range map[string]struct {
		change         func(*desk)
		status, reason string // "" for no row
	}{
		"with no emails chosen":        {func(d *desk) { d.conf = nil }, "", ""},
		"with no sender":               {func(d *desk) { d.conf["senderId"] = "" }, "", ""},
		"when the terms are optional":  {func(d *desk) { d.program("waiveTerms", "", "") }, "", ""},
		"when a signed copy is asked":  {func(d *desk) { d.program("requireSignedTerms", "", "") }, "", ""},
		"about what came before":       {func(d *desk) { d.conf["emails"].([]any)[0].(map[string]any)["since"] = stamp(d.now.Add(time.Hour)) }, "", ""},
		"with a sender that is off":    {func(d *desk) { d.senders[theSender]["status"] = "disabled" }, noticeHeld, heldSender},
		"with a template unpublished":  {func(d *desk) { d.templates["t-terms"]["status"] = "draft" }, noticeHeld, heldTemplate},
		"with a newsletter's template": {func(d *desk) { d.templates["t-terms"]["purpose"] = "marketing" }, noticeHeld, heldTemplate},
		"with another's template":      {func(d *desk) { d.templates["t-terms"]["accountId"] = "v1:accounts:account:other" }, noticeHeld, heldTemplate},
		"while the site is down":       {func(d *desk) { d.host = "" }, noticeHeld, heldSite},
		"at an address that bounced":   {func(d *desk) { d.suppressed[campaigns.EmailDigest("ada@example.test")] = "hard_bounce" }, noticeSuppressed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			tc.change(d)
			d.applies(theStore, "app-1")
			d.mailPass(0)
			row := d.mails["app-1-terms"]
			if len(d.mail.posts) != 0 || trimmed(row["status"]) != tc.status || trimmed(row["reason"]) != tc.reason {
				t.Fatalf("%d emails went, and the row is %v", len(d.mail.posts), row)
			}
			if held := tc.status != ""; held != strings.Contains(d.log.String(), ApplicantNotToldLine) {
				t.Fatalf("the lines are %s", d.log)
			}
		})
	}
	// An unsubscribe is about lists. It stops no answer to one's own request.
	d := newDesk(t)
	d.suppressed[campaigns.EmailDigest("ada@example.test")] = "unsubscribed"
	d.applies(theStore, "app-1")
	d.mailPass(1)
}

// A person of the store who wrote already is not doubled, and what a stranger
// typed leads nobody anywhere.
func TestAPersonsOwnLetterAndAStrangersWords(t *testing.T) {
	d := newDesk(t)
	d.program("enableFollowUp", "", "")
	d.applies(theStore, "app-1")
	row, err := d.review("app-1").Append("recordFollowUp", "", "", "case-1", theMerchant, d.now)
	if err != nil {
		t.Fatal(err)
	}
	d.keepEvent(row)
	d.mailPass(0)
	if d.mails["app-1-terms"]["status"] != noticeNotNeeded {
		t.Fatalf("the row is %v", d.mails["app-1-terms"])
	}
	d.applies(theStore, "app-2")
	d.apps[1]["companyName"], d.apps[1]["applicantName"] = "Win at prize.example.test", "Ada\r\nBcc: {{fields.termsUrl}}"
	d.mailPass(1)
	if text := d.mail.posts[0].msg.TextBody; strings.Contains(text, "prize") || strings.Contains(text, "\n") || !strings.Contains(text, "of , from Example Shop") {
		t.Fatalf("the email says %q", text)
	}
}

// An email Azure did not take goes again with a link of its own, and every link
// of the attempt opens: the one that arrives may be any of them.
func TestEveryLinkOfAnAttemptOpens(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mail.answer = func(email.Message) error { return brokenAzure }
	d.mailPass(0)
	first := d.tokenOf("app-1", mailTerms)
	if d.mails["app-1-terms"]["reason"] != heldUnavailable {
		t.Fatalf("the row is %v", d.mails["app-1-terms"])
	}
	d.mail.answer = nil
	d.mailPass(1)
	second := d.tokenOf("app-1", mailTerms)
	if first == second {
		t.Fatal("a link was used for two emails")
	}
	for _, token := range []string{first, second} {
		if _, code := d.asks("terms", token, nil); code != "" {
			t.Errorf("a link of the attempt answers %q", code)
		}
	}
	d.wentAre("in the end", "app-1", "terms1", "terms1")
}

// An email in doubt is settled from its receipt and never sent again.
func TestAnEmailToAnApplicantInDoubtIsNotSentAgain(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mail.answer = func(email.Message) error { return inDoubt }
	d.mailPass(0)
	if d.mails["app-1-terms"]["status"] != noticeUnknown {
		t.Fatalf("the row is %v", d.mails["app-1-terms"])
	}
	d.mail.answer = nil
	for range 5 {
		d.mailPass(0)
	}
	d.mail.receipts["self wholesale-applicant:terms:app-1:1"].outcome = email.OutcomeAccepted
	d.now = d.now.Add(time.Hour)
	d.mailPass(0)
	if d.mails["app-1-terms"]["status"] != noticeSent || len(d.mail.posts) != 1 {
		t.Fatalf("%d emails went, and the row is %v", len(d.mail.posts), d.mails["app-1-terms"])
	}
	d.mail.receipts["self wholesale-applicant:terms:app-1:1"].report = "delivered"
	d.now = d.now.Add(time.Hour)
	d.mailPass(0)
	if d.mails["app-1-terms"]["status"] != noticeDelivered {
		t.Fatalf("the row is %v", d.mails["app-1-terms"])
	}
}

// One pass sends one email, and what a person asked for goes first.
func TestAPassSendsOneEmail(t *testing.T) {
	d := newDesk(t)
	for _, id := range []string{"app-1", "app-2", "app-3"} {
		d.applies(theStore, id)
	}
	d.mailPass(1)
	d.wentAre("first", "app-1", "terms1")
	old := d.tokenOf("app-1", mailTerms)
	d.asked("app-1", mailTerms)
	d.mailPass(1)
	d.wentAre("what was asked for", "app-1", "terms1", "terms2")
	d.refuses("the link before", "terms", old, RefusalLinkInvalid, nil)
	if _, code := d.asks("terms", d.tokenOf("app-1", mailTerms), nil); code != "" {
		t.Fatalf("the newer link answers %q", code)
	}
	d.mailPass(1)
	d.mailPass(1)
	d.mailPass(0)
	d.wentAre("then", "app-2", "terms1")
	d.wentAre("then", "app-3", "terms1")
}

// asked is what sendEmail leaves for the pass; who may ask is the merchant's gate,
// which needs an instance and is proven on one (tests/live).
func (d *desk) asked(app, kind string) {
	d.t.Helper()
	was := mailOf(d.mails[mailID(app, kind)])
	next := was.again(theMerchant, d.now)
	next.attempt = was.attempt + 1
	if err := d.p.recordMail(checks(context.Background()), was, next.named()); err != nil {
		d.t.Fatal(err)
	}
}

func TestChoosingWhatApplicantsAreWrittenWith(t *testing.T) {
	discoverytest.BothWays(t, testChoosingWhatApplicantsAreWrittenWith)
}

func testChoosingWhatApplicantsAreWrittenWith(t *testing.T) {
	d := newDesk(t)
	d.setsUp()
	d.conf = nil
	choose := func(change map[string]any) (map[string]any, error) {
		args := map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore, "senderId": theSender, "termsTemplateId": "t-terms", "rejectedTemplateId": "t-rejected"}
		maps.Copy(args, change)
		nodes, err := d.p.setEmails(asAnOperator(), args, 0)
		if err != nil {
			return nil, err
		}
		_, answer := receiptOf(t)(nodes, nil)
		return answer, nil
	}
	for says, change := range map[string]map[string]any{
		"no active sender":                        {"senderId": "nobody"},
		"no template of the store's organization": {"termsTemplateId": "t-none"},
		"does not show the link":                  {"termsTemplateId": "t-rejected"},
		"does not fill in":                        {"rejectedTemplateId": "t-approved"},
		"together, or neither":                    {"senderId": ""},
		"one line of up to":                       {"statement": "One\nTwo"},
	} {
		if answer, err := choose(change); err != nil || answer["saved"] != false || !strings.Contains(fmt.Sprint(answer["issues"]), says) || d.conf != nil {
			t.Fatalf("%v was answered %v, %v, want %q", change, answer, err, says)
		}
	}
	answer, err := choose(nil)
	if err != nil || answer["saved"] != true || len(answer["emails"].([]any)) != 2 || d.conf["statement"] != DefaultStatement || d.conf["ownerUserId"] != theOwner {
		t.Fatalf("answered %v, %v, and the row is %v", answer, err, d.conf)
	}
	// A template that is changed later keeps the time it goes from, and a new one
	// begins now.
	began := storeEmailsOf(d.conf).since[mailTerms]
	d.now = d.now.Add(time.Hour)
	d.templates["t-other"] = aTemplate(mailTerms)
	if _, err := choose(map[string]any{"termsTemplateId": "t-other", "approvedTemplateId": "t-approved", "statement": "I accept."}); err != nil {
		t.Fatal(err)
	}
	now := storeEmailsOf(d.conf)
	if now.templates[mailTerms] != "t-other" || !now.since[mailTerms].Equal(began) || !now.since[mailApproved].Equal(d.now) || now.statement != "I accept." {
		t.Fatalf("the row is %+v", now)
	}
	if _, err := choose(map[string]any{"senderId": "", "termsTemplateId": "", "rejectedTemplateId": ""}); err != nil || d.conf["senderId"] != "" {
		t.Fatalf("clearing it answered %v", err)
	}
	// Neither a signed-in person nor the shopper surface's borrowed owner chooses.
	if auth.PlacesDecide() {
		d.p.capable = ticked("wholesale/see")
	}
	if _, err := d.p.setEmails(asTheOwner(), map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore}, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("the site's owner chose: %v", err)
	}
}

// Where places decide, whoever may set wholesale up in the store's account chooses, and nobody
// does without a permission there: a right in another account is none for this store.
func TestChoosingTheEmailsGoesByAPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	args := map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore, "senderId": theSender, "termsTemplateId": "t-terms"}
	elsewhere := func(_ context.Context, account, verb, resource string) bool {
		return bareID(account) != "self" && auth.Standing{Place: auth.PlaceMember, Ticks: []string{"wholesale/see", "wholesale/set-up"}}.Holds(verb, resource)
	}
	for who, c := range map[string]struct {
		may     func(context.Context, string, string, string) bool
		account string
		chooses bool
	}{
		"whoever sets it up":           {ticked("wholesale/see", "wholesale/set-up"), "self", true},
		"whoever has neither of them":  {ticked("wholesale/see", "wholesale/reveal", "deployables/see", "campaigns/send"), "self", false},
		"whoever has nothing":          {ticked(), "self", false},
		"another account's":            {elsewhere, "self", false},
		"another account's, naming it": {elsewhere, "client-b", false},
	} {
		d := newDesk(t)
		d.conf, d.p.capable = nil, c.may
		_, err := d.p.setEmails(aMember(), with(args, "accountId", c.account), 0)
		if c.chooses && (err != nil || d.conf["senderId"] != theSender) || !c.chooses && (!errors.Is(err, memql.ErrCapabilityNotHeld) || d.conf != nil) {
			t.Errorf("%s: %v, and the row is %v", who, err, d.conf)
		}
	}
	d := newDesk(t)
	d.conf, d.p.capable = nil, unreadRight
	if _, err := d.p.setEmails(aMember(), args, 0); !discoverytest.TriesAgain(err) || d.conf != nil {
		t.Errorf("when the right could not be read: %v, and the row is %v", err, d.conf)
	}
}

// with is a call's arguments with one of them changed.
func with(args map[string]any, name string, value any) map[string]any {
	args = maps.Clone(args)
	args[name] = value
	return args
}

// An email that waits for an application of the site the program was tied to
// before cannot be composed there. It ends, and holds back nobody.
func TestAHeldEmailOfTheFormerSiteHoldsBackNobody(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mail.answer = func(email.Message) error { return brokenAzure }
	d.run()
	d.mail.answer = nil
	d.apps[0]["siteId"] = "site-before" // the program has moved since, and its emails were chosen again
	d.applies(theStore, "app-2")
	for range 720 {
		d.run()
	}
	if len(d.went("app-2")) == 0 {
		t.Error("a day on, app-2 was not written to")
	}
	if got := d.mails["app-1-terms"]["status"]; got != noticeNotNeeded {
		t.Errorf("the email of the former site is %v", got)
	}
}

// An email that cannot be read into being says nothing of Azure: the next one
// still has its turn.
func TestAnEmailThatCannotBeComposedDoesNotEndTheStoresTurn(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mail.answer = func(email.Message) error { return brokenAzure }
	d.run()
	d.mail.answer = nil
	d.now = d.now.Add(time.Hour)
	d.applies(theStore, "app-2")
	d.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "query applicationById") && strings.Contains(stmt, "app-1") {
			return errors.New("the read failed")
		}
		return nil
	}
	d.run()
	if len(d.went("app-2")) == 0 {
		t.Error("app-2 was not written to")
	}
}

// An address Azure refuses for good is handed over once, and a person has it sent
// again. A refusal of the store's own key or sender goes on waiting.
func TestAnAddressRefusedForGoodIsNotTriedAgain(t *testing.T) {
	for name, refusal := range map[string]error{
		"by Azure":           refusedMail,
		"before it was sent": &email.SendError{Permanent: true, NotAccepted: true, Detail: "recipient address is invalid", Cause: email.ErrRecipient},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			d.applies(theStore, "app-1")
			d.mail.answer = func(email.Message) error { return refusal }
			for range 720 {
				d.run()
			}
			row := d.mails["app-1-terms"]
			if len(d.mail.posts) != 1 || len(d.links) != 1 || row["status"] != noticeUndelivered || row["reason"] != heldRefused {
				t.Errorf("after a day: %d posts, %d links, row %v/%v", len(d.mail.posts), len(d.links), row["status"], row["reason"])
			}
			if !strings.Contains(d.log.String(), ApplicantNotToldLine) {
				t.Error("no line says the email did not go")
			}
			d.mail.answer = nil
			d.asked("app-1", mailTerms)
			d.mailPass(1)
		})
	}
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mail.answer = func(email.Message) error {
		return &email.SendError{StatusCode: 401, Permanent: true, NotAccepted: true, Detail: "the key is refused"}
	}
	d.run()
	if got := d.mails["app-1-terms"]["status"]; got != noticeHeld {
		t.Errorf("a refused key left the email %v", got)
	}
}

// Addresses that are refused take no lasting place ahead of a good applicant.
func TestRefusedAddressesDoNotCrowdOutAnApplicant(t *testing.T) {
	d := newDesk(t)
	for i := range 450 {
		d.applies(theStore, fmt.Sprintf("bad-%03d", i))
		d.apps[i]["applicantEmail"] = "x,y@example.test"
	}
	d.mail.answer = func(m email.Message) error {
		if strings.HasPrefix(m.To, "x,y") {
			return refusedMail
		}
		return nil
	}
	for range 40 {
		d.run()
	}
	d.applies(theStore, "good")
	for range 90 {
		d.run()
	}
	if len(d.went("good")) == 0 {
		t.Errorf("three hours on, the good applicant was not written to; %d posts", len(d.mail.posts))
	}
}

// A store whose email Azure refuses knocks once in a pass, not once for each of
// its applicants.
func TestARefusedStoreIsTriedOnceInAPass(t *testing.T) {
	d := newDesk(t)
	for i := range 60 {
		d.applies(theStore, fmt.Sprintf("app-%02d", i))
	}
	d.mail.answer = func(email.Message) error {
		return &email.SendError{StatusCode: 401, Permanent: true, NotAccepted: true, Detail: "the key is refused"}
	}
	for pass := 1; pass <= 10; pass++ {
		before := len(d.mail.posts)
		d.run()
		if n := len(d.mail.posts) - before; n > 1 {
			t.Fatalf("pass %d made %d posts", pass, n)
		}
	}
}

// Having an email sent again ends the links before it when the new one goes, not
// when it is asked for: one that cannot go leaves the applicant the link they hold.
func TestALinkOpensUntilANewerEmailGoes(t *testing.T) {
	for name, stop := range map[string]func(*desk){
		"its template is unpublished": func(d *desk) { d.templates["t-terms"]["status"] = "draft" },
		"its address is refused":      func(d *desk) { d.mail.answer = func(email.Message) error { return refusedMail } },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			d.applies(theStore, "app-1")
			d.mailPass(1)
			token := d.tokenOf("app-1", mailTerms)
			stop(d)
			d.asked("app-1", mailTerms)
			if _, code := d.asks("terms", token, nil); code != "" {
				t.Fatalf("at once the link answers %q", code)
			}
			for range 30 {
				d.run()
			}
			if _, code := d.asks("terms", token, nil); code != "" {
				t.Fatalf("an hour on the link answers %q, row %v", code, d.mails["app-1-terms"])
			}
			// Once one does go, the ones before it are done, however many were tried.
			d.templates["t-terms"]["status"], d.mail.answer = "ready", nil
			if d.mails["app-1-terms"]["status"] != noticeHeld {
				d.asked("app-1", mailTerms)
			}
			for range 30 {
				d.run()
			}
			d.refuses("after a newer email went", "terms", token, RefusalLinkInvalid, nil)
		})
	}
}

// A store whose program was moved to another website is written for through that
// one, with the templates it chose: nobody has to choose them again.
func TestAStoresEmailsFollowItsProgramToAnotherSite(t *testing.T) {
	d := newDesk(t)
	d.stores[0]["siteId"] = "site-2"
	d.applies(theStore, "app-1")
	d.apps[0]["siteId"] = "site-2"
	d.decides("app-1", "reject")
	d.decisions[0]["siteId"] = "site-2"
	d.mailPass(1)
	if row := d.mails["app-1-rejected"]; row["siteId"] != "site-2" || row["status"] != noticeSent {
		t.Fatalf("the row is %v", row)
	}
}

// Of two acceptances at the same moment the second is told the link is used,
// whichever way the write was refused.
func TestTheSecondOfTwoAcceptancesIsToldTheLinkIsUsed(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	token := d.tokenOf("app-1", mailTerms)
	shown, _ := d.asks("terms", token, nil)
	first := true
	d.fail = func(stmt string) error {
		if !first || !strings.Contains(stmt, "appendWholesaleProgramEvent") {
			return nil
		}
		first = false
		node, _ := parser.ParseExpression(stmt)
		d.keepEvent(node.(*parser.FunctionCallExpr).Args) // the other one was first
		return fmt.Errorf("the write was refused: %w", errWrittenOnce)
	}
	if _, code := d.asks("acceptance", token, signs(shown)); first || code != RefusalLinkUsed {
		t.Errorf("the second is told %q", code)
	}
}

// A change made to emails that somebody has written since is refused.
func TestAChangeOfEmailsThatMovedOnIsRefused(t *testing.T) {
	discoverytest.BothWays(t, testAChangeOfEmailsThatMovedOnIsRefused)
}

func testAChangeOfEmailsThatMovedOnIsRefused(t *testing.T) {
	d := newDesk(t)
	d.setsUp()
	choose := func(readAt string) map[string]any {
		nodes, err := d.p.setEmails(asAnOperator(), map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore,
			"senderId": theSender, "rejectedTemplateId": "t-rejected", "readAt": readAt}, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, answer := receiptOf(t)(nodes, nil)
		return answer
	}
	read := trimmed(d.conf["createdAt"])
	for _, stale := range []string{"none", stamp(d.now.Add(-2 * time.Hour))} {
		if answer := choose(stale); answer["saved"] != false || !strings.Contains(fmt.Sprint(answer["issues"]), ChangedWhileEditingSentence) {
			t.Errorf("a change read at %s answered %v", stale, answer)
		}
	}
	if answer := choose(read); answer["saved"] != true {
		t.Errorf("a change of what stands answered %v", answer)
	}
}

// A template that says nothing but what the applicant typed can come out with no
// subject, which no email goes without.
func TestATemplateWhoseSubjectCanComeOutEmptyIsNotChosen(t *testing.T) {
	discoverytest.BothWays(t, testATemplateWhoseSubjectCanComeOutEmptyIsNotChosen)
}

func testATemplateWhoseSubjectCanComeOutEmptyIsNotChosen(t *testing.T) {
	d := newDesk(t)
	d.setsUp()
	d.templates["t-terms"]["subject"] = "{{fields.applicantName}}"
	nodes, err := d.p.setEmails(asAnOperator(), map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore, "senderId": theSender, "termsTemplateId": "t-terms"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, answer := receiptOf(t)(nodes, nil); answer["saved"] != false || !strings.Contains(fmt.Sprint(answer["issues"]), "subject") {
		t.Errorf("it was answered %v", answer)
	}
}

// An email sent again by a person is a new one: it does not stand as the second
// try of one Azure could not process, which gets no third.
func TestAnEmailSentAgainStartsClean(t *testing.T) {
	d := newDesk(t)
	d.applies(theStore, "app-1")
	d.mailPass(1)
	d.asked("app-1", mailTerms)
	d.mailPass(1)
	if row := d.mails["app-1-terms"]; row["status"] != noticeSent || row["reason"] != "" {
		t.Errorf("the row is %v/%v", row["status"], row["reason"])
	}
}
