package deployables

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

// Only the display projection crosses the wire. The statement and all its
// operands come from fresh authorized rows, including on confirmation.
type operationPage struct {
	account  string // that the page's website is in
	access   func(context.Context, string, map[string]any) error
	Stage    string            `json:"stage,omitempty"`
	Related  *inventoryRecord  `json:"related,omitempty"`
	Subject  string            `json:"subject,omitempty"`
	Watch    bool              `json:"watch,omitempty"`
	Next     string            `json:"next,omitempty"`
	ID       string            `json:"id"`
	Section  string            `json:"section"`
	Host     string            `json:"hostname"`
	Revision string            `json:"revision"`
	Facts    []inventoryRecord `json:"facts"`
	Records  []inventoryRecord `json:"records"`
	Links    []inventoryRecord `json:"links"`
	Choices  []inventoryRecord `json:"choices,omitempty"`
	changes  map[string]operation
	download func(context.Context) (string, error)
	moderate func(context.Context, string) error
}
type operation struct {
	name, concept, id string
	at                time.Time
	fields            map[string]any
}

func (v *operationPage) fact(label, value string) {
	if value != "" {
		v.Facts = append(v.Facts, inventoryRecord{fmt.Sprint(len(v.Facts)), label, value})
	}
}
func (v *operationPage) change(row map[string]any, id, label, note, name string, fields map[string]any) {
	at := rowTime(row, "createdAt")
	if at.IsZero() || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return
	}
	full := siteText(row, "id")
	concept, _, ok := strings.Cut(full, ":")
	if !ok || concept != "v1" {
		return
	}
	v.changes[id] = operation{name, full[:strings.LastIndex(full, ":")], full, at, fields}
	v.Records = append(v.Records, inventoryRecord{id, label, note})
}

var publicSetting = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]{0,63}$")
var publicValue = regexp.MustCompile("^[a-zA-Z0-9:/_.-]{1,128}$")

func (v *operationPage) apply(ctx context.Context, args map[string]any, p *publisher) (map[string]any, error) {
	op := siteText(args, "operation")
	cmd, ok := v.changes[op]
	if !ok || v.Revision == "" || v.Revision != siteText(args, "revision") {
		return nil, inventoryDenied
	}
	if err := cmd.programInput(op, args); err != nil {
		return nil, err
	}
	if v.access != nil {
		for _, key := range []string{"field", "entry", "edits"} {
			if _, ok := args[key]; ok {
				return nil, memql.ErrInvalidArgument
			}
		}
		if err := v.access(ctx, op, args); err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op}, nil
	}
	for _, key := range accessKeys {
		if _, ok := args[key]; ok {
			return nil, memql.ErrInvalidArgument
		}
	}
	field, entry := siteText(args, "field"), siteText(args, "entry")
	edits := siteText(args, "edits")
	if edits != "" && (field != "" || entry != "" || (op != "configure" && op != "configureTest")) {
		return nil, memql.ErrInvalidArgument
	}
	switch op {
	case "configure", "configureTest":
		if edits != "" {
			settings, _ := cmd.fields["settings"].(map[string]any)
			next, err := applySettingEdits(settings, edits)
			if err != nil {
				return nil, err
			}
			cmd.fields["settings"] = next
			break
		}
		if !publicSetting.MatchString(field) || strings.HasSuffix(field, "Ref") || !publicValue.MatchString(entry) {
			return nil, memql.ErrInvalidArgument
		}
		settings, _ := cmd.fields["settings"].(map[string]any)
		next := maps.Clone(settings)
		if next == nil {
			next = map[string]any{}
		}
		next[field] = entry
		cmd.fields["settings"] = next
	case "addDomain":
		host, err := memql.CanonicalHostname(entry)
		if field != "" || err != nil || host != entry || validateCustomHost(host, siteDomain()) != nil {
			return nil, memql.ErrInvalidArgument
		}
		cmd.fields["hostname"] = host
	case "bind", "bindTest":
		if field != "" || !inventoryID.MatchString(entry) || !slices.ContainsFunc(v.Choices, func(o inventoryRecord) bool { return o.ID == entry }) {
			return nil, memql.ErrInvalidArgument
		}
		cmd.fields["storeId"] = entry
	case "setApprover":
		if field != "" || !inventoryID.MatchString(entry) {
			return nil, memql.ErrInvalidArgument
		}
		cmd.fields["person"] = entry
	case "startInvitations":
		in, ok := parseInvite(entry)
		if field != "" || !ok {
			return nil, memql.ErrInvalidArgument
		}
		cmd.fields["invite"] = in
	default:
		if field != "" || entry != "" {
			return nil, memql.ErrInvalidArgument
		}
	}
	if op == "discardAnalysis" || op == "cancelAnalysis" {
		review, ok := cmd.fields["review"].(pipelines.AnalysisReview)
		if !ok || p == nil || p.sources == nil {
			return nil, inventoryDenied
		}
		checked := memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
		if err := p.sources.DiscardAnalysis(checked, review); err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op}, nil
	}
	if op == "exportReviews" && v.download != nil {
		data, err := v.download(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op, "document": data}, nil
	}
	if v.moderate != nil {
		if err := v.moderate(ctx, op); err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op}, nil
	}
	if _, ok := cmd.fields["connection"].(pipelines.ConnectionReview); ok {
		if err := applyConnection(ctx, p, cmd); err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op}, nil
	}
	if (op == "recoverBuild" || op == "recoverSandbox") && !cmd.recoverable(ctx, p) {
		return nil, inventoryDenied
	}
	if v.Section == "tracking" && cmd.name == "" || v.Section == "placements" && op == "checkSource" {
		if err := applyTracking(ctx, p, cmd, op); err != nil {
			return nil, err
		}
		return map[string]any{"id": v.ID, "applied": op}, nil
	}
	q, err := parser.RenderCall(cmd.name, cmd.fields)
	if err != nil {
		return nil, err
	}
	// The deployment pipeline locks the package, claims a parked run once
	// and renews its source fence after each of its own package writes.
	if cmd.name == "builtin packageDeploy" && v.Section == "placements" {
		ctx = pipelines.ContextWithPlacementReview(ctx, cmd.id, cmd.at)
	} else if cmd.name != "builtin packageDeploy" && cmd.name != "builtin customDomainAdd" {
		ctx = memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
	}
	writer, err := v.writer(ctx, p, cmd.name)
	if err != nil {
		return nil, err
	}
	result, err := p.engine.Execute(writer, q)
	if err != nil {
		return nil, err
	}
	if cmd.name == "builtin shopifySandboxStoreEnsure" {
		if result == nil || !registeredSandboxStore(cmd.fields, memql.MaterializeRows(result.OutputPayload())) {
			return nil, inventoryDenied
		}
	}
	if cmd.name == "builtin siteRestore" && result != nil {
		if rows := memql.MaterializeRows(result.OutputPayload()); len(rows) == 1 && siteText(rows[0], "message") != "" {
			return map[string]any{"id": v.ID, "applied": op, "message": rows[0]["message"]}, nil
		}
	}
	if cmd.name == "builtin packageDeploy" {
		if result == nil {
			return nil, memql.ErrInvalidArgument
		}
		rows := memql.MaterializeRows(result.OutputPayload())
		expected := "succeeded"
		if op == "analyze" {
			expected = "awaiting_confirm"
		}
		if len(rows) != 1 || siteText(rows[0], "status") != expected {
			return nil, memql.ErrInvalidArgument
		}
	}
	return map[string]any{"id": v.ID, "applied": op}, nil
}

func (r inventoryReader) section(ctx context.Context, account string, args map[string]any) (*operationPage, error) {
	id, section, selection := siteText(args, "siteId"), siteText(args, "section"), siteText(args, "selection")
	search, err := reviewSearch(section, selection, args["searchKey"])
	if err != nil {
		return nil, err
	}
	s, err := r.pageSite(ctx, account, id)
	if err != nil {
		return nil, err
	}
	full, host := siteText(s, "id"), siteText(s, "hostname")
	v := &operationPage{account: account, ID: id, Host: host, Section: section, Records: []inventoryRecord{}, Facts: []inventoryRecord{}, Links: []inventoryRecord{}, changes: map[string]operation{}}
	if stage, present := args["stage"]; present {
		v.Stage, _ = stage.(string)
		if section != "applications" || selection != "" || !r.merchant(ctx, account, s) || decisionStages[v.Stage] == "" {
			return nil, inventoryDenied
		}
	}
	can := func(part string) bool { return r.can != nil && r.can(partPrefix+part) }
	version := func(ref string) string {
		if prefix, ok := sites.BundlePrefix(full, ref); ok {
			return path.Base(prefix)
		}
		return ""
	}
	current, staged := version(siteText(s, "bundleRef")), version(siteText(s, "candidateRef"))
	status := siteText(s, "status")
	revision := []string{full, section, selection, rowTime(s, "createdAt").UTC().Format(time.RFC3339Nano)}
	queue := section == "history" || section == "applications" || section == "wholesaleWork" || section == "reviewWork" || section == "accessPending" || section == "accessFailed" || section == "reviews" || section == "reviewLog" || section == "publishedReviews" || section == "waitingReviews" || section == "declinedReviews" || section == "removedReviews" || section == "reviewFollowup"
	if after := siteText(args, "after"); after != "" && (!queue || selection != "") {
		return nil, inventoryDenied
	}
	if selection != "" && !queue && section != "siteAccess" {
		return nil, inventoryDenied
	}
	switch section {
	case "siteAccess":
		scope, err := r.accessPage(ctx, v, s, selection)
		if err != nil {
			return nil, err
		}
		revision = append(revision, scope...)
	case "release":
		v.fact("Status", status)
		v.fact("Production", current)
		v.fact("Sandbox", staged)
		if current != "" && staged != "" {
			v.fact("Comparison", map[bool]string{true: "Same version in production and sandbox", false: "Different versions in production and sandbox"}[current == staged])
		} else if staged == "" && r.preview && can("preview") {
			v.fact("Sandbox", "No staged version. A new candidate is needed for private preview.")
		}
		if validateGeneratedHost(host, siteDomain()) == nil {
			if current != "" && status == "live" {
				v.Links = append(v.Links, inventoryRecord{"public", "Visit website", host})
			}
			if staged != "" && r.preview && can("preview") && status != "archived" {
				v.Links = append(v.Links, inventoryRecord{"sandbox", "Open private sandbox", sites.SandboxHost(host)})
				v.fact("Preview access", fmt.Sprintf("Admission lasts up to %d minutes. Sign out of this session to end access sooner. Reopen the sandbox if its version or testing store changes.", int(sandboxLifetime/time.Minute)))
				if can("store") && s["kind"] == "shopify_storefront" {
					live, _ := s["binding"].(map[string]any)
					test, _ := s["previewBinding"].(map[string]any)
					if siteText(test, "storeId") == "" {
						v.fact("Before preview", "No sandbox store is connected. Check Store connections before testing checkout.")
					} else if sameSiteID(siteText(test, "storeId"), siteText(live, "storeId")) {
						v.fact("Before preview", "The sandbox and production share the same store. Verify that it is a development store before testing checkout.")
					}
				}
			}
		}
		if can("publish") && status != "archived" {
			if status == "live" {
				v.change(s, "pause", "Take offline", "Visitors will lose access to this website.", "mutation updateSiteStatus", map[string]any{"siteId": full, "status": "disabled"})
			} else if current != "" && (status == "disabled" || status == "draft") {
				v.change(s, "resume", "Go live", "Serve version "+current+" to visitors.", "mutation updateSiteStatus", map[string]any{"siteId": full, "status": "live"})
			}
		}
		// Where places don't decide the calls are there, and the page is as it was.
		if can("retire") && !discovery.NeedsDataRight() {
			if status != "archived" {
				v.change(s, "archive", "Archive website", "Visitors will no longer find this website. Its versions, settings, stores and domains are kept, and it can be brought back.", "builtin siteArchive", map[string]any{"siteId": full})
			} else {
				was, err := r.read(auth.ContextWithInternalOrigin(ctx), "siteArchivedFrom", map[string]any{"siteId": full})
				if err != nil || len(was) != 1 {
					return nil, inventoryDenied
				}
				note := "Bring this website back as it was before it was archived."
				switch siteText(was[0], "archivedFrom") {
				case "live":
					if !can("publish") {
						note = "Bring this website back. It was live, and it comes back off. " + whoTurnsItOn
					}
				case "": // archived before that was kept
					note = "Bring this website back. It comes back off, since nobody knows whether it was live."
				}
				v.change(s, "bringBack", "Bring website back", note, "builtin siteRestore", map[string]any{"siteId": full})
			}
		}
		revision = append(revision, r.recoverCandidate(ctx, v, s, nil, nil, siteText(s, "bundleRef"))...)
		revision = append(revision, r.promotionReview(ctx, v, s, current, staged)...)
	case "settings":
		if !can("preview") && !can("publish") {
			return nil, inventoryDenied
		}
		for _, item := range []struct{ part, key, label string }{{"publish", "settings", "Production keys"}, {"preview", "sandboxSettings", "Sandbox keys"}} {
			if !can(item.part) {
				continue
			}
			m, ok := s[item.key].(map[string]any)
			if !ok && s[item.key] != nil {
				return nil, inventoryDenied
			}
			if status != "archived" {
				action, name := "configure", "mutation updateSiteSettings"
				if item.part == "preview" {
					action, name = "configureTest", "mutation updateSiteSandboxSettings"
				}
				v.change(s, action, "Edit "+strings.ToLower(strings.TrimSuffix(item.label, " keys"))+" settings", "Review up to eight public changes together. Never enter a secret.", name, map[string]any{"siteId": full, "settings": m})
			}
			keys := []string{}
			for k := range m {
				if inventoryID.MatchString(k) {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			v.fact(item.label, strings.Join(keys, ", "))
		}
		if can("publish") && can("preview") {
			v.compareSettings(s)
		}
		if can("publish") {
			open := s["shopperForms"] == true
			v.fact("Shopper forms and reads", map[bool]string{true: "On", false: "Off"}[open])
			if status != "archived" {
				v.change(s, map[bool]string{true: "close", false: "open"}[open], map[bool]string{true: "Disable forms and reads", false: "Enable forms and reads"}[open], "Affects all registered shopper endpoints on the website and its sandbox.", "mutation updateSiteShopperForms", map[string]any{"siteId": full, "shopperForms": !open})
			}
		}
	case "reviews", "reviewWork", "reviewLog", "waitingReviews", "publishedReviews", "declinedReviews", "removedReviews", "reviewFollowup", "reviewSettings", "reviewPolicy":
		rev, err := r.productReviews(ctx, v, account, s, selection, siteText(args, "after"), search)
		discovery.NoteReadFailure(ctx, err)
		if err != nil {
			return nil, err
		}
		revision = append(revision, rev...)
	case "applications", "wholesaleWork", "accessPending", "accessFailed":
		if !r.wholesale {
			return nil, inventoryDenied
		}
		rev, err := r.applicationReview(ctx, v, account, s, selection, siteText(args, "after"))
		if err != nil {
			return nil, err
		}
		revision = append(revision, rev...)
	case "wholesale":
		if !r.wholesale {
			return nil, inventoryDenied
		}
		binding, _ := s["binding"].(map[string]any)
		store := memql.BareShortId(siteText(binding, "storeId"))
		if store == "" {
			return nil, inventoryDenied
		}
		settings, err := r.read(ctx, "wholesaleSettingsById", map[string]any{"settingsId": store})
		if err != nil {
			return nil, err
		}
		if len(settings) == 0 {
			v.fact("Applications", "No visible program")
			break
		}
		program := settings[0]
		belongs := func(row map[string]any) bool {
			return siteText(row, "siteId") == id && siteText(row, "storeId") == store && siteText(row, "accountId") == account
		}
		if len(settings) != 1 || !belongs(program) {
			return nil, inventoryDenied
		}
		open := program["applicationsOpen"] == true
		revision = append(revision, store, rowTime(program, "createdAt").UTC().Format(time.RFC3339Nano))
		v.fact("Applications", map[bool]string{true: "Open", false: "Closed"}[open])
		v.fact("Site forms", map[bool]string{true: "On", false: "Off"}[s["shopperForms"] == true])
		apps, err := r.read(ctx, "applicationsForStore", map[string]any{"storeId": store})
		if err != nil {
			return nil, err
		}
		count := 0
		for _, app := range apps {
			if belongs(app) {
				count++
			}
		}
		v.fact("From this website in the latest 51 visible submissions", fmt.Sprint(count))
		if r.merchant(ctx, account, s) {
			_, rev, err := r.wholesaleProgram(ctx, v, s, program, nil, "", "", "")
			if err != nil {
				return nil, err
			}
			revision = append(revision, rev)
		}
		caller, ok := auth.AccessFromContext(ctx)
		if ok && caller != nil && discovery.ByPlace(func() bool { return auth.IsClusterOperator(caller.Role) }, func() bool { return true }) && r.can != nil && r.can("app:wholesale/manage") && status != "archived" {
			v.change(program, map[bool]string{true: "close", false: "open"}[open], map[bool]string{true: "Close wholesale intake", false: "Open wholesale intake"}[open], "Changes intake for the bound production store. Existing submissions and declared fields are preserved.", "builtin wholesaleSetSettings", map[string]any{"storeId": store, "siteId": id, "applicationsOpen": !open})
		}
	case "stores":
		if !can("store") {
			return nil, inventoryDenied
		}
		stores, err := asInstanceByPlace(ctx, "store")
		if err != nil {
			return nil, err
		}
		if os.Getenv("MEMQL_GENERATED_CHANGES") == "on" && status != "archived" && siteText(s, "kind") == "shopify_storefront" {
			// Store filters accept the short account key. Recheck the full
			// account on every returned row before offering it.
			key, err := memql.BareAccountID(account)
			if err != nil {
				return nil, inventoryDenied
			}
			rows, err := r.read(stores, "storeChoices", map[string]any{"accountId": key})
			if err != nil {
				return nil, err
			}
			if len(rows) > 100 {
				v.fact("Store changes", "More than 100 destinations. Changes are unavailable.")
			} else {
				ids, domains := map[string]bool{}, map[string]bool{}
				for _, store := range rows {
					id, ok := strings.CutPrefix(siteText(store, "id"), "v1:deployables:store:")
					owner, err := memql.BareAccountID(siteText(store, "accountId"))
					domain := strings.ToLower(siteText(store, "domain"))
					if !ok || !inventoryID.MatchString(id) || ids[id] || err != nil || "v1:accounts:account:"+owner != account || domain == "" {
						return nil, inventoryDenied
					}
					ids[id], domains[domain] = true, true
					revision = append(revision, id, rowTime(store, "createdAt").UTC().Format(time.RFC3339Nano))
					v.Choices = append(v.Choices, inventoryRecord{id, storeLabel(owner, id, store), ""})
				}
				if len(domains) != len(rows) {
					v.Choices = nil
					v.fact("Store changes", "Multiple stores share the same domain. Resolve the duplicate before changing stores.")
				} else {
					revision = append(revision, r.reviewTestStore(ctx, v, s, ids, domains)...)
				}
				raw, _ := json.Marshal(v.Choices)
				revision = append(revision, string(raw))
			}
		}
		for _, item := range []struct{ key, label string }{{"binding", "Production"}, {"previewBinding", "Sandbox"}} {
			b, _ := s[item.key].(map[string]any)
			if len(v.Choices) > 0 {
				action, name := "bind", "mutation updateSiteStoreBinding"
				note := "Choose an existing store. This changes the store used by " + strings.ToLower(item.label) + " immediately."
				if item.key == "previewBinding" {
					action, name = "bindTest", "mutation updateSitePreviewBinding"
					if siteText(s, "packageId") != "" {
						note += " Automatic builds can restore the testing store named in the package manifest. Check it before changing this connection."
					}
				}
				v.change(s, action, "Change "+strings.ToLower(item.label)+" store", note, name, map[string]any{"siteId": full})
			}
			store := siteText(b, "storeId")
			if store == "" {
				v.fact(item.label, "Unbound")
				if item.key == "previewBinding" && s["kind"] == "shopify_storefront" {
					v.fact("Sandbox connection", "The sandbox uses only its own store. Complete private setup before connecting a testing store.")
				}
				continue
			}
			rows, err := r.read(stores, "storeById", map[string]any{"storeId": store})
			if err != nil {
				return nil, err
			}
			if len(rows) != 1 {
				return nil, inventoryDenied
			}
			owner, err := memql.BareAccountID(siteText(rows[0], "accountId"))
			if err != nil || !sameSiteID(siteText(rows[0], "id"), store) || "v1:accounts:account:"+owner != account {
				return nil, inventoryDenied
			}
			v.fact(item.label, storeLabel(owner, memql.BareShortId(store), rows[0]))
			revision = append(revision, v.connectionSetup(item.label, s, rows[0])...)
		}
		prod, _ := s["binding"].(map[string]any)
		sandbox, _ := s["previewBinding"].(map[string]any)
		if a, b := siteText(prod, "storeId"), siteText(sandbox, "storeId"); a != "" && b != "" {
			v.fact("Comparison", map[bool]string{true: "Both placements use the same store. Check the store before testing a purchase.", false: "Production and sandbox use different stores."}[sameSiteID(a, b)])
		}
	case "domains":
		manage := can("domains") && status != "archived"
		if manage {
			v.change(s, "addDomain", "Add domain", "Reserve a new hostname for this website. DNS verification remains required.", "builtin customDomainAdd", map[string]any{"siteId": full})
		}
		rows, err := r.domainsOf(ctx, full)
		if err != nil {
			return nil, err
		}
		for _, d := range rows {
			owner, err := memql.BareAccountID(siteText(d, "accountId"))
			if err != nil || "v1:accounts:account:"+owner != account || siteText(d, "siteId") != full {
				return nil, inventoryDenied
			}
			state := siteText(d, "status")
			if reason := domainFailure(siteText(d, "failureReason")); reason != "" {
				state += " · " + reason
			}
			v.fact(siteText(d, "hostname"), state)
			if manage && !r.planning && len(v.Facts)+5+len(rows) <= 100 {
				v.domainReport(ctx, d)
			}
			domain := siteText(d, "id")
			revision = append(revision, domain, siteText(d, "hostname"), state, rowTime(d, "createdAt").UTC().Format(time.RFC3339Nano))
			if manage && strings.HasPrefix(domain, CustomDomainConcept+":") && siteText(d, "status") != "removed" && siteText(d, "status") != "removing" {
				key := strings.TrimPrefix(domain, CustomDomainConcept+":")
				if !inventoryID.MatchString(key) {
					return nil, inventoryDenied
				}
				v.change(d, "remove."+key, "Remove "+siteText(d, "hostname"), "Stop serving this domain immediately. Its route and certificate will be removed.", "mutation removeCustomDomain", map[string]any{"domainId": domain})
			}
		}
	case "source", "history", "buildSettings", "tracking", "sourceConnection":
		pkg := siteText(s, "packageId")
		if pkg == "" {
			return nil, inventoryDenied
		}
		rows, err := r.ofRepository(ctx, "packageById", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, err
		}
		if len(rows) != 1 || siteText(rows[0], "id") != pkg || siteText(rows[0], "accountId") != account {
			return nil, inventoryDenied
		}
		source := rows[0]
		revision = append(revision, pkg, rowTime(source, "createdAt").UTC().Format(time.RFC3339Nano))
		if section == "sourceConnection" {
			rev, err := populateConnection(ctx, &r, v, source, s)
			if err != nil {
				return nil, err
			}
			revision = append(revision, rev...)
			break
		}
		if section == "tracking" {
			rev, err := r.sourceTracking(ctx, v, s, source)
			if err != nil {
				return nil, err
			}
			revision = append(revision, rev...)
			break
		}
		// What may be done with a repository of the platform goes by the access at GitHub of
		// whoever connected it. Nobody else analyzes it or changes its builds.
		caller, _ := auth.AccessFromContext(ctx)
		analyzes := !pipelines.IsPlatformSource(source) || caller != nil && sameSourceOwner(caller.UserId, pipelines.ReadBy(source))
		automates := analyzes && caller != nil && switchesAutomaticBuilds(caller, source) && r.can != nil && r.can("app:pipelines/repositories")
		if section == "source" && source["status"] == "archived" {
			v.fact("Source", "Archived. Restore the repository in Pipelines and repository tracking before starting a deployment.")
			if source["autoDeploy"] == true && automates {
				v.change(source, "automation", "Stop automatic builds", "Keep automatic builds off when this source is restored.", "builtin packageSetAutoDeploy", map[string]any{"packageId": pkg, "autoDeploy": false})
			}
			break
		}
		if section == "buildSettings" {
			if !can("deploy") {
				return nil, inventoryDenied
			}
			runs, err := r.ofRepository(ctx, "packageDeployments", map[string]any{"packageId": pkg})
			if err != nil {
				return nil, err
			}
			if len(runs) == 0 {
				v.fact("Build settings", "No analysis yet")
				break
			}
			run := runs[0]
			if run["packageId"] != pkg || run["accountId"] != account {
				return nil, inventoryDenied
			}
			revision = append(revision, siteText(run, "id"), rowTime(run, "createdAt").UTC().Format(time.RFC3339Nano))
			v.fact("Latest attempt", siteText(run, "status"))
			v.fact("Source revision", siteText(run, "sourceVersion"))
			v.buildReport(s, run)
			v.fact("Change settings", "Edit the package manifest in the source repository, then analyze that revision.")
			break
		}
		if section == "source" {
			v.fact("Package", siteText(source, "name"))
			v.fact("Source", siteText(source, "sourceKind"))
			v.fact("Branch", siteText(source, "repoRef"))
			v.fact("Upstream", siteText(source, "latestKnownVersion"))
			v.fact("Deployed", siteText(source, "deployedVersion"))
			if u, d := siteText(source, "latestKnownVersion"), siteText(source, "deployedVersion"); u != "" && d != "" {
				v.fact("Comparison", map[bool]string{true: "Deployed revision matches upstream", false: "Different revisions upstream and deployed"}[u == d])
			}
			auto := source["autoDeploy"] == true
			v.fact("Automatic builds", map[bool]string{true: "On", false: "Off"}[auto])
			v.endedConnection(source)
			if can("deploy") && status != "archived" {
				runs, err := r.ofRepository(ctx, "packageDeployments", map[string]any{"packageId": pkg})
				if err != nil {
					return nil, err
				}
				available := analyzes && siteText(source, "connectionEnded") == "" // nothing can be fetched before it is connected again
				label, note := "Analyze latest source", "Fetch the latest revision for the package and wait for confirmation in Versions and builds."
				if len(runs) > 0 {
					if siteText(runs[0], "accountId") != account || siteText(runs[0], "packageId") != pkg {
						return nil, inventoryDenied
					}
					revision = append(revision, siteText(runs[0], "id"), siteText(runs[0], "status"))
					switch siteText(runs[0], "status") {
					case "succeeded":
					case "failed", "abandoned", "refused", "cancelled":
						label = "Retry analysis from latest source"
						note = "Fetch the latest revision in a new attempt. Keep the previous attempt in history. Review the result in Versions and builds before staging."
					case "awaiting_confirm":
						available = false
						v.fact("Waiting for review", "Open Versions and builds and inspect revision "+siteText(runs[0], "sourceVersion")+". A pending analysis can hold up automatic builds.")
					default:
						available = false
					}
				}
				if available {
					v.change(source, "analyze", label, note, "builtin packageDeploy", map[string]any{"packageId": pkg})
				}
			}
			if automates {
				v.change(source, "automation", map[bool]string{true: "Stop automatic builds", false: "Enable automatic builds"}[auto], "This changes the update policy for the entire package.", "builtin packageSetAutoDeploy", map[string]any{"packageId": pkg, "autoDeploy": !auto})
			}
			break
		}
		var runs []map[string]any
		if selection != "" {
			if !inventoryID.MatchString(selection) {
				return nil, inventoryDenied
			}
			runs, err = r.ofRepository(ctx, "packageDeploymentById", map[string]any{"deploymentId": "v1:deployables:packageDeployment:" + selection})
		} else if r.history != nil {
			reading, unmade := asInstanceByPlace(ctx, "repository")
			if unmade != nil {
				return nil, unmade
			}
			runs, v.Next, err = r.history(reading, pkg, siteText(args, "after"))
		} else {
			runs, err = r.ofRepository(ctx, "packageDeployments", map[string]any{"packageId": pkg})
		}
		if err != nil {
			return nil, err
		}
		found := false
		for _, run := range runs {
			if siteText(run, "accountId") != account || siteText(run, "packageId") != pkg {
				return nil, inventoryDenied
			}
			key := strings.TrimPrefix(siteText(run, "id"), "v1:deployables:packageDeployment:")
			if !inventoryID.MatchString(key) {
				return nil, inventoryDenied
			}
			state, commit := siteText(run, "status"), siteText(run, "sourceVersion")
			if selection == "" {
				v.Records = append(v.Records, inventoryRecord{key, state, commit + " · " + siteText(run, "startedAt")})
				continue
			}
			if selection != key {
				continue
			}
			found = true
			revision = append(revision, key, rowTime(run, "createdAt").UTC().Format(time.RFC3339Nano))
			v.fact("Result", state)
			v.fact("Source revision", commit)
			v.fact("Started", siteText(run, "startedAt"))
			v.fact("Finished", siteText(run, "finishedAt"))
			v.fact("Trigger", map[bool]string{true: "Automatic", false: "Manual"}[run["automatic"] == true])
			if can("deploy") {
				v.buildReport(s, run)
				if review, stale := pipelines.ReviewStaleAnalysis(source, run); stale {
					v.fact("Latest observed revision", review.Upstream)
					v.fact("Next step", "This analysis differs from the last source check. Discarding it requires a fresh check of the branch.")
					if status != "archived" && r.can("app:pipelines/repositories") {
						revision = append(revision, review.Revision, review.Upstream, fmt.Sprint(review.AutomaticBuilds))
						v.discardAction(s, review)
					}
				} else {
					v.buildProgress(run, source)
					if state == "awaiting_confirm" && status != "archived" && commit != "" && os.Getenv("MEMQL_GENERATED_CHANGES") == "on" {
						if can("preview") {
							revision = append(revision, r.placementReview(ctx, account, v, s, source, run)...)
						}
						revision = append(revision, r.cancelAnalysisReview(ctx, v, s, source, run)...)
					}
				}
			}
			if start, finish := rowTime(run, "startedAt"), rowTime(run, "finishedAt"); !start.IsZero() && !finish.Before(start) {
				v.fact("Elapsed", finish.Sub(start).Round(time.Millisecond).String())
			}
			if can("deploy") {
				report, _ := run["report"].(map[string]any)
				v.fact("Failed phase", failedPhase(run))
				if run["automatic"] == true && pipelines.BeginsAgain(run) {
					next := "While automatic builds are on and this is the latest revision, the next scheduled check that finds no other build running begins it again, up to three attempts in all."
					if pipelines.LastAttempt(source, run) {
						next = "None begins by itself, since this was the third. Use Retry analysis from latest source in Source and automation."
					}
					v.fact("Next attempt", next)
				}
				if can("preview") {
					revision = append(revision, r.stagingStatus(ctx, account, v, s, source, run)...)
				}
				problems, _ := report["problems"].([]any)
				for _, problem := range problems[:min(len(problems), 10)] {
					detail, _ := problem.(map[string]any)
					v.fact("Build check", map[string]string{"package_manifest_missing": "Missing package manifest", "package_manifest_invalid": "Invalid manifest", "deployable_path_missing": "Missing deployable path", "deployable_kind_unknown": "Unknown deployable type", "source_too_large": "Source too large"}[siteText(detail, "code")])
				}

				if surface, ok := run["builtOn"].(map[string]any); ok {
					v.fact("Build environment", map[string]string{"prebuilt": "Prebuilt files", "workbench": "Isolated workbench", "local": "Local build", "fleet": "Fleet machine"}[siteText(surface, "surface")])
				}
				if tail := siteText(run, "buildLogTail"); tail != "" {
					v.buildEvents(tail)
					v.fact("Build output", fmt.Sprintf("%d lines recorded", strings.Count(strings.TrimRight(tail, "\n"), "\n")+1))
				} else {
					v.fact("Build output", "No stored output")
				}
			}
			outcomes, _ := run["deployables"].([]any)
			for _, o := range outcomes {
				item, _ := o.(map[string]any)
				if !sameSiteID(full, siteText(item, "siteId")) {
					continue
				}
				ref := siteText(item, "bundleRef")
				if ref == "" {
					ref = siteText(item, "candidateRef")
				}
				old := version(ref)
				if old == "" {
					continue
				}
				v.fact("Built version", old)
				switch {
				case old == current && old == staged:
					v.fact("Placement", "Production and sandbox")
				case old == current:
					v.fact("Placement", "Production")
				case old == staged:
					v.fact("Placement", "Sandbox")
				default:
					v.fact("Placement", "Neither production nor sandbox")
				}
				if source["status"] == "active" {
					revision = append(revision, r.recoverCandidate(ctx, v, s, run, item, ref)...)
				}
				if can("publish") && state == "succeeded" && old != current && old != staged && current != "" && status != "archived" {
					v.change(s, "restore", "Restore this version", "Replace production "+current+" with "+old+". Site status stays unchanged.", "mutation updateSiteBundle", map[string]any{"siteId": full, "bundleRef": ref})
				}
				break
			}
		}
		if selection != "" && !found {
			return nil, inventoryDenied
		}
	default:
		return nil, inventoryDenied
	}
	raw, _ := json.Marshal(revision)
	v.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	return v, nil
}

// The reporting pin identifies a development shop even on older store rows.
// It changes only the label. It never confers access to sales.
func storeLabel(account, id string, row map[string]any) string {
	domain := siteText(row, "domain")
	if domain != "" && (row["isDevelopment"] == true || os.Getenv("MEMQL_COMMERCE_DEVELOPMENT_STORE") == account+"/"+id+"/"+domain) {
		return domain + " · Development store"
	}
	return domain
}

func (v *operationPage) discardAction(site map[string]any, review pipelines.StaleAnalysis) {
	msg := "Cancel the pending analysis of " + review.Revision + " for this package only if the branch still points to " + review.Upstream + ". The report stays in history. No build, store change or publication runs now."
	if review.AutomaticBuilds {
		msg += " The next automatic check may stage a new candidate."
	} else {
		msg += " Start a new analysis in Source and automation."
	}
	v.change(site, "discardAnalysis", "Discard stale analysis", msg, "", map[string]any{"review": review})
}

func (r inventoryReader) cancelAnalysisReview(ctx context.Context, v *operationPage, site, source, run map[string]any) []string {
	switch siteText(site, "status") {
	case "live", "draft", "disabled":
	default:
		return nil
	}
	user, err := auth.RequirePersonSession(ctx)
	if err != nil || !discovery.ByPlace(func() bool { return r.pipelineReader && r.can("app:pipelines/repositories") }, func() bool {
		return r.can(partPrefix + "deploy") // to build is to end what was begun by hand, too
	}) {
		return nil
	}
	review, ok := pipelines.ReviewManualAnalysis(ctx, source, run, user)
	if !ok {
		return nil
	}
	if !review.Current() {
		how := "To cancel this analysis, use Check upstream revision in Pipelines and repository tracking, then reopen this attempt."
		if !discovery.NeedsDataRight() && !r.asksOfSources(site) {
			how = "To cancel this analysis, ask somebody who may connect repositories to use Check upstream revision in Pipelines and repository tracking, then reopen this attempt."
		}
		v.fact("Cancellation", how)
		return nil
	}
	msg := "Cancel the pending analysis of " + review.Revision + " for this package if the branch still matches. Keep its report in history. Production and sandboxes stay unchanged. To retry, start a new analysis in Source and automation."
	v.change(site, "cancelAnalysis", "Cancel pending analysis", msg, "", map[string]any{"review": review})
	return []string{"cancelAnalysis", review.Revision}
}
