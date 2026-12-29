//go:build live

package live

// wholesale_applicant_live_test.go -- an applicant's whole way with no screen of
// ours, on a fresh instance whose Azure resource is a fake: the terms come by
// email, are read and accepted through the private link in it, the merchant
// approves by command, the buyer is sent the price sheet, and is told of a
// removal. Two nodes run the pass at once every time. At the end a worker beside a
// fake store sets the wholesale tag and takes it away.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/internal/accessworker"
	"github.com/MemQL/OS/internal/accessworker/fakeshop"
	storeaccess "github.com/MemQL/OS/wholesale/access"
	"github.com/MemQL/OS/wholesale/program"
)

func TestWholesaleApplicantLive(t *testing.T) { eachWay(t, testWholesaleApplicantLive) }

func testWholesaleApplicantLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	w := startWholesaleShop(t, ctx, "wholesale applicants")
	merchant := func(args ...string) map[string]any { t.Helper(); return w.must(t, ctx, w.merchant, args...) }
	owner := func(args ...string) map[string]any { t.Helper(); return w.must(t, ctx, w.owner, args...) }

	// passes runs the pass on both nodes at once and wants these emails gone out in
	// all to an address.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "wholesale-applicants-schedule"))
	passes := func(step, address string, want int) {
		t.Helper()
		nodes := []*app.Node{w.bff, w.sites}
		errs := make([]error, len(nodes))
		var wg sync.WaitGroup
		for i, node := range nodes {
			wg.Go(func() {
				res, err := node.Engine().Execute(schedule, "builtin wholesaleMailApplicants()")
				if errs[i] = err; err != nil {
					return
				}
				rows := memql.MaterializeRows(res)
				if len(rows) != 1 || !strings.Contains(fmt.Sprint(rows[0]), "failed:0") {
					errs[i] = fmt.Errorf("the pass answered %v", rows)
				}
			})
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got := acs.sent(address); len(got) != want {
			t.Fatalf("%s: %s was sent %d emails, want %d: %+v", step, address, len(got), want, got)
		}
	}
	token := func(address, page string) string {
		t.Helper()
		mail := acs.sent(address)
		found := regexp.MustCompile(`https://` + regexp.QuoteMeta(wholesaleHost) + `/wholesale/` + page + `\?t=([A-Za-z0-9_-]{43})\s`).FindStringSubmatch(mail[len(mail)-1].Text)
		if found == nil {
			t.Fatalf("the email holds no link to the %s page: %+v", page, mail[len(mail)-1])
		}
		return found[1]
	}
	type answer struct {
		Error string
		Data  []struct {
			Payload struct {
				CompanyName, Statement, StatementSha256, ExpiresAt string
				Documents                                          []struct{ Kind, Label, Body, SHA256 string }
				Document                                           struct{ Label, Body, SHA256, PublishedAt string }
			}
		}
	}
	reads := func(name, token string) (a answer) {
		t.Helper()
		got := askSite(t, ctx, w.public, wholesaleHost, http.MethodGet, "/_memql/reads/wholesale/"+name+"?requestToken="+token, "", nil)
		if err := json.Unmarshal(got.body, &a); err != nil || (got.code == http.StatusOK) != (len(a.Data) == 1) || (a.Error != "") != (got.code == http.StatusUnprocessableEntity) {
			t.Fatalf("the read %s answered %d %s", name, got.code, got.body)
		}
		return a
	}
	accepts := func(step, token string, a answer, lands string) {
		t.Helper()
		shown := a.Data[0].Payload
		form := url.Values{"requestToken": {token}, "acceptTerms": {"on"}, "acceptMap": {"on"}, "signedName": {"Ada Example"},
			"termsSha256": {shown.Documents[0].SHA256}, "mapSha256": {shown.Documents[1].SHA256}, "statementSha256": {shown.StatementSha256}}
		got := askSite(t, ctx, w.public, wholesaleHost, http.MethodPost, "/_memql/forms/wholesale/acceptance", form.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + wholesaleHost, "User-Agent": "Example Browser/1"})
		if got.code != http.StatusSeeOther || got.header.Get("Location") != lands {
			t.Fatalf("%s: the acceptance answered %d to %q, want %q", step, got.code, got.header.Get("Location"), lands)
		}
	}

	// 1. The owner connects Azure and applies the organization's own words. The
	// merchant saves the documents and chooses the templates.
	w.env = []string{"MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}
	if out := owner("email-connection", "--endpoint", "https://"+liveACSHost); out["status"] != "connected" {
		t.Fatalf("email-connection printed %v", out)
	}
	w.env = nil
	dir := t.TempDir()
	files := map[string]string{
		"senders.json":            `[{"slug": "trade", "address": "trade@example.test", "fromName": "Example Trade"}]`,
		"templates/terms.json":    `{"name": "Trade terms", "purpose": "transactional", "subject": "Your terms, {{fields.companyName}}", "status": "ready"}`,
		"templates/terms.txt":     "Hello {{fields.applicantName}}. Read and accept: {{fields.termsUrl}} until {{fields.termsExpiresOn}}.\n",
		"templates/terms.html":    `<p>Hello {{fields.applicantName}}. <a href="{{fields.termsUrl}}">Read and accept</a> until {{fields.termsExpiresOn}}.</p>`,
		"templates/welcome.json":  `{"name": "Trade welcome", "purpose": "transactional", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":   "Sign in as {{fields.signInEmail}}. Price sheet: {{fields.priceSheetUrl}} \n",
		"templates/rejected.json": `{"name": "Trade rejection", "purpose": "transactional", "subject": "Your application", "status": "ready"}`,
		"templates/rejected.txt":  "Not now, {{fields.companyName}}.\n",
		"templates/closed.json":   `{"name": "Trade removal", "purpose": "transactional", "subject": "Your account", "status": "ready"}`,
		"templates/closed.txt":    "Your account at {{fields.storeName}} is closed.\n",
	}
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, text := range files {
		file(filepath.Join("mail", name), text)
	}
	ids := map[string]string{}
	for _, item := range owner("email-apply", "--account", "self", "--dir", filepath.Join(dir, "mail"))["items"].([]any) {
		one := item.(map[string]any)
		ids[fmt.Sprint(one["slug"])] = fmt.Sprint(one["id"])
	}
	owner("wholesale-settings", "--site", wholesaleSite, "--store", wholesaleStoreID, "--applications", "open")
	const terms, policy, prices = "# Terms\n\nPay in time, ñ.", "Minimum advertised prices.", "| Item | Each |\n| --- | --- |\n| One | 1.00 |"
	for kind, text := range map[string]string{"terms": terms, "map": policy, "price-sheet": prices} {
		merchant("wholesale-document", "--site", wholesaleSite, "--kind", kind, "--version", "2026-12", "--file", file(kind+".md", text))
	}
	merchant("wholesale-program", "--site", wholesaleSite, "--terms", "checked", "--follow-up", "on")
	if out, said := w.deploy(t, ctx, w.merchant, "wholesale-emails", "--site", wholesaleSite, "--store", wholesaleStoreID, "--sender", ids["trade"], "--terms-template", ids["rejected"]); !strings.Contains(said, "does not show the link") {
		t.Fatalf("a template without its link was answered %v, %q", out, said)
	}
	before := w.applies(t, ctx, "Before Co", "before@example.test")
	merchant("wholesale-emails", "--site", wholesaleSite, "--store", wholesaleStoreID, "--sender", ids["trade"], "--terms-template", ids["terms"], "--approved-template", ids["welcome"])
	chosen := owner("wholesale-emails", "--site", wholesaleSite, "--rejected-template", ids["rejected"], "--revoked-template", ids["closed"])
	if emails := chosen["emails"].([]any); len(emails) != 4 || chosen["senderId"] != ids["trade"] || chosen["statement"] == "" {
		t.Fatalf("the emails are chosen as %v", chosen)
	}

	// 2. An applicant from before gets nothing by itself, and the terms when the
	// merchant says so. One who applies now gets them by themselves, once.
	first := w.applies(t, ctx, "First Co", "first@example.test")
	passes("step 2", "first@example.test", 1)
	passes("step 2", "first@example.test", 1)
	passes("step 2", "before@example.test", 0)
	merchant("wholesale-send", "--id", before)
	passes("step 2", "before@example.test", 1)
	if out, said := w.deploy(t, ctx, w.developer, "wholesale-send", "--id", before); said == "" {
		t.Fatalf("a developer sent an email: %v", out)
	}
	mail := acs.sent("first@example.test")[0]
	if mail.From != "trade@example.test" && !strings.Contains(mail.From, "trade@example.test") || mail.Subject != "Your terms, First Co" || !strings.HasPrefix(mail.Text, "Hello Ada Example. Read") || !strings.Contains(mail.HTML, "/wholesale/terms?t=") {
		t.Fatalf("the email is %+v", mail)
	}

	// 3. The link shows the documents as the merchant saved them, and takes one
	// acceptance of what it showed. A new version meanwhile is not accepted unseen.
	link := token("first@example.test", "terms")
	shown := reads("terms", link)
	if p := shown.Data[0].Payload; p.CompanyName != "First Co" || len(p.Documents) != 2 || p.Documents[0].Body != terms || p.Documents[0].SHA256 != program.Digest(terms) ||
		p.Documents[0].Kind != "terms" || p.Documents[1].Kind != "map" || p.Documents[1].Body != policy || p.StatementSha256 != program.Digest(p.Statement) || p.ExpiresAt == "" {
		t.Fatalf("the terms are shown as %+v", p)
	}
	merchant("wholesale-document", "--site", wholesaleSite, "--kind", "map", "--version", "2027-01", "--file", file("map2.md", policy+" Both."))
	accepts("step 3", link, shown, "/wholesale/link-problem?reason=terms_changed")
	accepts("step 3", link, reads("terms", link), "/wholesale/accepted")
	accepts("step 3", link, shown, "/wholesale/link-problem?reason=link_used")
	if a := reads("terms", link); a.Error != "link_used" {
		t.Fatalf("a link that was used answers %q", a.Error)
	}
	if a := reads("priceSheet", link); a.Error != "link_invalid" {
		t.Fatalf("the terms' link on the price sheet answers %q", a.Error)
	}

	// 4. The acceptance is the record's, and stands as the check of the terms: the
	// merchant approves. The buyer hears of it once access was verified.
	out := merchant("wholesale-decide", "--id", first, "--decision", "approve")
	for _, what := range []string{"Terms accepted by the applicant", "Ada Example", "127.0.0.1", "Example Browser/1", shown.Data[0].Payload.Statement} {
		if !strings.Contains(fmt.Sprint(out["record"]), what) {
			t.Fatalf("the record leaves out %q: %v", what, out["record"])
		}
	}
	passes("step 4", "first@example.test", 1)
	merchant("wholesale-record", "--id", first, "--what", "access-verified")
	passes("step 4", "first@example.test", 2)
	sheet := token("first@example.test", "price-sheet")
	if a := reads("priceSheet", sheet); a.Error != "" || a.Data[0].Payload.Document.Body != prices || a.Data[0].Payload.CompanyName != "First Co" || a.Data[0].Payload.Document.PublishedAt == "" {
		t.Fatalf("the price sheet is shown as %+v", a)
	}

	// 5. A removal closes the price sheet at once and is told when it is verified.
	merchant("wholesale-decide", "--id", first, "--decision", "revoke")
	if a := reads("priceSheet", sheet); a.Error != "link_closed" {
		t.Fatalf("a removed buyer's price sheet answers %+v", a)
	}
	passes("step 5", "first@example.test", 2)
	merchant("wholesale-record", "--id", first, "--what", "access-verified")
	passes("step 5", "first@example.test", 3)
	if mail := acs.sent("first@example.test")[2]; mail.Subject != "Your account" || !strings.HasSuffix(mail.Text, " is closed.\n") || strings.Contains(mail.Text, "{{") {
		t.Fatalf("the removal is told by %+v", mail)
	}

	// 6. A rejection is told by the schedule itself, on a workbench, once.
	merchant("wholesale-decide", "--id", before, "--decision", "reject")
	startSourceTestNode(t, ctx, "workbench")
	for deadline := time.Now().Add(3 * time.Minute); len(acs.sent("before@example.test")) == 1; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("three minutes on, the schedule has not told of the rejection")
		}
	}
	passes("step 6", "before@example.test", 2)
	if mail := acs.sent("before@example.test")[1]; mail.Text != "Not now, Before Co.\n" {
		t.Fatalf("the rejection is told by %+v", mail)
	}
	if _, err := w.owner.queries.ExecuteNamed(ctx, "wholesaleMailApplicants", call(t, "builtin wholesaleMailApplicants", nil)); err == nil {
		t.Error("the owner ran the pass")
	}
	emails := fmt.Sprint(merchant("wholesale-application", "--id", before)["emails"])
	if !strings.Contains(emails, "email:terms") || !strings.Contains(emails, "email:rejected") || strings.Contains(emails, "held") {
		t.Fatalf("the application shows the emails %s", emails)
	}

	// 7. The operator sets up the store's worker, here beside a fake store. An
	// approval sets the wholesale tag and a removal takes it away, with nobody
	// recording a check, and the buyer hears of both.
	shopify := fakeshop.New(wholesaleStoreID + ".myshopify.com")
	pin, ok := storeaccess.ParsePin("self/" + wholesaleStoreID + "/" + shopify.Domain)
	if !ok {
		t.Fatal("the pin")
	}
	worker := accessworker.Settings{Credentials: file("pair", `{"client_id":"fixture-app","client_secret":"`+fakeshop.Secret+`"}`),
		Dir: filepath.Join(dir, "access"), Pin: pin, Now: time.Now}
	t.Setenv("MEMQL_WHOLESALE_STORE", pin.String())
	t.Setenv("MEMQL_WHOLESALE_ACCESS_DIR", worker.Dir)
	changes := func(step, id, stands string, tagged ...string) {
		t.Helper()
		for range 2 {
			if _, err := w.bff.Engine().Execute(schedule, "builtin wholesaleSyncAccess()"); err != nil {
				t.Fatalf("%s: %v", step, err)
			}
			if _, err := worker.Pass(ctx, shopify); err != nil {
				t.Fatalf("%s: the worker: %v", step, err)
			}
		}
		if got := shopify.Tagged(storeaccess.Tag); !slices.Equal(got, append([]string{}, tagged...)) {
			t.Fatalf("%s: tagged are %v, want %v", step, got, tagged)
		}
		if app := merchant("wholesale-application", "--id", id); app["access"] != stands {
			t.Fatalf("%s: the buyer's access is %v, want %s", step, app["access"], stands)
		}
	}
	third, typed := w.applies(t, ctx, "Third Co", "third@example.test"), w.applies(t, ctx, "Typed Co", "typed@example.test")
	for range 3 { // two are due and a pass sends one; the schedule may send one too
		if _, err := w.bff.Engine().Execute(schedule, "builtin wholesaleMailApplicants()"); err != nil {
			t.Fatal(err)
		}
	}
	passes("step 7", "third@example.test", 1)
	link3 := token("third@example.test", "terms")
	accepts("step 7", link3, reads("terms", link3), "/wholesale/accepted")
	merchant("wholesale-record", "--id", typed, "--what", "terms-checked", "--reference", "case-3")
	merchant("wholesale-decide", "--id", third, "--decision", "approve")
	merchant("wholesale-decide", "--id", typed, "--decision", "approve")
	changes("step 7", third, "Access verified in the store", "third@example.test")
	if app := merchant("wholesale-application", "--id", typed); app["access"] != "Check access in the store" {
		t.Fatalf("an address nobody proved is %v", app["access"])
	}
	if out := merchant("wholesale-decide", "--id", third, "--decision", "revoke"); !strings.Contains(fmt.Sprint(out["record"]), "Done by the store's worker") {
		t.Fatalf("the record does not say who checked: %v", out["record"])
	}
	changes("step 7", third, "Verified no access in the store")

	// No node logged a token, an address of an applicant or what they typed.
	for _, path := range nodeLogPaths(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{link, sheet, link3, "first@", "before@", "third@", "Ada Example", "First Co"} {
			if strings.Contains(string(raw), private) {
				t.Errorf("%s holds %q", filepath.Base(path), private)
			}
		}
	}
}
