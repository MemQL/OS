package commerce

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/deployables" // whose websites and stores a report is of
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// The authorization behind a sales report records a read that failed, on the
// caller's own holder, and nothing for a refusal.
func TestASalesAuthorizationReadThatFailedIsRecorded(t *testing.T) {
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	const user = "v1:identity:user:u1"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	p := &provider{engine}
	ctx, failures := auth.ContextWithReadFailures(person)
	ctx = discovery.Asking(ctx)
	if _, _, err := p.authorizedReport(ctx, "a1", "s1", "production"); !errors.Is(err, memql.ErrCapabilityNotHeld) || failures.Err() == nil {
		t.Fatal("with no database the report answered", err, "and kept", failures.Err())
	}
	ctx, failures = auth.ContextWithReadFailures(context.Background())
	ctx = discovery.Asking(ctx)
	if _, _, err := p.authorizedReport(ctx, "a1", "s1", "production"); err == nil || failures.Err() != nil {
		t.Fatal("a caller with no session is refused, not failed", err, failures.Err())
	}
}

// aShop is an instance whose client has a shop, with sales that its person may see. The
// operations of a website run there.
func aShop(t *testing.T) (*memql.MemQLEngine, *provider) {
	t.Helper()
	in := discoverytest.AnAccount()
	account := "v1:accounts:account:" + in
	reader := sha256.Sum256([]byte(in + "/" + discoverytest.Person))
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", hex.EncodeToString(reader[:]))
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "")
	engine := discoverytest.Instance(t, auth.RoleDeveloper, false, "", append(discoverytest.Ticked(discoverytest.Person, "commerce/sales"),
		discoverytest.Row{Kind: "v1:accounts:account", ID: in, Fields: map[string]any{
			"name": "client", "status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person, "allowedApps": []string{"app:interface", "app:deployables"}}},
		discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
			"accountId": account, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "v1:deployables:store:store"}}},
		discoverytest.Row{Kind: "v1:deployables:store", ID: "store", Fields: map[string]any{"accountId": account, "domain": "example.myshopify.com"}})...)
	discoverytest.Plugin(t, engine, "packages")
	return engine, &provider{engine}
}

// When something that a report goes by could not be read, whoever asked for it is told
// that, and not that the report is not theirs to see.
func TestNobodyIsRefusedAReportForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNobodyIsRefusedAReportForWhatWasNotRead)
}

func testNobodyIsRefusedAReportForWhatWasNotRead(t *testing.T) {
	_, p := aShop(t)
	report := func(ctx context.Context) error {
		_, _, err := p.authorizedReport(ctx, discoverytest.AnAccount(), "shop", "production")
		return err
	}
	discoverytest.NeverRefused(t, "a report", discoverytest.CallIn(auth.RoleDeveloper, discoverytest.AnAccount(), nil), func(ctx context.Context) error {
		return discoverytest.Told(ctx, report)
	})
}

// watched is the sales' own provider, and notes whether a read was lost while it was asked.
type watched struct {
	*provider
	lost   func() bool
	behind bool
}

func (w *watched) CanReport(ctx context.Context, account, site, placement string) bool {
	before := w.lost()
	defer func() { w.behind = !before && w.lost() }()
	return w.provider.CanReport(ctx, account, site, placement)
}

// The page of a website comes also when whether its sales are theirs to see could not be
// read. It says so then, and does not pass over the sales as if there were none.
func TestAWebsiteComesWithoutTheSalesThatWereNotRead(t *testing.T) {
	discoverytest.BothWays(t, testAWebsiteComesWithoutTheSalesThatWereNotRead)
}

// sameButWhen reports whether two answers say the same, whenever each was made.
func sameButWhen(a, b map[string]any) bool {
	a, b = maps.Clone(a), maps.Clone(b)
	delete(a, "createdAt")
	delete(b, "createdAt")
	return reflect.DeepEqual(a, b)
}

func testAWebsiteComesWithoutTheSalesThatWereNotRead(t *testing.T) {
	engine, p := aShop(t)
	sales := &watched{provider: p}
	if err := engine.RegisterIntegration(sales); err != nil {
		t.Fatal(err)
	}
	// page is the website with one of its reads lost, by its number.
	page := func(number int64) (map[string]any, error) {
		var ctx context.Context
		ctx, sales.lost = discoverytest.LosingRead(discoverytest.CallIn(auth.RoleDeveloper, discoverytest.AnAccount(), nil), number)
		sales.behind = false
		return discoverytest.Builtin(ctx, engine, "deployableDetails", map[string]any{"accountId": discoverytest.AnAccount(), "siteId": "shop"})
	}
	whole, err := page(0)
	if err != nil || fmt.Sprint(whole["reportPlacements"]) != "[production]" || whole["reportUnread"] != nil {
		t.Fatalf("a shop whose sales are theirs to see: %v, %v", whole, err)
	}
	without := 0
	for number := int64(1); ; number++ {
		got, err := page(number)
		if !sales.lost() {
			break
		}
		// Where places decide, what somebody's groups are is read and decides nothing.
		if auth.PlacesDecide() && err == nil && sameButWhen(got, whole) {
			continue
		}
		if !sales.behind {
			if err == nil || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("with read %d lost, which is not behind the sales: %v, %v", number, got, err)
			}
			continue
		}
		without++
		// There the sales may still be theirs, and the page says that something was not read.
		if auth.PlacesDecide() && fmt.Sprint(got["reportPlacements"]) == "[production]" {
			delete(got, "reportPlacements")
		}
		if err != nil || got["reportPlacements"] != nil || got["reportUnread"] != true || !reflect.DeepEqual(got["sections"], whole["sections"]) {
			t.Errorf("with read %d lost, which is behind the sales: %v, %v", number, got, err)
		}
	}
	if without == 0 {
		t.Error("nothing is read for the sales")
	}
}

// The website's and the store's own rows, through the reads a report makes: a
// read that failed is recorded before it is answered as a refusal. An argument
// refused before any read records nothing.
func TestAReportStoreThatCouldNotBeReadIsRecorded(t *testing.T) {
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{engine}
	for _, c := range []struct {
		site   string
		failed bool
	}{{"s1", true}, {"not a site", false}} {
		ctx, failures := auth.ContextWithReadFailures(context.Background())
		ctx = discovery.Asking(ctx)
		_, _, err := p.reportTarget(ctx, "a1", c.site, "production")
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || (failures.Err() != nil) != c.failed {
			t.Errorf("site %q: %v, kept %v", c.site, err, failures.Err())
		}
	}
}
