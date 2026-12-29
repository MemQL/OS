package deployables

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

type unreadableEngine struct {
	memql.IntegrationEngineAccess
	err error
}

func (u unreadableEngine) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, u.err
}

type unreadableDB struct{ err error }

func (u unreadableDB) Connect(context.Context) (driver.Conn, error) { return nil, u.err }
func (unreadableDB) Driver() driver.Driver                          { return nil }

// noPolicyDB has no review policy row, and fails every other query.
type noPolicyDB struct{ err error }

func (d noPolicyDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (noPolicyDB) Driver() driver.Driver                          { return nil }
func (d noPolicyDB) Prepare(query string) (driver.Stmt, error) {
	if strings.HasPrefix(query, "SELECT display,approver") {
		return d, nil
	}
	return nil, d.err
}
func (noPolicyDB) Close() error                                { return nil }
func (noPolicyDB) Begin() (driver.Tx, error)                   { return nil, errors.New("no transactions") }
func (noPolicyDB) NumInput() int                               { return -1 }
func (noPolicyDB) Exec([]driver.Value) (driver.Result, error)  { return nil, errors.New("no writes") }
func (d noPolicyDB) Query([]driver.Value) (driver.Rows, error) { return d, nil }
func (noPolicyDB) Columns() []string                           { return []string{"display", "approver", "xmin"} }
func (noPolicyDB) Next([]driver.Value) error                   { return io.EOF }

// The reads a website's inspection goes through record a read that failed,
// whether the planner passes its error on, answers "denied" for it, or goes on
// without it. A refusal is not recorded.
func TestAWebsiteReadThatFailedIsRecorded(t *testing.T) {
	t.Setenv("MEMQL_SITE_ACCESS", "[]")
	broken := errors.New("the database is unreachable")
	const user = "v1:identity:user:source-owner"
	const acct = "v1:accounts:account:self"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": acct, "status": "live", "kind": "shopify_storefront",
		"binding": map[string]any{"storeId": "v1:deployables:store:t1"}}
	db := sql.OpenDB(noPolicyDB{broken})
	defer db.Close()
	all := func(string) bool { return true }
	for _, c := range []struct {
		name string
		ask  func(context.Context, error)
	}{
		{"a named read", func(ctx context.Context, err error) {
			(&publisher{engine: unreadableEngine{err: err}}).inventoryRead(ctx, "siteById", nil)
		}},
		{"a paged read", func(ctx context.Context, err error) {
			(&publisher{engine: unreadableEngine{err: err}}).historyPage(ctx, "v1:deployables:package:demo", "")
		}},
		{"the access codes", func(ctx context.Context, err error) {
			r := inventoryReader{can: all, access: &accessReader{
				policy: func(map[string]any) (*siteaccess.Policy, error) { return &siteaccess.Policy{}, nil },
				list:   func(context.Context, *siteaccess.Policy) (siteaccess.State, error) { return siteaccess.State{}, err },
			}}
			r.accessPage(ctx, &operationPage{}, site, "")
		}},
	} {
		for _, read := range []struct{ err, want error }{{broken, broken}, {memql.ErrCapabilityNotHeld, nil}} {
			ctx, failures := auth.ContextWithReadFailures(person)
			ctx = discovery.Asking(ctx)
			c.ask(ctx, read.err)
			if got := failures.Err(); !errors.Is(got, read.want) || (got == nil) != (read.want == nil) {
				t.Errorf("%s answering %v left %v", c.name, read.err, got)
			}
		}
	}
	r := inventoryReader{can: all, reviews: db}
	for name, selection := range map[string]string{"one review": "r1", "a logged decision": "decision.1"} {
		ctx, failures := auth.ContextWithReadFailures(person)
		ctx = discovery.Asking(ctx)
		r.productReviews(ctx, &operationPage{Section: "reviews"}, acct, site, selection, "", "")
		if !errors.Is(failures.Err(), broken) {
			t.Errorf("%s answered without keeping the failure: %v", name, failures.Err())
		}
	}
}

// A tracking page goes on without the notices it could not read; the failure
// is kept all the same.
func TestNoticesThatCouldNotBeReadAreRecorded(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	broken := errors.New("the database is unreachable")
	const pkg = "v1:deployables:package:demo"
	const acct = "v1:accounts:account:self"
	const user = "v1:identity:user:source-owner"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	site := map[string]any{"id": "v1:deployables:site:web", "status": "live", "packageId": pkg, "accountId": acct}
	source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": user, "accountId": acct,
		"createdAt": "2026-12-08T09:00:00Z", "repoUrl": "https://github.com/example/sample.git", "repoRef": "main"}
	r := inventoryReader{pipelineReader: true, can: func(string) bool { return true },
		read: func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, nil },
		notifications: func(context.Context, pipelines.SourceTracking) (pipelines.NotificationReview, error) {
			return pipelines.NotificationReview{}, broken
		}}
	ctx, failures := auth.ContextWithReadFailures(person)
	ctx = discovery.Asking(ctx)
	if _, err := r.sourceTracking(ctx, &operationPage{changes: map[string]operation{}}, site, source); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(failures.Err(), broken) {
		t.Fatal("the failure was dropped", failures.Err())
	}
}

// The list of websites, one website and its report are what an assistant can ask
// for. When one of its reads fails, or the time of its call runs out there, it is
// told so. It is not told that the websites are not its person's.
func TestNoWebsiteIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoWebsiteIsRefusedForWhatWasNotRead)
}

func testNoWebsiteIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin, auth.RoleWriter} {
		for _, account := range discoverytest.Accounts() {
			e := discoverytest.Instance(t, role, false, "", append(discoverytest.Ticked(discoverytest.Person, "deployables/see"), discoverytest.Row{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{
				"accountId": "v1:accounts:account:" + account, "hostname": "www.example.test", "kind": "static", "status": "live"}})...)
			p := &publisher{engine: e, capable: e.OrganizationCapable, health: func(context.Context, string, string, string, string) (map[string]any, error) {
				return map[string]any{"coverage": "test"}, nil
			}}
			assistant := discoverytest.AssistantIn(role, account)
			if role == auth.RoleWriter && account == discoverytest.Client {
				// What a client opens to its members is for the client to say.
				if _, err := p.inventoryCall("inventory")(assistant, map[string]any{"accountId": account}, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
					t.Errorf("a member of a client that opens no websites: %v", err)
				}
				continue
			}
			for op, args := range map[string]map[string]any{"inventory": {}, "details": {"siteId": "web"}, "health": {"siteId": "web", "metric": "visitors"}} {
				args["accountId"] = account
				discoverytest.NeverRefused(t, fmt.Sprintf("%s of %s in %s", op, role, account), assistant, func(ctx context.Context) error {
					_, err := p.inventoryCall(op)(ctx, args, 0)
					if err != nil && !discoverytest.TriesAgain(err) {
						t.Errorf("%s of %s in %s is not to be asked for again: %v", op, role, account, err)
					}
					return err
				})
			}
		}
	}
}

// Before a merchant's change to reviews is written, what they may do is read once
// more, and their website too. When a read fails there, or the time runs out, the
// change is not made, and they are not told that it was not theirs to make.
func TestNoReviewIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoReviewIsRefusedForWhatWasNotRead)
}

func testNoReviewIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	account := "v1:accounts:account:" + discoverytest.AnAccount()
	role := auth.RoleWriter
	if auth.PlacesDecide() { // where a Manager erases and exports, and no member does
		role = auth.RoleDeveloper
	}
	e := discoverytest.Instance(t, role, false, "", append([]discoverytest.Row(nil),
		discoverytest.Row{Kind: "v1:accounts:account", ID: discoverytest.AnAccount(), Fields: map[string]any{
			"name": "client", "status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person, "allowedApps": []string{"app:interface", "app:deployables"}}},
		discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
			"accountId": account, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}})...)
	p := &publisher{engine: e, capable: e.OrganizationCapable}
	r := inventoryReader{moderator: discoverytest.Person, read: p.inventoryRead}
	call := discoverytest.CallIn(role, discoverytest.AnAccount(), nil)
	site, err := r.site(memql.ContextWithFreshRead(call), account, "shop")
	if err != nil {
		t.Fatal(err)
	}
	check := r.reviewWriteCheck(e, account, discoverytest.Person)
	discoverytest.NeverRefused(t, "a change to reviews", call, func(ctx context.Context) error { return check(ctx, site, "store", true) })
	if err := check(call, map[string]any{"id": "v1:deployables:site:gone"}, "store", true); !errors.Is(err, inventoryDenied) {
		t.Errorf("a change to the reviews of a website that is gone: %v", err)
	}
	// Nor are they refused a page of reviews, whichever read of the database it is.
	kept := &changingDB{}
	db := sql.OpenDB(kept)
	defer db.Close()
	p.reviewDB = func() *sql.DB { return db }
	args := func(section, selection string) map[string]any {
		return map[string]any{"accountId": discoverytest.AnAccount(), "siteId": "shop", "section": section, "selection": selection}
	}
	for _, shown := range [][2]string{{"reviews", "r1"}, {"reviews", "decision.1"}, {"reviewSettings", ""}} {
		*kept = changingDB{}
		page, err := answer(call, p, "section", args(shown[0], shown[1]))
		if err != nil || kept.steps == 0 {
			t.Fatalf("%v: %v after %d reads", shown, err, kept.steps)
		}
		read := kept.steps
		for lose := 1; lose <= read; lose++ {
			*kept = changingDB{lose: lose}
			if _, err := answer(call, p, "section", args(shown[0], shown[1])); !errors.Is(err, errStep) || !discoverytest.TriesAgain(err) {
				t.Errorf("%v with read %d lost: %v", shown, lose, err)
			}
		}
		// A change reads the page first. After that, they hear what the change ended with.
		for _, operation := range map[string][]string{"reviews": {"removeReview.unrelated", "eraseReviewer"}, "reviewSettings": {"hideReviews", "exportReviews"}}[shown[0]] {
			change := args(shown[0], shown[1])
			change["operation"], change["revision"] = operation, page["revision"]
			*kept = changingDB{}
			if _, err := answer(call, p, "change", change); err != nil || kept.steps <= read {
				t.Fatalf("%s: %v after %d steps", operation, err, kept.steps)
			}
			for lose := kept.steps; lose > 0; lose-- {
				*kept = changingDB{lose: lose}
				if _, err := answer(call, p, "change", change); !errors.Is(err, errStep) || errors.Is(err, inventoryDenied) || discoverytest.TriesAgain(err) != (lose <= read) {
					t.Errorf("%s with step %d lost, after %d of the page: %v", operation, lose, read, err)
				}
			}
		}
	}
}

// A person lets anybody into a closed part of their website for ten minutes, through the
// operation that their page calls. When something could not be read before anything was
// written, they are told to try again. From the first step of the change on they hear what
// it ended with, whether or not something was kept. They never hear that the website is not
// theirs.
func TestNoAccessIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoAccessIsRefusedForWhatWasNotRead)
}

func testNoAccessIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	account := "v1:accounts:account:" + discoverytest.AnAccount()
	bound, err := json.Marshal([]siteaccess.Binding{{Account: account, Site: "v1:deployables:site:web", Package: "v1:deployables:package:desk", Deployable: "desk", Domain: "gatefixture"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEMQL_SITE_ACCESS", string(bound))
	// What a package brings with a website that has a closed part.
	dsl.RegisterTree("gatefixture", fstest.MapFS{
		"memql.toml":     {Data: []byte("memql = \"1.0\"\nedition = \"2026\"\n")},
		"concepts.memql": {Data: []byte("@rowAuthz(gatedQueries)\n@serverWritten\nconcept brief {\n siteId string!\n accessCodeId string!\n topic string!\n}")},
		"shapes.memql":   {Data: []byte("@row\nshape brief briefFull {\n row.id\n topic\n}")},
		"queries.memql": {Data: []byte(`@accessGate(deployable="desk", gate="reports")
@cache(0)
@serverOnly
query brief reports {
 args {
  siteId string!
  accessCodeId string!
 }
 filter row => row.siteId == args.siteId && row.accessCodeId == args.accessCodeId
 shape briefFull
}`)},
	})
	t.Cleanup(func() { dsl.UnregisterTree("gatefixture") })
	e := discoverytest.Instance(t, auth.RoleWriter, false, "", append(discoverytest.Ticked(discoverytest.Person, "deployables/see", "deployables/access"),
		discoverytest.Row{Kind: "v1:accounts:account", ID: discoverytest.AnAccount(), Fields: map[string]any{
			"name": "client", "status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person, "allowedApps": []string{"app:interface", "app:deployables"}}},
		discoverytest.Row{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{
			"accountId": account, "hostname": "www.example.test", "kind": "static", "status": "live",
			"packageId": "v1:deployables:package:desk", "packageDeployableName": "desk"}})...)
	kept := &changingDB{}
	db := sql.OpenDB(kept)
	defer db.Close()
	p := &publisher{engine: e, capable: e.OrganizationCapable, reviewDB: func() *sql.DB { return db }}
	call := discoverytest.CallIn(auth.RoleWriter, discoverytest.AnAccount(), nil)
	args := map[string]any{"accountId": discoverytest.AnAccount(), "siteId": "web", "section": "siteAccess", "selection": "gate-reports"}
	page, err := answer(call, p, "section", args)
	if err != nil {
		t.Fatal(err)
	}
	args["operation"], args["revision"], args["lifetimeKey"] = "issueGuest", page["revision"], "10"
	// let has the database's step that lose names fail, and none when it is 0.
	let := func(ctx context.Context, lose int) error {
		*kept = changingDB{lose: lose}
		_, err := answer(ctx, p, "change", args)
		if err != nil && !errors.Is(err, inventoryDenied) && discoverytest.TriesAgain(err) == kept.begun {
			t.Errorf("the change had begun: %v, and it ended with %v", kept.begun, err)
		}
		if kept.done != (err == nil) {
			t.Errorf("the pass was kept: %v, and it ended with %v", kept.done, err)
		}
		return err
	}
	discoverytest.NeverRefused(t, "a guest pass", call, func(ctx context.Context) error {
		return discoverytest.Told(ctx, func(ctx context.Context) error { return let(ctx, 0) })
	})
	if err := let(call, 0); err != nil || kept.steps != 8 {
		t.Fatalf("a guest pass took %d steps in the database: %v", kept.steps, err)
	}
	for lose := kept.steps; lose > 0; lose-- {
		if err := let(call, lose); !errors.Is(err, errStep) || errors.Is(err, inventoryDenied) {
			t.Errorf("with step %d lost: %v", lose, err)
		}
	}
	// What is not theirs to change still is not: the page that they read is an older one.
	args["revision"] = strings.Repeat("0", 64)
	if err := let(call, 0); !errors.Is(err, inventoryDenied) {
		t.Errorf("a change of an older page: %v", err)
	}
}

var errStep = errors.New("this step failed")

// changingDB is a reviewDB that keeps a change, and counts what it is asked for: its
// steps. The one that lose numbers fails, and none when lose is 0.
type changingDB struct {
	reviewDB
	steps, lose int
	begun, done bool
}

func (d *changingDB) step() error {
	if d.steps++; d.steps == d.lose {
		return errStep
	}
	return nil
}

func (d *changingDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *changingDB) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	d.begun = true
	return d, d.step()
}
func (d *changingDB) Commit() error {
	err := d.step()
	d.done = err == nil
	return err
}
func (*changingDB) Rollback() error { return nil }
func (d *changingDB) Prepare(query string) (driver.Stmt, error) {
	asked, err := d.reviewDB.Prepare(query)
	return changingStmt{asked, d}, err
}

type changingStmt struct {
	driver.Stmt
	db *changingDB
}

func (s changingStmt) Exec([]driver.Value) (driver.Result, error) {
	return driver.RowsAffected(1), s.db.step()
}
func (s changingStmt) Query(args []driver.Value) (driver.Rows, error) {
	if err := s.db.step(); err != nil {
		return nil, err
	}
	return s.Stmt.Query(args)
}

// reviewDB has one published review, and a policy that names the person as its
// approver. It answers a query by how that begins, and any other with no rows.
type reviewDB struct{ left [][]driver.Value }

var reviewRows = map[string][]driver.Value{
	"SELECT display,approver":            {true, discoverytest.Person, "1"},
	"SELECT count(*)":                    {int64(1), int64(0), int64(0)},
	"SELECT review_id FROM":              {"r1"},
	"SELECT COALESCE((SELECT xmin::text": {"1"},
	"SELECT line_digest FROM":            {"line"},
	// Nobody may open a closed part of a website yet.
	"SELECT revision,codes": {int64(0), []byte("[]"), []byte("{}")},
	"SELECT r.product": {"hat", "Title", "Text", "Writer", "published", int64(5), int64(1), int64(1),
		time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "", false, true},
}

func (d reviewDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (reviewDB) Driver() driver.Driver                          { return nil }
func (reviewDB) Prepare(query string) (driver.Stmt, error) {
	for begins, row := range reviewRows {
		if strings.HasPrefix(query, begins) {
			return &reviewDB{[][]driver.Value{row}}, nil
		}
	}
	return &reviewDB{}, nil
}
func (reviewDB) Close() error                                 { return nil }
func (reviewDB) Begin() (driver.Tx, error)                    { return nil, errors.New("no transactions") }
func (reviewDB) NumInput() int                                { return -1 }
func (reviewDB) Exec([]driver.Value) (driver.Result, error)   { return nil, errors.New("no writes") }
func (d *reviewDB) Query([]driver.Value) (driver.Rows, error) { return d, nil }
func (d *reviewDB) Columns() []string {
	if len(d.left) == 0 {
		return nil
	}
	return make([]string, len(d.left[0]))
}
func (d *reviewDB) Next(row []driver.Value) error {
	if len(d.left) == 0 {
		return io.EOF
	}
	copy(row, d.left[0])
	d.left = d.left[1:]
	return nil
}

// Each change that a page of reviews offers answers as the last check before it
// did. What could not be read there is no refusal.
func TestAChangeToReviewsSaysWhatItsLastCheckSaid(t *testing.T) {
	discoverytest.BothWays(t, testAChangeToReviewsSaysWhatItsLastCheckSaid)
}

func testAChangeToReviewsSaysWhatItsLastCheckSaid(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	db := sql.OpenDB(reviewDB{})
	defer db.Close()
	site := map[string]any{"id": "v1:deployables:site:shop", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}
	for _, said := range []error{errors.New("the database is unreachable"), inventoryDenied} {
		r := inventoryReader{reviews: db, moderator: discoverytest.Person, leads: true, can: func(string) bool { return true },
			recheckReview: func(context.Context, map[string]any, string, bool) error { return said }}
		page := func(section, id string) *operationPage {
			v := &operationPage{ID: "shop", Section: section, changes: map[string]operation{}}
			if _, err := r.productReviews(t.Context(), v, "v1:accounts:account:"+discoverytest.Client, site, id, "", ""); err != nil {
				t.Fatal(err)
			}
			return v
		}
		_, download := page("reviewSettings", "").download(t.Context())
		for what, err := range map[string]error{
			"the download of all":  download,
			"hiding all":           page("reviewSettings", "").moderate(t.Context(), "hideReviews"),
			"removing one":         page("reviews", "r1").moderate(t.Context(), "removeReview.unrelated"),
			"erasing who wrote it": page("reviews", "r1").moderate(t.Context(), "eraseReviewer"),
		} {
			if err != said {
				t.Errorf("%s said %v, and its last check %v", what, err, said)
			}
		}
	}
}
