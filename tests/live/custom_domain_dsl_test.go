package live

// custom_domain_dsl_test.go -- the access contract of a custom domain: who may
// bind one, that the ownership token is minted rather than supplied, and that
// only the schedule walks a binding from DNS to a certificate.

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestCustomDomainConcept(t *testing.T) {
	annotations, fields := sandboxDecl(t, "concepts", "concept customDomain")
	for _, want := range []string{`@rowAuthz(clusterOwner)`, `@belongsTo(account, via="siteId")`} {
		if !slices.Contains(annotations, want) {
			t.Errorf("customDomain lacks %s", want)
		}
	}
	for _, want := range []string{
		"siteId string!",
		"hostname string!",
		"accountId string",
		"token string!",
		`status enum("pending_dns", "verifying", "issuing", "live", "removing", "removed")!`,
		"failureReason string",
		"failureDetail string",
		"lastCheckedAt datetime",
		"verifiedAt datetime",
		"issuedAt datetime",
		"removedAt datetime",
		`@relationship(type="references", as="servedBy", field="siteId", target=site, direction="outgoing")`,
	} {
		if !slices.Contains(fields, want) {
			t.Errorf("customDomain lacks %q", want)
		}
	}
	// Production only, and served here directly: no sandbox destination and no
	// fronting proxy.
	for _, field := range fields {
		for _, gone := range []string{"destination", "frontedBy"} {
			if strings.HasPrefix(field, gone+" ") {
				t.Errorf("customDomain must not carry %s", gone)
			}
		}
	}
	_, projection := sandboxDecl(t, "shapes", "shape customDomain customDomainFull")
	want := strings.Fields("row.id siteId hostname accountId token status failureReason failureDetail lastCheckedAt verifiedAt issuedAt removedAt row.createdAt")
	if !slices.Equal(projection, want) {
		t.Errorf("customDomainFull projects %v, want %v", projection, want)
	}
}

func TestCustomDomainOperationContracts(t *testing.T) {
	const (
		domains = `@requiresCapability("execute", "app:deployables/domains")`
		object  = `@args(profile="object")`
	)
	writer := func(name, status, fields string) string {
		return "args { domainId string! " + fields + " lastCheckedAt datetime! } update { accept { " + name + ", lastCheckedAt } stamp { id: args.domainId status: \"" + status + "\" "
	}
	for _, tc := range []struct {
		file, header string
		annotations  []string
		body         string
	}{
		{"mutations", "mutation customDomain createCustomDomain", []string{"@serverOnly"},
			`args { domainId string! siteId string! hostname string! @maxLength(253) @pattern("^[a-z0-9][a-z0-9.-]*[a-z0-9]$") token string! } ` +
				`insert { accept { siteId, hostname, token } stamp { id: args.domainId status: "pending_dns" failureReason: "" failureDetail: "" } }`},
		{"mutations", "mutation customDomain removeCustomDomain", []string{domains},
			`args { domainId string! } update { id: args.domainId status: "removing" failureReason: "" failureDetail: "" }`},
		{"mutations", "mutation customDomain recordCustomDomainCheck", []string{"@serverOnly"},
			writer("failureReason", "verifying", "failureReason string! failureDetail string") + `failureDetail: args.failureDetail ?? "" } }`},
		{"mutations", "mutation customDomain markCustomDomainVerified", []string{"@serverOnly"},
			writer("verifiedAt", "issuing", "verifiedAt datetime!") + `failureReason: "" failureDetail: "" } }`},
		{"mutations", "mutation customDomain recordCustomDomainIssuanceFailure", []string{"@serverOnly"},
			writer("failureReason", "issuing", "failureReason string! failureDetail string") + `failureDetail: args.failureDetail ?? "" } }`},
		{"mutations", "mutation customDomain recordCustomDomainRemovalFailure", []string{"@serverOnly"},
			writer("failureReason", "removing", "failureReason string! failureDetail string") + `failureDetail: args.failureDetail ?? "" } }`},
		{"mutations", "mutation customDomain recordCustomDomainIssuingProgress", []string{"@serverOnly"},
			`args { domainId string! note string lastCheckedAt datetime! } update { id: args.domainId status: "issuing" failureReason: "" failureDetail: args.note ?? "" lastCheckedAt: args.lastCheckedAt }`},
		{"mutations", "mutation customDomain markCustomDomainLive", []string{"@serverOnly"},
			writer("issuedAt", "live", "issuedAt datetime!") + `failureReason: "" failureDetail: "" } }`},
		{"mutations", "mutation customDomain markCustomDomainRemoved", []string{"@serverOnly"},
			writer("removedAt", "removed", "removedAt datetime!") + `failureReason: "" failureDetail: "" } }`},
		{"builtins", "builtin customDomainAdd", []string{"@sdk", `@executor("integration.customDomain.add")`, object, domains},
			"siteId string! hostname string!"},
		{"builtins", "builtin customDomainDNSGuidance", []string{"@sdk", `@executor("integration.customDomain.dnsGuidance")`, object, domains},
			"domainId string!"},
		// The sweep carries no @sdk, and its handler refuses any caller but the
		// schedule.
		{"builtins", "builtin customDomainReconcile", []string{`@executor("integration.customDomain.reconcile")`},
			""},
		{"automations", "automation reconcileCustomDomains", []string{`@trigger(schedule="0 */2 * * * *", node="workbench", lease="custom-domains")`},
			"sweep := builtin customDomainReconcile()"},
		{"queries", "query customDomain customDomainsForSite", []string{"@actor", "@cache(0)"},
			`args { siteId string! } filter row => row.siteId == args.siteId sort "hostname", "asc" paginate 100 shape customDomainFull`},
		{"queries", "query customDomain customDomainById", []string{"@actor", `@unbounded("custom domain by id -- bounded to a single row (id is the row's own primary key)")`},
			`args { domainId string! } filter row => row.id == args.domainId shape customDomainFull`},
		{"queries", "query customDomain customDomainsToReconcile", []string{"@actor", "@serverOnly", `@unbounded("custom domains awaiting reconciliation -- bounded by how many are in flight rather than by how many exist")`},
			`filter row => row.status in ["pending_dns", "verifying", "issuing", "removing"] shape customDomainFull`},
	} {
		t.Run(tc.header, func(t *testing.T) {
			annotations, body := sandboxDecl(t, tc.file, tc.header)
			slices.Sort(annotations)
			slices.Sort(tc.annotations)
			if !slices.Equal(annotations, tc.annotations) {
				t.Errorf("annotations %v, want %v", annotations, tc.annotations)
			}
			if got := strings.Join(body, " "); got != tc.body {
				t.Errorf("body\n %q\nwant\n %q", got, tc.body)
			}
		})
	}
}

// Binding a domain is the instance owner's: a binding row is readable and
// writable by the cluster owner alone, so no other role holds the part.
func TestCustomDomainRowsGuardTheDomainsPart(t *testing.T) {
	_, seeds := sandboxDeclAll(t, "seeds")
	want := `seed capability cap-owner-execute-app-deployables-domains { roleSlug: "owner" verb: "execute" resourceType: "app:deployables/domains" predefined: true }`
	if !slices.Contains(seeds, want) {
		t.Error("seeds lack the owner row for app:deployables/domains")
	}
	for _, line := range seeds {
		if strings.Contains(line, `"app:deployables/domains"`) && line != want {
			t.Errorf("another role holds the domains part: %s", line)
		}
	}
}

// sandboxDeclAll returns every code line of one of Deployables' files, with
// its spaces collapsed.
func sandboxDeclAll(t *testing.T, file string) (string, []string) {
	t.Helper()
	raw, err := os.ReadFile("deployables/" + file + ".memql")
	if err != nil {
		t.Fatal(err)
	}
	data := string(raw)
	var lines []string
	for line := range strings.SplitSeq(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "@description(") {
			continue
		}
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return data, lines
}
