package deployables

// page_takes_test.go -- that every part of a website's page, and every change that is made
// there, has a line in pageParts, and what its reviews and applications go by where places
// decide. That both calls ask by that table is in node/page_gate_test.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

// said are the names in this package's code that pick finds in a node of it.
func said(t *testing.T, pick func(ast.Node) []ast.Expr) map[string]bool {
	t.Helper()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), file.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			for _, e := range pick(n) {
				if text, ok := e.(*ast.BasicLit); ok && text.Kind == token.STRING {
					name, _ := strconv.Unquote(text.Value)
					name, _, _ = strings.Cut(name, ".")
					out[name] = true
				}
			}
			return true
		})
	}
	return out
}

func TestEachPartOfAPageSaysWhatItTakes(t *testing.T) {
	parts := said(t, func(n ast.Node) (cases []ast.Expr) {
		if s, ok := n.(*ast.SwitchStmt); ok {
			if by, ok := s.Tag.(*ast.Ident); ok && by.Name == "section" {
				for _, c := range s.Body.List {
					cases = append(cases, c.(*ast.CaseClause).List...)
				}
			}
		}
		return cases
	})
	if len(parts) < 20 {
		t.Fatalf("only %v were found", slices.Sorted(maps.Keys(parts)))
	}
	for part := range parts {
		if pageParts[part].takes == "" {
			t.Errorf("%s: a part of the page without a line in pageParts", part)
		}
	}
	for part := range pageParts {
		if !parts[part] {
			t.Errorf("%s: in pageParts, and no page has it", part)
		}
	}

	// A change is offered by its name where it is written out, and from a list elsewhere.
	changes := said(t, func(n ast.Node) []ast.Expr {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return nil
		}
		if f, ok := call.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "change" && len(call.Args) > 1 {
			return call.Args[1:2]
		}
		if f, ok := call.Fun.(*ast.Ident); ok && f.Name == "show" {
			return call.Args[:1]
		}
		return nil
	})
	if !changes["pause"] || !changes["issueGuest"] {
		t.Fatalf("only %v were found", slices.Sorted(maps.Keys(changes)))
	}
	for change := range changeEffects {
		changes[change] = true
	}
	for event := range merchantEvents {
		changes[event] = true
	}
	for _, op := range merchantOperations {
		changes[op.id] = true
	}
	for _, op := range wholesaleTaskActions {
		changes[op.id] = true
	}
	delete(changes, "removeDomain") // the catalogue's name for remove
	changes["remove"] = true
	has := map[string]bool{}
	for _, part := range pageParts {
		for change, permissions := range part.changes {
			has[change] = len(permissions) > 0
		}
	}
	for _, change := range slices.Sorted(maps.Keys(changes)) {
		if !has[change] {
			t.Errorf("%s: a change without a line in pageParts", change)
		}
	}
	for change := range has {
		if !changes[change] {
			t.Errorf("%s: in pageParts, and no page offers it", change)
		}
	}
}

// planned has, for each function that offers changes, which changes it offers in which parts.
var planned = map[string]map[string]string{
	"section": {"release": "pause resume archive bringBack", "settings": "configure configureTest open close", "wholesale": "open close",
		"stores": "bind bindTest", "domains": "addDomain remove", "source": "analyze automation", "history": "restore"},
	"promotionReview":      {"release": "promote"},
	"recoverCandidate":     {"release": "recoverSandbox", "history": "recoverBuild"},
	"placementReview":      {"history": "build"},
	"discardAction":        {"history": "discardAnalysis"},
	"cancelAnalysisReview": {"history": "cancelAnalysis"},
	"reviewTestStore":      {"stores": "registerTestStore"},
	"accessPage":           {"siteAccess": "issueAccess issueGuest rotateAccess accessExpiry revokeAccess"},
	"populateConnection":   {"sourceConnection": "checkConnection setConnection"},
	"sourceTracking":       {"tracking": "automation checkSource archiveSource restoreSource"},
	"hostedPipeline":       {"tracking": "runPipeline rerunPipeline rerunFailedPipeline cancelPipeline"},
	"pipelineNotifications": {"tracking": "notifyRead notifyAll notifyIssues notifyOff notifyEmail notifyStopEmail " +
		"notifyDiscord notifyStopDiscord"},
	"productReviews": {"reviews": "eraseReviewer", "reviews reviewWork waitingReviews publishedReviews declinedReviews removedReviews reviewFollowup": "publishReview " +
		"declineReview askToFix escalate removeReview resolveFollowup"},
	"reviewSettings":   {"reviewSettings": "exportReviews hideReviews"},
	"reviewPolicy":     {"reviewPolicy": "setApprover showReviews"},
	"invitationPolicy": {"reviewPolicy": "startInvitations stopInvitations"},
	"wholesaleProgram": {"wholesale": "publishTerms publishMapPolicy publishPriceSheet requireTerms requireSignedTerms waiveTerms enableFollowUp disableFollowUp",
		onApplications: "recordTerms recordSignedTerms recordFollowUp followUpFailed"},
	"applicationReview": {onApplications: "approve reject revoke grantVerified grantFailed grantRetry removalVerified removalFailed removalRetry"},
	"wholesaleTasks": {onApplications: "prepareGrant prepareRemoval prepareTermsNotice prepareApprovalNotice prepareRejectionNotice " +
		"prepareRevocationNotice withdrawTask suppressNotice recordFollowUp"},
	// These plan the page that begins with a repository, which is no part of a website's.
	"placement": {"": "analyze checkSource cancelAnalysis"}, "initialPlacements": {"": "build"},
}

// changesIn are the changes, of those with these names, that this part of the code writes out.
func changesIn(code ast.Node, names map[string]bool) (written []string) {
	ast.Inspect(code, func(n ast.Node) bool {
		if s, ok := n.(*ast.BasicLit); ok && s.Kind == token.STRING {
			name, _ := strconv.Unquote(s.Value)
			if name, _, _ = strings.Cut(name, "."); names[name] {
				written = append(written, name)
			}
		}
		return true
	})
	return written
}

const onApplications = "applications wholesaleWork accessPending accessFailed"

// Each part's line has the changes that are offered in that part, and no other's.
func TestEachPartHasItsOwnChanges(t *testing.T) {
	offers, names := map[string]map[string]bool{}, map[string]bool{}
	for part, takes := range pageParts {
		offers[part] = map[string]bool{}
		for change := range takes.changes {
			names[change] = true
		}
	}
	in := map[string]map[string]bool{}
	for function, parts := range planned {
		in[function] = map[string]bool{}
		for some, changes := range parts {
			for change := range strings.FieldsSeq(changes) {
				in[function][change] = true
				for part := range strings.FieldsSeq(some) {
					offers[part][change] = true
				}
			}
		}
	}
	for part, takes := range pageParts {
		if has := slices.Sorted(maps.Keys(takes.changes)); !slices.Equal(has, slices.Sorted(maps.Keys(offers[part]))) {
			t.Errorf("%s: its line has %v, and it offers %v", part, has, slices.Sorted(maps.Keys(offers[part])))
		}
	}

	// section() plans each part in a case of its own, and a case offers what planned has in its parts.
	cases := 0
	said(t, func(n ast.Node) []ast.Expr {
		s, ok := n.(*ast.SwitchStmt)
		if !ok {
			return nil
		}
		if by, ok := s.Tag.(*ast.Ident); !ok || by.Name != "section" {
			return nil
		}
		for _, c := range s.Body.List {
			clause := c.(*ast.CaseClause)
			theirs, about := map[string]bool{}, []string{}
			for _, name := range clause.List {
				part, _ := strconv.Unquote(name.(*ast.BasicLit).Value)
				about = append(about, part)
				for some, changes := range planned["section"] {
					if slices.Contains(strings.Fields(some), part) {
						for change := range strings.FieldsSeq(changes) {
							theirs[change] = true
						}
					}
				}
			}
			written := map[string]bool{}
			for _, statement := range clause.Body {
				for _, change := range changesIn(statement, names) {
					written[change] = true
				}
			}
			cases++
			if !maps.Equal(written, theirs) {
				t.Errorf("the case of %v offers %v, and planned has %v", about, slices.Sorted(maps.Keys(written)), slices.Sorted(maps.Keys(theirs)))
			}
		}
		return nil
	})
	if cases < 5 {
		t.Fatalf("only %d cases were found", cases)
	}

	// The code offers no change in another function than planned has it in.
	said(t, func(n ast.Node) []ast.Expr {
		f, ok := n.(*ast.FuncDecl)
		if !ok || f.Body == nil {
			return nil
		}
		offering, written := false, changesIn(f.Body, names)
		ast.Inspect(f.Body, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "change" {
				offering = true
			}
			return true
		})
		if !offering {
			return nil
		}
		if in[f.Name.Name] == nil {
			t.Errorf("%s offers changes, and planned doesn't have it", f.Name.Name)
		}
		for _, change := range written {
			if !in[f.Name.Name][change] {
				t.Errorf("%s has %s, and planned doesn't", f.Name.Name, change)
			}
		}
		return nil
	})
}

// Whoever has reviews alone sees reviews and decides on them. They see nothing of the website
// but its name.
func TestReviewsTakeTheirPermissionAlone(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	demoted := discoverytest.OnTheTeam("demoted", auth.PlaceManager, "reviews/decide")
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		demoted,
		discoverytest.OnTheTeam("decides", auth.PlaceMember, "reviews/decide"),
		discoverytest.OnTheTeam("sees", auth.PlaceMember, "deployables/see", "deployables/publish"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		[]discoverytest.Row{{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{"accountId": self, "hostname": "web.example.test", "status": "live", "kind": "shopify_storefront", "binding": map[string]any{"storeId": "store"}}}})...)
	db := sql.OpenDB(reviewDB{})
	t.Cleanup(func() { db.Close() })
	p := &publisher{engine: engine, capable: engine.OrganizationCapable, reviewDB: func() *sql.DB { return db }}
	for _, c := range []struct {
		who             string
		role            auth.Role
		decides, erases bool
	}{{discoverytest.Person, auth.RoleOwner, true, true}, {"manages", auth.RoleManager, true, true}, {"decides", auth.RoleMember, true, false}, {"sees", auth.RoleMember, false, false}} {
		ctx, _ := engine.OrganizationReadContext(discoverytest.CallOf(c.who, c.role, "self", nil))
		memberships, err := engine.PersonAccounts(ctx, c.who)
		if err != nil {
			t.Fatal(err)
		}
		r := p.inventoryFor(ctx, self, c.who, memberships)
		if c.decides != (r.moderator != "" && r.recheckReview != nil) {
			t.Errorf("%s decides on reviews: %v", c.who, !c.decides)
			continue
		}
		// The store names somebody else for it.
		if r.canHideReviews("other", true) != c.decides || r.canHideReviews("other", false) {
			t.Errorf("%s takes reviews down: %v", c.who, !c.decides)
		}
		for _, action := range []string{"exportReviews", "eraseReviewer"} {
			if r.privacyAllowed("other", action) != c.erases {
				t.Errorf("%s may %s: %v", c.who, action, !c.erases)
			}
		}
		if !c.decides {
			continue
		}
		row, err := r.pageSite(ctx, self, "web")
		if err != nil {
			t.Fatalf("%s: %v", c.who, err)
		}
		for _, hide := range []bool{false, true} {
			if err := r.recheckReview(ctx, row, "store", hide); err != nil {
				t.Errorf("%s, asked again: %v", c.who, err)
			}
		}
		if err := r.recheckReview(ctx, row, "another", false); !errors.Is(err, inventoryDenied) {
			t.Errorf("%s, of another store: %v", c.who, err)
		}
	}
	if err := engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	app, err := discovery.Read(discoverytest.CallOf("decides", auth.RoleMember, "self", nil), engine, "appForMe", map[string]any{"app": "deployables", "recordId": "web"})
	if err != nil {
		t.Fatal(err)
	}
	var parts []any
	for _, task := range app.App.Tasks {
		if task.Operation != "deployableSection" && task.Operation != "deployableInventory" {
			t.Errorf("whoever has reviews alone is offered %s", task.ID)
		}
		for _, in := range task.Inputs {
			if in.Name == "section" {
				parts = append(parts, in.Choices...)
			}
		}
	}
	if !slices.Contains(parts, any("waitingReviews")) || slices.ContainsFunc(parts, func(part any) bool { return pageParts[part.(string)].takes != "reviews/decide" }) || len(app.App.Workflows) > 0 {
		t.Errorf("whoever has reviews alone is offered the parts %v and %v", parts, app.App.Workflows)
	}
	// A member with the permission takes neither an export nor an erasure through the call.
	for _, c := range []struct{ section, selection, operation string }{{"reviewSettings", "", "exportReviews"}, {"reviews", "r1", "eraseReviewer"}} {
		for who, role := range map[string]auth.Role{"decides": auth.RoleMember, "manages": auth.RoleManager} {
			call := discoverytest.CallOf(who, role, "self", nil)
			args := map[string]any{"accountId": "self", "siteId": "web", "section": c.section}
			if c.selection != "" {
				args["selection"] = c.selection
			}
			page, err := discoverytest.Builtin(call, engine, "deployableSection", args)
			if err != nil {
				t.Fatalf("%s: %v", who, err)
			}
			offers, _ := json.Marshal(page["records"])
			args["operation"], args["revision"] = c.operation, page["revision"]
			_, err = discoverytest.Builtin(call, engine, "deployableChange", args)
			// The database of this test begins no transaction, which is as far as a Manager gets.
			if may := who == "manages"; strings.Contains(string(offers), c.operation) != may || errors.Is(err, inventoryDenied) == may || err == nil {
				t.Errorf("%s is offered %s, and asks for %s: %v", who, offers, c.operation, err)
			}
		}
	}
	// A place that ends while the page is open ends what goes with it.
	for _, c := range []struct {
		who  string
		role auth.Role
		may  bool
	}{{discoverytest.Person, auth.RoleOwner, true}, {"manages", auth.RoleManager, true}, {"demoted", auth.RoleManager, false}} {
		ctx, _ := engine.OrganizationReadContext(discoverytest.CallOf(c.who, c.role, "self", nil))
		r := p.inventoryFor(ctx, self, c.who, nil)
		row, err := r.pageSite(ctx, self, "web")
		if err != nil {
			t.Fatal(err)
		}
		if !r.privacyAllowed("other", "exportReviews") {
			t.Fatalf("%s may not export to begin with", c.who)
		}
		if c.who == "demoted" {
			demoted[0].Fields["place"] = string(auth.PlaceMember)
		}
		if err := r.recheckPrivacy(ctx, row, "store"); c.may && err != nil || !c.may && !errors.Is(err, inventoryDenied) {
			t.Errorf("%s, asked again before an export: %v", c.who, err)
		}
		if err := r.recheckReview(ctx, row, "store", true); err != nil {
			t.Errorf("%s, asked again before a decision: %v", c.who, err)
		}
	}
	badge := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": "manages", "class": "badge"}), auth.FallbackFromClaims(map[string]any{"sub": "manages", "class": "badge"}))
	if p.inventoryFor(badge, self, "manages", nil).leads {
		t.Error("a Manager's badge does what is the Manager's alone")
	}
	t.Setenv("MEMQL_REVIEW_EXPORT", "")
	ctx, _ := engine.OrganizationReadContext(discoverytest.CallOf(discoverytest.Person, auth.RoleOwner, "self", nil))
	if p.inventoryFor(ctx, self, discoverytest.Person, nil).privacyAllowed("", "exportReviews") {
		t.Error("the servers' switch is not asked")
	}
}

// Decisions on applications and the set-up of a store are offered by their permissions, and a
// title offers nothing.
func TestThePageOffersWholesaleByItsPermissions(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	const when = "2026-12-26T16:00:00Z"
	site := map[string]any{"id": "v1:deployables:site:shop", "accountId": self, "ownerUserId": "v1:identity:user:owner-1", "kind": "shopify_storefront", "createdAt": when, "hostname": "shop.example.test", "status": "live", "binding": map[string]any{"storeId": "demo"}}
	program := map[string]any{"id": "v1:wholesale:wholesaleSettings:demo", "accountId": self, "ownerUserId": "v1:identity:user:owner-1", "siteId": "shop", "storeId": "demo", "createdAt": when, "applicationsOpen": true}
	// The rights of wholesale/decide and wholesale/set-up. Wholesale itself is not linked here.
	for right, want := range map[string][2]bool{"none": {}, partPrefix + "wholesale": {true, false}, "app:wholesale/manage": {false, true}} {
		for _, role := range []auth.Role{auth.RoleMember, auth.RoleDeveloper} {
			r := inventoryReader{canRead: true, wholesale: true, can: func(part string) bool { return part == right }, read: func(ctx context.Context, name string, _ map[string]any) ([]map[string]any, error) {
				switch name {
				case "siteById":
					if !whose(ctx) {
						return nil, nil // it is not shown to them
					}
					return []map[string]any{site}, nil
				case "wholesaleSettingsById":
					return []map[string]any{program}, nil
				}
				return nil, nil
			}}
			ctx := auth.ContextWithAccess(member(nil), &auth.AccessContext{UserId: "member-1", Role: role})
			v, err := r.section(ctx, self, map[string]any{"siteId": "shop", "section": "wholesale"})
			if err != nil {
				t.Errorf("%s with %s: %v", role, right, err)
				continue
			}
			_, decides := v.changes["publishTerms"]
			_, closes := v.changes["close"]
			if decides != want[0] || closes != want[1] {
				t.Errorf("%s with %s decides: %v, sets up: %v", role, right, decides, closes)
			}
		}
	}
}

// Whose a website's domains are to see is told by the rule that holds here.
func TestTheWordsForItsDomainsGoByPlace(t *testing.T) {
	discoverytest.RolesDecide(t)
	says := func() string {
		for _, m := range discovery.Marks() {
			if m.Operation == "deployableDetails" {
				at := slices.IndexFunc(m.Offered.Read.Fields, func(field discovery.OfferedField) bool { return field.Name == "domains" })
				return m.Offered.Read.Fields[at].Says
			}
		}
		return ""
	}
	if got := says(); !strings.Contains(got, "only the instance's owner") {
		t.Errorf("without places: %s", got)
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	if got := says(); strings.Contains(got, "owner") || strings.Contains(got, "Web addresses") || !strings.Contains(got, "whoever sees the website") {
		t.Errorf("with places: %s", got)
	}
}

// The Engine leaves the calls of a page to its handler, which knows of which app the part is. Without
// that app the handler says so to the Owner too, and the parts of another one open all the same.
func TestAPartOfAPageGoesByItsOwnApp(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	e := discoverytest.Instance(t, auth.RoleOwner, true, "", discoverytest.Row{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{
		"accountId": "v1:accounts:account:self", "hostname": "www.example.test", "kind": "static", "status": "live"}})
	p := &publisher{engine: e, capable: e.OrganizationCapable}
	license := licensetest.Names(t)
	asks := func(op string, more ...string) error {
		args := map[string]any{"accountId": "self", "siteId": "web"}
		for i := 0; i < len(more); i += 2 {
			args[more[i]] = more[i+1]
		}
		_, err := p.inventoryCall(op)(discoverytest.CallIn(auth.RoleOwner, "self", nil), args, 0)
		return err
	}
	// Each call that is open by place, with the bundle that opens it.
	all := map[string]struct {
		bundle string
		ask    func() error
	}{
		"the list":                {"commerce", func() error { return asks("inventory") }},
		"a repository":            {"deployables", func() error { return asks("source") }},
		"where a repository goes": {"deployables", func() error { return asks("placement") }},
		"what is live":            {"deployables", func() error { return asks("section", "section", "release") }},
		"putting it off":          {"deployables", func() error { return asks("change", "section", "release", "operation", "pause") }},
		"the reviews":             {"commerce", func() error { return asks("section", "section", "reviews") }},
		"a decision on a review":  {"commerce", func() error { return asks("change", "section", "reviews", "operation", "removeReview") }},
	}
	for what, one := range all {
		if err := one.ask(); !errors.Is(err, memql.ErrNotLicensed) {
			t.Errorf("%s, with the core alone: %v", what, err)
		}
	}
	for _, bundle := range []string{"deployables", "commerce"} {
		license.Change(bundle)
		for what, one := range all {
			here := one.bundle == bundle || what == "the list"
			if err := one.ask(); errors.Is(err, memql.ErrNotLicensed) == here {
				t.Errorf("%s, with %s alone: %v", what, bundle, err)
			}
		}
	}
}
