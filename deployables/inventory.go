package deployables

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	business "github.com/MemQL/OS/commerceapp/access"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

var overviewMetrics = []string{"visitors", "visits", "views"}

type inventoryReader struct {
	canReport      func(context.Context, string, string, string) bool
	planning       bool // Discovery needs eligibility and revisions only.
	access         *accessReader
	pipelineReader bool
	sourceWriter   bool
	notifications  func(context.Context, pipelines.SourceTracking) (pipelines.NotificationReview, error)
	hosted         func(context.Context, pipelines.SourceTracking, map[string]any) (pipelines.HostedReview, error)
	reviews        *sql.DB
	moderator      string
	recheckReview  func(context.Context, map[string]any, string, bool) error
	judgesApprover func(ctx context.Context, person string) error // judges a store's approver
	invites        reviewdue.Mailer
	applications   func(context.Context, string, string, string, string) ([]map[string]any, string, error)
	history        func(context.Context, string, string) ([]map[string]any, string, error)
	owner          bool // of the account, or of the instance
	ownsInstance   bool
	leads          bool                        // where places decide, the Owner or a Manager
	stillLeads     func(context.Context) error // asks that again, of what is on record now
	wholesale      bool
	canRead        bool
	canCreate      bool
	can            func(string) bool
	preview        bool
	read           func(context.Context, string, map[string]any) ([]map[string]any, error)
	after          string
	period         string // of a report; "" for all of them
	health         func(context.Context, string, string, string, string) (map[string]any, error)
}
type inventoryRecord struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Note  string `json:"note"`
}
type inventoryPage struct {
	CanRegister bool              `json:"canRegister,omitempty"`
	Records     []inventoryRecord `json:"records"`
	Next        string            `json:"next,omitempty"`
}

var inventoryID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var inventoryDenied = memql.ErrCapabilityNotHeld

// reportPeriods are the periods of a website's report, as deployables/health
// names them.
var reportPeriods = []string{"day", "week", "month", "quarter", "twelve-months"}

func (p *publisher) inventoryRead(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
	// A page is bounded by the named query. Never follow a cursor for a list.
	q, err := parser.RenderCall("query "+name, args)
	if err != nil {
		return nil, err
	}
	result, err := p.engine.Execute(ctx, q)
	// Some planners go on without what they could not read. The catalogue
	// must not take that for "no", and nor must a refusal of theirs.
	discovery.NoteReadFailure(ctx, err)
	if err != nil || result == nil {
		return nil, err
	}
	return memql.MaterializeRows(result.OutputPayload()), nil
}

func (p *publisher) inventoryCall(op string) func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error) {
	return func(ctx context.Context, args map[string]any, _ int) (_ []memorynodes.MemoryNode, err error) {
		e, ok := p.engine.(*memql.MemQLEngine)
		if !ok {
			return nil, inventoryDenied
		}
		ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
		ctx, missing := discovery.Missing(ctx)
		// Every refusal below, one for a right that is missing first of all, is a
		// refusal only when everything was read. Until a change begins, nothing was
		// done either, and whoever asked is told to try again. From then on they hear
		// what it ended with, since it may have been made all the same.
		begun := false
		defer func() {
			unread := cmp.Or(discovery.Unread(ctx, failures), missing.Err())
			switch {
			case err == nil || unread == nil:
			case !begun:
				err = discovery.NotRead(unread)
			case errors.Is(err, inventoryDenied):
				err = unread
			}
		}()
		user, err := discovery.Admit(ctx, e, "packages", op)
		if err != nil {
			return nil, inventoryDenied
		}
		account, err := memql.BareAccountID(siteText(args, "accountId"))
		if err != nil {
			return nil, inventoryDenied
		}
		if current, bound := auth.SessionAccountFromContext(ctx); bound && current.Account != account {
			return nil, inventoryDenied
		}
		memberships, err := e.PersonAccounts(ctx, user)
		discovery.NoteReadFailure(ctx, err)
		if err != nil {
			return nil, err
		}
		member, _ := inventoryMember(memberships, account)
		account = "v1:accounts:account:" + account
		if !member || !e.MayAccessAccountContent(ctx, account) {
			return nil, inventoryDenied
		}
		// Where places decide each part of a page, and each change, asks its own permission.
		ofPage := !discovery.NeedsDataRight() && (op == "section" || op == "change")
		ofParts := false
		// Adding a repository, and connecting one, take no website and so no permission to see them.
		ofRepositories := !discovery.NeedsDataRight() && (op == "source" || op == "placement")
		if ofRepositories && !discovery.Permitted(ctx, asks(p.capable), account, "pipelines/connect") {
			return nil, discovery.NotPermitted("pipelines/connect")
		}
		if !ofPage && !ofRepositories && !e.OrganizationCapable(ctx, account, "read", "app:deployables") {
			// Whoever sees no websites gets a list of those that have a part for them.
			if ofParts = !discovery.NeedsDataRight() && op == "inventory"; !ofParts {
				return nil, inventoryDenied
			}
			if siteText(args, "metric") != "" {
				return nil, discovery.NotPermitted("deployables/see")
			}
		}
		if ofPage {
			change := siteText(args, "operation")
			if op == "section" {
				change = ""
			} else if change == "" {
				return nil, inventoryDenied
			}
			if err := p.pageOpens(ctx, account, siteText(args, "section"), change); err != nil {
				return nil, err
			}
		}
		if err := failures.Err(); err != nil {
			return nil, err
		}
		r := p.inventoryFor(ctx, account, user, memberships)
		var data any
		switch op {
		case "inventory":
			if ofParts {
				data, err = p.listParts(ctx, r, account, siteText(args, "after"))
				break
			}
			var page inventoryPage
			page, err = r.list(ctx, account, siteText(args, "after"))
			data = page
			if metric := siteText(args, "metric"); metric != "" && err == nil {
				if !slices.Contains(overviewMetrics, metric) {
					return nil, memql.ErrInvalidArgument
				}
				out := map[string]any{"records": page.Records, "next": page.Next, "coverage": "Visitor analytics unavailable."}
				if page.CanRegister {
					out["canRegister"] = true
				}
				if p.overview != nil && len(page.Records) > 0 {
					ids := make([]string, len(page.Records))
					for i, site := range page.Records {
						ids[i] = site.ID
					}
					overview, readErr := p.overview(ctx, account, ids, metric)
					if readErr != nil {
						return nil, readErr
					}
					for _, k := range []string{"coverage", "updated", "summary"} {
						out[k] = overview[k]
					}
				}
				data = out
			}
		case "placement":
			var page *operationPage
			page, err = r.placement(ctx, account, args)
			if err == nil {
				if err := failures.Err(); err != nil {
					return nil, err
				}
				data = page
				if args["operation"] != nil || args["revision"] != nil {
					begun = true
					data, err = page.apply(ctx, args, p)
				}
			}
		case "source":
			if err := failures.Err(); err != nil {
				return nil, err
			}
			data, err = r.sourceOnboarding(ctx, account, args, func(ctx context.Context, fields map[string]any) ([]map[string]any, error) {
				if err := failures.Err(); err != nil {
					return nil, err
				}
				begun = true
				return p.registerReviewedSource(ctx, fields)
			})
		case "details":
			data, err = r.one(ctx, account, siteText(args, "siteId"), "")
		case "section", "change":
			var page *operationPage
			page, err = r.section(ctx, account, args)
			if err == nil {
				if op == "section" {
					data = page
				} else {
					if err := failures.Err(); err != nil {
						return nil, err
					}
					begun = true
					data, err = page.apply(ctx, args, p)
				}
			}
		case "health":
			r.after = siteText(args, "after")
			metric := siteText(args, "metric")
			if metric == "" {
				return nil, memql.ErrInvalidArgument
			}
			sent, has := args["period"]
			var text bool
			if r.period, text = sent.(string); has && !text {
				return nil, memql.ErrInvalidArgument
			}
			if r.period != "" && !slices.Contains(reportPeriods, r.period) {
				return nil, memql.ErrInvalidArgument
			}
			// The imported history counts whole days, up to a quarter.
			if strings.HasPrefix(metric, "history-") && (r.period == "day" || r.period == "twelve-months") {
				return nil, fmt.Errorf("%w: a historical report has no %q period", memql.ErrInvalidArgument, r.period)
			}
			data, err = r.one(ctx, account, siteText(args, "siteId"), metric)
		default:
			return nil, inventoryDenied
		}
		if err != nil {
			return nil, err
		}
		if err := failures.Err(); err != nil {
			return nil, err
		}
		return packageResult(data)
	}
}

// hostAfter is the host name a page of websites begins after.
func hostAfter(after string) (string, error) {
	if after == "" {
		return "!", nil
	}
	if host, err := memql.CanonicalHostname(after); err != nil || host != after {
		return "", memql.ErrInvalidArgument
	}
	return after, nil
}

func (r inventoryReader) list(ctx context.Context, account, after string) (inventoryPage, error) {
	var out = inventoryPage{Records: []inventoryRecord{}, CanRegister: r.canRegister()}
	after, err := hostAfter(after)
	if err != nil {
		return out, err
	}
	rows, err := r.read(ctx, "sitesInAccount", map[string]any{"accountId": account, "after": after})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		id := strings.TrimPrefix(siteText(row, "id"), sites.SiteConcept+":")
		host := siteText(row, "hostname")
		if !inventoryID.MatchString(id) || siteText(row, "accountId") != account || host <= after {
			return inventoryPage{}, inventoryDenied
		}
		if len(out.Records) == 50 {
			out.Next = after
			break
		}
		label := siteText(row, "packageDeployableName")
		if label == "" {
			label = host
		}
		out.Records = append(out.Records, inventoryRecord{id, label, host + " · " + siteText(row, "status")})
		after = host
	}
	return out, nil
}

// seesHistory says who sees the visits that were imported: whoever owns the account, and where
// places decide whoever sees the website's health.
func (r inventoryReader) seesHistory() bool {
	return discovery.ByPlace(func() bool { return r.owner }, func() bool { return r.can != nil && r.can(partPrefix+"health") })
}

// domainsOf reads a website's custom domains, where places decide as the instance for whoever
// has the permission for them.
func (r inventoryReader) domainsOf(ctx context.Context, site string) ([]map[string]any, error) {
	if r.can != nil && r.can(partPrefix+"domains") {
		var err error
		if ctx, err = asInstanceByPlace(ctx, "domains"); err != nil {
			return nil, err
		}
	}
	return r.read(ctx, "customDomainsForSite", map[string]any{"siteId": site})
}

// inventoryMember is how the person belongs to the account: as a member of it, and
// as its owner. The Instance Owner is one too while somebody else owns it.
func inventoryMember(memberships []memql.PersonAccount, account string) (member, owner bool) {
	for _, m := range memberships {
		if m.AccountID == account {
			return true, m.Role == "owner" || m.Role == "organization-owner" || m.Role == "instance-owner"
		}
	}
	return false, false
}

func (r inventoryReader) site(ctx context.Context, account, id string) (map[string]any, error) {
	if !inventoryID.MatchString(id) {
		return nil, inventoryDenied
	}
	full := sites.SiteConcept + ":" + id
	rows, err := r.read(ctx, "siteById", map[string]any{"siteId": full})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || siteText(rows[0], "id") != full || siteText(rows[0], "accountId") != account {
		return nil, inventoryDenied
	}
	return rows[0], nil
}

// storeSections are the parts of a website's page about its reviews and its wholesale
// applications, as far as they are for whoever reads. They need not see websites besides.
func (r inventoryReader) storeSections(ctx context.Context, account string, s map[string]any) (sections []string) {
	if _, ok := reviewStore(s); ok && r.reviews != nil {
		if r.moderator != "" && r.recheckReview != nil {
			sections = append(sections, "reviewWork")
		}
		sections = append(sections, "waitingReviews", "reviewFollowup", "publishedReviews", "declinedReviews", "removedReviews", "reviews", "reviewLog", "reviewSettings")
	}
	if b, _ := s["binding"].(map[string]any); r.wholesale && siteText(b, "storeId") != "" {
		sections = append(sections, "wholesale", "applications")
		if r.merchant(ctx, account, s) {
			sections = append(sections, "wholesaleWork", "accessPending", "accessFailed")
		}
	}
	return sections
}

// sourceSections are the parts of a website's page about the repository it comes from, as far as
// they are for whoever reads.
func (r inventoryReader) sourceSections(ctx context.Context, site, source map[string]any) (sections []string) {
	if _, ok := r.trackingReview(ctx, site, source); ok {
		sections = append(sections, "tracking")
	}
	if _, ok := r.connectionReview(ctx, site, source); ok {
		sections = append(sections, "sourceConnection")
	}
	return sections
}

// pageSite is the website of a page. Where places decide the page has asked for its own
// permission, which need not be the one to see websites. So the instance reads it, by its id
// and in the account that was asked about.
func (r inventoryReader) pageSite(ctx context.Context, account, id string) (map[string]any, error) {
	reading, err := asInstanceByPlace(ctx, "page")
	if err != nil {
		return nil, err
	}
	return r.site(reading, account, id)
}

func (r inventoryReader) one(ctx context.Context, account, id, metric string) (map[string]any, error) {
	s, err := r.site(ctx, account, id)
	if err != nil {
		return nil, err
	}
	full := siteText(s, "id")
	operator := r.can != nil && r.can(partPrefix+"health")
	out := map[string]any{"id": id, "hostname": siteText(s, "hostname"), "healthAllowed": operator, "historyAllowed": r.seesHistory()}
	if metric != "" {
		key, archived := strings.CutPrefix(metric, "history-")
		if archived && !r.seesHistory() {
			return nil, inventoryDenied
		}
		if !health.AudienceMetric(key) {
			switch key {
			case "requests", "errors", "missing", "latency", "bytes", "bots":
				if !operator {
					return nil, inventoryDenied
				}
			default:
				return nil, inventoryDenied
			}
		}
		if r.health == nil {
			return nil, errors.New("health reader unavailable")
		}
		data, err := r.health(ctx, account, id, metric, r.after)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"summary", "coverage", "updated"} {
			out[key] = data[key]
		}
		// An answer with no report has no period to choose.
		if data["summary"] != nil && r.period != "" {
			report, ok := data["summary"].(health.Summary)
			at := slices.IndexFunc(report.Periods, func(w health.Window) bool { return w.ID == r.period })
			if !ok || at < 0 {
				return nil, fmt.Errorf("the report of %q has no %q period", metric, r.period)
			}
			report.Periods = []health.Window{report.Periods[at]}
			out["summary"] = report
		}
		return out, nil
	}
	if r.can != nil && r.can(partPrefix+"sales") && siteText(s, "kind") == "shopify_storefront" && siteText(s, "status") != "archived" {
		var placements []string
		// Whether the sales are theirs to see is asked aside. What cannot be read there
		// takes the sales away and not the page, which then says so.
		aside, unread := auth.ContextHearingReadFailures(ctx)
		for _, p := range []struct{ field, name string }{{"binding", "production"}, {"previewBinding", "sandbox"}} {
			if b, ok := s[p.field].(map[string]any); ok && siteText(b, "storeId") != "" && r.canReport != nil && r.canReport(aside, account, id, p.name) {
				placements = append(placements, p.name)
			}
		}
		if len(placements) > 0 {
			out["reportPlacements"] = placements
		}
		if unread.Err() != nil {
			out["reportUnread"] = true
		}
	}
	sections := []string{"release"}
	if (os.Getenv("MEMQL_SITE_ACCESS") == "" || r.access != nil) && discovery.ByPlace(func() bool { return true }, func() bool { return r.can != nil && r.can(partPrefix+"access") }) {
		sections = append(sections, "siteAccess")
	}
	sections = append(sections, r.storeSections(ctx, account, s)...)
	if r.can != nil && r.can(partPrefix+"store") {
		sections = append(sections, "stores")
	}
	if r.can != nil && (r.can(partPrefix+"publish") || r.can(partPrefix+"preview")) {
		sections = append(sections, "settings")
	}
	for _, k := range []string{"status", "kind"} {
		out[k] = siteText(s, k)
	}
	for k, field := range map[string]string{"production": "bundleRef", "sandbox": "candidateRef"} {
		if prefix, ok := sites.BundlePrefix(full, siteText(s, field)); ok {
			out[k] = path.Base(prefix)
		} else {
			out[k] = "Unavailable"
		}
	}
	domains, err := r.domainsOf(ctx, full)
	if err != nil {
		return nil, err
	}
	if len(domains) > 0 || r.can != nil && r.can(partPrefix+"domains") {
		sections = append(sections, "domains")
	}
	var hosts []string
	for _, d := range domains {
		owner, err := memql.BareAccountID(siteText(d, "accountId"))
		if err == nil && "v1:accounts:account:"+owner == account && siteText(d, "siteId") == full && siteText(d, "status") == "live" {
			hosts = append(hosts, siteText(d, "hostname"))
		}
	}
	out["domains"] = strings.Join(hosts, ", ")
	if pkg := siteText(s, "packageId"); pkg != "" {
		source, err := r.read(ctx, "packageById", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, err
		}
		if len(source) == 1 && siteText(source[0], "id") == pkg && siteText(source[0], "accountId") == account {
			sections = append(sections, "source", "history")
			sections = append(sections, r.sourceSections(ctx, s, source[0])...)
			if r.can != nil && r.can(partPrefix+"deploy") {
				sections = append(sections, "buildSettings")
			}
			out["source"] = siteText(source[0], "repoRef")
			runs, err := r.read(ctx, "packageDeployments", map[string]any{"packageId": pkg})
			if err != nil {
				return nil, err
			}
			if len(runs) > 0 && siteText(runs[0], "packageId") == pkg && siteText(runs[0], "accountId") == account {
				out["latest"] = siteText(runs[0], "status") + " · " + siteText(runs[0], "sourceVersion")
			}
		}
	}
	out["sections"] = sections
	return out, nil
}

// Find an authorized anchor again on every page. No engine cursor or
// unfiltered run data is accepted from the browser. Stop on drift.
func (p *publisher) historyPage(ctx context.Context, pkg, after string) ([]map[string]any, string, error) {
	return p.readPage(ctx, "packageDeployments", map[string]any{"packageId": pkg}, "v1:deployables:packageDeployment:", after, func(row map[string]any) (bool, error) {
		if siteText(row, "packageId") != pkg {
			return false, inventoryDenied
		}
		return true, nil
	})
}

func (p *publisher) applicationPage(ctx context.Context, account, site, store, after string) ([]map[string]any, string, error) {
	return p.readPage(ctx, "applicationsForStore", map[string]any{"storeId": store}, "v1:wholesale:application:", after, func(row map[string]any) (bool, error) {
		if siteText(row, "storeId") != store || siteText(row, "accountId") != account {
			return false, inventoryDenied
		}
		return siteText(row, "siteId") == site, nil
	})
}

func (p *publisher) readPage(ctx context.Context, name string, args map[string]any, prefix, after string, accept func(map[string]any) (bool, error)) ([]map[string]any, string, error) {
	if after != "" && !inventoryID.MatchString(after) {
		return nil, "", inventoryDenied
	}
	q, err := parser.RenderCall("query "+name, args)
	if err != nil {
		return nil, "", err
	}
	rows := []map[string]any{}
	found := after == ""
	seen := map[string]bool{}
	for {
		result, err := p.engine.Execute(ctx, q)
		if err != nil {
			discovery.NoteReadFailure(ctx, err)
			return nil, "", err
		}
		if result == nil {
			return nil, "", inventoryDenied
		}
		for _, row := range memql.MaterializeRows(result.OutputPayload()) {
			ok, err := accept(row)
			if err != nil || !strings.HasPrefix(siteText(row, "id"), prefix) {
				return nil, "", inventoryDenied
			}
			if !ok {
				continue
			}
			if !found {
				found = siteText(row, "id") == prefix+after
				continue
			}
			if len(rows) == 50 {
				return rows, strings.TrimPrefix(siteText(rows[49], "id"), prefix), nil
			}
			rows = append(rows, row)
		}
		meta := result.GetMeta()
		if meta == nil || meta.Cursor == "" {
			if !found {
				return nil, "", inventoryDenied
			}
			return rows, "", nil
		}
		if seen[meta.Cursor] || len(seen) >= 200 {
			return nil, "", inventoryDenied
		}
		seen[meta.Cursor] = true
		ctx = memql.ContextWithCursor(ctx, meta.Cursor)
	}
}

// Share the execution policy with the record inspection path. Constructing
// the reader neither advances a cursor nor applies a pending change.
func (p *publisher) inventoryFor(ctx context.Context, account, user string, memberships []memql.PersonAccount) inventoryReader {
	_, owner := inventoryMember(memberships, strings.TrimPrefix(account, "v1:accounts:account:"))
	r := inventoryReader{sourceWriter: p.capable(ctx, account, "update", auth.ResourceData), pipelineReader: p.capable(ctx, account, "read", "app:pipelines"), canRead: p.capable(ctx, account, "read", auth.ResourceData), owner: owner, applications: p.applicationPage, history: p.historyPage, read: p.inventoryRead, health: p.health, canCreate: p.capable(ctx, account, auth.VerbCreate, auth.ResourceData), wholesale: p.capable(ctx, account, "read", "app:wholesale"), preview: discovery.ByPlace(func() bool { return sandboxMember(memberships, account) }, func() bool {
		return discovery.Permitted(ctx, asks(p.capable), account, "deployables/build")
	}), can: func(resource string) bool {
		if resource == partPrefix+"sales" && !business.Sees(ctx, asks(p.capable), account, user) {
			return false
		}
		return p.capable(ctx, account, "execute", resource)
	}}
	if e, ok := p.engine.(*memql.MemQLEngine); ok {
		r.access = r.accessControls(ctx, p, e, account, user)
	}
	if e, ok := p.engine.(*memql.MemQLEngine); ok && !auth.IsRoleTestContext(ctx) && business.Sees(ctx, asks(p.capable), account, user) {
		if reports, ok := e.IntegrationByName("commerce").(interface {
			CanReport(context.Context, string, string, string) bool
		}); ok {
			r.canReport = reports.CanReport
		}
	}
	if p.sources != nil {
		r.hosted = p.sources.ReviewHosted
		r.notifications = p.sources.ReviewNotifications
	}
	if os.Getenv("MEMQL_PRODUCT_REVIEWS") == "on" && p.reviewDB != nil && r.can(partPrefix+"reviews") && p.capable(ctx, account, "read", "data") {
		r.reviews = p.reviewDB()
		if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil && discovery.ByPlace(func() bool {
			return !discovery.HelpsRunInstance(ac.Role, account) && p.capable(ctx, account, "update", "data")
		}, func() bool { return !ac.Synthetic }) {
			r.moderator, r.ownsInstance = memql.BareShortId(user), ac.IsClusterOwner()
			// This right is the Owner's and the Manager's where places decide, and no tick gives it.
			r.leads = !discovery.NeedsDataRight() && p.capable(ctx, "", auth.VerbCreate, "construct")
			if e, ok := p.engine.(*memql.MemQLEngine); ok {
				r.recheckReview = r.reviewWriteCheck(e, account, user)
				r.judgesApprover = func(ctx context.Context, person string) error { return p.approvesReviews(ctx, e, account, person) }
				r.invites = p.invites
				r.stillLeads = func(ctx context.Context) error {
					ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
					if !e.OrganizationCapable(ctx, "", auth.VerbCreate, "construct") {
						return cmp.Or(discovery.Unread(ctx, failures), inventoryDenied)
					}
					return nil
				}
			}
		}
	}

	return r
}
