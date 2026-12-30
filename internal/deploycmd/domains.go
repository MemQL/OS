package deploycmd

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const domainType = "v1:deployables:customDomain:"

// settingKey is the rule the site guard applies to a settings key, checked
// here too so a bad file is refused with its reason rather than a reference.
var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// NoReason is a failure that the instance gave no reason for. A call that it does not know ends
// so, and few others do.
type NoReason struct{ Err error }

func (e NoReason) Error() string { return e.Err.Error() }
func (e NoReason) Unwrap() error { return e.Err }

// Refused is a call that the instance refused with a code, such as permissions_not_used.
type Refused struct {
	Code string
	Err  error
}

func (e Refused) Error() string { return e.Err.Error() }
func (e Refused) Unwrap() error { return e.Err }

// orOlder tells of an instance that may not know the call yet.
func orOlder(err error) error {
	var none NoReason
	if errors.As(err, &none) {
		return fmt.Errorf("%w. The instance may be older than this os-deploy. If it is, update it first", err)
	}
	return err
}

// DomainAdd binds a client's own hostname to a site and returns the DNS
// records the client publishes.
func DomainAdd(ctx context.Context, c Call, siteID, hostname string) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	if hostname == "" || strings.TrimSpace(hostname) != hostname || strings.ContainsAny(hostname, ":/@ ") {
		return nil, errors.New("expected a hostname such as www.example.com")
	}
	row, err := single(ctx, c, "builtin customDomainAdd", map[string]any{"siteId": sid, "hostname": hostname})
	if err != nil {
		return nil, err
	}
	id := normalizeID(domainType, col(row, "domainId"))
	if id == "" || normalizeID(siteType, col(row, "siteId")) != sid || !strings.EqualFold(col(row, "hostname"), strings.TrimSuffix(hostname, ".")) {
		return nil, errors.New("unexpected custom domain result")
	}
	return map[string]any{"domainId": id, "siteId": sid, "hostname": col(row, "hostname"), "status": col(row, "status"), "records": row["records"]}, nil
}

// Domains lists the custom domains bound to a site.
func Domains(ctx context.Context, c Call, siteID string) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	rows, err := c(ctx, "query customDomainsForSite", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	domains := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		entry := map[string]any{"domainId": normalizeID(domainType, col(row, "id"))}
		for _, field := range []string{"hostname", "status", "failureReason", "failureDetail", "lastCheckedAt", "verifiedAt", "issuedAt", "removedAt"} {
			if v := col(row, field); v != "" {
				entry[field] = v
			}
		}
		domains = append(domains, entry)
	}
	return map[string]any{"siteId": sid, "domains": domains}, nil
}

// Domain states where one binding is and the DNS records it needs.
func Domain(ctx context.Context, c Call, domainID string) (map[string]any, error) {
	id := normalizeID(domainType, domainID)
	if id == "" {
		return nil, errors.New("expected a custom domain ID")
	}
	row, err := single(ctx, c, "builtin customDomainDNSGuidance", map[string]any{"domainId": id})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"domainId": id, "records": row["records"]}
	for _, field := range []string{"hostname", "status", "failureReason", "failureDetail"} {
		out[field] = col(row, field)
	}
	return out, nil
}

// DomainRemove asks for a binding to come down. The site stops answering at
// the hostname at once; the instance then deletes its route and certificate.
func DomainRemove(ctx context.Context, c Call, domainID string) (map[string]any, error) {
	id := normalizeID(domainType, domainID)
	if id == "" {
		return nil, errors.New("expected a custom domain ID")
	}
	row, err := single(ctx, c, "builtin customDomainRemove", map[string]any{"domainId": id})
	if err != nil {
		return nil, orOlder(err)
	}
	return map[string]any{"domainId": id, "hostname": col(row, "hostname"), "status": col(row, "status")}, nil
}

// ShopperForms switches a site's forms and reads on or off, and reports the
// switch as the site holds it once the write is done: read back, not asked
// for. Absent reads as off.
func ShopperForms(ctx context.Context, c Call, siteID string, on bool) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	if _, err := c(ctx, "builtin siteShopperFormsSet", map[string]any{"siteId": sid, "shopperForms": on}); err != nil {
		return nil, orOlder(err)
	}
	site, err := single(ctx, c, "query siteById", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	return map[string]any{"siteId": sid, "shopperForms": site["shopperForms"] == true}, nil
}

// Settings replaces a site's settings whole: its production settings, or with
// testing its sandbox's.
func Settings(ctx context.Context, c Call, siteID string, settings map[string]string, testing bool) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	value := make(map[string]any, len(settings))
	for k, v := range settings {
		if !settingKey.MatchString(k) {
			return nil, fmt.Errorf("invalid settings key %q", k)
		}
		value[k] = v
	}
	op, field := "builtin siteSettingsSet", "settings"
	if testing {
		op, field = "mutation updateSiteSandboxSettings", "sandboxSettings"
	}
	if _, err := c(ctx, op, map[string]any{"siteId": sid, "settings": value}); err != nil {
		return nil, orOlder(err)
	}
	site, err := single(ctx, c, "query siteById", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	return map[string]any{"siteId": sid, field: site[field]}, nil
}
