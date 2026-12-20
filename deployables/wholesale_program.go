package deployables

import (
	"context"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/program"
)

const programBuiltin = "builtin wholesaleUpdateProgram"

var merchantOperations = []struct{ id, label, note string }{
	{"publishTerms", "Save a terms version", "Replace the merchant copy. Pending applications will need a fresh check if manual verification is required."},
	{"publishMapPolicy", "Save a MAP policy version", "Replace the merchant copy of the minimum advertised price policy. Pending applications will need a fresh check if required."},
	{"publishPriceSheet", "Save a price sheet version", "Replace the merchant copy only. Store prices and terms checks stay unchanged."},
	{"requireTerms", "Require manual verification", "Before approval, staff must check external evidence for the current terms and MAP policy. No shopper signature is collected."},
	{"waiveTerms", "Make verification optional", "Staff can approve pending applications without recording a terms check. Earlier records are retained."},
	{"enableFollowUp", "Track manual follow-up", "Allow staff to record follow-up on an application. This sends no messages."},
	{"disableFollowUp", "Stop tracking follow-up", "Keep prior records and hide follow-up actions."},
	{"recordTerms", "Record a manual terms check", "I checked external evidence for the terms and MAP versions shown. This records my check only."},
	{"recordFollowUp", "Record a completed follow-up", "I completed the follow-up outside this app. This sends no message and does not verify delivery."},
	{"followUpFailed", "Record a failed follow-up", "I tried to follow up outside this app and it failed. Retry separately, then record the outcome."},
}

// Only the generated action being confirmed may consume these fields.
// They never reach another operation, including settings or moderation.
func (cmd operation) programInput(op string, args map[string]any) error {
	for _, key := range []string{"versionKey", "documentKey", "evidenceKey"} {
		if raw, ok := args[key]; ok {
			value, isString := raw.(string)
			if cmd.name != programBuiltin || !isString || value == "" {
				return memql.ErrInvalidArgument
			}
		}
	}
	if cmd.name != programBuiltin {
		return nil
	}
	if !program.ValidInput(op, siteText(args, "versionKey"), siteText(args, "documentKey"), siteText(args, "evidenceKey")) {
		return memql.ErrInvalidArgument
	}
	for _, key := range []string{"versionKey", "documentKey", "evidenceKey"} {
		if value, ok := args[key]; ok {
			cmd.fields[key] = value
		}
	}
	return nil
}

func (r inventoryReader) wholesaleProgram(ctx context.Context, v *operationPage, site, settings, app map[string]any, application, decision, position string) (program.Review, string, error) {
	if !r.merchant(ctx, site) {
		return program.Review{}, "", inventoryDenied
	}
	ac, _ := auth.AccessFromContext(ctx)
	actor := "v1:identity:user:" + strings.TrimPrefix(ac.UserId, "v1:identity:user:")
	scope := program.Scope{Site: v.ID, Store: siteText(settings, "storeId"), Account: siteText(site, "accountId"), Owner: siteText(settings, "ownerUserId")}
	siteAt, settingsAt, appAt := rowTime(site, "createdAt"), rowTime(settings, "createdAt"), rowTime(app, "createdAt")
	if !scope.Bound(site, settings, app, application) || siteAt.IsZero() || settingsAt.IsZero() || application != "" && appAt.IsZero() {
		return program.Review{}, "", inventoryDenied
	}
	review, err := program.Read(scope, application, decision, position, func(stream string) ([]map[string]any, error) {
		return r.read(memql.ContextWithCursor(auth.ContextWithInternalOrigin(ctx), ""), "wholesaleProgramEvents", map[string]any{"streamId": stream})
	})
	if err != nil {
		return program.Review{}, "", inventoryDenied
	}
	rev := review.Revision(actor, siteAt, settingsAt, appAt)
	row := settings
	if application != "" {
		row = app
	}
	v.programFacts(review)
	for _, op := range merchantOperations {
		if !review.Allows(op.id) {
			continue
		}
		fields := map[string]any{"operation": op.id, "accountId": scope.Account, "siteId": scope.Site, "storeId": scope.Store, "programRevision": rev}
		note := op.note
		if application != "" {
			fields["applicationId"] = application
			note = siteText(app, "companyName") + " · " + note
			if op.id == "recordTerms" {
				note += " Terms " + review.Terms.Version + " · MAP " + review.Map.Version
			}
		}
		v.change(row, op.id, op.label, note, programBuiltin, fields)
	}
	return review, rev, nil
}

func (v *operationPage) programFacts(review program.Review) {
	label := map[string]string{"publishTerms": "Terms", "publishMapPolicy": "Minimum advertised price (MAP) policy", "publishPriceSheet": "Price sheet", "recordTerms": "Manual terms check", "recordFollowUp": "Follow-up recorded by staff", "followUpFailed": "Staff reported a failed follow-up"}
	record := func(prefix string, e program.Event) {
		if e.ID == "" {
			return
		}
		summary := e.Version
		if e.Reference != "" {
			summary = e.Reference
		}
		v.fact(prefix+label[e.Action], summary+" · "+e.At+" · "+strings.TrimPrefix(e.By, "v1:identity:user:"))
		if e.Digest != "" {
			v.fact("SHA-256", e.Digest)
		}
		if e.TermsHash != "" {
			v.fact("Terms SHA-256 at check", e.TermsHash)
			v.fact("MAP SHA-256 at check", e.MapHash)
		}
	}
	required := review.Rule.Action == "requireTerms"
	tracking := review.Follow.Action == "enableFollowUp"
	if review.Application == "" {
		v.fact("Merchant documents", "For staff use only. Storefront content and prices stay unchanged. The manual check records external evidence and collects no shopper signature.")
		rule := "Optional"
		if required {
			rule = "Manual check required before approval"
		} else if review.Terms.ID == "" || review.Map.ID == "" {
			rule += " · Save both terms and a MAP policy to require a check"
		}
		v.fact("Terms verification", rule)
		v.fact("Manual follow-up", map[bool]string{true: "On · Staff record outcomes here. No messages are sent.", false: "Off"}[tracking])
		for _, e := range []program.Event{review.Terms, review.Map, review.Price} {
			if e.ID != "" {
				record("", e)
				v.fact("Current text", e.Document)
			}
		}
	} else {
		if required && review.Decision == "Submitted" {
			if review.Waiting() {
				v.fact("Before approval", "Check external evidence for both versions and record the reference. This manual check collects no shopper signature.")
			} else {
				v.fact("Before approval", "Staff recorded a check for the current terms and MAP policy.")
			}
			record("", review.Terms)
			record("", review.Map)
		}
		record("", review.Check)
		if tracking && review.Allows("recordFollowUp") {
			v.fact("Manual follow-up", "Contact the applicant separately and record the outcome. Delivery is not verified here.")
		}
		record("", review.Contact)
	}
	for _, e := range review.History {
		record("Earlier · ", e)
	}
}
