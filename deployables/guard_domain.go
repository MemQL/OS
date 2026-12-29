package deployables

// guard_domain.go -- the rules of a custom-domain binding that a mutation body
// cannot state: the hostname it may hold, that only the minter creates one, and
// the walk from pending_dns to removed.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

// CustomDomainConcept is the concept of a custom-domain binding.
const CustomDomainConcept = "v1:deployables:customDomain"

// domainWalk is where each status may go next. A status may always be written
// again: the sweep records what a pass saw in the status a binding already has.
var domainWalk = map[string][]string{
	"pending_dns": {"verifying", "issuing", "removing"},
	"verifying":   {"issuing", "removing"},
	"issuing":     {"live", "removing"},
	"live":        {"removing"},
	"removing":    {"removed"},
	"removed":     nil,
}

// domainFields are the binding's own fields. What the engine stamps or carries
// (accountId, timestamps of the row itself) is not the guard's to judge.
var domainFields = []string{"siteId", "hostname", "token", "status", "failureReason", "failureDetail",
	"lastCheckedAt", "verifiedAt", "issuedAt", "removedAt", "deleted"}

// guardCustomDomain runs on every write to a binding, a direct one as well as
// a named mutation. A create claims its hostname in the instance's register,
// which refuses one that a site or another binding already holds. Where places decide
// it first of all asks for the permission to change domains in the website's account.
func guardCustomDomain(ctx context.Context, w *memql.GuardedWrite) error {
	row := w.Row()
	if !storefront.Unasked(ctx) && !holdsFor(ctx, w)(cmp.Or(siteText(w.Prior, "accountId"), siteText(row, "accountId"), "self"), partPrefix+"domains") {
		return discovery.NotPermitted("deployables/domains")
	}
	if err := checkCustomDomainWrite(w.Prior, row, auth.OriginFromContext(ctx).IsInternal(), siteDomain()); err != nil {
		return err
	}
	if w.Prior != nil {
		return nil
	}
	err := w.ClaimHostname(ctx, siteText(row, "hostname"))
	if errors.Is(err, memql.ErrHostnameTaken) || errors.Is(err, memql.ErrHostnameReserved) {
		return fmt.Errorf("%w: %w", memql.ErrInvalidArgument, err)
	}
	return err
}

// checkCustomDomainWrite refuses a write to a binding that breaks one of its
// rules. prior is nil on a create; internal is whether the write comes from
// this instance's own code rather than from a person.
func checkCustomDomainWrite(prior, row map[string]any, internal bool, domain string) error {
	if prior == nil {
		return checkCustomDomainCreate(row, internal, domain)
	}
	for _, field := range []string{"hostname", "token"} {
		if siteText(prior, field) != siteText(row, field) {
			return fmt.Errorf("%w: a custom domain keeps its %s", memql.ErrInvalidArgument, field)
		}
	}
	if memql.BareShortId(siteText(prior, "siteId")) != memql.BareShortId(siteText(row, "siteId")) {
		return fmt.Errorf("%w: a custom domain keeps its site", memql.ErrInvalidArgument)
	}
	from, to := siteText(prior, "status"), siteText(row, "status")
	if from != to && !walks(from, to) {
		return fmt.Errorf("%w: a custom domain cannot go from %s to %s", memql.ErrInvalidArgument, from, to)
	}
	if row["deleted"] == true && prior["deleted"] != true && to != "removed" {
		return fmt.Errorf("%w: a custom domain is deleted only once it is removed", memql.ErrInvalidArgument)
	}
	if !internal && !personWrite(prior, row) {
		return fmt.Errorf("%w: only this instance records what it checked and applied for a custom domain", memql.ErrCapabilityNotHeld)
	}
	return nil
}

func checkCustomDomainCreate(row map[string]any, internal bool, domain string) error {
	if !internal {
		return fmt.Errorf("%w: a custom domain is created with a minted token, through customDomainAdd", memql.ErrCapabilityNotHeld)
	}
	if siteText(row, "status") != "pending_dns" {
		return fmt.Errorf("%w: a custom domain starts pending_dns", memql.ErrInvalidArgument)
	}
	if strings.TrimSpace(siteText(row, "token")) == "" || strings.TrimSpace(siteText(row, "siteId")) == "" {
		return fmt.Errorf("%w: a custom domain needs its site and its token", memql.ErrInvalidArgument)
	}
	if err := validateCustomHost(siteText(row, "hostname"), domain); err != nil {
		return fmt.Errorf("%w: %v", memql.ErrInvalidArgument, err)
	}
	return nil
}

// validateCustomHost accepts a canonical name of two labels or more that is
// not an address, not under the instance's own domain, and not one the sites
// node reads as a sandbox.
func validateCustomHost(host, domain string) error {
	h, err := memql.CanonicalHostname(host)
	if err != nil || h != host {
		return fmt.Errorf("a custom domain requires a canonical hostname")
	}
	if !strings.Contains(h, ".") {
		return fmt.Errorf("a custom domain requires a fully qualified hostname")
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return fmt.Errorf("a custom domain is a name, not an address")
	}
	if domain != "" && (h == domain || strings.HasSuffix(h, "."+domain)) {
		return fmt.Errorf("a hostname under the instance's own domain is a site's, not a custom domain")
	}
	if strings.HasPrefix(h, sites.SandboxPrefix) {
		return fmt.Errorf("a hostname beginning %q is reserved for sandboxes", sites.SandboxPrefix)
	}
	return nil
}

func walks(from, to string) bool {
	for _, next := range domainWalk[from] {
		if next == to {
			return true
		}
	}
	return false
}

// personWrite reports whether a write changes only what a person may: asking
// for the binding to come down, which clears its failure, or deleting the
// record of a removed one.
func personWrite(prior, row map[string]any) bool {
	for _, field := range domainFields {
		if reflect.DeepEqual(prior[field], row[field]) {
			continue
		}
		switch field {
		case "status":
			if siteText(row, field) != "removing" {
				return false
			}
		case "failureReason", "failureDetail":
			if siteText(row, field) != "" {
				return false
			}
		case "deleted":
			if siteText(row, "status") != "removed" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
