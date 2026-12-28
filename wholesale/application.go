package wholesale

// application.go -- the application form, and the builtin that takes a post
// of it: the form's rules, the store gate, the id the application is written
// at and one open application per address.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/fields"
)

const (
	// RefusalApplicationsClosed is the form's one refusal by name: the store
	// takes no application through this site now. It is answered alike for
	// every reason, the switch off, the store not set up, a site the store
	// does not admit, so a visitor cannot tell one from another.
	RefusalApplicationsClosed = "applications_closed"
	// SourceStorefront is how an application posted on the store's site
	// arrived.
	SourceStorefront = "storefront"
	// OpenApplicationNotWrittenLine is the line a post from an address with an
	// open application on the store leaves for the store's people.
	OpenApplicationNotWrittenLine = "wholesale: an application from an address with an open application on this store was not written"
	// submitConstruct is the builtin that takes a post.
	submitConstruct = "wholesaleSubmitApplication"
)

// packDescriptions are what a guide shows of the application's own fields.
var packDescriptions = map[string]string{
	"companyName":    "The business that applies.",
	"applicantName":  "The person who applies for it.",
	"applicantEmail": "The address the store answers at.",
}

// applicationForm is the form a visitor posts on the store's site. Its
// construct is the submit builtin, which the shopper surface runs as nobody
// with the post's three fields, the details of the fields its store declares
// and its four stamps.
func applicationForm() shopper.Form {
	own := Surface(fields.Pack)
	for i := range own {
		own[i].Description = packDescriptions[own[i].Name]
	}
	return shopper.Form{
		App:            Domain,
		Name:           "application",
		Construct:      submitConstruct,
		Kind:           shopper.KindBuiltin,
		Fields:         own,
		ExtraFields:    extraFields,
		RedirectOK:     "/wholesale/thank-you",
		RedirectError:  "/wholesale/problem",
		Refusals:       []string{RefusalApplicationsClosed},
		AcceptsAccount: true,
		Description:    "A wholesale application to the store the site serves, with the fields the store declares.",
	}
}

// errNotAccepting is the refusal of a post to a store that takes no
// application through this site now. One value, so no reason can be told from
// another; the shopper surface reads it as applications_closed.
var errNotAccepting error = &notAccepting{}

// notAccepting is errNotAccepting's type: its text is the app's, and it
// unwraps to the named refusal the shopper surface forwards on ?reason=.
type notAccepting struct{}

func (*notAccepting) Error() string { return "wholesale: this store is not accepting applications" }

// Unwrap is the refusal as the shopper surface reads it.
func (*notAccepting) Unwrap() error {
	return shopper.NewRefusal(RefusalApplicationsClosed, "the store is not accepting applications")
}

// submitApplication takes one post of the application form.
//
// A builtin rather than a mutation because what it checks is in other rows: a
// mutation cannot read the store's settings, the site or the store's other
// applications. The builtin decides, and the app's own mutation writes.
func (p *Provider) submitApplication(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx, owner := onRecordOf(ctx)
	storeID := bareID(trimmed(args["storeId"]))
	if storeID == "" {
		return nil, errors.New("wholesale: storeId is required; it is stamped from the binding the submission arrived through")
	}
	company, name, email, err := applicationContactOf(args)
	if err != nil {
		return nil, err
	}
	// The gate is closed by default: a store whose settings are absent has
	// not asked anybody for their business details.
	settings, err := p.settingsRowAt(ctx, storeID)
	if err != nil {
		return nil, err
	}
	if open, _ := settings["applicationsOpen"].(bool); !open {
		return nil, errNotAccepting
	}
	// The application is written at the id the shopper surface minted for
	// the post, so whatever the store relates to it can name it.
	applicationID := bareID(trimmed(args["submissionId"]))
	if applicationID == "" {
		return nil, errors.New("wholesale: submissionId is required; the shopper surface mints one per post, " +
			"and the application is written at it")
	}
	if owner == "" {
		return nil, errors.New("wholesale: an application stays on the record of the site's owner, and this call carries no actor")
	}
	// The builtin carries no capability, so any caller reaches it. A store takes
	// an application only as the shopper surface brings it, and every other call
	// is refused as a closed store refuses it.
	account := trimmed(args["accountId"])
	siteID := bareID(trimmed(args["siteId"]))
	if err := p.storefrontAdmits(ctx, siteID, storeID, account, owner); err != nil {
		return nil, err
	}
	// The details are held to the declaration on the settings row read
	// above, whoever called: the surface judged them by the same row, and a
	// direct caller is held to it here. They are judged and sealed before
	// anything is asked about other applications, so a refusal of them is the
	// same whoever has applied.
	decl, err := declarationOf(settings)
	if err != nil {
		return nil, err
	}
	details, err := detailsOf(args)
	if err != nil {
		return nil, err
	}
	if err := checkDetails(decl, details); err != nil {
		return nil, err
	}
	plain, sealed, fingerprints, err := sealDetails(decl, details)
	if err != nil {
		return nil, err
	}
	row := map[string]any{
		"applicationId":  applicationID,
		"ownerUserId":    owner,
		"storeId":        storeID,
		"siteId":         siteID,
		"companyName":    company,
		"applicantName":  name,
		"applicantEmail": email,
		"accountId":      accountRef(account),
		"source":         SourceStorefront,
		"submittedAt":    stamp(p.clock()),
	}
	for key, values := range map[string]map[string]any{"details": plain, "sealedDetails": sealed, "sealedFingerprints": fingerprints} {
		if len(values) > 0 {
			row[key] = values
		}
	}

	// Two posts of one address on a store take turns, on whichever node each
	// arrived, so the second finds what the first wrote. A visitor who leaves
	// from here on ends nothing: a write cut halfway may still be committed
	// after the lock is given back, beside the next post's.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kept := context.WithoutCancel(ctx)
	lock, err := p.hold(kept, applicationLock(storeID, email))
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	locked, end := context.WithTimeout(kept, lockedReadLimit)
	defer end()

	// Any caller who reaches the builtin can name the id, so it is
	// established absent before the write, and the write is fenced on it.
	taken, err := p.one(checks(locked), "applicationById", map[string]any{"applicationId": applicationID})
	if err != nil {
		return nil, err
	}
	if taken != nil {
		return p.existingSubmission(ctx, applicationID, storeID)
	}
	// One open application per address on a store. A post from an address
	// with one writes nothing and is answered as an accepted one, so nobody
	// posting somebody else's address learns who has applied. The store's
	// people see it in one line, which never names the address.
	open, err := p.openApplicationOf(locked, storeID, email)
	if err != nil {
		return nil, err
	}
	if open != "" {
		p.log().Info(OpenApplicationNotWrittenLine, "component", "wholesale", "storeId", storeID, "openApplicationId", bareID(open))
		return acceptedReceipt(applicationID, storeID, company)
	}
	if err := lock.Verify(locked); err != nil {
		return nil, err
	}
	writing, done := context.WithTimeout(kept, lockedWriteLimit)
	defer done()
	fenced := memql.ContextWithRowVersionFence(writing, applicationConcept, applicationID, time.Time{})
	if err := p.write(fenced, "createApplicationRow", applicationConcept, applicationID, row); err != nil {
		// Another write landed at this id between the check and this one:
		// the fence refuses the loser, or the guard does when the winner was
		// committed before the loser's read. Either is answered as a taken id.
		if lostTheRow(err) {
			return p.existingSubmission(ctx, applicationID, storeID)
		}
		return nil, err
	}
	return acceptedReceipt(applicationID, storeID, company)
}

// onRecordOf answers as whom a post is taken, and on whose record its
// application stays.
//
// A visitor is nobody. What their post needs read and written the app does as
// itself, so that a store takes applications whoever set its site up, and after
// they have left; and it holds each step to that site, its store and its
// organization, as the app sees every row. The application stays on the record of
// the site's owner. Anybody else who reaches the builtin acts as themself.
func onRecordOf(ctx context.Context) (context.Context, string) {
	if site, ok := shopper.FormSite(ctx, submitConstruct); ok {
		return checks(ctx), userRef(site.OwnerUserID)
	}
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		return ctx, userRef(ac.UserId)
	}
	return ctx, ""
}

// How long a post may read, and then write, under its lock. PostgreSQL ends a
// lock's session that sits idle for minutes, and these keep every post far
// inside that.
const (
	lockedReadLimit  = 10 * time.Second
	lockedWriteLimit = 10 * time.Second
)

// applicationLock is the write gate of one address's posts to one store. It
// holds the address as a digest, since a refused gate can name its key.
func applicationLock(storeID, email string) string {
	digest := sha256.Sum256([]byte(comparedAddress(email)))
	return "wholesale:application:" + storeID + ":" + hex.EncodeToString(digest[:])
}

// lostTheRow reports whether a write of a row that is written once failed
// because another write took its id first. The engine may hand the guard's refusal
// back as text, so the text is matched too.
func lostTheRow(err error) bool {
	return memql.IsRowVersionChanged(err) || errors.Is(err, errWrittenOnce) ||
		strings.Contains(err.Error(), errWrittenOnce.Error())
}

// acceptedReceipt answers a post that was accepted: the id it was given, the
// store and the company it sent. A post written and a post from an address
// with an open application, not written, are answered alike.
func acceptedReceipt(applicationID, storeID, company string) ([]memorynodes.MemoryNode, error) {
	return receipt("wholesale:application:accepted", map[string]any{
		"applicationId": applicationID,
		"storeId":       storeID,
		"companyName":   company,
	})
}

// existingSubmission answers a post at an id already taken. A repeat is the
// same post again, to the same store, so a caller who can read the application
// is answered its id and nothing is written; a caller who cannot is told only
// that the id is taken.
func (p *Provider) existingSubmission(ctx context.Context, applicationID, storeID string) ([]memorynodes.MemoryNode, error) {
	row, err := p.one(ctx, "applicationById", map[string]any{"applicationId": applicationID})
	if err != nil || row == nil || bareID(trimmed(row["storeId"])) != storeID {
		return nil, fmt.Errorf("wholesale: application id %q is already taken", applicationID)
	}
	return receipt("wholesale:application:accepted", map[string]any{
		"applicationId": applicationID,
		"storeId":       storeID,
		"existing":      true,
	})
}

// applicationContactOf is an application's company, applicant and address,
// each trimmed and held to the form's own rules: every one is required, none
// is longer than the form admits, and the address is shaped like one. A
// refusal names the field, never its value.
func applicationContactOf(args map[string]any) (company, name, email string, err error) {
	values := map[string]string{}
	for _, f := range applicationForm().Fields {
		v := trimmed(args[f.Name])
		if v == "" && f.Required {
			return "", "", "", errors.New("wholesale: companyName, applicantName and applicantEmail are the minimum an application needs to be one")
		}
		if len(v) > f.EffectiveMaxLength() {
			return "", "", "", fmt.Errorf("wholesale: %s is at most %d bytes; this one is %d", f.Name, f.EffectiveMaxLength(), len(v))
		}
		if v != "" && !f.MatchesFormat(v) {
			return "", "", "", fmt.Errorf("wholesale: %s is not %s", f.Name, formatNoun(f.Format))
		}
		values[f.Name] = v
	}
	return values["companyName"], values["applicantName"], values["applicantEmail"], nil
}

// formatNoun names what a value of a field's format is, for a refusal.
func formatNoun(format string) string {
	if format == shopper.FormatEmail {
		return "an email address"
	}
	return "in the format " + format
}

// storefrontAdmits refuses a post, as a store that takes no application
// refuses it, unless all of these hold:
//
//   - it names a site that serves the store;
//   - the store's settings are tied to an account, and the site is of it;
//   - the account it carries is that site's, and not empty, or a direct
//     caller could write an application of no account into the store;
//   - the application is to stay on the record of that site's owner, so nobody
//     else calls for themself;
//   - the account is active.
//
// The site and the account are read as the system: the judgement is of them, not
// of who can read them.
func (p *Provider) storefrontAdmits(ctx context.Context, siteID, storeID, account, owner string) error {
	if siteID == "" {
		return errNotAccepting
	}
	site, err := p.one(checks(ctx), "siteById", map[string]any{"siteId": siteID})
	if err != nil {
		return err
	}
	if site == nil || !servesStore(site, storeID) {
		return errNotAccepting
	}
	settings, err := p.settingsRowAt(ctx, storeID)
	if err != nil {
		return err
	}
	tied := bareID(trimmed(settings["accountId"]))
	siteAccount := bareID(trimmed(site["accountId"]))
	if tied == "" || siteAccount != tied {
		return errNotAccepting
	}
	if bareID(account) == "" || bareID(account) != siteAccount || userRef(trimmed(site["ownerUserId"])) != owner {
		return errNotAccepting
	}
	organization, err := p.one(checks(ctx), "clientAccountById", map[string]any{"accountId": accountRef(account)})
	if err != nil {
		return err
	}
	if trimmed(organization["status"]) != "active" {
		return errNotAccepting
	}
	return nil
}

// servesStore reports whether a site's serving or preview binding names the
// store, in whichever form the binding holds its id.
func servesStore(site map[string]any, bareStore string) bool {
	if bareStore == "" {
		return false
	}
	for _, key := range []string{"binding", "previewBinding"} {
		b, _ := site[key].(map[string]any)
		if strings.EqualFold(bareID(trimmed(b["storeId"])), bareStore) {
			return true
		}
	}
	return false
}

// comparedAddress is an address as two applications' addresses are compared:
// trimmed and lower-cased.
func comparedAddress(address string) string { return strings.ToLower(strings.TrimSpace(address)) }

// sameAddress is the one rule of when two applications are of the same
// address. An empty address is no address and matches nothing.
func sameAddress(a, b string) bool {
	x := comparedAddress(a)
	return x != "" && x == comparedAddress(b)
}

// openApplicationOf is the id of an open application of email's address on the
// store, or "" when there is none: one the store's people have not rejected,
// nor revoked after approving it. The address's applications are read as the
// system, since one the caller cannot read still counts, and no others: the
// read is under the post's lock, and a store may hold thousands.
func (p *Provider) openApplicationOf(ctx context.Context, storeID, email string) (string, error) {
	apps, err := p.allRows(auth.ContextWithInternalOrigin(checks(ctx)), "applicationsOfAddress",
		map[string]any{"storeId": bareID(storeID), "spaced": " " + comparedAddress(email) + " "})
	if err != nil {
		return "", err
	}
	for _, app := range apps {
		if s, _ := app["applicantEmail"].(string); !sameAddress(s, email) {
			continue
		}
		status, err := p.decidedStatus(checks(ctx), app)
		if err != nil {
			return "", err
		}
		if status.Decision != "Rejected" && status.Decision != "Revoked" {
			return trimmed(app["id"]), nil
		}
	}
	return "", nil
}

// decidedStatus is where an application stands by its decision log, read under
// ctx.
func (p *Provider) decidedStatus(ctx context.Context, app map[string]any) (decisions.Status, error) {
	events, _, err := decisions.Read(bareID(trimmed(app["id"])), trimmed(app["siteId"]), trimmed(app["storeId"]), trimmed(app["accountId"]),
		func(id string) (map[string]any, error) {
			return p.one(ctx, "applicationDecisionById", map[string]any{"decisionId": id})
		})
	if err != nil {
		return decisions.Status{}, err
	}
	return decisions.Assess(events), nil
}
