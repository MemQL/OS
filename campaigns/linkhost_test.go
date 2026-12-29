package campaigns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// linkhost_test.go -- campaignSetLinkHost: the host an organization's email
// links open on, accepted only where the sites node serves one of the
// organization's live sites, and checked again each time it is read.

// The link host's sentences, spelled out here so that a change of wording is a
// change of a test.
const (
	chooseLinkHostSentence = "Choose where this organization's email links open with os-deploy email-links."
	chooseAgainSentence    = " Choose the link host again with os-deploy email-links."
	linkHostBusySentence   = "Someone else is setting this organization's link host. Try again in a moment."
)

// sandboxHostSentence refuses a site's private sandbox host.
func sandboxHostSentence(host string) string {
	return host + " is a site's private sandbox. Email links open on the site's production hostname or one of its live custom domains."
}

// notServingSentence refuses a host that does not serve the site whose
// production hostname is siteHost.
func notServingSentence(host, siteHost string) string {
	return host + " does not serve the site " + siteHost + ". Use the site's production hostname or one of its live custom domains."
}

// heldEngine is a fakeEngine that also notes, of each statement, how many
// locks gate held as it ran.
type heldEngine struct {
	*fakeEngine
	gate  *holdLog
	notes sync.Mutex
	held  []heldStatement
}

// heldStatement is one statement and how many locks were held as it ran.
type heldStatement struct {
	statement string
	held      int
}

func (e *heldEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	_, held := e.gate.snapshot()
	e.notes.Lock()
	e.held = append(e.held, heldStatement{statement: statement, held: held})
	e.notes.Unlock()
	return e.fakeEngine.Execute(ctx, statement)
}

// heldFor is how many locks were held as each statement that starts with
// prefix ran, in order.
func (e *heldEngine) heldFor(prefix string) []int {
	e.notes.Lock()
	defer e.notes.Unlock()
	var held []int
	for _, s := range e.held {
		if strings.HasPrefix(s.statement, prefix) {
			held = append(held, s.held)
		}
	}
	return held
}

// linkHostWorld is a worker on the link host fixture (fakes_test.go), and what
// it did: the statements its engine ran, the locks it took and the hosts it
// asked the register about. self and client-b are active organizations; the
// caller may send in both and holds the set-up part in both.
type linkHostWorld struct {
	t      *testing.T
	w      *Worker
	engine *heldEngine
	gate   *holdLog
	asked  []string
}

func newLinkHostWorld(t *testing.T) *linkHostWorld {
	t.Helper()
	lw := &linkHostWorld{t: t, gate: &holdLog{}}
	lw.engine = &heldEngine{fakeEngine: &fakeEngine{answers: map[string]fakeAnswer{}}, gate: lw.gate}
	answerLinkHosts(t, lw.engine.fakeEngine)
	for _, account := range []string{"self", "client-b"} {
		lw.engine.answers[rendered(t, "query clientAccountById", map[string]any{"accountId": "v1:accounts:account:" + account})] =
			fakeAnswer{rows: []map[string]any{{"id": "v1:accounts:account:" + account, "status": "active"}}}
	}
	register := registerHolder(linkHostRegister())
	lw.w = &Worker{
		store: NewStore(lw.engine),
		capable: func(_ context.Context, account, verb, resource string) bool {
			return (account == "self" || account == "client-b") &&
				(verb == auth.VerbUpdate && resource == auth.ResourceData || verb == auth.VerbExecute && resource == setUpPart || verb == auth.VerbRead && resource == appResource)
		},
		hold: lw.gate.hold,
		holder: func(ctx context.Context, host string) (string, bool, error) {
			lw.asked = append(lw.asked, host)
			return register(ctx, host)
		},
	}
	return lw
}

// set runs campaignSetLinkHost as the owner, and answers its reply.
func (lw *linkHostWorld) set(account, site, hostname string) (map[string]any, error) {
	lw.t.Helper()
	nodes, err := lw.w.handleSetLinkHost(ownerCall(), map[string]any{"accountId": account, "siteId": site, "hostname": hostname}, 0)
	if err != nil {
		return nil, err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignLinkHostSet" || nodes[0].Concept != "integration:campaigns:campaignLinkHostSet" {
		lw.t.Fatalf("expected one campaignLinkHostSet node, got %+v", nodes)
	}
	var reply map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &reply); err != nil {
		lw.t.Fatalf("decoding the reply: %v", err)
	}
	return reply, nil
}

// linkHostReadsAsTheInstance fails the test unless every site, custom domain
// and link host read e was given ran as the instance's system:campaigns:links,
// fresh, with internal origin.
func linkHostReadsAsTheInstance(t *testing.T, e *fakeEngine) {
	t.Helper()
	for _, prefix := range []string{"query siteById", "query customDomainById", "query emailLinksForAccount"} {
		for _, read := range callsWithPrefix(e, prefix) {
			ac, _ := auth.AccessFromContext(read.ctx)
			fresh, internal := memql.FreshReadFromContext(read.ctx), auth.OriginFromContext(read.ctx).IsInternal()
			if ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:links" || !fresh || !internal {
				t.Errorf("%s ran as %+v, fresh %v, internal %v; want the instance's system:campaigns:links, fresh, with internal origin",
					read.statement, ac, fresh, internal)
			}
		}
	}
}

// linkHostReadFailures each make one read of the link host fail, as the
// node's failure: the stored host, the site, the custom domain, the register,
// or a node with no register at all. Each renders on the world's own test.
func linkHostReadFailures() map[string]func(*linkHostWorld) {
	failed := fakeAnswer{err: errors.New("storage unavailable at db-7")}
	return map[string]func(*linkHostWorld){
		"the link host": func(lw *linkHostWorld) {
			lw.engine.answers[rendered(lw.t, "query emailLinksForAccount", map[string]any{"accountId": "self"})] = failed
		},
		"the site": func(lw *linkHostWorld) {
			lw.engine.answers[rendered(lw.t, "query siteById", map[string]any{"siteId": "v1:deployables:site:s1"})] = failed
		},
		"the custom domain": func(lw *linkHostWorld) {
			lw.engine.answers[rendered(lw.t, "query customDomainById", map[string]any{"domainId": "v1:deployables:customDomain:d1"})] = failed
		},
		"the register": func(lw *linkHostWorld) {
			lw.w.holder = func(context.Context, string) (string, bool, error) {
				return "", false, errors.New("storage unavailable at db-7")
			}
		},
		"no register": func(lw *linkHostWorld) { lw.w.holder = nil },
	}
}

// TestLinkHostMustServeTheSite: a link host is accepted only where the sites
// node serves the organization's live site: at the site's production
// hostname, which the register holds for the site, or at a live custom domain
// of the site, which the register holds for the binding. It is written under
// the organization's lock, after the lock is checked, with the app's permit,
// as the owner: the host canonical, the site and the organization canonical,
// and the row's id the organization's bare one; the reply names them bare. A
// site's sandbox host, a custom domain being removed, another site's host, a
// name nobody holds and a name that is not a hostname are refused, each with
// its reason and its sentence, and so are another organization's site, a site
// nobody has and a draft; a refusal writes nothing. A name that is not a
// hostname is refused before the lock; the site is read before the register
// is asked. Every site, custom domain and link host read is the instance's. A
// failed read is the node's error, never a refusal, and writes nothing.
func TestLinkHostMustServeTheSite(t *testing.T) {
	discoverytest.BothWays(t, testLinkHostMustServeTheSite)
}

func testLinkHostMustServeTheSite(t *testing.T) {
	for _, tc := range []struct {
		name, account, site, hostname, stored string
	}{
		{"the site's production hostname", "self", "s1", "shop.example.test", "shop.example.test"},
		{"a live custom domain, as typed", "self", "s1", "WWW.Shop.Example.", "www.shop.example"},
		{"the organization and the site named canonically", "v1:accounts:account:self", "v1:deployables:site:s1", "shop.example.test", "shop.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			var verified []string
			lw.gate.verifying = func(_ context.Context, keys []string) { verified = append(verified, keys...) }
			reply, err := lw.set(tc.account, tc.site, tc.hostname)
			want := map[string]any{"reason": "ok", "accountId": "self", "siteId": "s1", "hostname": tc.stored, "saved": true}
			if err != nil || !reflect.DeepEqual(reply, want) {
				t.Fatalf("answered %v (%v), want %v", reply, err, want)
			}
			writes := callsWithPrefix(lw.engine.fakeEngine, "mutation ")
			if len(writes) != 1 {
				t.Fatalf("wrote %d times, want once", len(writes))
			}
			kind, name, args := parseRenderedCall(writes[0].statement)
			wantArgs := map[string]any{"emailLinksId": "self", "accountId": "v1:accounts:account:self", "siteId": "v1:deployables:site:s1", "hostname": tc.stored}
			if kind != "mutation" || name != "setEmailLinks" || !reflect.DeepEqual(args, wantArgs) {
				t.Errorf("wrote %s %s %v, want setEmailLinks %v", kind, name, args, wantArgs)
			}
			p, permitted := writes[0].ctx.Value(permitKey{}).(permit)
			ac, _ := auth.AccessFromContext(writes[0].ctx)
			internal := auth.OriginFromContext(writes[0].ctx).IsInternal()
			if !permitted || p != (permit{mutation: "setEmailLinks", id: "self", account: "self"}) || !internal || ac == nil || ac.UserId != "owner-1" || ac.Synthetic {
				t.Errorf("the write carried the permit %+v (%v), internal origin %v, as %+v; want the app's for setEmailLinks, self and self, as the owner",
					p, permitted, internal, ac)
			}
			if held := lw.engine.heldFor("mutation "); !slices.Equal(held, []int{1}) {
				t.Errorf("the write ran holding %v locks, want it under the lock", held)
			}
			if taken, held := lw.gate.snapshot(); !slices.Equal(taken, []string{"campaign-links:self"}) || held != 0 ||
				!slices.Equal(verified, []string{"campaign-links:self"}) {
				t.Errorf("the locks taken were %v, %d still held, and %v checked; want campaign-links:self, checked before the write and given back",
					taken, held, verified)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}

	// reached is how far a refused call went, in the order of the checks: 0,
	// refused before the lock; 1, under it, before the site was read; 2, after
	// the site was read, before the register was asked; 3, after it was.
	for _, tc := range []struct {
		name, site, hostname, reason, message string
		reached                               int
	}{
		{"a site's sandbox host", "s1", "test--shop.example.test", "sandbox_host", sandboxHostSentence("test--shop.example.test"), 1},
		{"a sandbox host, as typed", "s1", "TEST--Shop.Example.Test", "sandbox_host", sandboxHostSentence("test--shop.example.test"), 1},
		{"a custom domain being removed", "s1", "old.shop.example", "host_not_serving", notServingSentence("old.shop.example", "shop.example.test"), 3},
		{"another site's hostname", "s1", "other.example.test", "host_not_serving", notServingSentence("other.example.test", "shop.example.test"), 3},
		{"another site's custom domain", "s2", "www.shop.example", "host_not_serving", notServingSentence("www.shop.example", "other.example.test"), 3},
		{"a name nobody holds", "s1", "nowhere.example.test", "host_not_serving", notServingSentence("nowhere.example.test", "shop.example.test"), 3},
		{"a name held for the site, which carries another", "s1", "former.shop.example.test", "host_not_serving",
			notServingSentence("former.shop.example.test", "shop.example.test"), 3},
		{"a name held for a binding never written", "s1", "gone.shop.example", "host_not_serving", notServingSentence("gone.shop.example", "shop.example.test"), 3},
		{"a name held for a live binding of the site, which carries another", "s1", "alias.shop.example", "host_not_serving",
			notServingSentence("alias.shop.example", "shop.example.test"), 3},
		{"a name that is not a hostname", "s1", "not a host", "not_a_hostname", `"not a host" is not a hostname.`, 0},
		{"another organization's site", "s3", "b-shop.example.test", "site_unavailable", "This organization has no site s3.", 2},
		{"a site nobody has", "s9", "shop.example.test", "site_unavailable", "This organization has no site s9.", 2},
		{"a draft", "s4", "draft.example.test", "site_not_live", "The site draft.example.test is not live, so its email links would not open.", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			reply, err := lw.set("self", tc.site, tc.hostname)
			if err != nil || reply["reason"] != tc.reason || reply["message"] != tc.message || len(reply) != 2 {
				t.Fatalf("answered %v (%v), want %s: %q", reply, err, tc.reason, tc.message)
			}
			if writes := callsWithPrefix(lw.engine.fakeEngine, "mutation "); len(writes) != 0 {
				t.Errorf("a refused host wrote %d times", len(writes))
			}
			taken, held := lw.gate.snapshot()
			sites := callsWithPrefix(lw.engine.fakeEngine, "query siteById")
			if (len(taken) != 0) != (tc.reached >= 1) || held != 0 || (len(sites) != 0) != (tc.reached >= 2) || (len(lw.asked) != 0) != (tc.reached >= 3) {
				t.Errorf("the locks taken were %v, %d still held, the site read %d times and the register asked about %v; want the call to reach check %d",
					taken, held, len(sites), lw.asked, tc.reached)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}

	for name, fail := range linkHostReadFailures() {
		t.Run("a failed read of "+name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			fail(lw)
			reply, err := lw.set("self", "s1", "www.shop.example")
			if err == nil || reply != nil || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Fatalf("answered %v (%v), want the node's error", reply, err)
			}
			if writes := callsWithPrefix(lw.engine.fakeEngine, "mutation "); len(writes) != 0 {
				t.Errorf("a failed read wrote %d times", len(writes))
			}
			if _, held := lw.gate.snapshot(); held != 0 {
				t.Errorf("a failed read kept %d locks", held)
			}
		})
	}
}

// TestSettingTheSameHostAgainWritesNothing: with a stored link host, the same
// site and host again, in any spelling, answer saved false and write nothing;
// the stored row is read under the organization's lock, fresh, as the
// instance. A changed host is written between taking the lock and giving it
// back. A lock somebody else holds is a sentence, and a lock lost before the
// write is the node's error; neither writes, and the busy one reads nothing.
func TestSettingTheSameHostAgainWritesNothing(t *testing.T) {
	discoverytest.BothWays(t, testSettingTheSameHostAgainWritesNothing)
}

func testSettingTheSameHostAgainWritesNothing(t *testing.T) {
	for _, tc := range []struct{ name, site, hostname string }{
		{"as stored", "s1", "shop.example.test"},
		{"in another spelling", "v1:deployables:site:s1", "SHOP.example.test."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "shop.example.test")
			reply, err := lw.set("self", tc.site, tc.hostname)
			want := map[string]any{"reason": "ok", "accountId": "self", "siteId": "s1", "hostname": "shop.example.test", "saved": false}
			if err != nil || !reflect.DeepEqual(reply, want) {
				t.Fatalf("answered %v (%v), want %v", reply, err, want)
			}
			if writes := callsWithPrefix(lw.engine.fakeEngine, "mutation "); len(writes) != 0 {
				t.Errorf("the same host again wrote %d times", len(writes))
			}
			if held := lw.engine.heldFor("query emailLinksForAccount"); !slices.Equal(held, []int{1}) {
				t.Errorf("the stored host was read holding %v locks, want once, under the lock", held)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}

	// A host serves one site, but the stored row may name the site that had
	// the host when it was chosen.
	for _, tc := range []struct{ name, storedSite, site, hostname string }{
		{"a changed host", "s1", "s1", "www.shop.example"},
		{"another site", "s1", "s2", "other.example.test"},
		{"the same host, now another site's", "s2", "s1", "shop.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			answerEmailLinks(t, lw.engine.fakeEngine, "self", tc.storedSite, "shop.example.test")
			reply, err := lw.set("self", tc.site, tc.hostname)
			if err != nil || reply["saved"] != true || reply["siteId"] != tc.site || reply["hostname"] != tc.hostname {
				t.Fatalf("answered %v (%v), want %s on %s saved", reply, err, tc.hostname, tc.site)
			}
			writes := callsWithPrefix(lw.engine.fakeEngine, "mutation setEmailLinks(")
			if len(writes) != 1 {
				t.Fatalf("wrote %d times, want once", len(writes))
			}
			if _, _, args := parseRenderedCall(writes[0].statement); args["siteId"] != "v1:deployables:site:"+tc.site || args["hostname"] != tc.hostname {
				t.Errorf("wrote %v, want %s on %s", args, tc.hostname, tc.site)
			}
			if held := lw.engine.heldFor("mutation "); !slices.Equal(held, []int{1}) {
				t.Errorf("the write ran holding %v locks, want it under the lock", held)
			}
			if taken, held := lw.gate.snapshot(); !slices.Equal(taken, []string{"campaign-links:self"}) || held != 0 {
				t.Errorf("the locks taken were %v, %d still held; want campaign-links:self, given back", taken, held)
			}
		})
	}

	busy := newLinkHostWorld(t)
	busy.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
	_, err := busy.set("self", "s1", "shop.example.test")
	refusedAs(t, err, linkHostBusySentence)
	for _, prefix := range []string{"query siteById", "query customDomainById", "query emailLinksForAccount", "mutation "} {
		if calls := callsWithPrefix(busy.engine.fakeEngine, prefix); len(calls) != 0 {
			t.Errorf("a call that found the lock busy ran %d statements of %s", len(calls), prefix)
		}
	}
	if len(busy.asked) != 0 {
		t.Errorf("a call that found the lock busy asked the register about %v", busy.asked)
	}

	lost := newLinkHostWorld(t)
	lost.gate.lost = true
	reply, err := lost.set("self", "s1", "shop.example.test")
	if !errors.Is(err, memql.ErrWriteGateLost) || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) || reply != nil {
		t.Errorf("a lock lost before the write answered %v (%v), want the node's error", reply, err)
	}
	if writes := callsWithPrefix(lost.engine.fakeEngine, "mutation "); len(writes) != 0 {
		t.Errorf("a lock lost before the write wrote %d times", len(writes))
	}
	if _, held := lost.gate.snapshot(); held != 0 {
		t.Errorf("a lock lost before the write kept %d locks", held)
	}
}

// TestSetLinkHostNeedsSendAuthority: setting the link host needs the right to
// send in the organization and its set-up part there, each asked before any
// lock is taken and before any site, custom domain, register or link host is
// read; and an organization the caller may use: one filed away, one the caller
// cannot see and none at all are refused as requireOrganization refuses them.
func TestSetLinkHostNeedsSendAuthority(t *testing.T) {
	discoverytest.BothWays(t, testSetLinkHostNeedsSendAuthority)
}

func testSetLinkHostNeedsSendAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, account string
		capable       func(verb, resource string) bool // nil: as the world's
		status        string                           // self's status, when not active
		unseen        bool                             // the organization's account row is not answered
		want          error
	}{
		{"no right to send", "self", func(verb, resource string) bool { return verb == auth.VerbExecute && resource == setUpPart }, "", false, without(errNoSendAuthority, "see")},
		{"no set-up part", "self", func(verb, resource string) bool { return verb == auth.VerbUpdate && resource == auth.ResourceData }, "", false, errNoPart(setUpPart)},
		{"an organization filed away", "self", nil, "archived", false, errOrganizationClosed},
		{"an organization the caller cannot see", "client-b", nil, "", true, errOrganizationClosed},
		{"no organization", "", nil, "", false, errOrganizationClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			if auth.PlacesDecide() && tc.want == errNoPart(setUpPart) {
				tc.want = errNoPart(appResource + "/see") // they hold nothing there
			}
			if tc.capable != nil {
				lw.w.capable = func(_ context.Context, _, verb, resource string) bool { return tc.capable(verb, resource) }
			}
			if tc.status != "" {
				lw.engine.answers[rendered(t, "query clientAccountById", map[string]any{"accountId": "v1:accounts:account:self"})] =
					fakeAnswer{rows: []map[string]any{{"id": "v1:accounts:account:self", "status": tc.status}}}
			}
			if tc.unseen {
				delete(lw.engine.answers, rendered(t, "query clientAccountById", map[string]any{"accountId": "v1:accounts:account:" + tc.account}))
			}
			reply, err := lw.set(tc.account, "s1", "shop.example.test")
			if reply != nil || !errors.Is(err, tc.want) {
				t.Fatalf("answered %v (%v), want %q", reply, err, tc.want)
			}
			if tc.want == errOrganizationClosed {
				refusedAs(t, err, notAccessible)
			} else if !errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) {
				t.Errorf("%v is not told as a permission the caller does not hold", err)
			}
			if taken, _ := lw.gate.snapshot(); len(taken) != 0 {
				t.Errorf("a refused caller took the locks %v", taken)
			}
			for _, prefix := range []string{"query siteById", "query customDomainById", "query emailLinksForAccount", "mutation "} {
				if calls := callsWithPrefix(lw.engine.fakeEngine, prefix); len(calls) != 0 {
					t.Errorf("a refused caller ran %d statements of %s", len(calls), prefix)
				}
			}
			if len(lw.asked) != 0 {
				t.Errorf("a refused caller asked the register about %v", lw.asked)
			}
		})
	}
}

// TestALinkHostThatStopsServingIsNoHost: the link host is checked each time it
// is read, for an organization named either way. A stored host is the
// organization's while it serves the site; once its custom domain is being
// removed, or the site is no longer live, it is no host, and the sentence says
// why and says to choose it again, beside the row as it is stored. With no row
// the sentence says to choose one. The row, the site and the custom domain are
// read fresh as the instance. A failed read is the node's error, never a
// refusal, and so is a call for no organization.
func TestALinkHostThatStopsServingIsNoHost(t *testing.T) {
	stored := EmailLinks{ID: "self", AccountID: "self", SiteID: "s1", Hostname: "www.shop.example"}
	lw := newLinkHostWorld(t)
	answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "www.shop.example")
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		links, refused, err := lw.w.linkHost(ownerCall(), account)
		if err != nil || refused != "" || links != stored {
			t.Errorf("for %s, linkHost answered %+v, %q (%v), want %+v serving", account, links, refused, err, stored)
		}
	}
	linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)

	for _, tc := range []struct {
		name string
		row  map[string]any
		want string
	}{
		{"its custom domain being removed", linkHostDomain("d1", "s1", "self", "www.shop.example", "removing"),
			notServingSentence("www.shop.example", "shop.example.test") + chooseAgainSentence},
		{"its site no longer live", linkHostSite("s1", "self", "shop.example.test", "disabled"),
			"The site shop.example.test is not live, so its email links would not open." + chooseAgainSentence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "www.shop.example")
			answerLinkHostRows(t, lw.engine.fakeEngine, tc.row)
			links, refused, err := lw.w.linkHost(ownerCall(), "self")
			if err != nil || refused != tc.want || links != stored {
				t.Errorf("linkHost answered %+v, %q (%v), want %+v and %q", links, refused, err, stored, tc.want)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}

	empty := newLinkHostWorld(t)
	if links, refused, err := empty.w.linkHost(ownerCall(), "self"); err != nil || refused != chooseLinkHostSentence || links != (EmailLinks{}) {
		t.Errorf("with no row, linkHost answered %+v, %q (%v), want %q", links, refused, err, chooseLinkHostSentence)
	}
	for _, account := range []string{"", " "} {
		if links, refused, err := empty.w.linkHost(ownerCall(), account); err == nil || refused != "" || links != (EmailLinks{}) {
			t.Errorf("for the organization %q, linkHost answered %+v, %q (%v), want an error", account, links, refused, err)
		}
	}

	for name, fail := range linkHostReadFailures() {
		t.Run("a failed read of "+name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "www.shop.example")
			fail(lw)
			_, refused, err := lw.w.linkHost(ownerCall(), "self")
			if err == nil || refused != "" || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("linkHost answered %q (%v), want the node's error", refused, err)
			}
		})
	}
}
