// Package domains binds a client's own hostname to a site of this instance: the
// two DNS checks that decide whether the hostname may be bound, the certificate
// and route this instance applies for it through the Kubernetes API, and the
// sweep that walks each binding from pending_dns to live and, when asked, down
// to removed.
package domains

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
)

// Resolver is the DNS surface the checks need, and nothing else. Narrow on
// purpose: every check in this package is tested against a map.
type Resolver interface {
	// LookupTXT returns the TXT records at name.
	LookupTXT(ctx context.Context, name string) ([]string, error)
	// LookupCNAME returns the canonical name name resolves through, or name
	// itself when there is no CNAME chain -- which is what net.Resolver does.
	LookupCNAME(ctx context.Context, name string) (string, error)
	// LookupHost returns the A/AAAA addresses for name.
	LookupHost(ctx context.Context, name string) ([]string, error)
}

// SystemResolver is the production Resolver: the host's own resolver, through
// net.Resolver.
type SystemResolver struct{ r net.Resolver }

// NewSystemResolver returns the default system resolver.
func NewSystemResolver() *SystemResolver { return &SystemResolver{} }

func (s *SystemResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return s.r.LookupTXT(ctx, name)
}

func (s *SystemResolver) LookupCNAME(ctx context.Context, name string) (string, error) {
	return s.r.LookupCNAME(ctx, name)
}

func (s *SystemResolver) LookupHost(ctx context.Context, name string) ([]string, error) {
	return s.r.LookupHost(ctx, name)
}

// The typed failure reasons. They are a contract: written to the binding's
// failureReason and rendered by clients as the sentence a person acts on, so
// renaming one turns a named refusal into an unrecognised one.
const (
	// ReasonTokenMissing: the TXT ownership record is absent, or present with
	// a value that is not this binding's token.
	ReasonTokenMissing = "dns_token_missing"
	// ReasonNotPointing: the hostname does not resolve to this instance.
	ReasonNotPointing = "dns_not_pointing"
	// ReasonNoACMEIssuer: no ACME issuer is configured, so no certificate can
	// be requested for the hostname.
	ReasonNoACMEIssuer = "no_acme_issuer"
	// ReasonIssuanceFailed: the certificate or the route could not be applied.
	// failureDetail carries what the cluster said.
	ReasonIssuanceFailed = "issuance_failed"
	// ReasonRemovalFailed: the certificate or the route could not be deleted.
	// Its own reason because nothing is being issued on that path.
	ReasonRemovalFailed = "removal_failed"
)

// VerifyPrefix is the label the ownership TXT record sits under:
// `_memql-verify.<hostname>`. An underscore is not legal in a hostname, so the
// name can never collide with something the client is actually serving.
const VerifyPrefix = "_memql-verify"

// VerifyRecordName is the fully qualified name of the ownership record for a
// hostname.
func VerifyRecordName(hostname string) string {
	h := NormalizeHostname(hostname)
	if h == "" {
		return ""
	}
	return VerifyPrefix + "." + h
}

// NormalizeHostname lowercases, trims and strips a trailing root dot.
//
// The trailing dot matters: net.Resolver.LookupCNAME returns a FQDN with the
// root dot on it, and a client pasting from a zone file may include one too.
// Comparing an un-normalised pair reports "not pointing" for a record that is
// exactly right.
func NormalizeHostname(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// IsApex reports whether hostname is the registrable domain itself rather than
// a subdomain of it -- example.com as against www.example.com.
//
// A label count, not a public-suffix lookup, on purpose. It only decides
// whether the guidance asks for a CNAME or an A record, and the rule that
// governs that -- a CNAME is illegal at a zone apex -- depends on where the
// client's zone starts, which no string can tell. Two labels is wrong for
// example.co.uk, and being wrong that way means suggesting an A record where a
// CNAME would also have worked: a record that works, never one that fails.
func IsApex(hostname string) bool {
	h := NormalizeHostname(hostname)
	if h == "" {
		return false
	}
	return strings.Count(h, ".") <= 1
}

// CheckResult is what one verification pass saw.
//
// Detail is the observation in the words of whatever produced it: the value
// found at the TXT name, the address the hostname resolves to, the resolver's
// own error. The typed reason says which record is wrong; this says what is in
// it, and somebody editing a zone file needs both.
type CheckResult struct {
	OK     bool
	Reason string
	Detail string
}

func passed() CheckResult { return CheckResult{OK: true} }

func failed(reason, detail string) CheckResult {
	return CheckResult{Reason: reason, Detail: detail}
}

// CheckOwnership verifies that `TXT _memql-verify.<hostname>` carries token.
//
// Pointing proves that whoever controls the DNS wants traffic to arrive here.
// It does not prove that the person who asked for the hostname is that someone:
// on an instance many unrelated clients point at, the first to claim a hostname
// would be handed its traffic. So both checks are required and neither is
// redundant.
//
// The token is compared against every TXT string at the name, because a zone
// legitimately carries several.
func CheckOwnership(ctx context.Context, r Resolver, hostname, token string) CheckResult {
	name := VerifyRecordName(hostname)
	want := strings.TrimSpace(token)
	if name == "" || want == "" {
		return failed(ReasonTokenMissing, "no hostname or no token to look for")
	}
	records, err := r.LookupTXT(ctx, name)
	if err != nil {
		// A lookup error is a miss, not a fault. NXDOMAIN is the ordinary
		// answer while somebody is still creating the record; the resolver's
		// own words go into the detail so a genuine outage is still legible.
		return failed(ReasonTokenMissing, fmt.Sprintf("looked up TXT %s: %s", name, dnsErrorText(err)))
	}
	for _, rec := range records {
		if strings.TrimSpace(rec) == want {
			return passed()
		}
	}
	if len(records) == 0 {
		return failed(ReasonTokenMissing, fmt.Sprintf("TXT %s exists but carries no records", name))
	}
	return failed(ReasonTokenMissing, fmt.Sprintf(
		"TXT %s carries %d record(s), none matching this domain's token (found: %s)",
		name, len(records), strings.Join(quoteAll(records), ", ")))
}

// CheckPointing verifies that hostname resolves to this instance itself.
//
// Two shapes, because DNS has two:
//
//   - A subdomain is checked by CNAME to edgeHost: the record that keeps
//     working when the instance's ingress address changes.
//   - An apex cannot carry a CNAME, so it is checked by address: every A/AAAA
//     address the hostname resolves to must be one of the addresses edgeHost
//     resolves to.
//
// The apex target is discovered by resolving edgeHost, never configured: a
// second configured "our ingress address" would have nothing keeping it true
// the day the load balancer is replaced.
//
// The CNAME branch is tried first for every shape and only its miss falls
// through to addresses, so apex aliasing (ALIAS, ANAME, CNAME flattening),
// which a resolver reports as addresses, still passes.
func CheckPointing(ctx context.Context, r Resolver, hostname, edgeHost string) CheckResult {
	host := NormalizeHostname(hostname)
	edge := NormalizeHostname(edgeHost)
	if host == "" {
		return failed(ReasonNotPointing, "no hostname to check")
	}
	if edge == "" {
		// An empty target would make every comparison fail and read to an
		// operator as "DNS is broken"; refuse with a sentence instead.
		return failed(ReasonNotPointing, "this cluster's edge host did not resolve, so there is nothing to check the record against")
	}

	cname, cerr := r.LookupCNAME(ctx, host)
	if cerr == nil {
		if NormalizeHostname(cname) == edge {
			return passed()
		}
		// net.Resolver returns the name itself when there is no CNAME, so "the
		// CNAME is the hostname" means "there is no CNAME here" and is not
		// worth reporting as a wrong CNAME.
		if NormalizeHostname(cname) != host {
			return failed(ReasonNotPointing, fmt.Sprintf(
				"%s is a CNAME to %s; it should be a CNAME to %s",
				host, NormalizeHostname(cname), edge))
		}
	}

	addrs, aerr := r.LookupHost(ctx, host)
	if aerr != nil {
		return failed(ReasonNotPointing, fmt.Sprintf("looked up %s: %s", host, dnsErrorText(aerr)))
	}
	edgeAddrs, eerr := r.LookupHost(ctx, edge)
	if eerr != nil {
		// We could not learn where we are. Admitting the record because our
		// own lookup failed would bind a hostname on no evidence at all.
		return failed(ReasonNotPointing, fmt.Sprintf(
			"could not resolve this cluster's own edge host %s to check %s against it: %s",
			edge, host, dnsErrorText(eerr)))
	}
	if len(edgeAddrs) == 0 {
		return failed(ReasonNotPointing, fmt.Sprintf(
			"this cluster's edge host %s resolves to no addresses, so there is nothing to check %s against", edge, host))
	}
	want := make(map[string]bool, len(edgeAddrs))
	for _, a := range edgeAddrs {
		want[strings.TrimSpace(a)] = true
	}
	// An old address left beside the new one sends some visitors elsewhere, so
	// every published address must belong to the current edge.
	allPointHere := len(addrs) > 0
	for _, a := range addrs {
		if !want[strings.TrimSpace(a)] {
			allPointHere = false
		}
	}
	if allPointHere {
		return passed()
	}
	kind := "an A record pointing at"
	if !IsApex(host) {
		kind = "a CNAME to"
	}
	return failed(ReasonNotPointing, fmt.Sprintf(
		"%s resolves to %s; it needs %s %s (%s)",
		host, joinOrNone(addrs), kind, edge, joinOrNone(edgeAddrs)))
}

// PointingRecord describes the record a client has to create, in the
// vocabulary a registrar's own form uses. It is derived from the hostname
// rather than stored, so changing the advice is a code change, not a migration.
type PointingRecord struct {
	// Kind is "CNAME" or "A" -- the value of a registrar's "Type" field.
	Kind string
	// Name is the record's name, fully qualified.
	Name string
	// Target is the value: an edge hostname for a CNAME, an address for an A.
	Target string
}

// PointingRecordFor returns the record a client should create for hostname.
//
// For an apex the target is an address and needs a resolver; when that lookup
// fails the record is still returned with the edge host as its target and a
// CNAME kind, because half an answer that names the right host beats none. The
// check is the authority either way -- this only decides what the advice says.
func PointingRecordFor(ctx context.Context, r Resolver, hostname, edgeHost string) PointingRecord {
	host := NormalizeHostname(hostname)
	edge := NormalizeHostname(edgeHost)
	if !IsApex(host) {
		return PointingRecord{Kind: "CNAME", Name: host, Target: edge}
	}
	if r != nil {
		if addrs, err := r.LookupHost(ctx, edge); err == nil && len(addrs) > 0 {
			return PointingRecord{Kind: "A", Name: host, Target: strings.TrimSpace(addrs[0])}
		}
	}
	return PointingRecord{Kind: "CNAME", Name: host, Target: edge}
}

// dnsErrorText renders a resolver error as something a person can act on. A
// *net.DNSError's own text is already the useful form, except for a timeout:
// Go's resolver then names the socket it waited on, a new local port on every
// lookup, and the sweep would read each one as a change. Everything else falls
// back to the error itself.
func dnsErrorText(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return "no such record"
		}
		if dnsErr.IsTimeout {
			return "the lookup timed out"
		}
		return dnsErr.Err
	}
	return err.Error()
}

// quoteAll and joinOrNone list DNS answers in one order, whatever order they
// came in. A resolver may rotate the records it returns from one lookup to the
// next, and the detail is what the sweep compares to tell a change: the same
// answers must read the same.
func quoteAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, `"`+strings.TrimSpace(s)+`"`)
	}
	slices.Sort(out)
	return out
}

func joinOrNone(in []string) string {
	if len(in) == 0 {
		return "nothing"
	}
	return strings.Join(slices.Sorted(slices.Values(in)), ", ")
}
