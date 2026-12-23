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

// takeStep takes one step on a page that offers it now.
func takeStep(ctx context.Context, c Call, at map[string]any, step string, values map[string]any) error {
	page, err := single(ctx, c, "builtin deployableSection", at)
	if err != nil {
		return err
	}
	open := stepsOf(page)
	if len(open) == 0 {
		return errors.New("no step is open to you here: nothing is left to do, you are not a person of the store's organization who may decide, or the instance has changes turned off")
	}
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
