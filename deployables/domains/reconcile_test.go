package domains

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The state machine, end to end, with no engine, no cluster and no network.
// The fake graph checks every operation and its args against the Store's
// vocabulary (store_test.go), so a write the engine would refuse fails here.

func fixedNow() time.Time { return time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC) }

func testConfig() Config {
	return Config{
		EdgeHost:     testEdgeHost,
		ACMEIssuer:   "example-issuer",
		Namespace:    "tenant",
		IngressClass: "nginx",
		Service:      "sites",
		Port:         8080,
		MaxPerSite:   5,
	}
}

func newTestReconciler(t *testing.T, g *fakeGraph, r Resolver, p Provisioner) *Reconciler {
	t.Helper()
	rec := NewReconciler(NewStore(g.call), testConfig(), r, p, nil, nil)
	rec.now = fixedNow
	return rec
}

func row(id, hostname, status string) map[string]any {
	return map[string]any{
		"id":       "v1:deployables:customDomain:" + id,
		"siteId":   "v1:deployables:site:site1",
		"hostname": hostname,
		"token":    testToken,
		"status":   status,
	}
}

// ran reports whether the named mutation was called.
func (f *fakeGraph) ran(name string) bool { return len(f.wrote(name)) > 0 }

// ===========================================================================
// THE NEVER-ISSUE PROOF
// ===========================================================================

// PASSING EXACTLY ONE CHECK MUST DISPATCH NOTHING. Both directions are pinned,
// because the two checks fail for different reasons and the bug would be
// invisible in whichever direction was untested: a domain that merely POINTS
// here must not be claimable by whoever asks for it first, and a domain whose
// owner published our token but has not pointed it at us has no certificate we
// could serve.
func TestOnlyTheOwnershipCheckPassingIssuesNothing(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusPendingDNS)}}
	res := &fakeResolver{
		txt: map[string][]string{"_memql-verify.www.example.com": {testToken}},
		// No CNAME and no address: the domain does not point here.
		hosts: edgeAddrs(),
	}
	prov := &recordingProvisioner{}
	rec := newTestReconciler(t, g, res, prov)

	if _, err := rec.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.binds) != 0 {
		t.Fatalf("the bind dispatched %d time(s) with only ONE of the two checks passing", len(prov.binds))
	}
	if g.ran("markCustomDomainVerified") {
		t.Fatal("the row was promoted to `issuing` with only the ownership check passing")
	}
	checks := g.wrote("recordCustomDomainCheck")
	if len(checks) == 0 {
		t.Fatal("the miss was not recorded at all -- the guidance would have nothing to show")
	}
	if checks[0]["failureReason"] != ReasonNotPointing {
		t.Errorf("the recorded reason is %v, not %q, so nobody can tell which record is wrong", checks[0]["failureReason"], ReasonNotPointing)
	}
}

func TestOnlyThePointingCheckPassingIssuesNothing(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusVerifying)}}
	res := &fakeResolver{
		// The domain points here, and NOBODY has proved they own it. This is
		// the dangerous half: "points at this instance" is a property many
		// unrelated clients share.
		txt:   map[string][]string{},
		cname: map[string]string{"www.example.com": testEdgeHost + "."},
		hosts: edgeAddrs(),
	}
	prov := &recordingProvisioner{}
	rec := newTestReconciler(t, g, res, prov)

	if _, err := rec.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.binds) != 0 {
		t.Fatalf("the bind dispatched %d time(s) for a domain nobody proved they own", len(prov.binds))
	}
	if g.ran("markCustomDomainVerified") {
		t.Fatal("the row was promoted to `issuing` with no ownership proof")
	}
	if checks := g.wrote("recordCustomDomainCheck"); len(checks) == 0 || checks[0]["failureReason"] != ReasonTokenMissing {
		t.Errorf("the recorded check %v does not name %q", checks, ReasonTokenMissing)
	}
}

// ===========================================================================
// The walk
// ===========================================================================

func TestBothChecksPassingPromotesToIssuingAndDispatchesNothingYet(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusVerifying)}}
	res := &fakeResolver{
		txt:   map[string][]string{"_memql-verify.www.example.com": {testToken}},
		cname: map[string]string{"www.example.com": testEdgeHost + "."},
		hosts: edgeAddrs(),
	}
	prov := &recordingProvisioner{}
	rec := newTestReconciler(t, g, res, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Verified != 1 {
		t.Fatalf("verified = %d, want 1", out.Verified)
	}
	if !g.ran("markCustomDomainVerified") {
		t.Fatal("both checks passed and the row was not promoted")
	}
	// ONE STATE PER PASS. The dispatch is driven by the ROW, not by a variable
	// in the function that just wrote it -- which is what lets two passes run
	// without both acting on a binding each had just promoted.
	if len(prov.binds) != 0 {
		t.Errorf("the bind dispatched in the SAME pass that promoted the row (%d time(s)); "+
			"the next pass reads the row and acts on it", len(prov.binds))
	}
}

func TestAnIssuingRowDispatchesTheBindAndGoesLiveOnlyWhenTheCertificateIsReady(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusIssuing)}}
	prov := &recordingProvisioner{out: Outcome{Applied: true, CertificateReady: true}}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.binds) != 1 {
		t.Fatalf("bind dispatched %d time(s), want 1", len(prov.binds))
	}
	if got := prov.binds[0]; got.Hostname != "www.example.com" || got.Issuer != "example-issuer" || got.Port != 8080 {
		t.Errorf("bind request = %+v, want the row's hostname and the configured issuer/backend", got)
	}
	if out.Issued != 1 || !g.ran("markCustomDomainLive") {
		t.Fatal("a Ready certificate did not take the row live")
	}
}

// APPLYING A CERTIFICATE IS NOT HOLDING ONE. A row whose objects are applied
// and whose certificate is still pending stays `issuing` with NO failure
// reason -- waiting for ACME is not something a person should go and fix.
func TestAnAppliedButNotReadyCertificateStaysIssuingWithNoFailureReason(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusIssuing)}}
	prov := &recordingProvisioner{out: Outcome{
		Applied: true,
		Note:    "Waiting for http-01 challenge propagation",
	}}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Issued != 0 || g.ran("markCustomDomainLive") {
		t.Fatal("the row went live on an apply, before the certificate was Ready")
	}
	if !g.ran("recordCustomDomainIssuingProgress") {
		t.Fatal("a pending certificate recorded nothing, so lastCheckedAt never moves and nobody can tell a slow order from a stuck sweep")
	}
	if g.ran("recordCustomDomainIssuanceFailure") {
		t.Fatal("waiting for ACME was recorded as a FAILURE; somebody would be told to fix a normal wait")
	}
}

// An instance with no ACME issuer refuses every pass, forever, and the row
// says so. It must stay `issuing` rather than walking backwards -- the DNS is
// verified, and re-running two lookups that already passed proves nothing while
// reading as losing ground.
func TestARefusedIssuanceKeepsTheRowIssuingAndRecordsTheTypedReason(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusIssuing)}}
	prov := &recordingProvisioner{out: Outcome{
		Reason: ReasonNoACMEIssuer,
		Detail: "this cluster declares no ACME issuer",
	}}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	if _, err := rec.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	failures := g.wrote("recordCustomDomainIssuanceFailure")
	if len(failures) == 0 {
		t.Fatal("a refusal recorded nothing")
	}
	if failures[0]["failureReason"] != ReasonNoACMEIssuer {
		t.Errorf("the typed reason %q did not reach the row: %v", ReasonNoACMEIssuer, failures[0])
	}
	if g.ran("recordCustomDomainCheck") {
		t.Error("a refused issuance walked the row back to `verifying`")
	}
}

func TestARemovingRowDispatchesTheUnbindAndClosesTheWalk(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusRemoving)}}
	prov := &recordingProvisioner{out: Outcome{Applied: true}}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.unbinds) != 1 {
		t.Fatalf("unbind dispatched %d time(s), want 1", len(prov.unbinds))
	}
	if out.Removed != 1 || !g.ran("markCustomDomainRemoved") {
		t.Fatal("the walk was not closed at `removed`")
	}
}

// ===========================================================================
// A REMOVAL ONLY EVER ENDS AT `removed`
// ===========================================================================

// verified is a row that reached `issuing` the only legitimate way, so its
// Ingress and Certificate may exist.
func verified(r map[string]any) map[string]any {
	r["verifiedAt"] = "2026-08-30T09:00:00Z"
	return r
}

// A failed unbind recorded through the ISSUANCE failure mutation, which stamps
// `status: "issuing"`, would write a binding somebody asked to take down back
// onto the certificate step, and the next pass would dispatch its BIND. Both
// failure shapes are pinned, because the provisioner has two: a refusal it
// names, and a Go error when it never ran.
func TestAFailedUnbindLeavesTheRowRemovingAndNeverWalksItBackToIssuing(t *testing.T) {
	for name, prov := range map[string]*recordingProvisioner{
		"a refusal the provisioner names": {out: Outcome{Reason: ReasonIssuanceFailed, Detail: "ingresses.networking.k8s.io is forbidden"}},
		"a provisioner that did not run":  {err: errors.New("no route to the API server")},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGraph{t: t, rows: []map[string]any{verified(row("d1", "www.example.com", StatusRemoving))}}
			rec := newTestReconciler(t, g, &fakeResolver{}, prov)

			out, err := rec.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(prov.unbinds) != 1 {
				t.Fatalf("unbind dispatched %d time(s), want 1", len(prov.unbinds))
			}
			if g.ran("recordCustomDomainIssuanceFailure") {
				t.Fatal("a failed REMOVAL was recorded as a failed ISSUANCE, which stamps the row `issuing` -- the next pass would bind a domain somebody asked to take down")
			}
			if !g.ran("recordCustomDomainRemovalFailure") {
				t.Fatal("the failed unbind reached no row at all, so a stuck removal would say nothing about why")
			}
			if out.Removed != 0 || g.ran("markCustomDomainRemoved") {
				t.Fatal("a binding whose objects may still be applied was closed as removed")
			}
			if len(prov.binds) != 0 {
				t.Fatal("a removal dispatched a bind")
			}
		})
	}
}

// ...and says so under a reason of its own, carrying the cluster's words.
func TestAFailedUnbindIsRecordedAsARemovalFailureWithWhatTheClusterSaid(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{verified(row("d1", "www.example.com", StatusRemoving))}}
	prov := &recordingProvisioner{out: Outcome{Reason: ReasonIssuanceFailed, Detail: "certificates.cert-manager.io is forbidden"}}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	if _, err := rec.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	failures := g.wrote("recordCustomDomainRemovalFailure")
	if len(failures) != 1 {
		t.Fatalf("recorded %d removal failure(s), want 1", len(failures))
	}
	if failures[0]["failureReason"] != "removal_failed" {
		t.Errorf("nothing is being issued on this path, so the row must not say issuance failed: %v", failures[0])
	}
	if detail, _ := failures[0]["failureDetail"].(string); !strings.Contains(detail, "certificates.cert-manager.io is forbidden") {
		t.Errorf("the cluster's own words did not reach the row: %v", failures[0])
	}
}

// CANCELLING A DOMAIN STILL WAITING FOR ITS DNS RECORDS is the ordinary
// removal. The bind is dispatched from `issuing` and nowhere else, and
// `issuing` is reached only through MarkVerified -- so a binding with no
// verifiedAt has no Ingress and no Certificate, and a cluster this node cannot
// reach must not hold it at `removing`, still claiming a hostname only
// `removed` frees.
func TestABindingThatWasNeverVerifiedIsRemovedEvenWhenTheClusterCannotBeReached(t *testing.T) {
	for name, prov := range map[string]*recordingProvisioner{
		"forbidden":   {out: Outcome{Reason: ReasonIssuanceFailed, Detail: "ingresses.networking.k8s.io is forbidden"}},
		"did not run": {err: errors.New("no route to the API server")},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusRemoving)}}
			rec := newTestReconciler(t, g, &fakeResolver{}, prov)

			out, err := rec.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			// STILL ATTEMPTED: it is idempotent, and it cleans up after a row
			// bound without ever verifying.
			if len(prov.unbinds) != 1 {
				t.Fatalf("unbind dispatched %d time(s), want 1", len(prov.unbinds))
			}
			if out.Removed != 1 || !g.ran("markCustomDomainRemoved") {
				t.Fatal("a binding with nothing provisioned was held at `removing` by a cluster it never touched")
			}
			if g.ran("recordCustomDomainRemovalFailure") || g.ran("recordCustomDomainIssuanceFailure") {
				t.Fatal("a removal that finished still recorded a failure")
			}
		})
	}
}

// The two settled statuses cost nothing. This is what makes a two-minute
// schedule affordable on an instance with a hundred bound domains.
func TestATerminalRowIsNotTouchedAtAll(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{
		row("d1", "www.example.com", StatusLive),
		row("d2", "old.example.com", StatusRemoved),
	}}
	prov := &recordingProvisioner{}
	res := &fakeResolver{}
	rec := newTestReconciler(t, g, res, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Checked != 0 {
		t.Errorf("checked = %d, want 0 -- `live` and `removed` are settled", out.Checked)
	}
	if len(g.mutations()) != 0 {
		t.Errorf("a settled row was written: %v", g.mutations())
	}
	if len(prov.binds)+len(prov.unbinds) != 0 {
		t.Error("a settled row dispatched a cluster operation")
	}
}

// ONE ROW'S FAILURE MUST NOT STOP THE PASS. A binding whose DNS provider is
// timing out cannot be allowed to set the pace for every other domain.
func TestOneRowsFailureDoesNotAbortThePass(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{
		row("d1", "broken.example.com", StatusIssuing),
		row("d2", "fine.example.com", StatusRemoving),
	}}
	prov := &failingBindProvisioner{}
	rec := newTestReconciler(t, g, &fakeResolver{}, prov)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run returned an error for a PER-ROW failure: %v", err)
	}
	if out.Checked != 2 {
		t.Errorf("checked = %d, want 2 -- the pass stopped early", out.Checked)
	}
	if out.Removed != 1 {
		t.Errorf("removed = %d, want 1 -- the second row was not reached", out.Removed)
	}
}

type failingBindProvisioner struct{}

func (failingBindProvisioner) Describe() string { return "failing bind (test)" }
func (failingBindProvisioner) Bind(_ context.Context, _ BindRequest) (Outcome, error) {
	return Outcome{Reason: ReasonIssuanceFailed, Detail: "the substrate is down"}, nil
}
func (failingBindProvisioner) Unbind(_ context.Context, _ BindRequest) (Outcome, error) {
	return Outcome{Applied: true}, nil
}

// ===========================================================================
// Releasing the hostname, and the pass itself
// ===========================================================================

// releaseLog records the order of the Store's operations and every release.
type releaseLog struct {
	events []string
	err    error
}

func (l *releaseLog) graph(t *testing.T, rows ...map[string]any) *fakeGraph {
	return &fakeGraph{t: t, rows: rows, fail: func(op string, _ map[string]any) error {
		l.events = append(l.events, op)
		return nil
	}}
}

func (l *releaseLog) release(_ context.Context, hostname, domainID string) error {
	l.events = append(l.events, "release "+hostname+" "+domainID)
	return l.err
}

func (l *releaseLog) released() []string {
	var out []string
	for _, e := range l.events {
		if strings.HasPrefix(e, "release ") {
			out = append(out, e)
		}
	}
	return out
}

func newLoggingReconciler(g *fakeGraph, p Provisioner, logs *strings.Builder, release func(context.Context, string, string) error) *Reconciler {
	logger := slog.New(slog.NewTextHandler(logs, nil))
	rec := NewReconciler(NewStore(g.call), testConfig(), &fakeResolver{}, p, logger, release)
	rec.now = fixedNow
	return rec
}

// The hostname is freed only once the row says removed, whichever way the
// removal finished, and with the hostname and the id exactly as the row has
// them.
func TestARemovedBindingReleasesItsHostnameAfterTheRowSaysRemoved(t *testing.T) {
	for name, tc := range map[string]struct {
		row  map[string]any
		prov *recordingProvisioner
	}{
		"its objects removed":          {verified(row("d1", "www.example.com", StatusRemoving)), &recordingProvisioner{out: Outcome{Applied: true}}},
		"never verified, cluster down": {row("d1", "www.example.com", StatusRemoving), &recordingProvisioner{err: errors.New("no route to the API server")}},
	} {
		t.Run(name, func(t *testing.T) {
			log := &releaseLog{}
			var logs strings.Builder
			rec := newLoggingReconciler(log.graph(t, tc.row), tc.prov, &logs, log.release)

			out, err := rec.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := []string{
				"query customDomainsToReconcile",
				"mutation markCustomDomainRemoved",
				"release www.example.com v1:deployables:customDomain:d1",
			}
			if !reflect.DeepEqual(log.events, want) {
				t.Errorf("events = %v, want %v", log.events, want)
			}
			if out != (PassResult{Checked: 1, Removed: 1}) {
				t.Errorf("pass = %+v, want one row checked and removed", out)
			}
		})
	}
}

// A release that fails is the row's failure, counted and logged, and the row
// stays removed: its cluster objects are gone and the walk is closed. It is
// also counted as removed, because it is; nothing walks it back.
func TestAFailedReleaseCountsTheRowAsFailedAndLeavesItRemoved(t *testing.T) {
	log := &releaseLog{err: errors.New("the register refused the release")}
	g := log.graph(t, verified(row("d1", "www.example.com", StatusRemoving)))
	var logs strings.Builder
	rec := newLoggingReconciler(g, &recordingProvisioner{out: Outcome{Applied: true}}, &logs, log.release)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run returned an error for a PER-ROW failure: %v", err)
	}
	if out != (PassResult{Checked: 1, Removed: 1, Failed: 1}) {
		t.Errorf("pass = %+v, want the row checked, removed and failed", out)
	}
	if got, want := g.mutations(), []string{"markCustomDomainRemoved"}; !reflect.DeepEqual(got, want) {
		t.Errorf("mutations = %v, want only %v -- the row stays removed", got, want)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "www.example.com") ||
		!strings.Contains(logs.String(), "the register refused the release") {
		t.Errorf("the failed release was not logged with the hostname and the cause:\n%s", logs.String())
	}
}

// Nothing is released unless the row was marked removed in this pass.
func TestNothingIsReleasedUnlessTheRowWasMarkedRemoved(t *testing.T) {
	ownershipAndPointing := &fakeResolver{
		txt:   map[string][]string{"_memql-verify.www.example.com": {testToken}},
		cname: map[string]string{"www.example.com": testEdgeHost + "."},
		hosts: edgeAddrs(),
	}
	for name, tc := range map[string]struct {
		row      map[string]any
		prov     *recordingProvisioner
		failMark bool
	}{
		"an unbind refused":        {verified(row("d1", "www.example.com", StatusRemoving)), &recordingProvisioner{out: Outcome{Reason: ReasonRemovalFailed, Detail: "forbidden"}}, false},
		"the removed mark refused": {verified(row("d1", "www.example.com", StatusRemoving)), &recordingProvisioner{out: Outcome{Applied: true}}, true},
		"a binding going live":     {row("d1", "www.example.com", StatusIssuing), &recordingProvisioner{out: Outcome{Applied: true, CertificateReady: true}}, false},
		"a binding verified":       {row("d1", "www.example.com", StatusVerifying), &recordingProvisioner{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			log := &releaseLog{}
			g := &fakeGraph{t: t, rows: []map[string]any{tc.row}, fail: func(op string, _ map[string]any) error {
				if tc.failMark && op == "mutation markCustomDomainRemoved" {
					return errors.New("refused by row authorization")
				}
				return nil
			}}
			rec := NewReconciler(NewStore(g.call), testConfig(), ownershipAndPointing, tc.prov, nil, log.release)
			rec.now = fixedNow
			out, err := rec.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(log.released()) != 0 {
				t.Errorf("released %v for a row that was not marked removed", log.released())
			}
			if tc.failMark && (out.Failed != 1 || out.Removed != 0) {
				t.Errorf("pass = %+v, want the row failed and not removed", out)
			}
		})
	}
}

// A write the store refuses fails that row alone: it is counted and logged,
// and the next row is still walked.
func TestAStoreFailureOnOneRowDoesNotStopThePass(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{
		row("d1", "broken.example.com", StatusIssuing),
		row("d2", "fine.example.com", StatusRemoving),
	}, fail: func(op string, _ map[string]any) error {
		if op == "mutation markCustomDomainLive" {
			return errors.New("refused by row authorization")
		}
		return nil
	}}
	var logs strings.Builder
	rec := newLoggingReconciler(g, &recordingProvisioner{out: Outcome{Applied: true, CertificateReady: true}}, &logs, nil)

	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run returned an error for a PER-ROW failure: %v", err)
	}
	if out != (PassResult{Checked: 2, Removed: 1, Failed: 1}) {
		t.Errorf("pass = %+v, want both rows checked, the second removed and the first failed", out)
	}
	if !strings.Contains(logs.String(), "broken.example.com") || !strings.Contains(logs.String(), "refused by row authorization") {
		t.Errorf("the failed row was not logged with its hostname and the cause:\n%s", logs.String())
	}
}

// A pass that cannot read its bindings did nothing, and says so.
func TestAPassThatCannotReadItsBindingsReturnsTheError(t *testing.T) {
	cause := errors.New("the app is not reachable")
	g := &fakeGraph{t: t, fail: func(string, map[string]any) error { return cause }}
	prov := &recordingProvisioner{}
	out, err := newTestReconciler(t, g, &fakeResolver{}, prov).Run(context.Background())
	if !errors.Is(err, cause) {
		t.Errorf("Run error = %v, want it to wrap %v", err, cause)
	}
	if out != (PassResult{}) || len(g.mutations()) != 0 || len(prov.binds)+len(prov.unbinds) != 0 {
		t.Errorf("a pass with no bindings read did something: %+v, %v", out, g.mutations())
	}
}

// A pass stopped while it runs touches no further row: at shutdown, the lookups
// and writes of every remaining row would fail on the stopped context, and
// those failures would land on the rows as if they were about the domains.
func TestAStoppedPassTouchesNoFurtherRow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &fakeGraph{t: t, rows: []map[string]any{
		row("d1", "first.example.com", StatusIssuing),
		row("d2", "second.example.com", StatusRemoving),
		row("d3", "third.example.com", StatusVerifying),
	}}
	prov := &cancellingProvisioner{cancel: cancel}
	out, err := newTestReconciler(t, g, &fakeResolver{}, prov).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Run error = %v, want the context's", err)
	}
	if prov.unbinds != 0 || out.Checked != 1 {
		t.Errorf("after the pass was stopped, %d unbind(s) ran and %d row(s) were checked; want 0 and 1", prov.unbinds, out.Checked)
	}
	if got, want := g.mutations(), []string{"markCustomDomainLive"}; !reflect.DeepEqual(got, want) {
		t.Errorf("mutations = %v, want only the first row's %v", got, want)
	}
}

// cancellingProvisioner stops the pass from inside the first bind.
type cancellingProvisioner struct {
	cancel  context.CancelFunc
	unbinds int
}

func (p *cancellingProvisioner) Describe() string { return "cancelling (test)" }
func (p *cancellingProvisioner) Bind(context.Context, BindRequest) (Outcome, error) {
	p.cancel()
	return Outcome{Applied: true, CertificateReady: true}, nil
}
func (p *cancellingProvisioner) Unbind(context.Context, BindRequest) (Outcome, error) {
	p.unbinds++
	return Outcome{Applied: true}, nil
}

// The request names the row as the row has it, and routes to the configured
// Service, on the configured class, in the configured namespace.
func TestTheBindRequestCarriesTheRowAndTheConfiguredRoute(t *testing.T) {
	cfg := Config{EdgeHost: testEdgeHost, ACMEIssuer: "example-issuer", Namespace: "other-ns", IngressClass: "internal", Service: "sites-canary", Port: 9090}
	want := BindRequest{
		Hostname:     "www.example.com",
		DomainID:     "v1:deployables:customDomain:d1",
		SiteID:       "v1:deployables:site:site1",
		Namespace:    "other-ns",
		Issuer:       "example-issuer",
		IngressClass: "internal",
		Service:      "sites-canary",
		Port:         9090,
	}
	for _, status := range []string{StatusIssuing, StatusRemoving} {
		g := &fakeGraph{t: t, rows: []map[string]any{verified(row("d1", "www.example.com", status))}}
		prov := &recordingProvisioner{out: Outcome{Applied: true}}
		rec := NewReconciler(NewStore(g.call), cfg, &fakeResolver{}, prov, nil, nil)
		rec.now = fixedNow
		if _, err := rec.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		for _, got := range append(prov.binds, prov.unbinds...) {
			if got != want {
				t.Errorf("%s: request = %+v, want %+v", status, got, want)
			}
		}
		if len(prov.binds)+len(prov.unbinds) != 1 {
			t.Errorf("%s: %d dispatch(es), want 1", status, len(prov.binds)+len(prov.unbinds))
		}
	}
}

// With no resolver the sweep uses the system's, and with no provisioner every
// bind is refused with the reason, recorded on the row: a missing collaborator
// never panics a pass.
func TestAReconcilerWithNoResolverOrProvisionerStillWalks(t *testing.T) {
	g := &fakeGraph{t: t, rows: []map[string]any{row("d1", "www.example.com", StatusIssuing)}}
	rec := NewReconciler(NewStore(g.call), testConfig(), nil, nil, nil, nil)
	if _, ok := rec.resolver.(*SystemResolver); !ok {
		t.Errorf("resolver = %T, want the system resolver", rec.resolver)
	}
	out, err := rec.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	failures := g.wrote("recordCustomDomainIssuanceFailure")
	if out.Failed != 0 || len(failures) != 1 || failures[0]["failureReason"] != ReasonIssuanceFailed {
		t.Errorf("pass = %+v, failures = %v; want the bind refused and recorded", out, failures)
	}
}

// ===========================================================================
// A BINDING THAT WAITS STORES ONE VERSION, NOT ONE A PASS
// ===========================================================================

// sweepTwice runs two passes two minutes apart, the schedule's interval. The
// graph should keep what each pass wrote. between, when set, runs between the
// passes: what changed in DNS or in the cluster meanwhile.
func sweepTwice(t *testing.T, g *fakeGraph, res Resolver, prov Provisioner, between func()) {
	t.Helper()
	clock := fixedNow()
	rec := NewReconciler(NewStore(g.call), testConfig(), res, prov, nil, nil)
	rec.now = func() time.Time { return clock }
	for pass := 1; pass <= 2; pass++ {
		if pass == 2 {
			clock = clock.Add(2 * time.Minute)
			if between != nil {
				between()
			}
		}
		if _, err := rec.Run(context.Background()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}
}

// The schedule runs every two minutes, and a binding can wait days for its DNS
// records or its certificate. The engine keeps every write as a new version of
// the row, so a sweep that wrote on every pass stored 720 versions a day of a
// binding in which only lastCheckedAt moved. Every way a binding waits is
// pinned: two passes in which nothing but the time changes store exactly one
// version of the row.
func TestTwoPassesThatSeeNothingNewStoreOneVersion(t *testing.T) {
	ownedNotPointing := &fakeResolver{
		txt:   map[string][]string{"_memql-verify.www.example.com": {testToken}},
		hosts: edgeAddrs(),
	}
	for name, tc := range map[string]struct {
		row  map[string]any
		res  Resolver
		prov Provisioner
	}{
		"no ownership record yet": {row("d1", "www.example.com", StatusPendingDNS),
			&fakeResolver{hosts: edgeAddrs()}, &recordingProvisioner{}},
		"an ownership record with another value": {row("d1", "www.example.com", StatusPendingDNS),
			&fakeResolver{txt: map[string][]string{"_memql-verify.www.example.com": {"tok-someone-elses"}}, hosts: edgeAddrs()}, &recordingProvisioner{}},
		"a hostname not pointing here yet": {row("d1", "www.example.com", StatusVerifying),
			ownedNotPointing, &recordingProvisioner{}},
		"lookups that time out": {row("d1", "www.example.com", StatusPendingDNS),
			&timeoutResolver{}, &recordingProvisioner{}},
		"a certificate not Ready yet": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Note: "Waiting for http-01 challenge propagation"}}},
		"no ACME issuer": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Reason: ReasonNoACMEIssuer, Detail: "this cluster declares no ACME issuer"}}},
		"a route the cluster refuses": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Reason: ReasonIssuanceFailed, Detail: "ingresses.networking.k8s.io is forbidden"}}},
		// The row gives text back trimmed; what the pass saw is compared the
		// same way.
		"a refusal ending in a newline": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Reason: ReasonIssuanceFailed, Detail: "ingresses.networking.k8s.io is forbidden\n"}}},
		"a provisioner that cannot run": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{err: errors.New("no route to the API server")}},
		"a removal the cluster refuses": {verified(row("d1", "www.example.com", StatusRemoving)),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Reason: ReasonRemovalFailed, Detail: "certificates.cert-manager.io is forbidden"}}},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGraph{t: t, rows: []map[string]any{tc.row}, keep: true}
			sweepTwice(t, g, tc.res, tc.prov, nil)
			if got := g.stored("v1:deployables:customDomain:d1"); got != 1 {
				t.Errorf("two passes that saw the same thing stored %d versions of the row, want 1: %v", got, g.mutations())
			}
		})
	}
}

// A pass that sees anything new still stores it: a new status, a new reason, a
// new answer from DNS, a certificate or a route that moved. In each case the
// world changes between two passes, and each pass stores a version.
func TestAPassThatSeesSomethingNewStoresAVersion(t *testing.T) {
	const txt = "_memql-verify.www.example.com"
	for name, tc := range map[string]struct {
		row     map[string]any
		res     *fakeResolver
		prov    *recordingProvisioner
		between func(*fakeResolver, *recordingProvisioner)
	}{
		"another value in the ownership record": {row("d1", "www.example.com", StatusPendingDNS),
			&fakeResolver{txt: map[string][]string{txt: {"tok-someone-elses"}}, hosts: edgeAddrs()}, &recordingProvisioner{},
			func(r *fakeResolver, _ *recordingProvisioner) {
				r.txt[txt] = []string{"tok-someone-elses", "tok-another"}
			}},
		"the ownership record found, the hostname not pointing": {row("d1", "www.example.com", StatusPendingDNS),
			&fakeResolver{txt: map[string][]string{}, hosts: edgeAddrs()}, &recordingProvisioner{},
			func(r *fakeResolver, _ *recordingProvisioner) { r.txt[txt] = []string{testToken} }},
		"the hostname resolving to another address": {row("d1", "www.example.com", StatusVerifying),
			&fakeResolver{txt: map[string][]string{txt: {testToken}}, hosts: map[string][]string{testEdgeHost: {"203.0.113.10"}, "www.example.com": {"198.51.100.1"}}}, &recordingProvisioner{},
			func(r *fakeResolver, _ *recordingProvisioner) { r.hosts["www.example.com"] = []string{"198.51.100.2"} }},
		"both checks passing": {row("d1", "www.example.com", StatusVerifying),
			&fakeResolver{txt: map[string][]string{txt: {testToken}}, cname: map[string]string{}, hosts: edgeAddrs()}, &recordingProvisioner{},
			func(r *fakeResolver, _ *recordingProvisioner) { r.cname["www.example.com"] = testEdgeHost + "." }},
		"the certificate's own message moving on": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Note: "Issuing certificate as Secret does not exist"}},
			func(_ *fakeResolver, p *recordingProvisioner) {
				p.out.Note = "Waiting for http-01 challenge propagation"
			}},
		"the route refused after the certificate was applied": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Note: "Waiting for http-01 challenge propagation"}},
			func(_ *fakeResolver, p *recordingProvisioner) {
				p.out = Outcome{Applied: true, Reason: ReasonIssuanceFailed, Detail: "ingresses.networking.k8s.io is forbidden"}
			}},
		"another reason in the same words": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Reason: ReasonNoACMEIssuer, Detail: "refused"}},
			func(_ *fakeResolver, p *recordingProvisioner) { p.out.Reason = ReasonIssuanceFailed }},
		"the certificate Ready": {row("d1", "www.example.com", StatusIssuing),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Applied: true, Note: "Waiting for http-01 challenge propagation"}},
			func(_ *fakeResolver, p *recordingProvisioner) { p.out = Outcome{Applied: true, CertificateReady: true} }},
		"the cluster refusing the removal in other words": {verified(row("d1", "www.example.com", StatusRemoving)),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Reason: ReasonRemovalFailed, Detail: "certificates.cert-manager.io is forbidden"}},
			func(_ *fakeResolver, p *recordingProvisioner) {
				p.out.Detail = "the server could not find the requested resource"
			}},
		"the removal going through": {verified(row("d1", "www.example.com", StatusRemoving)),
			&fakeResolver{}, &recordingProvisioner{out: Outcome{Reason: ReasonRemovalFailed, Detail: "certificates.cert-manager.io is forbidden"}},
			func(_ *fakeResolver, p *recordingProvisioner) { p.out = Outcome{Applied: true} }},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGraph{t: t, rows: []map[string]any{tc.row}, keep: true}
			sweepTwice(t, g, tc.res, tc.prov, func() { tc.between(tc.res, tc.prov) })
			if got := g.stored("v1:deployables:customDomain:d1"); got != 2 {
				t.Errorf("two passes that saw different things stored %d versions of the row, want 2: %v", got, g.mutations())
			}
		})
	}
}

// The status is part of what a pass saw: a binding still pending_dns moves to
// verifying even when it already carries the reason and the detail this pass
// finds, as no binding createCustomDomain wrote does.
func TestAPassThatMovesOnlyTheStatusStillWrites(t *testing.T) {
	r := row("d1", "www.example.com", StatusPendingDNS)
	r["failureReason"] = ReasonTokenMissing
	r["failureDetail"] = "looked up TXT _memql-verify.www.example.com: no such record"
	r["lastCheckedAt"] = "2026-09-01T11:58:00Z"
	g := &fakeGraph{t: t, rows: []map[string]any{r}}
	if _, err := newTestReconciler(t, g, &fakeResolver{hosts: edgeAddrs()}, &recordingProvisioner{}).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := g.mutations(); !reflect.DeepEqual(got, []string{"recordCustomDomainCheck"}) {
		t.Errorf("mutations = %v, want the move to verifying", got)
	}
}

// lastCheckedAt still tells a binding that waits from a sweep that stopped. A
// pass that sees nothing new writes it again once it is an hour old, so a
// binding that waits stores one version an hour, and a lastCheckedAt more than
// an hour old means nothing has looked at the binding since.
func TestAPassThatSeesNothingNewWritesOnceTheLastCheckIsAnHourOld(t *testing.T) {
	const detail = "looked up TXT _memql-verify.www.example.com: no such record"
	for name, tc := range map[string]struct {
		checked string
		writes  bool
	}{
		"checked two minutes ago": {"2026-09-01T11:58:00Z", false},
		"checked 59 minutes ago":  {"2026-09-01T11:01:00Z", false},
		"checked an hour ago":     {"2026-09-01T11:00:00Z", true},
		"checked a day ago":       {"2026-08-31T12:00:00Z", true},
		"never checked":           {"", true},
		// A stamp from a clock ahead of this one would otherwise hold the
		// write back until this clock caught up with it.
		"checked in the future": {"2026-09-01T12:30:00Z", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := row("d1", "www.example.com", StatusVerifying)
			r["failureReason"], r["failureDetail"], r["lastCheckedAt"] = ReasonTokenMissing, detail, tc.checked
			g := &fakeGraph{t: t, rows: []map[string]any{r}}
			if _, err := newTestReconciler(t, g, &fakeResolver{hosts: edgeAddrs()}, &recordingProvisioner{}).Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := []map[string]any(nil)
			if tc.writes {
				want = []map[string]any{{
					"domainId":      "v1:deployables:customDomain:d1",
					"failureReason": ReasonTokenMissing,
					"failureDetail": detail,
					"lastCheckedAt": "2026-09-01T12:00:00Z",
				}}
			}
			if got := g.wrote("recordCustomDomainCheck"); !reflect.DeepEqual(got, want) || len(g.mutations()) != len(want) {
				t.Errorf("wrote %v (all mutations %v), want %v", got, g.mutations(), want)
			}
		})
	}
}

// reversingResolver answers as its fakeResolver does, with every list of
// answers reversed while reversed is set: what a resolver that rotates its
// records does from one lookup to the next.
type reversingResolver struct {
	fakeResolver
	reversed bool
}

func (r *reversingResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	v, err := r.fakeResolver.LookupTXT(ctx, name)
	return r.order(v), err
}

func (r *reversingResolver) LookupHost(ctx context.Context, name string) ([]string, error) {
	v, err := r.fakeResolver.LookupHost(ctx, name)
	return r.order(v), err
}

func (r *reversingResolver) order(v []string) []string {
	if !r.reversed {
		return v
	}
	out := slices.Clone(v)
	slices.Reverse(out)
	return out
}

// The same answers in another order are not a change. A resolver may rotate
// the records it returns on every lookup, and a detail that listed them as
// they came would store a version on every pass that drew a new order.
func TestTheSameAnswersInAnotherOrderAreNotAChange(t *testing.T) {
	for name, tc := range map[string]struct {
		hostname string
		res      *reversingResolver
	}{
		"ownership records with other values": {"www.example.com", &reversingResolver{fakeResolver: fakeResolver{
			txt:   map[string][]string{"_memql-verify.www.example.com": {"tok-one", "tok-two", "tok-three"}},
			hosts: edgeAddrs(),
		}}},
		"addresses that are not this instance's": {"example.com", &reversingResolver{fakeResolver: fakeResolver{
			txt:   map[string][]string{"_memql-verify.example.com": {testToken}},
			hosts: map[string][]string{testEdgeHost: {"203.0.113.10", "203.0.113.11"}, "example.com": {"198.51.100.1", "198.51.100.2"}},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGraph{t: t, rows: []map[string]any{row("d1", tc.hostname, StatusVerifying)}, keep: true}
			sweepTwice(t, g, tc.res, &recordingProvisioner{}, func() { tc.res.reversed = true })
			if got := g.stored("v1:deployables:customDomain:d1"); got != 1 {
				t.Errorf("the same answers in another order stored %d versions of the row, want 1: %v", got, g.wrote("recordCustomDomainCheck"))
			}
		})
	}
}
