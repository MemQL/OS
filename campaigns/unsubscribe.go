package campaigns

// unsubscribe.go -- the unsubscribe page, and RFC 8058's one-click.
//
// # GET shows, POST acts
//
// A GET or HEAD never unsubscribes anyone. Mail clients, link scanners and
// security appliances fetch the links a message carries, and a GET that wrote
// would opt people out of mail they wanted, which is why RFC 8058 names a
// POST. So a GET shows one button, which POSTs the token back, and a mail
// client's one-click POSTs List-Unsubscribe=One-Click to the same address;
// either POST acts.
//
// # What the page trusts
//
// The token, and nothing else. It seals the owner, the person, the account and
// the mailbox's digest, and the page opens it before it reads or writes
// anything. It reads the person only in the token's account, to bring that
// membership along and to record the consent, on the token's owner's record;
// nothing the request says decides whose row is read.
//
// A valid token answers the same page whether the person is still there or
// not. A write that fails answers 503, so neither a person nor a mail client
// is told an opt-out happened when it did not.

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
)

// The unsubscribe page's words, the source's.
const (
	unsubscribeRetry = `<h1>Please try again</h1><p>We could not save your unsubscribe request. Please try this link again shortly.</p>`
	unsubscribeDone  = `<h1>Unsubscribed</h1><p>You will not receive further emails from this sender. ` +
		`It may take a short time for a send already in progress to stop.</p>`
	unsubscribeInvalid = `<h1>This link is not valid</h1><p>The unsubscribe link could not be verified. ` +
		`It may have been altered in transit. Replying to the message and asking to be removed will also work.</p>`
)

// unsubscribeTitle is the page's title, named with the account's name when
// there is one.
func unsubscribeTitle(org string) string {
	return pageTitle("Unsubscribe", "Unsubscribe from %s", org)
}

// unsubscribeConfirm is what a GET shows: one button, which POSTs the token.
func unsubscribeConfirm(token, org string) string {
	detail := "Confirm that you no longer want to receive these emails."
	if org != "" {
		detail = "Confirm that you no longer want to receive emails from " + html.EscapeString(org) + "."
	}
	return `<h1>Unsubscribe</h1><p>` + detail + `</p>` +
		// Escaped where it is written: the one value on the page that came off
		// the wire.
		`<form method="POST"><input type="hidden" name="token" value="` + html.EscapeString(token) + `">` +
		`<button type="submit">Unsubscribe me</button></form>`
}

// serveUnsubscribe answers one request to the unsubscribe page, in order: the
// token; the key ring, which asks to be tried again when it cannot be read,
// before any budget; the token opened, a bad link spending the address's
// budget and answered as not valid; another account's token, the plain 404,
// before any budget; the link's budget. Then a GET or HEAD shows the button,
// and a POST decides under the keys and says it is done, with the way back to
// the member's preferences. A page that failed reads no name, and a request
// already over takes no keys.
func (w *Worker) serveUnsubscribe(rw http.ResponseWriter, r *http.Request, site pageSite, limit pageLimit) {
	const page = "unsubscribe"
	token, parsed := pageToken(rw, r)
	ring, err := w.pageRing(r.Context())
	if err != nil {
		w.retryPage(rw, r, page, unsubscribeTitle(""), unsubscribeRetry, err)
		return
	}
	p, err := UnsubscribePayload{}, errBadToken
	if parsed {
		p, err = ParseUnsubscribeToken(ring, token)
	}
	if err != nil || p.AccountID == "" || p.EmailDigest == "" {
		if !limit.Unverified() {
			return
		}
		if errors.Is(err, errUnknownUnsubscribeKey) {
			w.warnUnknownKey(page, unsubscribeKeyIDOf(token))
		}
		writePage(rw, r, http.StatusBadRequest, unsubscribeTitle(""), unsubscribeInvalid)
		return
	}
	if !servesAccount(site, p.AccountID) {
		pageNotFound(rw, r)
		return
	}
	if !limit.Verified(pageTokenKey(UnsubscribePath, p)) {
		return
	}
	if r.Method != http.MethodPost {
		org := w.orgName(r.Context(), p.AccountID)
		writePage(rw, r, http.StatusOK, unsubscribeTitle(org), unsubscribeConfirm(token, org))
		return
	}

	phase, cancel := context.WithTimeout(r.Context(), pagePhase)
	defer cancel()
	if err := w.unsubscribeHeld(phase, p); err != nil {
		w.retryPage(rw, r, page, unsubscribeTitle(""), unsubscribeRetry, err)
		return
	}
	org := w.orgName(r.Context(), p.AccountID)
	back := w.wayBack(r.Context(), site, LinkPayload{
		OwnerUserID: p.OwnerUserID, RecipientID: p.RecipientID, AccountID: p.AccountID, EmailDigest: p.EmailDigest,
	})
	writePage(rw, r, http.StatusOK, unsubscribeTitle(org), unsubscribeDone+changedYourMind(back))
}

// unsubscribeHeld decides p's opt-out under the person's and the mailbox's
// keys (holdChoice), through a store that asks before each write whether they
// are still held, and gives the keys back before it returns.
func (w *Worker) unsubscribeHeld(phase context.Context, p UnsubscribePayload) error {
	hold, err := w.holdChoice(phase, p.RecipientID, p.AccountID, p.EmailDigest)
	if err != nil {
		return err
	}
	defer hold.Release()
	return w.unsubscribeMailbox(phase, NewStore(pageGateEngine{Engine: w.store.engine, hold: hold}), p, "one_click")
}

// unsubscribeMailbox records the opt-out p seals, its account's of its
// mailbox, then brings the person along: the source's, made to write once.
//
// The person is read as the app's own work for the token's account
// (forOrganization), fresh, and matches when found there at the token's mailbox.
// The token's owner may have left. Unless an unlifted opt-out of the mailbox
// stands, whatever its reason, the account's opt-out is recorded, with the
// person's domain when they match. It is the token's account and mailbox
// whatever the person has become since the send: a person moved, readdressed
// or deleted still leaves the mailbox opted out where the message came from.
// A read of the person that fails is not taken for no match: once the opt-out
// is decided, the read's error is returned, so the page asks to be tried
// again, and the retry finds the opt-out stored and writes only the withdraw
// and the status. Only a person who matches is changed: the withdraw, by
// source, unless its id is stored, where a failure is a warning, since the
// opt-out and the person's state are what stop the mail; then the person
// unsubscribed, unless they already are.
func (w *Worker) unsubscribeMailbox(ctx context.Context, s *Store, p UnsubscribePayload, source string) error {
	owner := forOrganization(ctx, "links", p.OwnerUserID, p.AccountID)
	recipient, found, readErr := s.RecipientByID(owner, p.RecipientID)
	matches := readErr == nil && found && sameOrganization(p.AccountID, recipient.AccountID) && EmailDigest(recipient.Email) == p.EmailDigest

	stored, err := s.organizationSuppression(ctx, p.AccountID, p.EmailDigest)
	if err != nil {
		return err
	}
	if stored == nil || str(stored, "liftedAt") != "" {
		domain := ""
		if matches {
			domain = EmailDomain(recipient.Email)
		}
		if err := s.RecordOrganizationSuppression(ctx, p.AccountID, p.EmailDigest, "unsubscribed", domain, ""); err != nil {
			return err
		}
	}
	if readErr != nil {
		return readErr
	}
	if !matches {
		return nil
	}

	now := w.nowUTC()
	eventID := sha256Hex("email-unsubscribe\x00" + bare(p.RecipientID) + "\x00" + strconv.FormatInt(recipient.JoinedAt.UnixNano(), 10))
	exists, err := s.consentExists(owner, eventID)
	if err == nil && !exists {
		err = s.RecordConsent(owner, ConsentWithdraw, ConsentRecord{
			EventID: eventID, EmailDigest: p.EmailDigest, Source: source, RecipientID: p.RecipientID, AccountID: p.AccountID, OccurredAt: now,
		})
	}
	if err != nil {
		w.logPage(slog.LevelWarn, "campaigns: recorded an unsubscribe but not its consent event", "error", errorClass(err))
	}
	if recipient.SubscriptionStatus == "unsubscribed" {
		return nil
	}
	return s.SetRecipientSubscription(owner, p.RecipientID, "unsubscribed", now)
}

// unsubscribeKeyIDOf is the key id a token names, for the warning about a key
// the node does not hold, so an operator can tell which key went missing: ""
// for anything not shaped like a u4 token, so the log never repeats what a
// sender chose. linkKeyIDOf is its page links' twin.
func unsubscribeKeyIDOf(token string) string {
	if len(token) > maxUnsubscribeTokenBytes {
		return ""
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != unsubscribeTokenParts || parts[0] != unsubscribeTokenVersion || !wellFormedKeyID(parts[1], unsubscribeKeyIDBytes) {
		return ""
	}
	return parts[1]
}
