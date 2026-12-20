package deployables

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "website",
		ID:         "deployables", Domain: "deployables", Provider: "packages",
		Resource: "app:deployables",
		Sections: true, Inspect: inspectWebsite, Name: "Deployables",
		Purpose: "Browse websites and their available sections.",
		Tasks: []discovery.Binding{

			{
				Channel: "builtin", Operation: "deployableInventory",
				Subject: "website", Intent: "list",
				Effect: "List websites visible in the current account.", Shape: "page",
				Inputs:  map[string]string{"accountId": discovery.Account, "after": discovery.Cursor, "metric": discovery.Person},
				Outputs: []string{"records", "next"},
			},
			{
				Channel: "builtin", Operation: "deployableDetails",
				Subject: "website", Intent: "read",
				Effect: "Read the selected website's placement and version.", Shape: "one", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record},
				Outputs: []string{"id", "hostname", "sections", "status", "kind", "production", "sandbox", "domains"},
				Check:   siteAvailable,
			},
			{Channel: "builtin", Operation: "deployableHealth", Subject: "website reports", Intent: "read", Effect: "Read the selected website report for an authorized period.", Shape: "one", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "metric": discovery.Person, "after": discovery.Cursor},
				Outputs: []string{"summary", "coverage", "updated"}, Variants: reportOptions},
			{Channel: "builtin", Operation: "deployableSection", Subject: "website section", Intent: "read", Effect: "Inspect the selected section and available changes.", Shape: "page", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "section": discovery.Person, "selection": discovery.Previous, "after": discovery.Cursor},
				Outputs: []string{"facts", "links", "records", "next", "revision"}, Variants: sectionOptions},
			{Channel: "builtin", Operation: "deployableChange", Subject: "website change", Intent: "apply", Effect: "Confirm the reviewed change.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "section": discovery.Fixed, "selection": discovery.Fixed, "operation": discovery.Fixed, "revision": discovery.Fixed, "field": discovery.Person, "entry": discovery.Person, "edits": discovery.Previous},
				Outputs: []string{"id", "applied"}, Affects: []string{"deployableInventory", "deployableDetails", "deployableSection"}, Variants: changeOptions},
		}})
}

type websiteFacts struct {
	sections        []string
	operator, owner bool
	page            *operationPage
}

func inspectWebsite(ctx context.Context, req discovery.Request) any {
	p, ok := req.Engine.IntegrationByName("packages").(*publisher)
	if !ok {
		return nil
	}
	if _, ok = req.Engine.DiscoverableFunction(ctx, "deployableDetails"); !ok {
		return nil
	}
	a := req.Session.Account
	full := "v1:accounts:account:" + a.AccountID
	reader := p.inventoryFor(ctx, full, req.Session.Person, a.Role == "owner" || a.Role == "organization-owner", []memql.PersonAccount{a})
	data, err := reader.one(ctx, full, req.Target.ID, "")
	if err != nil {
		return nil
	}
	sections, _ := data["sections"].([]string)
	facts := websiteFacts{sections: sections, operator: data["healthAllowed"] == true, owner: data["historyAllowed"] == true}
	if req.Target.Section != "" {
		if !slices.Contains(sections, req.Target.Section) {
			return nil
		}
		if _, ok := req.Engine.DiscoverableFunction(ctx, "deployableSection"); !ok {
			return nil
		}
		page, err := reader.section(ctx, full, map[string]any{"siteId": req.Target.ID, "section": req.Target.Section, "selection": req.Target.Selection})
		if err != nil {
			return nil
		}
		facts.page = page
	}
	return facts
}
func siteAvailable(_ context.Context, req discovery.Request) bool {
	_, ok := req.Facts.(websiteFacts)
	return ok
}

func reportOptions(_ context.Context, r discovery.Request) []discovery.Variant {
	f, ok := r.Facts.(websiteFacts)
	if !ok {
		return nil
	}
	metrics := []any{"visitors", "visits", "views", "depth", "bounce"}
	if f.operator {
		metrics = append(metrics, "requests", "errors", "missing", "latency", "bytes", "bots")
	}
	if f.owner {
		for _, m := range metrics {
			metrics = append(metrics, "history-"+m.(string))
		}
	}
	return []discovery.Variant{{Choices: map[string][]any{"metric": metrics}}}
}
func sectionOptions(_ context.Context, r discovery.Request) []discovery.Variant {
	f, ok := r.Facts.(websiteFacts)
	if !ok {
		return nil
	}
	var options []any
	for _, section := range f.sections {
		options = append(options, section)
	}
	return []discovery.Variant{{Choices: map[string][]any{"section": options}}}
}

// Ask the same read-only section planner used on confirmation. Never send
// its raw records, labels, statement, moderator callback or private operands.
func changeOptions(_ context.Context, r discovery.Request) []discovery.Variant {
	f, ok := r.Facts.(websiteFacts)
	if !ok || f.page == nil || f.page.Revision == "" {
		return nil
	}
	var keys []string
	for key := range f.page.changes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out []discovery.Variant
	for _, key := range keys {
		action := key
		if strings.HasPrefix(key, "remove.") {
			action = "removeDomain"
		}
		effect := changeEffects[action]
		if base, _, found := strings.Cut(key, "."); found && (base == "declineReview" || base == "askToFix" || base == "removeReview") {
			effect = changeEffects[base]
		}
		if effect == "" {
			continue
		}
		fixed := map[string]any{"section": r.Target.Section, "operation": key, "revision": f.page.Revision}
		omit := []string{"edits"}
		if r.Target.Selection != "" {
			fixed["selection"] = r.Target.Selection
		} else {
			omit = append(omit, "selection")
		}
		switch action {
		case "configure", "configureTest":
		case "addDomain", "bind", "bindTest":
			omit = append(omit, "field")
		default:
			omit = append(omit, "field", "entry")
		}
		out = append(out, discovery.Variant{Intent: key, Effect: effect, Fixed: fixed, Omit: omit})
	}
	return out
}

var changeEffects = map[string]string{
	"pause": "Take this website offline.", "resume": "Make this website public.", "promote": "Publish the staged version.",
	"configure": "Change a public production setting.", "configureTest": "Change a public sandbox setting.",
	"open": "Enable intake for this section.", "close": "Disable intake for this section.",
	"addDomain": "Reserve a domain for this website.", "removeDomain": "Stop serving the selected domain.",
	"bind": "Change the production store.", "bindTest": "Change the sandbox store.",
	"automation": "Toggle automatic builds.", "analyze": "Fetch and analyze the latest source.", "build": "Build and stage the selected version.", "restore": "Replace production with this version.",
	"approve": "Approve the selected application.", "reject": "Reject the selected application.", "revoke": "Revoke this approval.",
	"publishReview": "Publish the selected review.", "removeReview": "Withdraw the published review.", "declineReview": "Decline the review for this reason.", "askToFix": "Request a correction for this reason.", "escalate": "Escalate the review.",
}
