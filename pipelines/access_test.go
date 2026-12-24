package pipelines_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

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
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	sealed, fingerprint, err := secret.Encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	var used []string // the tokens that were read, and what GitHub was asked
	archive := pipelines.RepositoryArchive(t, map[string]string{"repo/web/dist/index.html": "page",
		"repo/memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: web, path: web, kind: static}]\n"})
	network := http.DefaultTransport
	http.DefaultTransport = pipelines.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		used = append(used, r.URL.Path)
		body := archive
		if strings.Contains(r.URL.Path, "/commits/") {
			body = []byte(`{"sha":"` + strings.Repeat("a", 40) + `"}`)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = network })
	token := func(id string) discoverytest.Row {
		return discoverytest.Row{Kind: credential, ID: id, Fields: map[string]any{
			"ownerUserId": person, "host": "github.com", "label": id, "encryptedValue": sealed, "fingerprint": fingerprint, "status": "active",
			"lastUsedAt": discoverytest.WhenRead(func() { used = append(used, id) })}}
	}
	source := func(id, status, credentialID string, deploys bool) discoverytest.Row {
		return discoverytest.Row{Kind: kind, ID: id, Fields: map[string]any{
			"accountId": "v1:accounts:account:self", "name": id, "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
			"credentialId": credentialID, "autoDeploy": deploys, "status": status, "ownerUserId": person}}
	}
	e := discoverytest.Instance(t, auth.RoleDeveloper, false, "", token("one"), token("two"),
		source("named", "active", credential+":one", false), source("automatic", "active", "", true), source("plain", "active", "", false),
		source("archived", "archived", credential+":one", false))
	gates := sql.OpenDB(freeLocks{})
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

// freeLocks stands in for a database on which every lock is free, and whose sessions have no
// limit.
type freeLocks struct{ driver.Conn }

func (freeLocks) Connect(context.Context) (driver.Conn, error) { return freeLocks{}, nil }
func (freeLocks) Driver() driver.Driver                        { return nil }
func (freeLocks) Close() error                                 { return nil }
func (freeLocks) Begin() (driver.Tx, error)                    { return freeLocks{}, nil }
func (freeLocks) Commit() error                                { return nil }
func (freeLocks) Rollback() error                              { return nil }
func (freeLocks) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "pg_advisory_xact_lock") {
		return &oneNumber{1, false}, nil
	}
	return &oneNumber{0, false}, nil
}

type oneNumber struct {
	n    int64
	read bool
}

func (*oneNumber) Columns() []string { return []string{"n"} }
func (*oneNumber) Close() error      { return nil }
func (r *oneNumber) Next(out []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read, out[0] = true, r.n
	return nil
}
