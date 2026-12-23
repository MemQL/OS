package deploycmd

// wholesale_merchant.go -- a merchant's own steps on a store's wholesale
// program. Each reads the page Deployables shows the merchant, takes a step only
// when that page offers it, and names the page's revision: whatever changed in
// between, the instance refuses the step. An operator of the instance sees the
// page and is offered no step.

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
		return fmt.Errorf("%s is not open now; open are %s", step, strings.Join(open, ", "))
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
	for _, fact := range records(page["facts"]) {
		label, note := col(fact, "label"), col(fact, "note")
		switch _, detail := details[label]; {
		case label == "Decision" && out["decision"] == "":
			out["decision"] = note
		case label == "Buyer access" && out["access"] == "":
			out["access"] = note
		case !detail && !slices.Contains(repeated, label):
			record = append(record, map[string]any{"what": label, "note": note})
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
