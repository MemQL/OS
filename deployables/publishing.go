package deployables

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

func siteDomain() string {
	if domain := strings.ToLower(strings.TrimSpace(os.Getenv("MEMQL_DOMAIN"))); domain != "" {
		return domain
	}
	return "memql.localhost"
}

func validateGeneratedHost(host, domain string) error {
	h, err := memql.CanonicalHostname(host)
	if err != nil || h != host {
		return fmt.Errorf("site requires a canonical hostname")
	}
	label, ok := strings.CutSuffix(h, "."+domain)
	if !ok || len(label) < 3 || len(label) > 40 || strings.Contains(label, ".") || strings.HasPrefix(label, sites.SandboxPrefix) {
		return fmt.Errorf("site requires a generated hostname under the instance domain")
	}
	switch label {
	case "api", "grpc", "identity", "www", "admin", "mail", "portal", "voice", "turn", "media":
		return fmt.Errorf("reserved site hostname")
	}
	return nil
}

func siteText(row map[string]any, field string) string { text, _ := row[field].(string); return text }

func validateSiteVersions(id, mutation string, prior, supplied, row map[string]any) error {
	for _, field := range []string{"bundleRef", "candidateRef"} {
		ref := siteText(row, field)
		if ref == "" || ref == siteText(prior, field) {
			continue
		}
		if _, ok := sites.BundlePrefix(id, ref); !ok {
			return fmt.Errorf("site_version_not_its_own: %s must reference this site's bundle", field)
		}
	}
	_, bundleSet := supplied["bundleRef"]
	_, candidateSet := supplied["candidateRef"]
	named := siteText(row, "bundleRef")
	if mutation == "promoteSiteCandidate" || (candidateSet && bundleSet && siteText(row, "candidateRef") == "" && named != "") {
		if named == "" || siteText(prior, "candidateRef") != named {
			return fmt.Errorf("site_candidate_mismatch: the named candidate is no longer staged")
		}
	}
	return nil
}

func guardSitePublication(ctx context.Context, w *memql.GuardedWrite) error {
	row := w.Row()
	if err := validateSiteVersions(w.ID, w.Mutation, w.Prior, w.Supplied, row); err != nil {
		return fmt.Errorf("%w: %v", memql.ErrInvalidArgument, err)
	}
	host := siteText(row, "hostname")
	if host == "" {
		return nil
	}
	if err := validateGeneratedHost(host, siteDomain()); err != nil {
		return fmt.Errorf("%w: %v", memql.ErrInvalidArgument, err)
	}
	err := w.ClaimHostname(ctx, host)
	if errors.Is(err, memql.ErrHostnameTaken) || errors.Is(err, memql.ErrHostnameReserved) {
		return fmt.Errorf("%w: %w", memql.ErrInvalidArgument, err)
	}
	return err
}
