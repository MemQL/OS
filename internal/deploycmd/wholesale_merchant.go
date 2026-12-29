package deploycmd

// wholesale_merchant.go -- a merchant's own steps on a store's wholesale
// program. Each reads the page Deployables shows the merchant, takes a step only
// when that page offers it, and names the page's revision: whatever changed in
// between, the instance refuses the step. A developer or an admin of the
// instance sees the page and is offered no step.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/MemQL/OS/wholesale/program"
)

// applicationPage reads one application and names its page.
func applicationPage(ctx context.Context, c Call, applicationID string) (app, at map[string]any, err error) {
	id := strings.TrimPrefix(normalizeID(applicationType, applicationID), applicationType)
	if id == "" {
		return nil, nil, errors.New("expected an application ID")
	}
	app, err = single(ctx, c, "query applicationById", map[string]any{"applicationId": id})
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimPrefix(col(app, "id"), applicationType) != id {
		return nil, nil, errors.New("the application read back is not the one named")
	}
	return app, map[string]any{"accountId": col(app, "accountId"), "siteId": strings.TrimPrefix(col(app, "siteId"), siteType),
		"section": "applications", "selection": id}, nil
}

// takeStep takes the step that which names of those a page offers now.
func takeStep(ctx context.Context, c Call, at map[string]any, which func(open []string) string, values map[string]any) error {
	page, err := single(ctx, c, "builtin deployableSection", at)
	if err != nil {
		return err
	}
	open := stepsOf(page)
	if len(open) == 0 {
		return errors.New("no step is open to you here: nothing is left to do, you are not a person of the store's organization who may decide, or the instance has changes turned off")
	}
	step := which(open)
	if !slices.Contains(open, step) {
		return fmt.Errorf("%s is not open to you now; open are %s", step, strings.Join(open, ", "))
	}
	args := maps.Clone(at)
	args["revision"], args["operation"] = page["revision"], step
	maps.Copy(args, values)
	done, err := single(ctx, c, "builtin deployableChange", args)
	if err != nil {
		return err
	}
	if col(done, "applied") != step {
		return errors.New("the instance answered for another step")
	}
	return nil
}

// stepsOf are the steps a page offers now, by their ids.
func stepsOf(page map[string]any) []string {
	open := []string{}
	for _, record := range records(page["records"]) {
		open = append(open, col(record, "id"))
	}
	return open
}

// repeated are the facts of an application's page that its row already tells.
var repeated = []string{"Decision", "Buyer access", "Business", "Applied", "Contact", "Email (unverified)"}

// applicationReview is what an application's page says of it beyond its row: the
// decision, whether the buyer has access in the store, the steps open to the
// caller, and the record of what was decided and checked.
func applicationReview(ctx context.Context, c Call, app, at map[string]any) (map[string]any, error) {
	page, err := single(ctx, c, "builtin deployableSection", at)
	if err != nil {
		return nil, err
	}
	details := objectOf(app["details"])
	out := map[string]any{"decision": "", "access": "", "steps": stepsOf(page)}
	record := []map[string]any{}
	for _, fact := range told(page) {
		label, note := fact["what"].(string), fact["note"]
		switch _, detail := details[label]; {
		case label == "Decision" && out["decision"] == "":
			out["decision"] = note
		case label == "Buyer access" && out["access"] == "":
			out["access"] = note
		case !detail && !slices.Contains(repeated, label):
			record = append(record, fact)
		}
	}
	out["record"] = record
	return out, nil
}

// ApplicationDecisions are the decisions on an application.
var ApplicationDecisions = []string{"approve", "reject", "revoke"}

// WholesaleDecide approves or rejects an application, or takes an approval back,
// and shows the application as it stands then.
func WholesaleDecide(ctx context.Context, c Call, applicationID, decision string) (map[string]any, error) {
	if !slices.Contains(ApplicationDecisions, decision) {
		return nil, errors.New("expected a decision: " + strings.Join(ApplicationDecisions, ", "))
	}
	return applicationStep(ctx, c, applicationID, func([]string) string { return decision }, nil)
}

// applicationStep takes the step that which names of those open on an
// application, and shows the application once it is taken.
func applicationStep(ctx context.Context, c Call, applicationID string, which func(open []string) string, values map[string]any) (map[string]any, error) {
	app, at, err := applicationPage(ctx, c, applicationID)
	if err != nil {
		return nil, err
	}
	if err := takeStep(ctx, c, at, which, values); err != nil {
		return nil, err
	}
	out := map[string]any{"applicationId": col(at, "selection"), "companyName": col(app, "companyName")}
	review, err := applicationReview(ctx, c, app, at)
	if err != nil {
		return nil, fmt.Errorf("the step is recorded, but the application could not be read back: %w", err)
	}
	maps.Copy(out, review)
	return out, nil
}

// RecordedSteps are what a person records about an application, by the name the
// command takes, and whether each needs a reference to the evidence, which is
// held elsewhere. The ones about access stand for the setup of an approved
// buyer's and for the removal of a revoked one's.
var RecordedSteps = map[string]struct {
	Reference bool
	steps     []string
}{
	"terms-checked":   {true, []string{"recordTerms"}},
	"terms-signed":    {true, []string{"recordSignedTerms"}},
	"contacted":       {true, []string{"recordFollowUp"}},
	"contact-failed":  {true, []string{"followUpFailed"}},
	"access-verified": {false, []string{"grantVerified", "removalVerified"}},
	"access-failed":   {false, []string{"grantFailed", "removalFailed"}},
	"access-retry":    {false, []string{"grantRetry", "removalRetry"}},
}

// WholesaleRecord records what a person checked or did outside the instance,
// and shows the application as it stands then.
func WholesaleRecord(ctx context.Context, c Call, applicationID, what, reference string) (map[string]any, error) {
	recorded, ok := RecordedSteps[what]
	if !ok || recorded.Reference != (reference != "") {
		return nil, errors.New("expected one thing to record, with a reference when it needs one")
	}
	var values map[string]any
	if recorded.Reference {
		if !program.ValidInput(recorded.steps[0], "", "", reference) {
			return nil, errors.New("a reference is a short code of letters, digits, dots, dashes and underscores, at most 64: no address, name or link")
		}
		values = map[string]any{"evidenceKey": reference}
	}
	return applicationStep(ctx, c, applicationID, func(open []string) string {
		for _, step := range recorded.steps {
			if slices.Contains(open, step) {
				return step
			}
		}
		return recorded.steps[0]
	}, values)
}

// ProgramDocuments are the documents of a store's program, by the name the
// command takes, each with the step that saves a version of it.
var ProgramDocuments = map[string]string{"terms": "publishTerms", "map": "publishMapPolicy", "price-sheet": "publishPriceSheet"}

// programPage names the page of a site's wholesale program.
func programPage(ctx context.Context, c Call, siteID string) (map[string]any, error) {
	at, _, err := programSite(ctx, c, siteID)
	return at, err
}

// programSite is programPage, with the site it is of. Where places decide, whoever may
// decide on applications need not be shown the site, and there is one organization: the page
// is asked for in that then, without a site, and the instance refuses one it does not have.
func programSite(ctx context.Context, c Call, siteID string) (at, site map[string]any, err error) {
	id := normalizeID(siteType, siteID)
	if id == "" {
		return nil, nil, errors.New("expected a site ID")
	}
	site, err = first(ctx, c, "query siteById", map[string]any{"siteId": id})
	if err != nil {
		return nil, nil, err
	}
	if site != nil && normalizeID(siteType, col(site, "id")) != id {
		return nil, nil, errors.New("the site read back is not the one named")
	}
	return map[string]any{"accountId": orDefault(col(site, "accountId"), primaryAccount), "siteId": strings.TrimPrefix(id, siteType), "section": "wholesale"}, site, nil
}

// WholesaleDocument saves a new version of one of the program's documents, and
// answers its digest as the instance holds it then.
func WholesaleDocument(ctx context.Context, c Call, siteID, kind, version, raw string) (map[string]any, error) {
	step, ok := ProgramDocuments[kind]
	if !ok {
		return nil, errors.New("expected a document: terms, map or price-sheet")
	}
	text := program.DocumentText(raw)
	if fault := program.DocumentFault(version, text); fault != "" {
		return nil, errors.New(fault)
	}
	at, err := programPage(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	if err := takeStep(ctx, c, at, func([]string) string { return step }, map[string]any{"versionKey": version, "documentKey": text}); err != nil {
		return nil, err
	}
	page, err := single(ctx, c, "builtin deployableSection", at)
	if err != nil {
		return nil, fmt.Errorf("the document is saved, but could not be read back: %w", err)
	}
	digest := program.Digest(text)
	if !slices.ContainsFunc(records(page["facts"]), func(fact map[string]any) bool { return col(fact, "note") == digest }) {
		return nil, errors.New("the instance does not show the version just saved")
	}
	return map[string]any{"siteId": at["siteId"], "document": kind, "version": version, "bytes": len(text), "sha256": digest}, nil
}

// TermsRules and FollowUps are the rules of a store's program, by the words the
// command takes, each with the step that sets it.
var (
	TermsRules = map[string]string{"optional": "waiveTerms", "checked": "requireTerms", "signed": "requireSignedTerms"}
	FollowUps  = map[string]string{"on": "enableFollowUp", "off": "disableFollowUp"}
)

// WholesaleProgram shows a store's program as its page tells it: its documents,
// its rules and the steps open to the caller. A rule that is named is set first.
func WholesaleProgram(ctx context.Context, c Call, siteID, terms, followUp string) (map[string]any, error) {
	var set []string
	for _, named := range []struct {
		word  string
		steps map[string]string
	}{{terms, TermsRules}, {followUp, FollowUps}} {
		step := named.steps[named.word]
		if named.word != "" && step == "" {
			return nil, errors.New("expected --terms optional, checked or signed, and --follow-up on or off")
		}
		if step != "" {
			set = append(set, step)
		}
	}
	at, err := programPage(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	for _, step := range set {
		if err := takeStep(ctx, c, at, func([]string) string { return step }, nil); err != nil {
			return nil, err
		}
	}
	page, err := single(ctx, c, "builtin deployableSection", at)
	if err != nil {
		return nil, err
	}
	return map[string]any{"siteId": at["siteId"], "steps": stepsOf(page), "program": told(page)}, nil
}

// told are the facts of a page, in its order.
func told(page map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, fact := range records(page["facts"]) {
		out = append(out, map[string]any{"what": col(fact, "label"), "note": col(fact, "note")})
	}
	return out
}

// eachRecord hands on every record of a section that is read a page at a time,
// the first page's facts before them.
func eachRecord(ctx context.Context, c Call, at map[string]any, head func(page map[string]any), each func(record map[string]any) error) error {
	at = maps.Clone(at)
	for seen := map[string]bool{}; ; {
		page, err := single(ctx, c, "builtin deployableSection", at)
		if err != nil {
			return err
		}
		if len(seen) == 0 && head != nil {
			head(page)
		}
		for _, record := range records(page["records"]) {
			if err := each(record); err != nil {
				return err
			}
		}
		next := col(page, "next")
		if next == "" {
			return nil
		}
		if seen[next] {
			return errors.New("the instance answered one page twice")
		}
		seen[next], at["after"] = true, next
	}
}

// WholesaleWork lists what waits for a person of the store's organization, one
// next step for each application, the most pressing first.
func WholesaleWork(ctx context.Context, c Call, siteID string) (map[string]any, error) {
	at, err := programPage(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	at["section"] = "wholesaleWork"
	out, work := map[string]any{"siteId": at["siteId"]}, []map[string]any{}
	err = eachRecord(ctx, c, at, func(page map[string]any) { out["summary"] = told(page) }, func(record map[string]any) error {
		work = append(work, map[string]any{"applicationId": col(record, "id"), "companyName": col(record, "label"), "next": col(record, "note")})
		return nil
	})
	out["work"] = work
	return out, err
}

// WholesaleExport is a store's wholesale record as the caller may read it: the
// program with its current documents, and every application of the site with its
// decision, its record, its notice and its emails. A sealed value is never in it.
// An application that cannot be read ends it: a record that leaves one out unsaid
// is worse than none. notShown says what the caller is not shown at all.
func WholesaleExport(ctx context.Context, c Call, siteID string) (map[string]any, error) {
	out, err := WholesaleProgram(ctx, c, siteID, "", "")
	if err != nil {
		return nil, err
	}
	delete(out, "steps")
	// The instance shows a store's documents, acceptances and checks to its
	// merchant alone, and says so to anybody else: the file and the answer do too.
	for _, fact := range out["program"].([]map[string]any) {
		if fact["what"] == "Not shown" {
			out["notShown"] = fact["note"]
		}
	}
	at, err := programPage(ctx, c, siteID)
	if err != nil {
		return nil, err
	}
	at["section"] = "applications"
	applications := []map[string]any{}
	err = eachRecord(ctx, c, at, nil, func(record map[string]any) error {
		app, err := WholesaleApplication(ctx, c, col(record, "id"), "")
		if err != nil {
			return err
		}
		if why, unread := app["reviewUnread"]; unread {
			return fmt.Errorf("the record of application %s cannot be read: %v", col(record, "id"), why)
		}
		delete(app, "steps")
		applications = append(applications, app)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out["applications"] = applications
	return out, nil
}
