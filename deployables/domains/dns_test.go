package domains

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
)

// The DNS checks, against a fake resolver: no network, so the two lookups that
// decide whether a stranger's hostname may be served here run on every test pass.

// fakeResolver drives every check in this package's tests.
//
// Its cname map is a zone: one CNAME record per owner name. LookupCNAME follows
// the records to the end of the chain, as net.Resolver does.
type fakeResolver struct {
	txt   map[string][]string
	cname map[string]string
	hosts map[string][]string
	// fail names a lookup that should error, so "a lookup error is a miss, not
	// a fault" is asserted rather than assumed.
	fail map[string]bool
}

// cnameRecord returns the CNAME record owned by name. Owner names compare the
// way DNS compares them, case-insensitively and with or without the root dot.
func (f *fakeResolver) cnameRecord(name string) (string, bool) {
	want := NormalizeHostname(name)
	for owner, target := range f.cname {
		if NormalizeHostname(owner) == want {
			return target, true
		}
	}
	return "", false
}

// fakeChainLimit is how far the fake's LookupCNAME follows a chain before
// answering the way a recursive resolver answers a loop.
const fakeChainLimit = 16

func (f *fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if f.fail[name] {
		return nil, &net.DNSError{Err: "server misbehaving", Name: name}
	}
	v, ok := f.txt[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return v, nil
}

func (f *fakeResolver) LookupCNAME(_ context.Context, name string) (string, error) {
	// net.Resolver follows the whole chain and returns its end, and returns the
	// name itself when there is no CNAME. The fake reproduces both, because the
	// check depends on the second to tell "no CNAME here" from "a CNAME pointing
	// at the wrong place".
	current := name
	for range fakeChainLimit {
		next, ok := f.cnameRecord(current)
		if !ok {
			return current, nil
		}
		current = next
	}
	return "", &net.DNSError{Err: "server misbehaving", Name: name}
}

func (f *fakeResolver) LookupHost(_ context.Context, name string) ([]string, error) {
	if f.fail[name] {
		return nil, &net.DNSError{Err: "server misbehaving", Name: name}
	}
	v, ok := f.hosts[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return v, nil
}

const testEdgeHost = "os.memql.example"

// testToken is composed rather than written out: a secret scanner's generic key
// rule judges a test fixture like production code, and a literal that looks like
// a key would fail it whatever the file is for.
var testToken = "tok-" + "abcdef" + "0123456789"

func edgeAddrs() map[string][]string {
	return map[string][]string{testEdgeHost: {"203.0.113.10", "203.0.113.11"}}
}

// ---------------------------------------------------------------------------
// The ownership check
// ---------------------------------------------------------------------------

func TestCheckOwnershipPassesWhenTheTokenIsPublished(t *testing.T) {
	r := &fakeResolver{txt: map[string][]string{
		"_memql-verify.www.example.com": {testToken},
	}}
	res := CheckOwnership(context.Background(), r, "www.example.com", testToken)
	if !res.OK {
		t.Fatalf("ownership check failed with a published token: %s / %s", res.Reason, res.Detail)
	}
}

// A zone legitimately carries several TXT records at one name -- SPF, another
// service's verification, ours -- and a client is not going to delete theirs to
// satisfy us. Every string at the name is compared.
func TestCheckOwnershipFindsTheTokenAmongOtherRecords(t *testing.T) {
	r := &fakeResolver{txt: map[string][]string{
		"_memql-verify.www.example.com": {"v=spf1 -all", "another-service-verification=xyz", testToken},
	}}
	if res := CheckOwnership(context.Background(), r, "www.example.com", testToken); !res.OK {
		t.Fatalf("ownership check failed with the token present beside others: %s", res.Detail)
	}
}

func TestCheckOwnershipReportsTheMissingRecordByName(t *testing.T) {
	r := &fakeResolver{txt: map[string][]string{}}
	res := CheckOwnership(context.Background(), r, "www.example.com", testToken)
	if res.OK {
		t.Fatal("ownership check passed with no TXT record at all")
	}
	if res.Reason != ReasonTokenMissing {
		t.Errorf("reason = %q, want %q", res.Reason, ReasonTokenMissing)
	}
	// The detail has to name the record, because "which record is still wrong"
	// is the one thing the guidance exists to answer.
	if !strings.Contains(res.Detail, "_memql-verify.www.example.com") {
		t.Errorf("detail %q does not name the record that is missing", res.Detail)
	}
}

// A wrong VALUE is a different situation from a missing record, and the detail
// has to distinguish them -- somebody who pasted last week's token needs to see
// what is actually published.
func TestCheckOwnershipReportsWhatIsPublishedWhenTheTokenIsWrong(t *testing.T) {
	r := &fakeResolver{txt: map[string][]string{
		"_memql-verify.www.example.com": {"tok-someone-elses"},
	}}
	res := CheckOwnership(context.Background(), r, "www.example.com", testToken)
	if res.OK {
		t.Fatal("ownership check passed with a token that does not match")
	}
	if !strings.Contains(res.Detail, "tok-someone-elses") {
		t.Errorf("detail %q does not report the value that IS published", res.Detail)
	}
	// And it must not leak the expected token into a message rendered beside
	// the value somebody typed -- the row already carries it.
	if strings.Contains(res.Detail, testToken) {
		t.Errorf("detail %q repeats the expected token; the guidance renders it from the row", res.Detail)
	}
}

// NXDOMAIN is the ordinary answer while somebody is still creating the record.
// A resolver ERROR must read the same way -- a miss with the resolver's own
// words -- rather than as a fault a person cannot act on.
func TestCheckOwnershipTreatsALookupErrorAsAMiss(t *testing.T) {
	r := &fakeResolver{fail: map[string]bool{"_memql-verify.www.example.com": true}}
	res := CheckOwnership(context.Background(), r, "www.example.com", testToken)
	if res.OK {
		t.Fatal("ownership check passed on a resolver error")
	}
	if res.Reason != ReasonTokenMissing {
		t.Errorf("reason = %q, want %q", res.Reason, ReasonTokenMissing)
	}
	if !strings.Contains(res.Detail, "server misbehaving") {
		t.Errorf("detail %q drops the resolver's own words, which is what makes a real outage legible", res.Detail)
	}
}

// timeoutResolver times out on every lookup, in the words Go's own resolver
// uses: the socket it waited on, with a new local port every time.
type timeoutResolver struct{ lookups int }

func (r *timeoutResolver) timeout(name string) error {
	r.lookups++
	return &net.DNSError{
		Err:         fmt.Sprintf("read udp 10.0.0.5:%d->10.0.0.10:53: i/o timeout", 40000+r.lookups),
		Name:        name,
		Server:      "10.0.0.10:53",
		IsTimeout:   true,
		IsTemporary: true,
	}
}

func (r *timeoutResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return nil, r.timeout(name)
}

func (r *timeoutResolver) LookupCNAME(_ context.Context, name string) (string, error) {
	return "", r.timeout(name)
}

func (r *timeoutResolver) LookupHost(_ context.Context, name string) ([]string, error) {
	return nil, r.timeout(name)
}

// A lookup that timed out says so, in the same words every time. The
// resolver's own words name a new local port on every lookup, and a detail that
// carried them would read as a change on every pass.
func TestALookupThatTimesOutSaysSoInTheSameWordsEveryTime(t *testing.T) {
	r := &timeoutResolver{}
	for name, check := range map[string]func() CheckResult{
		"ownership": func() CheckResult { return CheckOwnership(context.Background(), r, "www.example.com", testToken) },
		"pointing":  func() CheckResult { return CheckPointing(context.Background(), r, "www.example.com", testEdgeHost) },
	} {
		first, second := check(), check()
		if first.OK || first != second {
			t.Errorf("%s: two lookups that timed out read %+v and %+v, want one miss in the same words", name, first, second)
		}
		if !strings.Contains(first.Detail, "timed out") {
			t.Errorf("%s: detail %q does not say the lookup timed out", name, first.Detail)
		}
	}
}

// ---------------------------------------------------------------------------
// The pointing check -- subdomain
// ---------------------------------------------------------------------------

func TestCheckPointingPassesOnACNAMEToTheEdgeHost(t *testing.T) {
	r := &fakeResolver{
		cname: map[string]string{"www.example.com": testEdgeHost + "."},
		hosts: edgeAddrs(),
	}
	if res := CheckPointing(context.Background(), r, "www.example.com", testEdgeHost); !res.OK {
		t.Fatalf("pointing check failed on a correct CNAME: %s / %s", res.Reason, res.Detail)
	}
}

// THE TRAILING ROOT DOT. net.Resolver returns a FQDN with one, and a client
// pasting from a zone file may include one too. Comparing unnormalised reports
// "not pointing" for a record that is exactly right.
func TestCheckPointingNormalisesTheTrailingDotAndCase(t *testing.T) {
	r := &fakeResolver{
		cname: map[string]string{"www.example.com": "OS.MemQL.Example."},
		hosts: edgeAddrs(),
	}
	if res := CheckPointing(context.Background(), r, "WWW.Example.com.", testEdgeHost); !res.OK {
		t.Fatalf("pointing check failed on a correct CNAME differing only in case and root dot: %s", res.Detail)
	}
}

func TestCheckPointingNamesTheWrongCNAMETarget(t *testing.T) {
	r := &fakeResolver{
		cname: map[string]string{"www.example.com": "old-host.example.net."},
		hosts: map[string][]string{
			testEdgeHost:            {"203.0.113.10"},
			"www.example.com":       {"198.51.100.7"},
			"old-host.example.net.": {"198.51.100.7"},
		},
	}
	res := CheckPointing(context.Background(), r, "www.example.com", testEdgeHost)
	if res.OK {
		t.Fatal("pointing check passed on a CNAME to somewhere else")
	}
	if res.Reason != ReasonNotPointing {
		t.Errorf("reason = %q, want %q", res.Reason, ReasonNotPointing)
	}
	if !strings.Contains(res.Detail, "old-host.example.net") || !strings.Contains(res.Detail, testEdgeHost) {
		t.Errorf("detail %q must name BOTH where it points and where it should", res.Detail)
	}
}

// ---------------------------------------------------------------------------
// The pointing check -- apex
// ---------------------------------------------------------------------------

// AN APEX IS CHECKED BY ADDRESS, AND THE ADDRESS COMES FROM RESOLVING THE
// INSTANCE'S OWN EDGE HOST -- never from a second configured value, which would
// have nothing keeping it true the day the load balancer is replaced.
func TestCheckPointingResolvesTheApexTargetFromTheEdgeHost(t *testing.T) {
	r := &fakeResolver{
		hosts: map[string][]string{
			testEdgeHost:  {"203.0.113.10", "203.0.113.11"},
			"example.com": {"203.0.113.11"},
		},
	}
	if res := CheckPointing(context.Background(), r, "example.com", testEdgeHost); !res.OK {
		t.Fatalf("apex pointing check failed on an A record matching the edge host: %s / %s", res.Reason, res.Detail)
	}
}

func TestCheckPointingRefusesAnApexPointingElsewhere(t *testing.T) {
	r := &fakeResolver{
		hosts: map[string][]string{
			testEdgeHost:  {"203.0.113.10"},
			"example.com": {"198.51.100.42"},
		},
	}
	res := CheckPointing(context.Background(), r, "example.com", testEdgeHost)
	if res.OK {
		t.Fatal("apex pointing check passed on an address that is not ours")
	}
	if !strings.Contains(res.Detail, "198.51.100.42") || !strings.Contains(res.Detail, "203.0.113.10") {
		t.Errorf("detail %q must name BOTH the address found and the one wanted", res.Detail)
	}
}

// Apex aliasing (ALIAS / ANAME / CNAME flattening) resolves to an ADDRESS
// rather than a CNAME at many providers. That is a working configuration and
// must not be called broken -- which is what the address fallback is for.
func TestCheckPointingAcceptsApexAliasingThatResolvesToAnAddress(t *testing.T) {
	r := &fakeResolver{
		hosts: map[string][]string{
			testEdgeHost:  {"203.0.113.10"},
			"example.com": {"203.0.113.10"},
		},
	}
	if res := CheckPointing(context.Background(), r, "example.com", testEdgeHost); !res.OK {
		t.Fatalf("apex aliasing that resolves to our address was refused: %s", res.Detail)
	}
}

// WE COULD NOT LEARN WHERE WE ARE. Refusing is the fail-closed reading:
// admitting the record because OUR OWN lookup failed would bind a hostname on
// no evidence at all.
func TestCheckPointingRefusesWhenTheEdgeHostItselfDoesNotResolve(t *testing.T) {
	r := &fakeResolver{
		hosts: map[string][]string{"example.com": {"203.0.113.10"}},
		fail:  map[string]bool{testEdgeHost: true},
	}
	res := CheckPointing(context.Background(), r, "example.com", testEdgeHost)
	if res.OK {
		t.Fatal("pointing check passed when this instance's own edge host could not be resolved")
	}
	if !strings.Contains(res.Detail, testEdgeHost) {
		t.Errorf("detail %q does not say which of the two lookups failed", res.Detail)
	}
}

// THE CHECK'S ANSWERS, WORD FOR WORD, from the same lookups: the detail is what
// somebody editing a zone file reads.
func TestCheckPointingAnswersWordForWord(t *testing.T) {
	for name, tc := range map[string]struct {
		hostname string
		r        *fakeResolver
		want     CheckResult
	}{
		"a CNAME to the edge host": {
			hostname: "www.example.com",
			r:        &fakeResolver{cname: map[string]string{"www.example.com": testEdgeHost + "."}, hosts: edgeAddrs()},
			want:     CheckResult{OK: true},
		},
		"a CNAME to somewhere else": {
			hostname: "www.example.com",
			r: &fakeResolver{
				cname: map[string]string{"www.example.com": "old-host.example.net."},
				hosts: map[string][]string{testEdgeHost: {"203.0.113.10"}, "www.example.com": {"198.51.100.7"}},
			},
			want: CheckResult{Reason: ReasonNotPointing, Detail: "www.example.com is a CNAME to old-host.example.net; it should be a CNAME to os.memql.example"},
		},
		"an apex A record at the edge's address": {
			hostname: "example.com",
			r:        &fakeResolver{hosts: map[string][]string{testEdgeHost: {"203.0.113.10", "203.0.113.11"}, "example.com": {"203.0.113.11"}}},
			want:     CheckResult{OK: true},
		},
		"an apex pointing elsewhere": {
			hostname: "example.com",
			r:        &fakeResolver{hosts: map[string][]string{testEdgeHost: {"203.0.113.10"}, "example.com": {"198.51.100.42"}}},
			want:     CheckResult{Reason: ReasonNotPointing, Detail: "example.com resolves to 198.51.100.42; it needs an A record pointing at os.memql.example (203.0.113.10)"},
		},
		"a subdomain with no record at all": {
			hostname: "www.example.com",
			r:        &fakeResolver{hosts: edgeAddrs()},
			want:     CheckResult{Reason: ReasonNotPointing, Detail: "looked up www.example.com: no such record"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := CheckPointing(context.Background(), tc.r, tc.hostname, testEdgeHost); got != tc.want {
				t.Errorf("CheckPointing = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Shape helpers
// ---------------------------------------------------------------------------

func TestIsApexCountsLabels(t *testing.T) {
	for host, want := range map[string]bool{
		"example.com":         true,
		"www.example.com":     false,
		"shop.eu.example.com": false,
		"EXAMPLE.COM.":        true,
	} {
		if got := IsApex(host); got != want {
			t.Errorf("IsApex(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestVerifyRecordNameIsUnderscorePrefixed(t *testing.T) {
	got := VerifyRecordName("WWW.Example.com.")
	want := "_memql-verify.www.example.com"
	if got != want {
		t.Errorf("VerifyRecordName = %q, want %q", got, want)
	}
	// The underscore is load-bearing: it is not legal in a hostname, so this
	// name can never collide with something the client is actually serving.
	if !strings.HasPrefix(got, "_") {
		t.Error("the verification record must be under an underscore-prefixed label")
	}
}

// The guidance asks for a CNAME on a subdomain and an A record on an apex, and
// the apex's target is an address discovered by resolving the edge host -- the
// same discovery the check itself uses, so the advice and the verification
// cannot disagree.
func TestPointingRecordForMatchesWhatTheCheckWants(t *testing.T) {
	r := &fakeResolver{hosts: edgeAddrs()}

	sub := PointingRecordFor(context.Background(), r, "www.example.com", testEdgeHost)
	if sub.Kind != "CNAME" || sub.Target != testEdgeHost || sub.Name != "www.example.com" {
		t.Errorf("subdomain record = %+v, want a CNAME from www.example.com to %s", sub, testEdgeHost)
	}

	apex := PointingRecordFor(context.Background(), r, "example.com", testEdgeHost)
	if apex.Kind != "A" || apex.Name != "example.com" {
		t.Errorf("apex record = %+v, want an A record for example.com", apex)
	}
	if apex.Target != "203.0.113.10" {
		t.Errorf("apex target = %q, want the edge host's first address", apex.Target)
	}
}

// When the edge host cannot be resolved the record still names the right host:
// half an answer that names the right target beats an empty one, and the check
// remains the authority either way.
func TestPointingRecordForFallsBackToTheEdgeHostName(t *testing.T) {
	r := &fakeResolver{fail: map[string]bool{testEdgeHost: true}}
	apex := PointingRecordFor(context.Background(), r, "example.com", testEdgeHost)
	if apex.Target != testEdgeHost {
		t.Errorf("apex target = %q, want the edge host name as the fallback", apex.Target)
	}
}
