package deploycmd

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type recorded struct {
	op   string
	args map[string]any
}

func fakeCall(rows map[string][]map[string]any, seen *[]recorded) Call {
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		*seen = append(*seen, recorded{op, args})
		if r, ok := rows[op]; ok {
			return r, nil
		}
		return nil, errors.New("unexpected " + op)
	}
}

var guidance = []any{
	map[string]any{"type": "TXT", "name": "_memql-verify.www.example.com", "value": "tok"},
	map[string]any{"type": "CNAME", "name": "www.example.com", "value": "memql.example.net"},
}

func TestDomainAddBindsTheNamedSite(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"builtin customDomainAdd": {{
		"domainId": "v1:deployables:customDomain:d1", "siteId": "v1:deployables:site:s1",
		"hostname": "www.example.com", "status": "pending_dns", "records": guidance,
	}}}, &seen)
	out, err := DomainAdd(context.Background(), call, "s1", "www.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || !reflect.DeepEqual(seen[0].args, map[string]any{"siteId": "v1:deployables:site:s1", "hostname": "www.example.com"}) {
		t.Fatalf("called %v", seen)
	}
	want := map[string]any{"domainId": "v1:deployables:customDomain:d1", "siteId": "v1:deployables:site:s1",
		"hostname": "www.example.com", "status": "pending_dns", "records": guidance}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("got %v", out)
	}
}

func TestDomainAddRefusesBadInputBeforeCalling(t *testing.T) {
	for _, tc := range [][2]string{{"", "www.example.com"}, {"a:b", "www.example.com"}, {"s1", ""}, {"s1", " www.example.com"}, {"s1", "https://www.example.com/"}} {
		var seen []recorded
		if _, err := DomainAdd(context.Background(), fakeCall(nil, &seen), tc[0], tc[1]); err == nil || len(seen) != 0 {
			t.Errorf("%q %q: err %v, calls %v", tc[0], tc[1], err, seen)
		}
	}
}

func TestDomainAddRefusesAnUnexpectedAnswer(t *testing.T) {
	for _, row := range []map[string]any{
		{"domainId": "", "siteId": "v1:deployables:site:s1", "hostname": "www.example.com", "status": "pending_dns", "records": guidance},
		{"domainId": "d1", "siteId": "v1:deployables:site:s2", "hostname": "www.example.com", "status": "pending_dns", "records": guidance},
		{"domainId": "d1", "siteId": "v1:deployables:site:s1", "hostname": "shop.example.com", "status": "pending_dns", "records": guidance},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{"builtin customDomainAdd": {row}}, &seen)
		if _, err := DomainAdd(context.Background(), call, "s1", "www.example.com"); err == nil {
			t.Errorf("accepted %v", row)
		}
	}
}

func TestDomainsListsASitesBindings(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"query customDomainsForSite": {
		{"id": "v1:deployables:customDomain:d1", "hostname": "example.com", "status": "live", "token": "tok", "issuedAt": "2026-12-01T00:00:00Z"},
		{"id": "v1:deployables:customDomain:d2", "hostname": "www.example.com", "status": "verifying", "failureReason": "dns_not_pointing", "failureDetail": "no record"},
	}}, &seen)
	out, err := Domains(context.Background(), call, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if seen[0].args["siteId"] != "v1:deployables:site:s1" {
		t.Fatalf("called %v", seen)
	}
	domains, _ := out["domains"].([]map[string]any)
	if out["siteId"] != "v1:deployables:site:s1" || len(domains) != 2 ||
		domains[0]["domainId"] != "v1:deployables:customDomain:d1" || domains[0]["status"] != "live" || domains[0]["issuedAt"] != "2026-12-01T00:00:00Z" ||
		domains[1]["failureReason"] != "dns_not_pointing" || domains[1]["failureDetail"] != "no record" {
		t.Fatalf("got %v", out)
	}
	if _, ok := domains[0]["token"]; ok {
		t.Fatal("the list repeats the token; the domain command states the records")
	}
}

func TestDomainStatesItsRecords(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"builtin customDomainDNSGuidance": {{
		"domainId": "v1:deployables:customDomain:d1", "hostname": "www.example.com", "status": "verifying",
		"failureReason": "dns_token_missing", "failureDetail": "no TXT", "records": guidance,
	}}}, &seen)
	out, err := Domain(context.Background(), call, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if seen[0].args["domainId"] != "v1:deployables:customDomain:d1" || out["failureReason"] != "dns_token_missing" || !reflect.DeepEqual(out["records"], guidance) {
		t.Fatalf("got %v after %v", out, seen)
	}
}

func TestDomainRemoveAsksForTheBindingToComeDown(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{"builtin customDomainRemove": {{"domainId": "v1:deployables:customDomain:d1", "hostname": "www.example.com", "status": "removing"}}}, &seen)
	out, err := DomainRemove(context.Background(), call, "v1:deployables:customDomain:d1")
	if err != nil {
		t.Fatal(err)
	}
	if seen[0].args["domainId"] != "v1:deployables:customDomain:d1" || out["status"] != "removing" || out["hostname"] != "www.example.com" {
		t.Fatalf("got %v after %v", out, seen)
	}
	if _, err := DomainRemove(context.Background(), fakeCall(nil, &seen), "a/b"); err == nil {
		t.Fatal("accepted a malformed domain ID")
	}
}

func TestSettingsReplaceTheSitesSettings(t *testing.T) {
	for _, tc := range []struct {
		testing  bool
		mutation string
		field    string
	}{{false, "builtin siteSettingsSet", "settings"}, {true, "mutation updateSiteSandboxSettings", "sandboxSettings"}} {
		var seen []recorded
		want := map[string]any{"greeting": "hello"}
		call := fakeCall(map[string][]map[string]any{
			tc.mutation:      {{"id": "v1:deployables:site:s1"}},
			"query siteById": {{"id": "v1:deployables:site:s1", tc.field: want}},
		}, &seen)
		out, err := Settings(context.Background(), call, "s1", map[string]string{"greeting": "hello"}, tc.testing)
		if err != nil {
			t.Fatal(err)
		}
		if seen[0].op != tc.mutation || !reflect.DeepEqual(seen[0].args, map[string]any{"siteId": "v1:deployables:site:s1", "settings": want}) {
			t.Fatalf("called %v", seen)
		}
		if !reflect.DeepEqual(out, map[string]any{"siteId": "v1:deployables:site:s1", tc.field: want}) {
			t.Fatalf("got %v", out)
		}
	}
}

func TestSettingsRefuseWhatTheSiteWouldRefuse(t *testing.T) {
	for _, settings := range []map[string]string{{"1bad": "x"}, {"has space": "x"}, {"": "x"}} {
		var seen []recorded
		if _, err := Settings(context.Background(), fakeCall(nil, &seen), "s1", settings, false); err == nil || len(seen) != 0 {
			t.Errorf("%v: err %v, calls %v", settings, err, seen)
		}
	}
}

func TestShopperFormsSwitchTheSitesFormsAndReads(t *testing.T) {
	for _, on := range []bool{true, false} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin siteShopperFormsSet": {{"id": "v1:deployables:site:s1"}},
			"query siteById":              {{"id": "v1:deployables:site:s1", "shopperForms": on}},
		}, &seen)
		out, err := ShopperForms(context.Background(), call, "s1", on)
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) != 2 || seen[0].op != "builtin siteShopperFormsSet" || !reflect.DeepEqual(seen[0].args, map[string]any{"siteId": "v1:deployables:site:s1", "shopperForms": on}) ||
			seen[1].op != "query siteById" || !reflect.DeepEqual(seen[1].args, map[string]any{"siteId": "v1:deployables:site:s1"}) {
			t.Fatalf("called %v, want the switch and then the site read back", seen)
		}
		if !reflect.DeepEqual(out, map[string]any{"siteId": "v1:deployables:site:s1", "shopperForms": on}) {
			t.Fatalf("got %v", out)
		}
	}
	if _, err := ShopperForms(context.Background(), fakeCall(nil, new([]recorded)), "a/b", true); err == nil {
		t.Fatal("accepted a malformed site ID")
	}
}

// What the command reports is the switch as the site holds it after the
// write, read back, never the state it asked for.
func TestShopperFormsReportsTheSwitchAsReadBack(t *testing.T) {
	for name, row := range map[string]map[string]any{
		"read off":    {"id": "v1:deployables:site:s1", "shopperForms": false},
		"read absent": {"id": "v1:deployables:site:s1"},
	} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin siteShopperFormsSet": {{"id": "v1:deployables:site:s1"}},
			"query siteById":              {row},
		}, &seen)
		out, err := ShopperForms(context.Background(), call, "s1", true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(out, map[string]any{"siteId": "v1:deployables:site:s1", "shopperForms": false}) {
			t.Fatalf("%s: asked on, the site holds it off, and the command reported %v", name, out)
		}
	}
}

// A failed switch is returned and reads nothing back; a failed read back is
// returned too, rather than a state nobody read.
func TestShopperFormsReturnsWhatFailed(t *testing.T) {
	refused := errors.New("refused")
	failing := func(failOp string, seen *[]recorded) Call {
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*seen = append(*seen, recorded{op, args})
			if op == failOp {
				return nil, refused
			}
			return []map[string]any{{"id": "v1:deployables:site:s1", "shopperForms": true}}, nil
		}
	}
	var seen []recorded
	if out, err := ShopperForms(context.Background(), failing("builtin siteShopperFormsSet", &seen), "s1", true); !errors.Is(err, refused) || out != nil {
		t.Fatalf("a refused switch answered %v, %v; want its error", out, err)
	}
	if len(seen) != 1 {
		t.Fatalf("after a refused switch it called %v; want no read", seen)
	}
	seen = nil
	if out, err := ShopperForms(context.Background(), failing("query siteById", &seen), "s1", true); !errors.Is(err, refused) || out != nil {
		t.Fatalf("a failed read back answered %v, %v; want its error", out, err)
	}
	if len(seen) != 2 {
		t.Fatalf("called %v, want the switch and the read", seen)
	}
}

// An instance that does not know a call is to be updated first. One that gave its reason is not.
func TestAnOlderInstanceIsToBeUpdatedFirst(t *testing.T) {
	refused := errors.New("the instance refused or could not complete the operation")
	for name, run := range map[string]func(Call) error{
		"domain-remove": func(c Call) error { _, err := DomainRemove(t.Context(), c, "d1"); return err },
		"settings":      func(c Call) error { _, err := Settings(t.Context(), c, "s1", nil, false); return err },
		"shopper-forms": func(c Call) error { _, err := ShopperForms(t.Context(), c, "s1", true); return err },
	} {
		for older, err := range map[bool]error{true: NoReason{Err: refused}, false: refused} {
			got := run(func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, err })
			if !errors.Is(got, refused) || strings.Contains(got.Error(), "older than this os-deploy. If it is, update it first") != older {
				t.Errorf("%s, older %t: %v", name, older, got)
			}
		}
	}
}
