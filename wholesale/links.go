package wholesale

// links.go -- the private links in the emails to applicants and buyers, and what
// their holder may do with one on the store's site: read the terms and accept
// them, or read the price sheet. The token is in the email alone. The app keeps
// its SHA-256, the shopper surface keeps it out of the call, and no answer, line or
// error holds it.
//
// Every link of an email's latest attempt opens: Azure may have taken a message
// whose answer was lost, and the one that arrives is then an earlier hand-over's.
// So do the links of an attempt before it until a newer email has gone: one that
// was asked for and cannot go leaves the applicant the link they hold.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"time"
	"unicode"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/program"
)

const (
	linkConcept = "v1:wholesale:applicantLink"
	// termsLinkLife is how long an applicant has to accept.
	termsLinkLife = 30 * 24 * time.Hour

	// What a link is refused for, by the codes the store's pages have words for.
	RefusalLinkInvalid  = "link_invalid"          // it is no link, or a newer email has replaced it
	RefusalLinkUsed     = "link_used"             // the terms were accepted
	RefusalLinkClosed   = "link_closed"           // the application was decided on, or the buyer has no access
	RefusalLinkExpired  = "link_expired"          // it was not used in time
	RefusalNoDocuments  = "documents_unavailable" // the store has none to show now
	RefusalTermsChanged = "terms_changed"         // what was accepted is not what stands now
)

var linkPages = map[string]string{mailTerms: "/wholesale/terms?t=", mailApproved: "/wholesale/price-sheet?t="}

func init() {
	token := shopper.Field{Name: "requestToken", Required: true, MaxLength: 200, Description: "The t of the link in the email."}
	refusals := []string{RefusalLinkInvalid, RefusalLinkUsed, RefusalLinkClosed, RefusalLinkExpired, RefusalNoDocuments}
	shopper.RegisterRead(shopper.Read{App: Domain, Name: "terms", Construct: "wholesaleReadTerms", Kind: shopper.KindBuiltin,
		Private: true, ContextOnly: true, Fields: []shopper.Field{token}, Refusals: refusals,
		Description: "The terms and the MAP policy, for the holder of an applicant's link."})
	shopper.RegisterRead(shopper.Read{App: Domain, Name: "priceSheet", Construct: "wholesaleReadPriceSheet", Kind: shopper.KindBuiltin,
		Private: true, ContextOnly: true, Fields: []shopper.Field{token}, Refusals: []string{RefusalLinkInvalid, RefusalLinkClosed, RefusalNoDocuments},
		Description: "The price sheet, for the holder of an approved buyer's link."})
	shopper.RegisterForm(shopper.Form{App: Domain, Name: "acceptance", Construct: "wholesaleAcceptTerms", Kind: shopper.KindBuiltin,
		ContextOnly: true, Evidence: true, Refusals: append(refusals, RefusalTermsChanged),
		RedirectOK: "/wholesale/accepted", RedirectError: "/wholesale/link-problem",
		Fields: []shopper.Field{token,
			{Name: "acceptTerms", Required: true, Enum: []string{"on"}, Description: "The box of the terms."},
			{Name: "acceptMap", Required: true, Enum: []string{"on"}, Description: "The box of the MAP policy."},
			{Name: "signedName", Required: true, MaxLength: 120, Description: "The name the applicant signs with."},
			{Name: "termsSha256", Required: true, Format: shopper.FormatSHA256, MaxLength: 64, Description: "The digest of the terms that were shown."},
			{Name: "mapSha256", Required: true, Format: shopper.FormatSHA256, MaxLength: 64, Description: "The digest of the MAP policy that was shown."},
			{Name: "statementSha256", Required: true, Format: shopper.FormatSHA256, MaxLength: 64, Description: "The digest of the statement that was shown."},
		},
		Description: "An applicant's acceptance of the terms and the MAP policy."})
}

// newLink makes the private link of one hand-over of an email and keeps its
// digest, before the email goes: a link that arrives always opens.
func (p *Provider) newLink(ctx context.Context, m applicantMail, host string) (url string, expires time.Time, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", expires, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	digest, now := program.Digest(token), p.clock()
	row := map[string]any{"linkId": digest, "ownerUserId": m.owner, "accountId": m.account, "siteId": m.site, "storeId": m.store,
		"applicationId": m.application, "kind": m.kind, "attempt": m.attempt, "issuedAt": stamp(now)}
	if m.kind == mailTerms {
		expires = now.Add(termsLinkLife)
		row["expiresAt"] = stamp(expires)
	}
	if err := p.write(memql.ContextWithRowVersionFence(ctx, linkConcept, digest, time.Time{}), "createApplicantLink", linkConcept, digest, row); err != nil {
		return "", expires, err
	}
	return "https://" + host + linkPages[m.kind] + token, expires, nil
}

// opened is what a link opens: its application, as the program has it now.
type opened struct {
	*programReview
	company         string
	issued, expires time.Time
	input           map[string]any
}

// open judges the link a visitor holds, for the construct the shopper surface
// runs. A call that is not the surface's carries no private input and is denied.
func (p *Provider) open(ctx context.Context, construct, kind string, siteID, storeID any) (*opened, error) {
	site, input, ok := shopper.PrivateInput(ctx, construct)
	if !ok || !site.Enabled || site.Sandbox || site.ID != siteID || site.StoreID != storeID {
		return nil, denied
	}
	invalid := shopper.NewRefusal(RefusalLinkInvalid, "the link is not one that opens")
	token, _ := input["requestToken"].(string)
	if raw, err := base64.RawURLEncoding.Strict().DecodeString(token); err != nil || len(raw) != 32 {
		return nil, invalid
	}
	ctx, err := memql.ContextAsInstance(memql.ContextWithFreshRead(ctx), applicantsActor)
	if err != nil {
		return nil, err
	}
	// A visitor's request is a client's: this one read is the server's own.
	link, err := p.one(auth.ContextWithInternalOrigin(ctx), "applicantLinkById", map[string]any{"linkId": program.Digest(token)})
	if err != nil {
		return nil, err
	}
	id := trimmed(link["applicationId"])
	if link == nil || id == "" || trimmed(link["kind"]) != kind || trimmed(link["siteId"]) != bareID(site.ID) || trimmed(link["storeId"]) != bareID(site.StoreID) {
		return nil, invalid
	}
	// Before the email's first row there is one attempt.
	mails, err := p.allRows(ctx, "applicantEmailsByIds", map[string]any{"emailIds": []string{applicantEmailConcept + ":" + mailID(id, kind)}})
	if err != nil {
		return nil, err
	}
	latest, oldest := 1, 0
	if len(mails) > 0 {
		latest, oldest = whole(mails[0]["attempt"]), whole(mails[0]["linkAttempt"])
	}
	if at := whole(link["attempt"]); at < oldest || at > latest {
		return nil, invalid
	}
	app, err := p.one(ctx, "applicationById", map[string]any{"applicationId": id})
	if err != nil {
		return nil, err
	}
	if app == nil {
		return nil, invalid
	}
	v, err := p.reviewOf(ctx, trimmed(app["accountId"]), trimmed(link["siteId"]), trimmed(link["storeId"]), app)
	if err != nil {
		return nil, err
	}
	return &opened{v, trimmed(app["companyName"]), rowTime(link["issuedAt"]), rowTime(link["expiresAt"]), input}, nil
}

// openTerms is open for the terms, with the statement that goes with them. A link
// that was used says so whatever came after.
func (p *Provider) openTerms(ctx context.Context, construct string, siteID, storeID any) (*opened, string, error) {
	o, err := p.open(ctx, construct, mailTerms, siteID, storeID)
	if err != nil {
		return nil, "", err
	}
	switch {
	case o.Checked() || o.Decision != "Submitted" && o.Check.Action == "acceptTerms":
		return nil, "", shopper.NewRefusal(RefusalLinkUsed, "the terms are accepted")
	case o.Decision != "Submitted":
		return nil, "", shopper.NewRefusal(RefusalLinkClosed, "the application was decided on")
	case !p.clock().Before(o.expires):
		return nil, "", shopper.NewRefusal(RefusalLinkExpired, "the link was not used in time")
	case o.Terms.ID == "" || o.Map.ID == "":
		return nil, "", shopper.NewRefusal(RefusalNoDocuments, "the store has no terms to show")
	}
	row, err := p.one(o.ctx, "wholesaleEmailsById", map[string]any{"emailsId": o.Store})
	if err != nil {
		return nil, "", err
	}
	return o, storeEmailsOf(row).statement, nil
}

func (p *Provider) readTerms(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	o, statement, err := p.openTerms(ctx, "wholesaleReadTerms", args["siteId"], args["storeId"])
	if err != nil {
		return nil, err
	}
	document := func(kind string, e program.Event) map[string]any {
		return map[string]any{"kind": kind, "label": e.Version, "body": e.Document, "sha256": e.Digest}
	}
	return receipt("wholesale:terms", map[string]any{
		"companyName": o.company, "documents": []any{document("terms", o.Terms), document("map", o.Map)},
		"statement": statement, "statementSha256": program.Digest(statement), "expiresAt": o.expires.UTC().Format(time.RFC3339),
	})
}

// acceptTerms records one acceptance. Whoever posts at the same moment as another,
// or as a decision or a new document, is judged once more by what stands then.
func (p *Provider) acceptTerms(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	err := p.accept(ctx, args)
	// Every entry is written once, so the other one may be refused as that.
	if err != nil && lostTheRow(err) {
		err = p.accept(ctx, args)
	}
	if err != nil {
		return nil, err
	}
	return receipt("wholesale:terms:accepted", map[string]any{"ok": true})
}

func (p *Provider) accept(ctx context.Context, args map[string]any) error {
	o, statement, err := p.openTerms(ctx, "wholesaleAcceptTerms", args["siteId"], args["storeId"])
	if err != nil {
		return err
	}
	for field, stands := range map[string]string{"termsSha256": o.Terms.Digest, "mapSha256": o.Map.Digest, "statementSha256": program.Digest(statement)} {
		if !strings.EqualFold(trimmed(o.input[field]), stands) {
			return shopper.NewRefusal(RefusalTermsChanged, "the terms are not the ones that were shown")
		}
	}
	seen, _ := shopper.EvidenceFrom(ctx)
	row, err := o.Accept(program.Assent{SignedName: oneLine(o.input["signedName"]), Statement: statement, LinkIssued: stamp(o.issued),
		Address: seen.ClientAddress, Agent: oneLine(seen.UserAgent)}, p.clock())
	if err != nil {
		return err
	}
	return p.write(o.ctx, "appendWholesaleProgramEvent", program.Concept, trimmed(row["eventId"]), row)
}

// oneLine is a value on one line, with nothing in it that does not show.
func oneLine(v any) string {
	text, _ := v.(string)
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || unicode.IsSpace(r) || unicode.In(r, unicode.C, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, text)), " ")
}

func (p *Provider) readPriceSheet(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	o, err := p.open(ctx, "wholesaleReadPriceSheet", mailApproved, args["siteId"], args["storeId"])
	if err != nil {
		return nil, err
	}
	// Approved, and verified in the store: nothing of its access is left to check.
	if o.Decision != "Approved" || o.Access.Queue != "" {
		return nil, shopper.NewRefusal(RefusalLinkClosed, "the buyer has no access now")
	}
	if o.Price.ID == "" {
		return nil, shopper.NewRefusal(RefusalNoDocuments, "the store has no price sheet to show")
	}
	return receipt("wholesale:priceSheet", map[string]any{"companyName": o.company, "document": map[string]any{
		"label": o.Price.Version, "body": o.Price.Document, "sha256": o.Price.Digest, "publishedAt": o.Price.At}})
}
