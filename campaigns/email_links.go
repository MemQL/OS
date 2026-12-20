package campaigns

// email_links.go -- the confirm, preferences and view pages, and the nudge of
// a run that waits on a person's confirmation.
//
// # What a page trusts
//
// Its token, as the unsubscribe page does: it seals the owner, the person, the
// account and the mailbox's digest, and the page opens it before it reads,
// holds, writes or spends anything. The person is read as the owner the token
// names, in the token's account (ownerActorContext), fresh, and is the token's
// only when found there at the token's mailbox: a person who has moved to
// another mailbox or account since the email went is not who it was sent to.
//
// # GET shows, POST acts
//
// A GET or HEAD never writes and never takes a key: mail scanners open every
// link they find. A confirm or preferences page shows where the person stands
// and one button, which POSTs the token back; the POST decides under the
// person's and the mailbox's keys (holdChoice), through a store that asks
// before each write whether they are still held. The view takes no POST.
//
// # Each decision once
//
// A confirmation and a subscribe-again record their consent under an id the
// decision derives, and a retry finds it, so a choice that failed halfway is
// finished by the same link and never recorded twice. Once the choice's keys
// are given back, the person's runs that wait on their confirmation are nudged
// (nudgeWaitingEnrollments), each under its own keys, in the drain's order.

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// viewCSP is the view's policy: the message's own inline style and its
// pictures, from the message or over https, and nothing else loads; no script
// runs, no form posts and nothing frames it; and the page is a sandbox whose
// links open only at the reader's click. A message is the organization's
// HTML, shown on the organization's own host.
const viewCSP = "default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox allow-popups allow-top-navigation-by-user-activation"

// The link pages' words, the source's.
const (
	linkInvalid     = `<h1>This link isn't valid.</h1><p>It may have been changed in transit.</p>` + pageContact
	linkUnavailable = `<h1>This email isn't available.</h1>` + pageContact
	linkRetry       = `<h1>Please try again.</h1><p>We couldn't save your choice. Try this link again in a moment.</p>`
)

// linkPagePaths are the paths of the pages a kind of link opens.
var linkPagePaths = map[LinkKind]string{LinkConfirm: ConfirmPath, LinkPreferences: PreferencesPath, LinkView: ViewPath}

// preferencesActions are the choices the preferences page's buttons POST.
var preferencesActions = map[string]bool{"unsubscribe": true, "confirm": true, "renew": true, "subscribe": true}

// serveLink answers one request to the confirm, preferences or view page, in
// the unsubscribe page's order: a POST to the view, which takes none, is 405
// before anything is read; the token; the key ring, which asks to be tried
// again when it cannot be read, before any budget; the token opened, a bad
// link spending the address's budget and answered as not valid; another
// account's token, the plain 404, before any budget, an expired one included;
// the link's budget; an expired confirm link's 410. A preferences POST whose
// form does not parse or names no choice the page has is not valid either,
// before any key. Then a POST takes the choice's keys and its store, and the
// page reads the person as the token's owner and the account's name, and
// answers.
func (w *Worker) serveLink(rw http.ResponseWriter, r *http.Request, site pageSite, kind LinkKind, limit pageLimit) {
	page := string(kind)
	if kind == LinkView && r.Method == http.MethodPost {
		rw.Header().Set("Allow", "GET, HEAD")
		rw.Header().Set("Cache-Control", "no-store")
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token, parsed := pageToken(rw, r)
	ring, err := w.pageRing(r.Context())
	if err != nil {
		w.retryPage(rw, r, page, "Please try again", linkRetry, err)
		return
	}
	p, err := LinkPayload{}, errBadLinkToken
	if parsed {
		p, err = ParseLinkToken(ring, kind, token, w.nowUTC())
	}
	expired := errors.Is(err, errExpiredLinkToken)
	if err != nil && !expired || p.AccountID == "" || p.EmailDigest == "" {
		if !limit.Unverified() {
			return
		}
		switch {
		case errors.Is(err, errUnknownLinkKey):
			w.warnUnknownKey(page, linkKeyIDOf(token))
		case errors.Is(err, errNoLinkClock):
			w.logPage(slog.LevelError, "campaigns: the email confirmation verifier has no clock", "page", page)
		}
		writePage(rw, r, http.StatusBadRequest, "Link not valid", linkInvalid)
		return
	}
	if !servesAccount(site, p.AccountID) {
		pageNotFound(rw, r)
		return
	}
	if !limit.Verified(pageTokenKey(linkPagePaths[kind], p)) {
		return
	}
	if expired {
		// An expired token still verified, so the account is the one the link
		// was made for, and the page may name it.
		org := w.orgName(r.Context(), p.AccountID)
		writePage(rw, r, http.StatusGone, "Link expired", `<h1>This link has expired.</h1><p>Your subscription wasn't confirmed, so you won't get `+
			emailsFrom(org)+`.</p>`+pageContact)
		return
	}
	action := ""
	if kind == LinkPreferences && r.Method == http.MethodPost {
		if r.ParseForm() != nil || !preferencesActions[r.PostFormValue("action")] {
			writePage(rw, r, http.StatusBadRequest, "Link not valid", linkInvalid)
			return
		}
		action = r.PostFormValue("action")
	}

	v := &linkVisit{w: w, rw: rw, r: r, site: site, page: page, ctx: r.Context(), store: w.store, finishChoice: func() {}, p: p, token: token, action: action}
	if r.Method == http.MethodPost {
		phase, cancel := context.WithTimeout(r.Context(), pagePhase)
		defer cancel()
		hold, err := w.holdChoice(phase, p.RecipientID, p.AccountID, p.EmailDigest)
		if err != nil {
			v.retry(err)
			return
		}
		v.finishChoice = sync.OnceFunc(hold.Release)
		defer v.finishChoice()
		v.ctx, v.store = phase, NewStore(pageGateEngine{Engine: w.store.engine, hold: hold})
	}
	// The account the link was sealed for marks the borrow: the token's word,
	// verified above, and the site's account.
	v.owner = memql.ContextWithFreshRead(ownerActorContext(v.ctx, p.OwnerUserID, p.AccountID))
	recipient, found, err := v.store.RecipientByID(v.owner, p.RecipientID)
	if err != nil {
		v.retry(err)
		return
	}
	if !found && kind == LinkView {
		v.unavailable()
		return
	}
	if !found || !sameOrganization(recipient.AccountID, p.AccountID) || EmailDigest(recipient.Email) != p.EmailDigest {
		v.invalid()
		return
	}
	v.recipient = recipient
	if v.org, err = v.store.AccountName(v.ctx, p.AccountID); err != nil {
		v.retry(err)
		return
	}
	if kind == LinkView {
		v.view()
		return
	}
	if _, v.blocked, err = v.store.SuppressionForSend(v.ctx, p.AccountID, p.EmailDigest); err != nil {
		v.retry(err)
		return
	}
	if kind == LinkConfirm {
		v.confirmPage()
		return
	}
	v.preferences()
}

// linkVisit is one verified request to a link page: the link it opened, the
// person it names, and, on a POST, the phase it decides in, the store that
// writes under the choice's keys and finishChoice, which gives them back.
type linkVisit struct {
	w            *Worker
	rw           http.ResponseWriter
	r            *http.Request
	site         pageSite
	page         string
	ctx          context.Context // the request's, or a POST's phase
	owner        context.Context // ctx as the token's owner in its account, fresh
	store        *Store
	finishChoice func()
	p            LinkPayload
	token        string
	action       string // a preferences POST's choice

	recipient Recipient
	org       string
	blocked   bool // a do-not-mail list stops the person's mail
}

func (v *linkVisit) write(status int, title, body string) { writePage(v.rw, v.r, status, title, body) }

// retry is the page that could not finish: 503, logged by the error's class
// unless the request was over.
func (v *linkVisit) retry(err error) {
	v.w.retryPage(v.rw, v.r, v.page, "Please try again", linkRetry, err)
}

func (v *linkVisit) invalid() { v.write(http.StatusBadRequest, "Link not valid", linkInvalid) }

func (v *linkVisit) unavailable() { v.write(http.StatusNotFound, "Email unavailable", linkUnavailable) }

func (v *linkVisit) subscribed(title string) {
	v.write(http.StatusOK, title, `<h1>You're subscribed.</h1><p>You'll get `+emailsFrom(v.org)+`.</p>`)
}

func (v *linkVisit) cannotSend(title string) { v.write(http.StatusOK, title, cannotSendBody(v.org)) }

// wayBack is the link to the person's preferences, on the host the request
// came to: the four fields every page link carries, and nothing else of the
// link this page was opened with.
func (v *linkVisit) wayBack() string {
	return v.w.wayBack(v.r.Context(), v.site, LinkPayload{
		OwnerUserID: v.p.OwnerUserID, RecipientID: v.p.RecipientID, AccountID: v.p.AccountID, EmailDigest: v.p.EmailDigest,
	})
}

// confirmPage is the confirm page. A confirm link never subscribes anyone who
// has opted out since, nor an address a do-not-mail list stops; a pending
// person confirms with the page's button, and a POST by someone already
// subscribed only nudges their waiting runs.
func (v *linkVisit) confirmPage() {
	title := pageTitle("Confirm subscription", "Confirm your subscription to %s", v.org)
	post := v.r.Method == http.MethodPost
	status := v.recipient.SubscriptionStatus
	if status == "subscribed" && !v.blocked {
		if post {
			if err := v.nudge(); err != nil {
				v.retry(err)
				return
			}
		}
		v.subscribed(title)
		return
	}
	if status == "unsubscribed" {
		// They opted out after this email was sent. Say so, and offer the way
		// back; a confirm link never subscribes anyone again.
		v.write(http.StatusOK, title, `<h1>You've unsubscribed.</h1><p>You unsubscribed from `+emailsFrom(v.org)+
			`, so this link doesn't subscribe you again.</p>`+changedYourMind(v.wayBack()))
		return
	}
	if status != "pending" || v.blocked {
		v.cannotSend(title)
		return
	}
	if post {
		if err := v.confirm(ConsentSourceDoubleOptIn); err != nil {
			v.retry(err)
			return
		}
		if err := v.nudge(); err != nil {
			v.retry(err)
			return
		}
		v.subscribed(title)
		return
	}
	heading, detail := "Confirm your subscription?", "You asked to get these emails."
	if v.org != "" {
		heading, detail = "Confirm your subscription to "+v.org+"?", "You asked to get emails from "+v.org+"."
	}
	v.write(http.StatusOK, title, "<h1>"+html.EscapeString(heading)+"</h1><p>"+html.EscapeString(detail)+"</p>"+emailPageForm(v.token, "confirm", "Confirm"))
}

// preferences is the preferences page: where the person stands, and the one
// choice that state offers. A POST acts on its choice only where the state
// offers it, and otherwise shows the page.
func (v *linkVisit) preferences() {
	title := pageTitle("Email preferences", "%s email preferences", v.org)
	_, shared, err := v.store.SuppressionByDigest(v.ctx, v.p.EmailDigest)
	if err != nil {
		v.retry(err)
		return
	}
	row, err := v.store.organizationSuppression(v.ctx, v.p.AccountID, v.p.EmailDigest)
	if err != nil {
		v.retry(err)
		return
	}
	status := v.recipient.SubscriptionStatus
	// Only the account's own unsubscribe is lifted from here: never a bounce,
	// a complaint or an operator's block, and never the shared list.
	liftable := status == "unsubscribed" && row != nil && str(row, "reason") == "unsubscribed" && !shared
	pending := status == "pending" && !v.blocked
	// A pending person can confirm only while the confirmation they were sent
	// could still be confirmed. Past it the sign-up has lapsed: the page offers
	// no Confirm button and a posted one changes nothing, and it offers a new
	// confirmation email instead.
	confirmable := pending && inConfirmWindow(v.recipient, v.w.nowUTC())
	renewable := pending && !confirmable
	if v.r.Method == http.MethodPost && v.choose(title, row, liftable, confirmable, renewable) {
		return
	}

	heading, label := "Email preferences", "Unsubscribe from all emails"
	if v.org != "" {
		heading, label = "Emails from "+v.org, "Unsubscribe from all "+v.org+" emails"
	}
	body := "<h1>" + html.EscapeString(heading) + "</h1>"
	switch {
	case status == "subscribed" && !v.blocked:
		body += `<p>You're subscribed.</p>` + emailPageForm(v.token, "unsubscribe", label)
	case liftable:
		body += `<p>You're unsubscribed.</p>` + emailPageForm(v.token, "subscribe", "Subscribe again")
	case confirmable:
		body += `<p>Your subscription isn't confirmed yet.</p>` + emailPageForm(v.token, "confirm", "Confirm subscription")
	case renewable:
		body = `<h1>This sign-up has expired.</h1><p>You didn't confirm your subscription in time, so you aren't subscribed to ` +
			emailsFrom(v.org) + `.</p>` + emailPageForm(v.token, "renew", "Send me a new confirmation email")
	default:
		body = cannotSendBody(v.org)
	}
	v.write(http.StatusOK, title, body)
}

// choose acts on a preferences POST's choice where the person's state offers
// it, and answers whether it wrote the page; false shows the state. optOut is
// the account's opt-out of the mailbox, nil when there is none.
func (v *linkVisit) choose(title string, optOut map[string]any, liftable, confirmable, renewable bool) bool {
	now := v.w.nowUTC()
	status := v.recipient.SubscriptionStatus
	switch v.action {
	case "unsubscribe":
		if err := v.w.unsubscribeMailbox(v.ctx, v.store, UnsubscribePayload{
			OwnerUserID: v.p.OwnerUserID, RecipientID: v.p.RecipientID, AccountID: v.p.AccountID, EmailDigest: v.p.EmailDigest,
		}, ConsentSourcePreferences); err != nil {
			v.retry(err)
			return true
		}
		v.write(http.StatusOK, pageTitle("Unsubscribed", "Unsubscribe from %s", v.org),
			`<h1>You're unsubscribed.</h1><p>You won't get `+emailsFrom(v.org)+`.</p>`+changedYourMind(v.wayBack()))
		return true
	case "confirm":
		// The explicit "Confirm subscription" press, and only inside the
		// window.
		if status == "subscribed" && !v.blocked {
			return v.nudgeThen(func() { v.subscribed(title) })
		}
		if confirmable {
			if err := v.confirm(ConsentSourcePreferences); err != nil {
				v.retry(err)
				return true
			}
			return v.nudgeThen(func() { v.subscribed(title) })
		}
	case "renew":
		if renewable {
			// A new confirmation email starts a new, unconfirmed membership, as
			// subscribing again does in an audience that asks people to
			// confirm: the audience's automation mails its confirmation. The
			// new membership is inside the window, so a second press writes
			// nothing.
			if err := v.store.RejoinRecipient(v.owner, v.p.RecipientID, "pending", memql.VersionTimeAfter(v.recipient.JoinedAt, now)); err != nil {
				v.retry(err)
				return true
			}
			return v.nudgeThen(func() { v.write(http.StatusOK, title, checkYourInbox(v.org)) })
		}
		if confirmable {
			v.write(http.StatusOK, title, checkYourInbox(v.org))
			return true
		}
	case "subscribe":
		if status == "subscribed" && !v.blocked {
			return v.nudgeThen(func() { v.subscribed(title) })
		}
		if confirmable {
			// Pressing "Subscribe again" twice, or reloading it, confirms
			// nobody: only the explicit confirm button does.
			v.write(http.StatusOK, title, checkYourInbox(v.org))
			return true
		}
		if liftable {
			v.subscribeAgain(title, optOut, now)
			return true
		}
	}
	return false
}

// subscribeAgain brings back a person who unsubscribed, whose account's
// opt-out is optOut: the consent first, so a later write that fails is
// retried with its audit trail already there, then the lift of the opt-out,
// then a new membership. An audience that asks people to confirm never mails
// anyone who has not, so there the new membership is unconfirmed and its
// automation mails the confirmation; an audience that cannot be found is
// taken to ask it, so the page never subscribes anyone straight away on a
// guess.
func (v *linkVisit) subscribeAgain(title string, optOut map[string]any, now time.Time) {
	audience, found, err := v.store.AudienceByID(v.owner, v.recipient.AudienceID)
	if err != nil {
		v.retry(err)
		return
	}
	confirmFirst := !found || audience.Confirmation == "required"
	// The opt-out's time survives its lift, so a retry derives the same id.
	if err := v.grant(sha256Hex("email-preferences\x00"+bare(v.p.RecipientID)+"\x00"+str(optOut, "suppressedAt")), ConsentSourcePreferences); err != nil {
		v.retry(err)
		return
	}
	if err := v.store.LiftOrganizationSuppression(v.ctx, v.p.AccountID, v.p.EmailDigest, now); err != nil {
		v.retry(err)
		return
	}
	status, joined := "subscribed", now
	if confirmFirst {
		status, joined = "pending", memql.VersionTimeAfter(v.recipient.JoinedAt, now)
	}
	if err := v.store.RejoinRecipient(v.owner, v.p.RecipientID, status, joined); err != nil {
		v.retry(err)
		return
	}
	v.nudgeThen(func() {
		if confirmFirst {
			v.write(http.StatusOK, title, checkYourInbox(v.org))
			return
		}
		v.subscribed(title)
	})
}

// confirm records the consent and confirms the membership. The consent event
// is the membership's own: it carries when the membership began, so a retry of
// the same confirmation finds its event and records nothing twice, while a
// later membership of the same person records its own.
func (v *linkVisit) confirm(source string) error {
	eventID := sha256Hex("email-confirm\x00" + bare(v.p.RecipientID) + "\x00" + strconv.FormatInt(v.p.ExpiresAt, 10) + "\x00" +
		strconv.FormatInt(v.recipient.JoinedAt.UnixNano(), 10))
	if err := v.grant(eventID, source); err != nil {
		return err
	}
	return v.store.ConfirmRecipient(v.owner, v.p.RecipientID, v.w.nowUTC())
}

// grant records the person's consent under eventID, naming the person, unless
// it is stored.
func (v *linkVisit) grant(eventID, source string) error {
	exists, err := v.store.consentExists(v.owner, eventID)
	if err != nil || exists {
		return err
	}
	return v.store.RecordConsent(v.owner, ConsentGrant, ConsentRecord{
		EventID: eventID, EmailDigest: v.p.EmailDigest, Source: source, RecipientID: v.p.RecipientID, AccountID: v.p.AccountID, OccurredAt: v.w.nowUTC(),
	})
}

// nudge gives the choice's keys back, then nudges the person's runs that wait
// on their confirmation, each under its own keys.
func (v *linkVisit) nudge() error {
	v.finishChoice()
	return v.w.nudgeWaitingEnrollments(v.ctx, v.p.RecipientID, v.w.nowUTC())
}

// nudgeThen nudges, then writes the page done writes, or the retry page; it
// answers true, the page written.
func (v *linkVisit) nudgeThen(done func()) bool {
	if err := v.nudge(); err != nil {
		v.retry(err)
		return true
	}
	done()
	return true
}

// view is the message as it was sent: the revision of the template its link
// names, for the person as they are, with the campaign and the sender the
// message named, and its links made again on the account's link host. A
// pending person inside their window gets a confirm link that dies with the
// window, so reading an old email never lengthens it; anyone else gets their
// preferences page in its place. Links that cannot be made because the node
// could not read the key or the host, or reads no key by then, ask to be
// tried again; any other reason says the email is not available.
func (v *linkVisit) view() {
	revision := parseTime(v.p.TemplateRevision)
	template, found, err := v.store.TemplateAtRevision(v.owner, v.p.TemplateID, revision)
	if err != nil {
		v.retry(err)
		return
	}
	if !found || !sameOrganization(template.AccountID, v.p.AccountID) || !parseTime(template.Revision).Equal(revision) {
		v.unavailable()
		return
	}
	req := linkRequest{
		OwnerUserID: v.p.OwnerUserID, RecipientID: v.p.RecipientID, AccountID: v.p.AccountID, EmailDigest: v.p.EmailDigest,
		TemplateID: v.p.TemplateID, TemplateRevision: v.p.TemplateRevision, SenderName: v.p.SenderName, CampaignName: v.p.CampaignName,
	}
	confirmOpen := false
	if v.recipient.SubscriptionStatus == "pending" && inConfirmWindow(v.recipient, v.w.nowUTC()) {
		_, blocked, err := v.store.SuppressionForSend(v.ctx, v.p.AccountID, v.p.EmailDigest)
		if err != nil {
			v.retry(err)
			return
		}
		confirmOpen = !blocked
	}
	if confirmOpen {
		req.Confirm, req.ConfirmExpiresAt = true, v.recipient.JoinedAt.Add(confirmLinkLifetime)
	}
	links, err := v.w.messageLinks(v.ctx, req)
	var unread linkReadFailure
	var refused linkRefusal
	switch {
	// A node that reads no key by now cannot tell what the links would be,
	// as one that reads none at the start cannot tell a good link from a bad
	// one: it asks to be tried again, though errNoLinkKey is a refusal.
	case errors.As(err, &unread), errors.Is(err, errNoLinkKey):
		v.retry(err)
		return
	case errors.As(err, &refused):
		v.unavailable()
		return
	case err != nil:
		v.w.logPage(slog.LevelError, "campaigns: the view page could not make the message's links", "page", v.page, "error", errorClass(err))
		v.unavailable()
		return
	}
	if !confirmOpen {
		links.Confirm = links.Preferences
	}
	msg, err := renderMessage(template, v.recipient, RenderOptions{AccountName: v.org, SenderName: v.p.SenderName, CampaignName: v.p.CampaignName, Links: links})
	if err != nil {
		v.retry(err)
		return
	}
	body := msg.HTMLBody
	if body == "" {
		body = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
			html.EscapeString(msg.Subject) + `</title><style>pre{white-space:pre-wrap;overflow-wrap:anywhere;font:16px/1.5 system-ui,sans-serif;` +
			`margin:2rem auto;max-width:42rem;padding:0 1rem}</style></head><body><pre>` + html.EscapeString(msg.TextBody) + `</pre></body></html>`
	}
	writeDocument(v.rw, v.r, http.StatusOK, viewCSP, body)
}

// inConfirmWindow reports whether a pending person can still confirm: the 30
// days from joining that a confirmation email's own link lives. A person with
// no recorded join cannot be shown to be inside it, so is outside: the page
// fails closed rather than confirm a sign-up it cannot date.
func inConfirmWindow(r Recipient, now time.Time) bool {
	return !r.JoinedAt.IsZero() && now.Before(r.JoinedAt.Add(confirmLinkLifetime))
}

// checkYourInbox is the page of a person who asked to be subscribed and has
// yet to confirm. It does not say an email is on its way: whether one is sent
// is the audience's automation's business.
func checkYourInbox(org string) string {
	return `<h1>Check your inbox to confirm.</h1><p>Once you confirm from the email sent to this address, you'll get ` + emailsFrom(org) + `.</p>`
}

// emailPageForm is a page's one button: it POSTs the token back, with the
// choice.
func emailPageForm(token, action, label string) string {
	return `<form method="POST"><input type="hidden" name="token" value="` + html.EscapeString(token) + `"><input type="hidden" name="action" value="` +
		html.EscapeString(action) + `"><button type="submit">` + html.EscapeString(label) + `</button></form>`
}

func emailsFrom(org string) string {
	if org == "" {
		return "these emails"
	}
	return "emails from " + html.EscapeString(org)
}

func cannotSendText(org string) string {
	if org == "" {
		return "Emails can't be sent to this address."
	}
	return "Emails from " + html.EscapeString(org) + " can't be sent to this address."
}

// cannotSendBody is a page that cannot help: what is wrong, then whom to ask.
func cannotSendBody(org string) string {
	return "<h1>We can't email this address.</h1><p>" + cannotSendText(org) + "</p>" + pageContact
}

// nudgeWaitingEnrollments nudges each of the person's runs that waits on
// their confirmation, or gave up waiting on it, read as the instance's
// journeys work, every page of them first, then one at a time under each
// run's keys (nudgeEnrollment). The caller holds none of the person's keys:
// a run's are taken in the drain's order, the automation's, the person's,
// then the run's.
func (w *Worker) nudgeWaitingEnrollments(ctx context.Context, recipientID string, at time.Time) error {
	instance, err := asInstance(ctx, "journeys")
	if err != nil {
		return err
	}
	var waiting []map[string]any
	if err := w.scanPages(instance, "waitingEnrollmentsForRecipient", map[string]any{"recipientId": bare(recipientID)}, 0, func(run map[string]any) error {
		waiting = append(waiting, run)
		return nil
	}); err != nil {
		return err
	}
	for _, run := range waiting {
		if err := w.nudgeEnrollment(ctx, recipientID, at, run); err != nil {
			return err
		}
	}
	return nil
}

// nudgeEnrollment nudges one run the scan found, under the automation's, the
// person's and the run's keys, held on a context the request's end does not
// cut; a request already over takes none, as a choice already over takes none
// (holdChoice). It reads the run and the automation again there, as the
// instance, and the person as the run's owner, borrowed exactly as the run
// stores it, in the automation's account, fresh. A run that has moved on, an
// automation that was archived, a run whose owner is not the automation's, a
// person no longer subscribed or not the run's, an address a do-not-mail list
// stops, or a run of an earlier membership is left as it is. A run still
// waiting is made due now; one that gave up waiting goes on from the step
// after its confirmation, or completes when that was its last step.
func (w *Worker) nudgeEnrollment(ctx context.Context, recipientID string, at time.Time, candidate map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.hold == nil {
		return errors.New("campaigns: write coordination is unavailable")
	}
	journeyID, enrollmentID := bare(str(candidate, "journeyId")), bare(str(candidate, "id"))
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(journeyID), recipientLock(bare(recipientID)), "campaign-journey:enrollment:"+enrollmentID)
	if err != nil {
		return err
	}
	defer hold.Release()
	phase, cancel := context.WithTimeout(ctx, pagePhase)
	defer cancel()
	system, err := asInstance(phase, "journeys")
	if err != nil {
		return err
	}
	runs, err := w.store.serverRows(system, "journeyEnrollmentById", map[string]any{"enrollmentId": enrollmentID})
	if err != nil || len(runs) == 0 {
		return err
	}
	run := runs[0]
	waiting := str(run, "status") == "waiting"
	if !waiting && (str(run, "status") != "exited" || str(run, "exitReason") != "not confirmed") {
		return nil
	}
	sources, err := w.store.serverRows(system, "journeyById", map[string]any{"journeyId": journeyID})
	if err != nil || len(sources) == 0 {
		return err
	}
	journey, err := journeyFromRow(sources[0])
	if err != nil {
		return err
	}
	// The owner is borrowed exactly as the run stores it, as the step borrows
	// it (advanceEnrollment); the bare form serves the comparison alone.
	owner := strings.TrimSpace(str(run, "ownerUserId"))
	if journey.Status == "archived" || owner == "" || bare(owner) != journey.OwnerUserID {
		return nil
	}
	recipient, found, err := w.store.RecipientByID(memql.ContextWithFreshRead(ownerActorContext(phase, owner, journey.AccountID)), recipientID)
	if err != nil {
		return err
	}
	if !found || recipient.SubscriptionStatus != "subscribed" || recipient.JoinedAt.IsZero() ||
		bare(str(run, "recipientId")) != bare(recipientID) || bare(str(run, "journeyId")) != journey.ID ||
		!sameOrganization(str(run, "accountId"), journey.AccountID) || !sameOrganization(recipient.AccountID, journey.AccountID) ||
		EmailDigest(recipient.Email) != str(run, "emailDigest") || journeyEnrollmentID(journey.ID, recipientID, recipient.JoinedAt) != enrollmentID {
		return nil
	}
	if _, blocked, err := w.store.SuppressionForSend(phase, journey.AccountID, EmailDigest(recipient.Email)); err != nil || blocked {
		return err
	}
	return w.resumeConfirmation(system, hold, run, journey, at)
}

// resumeConfirmation applies the same transition for a verified link and a
// verified import. The caller holds the journey and recipient locks and has
// checked the membership, suppression lists, owner and waiting step.
func (w *Worker) resumeConfirmation(system context.Context, hold gateHold, run map[string]any, journey journeyRow, at time.Time) error {
	enrollmentID := bare(str(run, "id"))
	waiting := str(run, "status") == "waiting"
	values := map[string]any{
		"enrollmentId": enrollmentID, "nextAt": at.UTC().Format(time.RFC3339Nano),
		"versionTime": memql.VersionTimeAfter(templateTime(run["createdAt"]), at).Format(time.RFC3339Nano),
	}
	mutation := "nudgeJourneyEnrollment"
	if !waiting {
		// A confirm step keeps its id through edits and goes on to the step
		// after it. Edited away, its former index names the next step left.
		index := max(0, min(integer(run, "stepIndex"), len(journey.Steps)))
		for i, step := range journey.Steps {
			if step.ID == str(run, "stepId") {
				if step.Kind != "confirm" {
					return nil
				}
				index = i + 1
				break
			}
		}
		next, status, completed := "", "active", ""
		if index < len(journey.Steps) {
			next = journey.Steps[index].ID
		} else {
			status, completed = "completed", at.UTC().Format(time.RFC3339Nano)
		}
		mutation = "advanceJourneyEnrollment"
		values["stepId"], values["stepIndex"], values["status"], values["exitReason"] = next, index, status, ""
		values["completedAt"], values["attempts"], values["lastError"] = completed, 0, ""
	}
	return w.lockedWrite(system, hold, mutation, enrollmentID, journey.AccountID, values)
}

// LiftOrganizationSuppression lifts an organization's own opt-out of one
// address, when it is an unsubscribe and not lifted already, as the
// instance's suppression work: a bounce, a complaint and an operator's block
// are never lifted, and the shared list is never touched. The lift is
// versioned after the row it changes.
func (s *Store) LiftOrganizationSuppression(ctx context.Context, accountID, digest string, at time.Time) error {
	row, err := s.organizationSuppression(ctx, accountID, digest)
	if err != nil {
		return err
	}
	if row == nil || str(row, "reason") != "unsubscribed" || str(row, "liftedAt") != "" {
		return nil
	}
	instance, err := asInstance(ctx, "suppression")
	if err != nil {
		return err
	}
	id := organizationSuppressionID(accountID, digest)
	return s.write(instance, "liftOrganizationSuppression", id, accountID, map[string]any{
		"suppressionId": id, "accountId": accountRef(accountID), "liftedAt": at.UTC().Format(time.RFC3339Nano),
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), at).Format(time.RFC3339Nano),
	})
}
