package domains

import (
	"context"
	"net/netip"
	"sort"
	"strings"
	"time"
)

// Record is one DNS record a client creates at their DNS provider. On the wire
// it is type, name and value, as every client reads it.
type Record struct {
	// Kind is the registrar's "Type" field: TXT, CNAME, A or AAAA.
	Kind string `json:"type"`
	// Name is the record's name, fully qualified.
	Name string `json:"name"`
	// Value is what the record holds: the token, the edge host or an address.
	Value string `json:"value"`
}

// guidanceLookupTimeout bounds the one lookup the guidance makes.
const guidanceLookupTimeout = 5 * time.Second

// Guidance returns the DNS records a binding needs, in the order somebody
// should create them: the TXT ownership record first, because "publish this
// record" is a complete instruction and the sweep checks it first, then the
// records that point the hostname here.
//
// A subdomain points here by a CNAME to edgeHost. An apex cannot carry a CNAME,
// so it gets one A record for each IPv4 address and one AAAA record for each
// IPv6 address edgeHost resolves to now, each once -- addresses CheckPointing
// accepts. When edgeHost is empty, does not resolve or has no usable address,
// no pointing record is offered rather than one that cannot work.
//
// It is resolved afresh on every call, so it also serves a binding reopened
// long after it was created. It reads nothing but DNS and writes nothing.
func Guidance(ctx context.Context, r Resolver, hostname, token, edgeHost string) []Record {
	host := NormalizeHostname(hostname)
	if host == "" {
		return nil
	}
	records := []Record{{Kind: "TXT", Name: VerifyRecordName(host), Value: strings.TrimSpace(token)}}
	edge := NormalizeHostname(edgeHost)
	if edge == "" {
		return records
	}
	if !IsApex(host) {
		return append(records, Record{Kind: "CNAME", Name: host, Value: edge})
	}
	ipv4, ipv6 := edgeAddresses(ctx, r, edge)
	for _, a := range ipv4 {
		records = append(records, Record{Kind: "A", Name: host, Value: a})
	}
	for _, a := range ipv6 {
		records = append(records, Record{Kind: "AAAA", Name: host, Value: a})
	}
	return records
}

// edgeAddresses resolves edge and returns its usable addresses, IPv4 and IPv6
// apart, each once and sorted. A value that is not an address, or one scoped to
// a network zone, is skipped: neither can be published.
func edgeAddresses(ctx context.Context, r Resolver, edge string) (ipv4, ipv6 []string) {
	if r == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, guidanceLookupTimeout)
	defer cancel()
	values, err := r.LookupHost(ctx, edge)
	if err != nil {
		return nil, nil
	}
	seen := map[netip.Addr]bool{}
	for _, value := range values {
		addr, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || addr.Zone() != "" {
			continue
		}
		addr = addr.Unmap()
		if seen[addr] {
			continue
		}
		seen[addr] = true
		if addr.Is4() {
			ipv4 = append(ipv4, addr.String())
		} else {
			ipv6 = append(ipv6, addr.String())
		}
	}
	sort.Strings(ipv4)
	sort.Strings(ipv6)
	return ipv4, ipv6
}
