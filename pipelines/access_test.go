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
)

// Before a source's connection is replaced or its pipeline is queued, what the
// person may do is read once more, and the source and its website too. When a read
// fails there, or the time runs out, nothing is written. They are not told that it
// was not theirs to do, or that something has changed.
func TestNoSourceIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const source, site = "v1:deployables:package:shop", "v1:deployables:site:shop"
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		for _, id := range []string{"self", discoverytest.Client} {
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

// A source that names a token, or deploys by itself, works in its owner's name when nobody
// is there. So every write that sets one up, brings one back, changes where it points or
// turns its deployment on is refused to a badge at a shared terminal and to a program that
// runs for the owner, before a token is read or GitHub is asked. Both still turn that
// deployment off and change a source that has neither. The person does all of it, and the
// server's own writes are not asked.
func TestASourceThatWorksInItsOwnersNameIsSetUpByThem(t *testing.T) {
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
// somebody else added. It is read with the token of whoever added it, as its automatic builds do,
// and that person alone changes the connection. A review of theirs is of no use to anybody else.
func TestWhoeverOwnsTheInstanceLooksAfterARepositoryOfSomebodyElse(t *testing.T) {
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
			e := discoverytest.Instance(t, c.role, false, "", token("theirs", adder), discoverytest.Row{Kind: "v1:deployables:package", ID: "shop", Fields: map[string]any{
				"accountId": "v1:accounts:account:" + c.in, "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
				"credentialId": theirs, "autoDeploy": false, "status": status, "ownerUserId": adder}})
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
			if connection, ok := review.Connection(theirs, time.Now()); !ok || !errors.Is(sources.ChangeConnection(call, connection), memql.ErrRowVersionChanged) || asked != nil {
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

// sampleRepositories stands in for GitHub, where every repository holds one static website. It
// answers the record of a token that somebody stored, which goes by its id. used hears of each
// record that is read, and of each address that GitHub is asked for and with which token.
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

// sourcesOf gives the instance the operations of this package, with every lock free.
func sourcesOf(t *testing.T, e *memql.MemQLEngine) *pipelines.Sources {
	t.Helper()
	gates := sql.OpenDB(pipelines.FreeLocks{})
	t.Cleanup(func() { gates.Close() })
	for _, p := range memql.RegisteredPlugins() {
		if p.Name != "pipelines" {
			continue
		}
		provider, err := p.Factory(memql.PluginContext{Engine: e, Logger: e.Logger, GateDB: func() *sql.DB { return gates }})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.RegisterIntegration(provider); err != nil {
			t.Fatal(err)
		}
	}
	return e.IntegrationByName("pipelines").(*pipelines.Sources)
}
