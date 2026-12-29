package campaigns

// newsletter.go -- a site's newsletter form: the binding of one site to the
// audience its sign-ups join, with the consent sentence its form shows
// (campaignConfigureNewsletter), and the sign-up the form posts
// (campaignSubscribe). A binding never touches the site's switch: whether a
// site answers its forms at all is os-deploy shopper-forms'.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/discovery"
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
	errNewsletterTesting   = refusal("choose an active audience in this organization for the testing list")
	errNewsletterApart     = refusal("choose a testing list other than the newsletter's audience")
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
// organization the caller must be able to send, to read its deployables and to
// set up its email.
//
// Where places decide, whoever sets sending up there may, whether or not they are
// shown its websites. So the instance reads the site, and they are told of none in
// an organization where they may not.
func (w *Worker) newsletterSite(ctx context.Context, siteID string) (map[string]any, string, error) {
	reading, err := asInstanceByPlace(ctx, "newsletters")
	if err != nil {
		return nil, "", err
	}
	site, err := w.newsletterRow(reading, "siteById", "siteId", siteID)
	if err != nil {
		return nil, "", err
	}
	account := bare(str(site, "accountId"))
	if site == nil || account == "" || str(site, "ownerUserId") == "" {
		return nil, "", errNewsletterOwned
	}
	if !discovery.NeedsDataRight() {
		asking, failures := auth.ContextHearingReadFailures(ctx)
		err := w.requirePart(asking, account, setUpPart)
		if unread := discovery.Unread(ctx, failures); unread != nil {
			discovery.PassOn(ctx, unread)
		} else if err != nil {
			return nil, "", errNewsletterOwned
		}
		return site, account, err
	}
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return nil, "", err
	}
	if w.capable == nil || !w.capable(ctx, account, auth.VerbRead, "app:deployables") {
		return nil, "", discovery.Refusal(errNewsletterForbidden, "deployables/see")
	}
	return site, account, w.requirePart(ctx, account, setUpPart)
}

// handleConfigureNewsletter is campaignConfigureNewsletter: it binds a site to
// an active audience of the site's organization, with the consent sentence its
// form shows, and turns its sign-ups on or off. It names, when asked, the
// testing list: another active audience of the organization, which sign-ups
// on the site's testing address join instead (signupAudience). A call that
// names none clears it. A changed binding is saved at the exact revision the
// caller read; the same binding again writes nothing and keeps its revision,
// which the form sends as consentRevision.
func (w *Worker) handleConfigureNewsletter(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	siteID := bare(argString(args, "siteId"))
	if !templateIDPattern.MatchString(siteID) || callerUserID(ctx) == "" {
		return nil, errNewsletterSite
	}
	// Before the lock, the caller must be able to send in the site's
	// organization, read its deployables and set up its email, so that
	// somebody who may not costs no lock. Under it the site is read and asked
	// again.
	if _, _, err := w.newsletterSite(ctx, siteID); err != nil {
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
		// Written even when empty: an insert onto the stored binding keeps any
		// field it leaves out, and a call that names no testing list clears it.
		"testingAudienceId": bare(argString(args, "testingAudienceId")),
	}
	consent := str(values, "consentText")
	if len(consent) < minConsentBytes || len(consent) > maxConsentBytes || strings.IndexFunc(consent, unicode.IsControl) >= 0 {
		return nil, errNewsletterConsent
	}
	testingID := str(values, "testingAudienceId")
	if testingID != "" && testingID == str(values, "audienceId") {
		return nil, errNewsletterApart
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
		if err := w.newsletterPreflight(ctx, str(values, "accountId"), str(values, "audienceId"), errNewsletterAudience); err != nil {
			return nil, err
		}
	}
	// The testing list is asked on the same terms, when the call names one.
	sameTesting := prior != nil && bare(str(prior, "testingAudienceId")) == testingID
	if testingID != "" && (enabled || !sameTesting) {
		if err := w.newsletterPreflight(ctx, str(values, "accountId"), testingID, errNewsletterTesting); err != nil {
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
	if prior == nil {
		if err := w.requireNew(ctx, account, "newsletterForSite", "siteId", siteID); err != nil {
			return nil, err
		}
	}
	values["versionTime"] = w.revisionAfter(stored).Format(time.RFC3339Nano)
	if err := w.lockedWrite(ctx, hold, "configureNewsletter", newsletterID(siteID), account, values); err != nil {
		return nil, err
	}
	values["id"], values["createdAt"] = values["newsletterId"], values["versionTime"]
	return newsletterReceipt(values)
}

// newsletterPreflight asks what a binding of account needs to take sign-ups
// into audienceID: an active audience in that organization, else refused, and
// the caller's right to send there.
func (w *Worker) newsletterPreflight(ctx context.Context, account, audienceID string, refused error) error {
	audience, found, err := w.store.AudienceByID(ctx, audienceID)
	if err != nil {
		return err
	}
	if !found || !sameOrganization(account, audience.AccountID) || audience.Status == "archived" {
		return refused
	}
	return w.requireSendAuthority(ctx, account)
}

// sameNewsletter reports whether a stored binding already says what values
// say: the same site, organization, audience, testing list and store, their
// ids compared bare, sign-ups on or off alike, and the same sentence.
func sameNewsletter(row, values map[string]any) bool {
	for _, key := range []string{"siteId", "accountId", "audienceId", "testingAudienceId", "storeId"} {
		if bare(str(row, key)) != bare(str(values, key)) {
			return false
		}
	}
	return booleanOr(row, "enabled", false) == booleanOr(values, "enabled", false) && str(row, "consentText") == str(values, "consentText")
}

// newsletterReceipt is the answer to a binding's save: the binding, its
// revision (its row's createdAt), whether it takes sign-ups, and its testing
// list, empty for none.
func newsletterReceipt(row map[string]any) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignNewsletterSaved", map[string]any{
		"saved":             true,
		"newsletterId":      bare(str(row, "id")),
		"revision":          templateTime(row["createdAt"]).UTC().Format(time.RFC3339Nano),
		"enabled":           booleanOr(row, "enabled", false),
		"testingAudienceId": bare(str(row, "testingAudienceId")),
	})
}

// subscribeConstruct is the builtin that takes a sign-up.
const subscribeConstruct = "campaignSubscribe"

// The form a site's visitors post to sign up to its newsletter, as the
// storefront posts it: an address, a name if they give one, the consent box,
// and the revision of the binding the page was built from. The sites node
// stamps the site, the store in force, a new submission and whether the post
// came through the site's testing address, and runs the sign-up as nobody, in
// the site's organization.
func init() {
	shopper.RegisterForm(shopper.Form{
		App: "campaigns", Name: "subscribe", Construct: subscribeConstruct, Kind: shopper.KindBuiltin,
		Description: "Sign up to the newsletter of the site's organization, with the person's consent.",
		Fields: []shopper.Field{
			{Name: "email", Required: true, MaxLength: 320, Description: "The address to sign up."},
			{Name: "displayName", MaxLength: 120, Description: "The name to greet the person by, when they give one."},
			{Name: "consent", Required: true, MaxLength: 3, Enum: []string{"yes"}, Description: "yes: the person agrees to receive the newsletter."},
			{Name: "consentRevision", Required: true, MaxLength: 64, Description: "The revision of the binding the form was built from, as os-deploy newsletter printed it."},
		},
		AcceptsSandbox: true,
		RedirectOK:     "/newsletter/thank-you", RedirectError: "/newsletter/problem",
	})
}

// What a sign-up is told. None carries what was posted.
var (
	errSignupInput       = refusal("enter an email address and agree to receive the newsletter")
	errSignupUnavailable = refusal("newsletter signups are unavailable for this deployable")
	errSignupChanged     = refusal("the signup form changed; refresh it before subscribing")
	errSignupUndecidable = refusal("this newsletter cannot take new subscriptions right now; please try again later")
	errSignupFull        = refusal("this newsletter cannot accept more subscribers right now")
	errSignupAudience    = refusal("the audience is no longer readable")
	// errSignupUncoordinated is a node that cannot take the locks a sign-up
	// writes under: the node's fault, not the person's.
	errSignupUncoordinated = errors.New("signup coordination is unavailable")
	// errSignupStamp is a post whose sandbox stamp is not a bool. The shopper
	// surface stamps a bool, so anything else is the node's fault, and the
	// post is refused rather than taken for one on the live host.
	errSignupStamp = errors.New("the signup's sandbox stamp is not a bool")
)

// signupsBusy is what a person is told when a sign-up could not take the
// site's and the audience's locks in time, or took them and ran out of its
// time under them: nothing more was written, and posting again is safe.
const signupsBusy = refusal("Too many signups at once. Try again in a moment.")

// signupLockedPhase is the most a sign-up spends under its locks. The server
// lets a gate's session sit idle in its transaction for minutes before it
// ends it (database.DefaultGateIdleInTxTimeout), and this keeps every phase
// far inside that, so the locks are not ended under a sign-up still at work.
// Past it the phase's context ends, and every read under the locks with it;
// no write starts, and the person is told signupsBusy. A variable only so a
// test can shorten it.
var signupLockedPhase = 30 * time.Second

// newsletterSignupID is the id of one address's sign-up to one audience: an
// address signs up to an audience once, through whichever site's form.
func newsletterSignupID(audience, address string) string {
	return sha256Hex("newsletter-signup\x00" + bare(audience) + "\x00" + NormalizeEmail(address))
}

// newsletterRecipientID is the id of the person a sign-up adds to its
// audience, by the sign-up's id: a retry adds the same one.
func newsletterRecipientID(signupID string) string {
	return sha256Hex("newsletter-recipient\x00" + signupID)
}

// recipientLock is the key of a person's lock, by the person's bare id: the
// one a journey's run of the person takes.
func recipientLock(recipientID string) string { return "campaign-journey:recipient:" + recipientID }

// mailboxLock is the key of a mailbox's lock in an organization: one key for
// the address in any spelling, as its opt-out there has one row
// (organizationSuppressionID).
func mailboxLock(account, address string) string {
	return mailboxDigestLock(account, EmailDigest(address))
}

// mailboxDigestLock is mailboxLock's key from the address's digest, for a
// caller that holds the digest alone, as an email link's page does.
func mailboxDigestLock(account, digest string) string {
	return "campaign-email-mailbox:" + organizationSuppressionID(account, digest)
}

// signupAudience is the audience a post signs up to under binding: its
// testing list for a post the sites node stamped as made on the site's testing
// address, and its audience for any other. A sandbox post to a binding with no
// testing list signs up to none, and subscribeBinding refuses it. Every check
// that holds a binding read again to the audience a post decided on asks
// through it, so a testing list is never compared with the audience.
func signupAudience(binding, args map[string]any) string {
	if args["sandbox"] == true {
		return bare(str(binding, "testingAudienceId"))
	}
	return bare(str(binding, "audienceId"))
}

// subscribeBinding reads the site's binding and the site, and holds them to
// the post: sign-ups on, an audience for the post to sign up to
// (signupAudience), the site's switch on and the site not disabled, the site
// on the record of the post's owner (recordedOwner), the binding in the site's
// organization, and the store the post was stamped with the binding's and the
// site's own. Owners compare bare: the sites node names the owner as the site's
// row holds it. Then the form must have been built from the binding's revision,
// and its organization must be active; a person who calls for themself must be
// able to send in it. It answers the binding, whose audience, or testing list,
// the sign-up is for. It runs before the locks, to learn the audience, and
// again under them, where the binding must still be the one the form was built
// from.
func (w *Worker) subscribeBinding(ctx context.Context, args map[string]any, siteID string) (map[string]any, error) {
	row, err := w.newsletterRow(ctx, "newsletterForSite", "siteId", siteID)
	if err != nil {
		return nil, err
	}
	site, err := w.newsletterRow(ctx, "siteById", "siteId", siteID)
	if err != nil {
		return nil, err
	}
	store, owner := bare(str(row, "storeId")), bare(recordedOwner(ctx))
	if row == nil || site == nil || !booleanOr(row, "enabled", false) || signupAudience(row, args) == "" || !booleanOr(site, "shopperForms", false) ||
		str(site, "status") == "disabled" || owner == "" || bare(str(site, "ownerUserId")) != owner ||
		!sameOrganization(str(row, "accountId"), str(site, "accountId")) ||
		bare(argString(args, "storeId")) != store || bare(str(objectField(site, "binding"), "storeId")) != store {
		return nil, errSignupUnavailable
	}
	if !templateTime(row["createdAt"]).Equal(templateTime(args["consentRevision"])) {
		return nil, errSignupChanged
	}
	if err := w.requireWork(ctx, str(row, "accountId"), writePart); errors.Is(err, memql.ErrInvalidArgument) {
		return nil, errSignupUnavailable // the organization is not active
	} else if err != nil {
		return nil, err
	}
	return row, nil
}

// signupSettled reports whether a sign-up has nothing left to write: the
// address signed up to the audience already, or its organization may not mail
// it (SuppressionForSend). A repeated sign-up clears neither.
func (w *Worker) signupSettled(ctx context.Context, row map[string]any, signupID, address string) (bool, error) {
	existing, err := w.newsletterRow(ctx, "newsletterSignupById", "signupId", signupID)
	if err != nil || existing != nil {
		return existing != nil, err
	}
	_, suppressed, err := w.store.SuppressionForSend(ctx, str(row, "accountId"), EmailDigest(address))
	return suppressed, err
}

// unfinishedSignup reports whether the rows a mailbox holds in the audience
// are what a sign-up cut short after its person's write leaves: that person
// alone, by the sign-up's own id (newsletterRecipientID), waiting to confirm.
// Its caller has just read that the sign-up itself was never written. A
// person waiting to confirm by another id, or beside another row of the
// mailbox, is not one.
func unfinishedSignup(members []Recipient, signupID string) bool {
	return len(members) == 1 && members[0].ID == newsletterRecipientID(signupID) && members[0].SubscriptionStatus == "pending"
}

// handleSubscribe is campaignSubscribe, the sign-up a site's form posts: one
// person, by their own choice, to the audience the site's binding names, or,
// posted on the site's testing address, to its testing list instead
// (signupAudience). The sites node stamps the site, its store, the submission
// and whether the post came through the testing address; what else the post says
// about where it goes is never read.
//
// A visitor is nobody. What their post needs read and written is the app's own
// work for the site's organization (forOrganization), and stays on the record of
// the site's owner. Any other call of the builtin runs as whoever made it, who
// must own the site.
//
// Its order is the design. A sign-up writes under two locks, the site's and
// then the audience's, and everything slow happens before it takes them:
//
//  1. no lock: the form's values; the binding, which names the audience; the
//     answers that need no lock (an address that signed up already, or that
//     its organization may not mail), where a new post after a confirmation
//     ran out starts the membership again (renewExpiredSignup, under locks of
//     its own); the rows the mailbox holds, where one that opted out or waits
//     to confirm is thanked, unless all it holds is a sign-up cut short
//     (unfinishedSignup); for a new mailbox, the audience's size against its
//     ceiling; and the binding's audience and organization;
//  2. the locks, site then audience, the order every newsletter change takes
//     them in;
//  3. under them, for at most signupLockedPhase, only what must be exact when
//     the writes happen: the binding again, which must still be the one the
//     form was built from; the settled answers again; for a new mailbox, or a
//     sign-up cut short, its rows again, and for a new one the audience's
//     size, since sign-ups beside this one decided on the same rows; the
//     audience; the consent already given; and then the writes.
//
// The writes are the consent, then the person, then the sign-up, each keyed
// by the sign-up, so one asked again after a partial write finishes it and
// never writes a second, as long as the audience asks people to confirm, or
// not, as it did then. Before each one the gate is asked whether the locks
// are still held, and a write once started is waited for, past the phase's end
// and past the person leaving, so it commits while they are held
// (detachedWrite). A sign-up that cannot take the locks in time, whose locks
// were ended, or that ran out of its time under them is told signupsBusy, and
// starts no write after that.
func (w *Worker) handleSubscribe(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	if site, ok := shopper.FormSite(ctx, subscribeConstruct); ok {
		ctx = forOrganization(ctx, "signups", site.OwnerUserID, site.AccountID)
	}
	// Where the post was made decides the list it joins, so a stamp that is
	// not a bool is refused before anything is read, never taken for false.
	// A post with none was not made on the testing address.
	if stamp, stamped := args["sandbox"]; stamped {
		if _, ok := stamp.(bool); !ok {
			return nil, errSignupStamp
		}
	}
	address := NormalizeEmail(argString(args, "email"))
	name := strings.TrimSpace(argString(args, "displayName"))
	// Neither the address nor the name may hold a control character, for
	// both are kept and shown.
	if !plausibleAddress(address) || len(address) > 320 || strings.IndexFunc(address, unicode.IsControl) >= 0 ||
		len(name) > 120 || strings.IndexFunc(name, unicode.IsControl) >= 0 || argString(args, "consent") != "yes" {
		return nil, errSignupInput
	}
	if w.hold == nil {
		return nil, errSignupUncoordinated
	}
	siteID := bare(argString(args, "siteId"))
	accepted := func() ([]memorynodes.MemoryNode, error) {
		return resultNode("campaignSubscription", map[string]any{"accepted": true})
	}

	// 1. Before the locks.
	row, err := w.subscribeBinding(ctx, args, siteID)
	if err != nil {
		return nil, err
	}
	// Where places decide, a person who may write there need not see who is on the
	// list. What they were asked is asked (subscribeBinding), and the rest is the
	// app's own work, as it is for a visitor.
	if _, own := workOf(ctx); !own && !discovery.NeedsDataRight() {
		ctx = forOrganization(ctx, "signups", callerUserID(ctx), str(row, "accountId"))
	}
	audienceID := signupAudience(row, args)
	signupID := newsletterSignupID(audienceID, address)
	if settled, err := w.signupSettled(ctx, row, signupID, address); err != nil {
		return nil, err
	} else if settled {
		// Here and not under the locks below: the renewal takes them itself,
		// and under them would wait for its own keys.
		if err := w.renewExpiredSignup(ctx, row, args, signupID, address); err != nil {
			return nil, err
		}
		return accepted()
	}
	// A form never reopens a mailbox that opted out: any of its rows that did
	// refuses it. A mailbox whose rows fill the read cannot be ruled out, and
	// is refused until it can be.
	members, err := w.store.MailboxMembers(ctx, audienceID, address)
	if errors.Is(err, ErrMailboxUndecidable) {
		w.warnSignup("campaigns: a sign-up could not be checked against the audience's opt-outs, so it was not taken",
			"audience", audienceID, "error", errorClass(err))
		return nil, errSignupUndecidable
	}
	if err != nil {
		return nil, err
	}
	member, found, optedOut := mailboxVerdict(members)
	// A sign-up cut short after its person's write is not thanked here: it
	// goes on to its locks, which finish it.
	unfinished := unfinishedSignup(members, signupID)
	// Its pending half never decides (mailboxVerdict counts pending as opted out); kept as in the source.
	if !unfinished && (optedOut || found && member.SubscriptionStatus == "pending") {
		return accepted()
	}
	// Only a new member can take the audience past its ceiling.
	if !found {
		size, err := w.store.RosterSize(ctx, audienceID)
		if err != nil {
			return nil, err
		}
		if size >= w.maxAudience {
			return nil, errSignupFull
		}
	}
	// The testing list is refused in its own words, so the node's log names
	// the list the post was for.
	refused := errNewsletterAudience
	if args["sandbox"] == true {
		refused = errNewsletterTesting
	}
	if err := w.newsletterPreflight(ctx, str(row, "accountId"), audienceID, refused); err != nil {
		return nil, err
	}

	// 2. The locks, in one transaction, site then audience, taken as every
	// sign-up takes them (holdSignupLocks).
	locks, err := w.holdSignupLocks(ctx, siteID, audienceID, signupGiveUps{
		busy: "campaigns: a sign-up could not take the site's locks in time, so it was not taken",
		lost: "campaigns: a sign-up's locks were gone, or its time under them was up, before it wrote, so it was not taken",
		late: "campaigns: a sign-up ran past its time under the site's locks, so it was not taken",
	}, newsletterLock("site", siteID), newsletterLock("audience", audienceID))
	if err != nil {
		return nil, err
	}
	defer locks.release()

	// 3. Under the locks, for at most signupLockedPhase. Past it the phase's
	// context ends, every read under the locks with it, and no write starts:
	// fail answers what a read under them met, and write makes each write.
	locked, fail, write := locks.phase, locks.fail, locks.write
	if row, err = w.subscribeBinding(locked, args, siteID); err != nil {
		return nil, fail(err)
	}
	if signupAudience(row, args) != audienceID {
		return nil, errSignupChanged
	}
	if settled, err := w.signupSettled(locked, row, signupID, address); err != nil {
		return nil, fail(err)
	} else if settled {
		return accepted()
	}
	if !found || unfinished {
		// Two decisions made before the locks are made again under the
		// audience's, since sign-ups beside this one made them on the same
		// rows: what the mailbox holds, for another path may have added to it
		// or changed it since, and that the audience has room. Both before the
		// consent is written, so a refused sign-up leaves nothing.
		fresh, err := w.store.RecipientsInAudienceByDigest(locked, audienceID, EmailDigest(address))
		if errors.Is(err, ErrMailboxUndecidable) {
			// As at the first look: trying again at once meets the same rows.
			w.warnSignup("campaigns: a sign-up could not be checked against the audience's opt-outs, so it was not taken",
				"audience", audienceID, "error", errorClass(err))
			return nil, errSignupUndecidable
		}
		if err != nil {
			return nil, fail(err)
		}
		held := holdingMailbox(fresh, address)
		member, found, optedOut = mailboxVerdict(held)
		unfinished = unfinishedSignup(held, signupID)
		if optedOut && !unfinished {
			return accepted()
		}
		if !found {
			size, err := w.store.RosterSize(locked, audienceID)
			if err != nil {
				return nil, fail(err)
			}
			if size >= w.maxAudience {
				return nil, errSignupFull
			}
		}
	}
	audience, audienceFound, err := w.store.AudienceByID(locked, audienceID)
	if err != nil {
		return nil, fail(err)
	}
	if !audienceFound {
		return nil, errSignupAudience
	}
	pending := audience.Confirmation == "required"
	// A sign-up cut short is finished, by its sign-up alone, only while the
	// audience asks people to confirm, as it did when the person was written.
	// Once it no longer does, the person is thanked as anyone waiting to
	// confirm is, and nothing is written.
	if unfinished && !pending {
		return accepted()
	}
	// The member's pending half never decides (mailboxVerdict, as above); kept as in the source.
	if found && !unfinished && (pending || member.SubscriptionStatus == "pending") {
		return accepted()
	}
	// The consent lands first, by the address's digest, so no person is
	// mailable without it. A grant already written for this sign-up is read
	// and kept, so a retry never moves its date.
	account := bare(str(row, "accountId"))
	eventID := sha256Hex("newsletter-consent\x00" + signupID)
	consent, err := w.newsletterRow(locked, "newsletterConsentById", "eventId", eventID)
	if err != nil {
		return nil, fail(err)
	}
	// One instant, to the second as a consent event keeps it, for the grant
	// and the sign-up's requestedAt. The grant names no recipient: it is
	// written before the person is.
	requestedAt := w.nowUTC().Truncate(time.Second)
	if consent == nil && !pending {
		if err := write(func(ctx context.Context) error {
			return w.store.RecordConsent(ctx, ConsentGrant, ConsentRecord{
				EventID: eventID, EmailDigest: EmailDigest(address), Source: "signup", AccountID: account, OccurredAt: requestedAt,
			})
		}); err != nil {
			return nil, err
		}
	} else if consent != nil {
		requestedAt = templateTime(consent["occurredAt"])
	}
	recipientID := member.ID
	if !found {
		recipientID = newsletterRecipientID(signupID)
		status := "subscribed"
		if pending {
			status = "pending"
		}
		if err := write(func(ctx context.Context) error {
			return w.store.AddRecipient(ctx, recipientID, audienceID, address, name, "signup", account, status, nil)
		}); err != nil {
			return nil, err
		}
	}
	values := map[string]any{
		"status":          "none",
		"signupId":        signupID,
		"newsletterId":    bare(str(row, "id")),
		"siteId":          siteID,
		"storeId":         bare(str(row, "storeId")),
		"accountId":       accountRef(account),
		"audienceId":      audienceID,
		"recipientId":     bare(recipientID),
		"emailDigest":     EmailDigest(address),
		"email":           address,
		"displayName":     name,
		"submissionId":    argString(args, "submissionId"),
		"consentText":     str(row, "consentText"),
		"consentRevision": templateTime(row["createdAt"]).UTC().Format(time.RFC3339Nano),
		"requestedAt":     requestedAt.UTC().Format(time.RFC3339Nano),
	}
	if err := write(func(ctx context.Context) error {
		return w.store.write(ctx, "recordNewsletterSignup", signupID, account, values)
	}); err != nil {
		return nil, err
	}
	return accepted()
}

// signupContextEnded reports whether ctx is over, by its deadline as well as
// its end: a read can reach the deadline before the context's timer has run
// to say so, and that is still the end of the phase.
func signupContextEnded(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	deadline, ok := ctx.Deadline()
	return ok && !time.Now().Before(deadline)
}

// warnSignup logs why a sign-up was not taken, for the node's reasons: never
// with what the person posted. An error is logged by its class (errorClass),
// never by its text, which may name a row.
func (w *Worker) warnSignup(msg string, args ...any) {
	if w.logger != nil {
		w.logger.Warn(msg, args...)
	}
}

// signupGiveUps is what a sign-up's log says, in its own words, when it gives
// up: busy, its locks not taken in time; lost, its locks gone before a write;
// late, its locks held past their time.
type signupGiveUps struct{ busy, lost, late string }

// signupLocks is a sign-up's hold on its locks and its time under them, at
// most signupLockedPhase from when they were taken. A sign-up and the renewal
// of an expired one take theirs through holdSignupLocks, and give up alike:
// locks not taken in time, gone before a write, or held past their time while
// the person is still there, are signupsBusy, with why in the node's log; any
// other failure stays as it is.
type signupLocks struct {
	w              *Worker
	request, phase context.Context
	end            context.CancelFunc
	hold           gateHold
	site, audience string
	say            signupGiveUps
}

// holdSignupLocks takes keys in one transaction, for a sign-up of siteID's
// form to audienceID, and starts its time under them. A request already over
// takes none. The locks are taken on a context the request's end does not
// reach: a person who leaves while a write runs must not end the transaction
// that holds them. The caller releases them.
func (w *Worker) holdSignupLocks(ctx context.Context, siteID, audienceID string, say signupGiveUps, keys ...string) (*signupLocks, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hold, err := w.hold(context.WithoutCancel(ctx), keys...)
	if errors.Is(err, memql.ErrWriteGateBusy) {
		w.warnSignup(say.busy, "site", siteID, "audience", audienceID)
		return nil, signupsBusy
	}
	if err != nil {
		return nil, err
	}
	phase, end := context.WithTimeout(ctx, signupLockedPhase)
	return &signupLocks{w: w, request: ctx, phase: phase, end: end, hold: hold, site: siteID, audience: audienceID, say: say}, nil
}

// release ends the time under the locks, then gives them back.
func (l *signupLocks) release() {
	l.end()
	l.hold.Release()
}

// fail answers err, met under the locks: past their time, while the person is
// still there, it is signupsBusy.
func (l *signupLocks) fail(err error) error {
	if !signupContextEnded(l.request) && signupContextEnded(l.phase) {
		l.w.warnSignup(l.say.late, "site", l.site, "audience", l.audience, "limit", signupLockedPhase.String())
		return signupsBusy
	}
	return err
}

// write makes one write the locks protect: only once the gate says they are
// still held, for the server may have ended the gate's session without a word
// to its holder, and on a context neither the phase nor the person can end
// mid-write.
func (l *signupLocks) write(do func(context.Context) error) error {
	if err := l.hold.Verify(l.phase); err != nil {
		if l.request.Err() != nil {
			return l.request.Err()
		}
		l.w.warnSignup(l.say.lost, "site", l.site, "audience", l.audience, "error", errorClass(err))
		return signupsBusy
	}
	if err := detachedWrite(l.phase, do); err != nil {
		return l.fail(err)
	}
	return nil
}
