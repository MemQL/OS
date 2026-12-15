package live

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Inspect one declaration in Deployables' linted DSL.
func sandboxDecl(t *testing.T, file, header string) (annotations, body []string) {
	t.Helper()
	return appDecl(t, "deployables", file, header)
}

// Inspect one declaration in an app's linted DSL, <app>/<file>.memql. Ignore
// documentation so edits to descriptions do not change the access contract
// under test.
func appDecl(t *testing.T, app, file, header string) (annotations, body []string) {
	t.Helper()
	data, err := os.ReadFile(app + "/" + file + ".memql")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for line := range strings.SplitSeq(string(data), "\n") {
		if found && line == "}" {
			return annotations, body
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "@description(") {
			continue
		}
		if found {
			code, _, _ := strings.Cut(line, "@description(")
			body = append(body, strings.Join(strings.Fields(code), " "))
			continue
		}
		if line == header+" {" {
			found = true
		} else if strings.HasPrefix(line, "@") {
			annotations = append(annotations, line)
		} else {
			annotations = nil
		}
	}
	t.Fatalf("%s/%s.memql: missing %s", app, file, header)
	return nil, nil
}

func TestSandboxOperationContracts(t *testing.T) {
	const (
		preview = `@requiresCapability("execute", "app:deployables/preview")`
		store   = `@requiresCapability("execute", "app:deployables/store")`
		object  = `@args(profile="object")`
	)
	for _, tc := range []struct {
		file, header string
		annotations  []string
		body         string
	}{
		{"mutations", "mutation site updateSiteSandboxSettings", []string{preview},
			"args { siteId string! settings object! } update { id: args.siteId sandboxSettings: args.settings }"},
		{"mutations", "mutation site updateSitePreviewBinding", []string{store},
			`args { siteId string! storeId string } update { id: args.siteId previewBinding: { storeId: args.storeId ?? "" } }`},
		{"builtins", "builtin sitePreviewOpen", []string{"@sdk", `@executor("integration.sitePreview.open")`, object, preview},
			"siteId string!"},
		{"builtins", "builtin siteSandboxAuthorizeBrowser", []string{"@sdk", `@executor("integration.sitePreview.authorizeBrowser")`, object},
			"siteId string! hostname string! challenge string!"},
		{"mutations", "mutation sitePreviewGrant revokeSitePreviewGrant", []string{preview},
			"args { grantId string! revokedAt datetime! } update { id: args.grantId revokedAt: args.revokedAt }"},
		{"mutations", "mutation sitePreviewGrant touchSitePreviewGrant", []string{"@serverOnly"},
			"args { grantId string! lastSeenAt datetime! } update { id: args.grantId lastSeenAt: args.lastSeenAt }"},
	} {
		t.Run(tc.header, func(t *testing.T) {
			annotations, body := sandboxDecl(t, tc.file, tc.header)
			slices.Sort(annotations)
			slices.Sort(tc.annotations)
			if !slices.Equal(annotations, tc.annotations) {
				t.Errorf("annotations %v, want %v", annotations, tc.annotations)
			}
			if got := strings.Join(body, " "); got != tc.body {
				t.Errorf("body %q, want %q", got, tc.body)
			}
		})
	}
}

func TestSandboxSettingsAndBindingStaySeparateFromLive(t *testing.T) {
	_, site := sandboxDecl(t, "concepts", "concept site")
	_, projection := sandboxDecl(t, "shapes", "shape site siteFull")
	for _, field := range []string{"sandboxSettings", "settings", "previewBinding", "binding"} {
		if !slices.Contains(site, field+" object") || !slices.Contains(projection, field) {
			t.Errorf("site and siteFull must both carry %s", field)
		}
	}
}

func TestSandboxGrantOwnershipAndSessionLookup(t *testing.T) {
	annotations, fields := sandboxDecl(t, "concepts", "concept sitePreviewGrant")
	for _, want := range []string{`@rowAuthz(owner="ownerUserId", clusterOwner)`, `@belongsTo(account, via="siteId", stays="signin")`} {
		if !slices.Contains(annotations, want) {
			t.Errorf("grant lacks %s", want)
		}
	}
	if !slices.Contains(fields, `@relationship(type="parent", field="siteId", target=site, direction="outgoing")`) {
		t.Error("grant must belong to the local site")
	}
	annotations, mint := sandboxDecl(t, "mutations", "mutation sitePreviewGrant createSitePreviewGrant")
	if !slices.Contains(annotations, "@serverOnly") || !slices.Contains(annotations, "@actor") ||
		!slices.Contains(mint, "ownerUserId: actor.userId") ||
		!slices.Contains(mint, "accept { siteId, identitySessionId, identityEpoch, tokenHash, candidateRef, previewStoreId, issuedAt, expiresAt }") ||
		!slices.Contains(mint, `tokenHash string! @maxLength(64) @pattern("^[0-9a-f]{64}$")`) {
		t.Error("a grant must bind its digest, site, sign-in and expiry under the issuing actor")
	}
	annotations, query := sandboxDecl(t, "queries", "query sitePreviewGrant siteSandboxSessionByDigest")
	if !slices.Contains(annotations, "@serverOnly") || !slices.Contains(annotations, "@actor") ||
		!strings.Contains(strings.Join(query, " "), "filter row => row.tokenHash == args.tokenHash && (row.ownerUserId == actor.userId || actor.isClusterOwner == true) shape sitePreviewGrantSession") {
		t.Error("the session lookup must run internally, by digest, within the owner's scope")
	}
	_, result := sandboxDecl(t, "shapes", "shape sitePreviewGrant sitePreviewGrantSession")
	want := strings.Fields("row.id siteId ownerUserId identitySessionId identityEpoch candidateRef expiresAt revokedAt lastSeenAt")
	slices.Sort(result)
	slices.Sort(want)
	if !slices.Equal(result, want) {
		t.Errorf("unexpected fields in the edge session lookup: %v", result)
	}
}

func TestSandboxCapabilityGrants(t *testing.T) {
	seeds, err := os.ReadFile("deployables/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	roleSlug := regexp.MustCompile(`roleSlug:\s*"([^"]+)"`)
	for _, resource := range []string{"app:deployables/preview", "app:deployables/store"} {
		var roles []string
		for _, row := range capabilityRow.FindAllStringSubmatch(string(seeds), -1) {
			res, verb := rowResource.FindStringSubmatch(row[1]), rowVerb.FindStringSubmatch(row[1])
			if res == nil || res[1] != resource || verb == nil || verb[1] != "execute" {
				continue
			}
			role := roleSlug.FindStringSubmatch(row[1])
			if role == nil {
				t.Fatalf("%s execute grant has no role", resource)
			}
			roles = append(roles, role[1])
		}
		slices.Sort(roles)
		if !slices.Equal(roles, []string{"developer", "owner"}) {
			t.Errorf("roles with execute on %s: %v", resource, roles)
		}
	}
}
