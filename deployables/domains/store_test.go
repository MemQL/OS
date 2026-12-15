package domains

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// fakeGraph answers the Store's operations from a fixture and records every
// operation with its args. Like the engine, it refuses an operation it does not
// know, args it does not take and a datetime that is not RFC 3339 UTC, so a
// write that would be refused fails here rather than at the first real pass.
type fakeGraph struct {
	t     *testing.T
	rows  []map[string]any
	calls []graphCall
	// fail, when set, decides whether an operation fails.
	fail func(op string, args map[string]any) error
	// keep, when set, writes each mutation into the row it names, as the
	// engine would, so the next pass reads what the last one wrote.
	keep bool
}

type graphCall struct {
	ctx  context.Context
	op   string
	args map[string]any
	// refused is set when fail refused the call, which then stored nothing.
	refused bool
}

// graphOperations are the operations the Store may call, with the args each
// takes.
var graphOperations = map[string][]string{
	"query customDomainsToReconcile":             {},
	"mutation createCustomDomain":                {"domainId", "siteId", "hostname", "token"},
	"mutation recordCustomDomainCheck":           {"domainId", "failureReason", "failureDetail", "lastCheckedAt"},
	"mutation markCustomDomainVerified":          {"domainId", "verifiedAt", "lastCheckedAt"},
	"mutation recordCustomDomainIssuanceFailure": {"domainId", "failureReason", "failureDetail", "lastCheckedAt"},
	"mutation recordCustomDomainIssuingProgress": {"domainId", "note", "lastCheckedAt"},
	"mutation markCustomDomainLive":              {"domainId", "issuedAt", "lastCheckedAt"},
	"mutation recordCustomDomainRemovalFailure":  {"domainId", "failureReason", "failureDetail", "lastCheckedAt"},
	"mutation markCustomDomainRemoved":           {"domainId", "removedAt", "lastCheckedAt"},
}

func (f *fakeGraph) call(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	f.calls = append(f.calls, graphCall{ctx: ctx, op: op, args: args})
	want, known := graphOperations[op]
	if !known {
		f.t.Errorf("the Store called %q, which is not one of its operations", op)
	}
	var got []string
	for key, value := range args {
		got = append(got, key)
		if _, ok := value.(string); !ok {
			f.t.Errorf("%s: %s is %T, want a string", op, key, value)
		}
		if s, _ := value.(string); strings.HasSuffix(key, "At") {
			if at, err := time.Parse(time.RFC3339, s); err != nil || at.Location() != time.UTC {
				f.t.Errorf("%s: %s = %q, want an RFC 3339 UTC time", op, key, s)
			}
		}
	}
	sort.Strings(got)
	sorted := append([]string(nil), want...)
	sort.Strings(sorted)
	if known && !reflect.DeepEqual(got, sorted) && !(len(got) == 0 && len(sorted) == 0) {
		f.t.Errorf("%s was called with %v, want %v", op, got, sorted)
	}
	if f.fail != nil {
		if err := f.fail(op, args); err != nil {
			f.calls[len(f.calls)-1].refused = true
			return nil, err
		}
	}
	if strings.HasPrefix(op, "query ") {
		return f.rows, nil
	}
	if f.keep {
		f.apply(op, args)
	}
	return nil, nil
}

// sweepStamps is what each of the sweep's mutations stamps besides its args, as
// deployables/mutations.memql declares it.
var sweepStamps = map[string]map[string]any{
	"mutation recordCustomDomainCheck":           {"status": StatusVerifying},
	"mutation markCustomDomainVerified":          {"status": StatusIssuing, "failureReason": "", "failureDetail": ""},
	"mutation recordCustomDomainIssuanceFailure": {"status": StatusIssuing},
	"mutation recordCustomDomainIssuingProgress": {"status": StatusIssuing, "failureReason": ""},
	"mutation markCustomDomainLive":              {"status": StatusLive, "failureReason": "", "failureDetail": ""},
	"mutation recordCustomDomainRemovalFailure":  {"status": StatusRemoving},
	"mutation markCustomDomainRemoved":           {"status": StatusRemoved, "failureReason": "", "failureDetail": ""},
}

// apply writes one of the sweep's mutations into the row it names.
func (f *fakeGraph) apply(op string, args map[string]any) {
	stamps, ok := sweepStamps[op]
	if !ok {
		f.t.Errorf("%s is not one of the sweep's writes", op)
		return
	}
	for _, r := range f.rows {
		if r["id"] != args["domainId"] {
			continue
		}
		for key, value := range args {
			switch key {
			case "domainId":
			case "note":
				r["failureDetail"] = value
			default:
				r[key] = value
			}
		}
		for key, value := range stamps {
			r[key] = value
		}
		return
	}
	f.t.Errorf("%s wrote %v, which is no row", op, args["domainId"])
}

// stored counts the versions of one row the mutations stored: the engine keeps
// every write it takes as a new version, whatever it changed.
func (f *fakeGraph) stored(id string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c.op, "mutation ") && !c.refused && c.args["domainId"] == id {
			n++
		}
	}
	return n
}

// wrote returns the args of every call of the named mutation, in order.
func (f *fakeGraph) wrote(name string) []map[string]any {
	var out []map[string]any
	for _, c := range f.calls {
		if c.op == "mutation "+name {
			out = append(out, c.args)
		}
	}
	return out
}

// mutations returns the names of every mutation called, in order.
func (f *fakeGraph) mutations() []string {
	var out []string
	for _, c := range f.calls {
		if name, ok := strings.CutPrefix(c.op, "mutation "); ok {
			out = append(out, name)
		}
	}
	return out
}

type ctxKey struct{}

// Every write is one named mutation with exactly its args: ids as given, and
// datetimes as RFC 3339 in UTC whatever zone the time was in. The caller's
// context reaches the call untouched: the caller decides who is asking.
func TestStoreWritesTheNamedMutations(t *testing.T) {
	const id = "v1:deployables:customDomain:d1"
	at := time.Date(2026, 9, 1, 14, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	const stamp = "2026-09-01T12:00:00Z"
	for _, tc := range []struct {
		op    string
		write func(context.Context, *Store) error
		args  map[string]any
	}{
		{
			"mutation createCustomDomain",
			func(ctx context.Context, s *Store) error {
				return s.Create(ctx, id, "v1:deployables:site:s1", "www.example.com", testToken)
			},
			map[string]any{"domainId": id, "siteId": "v1:deployables:site:s1", "hostname": "www.example.com", "token": testToken},
		},
		{
			"mutation recordCustomDomainCheck",
			func(ctx context.Context, s *Store) error {
				return s.RecordCheck(ctx, id, ReasonNotPointing, "www.example.com resolves to nothing", at)
			},
			map[string]any{"domainId": id, "failureReason": ReasonNotPointing, "failureDetail": "www.example.com resolves to nothing", "lastCheckedAt": stamp},
		},
		{
			"mutation markCustomDomainVerified",
			func(ctx context.Context, s *Store) error { return s.MarkVerified(ctx, id, at) },
			map[string]any{"domainId": id, "verifiedAt": stamp, "lastCheckedAt": stamp},
		},
		{
			"mutation recordCustomDomainIssuanceFailure",
			func(ctx context.Context, s *Store) error {
				return s.RecordIssuanceFailure(ctx, id, ReasonIssuanceFailed, "refused", at)
			},
			map[string]any{"domainId": id, "failureReason": ReasonIssuanceFailed, "failureDetail": "refused", "lastCheckedAt": stamp},
		},
		{
			"mutation recordCustomDomainIssuingProgress",
			func(ctx context.Context, s *Store) error {
				return s.RecordIssuingProgress(ctx, id, "Waiting for http-01 challenge propagation", at)
			},
			map[string]any{"domainId": id, "note": "Waiting for http-01 challenge propagation", "lastCheckedAt": stamp},
		},
		{
			"mutation markCustomDomainLive",
			func(ctx context.Context, s *Store) error { return s.MarkLive(ctx, id, at) },
			map[string]any{"domainId": id, "issuedAt": stamp, "lastCheckedAt": stamp},
		},
		{
			"mutation recordCustomDomainRemovalFailure",
			func(ctx context.Context, s *Store) error {
				return s.RecordRemovalFailure(ctx, id, ReasonRemovalFailed, "forbidden", at)
			},
			map[string]any{"domainId": id, "failureReason": ReasonRemovalFailed, "failureDetail": "forbidden", "lastCheckedAt": stamp},
		},
		{
			"mutation markCustomDomainRemoved",
			func(ctx context.Context, s *Store) error { return s.MarkRemoved(ctx, id, at) },
			map[string]any{"domainId": id, "removedAt": stamp, "lastCheckedAt": stamp},
		},
	} {
		t.Run(tc.op, func(t *testing.T) {
			g := &fakeGraph{t: t}
			ctx := context.WithValue(context.Background(), ctxKey{}, "the caller")
			if err := tc.write(ctx, NewStore(g.call)); err != nil {
				t.Fatalf("write: %v", err)
			}
			if len(g.calls) != 1 {
				t.Fatalf("made %d call(s), want 1", len(g.calls))
			}
			c := g.calls[0]
			if c.op != tc.op || !reflect.DeepEqual(c.args, tc.args) {
				t.Errorf("called %s %v, want %s %v", c.op, c.args, tc.op, tc.args)
			}
			if c.ctx != ctx {
				t.Error("the Store changed the caller's context")
			}
		})
	}
}

// The sweep reads every binding it still has work for, ids as given, and
// skips a settled or unknown status whatever the query returned. It reads what
// each binding last recorded too, which is what tells a pass that saw nothing
// new from one that must write.
func TestToReconcileReadsEveryUnsettledBinding(t *testing.T) {
	verifiedAt := time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)
	checkedAt := time.Date(2026, 9, 1, 11, 58, 0, 0, time.UTC)
	g := &fakeGraph{t: t, rows: []map[string]any{
		{"id": "v1:deployables:customDomain:d1", "siteId": "v1:deployables:site:s1", "hostname": "www.example.com", "token": testToken, "status": StatusPendingDNS, "verifiedAt": ""},
		{"id": "v1:deployables:customDomain:d2", "siteId": "v1:deployables:site:s1", "hostname": "example.com", "token": testToken, "status": StatusIssuing, "verifiedAt": "2026-08-30T09:00:00Z",
			"failureReason": "", "failureDetail": " Waiting for http-01 challenge propagation ", "lastCheckedAt": "2026-09-01T11:58:00Z"},
		{"id": "d3", "siteId": "s2", "hostname": "shop.example.net", "token": testToken, "status": StatusRemoving, "verifiedAt": verifiedAt,
			"failureReason": ReasonRemovalFailed, "failureDetail": "forbidden", "lastCheckedAt": checkedAt},
		{"id": "d4", "siteId": "s2", "hostname": "old.example.net", "token": testToken, "status": StatusLive},
		{"id": "d5", "siteId": "s2", "hostname": "gone.example.net", "token": testToken, "status": StatusRemoved},
		{"id": "d6", "siteId": "s2", "hostname": "odd.example.net", "token": testToken, "status": "paused"},
	}}
	ctx := context.WithValue(context.Background(), ctxKey{}, "the caller")
	got, err := NewStore(g.call).ToReconcile(ctx)
	if err != nil {
		t.Fatalf("ToReconcile: %v", err)
	}
	want := []Binding{
		{ID: "v1:deployables:customDomain:d1", SiteID: "v1:deployables:site:s1", Hostname: "www.example.com", Token: testToken, Status: StatusPendingDNS},
		{ID: "v1:deployables:customDomain:d2", SiteID: "v1:deployables:site:s1", Hostname: "example.com", Token: testToken, Status: StatusIssuing, VerifiedAt: "2026-08-30T09:00:00Z",
			FailureDetail: "Waiting for http-01 challenge propagation", LastCheckedAt: "2026-09-01T11:58:00Z"},
		{ID: "d3", SiteID: "s2", Hostname: "shop.example.net", Token: testToken, Status: StatusRemoving, VerifiedAt: "2026-08-30T09:00:00Z",
			FailureReason: ReasonRemovalFailed, FailureDetail: "forbidden", LastCheckedAt: "2026-09-01T11:58:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ToReconcile =\n  %+v\nwant\n  %+v", got, want)
	}
	if len(g.calls) != 1 || g.calls[0].op != "query customDomainsToReconcile" || len(g.calls[0].args) != 0 {
		t.Errorf("called %+v, want one query customDomainsToReconcile with no args", g.calls)
	}
	if g.calls[0].ctx != ctx {
		t.Error("the Store changed the caller's context")
	}
}

// A failed call names the operation and keeps the cause.
func TestStoreNamesTheOperationThatFailed(t *testing.T) {
	cause := errors.New("refused by row authorization")
	g := &fakeGraph{t: t, fail: func(string, map[string]any) error { return cause }}
	s := NewStore(g.call)
	at := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	_, readErr := s.ToReconcile(context.Background())
	for op, err := range map[string]error{
		"query customDomainsToReconcile":   readErr,
		"mutation createCustomDomain":      s.Create(context.Background(), "d1", "s1", "www.example.com", testToken),
		"mutation markCustomDomainRemoved": s.MarkRemoved(context.Background(), "d1", at),
	} {
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), op) {
			t.Errorf("%s: error = %v, want one naming the operation and wrapping the cause", op, err)
		}
	}
	if err := NewStore(nil).MarkLive(context.Background(), "d1", at); err == nil {
		t.Error("a Store with no call wrote nothing and reported no error")
	}
}

// live and removed are settled: a pass with nothing in flight does no lookups.
func TestNonTerminalIsTheFourStatusesTheSweepActsOn(t *testing.T) {
	for status, want := range map[string]bool{
		StatusPendingDNS: true,
		StatusVerifying:  true,
		StatusIssuing:    true,
		StatusRemoving:   true,
		StatusLive:       false,
		StatusRemoved:    false,
		"":               false,
		"paused":         false,
	} {
		if got := NonTerminal(status); got != want {
			t.Errorf("NonTerminal(%q) = %v, want %v", status, got, want)
		}
	}
}
