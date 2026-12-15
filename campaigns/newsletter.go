package campaigns

// newsletter.go -- a site's newsletter form: the binding of one site to the
// audience its sign-ups join, with the consent sentence its form shows
// (campaignConfigureNewsletter). A binding never touches the site's switch:
// whether a site answers its forms at all is os-deploy shopper-forms'.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// newsletterLockPrefix begins the key of every newsletter lock.
const newsletterLockPrefix = "campaign-newsletter:"

// A consent sentence's length, in bytes once trimmed.
const minConsentBytes, maxConsentBytes = 10, 1000

var (
	errNewsletterSite      = refusal("select a deployable while connected to the cluster")
	errNewsletterOwned     = refusal("choose an organization-owned deployable")
	errNewsletterForbidden = forbidden("newsletter setup requires permission to update this deployable")
	errNewsletterEnabled   = refusal("choose whether to accept newsletter signups")
	errNewsletterConsent   = refusal("write a short consent sentence for the signup form (10–1000 characters)")
	errNewsletterMoved     = refusal("a newsletter cannot change organizations")
	errNewsletterAudience  = refusal("choose an active audience in this organization")
	errNewsletterChanged   = refusal("this newsletter changed; reload before saving")
	errNewsletterLocked    = refusal("Someone else is changing this newsletter. Try again in a moment.")
	// errNewsletterNoRevision is a stored binding whose revision reads as no
	// time: a fault of the row, which no reload cures, so not a refusal.
	errNewsletterNoRevision = errors.New("newsletter has no readable revision")
)

// newsletterID is the id of a site's binding: a site has one.
func newsletterID(site string) string { return sha256Hex("newsletter-site\x00" + bare(site)) }

// newsletterLock is the key of a newsletter lock: what it locks (site,
// audience), and its bare id.
func newsletterLock(kind, id string) string { return newsletterLockPrefix + kind + ":" + id }

// newsletterRow is the first row a query answers the caller, on a fresh read,
// nil when it answers none.
func (w *Worker) newsletterRow(ctx context.Context, query, key, value string) (map[string]any, error) {
	rows, err := w.store.rows(ctx, query, map[string]any{key: value})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// newsletterSite reads a site for its binding, and the organization that owns
// it: a site with no organization or no owner takes no newsletter. In that
// organization the caller must be able to send and to read its deployables.
func (w *Worker) newsletterSite(ctx context.Context, siteID string) (map[string]any, string, error) {
	site, err := w.newsletterRow(ctx, "siteById", "siteId", siteID)
	if err != nil {
		return nil, "", err
	}
	account := bare(str(site, "accountId"))
	if site == nil || account == "" || str(site, "ownerUserId") == "" {
		return nil, "", errNewsletterOwned
	}
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return nil, "", err
	}
	if w.capable == nil || !w.capable(ctx, account, auth.VerbRead, "app:deployables") {
		return nil, "", errNewsletterForbidden
	}
	return site, account, nil
}

// handleConfigureNewsletter is campaignConfigureNewsletter: it binds a site to
// an active audience of the site's organization, with the consent sentence its
// form shows, and turns its sign-ups on or off. A changed binding is saved at
// the exact revision the caller read; the same binding again writes nothing
// and keeps its revision, which the form sends as consentRevision.
func (w *Worker) handleConfigureNewsletter(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	siteID := bare(argString(args, "siteId"))
	if !templateIDPattern.MatchString(siteID) || callerUserID(ctx) == "" {
		return nil, errNewsletterSite
	}
	// Before the lock, the caller must be able to send in the site's
	// organization, read its deployables and manage its email, so that
	// somebody who may not costs no lock. Under it the site is read and asked
	// again.
	_, account, err := w.newsletterSite(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if err := w.requireManagePart(ctx, account); err != nil {
		return nil, err
	}
	hold, err := w.takeGate(ctx, newsletterLock("site", siteID), errNewsletterLocked)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	site, account, err := w.newsletterSite(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if err := w.requireManagePart(ctx, account); err != nil {
		return nil, err
	}
	prior, err := w.newsletterRow(ctx, "newsletterForSite", "siteId", siteID)
	if err != nil {
		return nil, err
	}
	enabled, ok := args["enabled"].(bool)
	if !ok {
		return nil, errNewsletterEnabled
	}
	values := map[string]any{
		"newsletterId": newsletterID(siteID),
		"siteId":       siteID,
		"accountId":    accountRef(account),
		"audienceId":   bare(argString(args, "audienceId")),
		"enabled":      enabled,
		"consentText":  strings.TrimSpace(argString(args, "consentText")),
		"storeId":      bare(str(objectField(site, "binding"), "storeId")),
	}
	consent := str(values, "consentText")
	if len(consent) < minConsentBytes || len(consent) > maxConsentBytes || strings.IndexFunc(consent, unicode.IsControl) >= 0 {
		return nil, errNewsletterConsent
	}
	if prior != nil && !sameOrganization(str(prior, "accountId"), account) {
		return nil, errNewsletterMoved
	}
	stored := templateTime(prior["createdAt"])
	if prior != nil && stored.IsZero() {
		return nil, errNewsletterNoRevision
	}
	// The audience is asked when sign-ups are turned on or it changes, so a
	// binding whose audience was archived since can always be turned off.
	sameAudience := prior != nil && bare(str(prior, "audienceId")) == str(values, "audienceId")
	if enabled || !sameAudience {
		if err := w.newsletterPreflight(ctx, values); err != nil {
			return nil, err
		}
	}
	if prior != nil && sameNewsletter(prior, values) {
		return newsletterReceipt(prior)
	}
	if prior == nil && argString(args, "expectedRevision") != "" ||
		prior != nil && !stored.Equal(templateTime(args["expectedRevision"])) {
		return nil, errNewsletterChanged
	}
	values["versionTime"] = w.revisionAfter(stored).Format(time.RFC3339Nano)
	if err := w.lockedWrite(ctx, hold, "configureNewsletter", newsletterID(siteID), account, values); err != nil {
		return nil, err
	}
	values["id"], values["createdAt"] = values["newsletterId"], values["versionTime"]
	return newsletterReceipt(values)
}

// newsletterPreflight asks what a binding needs to take sign-ups: an active
// audience in the binding's organization, and the caller's right to send
// there.
func (w *Worker) newsletterPreflight(ctx context.Context, row map[string]any) error {
	audience, found, err := w.store.AudienceByID(ctx, str(row, "audienceId"))
	if err != nil {
		return err
	}
	if !found || !sameOrganization(str(row, "accountId"), audience.AccountID) || audience.Status == "archived" {
		return errNewsletterAudience
	}
	return w.requireSendAuthority(ctx, str(row, "accountId"))
}

// sameNewsletter reports whether a stored binding already says what values
// say: the same site, organization, audience and store, their ids compared
// bare, sign-ups on or off alike, and the same sentence.
func sameNewsletter(row, values map[string]any) bool {
	for _, key := range []string{"siteId", "accountId", "audienceId", "storeId"} {
		if bare(str(row, key)) != bare(str(values, key)) {
			return false
		}
	}
	return booleanOr(row, "enabled", false) == booleanOr(values, "enabled", false) && str(row, "consentText") == str(values, "consentText")
}

// newsletterReceipt is the answer to a binding's save: the binding, its
// revision (its row's createdAt) and whether it takes sign-ups.
func newsletterReceipt(row map[string]any) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignNewsletterSaved", map[string]any{
		"saved":        true,
		"newsletterId": bare(str(row, "id")),
		"revision":     templateTime(row["createdAt"]).UTC().Format(time.RFC3339Nano),
		"enabled":      booleanOr(row, "enabled", false),
	})
}
