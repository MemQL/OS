//go:build live

package live

// team_pages_live_test.go -- the pages about who has the instance, in a browser and on running nodes.
// The Owner hands the instance on and stays as the Manager. The next Owner has them stop, names a
// Manager from the team and one by letter, and comes back by a way that the Manager starts. A member
// leaves. Each call refuses something once, and its page says so in a sentence. The day that a way
// back waits passes when the test says so.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/secret"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestTeamPagesLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	const osPage, identityHost = "https://os.example.test", "identity.example.test"
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	t.Cleanup(auth.SetPlacesDecide(true))
	dsn := dbtest.EmptyDatabase(t, "the pages about the team")
	for name, value := range map[string]string{
		auth.PlacesEnv: "on", "MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), secret.EnvMasterKey: hex.EncodeToString(master),
		"MEMQL_DOMAIN": "example.test", "MEMQL_IDENTITY_BOOTSTRAP_DOMAIN": "example.test", "MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": osPage,
		"MEMQL_IDENTITY_BASE_URL": "https://" + identityHost, "MEMQL_IDENTITY_VERIFIER_EXPECTED_ISSUER": "https://" + identityHost,
	} {
		t.Setenv(name, value)
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = db.Close() })

	// An instance with an Owner and members, one of them suspended.
	_, first, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+first)
	_, bff, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwnerAt(t, ctx, first, "https://"+identityHost, "owner@example.test")
	owner.connect(t, ctx, api)
	const endpoint = "https://" + liveACSHost
	owner.mustRows(t, ctx, "emailSetConnection", call(t, "builtin emailSetConnection", fm{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)}))
	members := map[string]*livePerson{}
	for _, name := range []string{"ana", "ben", "cleo", "dan"} {
		members[name] = enrolAs(t, ctx, first, owner, name, "user")
	}
	suspend(t, ctx, owner, "dan", true)
	ownersApart(t, endpoint, func() error {
		t.Setenv("MEMQL_IDENTITY_BROWSER_ORIGIN", osPage)
		out, err := exec.CommandContext(ctx, "bin/os-identity", "owner-roles", "separate").CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w\n%s", err, out)
		}
		return nil
	})
	_, hosted, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_OS_PAGE", "on") // the node that serves the page is told, and the others are not
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	t.Setenv("MEMQL_OS_PAGE", "")
	b := startBrowser(t, ctx, "os.example.test", map[string]string{"os.example.test": sites, identityHost: hosted, "api.example.test": bff})
	person := func(name string, p *livePerson) *inFront { t.Helper(); return b.person(t, name, p, identityHost) }

	// letter is the link with these words in a letter to somebody, which none had before.
	had := map[string]bool{}
	letter := func(address, link string) string {
		t.Helper()
		find := regexp.MustCompile(regexp.QuoteMeta(osPage+link) + `\S+`)
		for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			for _, mail := range acs.sent(address) {
				if found := find.FindString(mail.Text); found != "" && !had[found] {
					had[found] = true
					return found
				}
			}
		}
		var got []string
		for _, mail := range acs.sent(address) {
			got = append(got, mail.Subject)
		}
		t.Fatalf("no letter to %s has a link to %s. There were %q", address, link, got)
		return ""
	}
	// is requires what the record of a person says: their place, which the account has for the Owner,
	// whether they are active and, where it is given, who brought them in.
	is := func(id, place string, active bool, broughtInBy string) {
		t.Helper()
		var got struct{ place, by string }
		var acts bool
		if err := db.QueryRowContext(ctx, `SELECT coalesce(payload->>'place', ''), payload->>'active' = 'true', coalesce(payload->>'broughtInBy', '') FROM "`+theRecords+`"
			WHERE concept = $1 AND id = $2 ORDER BY "createdAt" DESC LIMIT 1`, userKind, userKind+":"+id).Scan(&got.place, &acts, &got.by); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if by := strings.TrimPrefix(got.by, userKind+":"); got.place != place || acts != active || broughtInBy != "" && by != broughtInBy {
			t.Errorf("%s is %q, active %v, brought in by %q. Want %q, %v, %q", id, got.place, acts, by, place, active, broughtInBy)
		}
	}
	idOf := func(address string) (id string) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT id FROM "`+theRecords+`" WHERE concept = $1 AND payload->>'primaryEmail' = $2 ORDER BY "createdAt" DESC LIMIT 1`, userKind, address).Scan(&id); err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		return strings.TrimPrefix(id, userKind+":")
	}

	// home waits until somebody is signed in, and puts off the look that they are asked for first.
	home := func(p *inFront) {
		t.Helper()
		p.until("home", func() bool {
			p.js(`document.querySelector('[data-action="not-now"]')?.click()`)
			return p.step() == "home"
		})
	}

	// 1. The Owner hands on. Somebody suspended can't take it. Ana is the Owner's own team.
	olga := person("the first Owner", owner)
	olga.opens(osPage + "/identity/ownership")
	olga.signsIn()
	olga.at("both")
	olga.goes("technical", "transfer-instance")
	olga.types("email", "dan@example.test")
	olga.goes("next", "team")
	olga.goes("next", "confirm", "dan@example.test")
	olga.does("send")
	olga.refused("transfer-instance", "suspended")
	olga.types("email", "next@example.test")
	olga.goes("next", "team")
	olga.picks("ana")
	olga.goes("next", "confirm", "next@example.test", "ana")
	olga.goes("send", "pending", "next@example.test")

	link := letter("next@example.test", "/identity/setup#handoff=")
	nina := person("the next Owner", nil)
	nina.opens(link)
	nina.at("offer")
	nina.goes("next", "former", "ana", "brought back within")
	nina.chooses("former", "manager")
	nina.goes("next", "new", "the Manager", "ana")
	nina.types("name", "Nina Next")
	nina.goes("accept", "accepted")
	nextID, firstID := idOf("next@example.test"), idOf("owner@example.test")
	is(nextID, "", true, "")
	is(firstID, "manager", true, "")
	is("ana", "member", true, firstID)
	late := person("somebody with a link that was used", nil)
	late.opens(link)
	late.at("unavailable", "ask the Owner for another invitation")
	late.opens(osPage + "/identity/setup")
	late.at("again", "Open the link in your letter once more")

	// 2. The Manager brings somebody in, and does not decide who is the Manager.
	olga.opens(osPage + "/identity/manager")
	olga.refused("not-done", "Only the Owner decides who is the Manager")
	owner.passkey.signCount += 1000
	owner.signIn(t, ctx, hosted, "manager")
	owner.connect(t, ctx, api)
	enrolAs(t, ctx, hosted, owner, "eva", "user")
	is("eva", "member", true, firstID)

	// 3. The Owner has them stop. Ana is kept and Eva goes.
	nina.does("leave")
	nina.signsIn()
	home(nina)
	nina.at("home", "People")
	page := `<!doctype html><title>MemQL OS</title><div id="app" data-step="memql-os">MemQL OS</div>`
	b.front.Store(&page)
	nina.goes("people", "memql-os")
	if at := nina.js(`location.href`); at != osPage+"/#people" {
		t.Errorf("People opens %s", at)
	}
	b.front.Store(nil)
	nina.opens(osPage + "/identity/manager")
	nina.at("manager")
	nina.goes("end", "end", "brought back within")
	nina.chooses("end", "member")
	nina.goes("next", "roles")
	nina.press("li[data-item] [data-item-action]")
	nina.goes("next", "keep", "ana", "eva")
	nina.chooses("keep", "some")
	nina.goes("next", "people")
	nina.picks("ana")
	nina.goes("next", "end-confirm", "Leaves at once", "eva", "brought back within")
	nina.goes("stop", "ended")
	is(firstID, "member", true, "")
	is("ana", "member", true, nextID)
	is("eva", "", false, firstID)

	// 4. A Manager from the team, by a letter to them, and then somebody new.
	nina.goes("read", "choose")
	nina.picks("ben")
	nina.at("confirm", "ben@example.test")
	nina.goes("send", "invited", "ben@example.test")
	link = letter("ben@example.test", "/identity/setup#manager=")
	ben := person("Ben", members["ben"])
	ben.opens(link)
	ben.at("existing")
	ben.goes("accept", "accepted")
	is("ben", "manager", true, "")
	late.opens(link)
	late.refused("over", "over")
	nina.opens(osPage + "/identity/manager")
	nina.at("manager", "ben")
	nina.goes("end", "end")
	nina.chooses("end", "gone")
	nina.goes("next", "end-confirm", "not on the team any more")
	nina.goes("stop", "ended")
	is("ben", "", false, "")
	nina.goes("read", "choose")
	for end := time.Now().Add(80 * time.Second); ; time.Sleep(5 * time.Second) { // an invitation a minute
		nina.at("choose")
		nina.types("email", "mia@example.test")
		nina.does("address")
		nina.until("an answer", func() bool {
			return nina.step() == "confirm" || nina.js(`document.querySelector('.mi-notice')?.innerText`) != ""
		})
		if nina.step() == "confirm" {
			break
		}
		if !strings.Contains(nina.says(), "minute") || time.Now().After(end) {
			t.Fatalf("Mia can't be invited:\n%s", nina.says())
		}
	}
	nina.goes("send", "invited", "mia@example.test")
	mia := person("Mia", nil)
	mia.opens(letter("mia@example.test", "/identity/setup#manager="))
	mia.at("new")
	mia.types("name", "Mia Chen")
	mia.goes("accept", "accepted")
	is(idOf("mia@example.test"), "manager", true, "")

	// 5. A member leaves. Their passkey has ended with that. The Owner can't leave.
	cleo := person("Cleo", members["cleo"])
	cleo.opens(osPage + "/identity/leave")
	cleo.signsIn()
	cleo.at("leave", "bring you back within")
	cleo.goes("leave", "left")
	is("cleo", "", false, "")
	cleo.opens(osPage + "/")
	cleo.signsIn()
	cleo.until("why", func() bool { return strings.Contains(cleo.says(), "That passkey wasn't accepted") })
	dan := person("Dan", members["dan"])
	dan.opens(osPage + "/")
	dan.signsIn()
	dan.until("why", func() bool { return strings.Contains(dan.says(), "Your access is suspended") })
	nina.opens(osPage + "/identity/leave")
	nina.refused("owner", "Somebody has to own the instance")

	// 6. The Manager starts a way back and ends it, and another one has to wait for a day.
	aDayPasses := func() {
		t.Helper()
		for _, statement := range []string{`UPDATE identity_way_back SET letter_at = letter_at - interval '25 hours'`,
			`UPDATE identity_letter SET due_at = due_at - interval '25 hours', settled_at = settled_at - interval '25 hours'`} {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	mia.does("leave")
	mia.signsIn()
	home(mia)
	mia.opens(osPage + "/identity/way-back")
	mia.at("manager")
	mia.goes("instance", "instance")
	mia.goes("start", "instance-on", "0 of 30", "Went out on") // the page looks again by itself
	mia.goes("end", "end")
	mia.goes("stop", "manager")
	aDayPasses()
	mia.goes("link", "link")
	mia.goes("start", "link-on", "Went out on")
	nina.opens(osPage + "/identity/way-back")
	nina.at("owner", "The link for the Owner")
	mia.goes("end", "end")
	mia.goes("stop", "manager")
	mia.goes("link", "link")
	mia.does("start")
	mia.refused("manager", "day")
	aDayPasses()

	// 7. The Owner has lost their passkey, and comes back with the link.
	mia.goes("link", "link")
	mia.goes("start", "link-on", "Went out on")
	nina.losesTheDevice()
	aDayPasses()
	nina.opens(letter("next@example.test", "/identity/enroll#code="))
	nina.at("start")
	nina.goes("create", "done")
	nina.does("signin")
	nina.signsIn()
	home(nina)
	nina.opens(osPage + "/identity/way-back")
	nina.at("owner", "Today")
	mia.opens(osPage + "/identity/way-back")
	mia.at("manager")
	if strings.Contains(mia.says(), "Went out") {
		t.Errorf("the way back goes on after the Owner's sign-in:\n%s", mia.says())
	}
	is(nextID, "", true, "")
}
