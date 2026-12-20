package deployables

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/domains"
)

func domainFailure(reason string) string {
	return map[string]string{
		domains.ReasonTokenMissing:   "Ownership TXT check failed",
		domains.ReasonNotPointing:    "Routing check failed",
		domains.ReasonNoACMEIssuer:   "Missing certificate issuer",
		domains.ReasonIssuanceFailed: "Certificate or route failed",
		domains.ReasonRemovalFailed:  "Removal failed",
	}[reason]
}

// A status-only reader never receives the ownership value, resolver output
// or the cluster's failure detail. Management guidance uses the same record
// names and edge target as the binding check. DNS lookups are read-only.
func (v *operationPage) domainReport(ctx context.Context, d map[string]any) {
	host, state := siteText(d, "hostname"), siteText(d, "status")
	if host == "" || state == "removed" {
		return
	}
	var lines []string
	for _, item := range []struct{ field, label string }{
		{"lastCheckedAt", "Checked"}, {"verifiedAt", "DNS verified"}, {"issuedAt", "Certificate first ready"},
	} {
		if t := rowTime(d, item.field); !t.IsZero() {
			lines = append(lines, item.label+" "+t.UTC().Format("02 Jan 2006 15:04 UTC"))
		}
	}
	if len(lines) > 0 {
		v.fact("History", strings.Join(lines, " · "))
	}
	reason := siteText(d, "failureReason")
	advice := map[string]string{
		domains.ReasonTokenMissing:   "Check that the TXT record contains the ownership value for this binding. Keep other verification records in place.",
		domains.ReasonNotPointing:    "Check the routing records at the DNS provider and allow time for propagation.",
		domains.ReasonNoACMEIssuer:   "Ask the instance operator to check the certificate issuer.",
		domains.ReasonIssuanceFailed: "Ask the instance operator to check the certificate request and route.",
		domains.ReasonRemovalFailed:  "Ask the instance operator to check removal of the route and certificate before reusing this name.",
	}[reason]
	if advice == "" {
		advice = map[string]string{
			"issuing":     "DNS passed. Waiting for the certificate and route.",
			"removing":    "Wait for removal to finish before reusing the domain.",
			"pending_dns": "Publish the ownership and routing records, then refresh after the next DNS check.",
			"verifying":   "DNS checks continue automatically.",
		}[state]
	}
	switch state {
	case "pending_dns", "verifying", "issuing", "removing":
		advice += " The domain worker retries automatically. Refresh to see recorded progress."
		at := rowTime(d, "lastCheckedAt")
		if at.IsZero() {
			at = rowTime(d, "createdAt")
		}
		if !at.IsZero() && time.Since(at) > 2*time.Hour {
			advice += " Check the domain worker with the instance operator. No update has been recorded for over two hours."
		}
	}
	v.fact("Next step", strings.TrimSpace(advice))
	if state != "pending_dns" && state != "verifying" {
		return
	}
	cfg := domains.ConfigFromEnv()
	// Supply no token. Only the record name is part of this projection.
	records := domains.Guidance(ctx, domains.NewSystemResolver(), host, "", cfg.EdgeHost)
	targets := []string{}
	for _, record := range records {
		if record.Kind == "TXT" {
			v.fact("Ownership TXT name", record.Name)
			// The reader holds the grant customDomainDNSGuidance requires.
			if key := strings.TrimPrefix(siteText(d, "id"), CustomDomainConcept+":"); inventoryID.MatchString(key) {
				v.fact("Ownership TXT value", "Run os-deploy domain --id "+key+" to show it.")
			}
			continue
		}
		if len(targets) < 8 {
			targets = append(targets, record.Kind+" "+record.Value)
		}
	}
	if len(targets) > 0 {
		v.fact("Routing for "+host, strings.Join(targets, " · "))
	} else {
		v.fact("Routing", "The instance edge target is unavailable. Check it before editing DNS.")
	}
}

func (v *operationPage) buildProgress(run, source map[string]any) {
	state := siteText(run, "status")
	switch state {
	case "analyzing", "building", "publishing":
		v.Watch = true
		v.fact("Progress", "Refreshes every 15 seconds while this build is open and visible.")
	case "awaiting_confirm":
		v.fact("Next step", "Review the saved analysis and its revision before staging. A newer upstream revision needs its own analysis.")
	case "failed", "refused", "abandoned", "cancelled":
		v.fact("Next step", "Review the build checks and source revision. A new analysis creates a separate attempt.")
	}
	if upstream, revision := siteText(source, "latestKnownVersion"), siteText(run, "sourceVersion"); upstream != "" && revision != "" {
		v.fact("Upstream revision", map[bool]string{true: "Matches this build", false: "Different from this build"}[upstream == revision])
	}
}

func (v *operationPage) compareSettings(s map[string]any) {
	a, _ := s["settings"].(map[string]any)
	b, _ := s["sandboxSettings"].(map[string]any)
	both := 0
	for k := range a {
		if _, ok := b[k]; ok {
			both++
		}
	}
	v.fact("Configured keys", fmt.Sprintf("%d shared, %d production only, %d sandbox only. Values are hidden.", both, len(a)-both, len(b)-both))
}
