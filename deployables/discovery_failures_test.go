package deployables

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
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
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin, auth.RoleWriter} {
		for _, account := range []string{"self", discoverytest.Client} {
			e := discoverytest.Instance(t, role, false, "", discoverytest.Row{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{
				"accountId": "v1:accounts:account:" + account, "hostname": "www.example.test", "kind": "static", "status": "live"}})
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
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	const account = "v1:accounts:account:" + discoverytest.Client
	e := discoverytest.Instance(t, auth.RoleWriter, false, "",
		discoverytest.Row{Kind: "v1:accounts:account", ID: discoverytest.Client, Fields: map[string]any{
			"name": "client", "status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person, "allowedApps": []string{"app:interface", "app:deployables"}}},
		discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
			"accountId": account, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}})
	p := &publisher{engine: e, capable: e.OrganizationCapable}
	r := inventoryReader{moderator: discoverytest.Person, read: p.inventoryRead}
	call := discoverytest.CallIn(auth.RoleWriter, discoverytest.Client, nil)
	site, err := r.site(memql.ContextWithFreshRead(call), account, "shop")
	if err != nil {
		t.Fatal(err)
	}
	check := r.reviewWriteCheck(e, account, discoverytest.Person)
	discoverytest.NeverRefused(t, "a change to reviews", call, func(ctx context.Context) error { return check(ctx, site, "store", true) })
	if err := check(call, map[string]any{"id": "v1:deployables:site:gone"}, "store", true); !errors.Is(err, inventoryDenied) {
		t.Errorf("a change to the reviews of a website that is gone: %v", err)
	}
}

// reviewDB has one published review, and a policy that names the person as its
// approver. It answers a query by how that begins, and any other with no rows.
type reviewDB struct{ left [][]driver.Value }

var reviewRows = map[string][]driver.Value{
	"SELECT display,approver": {true, discoverytest.Person, "1"},
	"SELECT count(*)":         {int64(1), int64(0), int64(0)},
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
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	db := sql.OpenDB(reviewDB{})
	defer db.Close()
	site := map[string]any{"id": "v1:deployables:site:shop", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}
	for _, said := range []error{errors.New("the database is unreachable"), inventoryDenied} {
		r := inventoryReader{reviews: db, moderator: discoverytest.Person, can: func(string) bool { return true },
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
