package deployables

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

func siteEndpoint(method string) *discovery.Endpoint {
	return &discovery.Endpoint{Method: method, Verb: "read", Resource: "app:deployables"}
}

// siteStatuses tells an assistant what each status of a website means.
const siteStatuses = "draft (not open to visitors), live (open to them), disabled (taken offline for now) or archived (retired)."

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "registration", Title: "Add a repository to this account", Operations: "deployableSource", Check: registrationAllowed},
		{ID: "domainGuidance", Title: "Review verification instructions for a domain", Operations: "customDomainDNSGuidance", Check: domainGuidanceAllowed},
		{ID: "storeSetup", Title: "Configure storefront credentials", Operations: "shopifySandboxStoreEnsure shopifyStorefrontStoreEnsure shopifySandboxTokenSet shopifyStorefrontTokenSet", Check: storeSetupAllowed},
		{ID: "storeOverrides", Title: "Manage per-store settings", Operations: "updateSiteStoreSettings", Check: storeOverridesAllowed},
		{ID: "storeSettings", Title: "Manage per-store settings", Operations: "siteStoreSettingsSet", Check: storeSettingsAllowed},
		{ID: "preview", Title: "Open the private sandbox", Operations: "sitePreviewOpen", Check: sandboxAllowed},
	},

		RecordType: "website",
		ID:         "deployables", Domain: "deployables", Provider: "packages",
		Resource: "app:deployables", Opens: opensTheApp,
		Sections: true, Inspect: inspectWebsite, Name: "Deployables",
		Purpose: "Browse websites and their available sections.",
		Tasks: []discovery.Binding{

			{
				Channel: "builtin", Operation: "deployableInventory", Endpoint: siteEndpoint("inventory"),
				Subject: "website", Intent: "list",
				Shape:   "page",
				Inputs:  map[string]string{"accountId": discovery.Account, "after": discovery.Cursor, "metric": discovery.Person},
				Outputs: []string{"records", "next", "canRegister", "onlyParts"}, Variants: listOptions,
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "records", Key: "id", Next: "next", After: "after",
					Fields: []discovery.OfferedField{
						{Name: "label", Says: "The website's name, or its address when it was given none."},
						{Name: "note", Says: "Its address, then its status: " + siteStatuses},
					}}},
			},
			{
				Channel: "builtin", Operation: "deployableDetails", Endpoint: siteEndpoint("details"),
				Subject: "website", Intent: "read",
				// Its own words, which promise no more than an assistant is shown.
				Effect: "Read one site's address, kind, status and domains.",
				Shape:  "one", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record},
				Outputs: []string{"id", "hostname", "sections", "status", "kind", "production", "sandbox", "domains", "healthAllowed", "historyAllowed", "reportPlacements", "reportUnread", "latest", "source"},
				Check:   siteAvailable,
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{ByPlace: map[string]string{
					"domains": "The account's own domains that lead to it, separated by commas; whoever sees the website is shown them, and one still being set up is left out.",
				}, Fields: []discovery.OfferedField{
					{Name: "hostname", Says: "Its main address, a host name without https://; status says whether visitors can open it."},
					{Name: "kind", Says: "spa (an app in one page), static (separate pages) or shopify_storefront (a shop whose checkout is Shopify's)."},
					{Name: "status", Says: siteStatuses},
					{Name: "domains", Says: "The account's own domains that lead to it, separated by commas; only the instance's owner is shown them, and one still being set up is left out."},
				}}},
			},
			{Channel: "builtin", Operation: "deployableHealth", Endpoint: siteEndpoint("health"), Subject: "website reports", Intent: "read", Shape: "one", RequiresRecord: true,
				Effect:  "Read request health or consented visitor statistics for one website in UTC.",
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "metric": discovery.Person, "after": discovery.Cursor, "period": discovery.Person},
				Outputs: []string{"summary", "coverage", "updated"}, Variants: reportOptions,
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{ReadAgainSeconds: 300, Fields: []discovery.OfferedField{
					{Name: "summary", Says: "For each period (windows) totals, measures over time, ranks and how many intervals had data (sampling); a null is unknown, not zero, and coverage says why."},
					{Name: "coverage", Says: "In words, what the figures count and leave out, or why there are none; unless imported, they count only what came through the account's own domains."},
					{Name: "updated", Says: "When the newest request or page view in the figures was made, in UTC, or the last day of imported ones; null when summary is null."},
				}}}},
			{Channel: "builtin", Operation: "deployableSection", Endpoint: siteEndpoint("section"), OmitRedacted: "searchKey", Subject: "website section", Intent: "read", Shape: "page", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "section": discovery.Person, "selection": discovery.Previous, "after": discovery.Cursor, "stage": discovery.Person},
				Outputs: []string{"facts", "links", "records", "next", "revision"}, Variants: sectionOptions},
			{Channel: "builtin", Operation: "deployableChange", PrivateFields: []string{"versionKey", "documentKey", "evidenceKey", "passLabelKey", "passSubjectKey", "passMinutesKey", "lifetimeKey", "passDigestKey"}, Endpoint: siteEndpoint("change"), Subject: "website change", Intent: "apply", Effect: "Confirm the reviewed change.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "section": discovery.Fixed, "selection": discovery.Fixed, "operation": discovery.Fixed, "revision": discovery.Fixed, "field": discovery.Person, "entry": discovery.Person, "edits": discovery.Previous},
				Outputs: []string{"id", "applied"}, Affects: []string{"deployableInventory", "deployableDetails", "deployableSection"}, Variants: changeOptions},
		}})
}

func registrationAllowed(ctx context.Context, req discovery.Request) bool {
	f, _ := req.Engine.Functions().Lookup("deployableSource")
	if !siteEndpoint("source").Matches("packages", f) {
		return false
	}
	p, ok := req.Engine.IntegrationByName("packages").(*publisher)
	if !ok || req.Target.ID != "" || p.sources == nil {
		return false
	}
	a := req.Session.Account
	reader := p.inventoryFor(ctx, "v1:accounts:account:"+a.AccountID, req.Session.Person, []memql.PersonAccount{a})
	return reader.canRegister()
}

type websiteFacts struct {
	merchant            bool
	sections            []string
	storefront, sandbox bool
	operator, owner     bool
	page                *operationPage
}

func inspectWebsite(ctx context.Context, req discovery.Request) any {
	p, ok := req.Engine.IntegrationByName("packages").(*publisher)
	if !ok {
		return nil
	}
	a := req.Session.Account
	full := "v1:accounts:account:" + a.AccountID
	var reader inventoryReader
	var data map[string]any
	var sections []string
	var err error
	if _, ok = req.Engine.DiscoverableFunction(ctx, "deployableDetails"); ok {
		reader = p.inventoryFor(ctx, full, req.Session.Person, []memql.PersonAccount{a})
		data, err = reader.one(ctx, full, req.Target.ID, "")
		sections, _ = data["sections"].([]string)
	} else if !discovery.NeedsDataRight() && opensTheApp(ctx, req) {
		// Whoever sees no websites is told of the parts that are theirs, and of nothing else.
		reader = p.inventoryFor(ctx, full, req.Session.Person, []memql.PersonAccount{a})
		site, unread := reader.pageSite(ctx, full, req.Target.ID)
		if discovery.NoteReadFailure(ctx, unread); unread != nil {
			return nil
		}
		repositories, err := reader.repositoriesOf(ctx, full, []map[string]any{site})
		if err != nil {
			return nil
		}
		if sections = reader.partsOf(ctx, full, site, repositories[siteText(site, "packageId")], func(section string) bool {
			return p.pageOpens(ctx, full, section, "") == nil
		}); len(sections) == 0 {
			return nil
		}
		data = map[string]any{"status": site["status"]}
	} else {
		return nil
	}
	if err != nil {
		return nil
	}
	facts := websiteFacts{sections: sections, operator: data["healthAllowed"] == true, owner: data["historyAllowed"] == true}
	facts.storefront = data["status"] != "archived" && data["kind"] == "shopify_storefront"
	facts.sandbox = reader.preview && sites.SandboxHost(siteText(data, "hostname")) != "" && (data["status"] == "draft" || data["status"] == "live") && data["sandbox"] != "Unavailable" && data["sandbox"] != "" && data["sandbox"] != nil
	if req.Target.Section != "" {
		if !slices.Contains(sections, req.Target.Section) || !discovery.NeedsDataRight() && p.pageOpens(ctx, full, req.Target.Section, "") != nil {
			return nil
		}
		if _, ok := req.Engine.DiscoverableFunction(ctx, "deployableSection"); !ok {
			return nil
		}
		reader.planning = true
		page, err := reader.section(ctx, full, map[string]any{"siteId": req.Target.ID, "section": req.Target.Section, "selection": req.Target.Selection})
		if err != nil {
			discovery.NoteReadFailure(ctx, err)
			return nil
		}
		facts.page = page
		facts.merchant = reader.merchant(ctx, full, data)
	}
	return facts
}

// listOptions has the measures of the list, which are for whoever sees websites.
func listOptions(ctx context.Context, r discovery.Request) []discovery.Variant {
	if _, sees := r.Engine.DiscoverableFunction(ctx, "deployableDetails"); !sees && !discovery.NeedsDataRight() {
		return []discovery.Variant{{Omit: []string{"metric"}}}
	}
	return discovery.Options("metric", overviewMetrics)(ctx, r)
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
	var periods []any
	for _, period := range reportPeriods {
		periods = append(periods, period)
	}
	return []discovery.Variant{{Choices: map[string][]any{"metric": metrics, "period": periods}}}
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
	// Stage belongs only to a merchant's application list. It cannot be
	// combined with a detail selection or used to search another section.
	v := discovery.Variant{Choices: map[string][]any{"section": options}, Omit: []string{"stage"}}
	if f.merchant && r.Target.Section == "applications" && r.Target.Selection == "" {
		v.Omit = []string{"selection"}
		v.Choices["section"] = []any{"applications"}
		v.Choices["stage"] = []any{"ready", "approved", "rejected", "revoked"}
	}
	return []discovery.Variant{v}
}

// Ask the same read-only section planner used on confirmation. Never send
// its raw records, labels, statement, moderator callback or private operands.
func changeOptions(ctx context.Context, r discovery.Request) []discovery.Variant {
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
		// The section decides which state transitions are possible. Also
		// check the specific operation's grant before advertising a change.
		cmd := f.page.changes[key]
		if f.page.Section != r.Target.Section || !reviewedSectionAction(f.page, r.Target.Selection, key, cmd) {
			continue
		}
		if cmd.name != "" {
			kind, op, ok := strings.Cut(cmd.name, " ")
			if !ok || (kind != "builtin" && kind != "mutation") {
				continue
			}
			fn, allowed := r.Engine.DiscoverableFunction(ctx, op)
			if cmd.name == programBuiltin {
				ep := discovery.Endpoint{Method: "updateProgram", Verb: "execute", Resource: "app:deployables/wholesale"}
				if !ep.Matches("wholesale", fn) {
					continue
				}
			}
			// The page has asked for the permission of what the instance writes for it.
			if !allowed && (ownersWrites[cmd.name] == "" || discovery.NeedsDataRight()) {
				continue
			}
		}
		action := key
		if strings.HasPrefix(key, "remove.") {
			action = "removeDomain"
		}
		if strings.HasPrefix(key, "setConnection.") {
			action = "setConnection"
		}
		effect := changeEffects[action]
		if cmd.name == programBuiltin {
			// The planner's static effect is public. Its composed record note
			// can contain an applicant name or policy version and stays private.
			for _, op := range merchantOperations {
				if op.id == key {
					effect = op.note
					break
				}
			}
		}
		if base, _, found := strings.Cut(key, "."); found && (base == "declineReview" || base == "askToFix" || base == "removeReview") {
			effect = changeEffects[base]
		}
		if effect == "" {
			continue
		}
		fixed := map[string]any{"section": r.Target.Section, "operation": key, "revision": f.page.Revision}
		var omit, required []string
		if r.Target.Selection != "" {
			fixed["selection"] = r.Target.Selection
		} else {
			omit = append(omit, "selection")
		}
		switch action {
		case "configure", "configureTest":
			// A reviewed batch and an individual public setting are mutually
			// exclusive at execution. Both use the current section revision.
			out = append(out, discovery.Variant{Intent: key + "Batch", Effect: "Apply the reviewed public setting changes together.", Fixed: fixed, Omit: append(slices.Clone(omit), "field", "entry"), Require: []string{"edits"}})
			required = []string{"field", "entry"}
		case "addDomain", "bind", "bindTest":
			required = []string{"entry"}
			omit = append(omit, "field")
		default:
			omit = append(omit, "field", "entry")
		}
		out = append(out, discovery.Variant{Intent: key, Effect: effect, Fixed: fixed, Omit: append(omit, "edits"), Require: required})
	}
	return out
}

// Only the section planner constructs commands. Its private operands and
// callbacks never become inputs. Confirmations re-plan the same revision.
func reviewedSectionAction(page *operationPage, selection, key string, cmd operation) bool {
	if cmd.name == programBuiltin {
		if cmd.fields["operation"] != key || cmd.fields["siteId"] != page.ID || siteText(cmd.fields, "programRevision") == "" {
			return false
		}
		switch key {
		case "publishTerms", "publishMapPolicy", "publishPriceSheet", "requireTerms", "requireSignedTerms", "waiveTerms", "enableFollowUp", "disableFollowUp":
			return page.Section == "wholesale" && selection == "" && cmd.fields["applicationId"] == nil
		case "recordTerms", "recordSignedTerms", "recordFollowUp", "followUpFailed", "suppressNotice", "withdrawTask",
			"prepareGrant", "prepareRemoval", "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice":
			return (page.Section == "applications" || page.Section == "wholesaleWork" || page.Section == "accessPending" || page.Section == "accessFailed") && selection != "" && cmd.fields["applicationId"] == selection
		}
		return false
	}
	// Only the provider's current, caller-scoped review can supply this
	// index. Keep the label and the underlying credential private.
	if index, set := strings.CutPrefix(key, "setConnection."); set || key == "checkConnection" {
		c, ok := cmd.fields["connection"].(pipelines.ConnectionReview)
		n, err := strconv.Atoi(index)
		return page.Section == "sourceConnection" && selection == "" && cmd.name == "" && ok && c.Current() != set &&
			(!set || err == nil && n >= 0 && n <= 50 && strconv.Itoa(n) == index)
	}
	switch key {
	case "recoverSandbox", "recoverBuild":
		return ((key == "recoverBuild" && selection != "" && page.Section == "history") ||
			(key == "recoverSandbox" && selection == "" && page.Section == "release")) &&
			cmd.name == "mutation setSiteCandidate" && siteText(cmd.fields, "candidateRef") != "" &&
			siteText(cmd.fields, "siteId") == cmd.id
	case "hideReviews":
		return page.Section == "reviewSettings" && selection == "" && cmd.name == "" && page.moderate != nil
	case "exportReviews":
		// The planner offers export and erasure only to whoever takes reviews down, and
		// where places decide to the Owner and the Managers, with the operator's opt-in.
		// Describe them nowhere else.
		return page.Section == "reviewSettings" && selection == "" && cmd.name == "" && page.moderate != nil
	case "eraseReviewer":
		return page.Section == "reviews" && selection != "" && cmd.name == "" && page.moderate != nil
	case "registerTestStore":
		return page.Section == "stores" && selection == "" && cmd.name == "builtin shopifySandboxStoreEnsure" &&
			memql.BareShortId(siteText(cmd.fields, "siteId")) == memql.BareShortId(page.ID) && siteText(cmd.fields, "candidateRef") != ""
	case "runPipeline", "rerunPipeline", "rerunFailedPipeline", "cancelPipeline":
		review, ok := cmd.fields["hosted"].(pipelines.HostedReview)
		return page.Section == "tracking" && selection == "" && cmd.name == "" && ok && review.Fence != "" && review.Status.Allows(key)
	case "notifyRead", "notifyAll", "notifyIssues", "notifyOff", "notifyEmail", "notifyStopEmail", "notifyDiscord", "notifyStopDiscord":
		review, ok := cmd.fields["notifications"].(pipelines.NotificationReview)
		return page.Section == "tracking" && selection == "" && cmd.name == "" && ok && review.Allows(key)
	case "checkSource", "archiveSource", "restoreSource":
		return page.Section == "tracking" && cmd.name == "" && cmd.fields["tracking"] != nil
	case "cancelAnalysis":
		// The planner checks who looks after the repository, who began the analysis,
		// deployment privileges and automation. Require its current manual review too.
		review, ok := cmd.fields["review"].(interface{ Current() bool })
		return page.Section == "history" && selection != "" && cmd.name == "" && ok && review.Current()
	case "discardAnalysis":
		return page.Section == "history" && selection != "" && cmd.name == "" && cmd.fields["review"] != nil
	case "grantVerified", "grantFailed", "grantRetry", "removalVerified", "removalFailed", "removalRetry":
		if page.Section != "applications" && page.Section != "wholesaleWork" && page.Section != "accessPending" && page.Section != "accessFailed" {
			return false
		}
		position, _ := cmd.fields["expectedPosition"].(string)
		index, ok := strings.CutPrefix(position, selection+"-")
		n, err := strconv.Atoi(index)
		return selection != "" && cmd.name == "builtin wholesaleRecordDecision" &&
			cmd.fields["applicationId"] == selection && cmd.fields["transition"] == key &&
			ok && err == nil && n > 0 && strconv.Itoa(n) == index
	}
	if cmd.name != "" {
		return true // Caller checks the underlying grant and exact effect.
	}
	base, _, _ := strings.Cut(key, ".")
	switch base {
	case "publishReview", "removeReview", "declineReview", "askToFix", "escalate", "resolveFollowup":
		switch page.Section {
		case "reviewWork", "reviews", "waitingReviews", "publishedReviews", "reviewFollowup", "declinedReviews", "removedReviews":
			return selection != "" && page.moderate != nil
		}
	}
	return false
}

var changeEffects = map[string]string{
	"recoverSandbox":      "Restore the sandbox from production without publishing.",
	"recoverBuild":        "Stage the selected build privately without publishing.",
	"checkConnection":     "Verify the current connection without changing the deployment.",
	"setConnection":       "Verify the selected connection before switching the package and its websites.",
	"hideReviews":         "Stop displaying published reviews for this storefront and retain their history.",
	"resolveFollowup":     "Resolve the current follow-up without changing publication status.",
	"runPipeline":         "Queue a run of the reviewed pipeline without publishing.",
	"rerunPipeline":       "Queue every step of this pipeline again.",
	"rerunFailedPipeline": "Resume from the failed step after cleanup.",
	"cancelPipeline":      "Request cancellation of this attempt and wait for cleanup.",
	"notifyRead":          "Mark the displayed pipeline notices as read.",
	"notifyAll":           "Receive all pipeline outcomes.",
	"notifyIssues":        "Receive only failures and pending cleanup.",
	"notifyOff":           "Turn off new pipeline notices and external delivery.",
	"notifyEmail":         "Enable delivery to the approved email destination.",
	"notifyStopEmail":     "Stop pipeline emails.",
	"notifyDiscord":       "Enable delivery to the approved Discord destination.",
	"notifyStopDiscord":   "Stop pipeline delivery to Discord.",
	"cancelAnalysis":      "Cancel the selected manual analysis after rechecking the branch.",
	"checkSource":         "Check the upstream revision without starting a build.",
	"archiveSource":       "Stop checks and new deployments for this package.",
	"restoreSource":       "Resume source checks with automatic builds off.",
	"discardAnalysis":     "Discard the selected stale analysis after rechecking its branch.",
	"grantVerified":       "Record that access was verified in the store.",
	"grantFailed":         "Record an unsuccessful attempt to enable access.",
	"grantRetry":          "Reopen the access check without changing the store.",
	"removalVerified":     "Record that access is absent in the store.",
	"removalFailed":       "Record an unsuccessful attempt to remove access.",
	"removalRetry":        "Reopen the removal check without changing the store.",
	"pause":               "Take this website offline.", "resume": "Make this website public.", "promote": "Publish the staged version.",
	"configure": "Change a public production setting.", "configureTest": "Change a public sandbox setting.",
	"open": "Enable intake for this section.", "close": "Disable intake for this section.",
	"archive": "Take this website off the internet and keep all of it.", "bringBack": "Bring this archived website back. It goes live only if it was live and its person may put websites live.",
	"addDomain": "Reserve a domain for this website.", "removeDomain": "Stop serving the selected domain.",
	"bind": "Change the production store.", "bindTest": "Change the sandbox store.",
	"automation": "Toggle automatic builds.", "analyze": "Fetch and analyze the latest source.", "build": "Build and stage the selected version.", "restore": "Replace production with this version.",
	"approve": "Approve the selected application.", "reject": "Reject the selected application.", "revoke": "Revoke this approval.",
	"publishReview": "Publish the selected review.", "removeReview": "Withdraw the published review.", "declineReview": "Decline the review for this reason.", "askToFix": "Request a correction for this reason.", "escalate": "Escalate the review.",

	// The planner's static wording for held wholesale work. Its composed
	// note adds the applicant and document versions and stays private.
	"prepareGrant": heldInstruction, "prepareRemoval": heldInstruction, "prepareTermsNotice": heldInstruction,
	"prepareApprovalNotice": heldInstruction, "prepareRejectionNotice": heldInstruction, "prepareRevocationNotice": heldInstruction,
	"withdrawTask":   "Cancel the held instruction. Store access and previously recorded outcomes stay unchanged.",
	"suppressNotice": "Close follow-up for this stage without contacting the applicant. This leaves general marketing preferences unchanged.",

	// A store's review policy, which only commands read. A person confirms each
	// of these signed in, and reviewedSectionAction describes none of them.
	"showReviews":      "Show this store's published reviews to everybody on its website.",
	"setApprover":      "Name the one person who may remove a review, show or hide the reviews, and export or erase the records.",
	"startInvitations": "Email each buyer of a paid order a private link to review, on your authority.",
	"stopInvitations":  "Send no more review invitations. Links that were sent keep working until they expire.",

	// Static wording only. The registration note names the sandbox domain.
	"exportReviews":     "Save the reviews of the current store, with author names, decisions, display settings and request dates, as private JSON. Keep the file secure.",
	"eraseReviewer":     "After verifying a request from its writer, permanently withdraw the review and remove its name, title, text and rating. The decision log remains. This cannot be undone.",
	"registerTestStore": "Register the sandbox store from the staged testing declaration. This creates only a store record and leaves both bindings unchanged.",
}

const heldInstruction = "Record an instruction for staff. This stays held and changes no store access or messages."

func storeOverridesAllowed(ctx context.Context, r discovery.Request) bool {
	f, ok := r.Facts.(websiteFacts)
	return ok && f.storefront && discovery.NeedsDataRight() && r.Engine.OrganizationCapable(ctx, r.Session.Account.AccountID, "execute", partPrefix+"publish") && r.Engine.OrganizationCapable(ctx, r.Session.Account.AccountID, "update", "data")
}

// storeSettingsAllowed is storeOverridesAllowed where places decide: they go by the permission for
// stores, like the rest of a website's store, and by a call of their own.
func storeSettingsAllowed(ctx context.Context, r discovery.Request) bool {
	return !discovery.NeedsDataRight() && storeSetupAllowed(ctx, r)
}
func storeSetupAllowed(ctx context.Context, r discovery.Request) bool {
	ac, ok := auth.AccessFromContext(ctx)
	f, selected := r.Facts.(websiteFacts)
	return ok && ac != nil && !ac.Synthetic && discovery.ByPlace(ac.IsClusterOwner, func() bool {
		return discovery.Permitted(ctx, r.Engine, r.Session.Account.AccountID, "deployables/store")
	}) && selected && f.storefront && slices.Contains(f.sections, "stores")
}
func domainGuidanceAllowed(_ context.Context, r discovery.Request) bool {
	f, ok := r.Facts.(websiteFacts)
	return ok && r.Target.Section == "domains" && f.page != nil && len(f.page.Facts) > 0
}

// Only says that the sandbox is there. It decides what the catalogue says and
// nothing that runs: a person's assistant is told what the person has, by
// title, to say what is theirs to do. Opening the sandbox hands out a pass to a
// browser and asks for the person's own session (sitePreview.target).
func sandboxAllowed(ctx context.Context, r discovery.Request) bool {
	f, ok := r.Facts.(websiteFacts)
	if !ok || !f.sandbox {
		return false
	}
	if _, viaAssistant, _ := discovery.Caller(ctx); viaAssistant {
		return true
	}
	_, ok = sandboxPerson(ctx)
	return ok
}
