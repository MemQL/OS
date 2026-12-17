package shopper

import (
	"fmt"
	"net/netip"
	"testing"
	"time"
)

var testClient = netip.MustParseAddr("203.0.113.7")

func TestReadsNeverSpendTheFormBudget(t *testing.T) {
	l := NewLimits(10, 240)
	now := time.Now()
	for i := 0; i < 240; i++ {
		if !l.AllowRead("site", testClient, now) {
			t.Fatalf("read %d was refused inside the read budget", i+1)
		}
	}
	if !l.AllowForm("site", testClient, now) {
		t.Fatal("spending the read budget spent the form budget")
	}
}

func TestFormsHaveTheirOwnBudget(t *testing.T) {
	l := NewLimits(10, 240)
	now := time.Now()
	for i := 0; i < 10; i++ {
		if !l.AllowForm("site", testClient, now) {
			t.Fatalf("form %d was refused inside the form budget", i+1)
		}
	}
	if l.AllowForm("site", testClient, now) {
		t.Fatal("the 11th form was allowed")
	}
	if !l.AllowRead("site", testClient, now) {
		t.Fatal("spending the form budget spent the read budget")
	}
}

func TestNoClientAddressIsOneSharedKey(t *testing.T) {
	l := NewLimits(2, 2)
	now := time.Now()
	var none netip.Addr
	if !l.AllowForm("site", none, now) || !l.AllowForm("site", none, now) {
		t.Fatal("the burst must be spendable")
	}
	if l.AllowForm("site", none, now) {
		t.Fatal("requests with no address must share one budget")
	}
	if !l.AllowForm("site", testClient, now) {
		t.Fatal("a request with an address must have its own budget")
	}
}

func TestLimitSettingsFallBackToTheDefaults(t *testing.T) {
	check := func(name string) {
		t.Helper()
		l := LimitsFromEnv()
		if l.forms.perMin != 10 || l.reads.perMin != 240 {
			t.Fatalf("%s: rates = %d and %d, want 10 and 240", name, l.forms.perMin, l.reads.perMin)
		}
		if got := maxBodyBytes(); got != 65536 {
			t.Fatalf("%s: cap = %d, want 65536", name, got)
		}
	}
	check("unset")
	for _, v := range []string{"0", "-1", "x"} {
		t.Setenv("MEMQL_SHOPPER_FORM_MAX_BYTES", v)
		t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", v)
		t.Setenv("MEMQL_SHOPPER_READ_RATE_PER_MINUTE", v)
		check(v)
	}
}

func TestLimitSettingsAreReadFromTheEnvironment(t *testing.T) {
	t.Setenv("MEMQL_SHOPPER_FORM_MAX_BYTES", "1000")
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "3")
	t.Setenv("MEMQL_SHOPPER_READ_RATE_PER_MINUTE", "7")
	l := LimitsFromEnv()
	if l.forms.perMin != 3 || l.reads.perMin != 7 || maxBodyBytes() != 1000 {
		t.Fatalf("settings not read: %d, %d, %d", l.forms.perMin, l.reads.perMin, maxBodyBytes())
	}
}

func TestTheRateLimitIsPerSite(t *testing.T) {
	b := newBucket(2)
	now := time.Now()
	if !b.allow("siteA|1.2.3.4", now) || !b.allow("siteA|1.2.3.4", now) {
		t.Fatal("the burst must be spendable")
	}
	if b.allow("siteA|1.2.3.4", now) {
		t.Fatal("the burst must be exhausted")
	}
	if !b.allow("siteB|1.2.3.4", now) {
		t.Fatal("a second site must have its own bucket")
	}
	if !b.allow("siteA|5.6.7.8", now) {
		t.Fatal("a second address must have its own bucket")
	}
	if !b.allow("siteA|1.2.3.4", now.Add(time.Minute)) {
		t.Fatal("the bucket must refill over a minute")
	}
}

// A spent budget has to stay spent through any number of other keys.
func TestAFloodOfNewAddressesLeavesASpentBudgetSpent(t *testing.T) {
	b := newBucket(2)
	now := time.Now()
	if !b.allow("site|spent", now) || !b.allow("site|spent", now) {
		t.Fatal("the burst must be spendable")
	}
	for i := 0; i <= 2*b.maxSize; i++ {
		b.allow(fmt.Sprintf("site|flood-%d", i), now)
	}
	if b.allow("site|spent", now) {
		t.Fatal("a flood of new addresses gave a spent budget a fresh burst")
	}
	if got := b.size(); got > b.maxSize {
		t.Fatalf("the bucket holds %d keys, past its bound of %d", got, b.maxSize)
	}
}

// A key is forgotten once its bucket has refilled.
func TestAKeyThatHasRefilledIsForgotten(t *testing.T) {
	b := newBucket(2)
	now := time.Now()
	for i := 0; i < b.maxSize; i++ {
		b.allow(fmt.Sprintf("site|old-%d", i), now)
	}
	later := now.Add(time.Minute)
	if !b.allow("site|newcomer", later) {
		t.Fatal("a new address was refused although every held key has refilled")
	}
	if got := b.size(); got != 1 {
		t.Fatalf("the bucket holds %d keys a minute later, want only the newcomer's", got)
	}
}

// At the bound, with every held key still spending, a new address waits.
func TestAtTheBoundANewAddressIsRefusedAndHeldOnesKeepTheirBudget(t *testing.T) {
	b := newBucket(2)
	now := time.Now()
	if !b.allow("site|held", now) {
		t.Fatal("the first request must be allowed")
	}
	for i := 1; i < b.maxSize; i++ {
		b.allow(fmt.Sprintf("site|flood-%d", i), now)
	}
	if b.allow("site|one-too-many", now.Add(time.Second)) {
		t.Fatal("a new address was admitted past the bound while every held key was still spending")
	}
	if !b.allow("site|held", now.Add(time.Second)) {
		t.Fatal("an address already held lost the budget it had left")
	}
}

// The pages' two budgets come from the environment: a positive integer, else
// 120 for a site and address and 10 for a link.
func TestThePageBudgetsComeFromTheEnvironment(t *testing.T) {
	now := time.Now()
	// allowed is how many times allow passes before it refuses, up to 1000.
	allowed := func(allow func() bool) int {
		n := 0
		for n < 1000 && allow() {
			n++
		}
		return n
	}
	check := func(name string, address, link int) {
		t.Helper()
		l := LimitsFromEnv()
		if got := allowed(func() bool { return l.AllowPage("site", testClient, now) }); got != address {
			t.Errorf("%s: an address passed %d times before its refusal, want %d", name, got, address)
		}
		if got := allowed(func() bool { return l.AllowPageToken("k", now) }); got != link {
			t.Errorf("%s: a link passed %d times before its refusal, want %d", name, got, link)
		}
	}
	check("unset", 120, 10)
	for _, v := range []string{"0", "-3", "x"} {
		t.Setenv("MEMQL_EMAIL_PAGE_RATE_PER_MINUTE", v)
		t.Setenv("MEMQL_EMAIL_PAGE_TOKEN_RATE_PER_MINUTE", v)
		check(v, 120, 10)
	}
	t.Setenv("MEMQL_EMAIL_PAGE_RATE_PER_MINUTE", "2")
	t.Setenv("MEMQL_EMAIL_PAGE_TOKEN_RATE_PER_MINUTE", "2")
	check("2", 2, 2)
}

// At its bound the link budget lets a new link pass, uncounted and not held,
// where every address budget refuses a new address: only the instance mints a
// link that verifies, and refusing one could refuse an unsubscribe. A held
// link past its budget is still refused.
func TestAtTheBoundANewLinkPasses(t *testing.T) {
	l := NewLimits(10, 240)
	now := time.Now()
	l.pageTokens.maxSize, l.pages.maxSize = 2, 2
	for i := 0; i < defaultPageTokenRate; i++ {
		if !l.AllowPageToken("held", now) {
			t.Fatalf("the link's request %d was refused inside its budget", i+1)
		}
	}
	if !l.AllowPageToken("second", now) {
		t.Fatal("a second link was refused below the bound")
	}
	for _, key := range []string{"third", "fourth", "third"} {
		if !l.AllowPageToken(key, now) {
			t.Fatalf("the new link %s was refused at the bound", key)
		}
	}
	if _, held := l.pageTokens.entries["third"]; held || l.pageTokens.size() != 2 {
		t.Fatalf("the bucket holds %d links, the third among them: %t; want the first two alone", l.pageTokens.size(), held)
	}
	if l.AllowPageToken("held", now) {
		t.Fatal("a held link past its budget passed at the bound")
	}
	first, second := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2")
	if !l.AllowPage("site", first, now) || !l.AllowPage("site", second, now) {
		t.Fatal("an address was refused below the bound")
	}
	if l.AllowPage("site", netip.MustParseAddr("203.0.113.3"), now) {
		t.Fatal("a third address passed at the bound")
	}
}

func TestBothBudgetsForgetIdleKeys(t *testing.T) {
	l := NewLimits(2, 2)
	now := time.Now()
	for i := 0; i < l.forms.maxSize; i++ {
		l.AllowForm(fmt.Sprintf("site-%d", i), testClient, now)
		l.AllowRead(fmt.Sprintf("site-%d", i), testClient, now)
	}
	later := now.Add(time.Minute)
	if !l.AllowForm("new", testClient, later) || !l.AllowRead("new", testClient, later) {
		t.Fatal("a new key was refused although every held key has refilled")
	}
	if l.forms.size() != 1 || l.reads.size() != 1 {
		t.Fatalf("held %d form keys and %d read keys, want 1 and 1", l.forms.size(), l.reads.size())
	}
}
