package domains

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// The guidance is resolved afresh from the configured edge host: the TXT record
// to publish and, for an apex, every usable address of the edge, each once,
// IPv4 as A and IPv6 as AAAA. Nothing that is not an address is offered.
func TestDNSGuidanceUsesTheConfiguredTargets(t *testing.T) {
	r := &fakeResolver{hosts: map[string][]string{
		"routing.example.net": {"2001:db8::1", "203.0.113.11", "203.0.113.11", "not-an-ip"},
	}}
	got := Guidance(context.Background(), r, "example.com", testToken, "routing.example.net")
	want := []Record{
		{Kind: "TXT", Name: "_memql-verify.example.com", Value: testToken},
		{Kind: "A", Name: "example.com", Value: "203.0.113.11"},
		{Kind: "AAAA", Name: "example.com", Value: "2001:db8::1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong guidance:\n got  %+v\n want %+v", got, want)
	}
}

// An edge host that does not resolve produces no pointing instructions: an
// apex record built on no address would be a record that cannot work.
func TestDNSGuidanceRefusesUnresolvedTargets(t *testing.T) {
	r := &fakeResolver{fail: map[string]bool{testEdgeHost: true}}
	got := Guidance(context.Background(), r, "example.com", testToken, testEdgeHost)
	want := []Record{{Kind: "TXT", Name: "_memql-verify.example.com", Value: testToken}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unresolved target produced instructions: %+v", got)
	}
}

func TestCheckPointingRefusesMixedOldAndCurrentAddresses(t *testing.T) {
	for _, old := range []string{"198.51.100.20", "2001:db8::99"} {
		r := &fakeResolver{hosts: map[string][]string{testEdgeHost: {"203.0.113.10"}, "example.com": {"203.0.113.10", old}}}
		if result := CheckPointing(context.Background(), r, "example.com", testEdgeHost); result.OK {
			t.Fatalf("accepted stale destination %s beside current target", old)
		}
	}
}

// A subdomain points here by a CNAME to the edge host, the record that keeps
// working when the edge's addresses change. It needs no lookup to state.
func TestDNSGuidanceForASubdomainIsACNAMEToTheEdgeHost(t *testing.T) {
	r := &fakeResolver{fail: map[string]bool{testEdgeHost: true}}
	got := Guidance(context.Background(), r, "WWW.Example.com.", " "+testToken+" ", "OS.MemQL.Example.")
	want := []Record{
		{Kind: "TXT", Name: "_memql-verify.www.example.com", Value: testToken},
		{Kind: "CNAME", Name: "www.example.com", Value: testEdgeHost},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong guidance:\n got  %+v\n want %+v", got, want)
	}
}

// Without a hostname there is nothing to publish; without an edge host, or an
// edge with no usable address, there is only the ownership record.
func TestDNSGuidanceOffersOnlyWhatItCanState(t *testing.T) {
	txt := []Record{{Kind: "TXT", Name: "_memql-verify.example.com", Value: testToken}}
	for name, tc := range map[string]struct {
		hostname, edge string
		r              *fakeResolver
		want           []Record
	}{
		"no hostname":            {hostname: " ", edge: testEdgeHost, r: &fakeResolver{hosts: edgeAddrs()}, want: nil},
		"no edge host":           {hostname: "example.com", edge: "", r: &fakeResolver{hosts: edgeAddrs()}, want: txt},
		"no usable edge address": {hostname: "example.com", edge: testEdgeHost, r: &fakeResolver{hosts: map[string][]string{testEdgeHost: {"not-an-ip", "fe80::1%eth0"}}}, want: txt},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Guidance(context.Background(), tc.r, tc.hostname, testToken, tc.edge); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Guidance = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A record reaches a client as JSON, and every client reads type, name and
// value.
func TestARecordIsTypeNameAndValueOnTheWire(t *testing.T) {
	records := Guidance(context.Background(), &fakeResolver{}, "www.example.com", testToken, testEdgeHost)
	b, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"type": "TXT", "name": "_memql-verify.www.example.com", "value": testToken},
		{"type": "CNAME", "name": "www.example.com", "value": testEdgeHost},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("on the wire: %s\nwant %v", b, want)
	}
}
