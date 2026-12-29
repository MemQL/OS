package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/domains"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// edgeResolver answers as DNS would for an instance at memql.example.net.
type edgeResolver struct{}

func (edgeResolver) LookupTXT(context.Context, string) ([]string, error) {
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}
func (edgeResolver) LookupCNAME(_ context.Context, name string) (string, error) { return name, nil }
func (edgeResolver) LookupHost(_ context.Context, name string) ([]string, error) {
	if name == "memql.example.net" {
		return []string{"192.0.2.10"}, nil
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

type pluginCall struct {
	op       string
	args     map[string]any
	internal bool
}

type pluginFake struct {
	site    map[string]any
	domains []map[string]any
	calls   []pluginCall
}

func (f *pluginFake) call(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	f.calls = append(f.calls, pluginCall{op, args, auth.OriginFromContext(ctx).IsInternal()})
	switch op {
	case "query siteById":
		if f.site == nil {
			return nil, nil
		}
		return []map[string]any{f.site}, nil
	case "query customDomainsForSite":
		return f.domains, nil
	case "query customDomainById":
		for _, d := range f.domains {
			if d["id"] == args["domainId"] {
				return []map[string]any{d}, nil
			}
		}
		return nil, nil
	case "query customDomainsToReconcile":
		return nil, nil
	case "mutation createCustomDomain":
		return []map[string]any{{"id": CustomDomainConcept + ":" + args["domainId"].(string)}}, nil
	}
	return nil, errors.New("unexpected " + op)
}

func (f *pluginFake) writes() []pluginCall {
	var out []pluginCall
	for _, c := range f.calls {
		if len(c.op) > 9 && c.op[:9] == "mutation " {
			out = append(out, c)
		}
	}
	return out
}

func newTestDomains(f *pluginFake) *customDomains {
	return &customDomains{
		asker:    discovery.Asks(func(context.Context, string, string, string) bool { return true }),
		call:     f.call,
		free:     func(context.Context, string, string) error { return nil },
		cfg:      domains.Config{EdgeHost: "memql.example.net", MaxPerSite: 2},
		resolver: edgeResolver{},
		newID:    func() string { return "d1" },
		newToken: func() (string, error) { return "minted", nil },
	}
}

func resultOf(t *testing.T, nodes []memorynodes.MemoryNode) map[string]any {
	t.Helper()
	if len(nodes) != 1 {
		t.Fatalf("got %d result nodes", len(nodes))
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCustomDomainAddMintsTheTokenAndWritesAsTheCaller(t *testing.T) {
	discoverytest.BothWays(t, testCustomDomainAddMintsTheTokenAndWritesAsTheCaller)
}

func testCustomDomainAddMintsTheTokenAndWritesAsTheCaller(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "memql.example.net")
	f := &pluginFake{site: map[string]any{"id": "v1:deployables:site:s1"}}
	c := newTestDomains(f)
	nodes, err := c.add(context.Background(), map[string]any{"siteId": "s1", "hostname": "WWW.Example.COM."}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.calls[0].op != "query siteById" || f.calls[0].internal {
		t.Fatalf("the site must be read as the caller first: %v", f.calls)
	}
	w := f.writes()
	if len(w) != 1 || w[0].op != "mutation createCustomDomain" || !w[0].internal {
		t.Fatalf("writes %v", w)
	}
	want := map[string]any{"domainId": "d1", "siteId": "v1:deployables:site:s1", "hostname": "www.example.com", "token": "minted"}
	for k, v := range want {
		if w[0].args[k] != v {
			t.Errorf("createCustomDomain %s = %v, want %v", k, w[0].args[k], v)
		}
	}
	out := resultOf(t, nodes)
	if out["domainId"] != CustomDomainConcept+":d1" || out["siteId"] != "v1:deployables:site:s1" || out["hostname"] != "www.example.com" || out["status"] != "pending_dns" {
		t.Fatalf("result %v", out)
	}
	records, _ := out["records"].([]any)
	if len(records) == 0 {
		t.Fatalf("no records in %v", out)
	}
	// The deploy command and any client read records as type, name and value.
	txt := map[string]any{"type": "TXT", "name": "_memql-verify.www.example.com", "value": "minted"}
	if !reflect.DeepEqual(records[0], txt) {
		t.Errorf("first record %v, want %v", records[0], txt)
	}
	for _, r := range records {
		if m, ok := r.(map[string]any); !ok || len(m) != 3 || m["type"] == nil || m["name"] == nil || m["value"] == nil {
			t.Errorf("record %v is not type, name and value", r)
		}
	}
	if raw, _ := json.Marshal(records); !strings.Contains(string(raw), "memql.example.net") {
		t.Errorf("records %s do not point the host at the instance", raw)
	}
}

func TestCustomDomainAddRefusesBeforeWriting(t *testing.T) {
	discoverytest.BothWays(t, testCustomDomainAddRefusesBeforeWriting)
}

func testCustomDomainAddRefusesBeforeWriting(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "memql.example.net")
	live := func(host string) map[string]any { return map[string]any{"hostname": host, "status": "live"} }
	for _, tc := range []struct {
		name    string
		site    map[string]any
		domains []map[string]any
		host    string
	}{
		{"a site the caller cannot read", nil, nil, "www.example.com"},
		{"a host under the instance's domain", map[string]any{"id": "v1:deployables:site:s1"}, nil, "shop.memql.example.net"},
		{"not a hostname", map[string]any{"id": "v1:deployables:site:s1"}, nil, "https://www.example.com/"},
		{"more than the site may bind", map[string]any{"id": "v1:deployables:site:s1"}, []map[string]any{live("a.example.com"), live("b.example.com")}, "www.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &pluginFake{site: tc.site, domains: tc.domains}
			if _, err := newTestDomains(f).add(context.Background(), map[string]any{"siteId": "s1", "hostname": tc.host}, 0); err == nil {
				t.Fatal("accepted")
			}
			if w := f.writes(); len(w) != 0 {
				t.Fatalf("wrote %v", w)
			}
		})
	}
	// A removed binding no longer counts against the site.
	f := &pluginFake{site: map[string]any{"id": "v1:deployables:site:s1"}, domains: []map[string]any{
		live("a.example.com"), {"hostname": "b.example.com", "status": "removed"}, {"hostname": "c.example.com", "status": "removed"},
	}}
	if _, err := newTestDomains(f).add(context.Background(), map[string]any{"siteId": "s1", "hostname": "www.example.com"}, 0); err != nil {
		t.Fatalf("removed bindings counted: %v", err)
	}
}

func TestCustomDomainGuidanceReadsAsTheCaller(t *testing.T) {
	discoverytest.BothWays(t, testCustomDomainGuidanceReadsAsTheCaller)
}

func testCustomDomainGuidanceReadsAsTheCaller(t *testing.T) {
	f := &pluginFake{domains: []map[string]any{{
		"id": CustomDomainConcept + ":d1", "hostname": "example.com", "token": "tok", "status": "verifying",
		"failureReason": "dns_token_missing", "failureDetail": "no TXT record",
	}}}
	c := newTestDomains(f)
	nodes, err := c.guidance(context.Background(), map[string]any{"domainId": CustomDomainConcept + ":d1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.calls[0].op != "query customDomainById" || f.calls[0].internal {
		t.Fatalf("calls %v", f.calls)
	}
	out := resultOf(t, nodes)
	if out["status"] != "verifying" || out["failureReason"] != "dns_token_missing" || out["failureDetail"] != "no TXT record" || out["hostname"] != "example.com" {
		t.Fatalf("result %v", out)
	}
	records, _ := json.Marshal(out["records"])
	for _, part := range []string{"_memql-verify.example.com", "tok", "192.0.2.10"} {
		if !strings.Contains(string(records), part) {
			t.Errorf("records %s lack %q", records, part)
		}
	}
	if _, err := c.guidance(context.Background(), map[string]any{"domainId": "missing"}, 0); err == nil {
		t.Fatal("a binding the caller cannot read was answered")
	}
}

func TestCustomDomainReconcileRunsOnlyForTheSchedule(t *testing.T) {
	f := &pluginFake{}
	c := newTestDomains(f)
	person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "u1", Role: auth.RoleOwner})
	for name, ctx := range map[string]context.Context{
		"a person":                      person,
		"a person with internal origin": auth.ContextWithInternalOrigin(person),
		"the instance from outside":     auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:x", Synthetic: true}),
	} {
		if _, err := c.reconcile(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("a refused pass read %v", f.calls)
	}
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:automation", Synthetic: true}))
	nodes, err := c.reconcile(schedule, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].op != "query customDomainsToReconcile" || !f.calls[0].internal {
		t.Fatalf("calls %v", f.calls)
	}
	if out := resultOf(t, nodes); out["checked"] != float64(0) {
		t.Fatalf("result %v", out)
	}
}
