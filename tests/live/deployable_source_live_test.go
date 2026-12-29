//go:build live

package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// Only the provider is simulated. The anonymous fixture serves its default
// branch with no Authorization header. Nothing leaves the test machine.
type registrationUpstream struct {
	*sourceUpstream
	reads atomic.Int32
}

func (u *registrationUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		if r.URL.Hostname() != "127.0.0.1" && r.URL.Hostname() != "localhost" {
			return nil, errors.New("unexpected external request")
		}
		return u.original.RoundTrip(r)
	}
	u.reads.Add(1)
	if !strings.HasPrefix(r.URL.Path, "/repos/example/public/") {
		return u.sourceUpstream.RoundTrip(r)
	}
	if r.Header.Get("Authorization") != "" {
		return nil, errors.New("public registration used a saved connection")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var data []byte
	switch r.URL.Path {
	case "/repos/example/public/commits/HEAD":
		data = []byte(fmt.Sprintf(`{"sha":%q}`, u.head))
	case "/repos/example/public/tarball/" + u.head:
		data = u.commits[u.head]
	default:
		return nil, errors.New("unexpected public repository request")
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
}

func TestGeneratedSourceLive(t *testing.T) {
	discoverytest.RolesDecide(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "generated source registration"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	upstream := &registrationUpstream{sourceUpstream: sourceFixture(t)}
	http.DefaultTransport = upstream
	const manifest = "formatVersion: 1\nname: sample\ndeployables: [{name: docs, kind: static, path: .}]"
	upstream.advance(t, strings.Repeat("a", 40), map[string]string{"memql-package.yaml": manifest, "dist/index.html": "sample"})
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	developer.connect(t, ctx, api)
	viewer := enrol(t, ctx, identity, owner, "viewer")
	const op = "deployableSource"
	type args = map[string]any
	scope := args{"accountId": "self"}
	one := func(p *livePerson, name string, a args) client.Row {
		t.Helper()
		// In particular, never include the credential creation call in failures.
		reply, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, a))
		if err != nil || len(reply.Rows()) != 1 {
			t.Fatalf("%s failed or returned the wrong number of rows", name)
		}
		row := reply.Rows()[0]
		if strings.Contains(fmt.Sprint(row), upstream.token) {
			t.Fatal("fixture credential in reply")
		}
		return row
	}
	deny := func(p *livePerson, a args) {
		t.Helper()
		if _, err := p.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, a)); err == nil {
			t.Fatal("unexpectedly accepted registration request")
		} else if strings.Contains(err.Error(), upstream.token) {
			t.Fatal("fixture credential in error")
		}
	}
	inventory := func(p *livePerson, want bool) {
		t.Helper()
		out := one(p, "deployableInventory", scope)
		records, ok := out["records"].([]any)
		if !ok || len(records) != 0 || (out["canRegister"] == true) != want {
			t.Fatal("unexpected action or sites in an empty inventory")
		}
	}
	inventory(owner, false)
	deny(owner, scope)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	inventory(owner, true)
	deny(owner, args{"accountId": "other"})
	// Enrollment places this developer in the primary account. Removing
	// that membership also changes their assigned role. Exercise removal
	// last so this fixture keeps the original developer for grant checks.
	member := func(role string) args { return args{"groupId": "acct-self", "userId": role + "-one"} }
	viewer.connect(t, ctx, api)
	deny(viewer, scope)
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", member("viewer")))
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	inventory(viewer, false)
	deny(viewer, scope)
	inventory(developer, true)

	save := func(p *livePerson, label string) string {
		t.Helper()
		record := one(p, "sourceCredentialCreate", args{"label": label, "host": "github.com", "token": upstream.token})
		id, _ := record["credentialId"].(string)
		if id == "" {
			t.Fatal("missing saved connection")
		}
		return id
	}
	const label = "Sample repository"
	saved := save(owner, label)
	other := save(developer, "Second repository")
	choices := func(p *livePerson, id, name string) {
		t.Helper()
		row := one(p, op, scope)
		options, ok := row["connections"].([]any)
		if !ok || len(options) != 1 {
			t.Fatal("another person's connection was listed or the caller's was missing")
		}
		option, ok := options[0].(args)
		if !ok || len(option) != 2 || option["id"] != memql.BareShortId(id) || option["label"] != name {
			t.Fatal("connection choices must contain only a bare ID and label")
		}
	}
	choices(owner, saved, label)
	choices(developer, other, "Second repository")
	private := args{"accountId": "self", "packageId": "sample-private", "repoUrl": upstream.repoURL, "repoRef": "main", "connection": memql.BareShortId(saved)}
	public := args{"accountId": "self", "packageId": "sample-public", "repoUrl": "https://github.com/example/public"}
	review := func(p *livePerson, a args, connectionLabel string) args {
		t.Helper()
		before := upstream.reads.Load()
		row := one(p, op, a)
		ref, _ := a["repoRef"].(string)
		revision, _ := row["revision"].(string)
		if row["packageId"] != a["packageId"] || row["repoUrl"] != a["repoUrl"] || row["repoRef"] != ref || row["connectionLabel"] != connectionLabel || !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(revision) {
			t.Fatal("review is incomplete")
		}
		for _, field := range []string{"token", "connection", "credentialId", "encryptedValue", "fingerprint"} {
			if _, exposed := row[field]; exposed {
				t.Fatal("private connection field in review")
			}
		}
		if upstream.reads.Load() != before {
			t.Fatal("review reached the provider")
		}
		request := maps.Clone(a)
		request["revision"] = revision
		return request
	}
	query := func(name, pid string) []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, name, call(t, "query "+name, args{"packageId": pid}))
	}
	absent := func(pid string) {
		t.Helper()
		if len(query("packageById", pid)) != 0 {
			t.Fatal("unexpected package before confirmation")
		}
	}
	privateRequest := review(owner, private, label)
	publicRequest := review(owner, public, "Public repository")
	deny(developer, private)
	deny(developer, publicRequest)
	deny(viewer, privateRequest)
	for key, value := range map[string]string{"repoRef": "second", "accountId": "other", "packageId": "other-id", "connection": memql.BareShortId(other), "revision": strings.Repeat("0", 64)} {
		wrong := maps.Clone(privateRequest)
		wrong[key] = value
		deny(owner, wrong)
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	deny(owner, privateRequest)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	if upstream.reads.Load() != 0 {
		t.Fatal("an unconfirmed request reached the provider")
	}
	absent("sample-private")
	absent("sample-public")
	absent("other-id")
	confirm := func(a args) {
		t.Helper()
		row := one(owner, op, a)
		if row["packageId"] != a["packageId"] || row["status"] != "active" || row["credentialId"] != nil {
			t.Fatal("unexpected registration result")
		}
	}
	confirm(privateRequest)
	stored := func(id string) client.Row {
		t.Helper()
		rows := query("packageById", id)
		if len(rows) != 1 || rows[0]["status"] != "active" || rows[0]["autoDeploy"] != false || rows[0]["sourceKind"] != "repo" {
			t.Fatal("registration must be active with automatic builds off")
		}
		if len(query("packageDeployments", id)) != 0 || len(query("sitesForPackage", id)) != 0 {
			t.Fatal("registration ran or placed a deployment")
		}
		return rows[0]
	}
	initial := stored("sample-private")
	confirm(privateRequest)
	collision := maps.Clone(private)
	collision["repoRef"] = "second"
	deny(owner, review(owner, collision, label))
	after := stored("sample-private")
	if after["createdAt"] != initial["createdAt"] || after["repoRef"] != "main" || after["repoUrl"] != upstream.repoURL || after["credentialId"] != saved {
		t.Fatal("retry or collision changed the registered source")
	}
	confirm(publicRequest)
	if row := stored("sample-public"); row["repoUrl"] != public["repoUrl"] || row["credentialId"] != nil && row["credentialId"] != "" {
		t.Fatal("public source borrowed a connection")
	}
	inventory(owner, true)
	recent, ok := one(owner, op, scope)["recent"].([]any)
	if !ok || len(recent) != 2 {
		t.Fatal("missing confirmed registrations")
	}
	seen := map[string]bool{}
	for _, item := range recent {
		src, ok := item.(map[string]any)
		if !ok || len(src) != 2 || src["automatic"] != false {
			t.Fatal("unsafe registration summary")
		}
		seen[fmt.Sprint(src["id"])] = true
	}
	if !seen["sample-public"] || !seen["sample-private"] || one(developer, op, scope)["recent"] != nil {
		t.Fatal("registration list did not isolate the caller")
	}
	if upstream.reads.Load() < 4 {
		t.Fatal("confirmed registrations skipped qualification")
	}

	// A fresh read of the same session must respect revocation after review.
	pending := maps.Clone(private)
	pending["packageId"] = "revoked-source"
	request := review(owner, pending, label)
	one(owner, "sourceCredentialRevoke", args{"credentialId": saved})
	deny(owner, request)
	if list, ok := one(owner, op, scope)["connections"].([]any); !ok || len(list) != 0 {
		t.Fatal("revoked connection still offered")
	}
	absent("revoked-source")
	pending["connection"] = memql.BareShortId(other)
	request = review(developer, pending, "Second repository")
	grant := one(owner, "grantSet", args{"subjectKind": "user", "subjectId": "developer-one", "verb": "execute", "resourceType": "app:pipelines/repositories", "effect": "deny"})
	if grant["ok"] != true {
		t.Fatal("could not withdraw the repository grant")
	}
	inventory(developer, false)
	deny(developer, request)
	if one(owner, "grantRevoke", args{"grantId": grant["grantId"]})["ok"] != true {
		t.Fatal("could not restore the repository grant")
	}
	request = review(developer, pending, "Second repository")
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", member("developer")))
	deny(developer, scope)
	deny(developer, request)
	absent("revoked-source")
	for _, path := range nodeLogPaths(t) {
		log, err := os.ReadFile(path)
		if err != nil || bytes.Contains(log, []byte(upstream.token)) {
			t.Fatal("cannot verify credential-free node logs")
		}
	}
}
