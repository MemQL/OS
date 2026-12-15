package campaigns

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

// links.go -- the URLs placed in an email.
//
// Every link in a message is built here, on the host its organization chose
// (linkhost.go) and with the instance's link key (linkkey.go), so there is one
// place that knows the shape of a link and the pages cannot drift from the
// one-click unsubscribe. Each builder mints the token for ITS page and nothing
// else, so a URL built by ConfirmURL opens the confirm page and no other.
//
// A host that is blank, not written as the hostname register keeps it, or a
// site's sandbox host is refused here (see requireLinkHost): a link on it is a
// bare path no mail client can open, or a page no recipient may see. Whether
// the host serves the organization's live site is linkhost.go's question,
// asked again whenever a message's links are built.
//
// # What a link gives away
//
// Every token is sealed (token.go, link_token.go): what it carries -- who the
// message is for, the organization, a digest of the address, the names it
// showed -- cannot be read from the link, and these are the links that get
// forwarded and posted. The token rides the query string, so it reaches access
// logs and browser history as it is.
//
// # From builders to a message
//
// The builders take a payload. A message needs all of its links at once, built
// from the same facts about the same send, so Worker.messageLinks does that.
// What a message does with them is render.go's business: four merge tags, the
// footer, the List-Unsubscribe pair.

const (
	// UnsubscribePath, ConfirmPath, PreferencesPath and ViewPath are the
	// routes the four email-link pages are served from, on every link host.
	// They are exact paths: the token rides in the query, not in the path.
	UnsubscribePath = "/_memql/email/unsubscribe"
	ConfirmPath     = "/_memql/email/confirm"
	PreferencesPath = "/_memql/email/preferences"
	ViewPath        = "/_memql/email/view"
)

// UnsubscribeURL is the one-click unsubscribe link for a recipient: the u4
// token at UnsubscribePath, sealed with key.
func UnsubscribeURL(host, key string, p UnsubscribePayload) (string, error) {
	if err := requireLinkHost(host); err != nil {
		return "", err
	}
	token, err := MintUnsubscribeToken(key, p)
	if err != nil {
		return "", err
	}
	return linkURL(host, UnsubscribePath, token), nil
}

// ConfirmURL is the link that opens the confirm-subscription page. p must carry
// ExpiresAt; confirmLinkLifetime is how far ahead a caller sets it.
func ConfirmURL(host, key string, p LinkPayload) (string, error) {
	return pageURL(host, key, LinkConfirm, ConfirmPath, p)
}

// PreferencesURL is the link that opens the preferences page.
func PreferencesURL(host, key string, p LinkPayload) (string, error) {
	return pageURL(host, key, LinkPreferences, PreferencesPath, p)
}

// ViewURL is the link that opens the view-in-browser page. p must carry the
// template and the template revision that was sent.
func ViewURL(host, key string, p LinkPayload) (string, error) {
	return pageURL(host, key, LinkView, ViewPath, p)
}

func pageURL(host, key string, kind LinkKind, path string, p LinkPayload) (string, error) {
	if err := requireLinkHost(host); err != nil {
		return "", err
	}
	token, err := MintLinkToken(key, kind, p)
	if err != nil {
		return "", err
	}
	return linkURL(host, path, token), nil
}

// requireLinkHost refuses a host no link can open on. Without one a link would
// be a bare path (/_memql/email/confirm?token=...) that no mail client can open,
// and nothing would say so: the token would seal and the URL would build. A
// host is a name as the hostname register keeps it (memql.CanonicalHostname:
// lower case, no final dot, no scheme, port or path), and never a site's
// sandbox host, which is private to the site.
func requireLinkHost(host string) error {
	canonical, err := memql.CanonicalHostname(host)
	if err != nil || canonical != host || strings.HasPrefix(host, sites.SandboxPrefix) {
		return fmt.Errorf("campaigns: %q is not a link host, so no email link can be built", host)
	}
	return nil
}

// linkURL joins host, path and token: https://<host><path>?token=<escaped
// token>. The host is one requireLinkHost accepts.
func linkURL(host, path, token string) string {
	return "https://" + host + path + "?token=" + url.QueryEscape(token)
}

// MessageLinks is every address a message can point at. A message points at its
// own unsubscribe page, its preferences page and a copy of itself in a browser;
// a confirmation also points at the page that confirms the subscription.
//
// Unsubscribe is required, and renderMessage refuses a message without it. The
// other three may be empty and then render empty: Confirm is empty on every
// message that is not a confirmation, and View is empty when it could not be
// built (see Worker.messageLinks).
type MessageLinks struct {
	Unsubscribe string
	Preferences string
	View        string
	Confirm     string
}

// linkRequest is what Worker.messageLinks needs to build one message's links:
// who the message is for, what it is, and what it showed.
//
// The recipient, organization and template ids may be in either form;
// messageLinks carries them bare.
type linkRequest struct {
	OwnerUserID string
	RecipientID string
	AccountID   string
	EmailDigest string

	// TemplateID and TemplateRevision say which version of which template was
	// sent. They are the frozen copy's, not the template's current ones: the
	// view page shows the message as it went out.
	TemplateID       string
	TemplateRevision string

	// CampaignName is what {{campaignName}} showed, and SenderName is the name
	// the footer SHOWED -- footerSender's answer, which is the sender's name,
	// else the organization's, else "this mailing list" -- so a later view
	// renders the same words. The stored sender name may be empty and the
	// footer still named somebody; the page has to be given who. The campaign's
	// name is the template's subject, which nothing caps by characters, and an
	// organization's name has no cap of its own, so both are cut on their way
	// into the token (maxCampaignNameRunes, maxSenderNameRunes) rather than
	// trusted.
	CampaignName string
	SenderName   string

	// Confirm asks for the confirm-subscription link too. Only a confirmation
	// email is given one: it is a request to start mailing somebody, and it
	// expires confirmLinkLifetime from now.
	Confirm bool

	// ConfirmExpiresAt, when set, is when the confirm link expires, in place of
	// confirmLinkLifetime from now. The view page sets it to the end of the
	// member's own window, so reading an old email never lengthens it.
	ConfirmExpiresAt time.Time
}

// linkRefusal is why no link can be built for a message, in a sentence for the
// owner that says what to do, as templateFault is the template author's. A
// caller holds the send with it. A read the node could not make is a
// linkReadFailure; any other error from messageLinks is the request's own.
type linkRefusal string

func (r linkRefusal) Error() string { return string(r) }

// errNoLinkKey is the refusal when the node can read no link key.
const errNoLinkKey = linkRefusal("No link key can be read on this node. Make one with os-deploy email-link-key, and see os-deploy email-status.")

// linkReadFailure is a read messageLinks could not make, of the link key or of
// the link host. It is the node's failure and decides nothing about the
// message, which may get its links once the read succeeds. errors.Is and
// errors.As reach the failure it carries.
type linkReadFailure struct{ err error }

func (f linkReadFailure) Error() string { return f.err.Error() }

func (f linkReadFailure) Unwrap() error { return f.err }

// messageLinks builds the links of one message, on the host the organization's
// links open on and with the instance's current link key; the previous key only
// verifies.
//
// The owner, the recipient, the digest and the organization are required: a
// request without one is the caller's mistake, refused with a plain error
// before anything is read. A node with no link key, or an organization with no
// host its links open on, gets a linkRefusal and no links. A read of the key
// or of the host that fails is a linkReadFailure, which carries the failure
// and decides nothing about the message. Any other error is the request's
// own: a field it lacks, or a link minting refuses to make from it.
//
// Unsubscribe and Preferences are required: a message that cannot be given them
// is not sent, and the error says why. View is not. It is a courtesy, and a
// message that cannot be given one still goes out with the opt-out it has to
// have. It can only fail through a programming error (an id or a revision that
// is missing, or names longer than the caps allow into a token), so the failure
// is logged at error level, loudly enough to be fixed, and the link is left out.
//
// Recipient, organization and template ids are carried bare, as the
// unsubscribe token has always carried them; the owner is carried as given.
func (w *Worker) messageLinks(ctx context.Context, req linkRequest) (MessageLinks, error) {
	// Minting bares the organization too; the bare here serves the required check and the log.
	recipientID, accountID, templateID := bare(req.RecipientID), bare(req.AccountID), bare(req.TemplateID)
	for _, required := range []struct{ name, value string }{
		{"owner", req.OwnerUserID}, {"recipient", recipientID}, {"email digest", req.EmailDigest}, {"organization", accountID},
	} {
		if strings.TrimSpace(required.value) == "" {
			return MessageLinks{}, fmt.Errorf("campaigns: a message's links need its %s", required.name)
		}
	}

	keys, err := w.linkKeys(ctx)
	if err != nil {
		return MessageLinks{}, linkReadFailure{err}
	}
	if keys.Current == "" {
		return MessageLinks{}, errNoLinkKey
	}
	host, refused, err := w.linkHost(ctx, req.AccountID)
	if err != nil {
		return MessageLinks{}, linkReadFailure{err}
	}
	if refused != "" {
		return MessageLinks{}, linkRefusal(refused)
	}

	var links MessageLinks
	if links.Unsubscribe, err = UnsubscribeURL(host.Hostname, keys.Current, UnsubscribePayload{
		OwnerUserID: req.OwnerUserID, RecipientID: recipientID, AccountID: accountID, EmailDigest: req.EmailDigest,
	}); err != nil {
		return MessageLinks{}, err
	}

	page := LinkPayload{OwnerUserID: req.OwnerUserID, RecipientID: recipientID, AccountID: accountID, EmailDigest: req.EmailDigest}
	if links.Preferences, err = PreferencesURL(host.Hostname, keys.Current, page); err != nil {
		return MessageLinks{}, err
	}

	view := page
	view.TemplateID, view.TemplateRevision = templateID, req.TemplateRevision
	view.SenderName = clipRunes(req.SenderName, maxSenderNameRunes)
	view.CampaignName = clipRunes(req.CampaignName, maxCampaignNameRunes)
	if links.View, err = ViewURL(host.Hostname, keys.Current, view); err != nil {
		if w.logger != nil {
			w.logger.Error("campaigns: no view-in-browser link could be built; the message goes without it",
				"template", templateID, "recipient", recipientID, "account", accountID, "error", err)
		}
		links.View = ""
	}

	if req.Confirm {
		confirm := page
		expires := w.nowUTC().Add(confirmLinkLifetime)
		if !req.ConfirmExpiresAt.IsZero() {
			expires = req.ConfirmExpiresAt
		}
		confirm.ExpiresAt = expires.Unix()
		if links.Confirm, err = ConfirmURL(host.Hostname, keys.Current, confirm); err != nil {
			return MessageLinks{}, err
		}
	}
	return links, nil
}

// The longest names the view link has to carry.
//
// The view link carries the campaign's name and the sender's, and a token over
// maxLinkTokenBytes is refused. Both are free text: the campaign's name is the
// template's subject, and the sender's name the link carries can be the
// organization's, which has no cap of its own. So both are cut on their way into
// the token, and {{campaignName}} is cut alike (renderMessage), so a message and
// its view link say the same name. The sender's cap is the one
// v1:campaigns:senderIdentity declares on fromName, and a test ties the two
// together. At these lengths the longest token possible is about 3 kB, with
// every character one that JSON writes in six bytes.
const maxCampaignNameRunes, maxSenderNameRunes = 200, 100

// clipRunes cuts s to at most limit characters, never in the middle of one.
func clipRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit])
}
