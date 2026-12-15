package deployables

import (
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func domainRow(status string) map[string]any {
	return map[string]any{
		"siteId":   "v1:deployables:site:s1",
		"hostname": "www.example.com",
		"token":    "tok",
		"status":   status,
	}
}

func withField(row map[string]any, field string, value any) map[string]any {
	out := map[string]any{}
	for k, v := range row {
		out[k] = v
	}
	out[field] = value
	return out
}

func TestCustomDomainCreateNeedsAValidHostOutsideTheInstanceDomain(t *testing.T) {
	const domain = "memql.example.net"
	for _, tc := range []struct {
		host string
		ok   bool
	}{
		{"www.example.com", true},
		{"example.com", true},
		{"shop.example.co.uk", true},
		{"WWW.example.com", false},       // not canonical
		{"www.example.com.", false},      // not canonical
		{"localhost", false},             // one label
		{"192.0.2.10", false},            // an address, not a name
		{"memql.example.net", false},     // the instance's own apex
		{"abc.memql.example.net", false}, // a generated site's territory
		{"api.memql.example.net", false}, // an engine host
		{"test--www.example.com", false}, // read as a sandbox host by the sites node
		{"-bad.example.com", false},      // not a hostname
		{"www.example.com:443", false},   // a port is not part of a hostname
		{strings.Repeat("a", 64) + ".example.com", false},
	} {
		err := checkCustomDomainWrite(nil, withField(domainRow("pending_dns"), "hostname", tc.host), true, domain)
		if tc.ok && err != nil {
			t.Errorf("%q refused: %v", tc.host, err)
		}
		if !tc.ok && !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%q: got %v, want an invalid-argument refusal", tc.host, err)
		}
	}
}

func TestCustomDomainCreateIsTheMintersAlone(t *testing.T) {
	err := checkCustomDomainWrite(nil, domainRow("pending_dns"), false, "memql.example.net")
	if !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("a create without internal origin: got %v, want a refusal", err)
	}
	for _, status := range []string{"verifying", "issuing", "live", "removing", "removed"} {
		if err := checkCustomDomainWrite(nil, domainRow(status), true, "memql.example.net"); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("a create %s: got %v, want a refusal", status, err)
		}
	}
	if err := checkCustomDomainWrite(nil, withField(domainRow("pending_dns"), "token", ""), true, "memql.example.net"); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a create without a token: got %v, want a refusal", err)
	}
	if err := checkCustomDomainWrite(nil, withField(domainRow("pending_dns"), "siteId", ""), true, "memql.example.net"); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a create without a site: got %v, want a refusal", err)
	}
}

func TestCustomDomainKeepsItsHostSiteAndToken(t *testing.T) {
	prior := domainRow("verifying")
	for field, value := range map[string]any{"hostname": "shop.example.com", "siteId": "v1:deployables:site:s2", "token": "other"} {
		if err := checkCustomDomainWrite(prior, withField(prior, field, value), true, "memql.example.net"); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("changing %s: got %v, want a refusal", field, err)
		}
	}
	// The same site written bare is the same site.
	if err := checkCustomDomainWrite(prior, withField(prior, "siteId", "s1"), true, "memql.example.net"); err != nil {
		t.Errorf("the site written bare: %v", err)
	}
}

func TestCustomDomainWalk(t *testing.T) {
	const domain = "memql.example.net"
	allowed := map[string][]string{
		"pending_dns": {"pending_dns", "verifying", "issuing", "removing"},
		"verifying":   {"verifying", "issuing", "removing"},
		"issuing":     {"issuing", "live", "removing"},
		"live":        {"live", "removing"},
		"removing":    {"removing", "removed"},
		"removed":     {"removed"},
	}
	all := []string{"pending_dns", "verifying", "issuing", "live", "removing", "removed"}
	for from, tos := range allowed {
		for _, to := range all {
			err := checkCustomDomainWrite(domainRow(from), domainRow(to), true, domain)
			ok := false
			for _, allowedTo := range tos {
				ok = ok || allowedTo == to
			}
			if ok && err != nil {
				t.Errorf("%s -> %s refused: %v", from, to, err)
			}
			if !ok && !errors.Is(err, memql.ErrInvalidArgument) {
				t.Errorf("%s -> %s: got %v, want a refusal", from, to, err)
			}
		}
	}
}

func TestCustomDomainOnlyTheSweepMovesABindingForward(t *testing.T) {
	const domain = "memql.example.net"
	// A person may ask for a binding to come down, from anywhere but removed.
	for _, from := range []string{"pending_dns", "verifying", "issuing", "live"} {
		if err := checkCustomDomainWrite(domainRow(from), domainRow("removing"), false, domain); err != nil {
			t.Errorf("a person removing a %s binding: %v", from, err)
		}
	}
	// Everything else is what the sweep saw and did.
	for _, step := range [][2]string{{"pending_dns", "verifying"}, {"verifying", "issuing"}, {"issuing", "live"}, {"removing", "removed"}} {
		if err := checkCustomDomainWrite(domainRow(step[0]), domainRow(step[1]), false, domain); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("a person moving %s -> %s: got %v, want a refusal", step[0], step[1], err)
		}
	}
	prior := domainRow("verifying")
	if err := checkCustomDomainWrite(prior, withField(prior, "failureReason", "dns_not_pointing"), false, domain); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a person writing what the sweep saw: got %v, want a refusal", err)
	}
}

func TestCustomDomainIsDeletedOnlyOnceRemoved(t *testing.T) {
	const domain = "memql.example.net"
	for _, status := range []string{"pending_dns", "verifying", "issuing", "live", "removing"} {
		prior := domainRow(status)
		if err := checkCustomDomainWrite(prior, withField(prior, "deleted", true), true, domain); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("deleting a %s binding: got %v, want a refusal", status, err)
		}
	}
	prior := domainRow("removed")
	if err := checkCustomDomainWrite(prior, withField(prior, "deleted", true), true, domain); err != nil {
		t.Errorf("deleting a removed binding: %v", err)
	}
}
