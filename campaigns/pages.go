package campaigns

// pages.go -- what the pages an email links to share. A page serves one
// request for a site the sites node has already found for the request's host.
// It opens its token with the instance's key ring, and a token of another
// account is the plain 404 of a path no site serves, before anything is read,
// held, written or spent. A page spends a budget only once it has checked its
// token: a request with no token or a bad one from its address's budget, a
// verified one from its link's. Only a POST changes anything, and it decides
// under the person's and the mailbox's keys, through a store that asks before
// each write whether they are still held. No page logs a URL, a query string,
// a form value, a page, a token, a person's id or a mailbox's digest. The
// sites node serves the pages through the shopper surface: the app registers
// the four under /_memql/email/, and the node binds them once (bindEmailPages)
// and admits them on a site's production hosts alone.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

// The pages an email links to, as the shopper surface serves them. The sites
// node binds them before the app's own wiring hands the worker its link key
// (wireCampaigns); a page reads the key when it serves a request, after every
// wiring has run, so the order does not matter.
func init() {
	shopper.RegisterPages(shopper.Pages{App: "email", Names: []string{"unsubscribe", "confirm", "preferences", "view"}, Bind: bindEmailPages})
}

// bindEmailPages is the email pages' server on the node w wires: its worker's.
func bindEmailPages(w *app.Wiring) (shopper.PageServer, error) {
	worker, ok := w.Plugin("campaigns").(*Worker)
	if !ok {
		return nil, errors.New("campaigns provider unavailable")
	}
	return worker.pageServer(), nil
}

// pageServer serves w's pages for the site the sites node found, as it found
// it: its id, its account and the host the request came to, under the
// surface's two budgets.
func (w *Worker) pageServer() shopper.PageServer {
	return func(rw http.ResponseWriter, r *http.Request, site shopper.Site, limit shopper.PageLimit) {
		w.servePage(rw, r, pageSite{site.ID, site.AccountID, site.Host}, limit)
	}
}

// pageSite is the site the sites node found for a request's host: its id, its
// account and the host the request came to. Nothing in it is read from the
// request itself.
type pageSite struct{ ID, AccountID, Host string }

const (
	// pageMaxBytes is the most of a body a page reads: a form that carries a
	// token is far less.
	pageMaxBytes = 16 << 10
	// pagePhase bounds a POST's decision: its keys, its reads and its writes.
	pagePhase = 30 * time.Second
	// nameReadLimit bounds the read of the account's name, a courtesy on a page
	// that must answer: a slow read costs the page the name, not its answer.
	nameReadLimit = 3 * time.Second
)

// pageCSP is a page's policy: nothing loads, no script runs, its style is
// inline, a form posts only to the page, and nothing frames it. A page reached
// from an email is one an attacker would like to frame or put a script in; it
// shows fixed text and one escaped token, and says so to the browser.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"

// pageContact is the sentence a page that cannot help ends with.
const pageContact = `<p>You can reply to the email this link came from.</p>`

// pageLimit is a request's two budgets, as the shopper surface gives them
// (shopper.PageLimit). Each answers false once it has written the 429, and
// the page then writes nothing more.
type pageLimit interface {
	// Unverified spends one of the site and the address's budget: a request
	// with no token or a bad one.
	Unverified() bool
	// Verified spends one of the link's budget, by key: a request whose token
	// verified for the site's account.
	Verified(key string) bool
}

// servePage answers one request to the page its path names, a GET, a HEAD or
// a POST. Any other method is 405, and a path no page has is the plain 404;
// neither spends a budget.
func (w *Worker) servePage(rw http.ResponseWriter, r *http.Request, site pageSite, limit pageLimit) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		rw.Header().Set("Allow", "GET, HEAD, POST")
		rw.Header().Set("Cache-Control", "no-store")
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch path.Clean(r.URL.Path) {
	case UnsubscribePath:
		w.serveUnsubscribe(rw, r, site, limit)
	case ConfirmPath:
		w.serveLink(rw, r, site, LinkConfirm, limit)
	case PreferencesPath:
		w.serveLink(rw, r, site, LinkPreferences, limit)
	case ViewPath:
		w.serveLink(rw, r, site, LinkView, limit)
	default:
		pageNotFound(rw, r)
	}
}

// pageToken is the token a request carries: the address's, else, on a POST,
// the form's, read only then and at most pageMaxBytes of it. A one-click is
// never refused for its body: with a token in the address, the body is not
// read. false is a form over the cap or one that does not parse, a bad link as
// a missing token is.
func pageToken(rw http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(rw, r.Body, pageMaxBytes)
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token != "" || r.Method != http.MethodPost {
		return token, true
	}
	if err := r.ParseForm(); err != nil {
		return "", false
	}
	return strings.TrimSpace(r.PostFormValue("token")), true
}

// pageTokenKey is the key of one link's budget: the SHA-256 of the page's path
// and the payload its token verified as, so every spelling of one link spends
// from one budget, and no budget holds a token. C3's payloads, strings and one
// integer, always encode.
func pageTokenKey(page string, payload any) string {
	sealed, _ := json.Marshal(payload)
	return sha256Hex(page + "\x00" + string(sealed))
}

// pageRing is the key ring a page opens its token with: the current key, then
// the previous one. A node that reads no current key has errNoLinkKey: it
// cannot tell a good link from a bad one, so its page asks to be tried again
// and never calls the link bad.
func (w *Worker) pageRing(ctx context.Context) ([]string, error) {
	keys, err := w.linkKeys(ctx)
	if err != nil {
		return nil, err
	}
	if keys.Current == "" {
		return nil, errNoLinkKey
	}
	return keys.ring(), nil
}

// servesAccount reports whether a site serves the pages of an account's
// links: the site has an account, the link names one, and they are one
// organization. A link carries its account, not a host, so it opens on every
// site of the account.
func servesAccount(site pageSite, account string) bool {
	return site.AccountID != "" && account != "" && sameOrganization(site.AccountID, account)
}

// pageNotFound is the plain 404 of a path no site serves, kept by no cache.
func pageNotFound(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	http.NotFound(rw, r)
}

// pageStyle is the shell's style, the source's.
const pageStyle = `body{font:16px/1.5 system-ui,sans-serif;margin:4rem auto;max-width:34rem;padding:0 1rem;overflow-wrap:anywhere}` +
	`h1{font-size:1.6rem;line-height:1.25}button{font:inherit;padding:.6rem 1.1rem;cursor:pointer}button:focus-visible{outline:2px solid currentColor;outline-offset:3px}`

// writePage writes a page: the source's shell around title and body, under
// the pages' policy (writeDocument).
func writePage(rw http.ResponseWriter, r *http.Request, status int, title, body string) {
	writeDocument(rw, r, status, pageCSP, `<!doctype html><html lang="en"><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>`+html.EscapeString(title)+`</title>`+
		`<style>`+pageStyle+`</style></head><body><main>`+body+`</main></body></html>`)
}

// writeDocument writes one document with a page's headers, each in place of
// the site's, under the policy csp. A HEAD gets the headers alone, its length
// among them, so they are a GET's.
func writeDocument(rw http.ResponseWriter, r *http.Request, status int, csp, document string) {
	h := rw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(document)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", csp)
	rw.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = rw.Write([]byte(document))
	}
}

// pageTitle is a page's title: named with the account's name when there is
// one, else generic.
func pageTitle(generic, named, org string) string {
	if org == "" {
		return generic
	}
	return fmt.Sprintf(named, org)
}

// changedYourMind is the way back from a page that unsubscribed someone: a
// link to the member's own preferences page, empty when there is none to
// offer.
func changedYourMind(preferencesURL string) string {
	if preferencesURL == "" {
		return ""
	}
	return `<p>Changed your mind? <a href="` + html.EscapeString(preferencesURL) + `">Manage your email preferences.</a></p>`
}

// orgName is the account's name for a page, read as the instance within
// nameReadLimit; "" when it cannot be read, and the page goes without it.
func (w *Worker) orgName(ctx context.Context, accountID string) string {
	ctx, cancel := context.WithTimeout(ctx, nameReadLimit)
	defer cancel()
	name, err := w.store.AccountName(ctx, accountID)
	if err != nil {
		return ""
	}
	return name
}

// wayBack is the link to the member's preferences a page offers, on the host
// the request came to and signed with the current key; "" when it cannot be
// made, which is logged by its class, and the page goes without it.
func (w *Worker) wayBack(ctx context.Context, site pageSite, p LinkPayload) string {
	keys, err := w.linkKeys(ctx)
	if err == nil && keys.Current == "" {
		err = errNoLinkKey
	}
	link := ""
	if err == nil {
		link, err = PreferencesURL(site.Host, keys.Current, p)
	}
	if err != nil {
		w.logPage(slog.LevelWarn, "campaigns: an email page could not build the link to the member's preferences", "error", errorClass(err))
		return ""
	}
	return link
}

// holdChoice takes the keys a POST decides under, in one hold and in C5's
// order: the person's, then the mailbox's in the account (mailboxDigestLock,
// mailboxLock's key from the digest), unless there is no digest. Memberships
// that name one mailbox share its opt-out, so every page's decision waits for
// its key too. ctx is the POST's phase. A request already over takes none, as
// a sign-up already over takes none (holdSignupLocks); the keys are taken on a
// context the request's end does not cut, so a write once started finishes
// before they are given back.
func (w *Worker) holdChoice(ctx context.Context, recipientID, accountID, digest string) (gateHold, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.hold == nil {
		return nil, errors.New("campaigns: write coordination is unavailable")
	}
	keys := []string{recipientLock(bare(recipientID))}
	if digest != "" {
		keys = append(keys, mailboxDigestLock(accountID, digest))
	}
	return w.hold(context.WithoutCancel(ctx), keys...)
}

// pageGateEngine is the store a POST writes through. Before each write it asks
// whether the POST's keys are still held, so a lost gate session stops the
// writes still to come; a write once started runs to its end on a context the
// request's end does not cut (detachedWrite), so it finishes before the keys
// are given back. Reads pass through.
type pageGateEngine struct {
	Engine
	hold gateHold
}

func (e pageGateEngine) Execute(ctx context.Context, query string) (*memql.ExecuteResult, error) {
	if !strings.HasPrefix(query, "mutation ") {
		return e.Engine.Execute(ctx, query)
	}
	if err := e.hold.Verify(ctx); err != nil {
		return nil, err
	}
	var result *memql.ExecuteResult
	err := detachedWrite(ctx, func(writeCtx context.Context) error {
		var err error
		result, err = e.Engine.Execute(writeCtx, query)
		return err
	})
	return result, err
}

// retryPage answers a page that could not finish: 503, to be tried again in
// half a minute, in the page's own words. The node's log says what kind of
// failure it was (errorClass), unless the request was over: nobody waits for
// its answer, and a person who left failed nothing an operator can mend. It
// reads nothing more.
func (w *Worker) retryPage(rw http.ResponseWriter, r *http.Request, page, title, body string, err error) {
	if r.Context().Err() == nil {
		w.logPage(slog.LevelError, "campaigns: could not complete an email page request", "page", page, "error", errorClass(err))
	}
	rw.Header().Set("Retry-After", "30")
	writePage(rw, r, http.StatusServiceUnavailable, title, body)
}

// warnUnknownKey logs a link refused for a key the node does not hold, the one
// refusal an operator can mend, by a rotation that keeps the previous key. It
// names the page and the key's id, and nothing of the link.
func (w *Worker) warnUnknownKey(page, keyID string) {
	w.logPage(slog.LevelWarn, "campaigns: refused an email link signed by a key this node does not hold; os-deploy email-link-key --rotate keeps the previous key",
		"page", page, "keyId", keyID)
}

// logPage logs a line about a page at level. No line names the person, their
// address or digest, or anything the request carried, and an error is logged
// by its class (errorClass), never by its text, which may name a row.
func (w *Worker) logPage(level slog.Level, msg string, args ...any) {
	if w.logger != nil {
		w.logger.Log(context.Background(), level, msg, args...)
	}
}
