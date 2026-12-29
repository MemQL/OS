//go:build live

package live

// wholesale_command_live_test.go -- a merchant works through a store's
// wholesale program with os-deploy alone, on a fresh instance: the documents,
// the rules, the decisions, what was checked in the store, and the export. An
// operator of the instance reads the same and may take no step.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/OS/deployables/sites"
)

// wholesaleShop is a fresh instance with one live shop whose store takes
// applications, its owner, somebody who only helps run it, and a person of
// the organization who may decide.
type wholesaleShop struct {
	bff, sites                 *app.Node
	api, public                string
	owner, developer, merchant *livePerson
	env                        []string // for os-deploy, beside who runs it
}

const wholesaleSite, wholesaleHost, wholesaleStoreID = "trade-shop", "trade-shop.example.test", "trade-store"

func startWholesaleShop(t *testing.T, ctx context.Context, database string) *wholesaleShop {
	t.Helper()
	for name, value := range map[string]string{
		"MEMQL_DATABASE_DSN":                 dbtest.EmptyDatabase(t, database),
		"MEMQL_FILE_STORAGE_DIR":             t.TempDir(),
		"MEMQL_DOMAIN":                       "example.test",
		"MEMQL_SHOPPER_FORM_RATE_PER_MINUTE": "100", // the steps post more often than one client may by default
		"MEMQL_GENERATED_CHANGES":            "on",
	} {
		t.Setenv(name, value)
	}
	w := &wholesaleShop{}
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	w.bff, _, w.api = startSourceTestNode(t, ctx, "bff")
	w.sites, w.public, _ = startSourceTestNode(t, ctx, "sites")
	w.owner = claimOwner(t, ctx, signIn)
	w.owner.connect(t, ctx, w.api)
	w.developer = helps(t, ctx, signIn, w.owner, "wholesale/see")
	w.merchant = enrol(t, ctx, signIn, w.owner, "user")
	if !auth.PlacesDecide() {
		for _, part := range []struct{ verb, resource string }{{"read", "app:wholesale"}, {"read", "app:deployables"}, {"read", "data"}, {"create", "data"}, {"execute", "app:deployables/wholesale"}} {
			w.owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": "user-one",
				"verb": part.verb, "resourceType": part.resource, "effect": "allow"}))
		}
	}
	joins(t, ctx, w.owner, "user-one", "wholesale/decide")
	w.merchant.signIn(t, ctx, signIn, "merchant")

	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := sites.UploadBundle(ctx, files, wholesaleSite, map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"createSite", map[string]any{"siteId": wholesaleSite, "hostname": wholesaleHost, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"}},
		{"createStore", map[string]any{"storeId": wholesaleStoreID, "domain": wholesaleStoreID + ".myshopify.com"}},
		{"updateSiteStoreBinding", map[string]any{"siteId": wholesaleSite, "storeId": wholesaleStoreID}},
		{"updateSiteShopperForms", map[string]any{"siteId": wholesaleSite, "shopperForms": true}},
	} {
		w.owner.mustRows(t, ctx, c.name, call(t, "mutation "+c.name, c.args))
	}
	return w
}

// deploy runs os-deploy as a person and answers what it printed, or what it
// said when it was refused.
func (w *wholesaleShop) deploy(t *testing.T, ctx context.Context, person *livePerson, args ...string) (map[string]any, string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "bin/os-deploy", args...)
	cmd.Env = append([]string{"MEMQL_ENDPOINT=" + w.api, "MEMQL_ACCESS_TOKEN=" + person.token}, w.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if stderr.Len() == 0 {
			t.Fatalf("os-deploy %s: %v", args[0], err)
		}
		return nil, strings.TrimSpace(stderr.String())
	}
	var out map[string]any
	mustJSON(t, stdout.Bytes(), &out)
	return out, ""
}

// must is deploy for a command that has to be done.
func (w *wholesaleShop) must(t *testing.T, ctx context.Context, person *livePerson, args ...string) map[string]any {
	t.Helper()
	out, said := w.deploy(t, ctx, person, args...)
	if said != "" {
		t.Fatalf("os-deploy %s: %s", strings.Join(args, " "), said)
	}
	return out
}

// applies posts an application of one address, and answers its id.
func (w *wholesaleShop) applies(t *testing.T, ctx context.Context, company, address string) string {
	t.Helper()
	form := url.Values{"companyName": {company}, "applicantName": {"Ada Example"}, "applicantEmail": {address}}
	a := askSite(t, ctx, w.public, wholesaleHost, http.MethodPost, "/_memql/forms/wholesale/application", form.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + wholesaleHost})
	if a.code != http.StatusSeeOther || a.header.Get("Location") != "/wholesale/thank-you" {
		t.Fatalf("the application of %s answered %d to %q", company, a.code, a.header.Get("Location"))
	}
	for _, row := range w.must(t, ctx, w.owner, "wholesale-applications", "--site", wholesaleSite, "--store", wholesaleStoreID)["applications"].([]any) {
		if app := row.(map[string]any); app["companyName"] == company {
			return fmt.Sprint(app["applicationId"])
		}
	}
	t.Fatalf("the application of %s is not listed", company)
	return ""
}

func TestWholesaleCommandsLive(t *testing.T) { eachWay(t, testWholesaleCommandsLive) }

func testWholesaleCommandsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	w := startWholesaleShop(t, ctx, "wholesale commands")
	dir := t.TempDir()
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	merchant := func(args ...string) map[string]any { t.Helper(); return w.must(t, ctx, w.merchant, args...) }
	refused := func(person *livePerson, says string, args ...string) {
		t.Helper()
		if out, said := w.deploy(t, ctx, person, args...); !strings.Contains(said, says) || said == "" {
			t.Fatalf("os-deploy %s printed %v and said %q, want %q", strings.Join(args, " "), out, said, says)
		}
	}
	w.must(t, ctx, w.owner, "wholesale-settings", "--site", wholesaleSite, "--store", wholesaleStoreID, "--applications", "open")
	first, second := w.applies(t, ctx, "First Co", "first@example.test"), w.applies(t, ctx, "Second Co", "second@example.test")

	// 1. The merchant's own terms, longer than the page takes, and the MAP policy
	// are saved from files, a Windows one among them. The same version again is
	// refused, and a developer of the instance saves none.
	terms := "# Terms\n\n" + strings.Repeat("One clause of the terms, ñ.\n", 900) + "| Item | Price |\n| --- | --- |\n| One | \"1.00\" |"
	saved := merchant("wholesale-document", "--site", wholesaleSite, "--kind", "terms", "--version", "2026-12", "--file", file("terms.md", strings.ReplaceAll(terms, "\n", "\r\n")+"\r\n"))
	if saved["bytes"] != float64(len(terms)) || len(terms) < 20000 {
		t.Fatalf("the terms are saved as %v, want %d bytes", saved, len(terms))
	}
	policy := file("map.md", "Minimum advertised prices.")
	merchant("wholesale-document", "--site", wholesaleSite, "--kind", "map", "--version", "2026-12", "--file", policy)
	refused(w.merchant, "refused", "wholesale-document", "--site", wholesaleSite, "--kind", "map", "--version", "2026-12", "--file", policy)
	refused(w.developer, "open to you", "wholesale-document", "--site", wholesaleSite, "--kind", "terms", "--version", "2027", "--file", policy)
	program := merchant("wholesale-program", "--site", wholesaleSite, "--terms", "checked", "--follow-up", "on")
	if text := fmt.Sprint(program["program"]); !strings.Contains(text, terms) || !strings.Contains(text, "Manual check required before approval") || !strings.Contains(text, "On · Staff record") {
		t.Fatalf("the program is shown as %.2000s", text)
	}

	// 2. The rule holds an approval back until the check is recorded.
	refused(w.merchant, "approve is not open to you now", "wholesale-decide", "--id", first, "--decision", "approve")
	refused(w.developer, "no step is open to you here", "wholesale-decide", "--id", first, "--decision", "reject")
	if work := merchant("wholesale-work", "--site", wholesaleSite)["work"].([]any); len(work) != 2 || !strings.Contains(fmt.Sprint(work[0]), "Follow up on missing terms evidence") {
		t.Fatalf("the work list is %v", work)
	}
	merchant("wholesale-record", "--id", first, "--what", "terms-checked", "--reference", "case-1")
	stands := func(out map[string]any, decision, access string, steps ...string) {
		t.Helper()
		if out["decision"] != decision || out["access"] != access || fmt.Sprint(out["steps"]) != fmt.Sprint(steps) {
			t.Fatalf("the application stands as %v, %v, with %v open; want %s, %s, %v", out["decision"], out["access"], out["steps"], decision, access, steps)
		}
	}
	const check, gone = "Check access in the store", "Check that access is absent"
	stands(merchant("wholesale-decide", "--id", first, "--decision", "approve"), "Approved", check, "recordFollowUp", "followUpFailed", "prepareGrant", "revoke", "grantVerified", "grantFailed")

	// 3. What was done in the store, after the approval and after it is taken back.
	merchant("wholesale-record", "--id", first, "--what", "access-failed")
	merchant("wholesale-record", "--id", first, "--what", "access-retry")
	merchant("wholesale-record", "--id", first, "--what", "access-verified")
	refused(w.merchant, "is not open to you now", "wholesale-record", "--id", first, "--what", "access-verified")
	merchant("wholesale-record", "--id", first, "--what", "contacted", "--reference", "case-2")
	merchant("wholesale-decide", "--id", first, "--decision", "revoke")
	if out := merchant("wholesale-application", "--id", first); out["access"] != gone {
		t.Fatalf("a revoked buyer's access is %v", out["access"])
	}
	merchant("wholesale-record", "--id", first, "--what", "access-verified")
	merchant("wholesale-decide", "--id", second, "--decision", "reject")
	refused(w.merchant, "is not open to you now", "wholesale-decide", "--id", second, "--decision", "approve")

	// 4. An application shows its record to the merchant and to a developer, who
	// is offered no step, and the export holds the whole of it.
	shown := merchant("wholesale-application", "--id", first)
	for _, what := range []string{"Approved", "Access setup failed", "Access check reopened", "Access verified", "Revoked", "Absence verified", "Manual terms check", "case-1"} {
		if !strings.Contains(fmt.Sprint(shown["record"]), what) {
			t.Fatalf("the record leaves out %q: %v", what, shown["record"])
		}
	}
	stands(w.must(t, ctx, w.developer, "wholesale-application", "--id", second), "Rejected", "")
	path := filepath.Join(dir, "record.json")
	if out := merchant("wholesale-export", "--site", wholesaleSite, "--file", path); out["applications"] != float64(2) {
		t.Fatalf("the export printed %v", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Applications []struct{ CompanyName, Decision, ApplicantEmail string }
	}
	if err := json.Unmarshal(data, &record); err != nil || len(record.Applications) != 2 || record.Applications[0].Decision != "Rejected" ||
		record.Applications[1].CompanyName != "First Co" || record.Applications[1].Decision != "Revoked" || record.Applications[1].ApplicantEmail != "first@example.test" {
		t.Fatalf("the export holds %+v, %v", record, err)
	}
}
