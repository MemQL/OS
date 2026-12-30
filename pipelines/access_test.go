package pipelines_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	_ "github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// Before a source's connection is replaced or its pipeline is queued, what the
// person may do is read once more, and the source and its website too. When a read
// fails there, or the time runs out, nothing is written. They are not told that it
// was not theirs to do, or that something has changed.
func TestNoSourceIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoSourceIsRefusedForWhatWasNotRead)
}

func testNoSourceIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const source, site = "v1:deployables:package:shop", "v1:deployables:site:shop"
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		for _, id := range discoverytest.Accounts() {
			account := "v1:accounts:account:" + id
			e := discoverytest.Instance(t, role, false, "",
				discoverytest.Row{Kind: "v1:deployables:package", ID: "shop", Fields: map[string]any{
					"accountId": account, "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
					"status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person}},
				discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
					"accountId": account, "packageId": source, "hostname": "shop.example.test", "kind": "static", "status": "live"}})
			call := discoverytest.CallIn(role, id, nil)
			checks, gone, err := pipelines.Rechecks(call, e, discoverytest.Person, source, site)
			if err != nil {
				t.Fatal(err)
			}
			for what, check := range checks {
				discoverytest.NeverRefused(t, fmt.Sprintf("%s in %s for its %s", what, id, role), call, check)
			}
			if err := gone(call); !errors.Is(err, memql.ErrRowVersionChanged) {
				t.Errorf("a pipeline in %s for its %s, whose website is gone: %v", id, role, err)
			}
		}
	}
}

// actingForADeveloper are the calls of a developer's badge at a shared terminal and of a
// program that runs for them. Each has their role and is not their own session.
func actingForADeveloper() map[string]context.Context {
	calls := map[string]context.Context{}
	for who, claims := range map[string]map[string]any{
		"a badge":   {"class": "badge", "role_ceiling": "developer"},
		"a program": {"class": "app_session"},
	} {
		claims["sub"], claims["role"] = discoverytest.Person, "developer"
		calls[who] = auth.ContextWithAccess(discoverytest.CallIn(auth.RoleDeveloper, "self", claims), auth.FallbackFromClaims(claims))
	}
	return calls
}

// A client may run the mutation that takes a credential back, or write the row itself.
// The row's guard asks both whether the person came as themselves, so no badge of theirs
// and no program that runs for them takes it back. The server notes each use of it all the
// same, whomever it works for.
func TestNoWriteByABadgeOrAProgramTakesACredentialBack(t *testing.T) {
	discoverytest.BothWays(t, testNoWriteByABadgeOrAProgramTakesACredentialBack)
}

func testNoWriteByABadgeOrAProgramTakesACredentialBack(t *testing.T) {
	const kind, person = "v1:pipelines:sourceCredential", "v1:identity:user:" + discoverytest.Person
	e := discoverytest.Instance(t, auth.RoleDeveloper, false, "", discoverytest.Row{Kind: kind, ID: "token", Fields: map[string]any{
		"ownerUserId": person, "host": "github.com", "label": "sample", "encryptedValue": "sealed", "fingerprint": "...mple", "status": "active"}})
	own := discoverytest.CallIn(auth.RoleDeveloper, "self", nil)
	for _, write := range []string{
		`mutation revokeSourceCredential(credentialId="token")`,
		`insert("` + kind + `", id="token", payload={"status": "revoked"})`,
	} {
		if _, err := e.Execute(own, write); err != nil {
			t.Errorf("%s by the person: %v", write, err)
		}
		for who, call := range actingForADeveloper() {
			if _, err := e.Execute(call, write); !auth.IsPersonSessionRequired(err) {
				t.Errorf("%s by %s: %v, want its refusal", write, who, err)
			}
		}
	}
	for who, call := range actingForADeveloper() {
		server := auth.ContextWithInternalOrigin(auth.ContextWithUserActor(call, person))
		if _, err := e.Execute(server, `mutation touchSourceCredential(credentialId="token", lastUsedAt="2026-01-01T00:00:00Z")`); err != nil {
			t.Errorf("the server's note of a use for %s: %v", who, err)
		}
	}
}

// A source that names a token, or deploys by itself, is read with it, or built, when nobody is
// there. So every write that sets one up, brings one back, changes where it points or turns its
// deployment on is refused to a badge at a shared terminal and to a program that runs for the
// owner, before a token is read or GitHub is asked. Both still turn that deployment off and
// change a source that has neither. The person does all of it, and the server's own writes are
// not asked.
func TestASourceThatWorksWhenNobodyIsThereIsSetUpByAPerson(t *testing.T) {
	discoverytest.RolesDecide(t)
	const kind, credential, person = "v1:deployables:package", "v1:pipelines:sourceCredential", "v1:identity:user:" + discoverytest.Person
	const client = "v1:accounts:account:" + discoverytest.Client
	var used []string // the tokens that were read, and what GitHub was asked
	token := sampleRepositories(t, func(what string) { used = append(used, what) })
	source := func(id, status, credentialID string, deploys bool) discoverytest.Row {
		return discoverytest.Row{Kind: kind, ID: id, Fields: map[string]any{
			"accountId": "v1:accounts:account:self", "name": id, "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
			"credentialId": credentialID, "autoDeploy": deploys, "status": status, "ownerUserId": person}}
	}
	e := discoverytest.Instance(t, auth.RoleDeveloper, false, "", token("one", person), token("two", person),
		source("named", "active", credential+":one", false), source("automatic", "active", "", true), source("plain", "active", "", false),
		source("archived", "archived", credential+":one", false))
	sourcesOf(t, e)
	own := discoverytest.CallIn(auth.RoleDeveloper, "self", nil)
	row := func(id, fields string) string {
		return `insert("` + kind + `", id="` + id + `", payload={` + fields + `})`
	}
	create := func(more string) string {
		return `mutation createPackage(packageId="new", accountId="self", name="new", sourceKind="repo", repoUrl="https://github.com/example/new", repoRef="main"` + more + `)`
	}
	register := func(id, more string) string {
		return `builtin packageRegisterSource(packageId="` + id + `", accountId="self", repoUrl="https://github.com/example/shop", repoRef="main"` + more + `)`
	}
	for _, c := range []struct {
		write            string
		refused, checked bool // a badge and a program are refused; the repository is checked
	}{
		// A new source.
		{create(`, credentialId="` + credential + `:two"`), true, true},
		{create(`, autoDeploy=true`), true, true},
		{create(``), false, true},
		{register("named", `, credentialId="one"`), true, true},
		{register("plain", ``), false, true},
		// The token of a source.
		{row("plain", `"credentialId": "`+credential+`:two"`), true, true},
		{row("named", `"credentialId": "`+credential+`:two"`), true, true},
		{row("named", `"credentialId": ""`), true, true},
		{row("automatic", `"credentialId": "`+credential+`:two"`), true, true},
		{row("named", `"credentialId": "`+credential+`:one", "repoRef": "main"`), false, false}, // as it is
		// Where it points.
		{row("named", `"repoUrl": "https://github.com/example/other"`), true, true},
		{row("named", `"repoRef": "other"`), true, true},
		{row("named", `"accountId": "`+client+`"`), true, true},
		{row("automatic", `"repoUrl": "https://github.com/example/other"`), true, true},
		{row("automatic", `"repoRef": "other"`), true, true},
		{row("automatic", `"accountId": "`+client+`"`), true, true},
		{row("plain", `"repoUrl": "https://github.com/example/other"`), false, true},
		{row("plain", `"repoRef": "other"`), false, true},
		{row("plain", `"accountId": "`+client+`"`), false, true},
		// Whether it deploys by itself.
		{`builtin packageSetAutoDeploy(packageId="plain", autoDeploy=true)`, true, false},
		{`builtin packageSetAutoDeploy(packageId="named", autoDeploy=true)`, true, false},
		{`builtin packageSetAutoDeploy(packageId="automatic", autoDeploy=true)`, true, false},
		{`builtin packageSetAutoDeploy(packageId="automatic", autoDeploy=false)`, false, false},
		{`builtin packageSetAutoDeploy(packageId="named", autoDeploy=false)`, false, false},
		{`mutation setPackageAutoDeploy(packageId="plain", autoDeploy=true)`, true, false},
		{row("plain", `"autoDeploy": true`), true, false},
		{row("automatic", `"autoDeploy": false`), false, false},
		{row("automatic", `"autoDeploy": false, "repoRef": "other"`), false, true},
		// Whether it is in use.
		{row("archived", `"status": "active"`), true, true},
		{row("named", `"status": "archived"`), false, false},
	} {
		used = nil
		if _, err := e.Execute(own, c.write); err != nil || (used != nil) != c.checked {
			t.Errorf("%s by the person: %v, after %q", c.write, err, used)
		}
		for who, call := range actingForADeveloper() {
			used = nil
			_, err := e.Execute(call, c.write)
			if c.refused && (!auth.IsPersonSessionRequired(err) || used != nil) || !c.refused && (err != nil || (used != nil) != c.checked) {
				t.Errorf("%s by %s: %v, after %q; want its refusal: %t", c.write, who, err, used, c.refused)
			}
		}
	}
	for who, call := range actingForADeveloper() {
		server := auth.ContextWithInternalOrigin(auth.ContextWithUserActor(call, person))
		if _, err := e.Execute(server, `mutation setSourceConnection(packageId="named", credentialId="`+credential+`:two", latestKnownVersion="b", updateAvailable=true, versionTime="2026-02-01T00:00:00Z")`); err != nil {
			t.Errorf("the server's own write for %s: %v", who, err)
		}
	}
}

// Whoever owns the instance checks, archives and restores a repository of its own organization that
// somebody else added. It is read with the token of whoever added it, as its automatic builds are.
// They do not check that connection as if it were theirs, and nobody has any use for a review that
// was made for somebody else.
func TestWhoeverOwnsTheInstanceLooksAfterARepositoryOfSomebodyElse(t *testing.T) {
	discoverytest.RolesDecide(t)
	const adder, theirs = "v1:identity:user:adder", "v1:pipelines:sourceCredential:theirs"
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	for _, c := range []struct {
		role       auth.Role
		in         string
		looksAfter bool
	}{
		{auth.RoleOwner, "self", true}, {auth.RoleOwner, discoverytest.Client, false}, {auth.RoleDeveloper, "self", false},
	} {
		for operation, status := range map[string]string{"checkSource": "active", "archiveSource": "active", "restoreSource": "archived"} {
			var asked []string // what GitHub was asked, and with which token
			token := sampleRepositories(t, func(what string) {
				if what != "theirs" {
					asked = append(asked, what)
				}
			})
			e := discoverytest.Instance(t, c.role, false, "", append(somebodyIn(c.in, "adder", auth.RoleDeveloper), token("theirs", adder), discoverytest.Row{Kind: "v1:deployables:package", ID: "shop", Fields: map[string]any{
				"accountId": "v1:accounts:account:" + c.in, "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
				"credentialId": theirs, "autoDeploy": false, "status": status, "ownerUserId": adder}})...)
			sources := sourcesOf(t, e)
			call := discoverytest.CallIn(c.role, c.in, nil)
			found, err := e.Execute(call, `query packageById(packageId="v1:deployables:package:shop")`)
			if err != nil {
				t.Fatal(err)
			}
			row := memql.MaterializeRows(found.OutputPayload())[0]
			review, ok := pipelines.ReviewSourceTracking(call, row, "v1:identity:user:"+discoverytest.Person)
			if ok != c.looksAfter {
				t.Fatalf("%s in %s looks after it: %v", c.role, c.in, ok)
			}
			if !ok {
				review, _ = pipelines.ReviewSourceTracking(t.Context(), row, adder)
			}
			refusal := map[bool]error{true: memql.ErrCapabilityNotHeld, false: memql.ErrRowVersionChanged}[c.looksAfter]
			if connection, ok := review.Connection(theirs, time.Now()); !ok || !errors.Is(sources.ChangeConnection(call, connection), refusal) || asked != nil {
				t.Errorf("%s in %s checked the connection of somebody else, after %q", c.role, c.in, asked)
			}
			err = sources.ChangeTracking(call, review, operation)
			if want := map[bool]error{false: memql.ErrRowVersionChanged}[c.looksAfter]; !errors.Is(err, want) || (asked != nil) != (c.looksAfter && operation != "archiveSource") {
				t.Errorf("%s by the %s in %s: %v, after %q", operation, c.role, c.in, err, asked)
			}
			for _, what := range asked {
				if !strings.HasPrefix(what, "Bearer theirs ") {
					t.Errorf("%s by the %s asked GitHub %q", operation, c.role, what)
				}
			}
		}
	}
}

// A source that is read with somebody else's connection is connected again, or pointed elsewhere,
// with a connection of the caller's own, and says from then on whose it is. The Instance Owner does
// that, and whoever added the source. Once its connection has ended, everybody connects it again who
// may change repositories there, and that is all they change. Nobody names somebody else's
// connection or keeps it for another repository, and GitHub is never asked with it. No client writes
// who connected a source, or that its connection has ended.
func TestASourceIsConnectedWithAConnectionOfOnesOwn(t *testing.T) {
	discoverytest.RolesDecide(t)
	const kind, credential = "v1:deployables:package", "v1:pipelines:sourceCredential"
	const adder, person = "v1:identity:user:adder", "v1:identity:user:" + discoverytest.Person
	const mine, elsewhere = `"credentialId": "` + credential + `:mine"`, `"repoRef": "other"`
	const inUse, gone, theAdder = false, true, true
	for _, c := range []struct {
		role        auth.Role
		added       bool // by whoever calls, and connected by somebody else since
		ended       bool
		repository  string
		change      string
		refused     bool
		connectedBy string
	}{
		{auth.RoleOwner, false, inUse, "example/shop", elsewhere, true, ""},
		{auth.RoleOwner, false, inUse, "example/shop", mine, false, person},
		{auth.RoleOwner, false, inUse, "example/shop", mine + ", " + elsewhere, false, person},
		{auth.RoleOwner, false, inUse, "example/shop", mine + `, "repoUrl": "https://github.com/example/other"`, false, person},
		{auth.RoleOwner, false, inUse, "example/shop", `"credentialId": ""`, false, ""},
		{auth.RoleOwner, false, inUse, "example/shop", `"credentialId": "` + credential + `:second"`, true, ""},
		{auth.RoleOwner, false, gone, "example/shop", mine, false, person},
		{auth.RoleOwner, false, gone, "example/shop", elsewhere, true, ""},
		{auth.RoleOwner, false, inUse, "MemQL/OS", mine, false, person},
		{auth.RoleOwner, false, gone, "MemQL/OS", mine + `, "repoUrl": "https://github.com/example/other"`, false, person},
		{auth.RoleOwner, false, inUse, "MemQL/OS", `"credentialId": ""`, true, ""},
		{auth.RoleDeveloper, false, inUse, "example/shop", mine, true, ""},
		{auth.RoleDeveloper, false, gone, "example/shop", mine, false, person},
		{auth.RoleDeveloper, false, gone, "example/shop", `"credentialId": ""`, false, ""},
		{auth.RoleDeveloper, false, gone, "example/shop", mine + ", " + elsewhere, true, ""},
		{auth.RoleDeveloper, false, gone, "example/shop", mine + `, "accountId": "v1:accounts:account:` + discoverytest.Client + `"`, true, ""},
		{auth.RoleDeveloper, false, gone, "example/shop", elsewhere, true, ""},
		{auth.RoleDeveloper, false, gone, "example/shop", `"credentialId": "` + credential + `:second"`, true, ""},
		{auth.RoleDeveloper, false, gone, "MemQL/OS", mine, false, person},
		{auth.RoleDeveloper, false, gone, "MemQL/OS", mine + `, "repoUrl": "https://github.com/example/other"`, true, ""},
		{auth.RoleDeveloper, theAdder, inUse, "example/shop", mine + ", " + elsewhere, false, ""},
		{auth.RoleDeveloper, theAdder, inUse, "example/shop", elsewhere, true, ""},
		{auth.RoleAdmin, false, gone, "example/shop", mine, true, ""},
		{auth.RoleDeveloper, theAdder, gone, "example/shop", `"connectionEnded": ""`, true, ""},
		{auth.RoleDeveloper, theAdder, gone, "example/shop", `"connectionEndedAt": ""`, true, ""},
		{auth.RoleDeveloper, theAdder, inUse, "example/shop", `"connectionEnded": "person"`, true, ""},
		{auth.RoleDeveloper, theAdder, inUse, "example/shop", `"connectionToldAt": "2026-01-01T00:00:00Z"`, true, ""},
		{auth.RoleOwner, theAdder, inUse, "example/shop", `"connectedBy": "` + person + `"`, true, ""},
		{auth.RoleOwner, theAdder, inUse, "example/shop", `"connectedBy": ""`, true, ""},
	} {
		var asked []string // what GitHub was asked, and with which token
		token := sampleRepositories(t, func(what string) {
			if strings.Contains(what, "/") {
				asked = append(asked, what)
			}
		})
		source := map[string]any{"accountId": "v1:accounts:account:self", "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/" + c.repository, "repoRef": "main",
			"credentialId": credential + ":theirs", "autoDeploy": false, "status": "active", "ownerUserId": adder}
		if c.added {
			source["ownerUserId"], source["connectedBy"] = person, adder
		}
		if c.ended {
			source["connectionEnded"], source["connectionEndedAt"], source["connectionToldAt"] = "person", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"
		}
		e := discoverytest.Instance(t, c.role, false, "", append(somebodyIn("self", "adder", auth.RoleDeveloper), token("theirs", adder), token("second", adder), token("mine", person),
			discoverytest.Row{Kind: kind, ID: "shop", Fields: source})...)
		sourcesOf(t, e)
		who := fmt.Sprintf("%s by the %s, who added it: %v, ended: %v, on %s", c.change, c.role, c.added, c.ended, c.repository)
		written, err := e.Execute(discoverytest.CallIn(c.role, "self", nil), `insert("`+kind+`", id="shop", payload={`+c.change+`})`)
		for _, what := range asked {
			if !strings.HasPrefix(what, "Bearer mine ") && !strings.HasPrefix(what, " ") {
				t.Errorf("%s: GitHub is asked %q", who, what)
			}
		}
		if c.refused {
			if err == nil || asked != nil {
				t.Errorf("%s: %v, after %q", who, err, asked)
			}
			continue
		}
		if err != nil || asked == nil {
			t.Errorf("%s: %v, after %q", who, err, asked)
			continue
		}
		row, _ := memql.MaterializeRows(written.OutputPayload())[0]["payload"].(map[string]any)
		text := func(field string) string { v, _ := row[field].(string); return v }
		if text("connectedBy") != c.connectedBy || text("ownerUserId") != source["ownerUserId"] || text("connectionEnded")+text("connectionEndedAt")+text("connectionToldAt") != "" {
			t.Errorf("%s: added by %q, connected by %q, ended %q", who, text("ownerUserId"), text("connectedBy"), text("connectionEnded"))
		}
	}
}

// The page's own action asks the same: the Instance Owner connects a source of somebody else with a
// connection of their own at any time, and a Developer once its connection has ended.
func TestThePageConnectsASourceWithAConnectionOfOnesOwn(t *testing.T) {
	discoverytest.RolesDecide(t)
	const adder, person = "v1:identity:user:adder", "v1:identity:user:" + discoverytest.Person
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	for _, c := range []struct {
		role     auth.Role
		ended    string
		connects bool
	}{
		{auth.RoleOwner, "", true}, {auth.RoleOwner, "revoked", true}, {auth.RoleDeveloper, "", false}, {auth.RoleDeveloper, "revoked", true}, {auth.RoleAdmin, "revoked", false},
	} {
		var asked []string
		token := sampleRepositories(t, func(what string) {
			if strings.Contains(what, "/") {
				asked = append(asked, what)
			}
		})
		e := discoverytest.Instance(t, c.role, false, "", append(somebodyIn("self", "adder", auth.RoleDeveloper), token("theirs", adder), token("mine", person),
			discoverytest.Row{Kind: "v1:deployables:package", ID: "shop", Fields: map[string]any{
				"accountId": "v1:accounts:account:self", "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
				"credentialId": "v1:pipelines:sourceCredential:theirs", "autoDeploy": false, "status": "active", "ownerUserId": adder, "connectionEnded": c.ended}})...)
		sources := sourcesOf(t, e)
		call := discoverytest.CallIn(c.role, "self", nil)
		found, err := e.Execute(call, `query packageById(packageId="v1:deployables:package:shop")`)
		if err != nil {
			t.Fatal(err)
		}
		row := memql.MaterializeRows(found.OutputPayload())[0]
		review, ok := pipelines.ReviewSourceConnection(call, row, person)
		if !ok {
			review, _ = pipelines.ReviewSourceConnection(t.Context(), row, adder)
		}
		connection, valid := review.Connection("v1:pipelines:sourceCredential:mine", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		err = sources.ChangeConnection(call, connection)
		if !valid || (err == nil) != c.connects || (asked != nil) != c.connects {
			t.Errorf("the %s connects it, ended %q: %v, after %q", c.role, c.ended, err, asked)
		}
		for _, what := range asked {
			if !strings.HasPrefix(what, "Bearer mine ") {
				t.Errorf("the %s connects it, and GitHub is asked %q", c.role, what)
			}
		}
	}
}

// somebodyIn is one more person of an organization of the instance, with a role there.
func somebodyIn(account, id string, role auth.Role) []discoverytest.Row {
	person := "v1:identity:user:" + id
	return []discoverytest.Row{
		{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": role, "active": true, "displayName": "Somebody Else", "primaryEmail": id + "@example.test"}},
		{Kind: "v1:identity:groupMembership", ID: "acct-" + account + "-" + id, Fields: map[string]any{"groupId": "acct-" + account, "userId": person, "status": "active", "accountId": account}},
	}
}

// sampleRepositories stands in for GitHub, where every repository holds one static website and every
// token may write. It answers the record of a token that somebody stored, which goes by its id. used
// hears of each record that is read, and of each address that GitHub is asked for and with which
// token.
func sampleRepositories(t *testing.T, used func(string)) (token func(id, person string) discoverytest.Row) {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	archive := pipelines.RepositoryArchive(t, map[string]string{"repo/web/dist/index.html": "page",
		"repo/memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: web, path: web, kind: static}]\n"})
	network := http.DefaultTransport
	http.DefaultTransport = pipelines.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		used(r.Header.Get("Authorization") + " " + r.URL.Path)
		body := archive
		if strings.Contains(r.URL.Path, "/commits/") {
			body = []byte(`{"sha":"` + strings.Repeat("a", 40) + `"}`)
		} else if name, ok := strings.CutPrefix(r.URL.Path, "/repos/"); ok && strings.Count(name, "/") == 1 {
			body = []byte(`{"id":42,"full_name":"` + name + `","permissions":{"push":true}}`)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = network })
	return func(id, person string) discoverytest.Row {
		sealed, fingerprint, err := secret.Encrypt(id)
		if err != nil {
			t.Fatal(err)
		}
		return discoverytest.Row{Kind: "v1:pipelines:sourceCredential", ID: id, Fields: map[string]any{
			"ownerUserId": person, "host": "github.com", "label": id, "encryptedValue": sealed, "fingerprint": fingerprint, "status": "active",
			"lastUsedAt": discoverytest.WhenRead(func() { used(id) })}}
	}
}

// sourcesOf gives the instance the operations of this package, with every lock free and no queue
// for a hosted worker.
func sourcesOf(t *testing.T, e *memql.MemQLEngine) *pipelines.Sources {
	t.Helper()
	gates := sql.OpenDB(pipelines.FreeLocks{})
	t.Cleanup(func() { gates.Close() })
	tables := bun.NewDB(gates, pgdialect.New())
	for _, p := range memql.RegisteredPlugins() {
		if p.Name != "pipelines" {
			continue
		}
		provider, err := p.Factory(memql.PluginContext{Engine: e, Logger: e.Logger, GateDB: func() *sql.DB { return gates }, BunDB: func() *bun.DB { return tables }})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.RegisterIntegration(provider); err != nil {
			t.Fatal(err)
		}
	}
	return e.IntegrationByName("pipelines").(*pipelines.Sources)
}
