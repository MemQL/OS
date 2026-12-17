package campaigns

// page_fakes_test.go -- the world the pages an email links to are tested in.
// pageWorker is C4's sendWorker over a sendEngine that also holds the rows a
// page reads. The sites are the rows the sites node finds for a request's
// host. Tokens are minted as a step mints them, for owner-1 as the rows spell
// the owner (stepOwner). A request goes to the page as a browser or a mail
// client sends it, with a budget that records what the page spent, or through
// the shopper surface a sites node serves the pages on (pageSurface), with
// the budgets it keeps.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/deployables/shopper"
)

// pageJoined is when r1 and p1 joined their audiences, an hour before the
// worker's clock (signupNow).
var pageJoined = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

// pageAddresses are the addresses of the people a page world holds, by bare
// id.
var pageAddresses = map[string]string{"r1": "person@example.test", "p1": "joiner@example.test"}

// pageDigest is the digest of a person's address in the page world, "" for
// one it does not hold.
func pageDigest(recipientID string) string { return EmailDigest(pageAddresses[recipientID]) }

// pageRunID is the id of p1's run of the automation j1, for the membership
// that began at pageJoined.
var pageRunID = journeyEnrollmentID("j1", "p1", pageJoined)

// The sites a page is served for, as the sites node finds them for a
// request's host: self's s1 on shop.example.test and s2 on more.example.test,
// and client-b's b1 on b.example.test.
var (
	selfSite    = pageSite{ID: "v1:deployables:site:s1", AccountID: "v1:accounts:account:self", Host: "shop.example.test"}
	moreSite    = pageSite{ID: "v1:deployables:site:s2", AccountID: "v1:accounts:account:self", Host: "more.example.test"}
	clientBSite = pageSite{ID: "v1:deployables:site:b1", AccountID: "v1:accounts:account:client-b", Host: "b.example.test"}
)

// pageRecipientRow is a person in one of self's audiences, placed there by
// owner-1, who joined at pageJoined.
func pageRecipientRow(id, audience, status string) map[string]any {
	row := sendRecipientRow(id, "self", pageAddresses[id], status)
	row["audienceId"] = "v1:campaigns:audience:" + audience
	row["joinedAt"] = pageJoined.Format(time.RFC3339Nano)
	return row
}

// pageWorker is C4's sendWorker over a new sendEngine and fakeGate, with no
// mailer, whose log is JSON in the buffer it answers. Beside C4's rows: r1,
// subscribed, joined at pageJoined in a1, which asks no confirmation; p1,
// pending, joiner@example.test, joined then in a2, which requires it; and
// client-b, named Other. The automation j1 of self, owner-1's, active, mails
// a2's joiners a confirmation (its step confirm) and then t1 (welcome); p1's
// run of it (pageRunID) waits at confirm.
func pageWorker(t *testing.T) (*Worker, *sendEngine, *fakeGate, *bytes.Buffer) {
	t.Helper()
	g := &fakeGate{}
	e := newSendEngine(t, g)
	e.setRow("account", map[string]any{"id": "v1:accounts:account:client-b", "name": "Other", "status": "active"})
	e.setRow("audience", audienceRow("a1", "self", nil))
	e.setRow("audience", audienceRow("a2", "self", map[string]any{"confirmation": "required"}))
	e.setRow("recipient", pageRecipientRow("r1", "a1", "subscribed"))
	e.setRow("recipient", pageRecipientRow("p1", "a2", "pending"))
	e.setRow("journey", pageJourneyRow("j1"))
	e.setRow("journeyEnrollment", pageRunRow("j1", pageJoined, "waiting"))
	w := sendWorker(t, e, g, nil)
	logs := &bytes.Buffer{}
	w.logger = slog.New(slog.NewJSONHandler(logs, nil))
	return w, e, g, logs
}

// pageJourneyRow is the automation id of self, saved by owner-1 and on, that
// mails a2's joiners a confirmation (its step confirm, waited for seven days)
// and then t1 (welcome).
func pageJourneyRow(id string) map[string]any {
	return storedJourneyRow(id, "self", "active", map[string]any{
		"trigger": map[string]any{"kind": "joined", "audienceId": "a2"},
		"steps": []any{
			map[string]any{"id": "confirm", "kind": "confirm", "templateId": "t1", "senderIdentityId": "snd1", "timeoutDays": 7},
			map[string]any{"id": "welcome", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1"},
		},
	})
}

// pageRunRow is p1's run of the automation journey for the membership that
// began at joined, at its step confirm, in status, as the drain writes a run:
// owner-1 as the automation stores the owner, the ids bare.
func pageRunRow(journey string, joined time.Time, status string) map[string]any {
	return enrollmentRow(journeyEnrollmentID(journey, "p1", joined), "self", journey, "p1", status, map[string]any{
		"journeyId": journey, "recipientId": "p1", "emailDigest": pageDigest("p1"), "stepId": "confirm",
	})
}

// setOrganizationOptOut stores account's opt-out of address for reason,
// unlifted, as an earlier day left it.
func (e *sendEngine) setOrganizationOptOut(account, address, reason string) {
	id := organizationSuppressionID(account, EmailDigest(address))
	e.setRow("suppression", map[string]any{
		"id": "v1:campaigns:suppression:" + id, "accountId": "v1:accounts:account:" + account,
		"emailDigest": EmailDigest(address), "reason": reason, "domain": EmailDomain(address), "note": "",
		"suppressedAt": templateStored.Format(time.RFC3339Nano), "liftedAt": "",
	})
}

// removeRow deletes the stored row of concept with the bare id.
func (e *sendEngine) removeRow(concept, id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.rows[concept], id)
}

// unsubscribeToken is the unsubscribe token a step mints for one of the page
// world's people, sealed under key: owner-1 as the rows spell the owner, the
// recipient, the account (none when account is "") and the person's digest.
func unsubscribeToken(t *testing.T, recipientID, account, key string) string {
	t.Helper()
	return mustMintUnsubscribe(t, key, UnsubscribePayload{
		OwnerUserID: stepOwner, RecipientID: recipientID, AccountID: account, EmailDigest: pageDigest(recipientID),
	})
}

// linkToken is a page link's token for p, sealed under key: for owner-1 as
// the rows spell the owner, and for the person's digest, unless p names its
// own.
func linkToken(t *testing.T, kind LinkKind, p LinkPayload, key string) string {
	t.Helper()
	if p.OwnerUserID == "" {
		p.OwnerUserID = stepOwner
	}
	if p.EmailDigest == "" {
		p.EmailDigest = pageDigest(p.RecipientID)
	}
	return mustMintLink(t, key, kind, p)
}

// withdrawID is the id of the withdraw an unsubscribe records for a person
// who joined at joined.
func withdrawID(recipientID string, joined time.Time) string {
	return sha256Hex("email-unsubscribe\x00" + recipientID + "\x00" + strconv.FormatInt(joined.UnixNano(), 10))
}

// fakeLimit is a page's two budgets. It records each Unverified and each key
// Verified is given, and answers true, or, with refuse set, writes a 429 and
// answers false.
type fakeLimit struct {
	refuse     bool
	rw         http.ResponseWriter // where its 429 goes: the request's
	unverified int
	verified   []string
}

func (l *fakeLimit) Unverified() bool {
	l.unverified++
	return l.answer()
}

func (l *fakeLimit) Verified(key string) bool {
	l.verified = append(l.verified, key)
	return l.answer()
}

func (l *fakeLimit) answer() bool {
	if l.refuse {
		http.Error(l.rw, "rate limited", http.StatusTooManyRequests)
		return false
	}
	return true
}

// spent reports whether the page spent from either budget.
func (l *fakeLimit) spent() bool { return l.unverified > 0 || len(l.verified) > 0 }

// askPage sends one request to the page at path for site, with a budget that
// answers true: to https://<site.Host><path>?token=<escaped token>, with no
// query when token is "", the form as application/x-www-form-urlencoded when
// there is one, and header's fields, a field whose value is "" taken away.
func askPage(t *testing.T, w *Worker, method, path, token string, form url.Values, site pageSite, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return sendPageRequest(t, w, &fakeLimit{}, method, path, token, form, site, header)
}

// askPageWith is askPage with the budget given.
func askPageWith(t *testing.T, w *Worker, limit *fakeLimit, method, path, token string, form url.Values, site pageSite) *httptest.ResponseRecorder {
	t.Helper()
	return sendPageRequest(t, w, limit, method, path, token, form, site, nil)
}

// oneClick POSTs a mail client's one-click unsubscribe, RFC 8058's
// List-Unsubscribe=One-Click, with neither Origin nor Sec-Fetch-Site.
func oneClick(t *testing.T, w *Worker, token string, site pageSite) *httptest.ResponseRecorder {
	t.Helper()
	return askPage(t, w, http.MethodPost, UnsubscribePath, token, oneClickForm(), site, nil)
}

// oneClickForm is the body of RFC 8058's one-click POST.
func oneClickForm() url.Values { return url.Values{"List-Unsubscribe": {"One-Click"}} }

func sendPageRequest(t *testing.T, w *Worker, limit *fakeLimit, method, path, token string, form url.Values, site pageSite, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := pageRequest(method, site.Host, path, token, form, header)
	rr := httptest.NewRecorder()
	limit.rw = rr
	w.servePage(rr, r, site, limit)
	return rr
}

// pageRequest is one request to the page at path on host, as askPage
// describes it.
func pageRequest(method, host, path, token string, form url.Values, header map[string]string) *http.Request {
	target := "https://" + host + path
	if token != "" {
		target += "?token=" + url.QueryEscape(token)
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range header {
		if value == "" {
			r.Header.Del(name)
			continue
		}
		r.Header.Set(name, value)
	}
	return r
}

// surfaceSite is self's s1 as the sites node hands it to the shopper surface
// on shop.example.test, its forms switched off.
var surfaceSite = shopper.Site{ID: selfSite.ID, AccountID: selfSite.AccountID, Host: selfSite.Host}

// pageSurface is the shopper surface a sites node serves w's pages through:
// the forms' and reads' budgets of NewLimits(10, 240), the pages' own at
// their defaults, the worker's clock, so a test that moves w.now moves both,
// and the email pages bound to w.
func pageSurface(t *testing.T, w *Worker) shopper.Handler {
	t.Helper()
	return shopper.Handler{
		Limits: shopper.NewLimits(10, 240),
		Now:    func() time.Time { return w.now() },
		Pages:  map[string]shopper.PageServer{"email": w.pageServer()},
	}
}

// askSurface sends one request to the page at path through the surface h for
// site, as askPage sends it, from the address remote, or from
// 198.51.100.7:40000 when remote is "".
func askSurface(t *testing.T, h shopper.Handler, site shopper.Site, method, path, token string, form url.Values, remote string) *httptest.ResponseRecorder {
	t.Helper()
	r := pageRequest(method, site.Host, path, token, form, nil)
	r.RemoteAddr = cmp.Or(remote, "198.51.100.7:40000")
	rr := httptest.NewRecorder()
	h.Serve(rr, r, site)
	return rr
}

// oneClickThrough POSTs a mail client's one-click unsubscribe through the
// surface h for surfaceSite, from remote (askSurface).
func oneClickThrough(t *testing.T, h shopper.Handler, token, remote string) *httptest.ResponseRecorder {
	t.Helper()
	return askSurface(t, h, surfaceSite, http.MethodPost, UnsubscribePath, token, oneClickForm(), remote)
}

// The unsubscribe page's copy, the source's, byte for byte.
const (
	unsubscribeInvalidCopy = `<h1>This link is not valid</h1><p>The unsubscribe link could not be verified. ` +
		`It may have been altered in transit. Replying to the message and asking to be removed will also work.</p>`
	unsubscribeRetryCopy = `<h1>Please try again</h1><p>We could not save your unsubscribe request. Please try this link again shortly.</p>`
	unsubscribeDoneCopy  = `<h1>Unsubscribed</h1><p>You will not receive further emails from this sender. ` +
		`It may take a short time for a send already in progress to stop.</p>`
)

// pageDocument is a page as the source's shell writes it with no brand, byte
// for byte, around title and body.
func pageDocument(title, body string) string {
	return `<!doctype html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>` + html.EscapeString(title) + `</title>` +
		`<style>body{font:16px/1.5 system-ui,sans-serif;margin:4rem auto;max-width:34rem;padding:0 1rem;overflow-wrap:anywhere}` +
		`h1{font-size:1.6rem;line-height:1.25}button{font:inherit;padding:.6rem 1.1rem;cursor:pointer}button:focus-visible{outline:2px solid currentColor;outline-offset:3px}</style>` +
		`</head><body><main>` + body + `</main></body></html>`
}

// wayBackIn is the address of the way back to the preferences a page offers,
// "" when it offers none.
func wayBackIn(body string) string {
	const before = `<p>Changed your mind? <a href="`
	i := strings.Index(body, before)
	if i < 0 {
		return ""
	}
	rest := body[i+len(before):]
	end := strings.Index(rest, `">`)
	if end < 0 {
		return ""
	}
	return html.UnescapeString(rest[:end])
}

// logRecords is every record in a JSON log, in order.
func logRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.Lines(logs.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("a log line is not JSON: %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

// recordsAt is every record in a JSON log at level.
func recordsAt(t *testing.T, logs *bytes.Buffer, level string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, record := range logRecords(t, logs) {
		if record["level"] == level {
			out = append(out, record)
		}
	}
	return out
}
