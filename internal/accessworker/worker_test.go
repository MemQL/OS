package accessworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/internal/accessworker/fakeshop"
	"github.com/MemQL/OS/wholesale/access"
)

const theShop = "sample.myshopify.com"

// bench is a worker beside a fake store and the directory it shares with the
// instance.
type bench struct {
	*testing.T
	Settings
	shop *fakeshop.Shop
	now  time.Time
}

func newBench(t *testing.T) *bench {
	b := &bench{T: t, shop: fakeshop.New(theShop), now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	pin, ok := access.ParsePin("self/trade/" + theShop)
	if !ok {
		t.Fatal("the pin")
	}
	b.Settings = Settings{Credentials: filepath.Join(t.TempDir(), "pair"), Dir: filepath.Join(t.TempDir(), "access"), Pin: pin, Now: func() time.Time { return b.now }}
	if err := os.WriteFile(b.Credentials, []byte(`{"client_id":"fixture-app","client_secret":"`+fakeshop.Secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := access.Open(b.Dir); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bench) waits(checks ...access.Check) {
	b.Helper()
	if err := access.SaveWork(b.Dir, access.Work{Pin: b.Pin.String(), At: b.now, Checks: checks}); err != nil {
		b.Fatal(err)
	}
}

// passes runs one pass and wants these results in the file, and an error or none.
func (b *bench) passes(when, says string, want ...access.Result) {
	b.Helper()
	_, err := b.Pass(context.Background(), b.shop)
	if (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) {
		b.Fatalf("%s: the pass answered %v, want %q", when, err, says)
	}
	done, err := access.LoadDone(b.Dir, b.Pin)
	if err != nil || !slices.Equal(done.Results, want) {
		b.Fatalf("%s: the results are %+v, %v, want %+v", when, done.Results, err, want)
	}
	if len(b.shop.Other) > 0 {
		b.Fatalf("%s: it asked %v", when, b.shop.Other)
	}
}

func grant(position, email string) access.Check {
	return access.Check{Position: position, Change: access.Grant, Email: email}
}

// The tag is set once on the customer at that address, taken off that customer
// again, and nobody else's tags are touched.
func TestTheTagIsSetAndTakenAway(t *testing.T) {
	b := newBench(t)
	other := b.shop.Add("other@example.test", true, "vip")
	buyer := b.shop.Add("Ada@Example.test", true, "vip")
	b.passes("with nothing to do", "")
	if len(b.shop.Requests) != 0 {
		t.Fatalf("the store was asked %v for nothing", b.shop.Requests)
	}
	b.waits(grant("app-2", "ada@example.test"))
	verified := access.Result{Position: "app-2", Change: access.Grant, Customer: buyer.ID}
	b.passes("the approval", "", verified)
	asked := len(b.shop.Requests)
	b.passes("again", "", verified)
	if !slices.Equal(buyer.Tags, []string{"vip", access.Tag}) || !slices.Equal(other.Tags, []string{"vip"}) || len(b.shop.Requests) != asked {
		t.Fatalf("the tags are %v and %v after %v", buyer.Tags, other.Tags, b.shop.Requests)
	}
	// A removal is of the customer that had it, whatever address it has now.
	buyer.Email = "new@example.test"
	b.waits(access.Check{Position: "app-4", Change: access.Remove, Email: "ada@example.test", Customer: buyer.ID})
	gone := access.Result{Position: "app-4", Change: access.Remove, Customer: buyer.ID}
	b.passes("the removal", "", gone)
	if !slices.Equal(buyer.Tags, []string{"vip"}) {
		t.Fatalf("the tags are %v", buyer.Tags)
	}
	b.waits()
	b.passes("once the instance has the result", "")
}

func TestABuyerWhoNeverSignedIn(t *testing.T) {
	b := newBench(t)
	b.waits(grant("app-2", "new@example.test"), access.Check{Position: "gone-3", Change: access.Remove, Email: "nobody@example.test"})
	b.passes("the approval", "", access.Result{Position: "app-2", Change: access.Grant, Customer: "gid://shopify/Customer/1001"}, access.Result{Position: "gone-3", Change: access.Remove})
	if got := b.shop.Tagged(access.Tag); !slices.Equal(got, []string{"new@example.test"}) {
		t.Fatalf("tagged are %v", got)
	}
}

// An account that somebody opened at an address they never proved gets nothing.
func TestAnUnverifiedCustomerGetsNoPrices(t *testing.T) {
	b := newBench(t)
	c := b.shop.Add("ada@example.test", false)
	b.waits(grant("app-2", "ada@example.test"))
	b.passes("the approval", "", access.Result{Position: "app-2", Change: access.Grant, Customer: c.ID, Fault: access.FaultUnverified})
	if len(c.Tags) != 0 {
		t.Fatalf("the tags are %v", c.Tags)
	}
}

func TestTheStoreRefuses(t *testing.T) {
	b := newBench(t)
	c := b.shop.Add("ada@example.test", true)
	b.shop.Refuse = "WholesaleBegin"
	b.waits(grant("app-2", "ada@example.test"))
	b.passes("the tag", "", access.Result{Position: "app-2", Change: access.Grant, Customer: c.ID, Fault: access.FaultTag})
	b.shop.Refuse = "WholesaleNewBuyer"
	b.waits(grant("app-5", "odd@example.test"))
	b.passes("the customer", "", access.Result{Position: "app-5", Change: access.Grant, Fault: access.FaultCustomer})
}

// Whatever answer is lost, nothing is claimed, the next pass finishes the job, and
// one check that cannot be judged holds up no other.
func TestALostAnswerIsTriedAgain(t *testing.T) {
	for _, lost := range []string{"WholesaleBuyerAt", "WholesaleNewBuyer", "WholesaleBegin", "WholesaleBuyer"} {
		b := newBench(t)
		b.waits(grant("app-2", "new@example.test"))
		b.shop.Fail = lost
		b.passes(lost, "unavailable")
		b.shop.Fail = ""
		b.passes(lost+" again", "", access.Result{Position: "app-2", Change: access.Grant, Customer: "gid://shopify/Customer/1001"})
		if c := b.shop.Customers; len(c) != 1 || !slices.Equal(c["gid://shopify/Customer/1001"].Tags, []string{access.Tag}) {
			t.Fatalf("%s: the store holds %v", lost, c)
		}
	}
	b := newBench(t)
	b.shop.Add("ada@example.test", true, access.Tag)
	b.shop.Fail = "WholesaleNewBuyer"
	b.waits(grant("app-2", "new@example.test"), grant("app-3", "ada@example.test"))
	b.passes("the second", "unavailable", access.Result{Position: "app-3", Change: access.Grant, Customer: "gid://shopify/Customer/1001"})
}

// Nothing in a store is touched unless it is the one that is meant and of its
// kind, by a credential for customers alone.
func TestTheWrongStoreIsLeftAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*bench)
		says   string // "" when the pass has nothing to do
	}{
		"a live shop":        {func(b *bench) { b.shop.Live = true }, "live shop"},
		"a development shop": {func(b *bench) { b.Live = true }, "did not answer as the one"},
		"no right to write":  {func(b *bench) { b.shop.Scope = "read_customers" }, "no token"},
		"a right to more":    {func(b *bench) { b.shop.Scope = "write_customers,write_orders" }, "no token"},
		"another credential": {func(b *bench) {
			_ = os.WriteFile(b.Credentials, []byte(`{"client_id":"a","client_secret":"b"}`), 0o600)
		}, "no token"},
		"no credential":          {func(b *bench) { b.Credentials += "-none" }, "cannot be read"},
		"an old list":            {func(b *bench) { b.now = b.now.Add(access.Fresh + time.Second) }, ""},
		"another store's list":   {func(b *bench) { b.Pin.Store = "other" }, ""},
		"a directory of others":  {func(b *bench) { _ = os.Chmod(b.Dir, 0o755) }, "not a private one"},
		"a directory by a short": {func(b *bench) { b.Dir = "access" }, "not a private one"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.shop.Add("ada@example.test", true)
			b.waits(grant("app-2", "ada@example.test"))
			tc.change(b)
			done, err := b.Pass(context.Background(), b.shop)
			if done != 0 || (err == nil) != (tc.says == "") || err != nil && (!strings.Contains(err.Error(), tc.says) || strings.Contains(err.Error(), "ada@")) {
				t.Fatalf("it did %d and answered %v, want %q", done, err, tc.says)
			}
			if tagged := b.shop.Tagged(access.Tag); len(tagged) != 0 {
				t.Fatalf("tagged are %v", tagged)
			}
		})
	}
	b := newBench(t)
	b.shop.Add("ada@example.test", true)
	b.shop.Live, b.Live = true, true
	b.waits(grant("app-2", "ada@example.test"))
	b.passes("a live shop that is allowed", "", access.Result{Position: "app-2", Change: access.Grant, Customer: "gid://shopify/Customer/1001"})
}

func TestThePinIsWhole(t *testing.T) {
	for _, text := range []string{"", "self/trade", "self/trade/shop.example.test", "self//" + theShop, "self/../" + theShop, "self/trade/" + theShop + "/x"} {
		if _, ok := access.ParsePin(text); ok {
			t.Errorf("%q was taken", text)
		}
	}
}

// "Access denied" is the same answer tomorrow: it is the check's result, so that
// a person sees it failed, and not a check that is asked about for ever.
func TestAStoreThatDeniesTheAppFailsTheCheck(t *testing.T) {
	b := newBench(t)
	c := b.shop.Add("ada@example.test", true)
	b.shop.Deny = "WholesaleBuyerAt"
	b.waits(grant("app-2", "ada@example.test"))
	b.passes("the question", "", access.Result{Position: "app-2", Change: access.Grant, Fault: access.FaultDenied})
	b.shop.Deny = "WholesaleEnd"
	c.Tags = []string{access.Tag}
	b.waits(access.Check{Position: "app-4", Change: access.Remove, Email: "ada@example.test", Customer: c.ID})
	b.passes("the removal", "", access.Result{Position: "app-4", Change: access.Remove, Fault: access.FaultDenied})
}

// A recorded customer that is gone may have been merged into another, which kept
// its tag: the address is looked at before the removal is called done.
func TestARemovalFollowsAMergedCustomer(t *testing.T) {
	b := newBench(t)
	old := b.shop.Add("ada@example.test", true, access.Tag)
	kept := b.shop.Add("other@example.test", true, access.Tag)
	delete(b.shop.Customers, old.ID)
	kept.Email = "ada@example.test"
	b.waits(access.Check{Position: "app-4", Change: access.Remove, Email: "ada@example.test", Customer: old.ID})
	b.passes("the removal", "", access.Result{Position: "app-4", Change: access.Remove, Customer: kept.ID})
	if got := b.shop.Tagged(access.Tag); len(got) != 0 {
		t.Fatalf("tagged are %v", got)
	}
}

// "The address is taken" says the customer is there and the look-up does not show
// it yet: the check stays and is tried again.
func TestATakenAddressIsNoRefusal(t *testing.T) {
	b := newBench(t)
	c := b.shop.Add("ada@example.test", true)
	b.shop.Lags = true
	b.waits(grant("app-2", "ada@example.test"))
	b.passes("not seen yet", "not clear")
	b.shop.Lags = false
	b.passes("seen", "", access.Result{Position: "app-2", Change: access.Grant, Customer: c.ID})
}

// A store that says to slow down is asked nothing more in that pass, and the
// worker waits as long as it was told.
func TestAStoreThatSaysToWaitEndsThePass(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		wait   time.Duration
	}{"429": {429, 2 * time.Minute}, "THROTTLED": {200, 0}} {
		b := newBench(t)
		b.shop.Slow, b.shop.SlowStatus = "WholesaleBuyerAt", tc.status
		var checks []access.Check
		for i := range 50 {
			checks = append(checks, grant(fmt.Sprintf("app%d-2", i), fmt.Sprintf("a%d@example.test", i)))
		}
		b.waits(checks...)
		_, err := b.Pass(context.Background(), b.shop)
		var slow commerce.Throttled
		if !errors.As(err, &slow) || slow.Wait != tc.wait || rest(err) != max(half, tc.wait) {
			t.Errorf("%s: the pass answered %v", name, err)
		}
		if asked := len(slices.DeleteFunc(slices.Clone(b.shop.Requests), func(op string) bool { return op != "WholesaleBuyerAt" })); asked != 1 {
			t.Errorf("%s: it asked %d times", name, asked)
		}
	}
}

// A worker that can never work says so at its start, not at the first approval.
func TestAWrongSetUpIsSaidAtTheStart(t *testing.T) {
	for name, change := range map[string]func(*bench){
		"no credential":     func(b *bench) { b.Credentials += "-none" },
		"no right to write": func(b *bench) { b.shop.Scope = "read_customers" },
		"a live shop":       func(b *bench) { b.shop.Live = true },
	} {
		b := newBench(t)
		change(b)
		if err := b.Check(context.Background(), b.shop); err == nil {
			t.Errorf("%s: nothing is said", name)
		}
	}
	b := newBench(t)
	if err := b.Check(context.Background(), b.shop); err != nil {
		t.Errorf("a good set-up answered %v", err)
	}
}
