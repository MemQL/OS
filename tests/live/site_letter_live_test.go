//go:build live

package live

// site_letter_live_test.go -- whoever came in by the link of an invitation makes no access
// code of a website before they have signed in by a letter once, on running nodes. The link
// can have reached somebody else, and a code opens the closed part of a website to anybody
// who has it, long after the person with the address has signed in. It opens nothing any more
// once the organization of the website is closed.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/siteaccess"
)

func TestAWebsiteWaitsForTheLetterLive(t *testing.T) { eachWay(t, testAWebsiteWaitsForTheLetterLive) }

func testAWebsiteWaitsForTheLetterLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	const mia, host = "mia@example.test", "desk.example.test"
	// Where places decide there is one organization.
	account := "workshop"
	if auth.PlacesDecide() {
		account = "self"
	}
	gatedPackage(t, account)
	dsn := dbtest.EmptyDatabase(t, "a website after a letter")
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp",
		"MEMQL_GENERATED_CHANGES": "on"} {
		t.Setenv(setting, value)
	}
	letters := mailbox(t)
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	t.Setenv("LIVE_SIGNIN_HTTP", signIn)
	t.Setenv("LIVE_API_HTTP", web)

	// A client's website, whose operator has given it access codes.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	if !auth.PlacesDecide() {
		owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "workshop", "name": "Workshop"}))
		access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "workshop"}))[0]
		owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", fm{"accountId": "workshop", "operation": "apps", "apps": []string{"app:interface", "app:people", "app:deployables"}, "revision": access["revision"]}))
	}
	gatedDesk(t, ctx, db, owner, account, host)
	// The owner invites somebody to look after it, and whoever has the link comes.
	whoever := comesByTheLink(t, ctx, owner, signIn, api, account, "admin", mia)
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, theId(t, ctx, whoever), "deployables/access")
	}

	// makes asks for a code that is good for a year, and answers the refusal, or "".
	makes := func(p *livePerson, code string) string {
		t.Helper()
		asked := fm{"accountId": account, "siteId": "desk", "section": "siteAccess", "selection": "gate-reports"}
		page, err := p.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", asked))
		if err == nil {
			asked["operation"], asked["revision"] = "issueAccess", page.Rows()[0]["revision"]
			asked["passLabelKey"], asked["passSubjectKey"], asked["passMinutesKey"], asked["passDigestKey"] = "Reports", "", "527040", siteaccess.Digest(code)
			_, err = p.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", asked))
		}
		var reply *client.QueryError
		if err == nil {
			return ""
		} else if !errors.As(err, &reply) {
			return err.Error()
		}
		return reply.ProtocolCode
	}
	// asks is a browser that nobody is signed in on, and opens gives the code there.
	asks := func(path string, body fm, cookies ...*http.Cookie) shellAnswer {
		t.Helper()
		return pageRequest{method: http.MethodPost, address: sites, host: host, origin: "https://" + host, path: "/_memql/access" + path, body: body, cookies: cookies}.send(t, ctx)
	}
	opens := func(code string) shellAnswer {
		t.Helper()
		return asks("", fm{"code": code})
	}
	early, late, good := siteaccess.Digest("before the letter"), siteaccess.Digest("over the old stream"), siteaccess.Digest("after the letter")
	for _, code := range []string{early, late, good} {
		connectionSecret("access code", code)
	}
	if refused := makes(whoever, early); refused != memql.ErrOwnAddressNotShown.Code {
		t.Errorf("whoever came by a link makes an access code: refused %q", refused)
	}
	// The person whose address it is signs in by the letter that comes to it.
	person := comesByTheLetter(t, ctx, letters, sendsLetters(t, ctx, letters, owner, api), mia)
	person.connect(t, ctx, api)
	if refused := makes(whoever, late); refused == "" {
		t.Error("after the letter the stream from before it makes an access code")
	} else {
		t.Logf("after the letter the stream from before it is refused an access code with %q", refused)
	}
	if refused := makes(person, good); refused != "" {
		t.Errorf("after the letter the person makes no access code: %q", refused)
	}
	for code, want := range map[string]int{early: http.StatusForbidden, late: http.StatusForbidden, good: http.StatusOK} {
		if status := opens(code).status; status != want {
			t.Errorf("the website answers %d to the code of %q, want %d", status, map[string]string{early: "before", late: "the old stream", good: "after"}[code], want)
		}
	}
	// Whoever has come in reads what is there, until the website's organization is closed.
	inside := (&http.Response{Header: opens(good).header}).Cookies()
	for _, one := range []struct {
		status string
		want   int
	}{{"active", http.StatusOK}, {"archived", http.StatusForbidden}} {
		if one.status == "archived" {
			if auth.PlacesDecide() {
				break // nobody closes the one organization
			}
			owner.mustRows(t, ctx, "archiveClientAccount", call(t, "mutation archiveClientAccount", fm{"accountId": "workshop"}))
		}
		if got := asks("/call", fm{"call": "reports", "args": fm{}}, inside...); got.status != one.want {
			t.Errorf("while its organization is %s the closed part answers %d %s, want %d", one.status, got.status, got.body, one.want)
		}
	}
}

// gatedPackage mounts what a package brings with a website that has a closed part, and lets the
// website desk in account have access codes to it. Whatever starts after it has both.
func gatedPackage(t *testing.T, account string) {
	t.Helper()
	const gate = `@accessGate(deployable="desk", gate="reports")
@cache(0)
@serverOnly
query brief reports {
 args {
  siteId string!
  accessCodeId string!
 }
 filter row => row.siteId == args.siteId && row.accessCodeId == args.accessCodeId
 shape briefFull
}`
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "gatefixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"memql.toml":     "memql = \"1.0\"\nedition = \"2026\"\n",
		"queries.memql":  gate,
		"concepts.memql": "@serverWritten\nconcept brief {\n siteId string!\n accessCodeId string!\n topic string!\n}",
		"shapes.memql":   "@row\nshape brief briefFull {\n row.id\n topic\n}",
	} {
		if err := os.WriteFile(filepath.Join(root, "gatefixture", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MEMQL_DSL_PATH", root)
	if mounted := dsl.MountRuntimeDomainsFromEnv(nil); len(mounted) != 1 {
		t.Fatal("the package's domain is not there")
	}
	t.Cleanup(func() { dsl.UnregisterTree("gatefixture") })
	bound, _ := json.Marshal([]siteaccess.Binding{{Account: "v1:accounts:account:" + account, Site: "v1:deployables:site:desk", Package: "v1:deployables:package:p", Deployable: "desk", Domain: "gatefixture",
		Manifest: siteaccess.Digest("queries.memql=" + siteaccess.Digest(gate) + "\n")}})
	t.Setenv("MEMQL_SITE_ACCESS", string(bound))
}

// gatedDesk is the website desk of account at host, live, from that package.
func gatedDesk(t *testing.T, ctx context.Context, db *sql.DB, owner *livePerson, account, host string) {
	t.Helper()
	schema, err := os.ReadFile("deployables/siteaccess/schema.sql")
	if err == nil {
		_, err = db.ExecContext(ctx, string(schema))
	}
	if err != nil {
		t.Fatal(err)
	}
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": "desk", "hostname": host, "accountId": account, "kind": "static", "bundleRef": "blob://sites/desk/v1/", "status": "live"}))
	if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = payload || '{"packageId": "v1:deployables:package:p", "packageDeployableName": "desk"}' WHERE id = 'v1:deployables:site:desk'`); err != nil {
		t.Fatal(err)
	}
}
