//go:build live

package live

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	_ "github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/pipelines"
)

const sampleReleaseAsset = "verified release asset"

type sourceUpstream struct {
	token, repoURL string
	mu             sync.Mutex
	head           string
	commits        map[string][]byte
	original       http.RoundTripper
	// watching, when set, is told of every request before it is answered.
	watching func(*http.Request)
}

func (u *sourceUpstream) watch(told func(*http.Request)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.watching = told
}

func sourceFixture(t *testing.T) *sourceUpstream {
	t.Helper()
	u := &sourceUpstream{token: "test-only-source-token", repoURL: "https://github.com/example/sample", commits: map[string][]byte{}, original: http.DefaultTransport}
	http.DefaultTransport = u
	t.Cleanup(func() { http.DefaultTransport = u.original })
	return u
}
func (u *sourceUpstream) advance(t *testing.T, commit string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, contents := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "repo-" + commit + "/" + name, Mode: 0644, Size: int64(len(contents))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.head = commit
	u.commits[commit] = buf.Bytes()
}
func (u *sourceUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	u.mu.Lock()
	told := u.watching
	u.mu.Unlock()
	if told != nil {
		told(r)
	}
	if r.URL.Host != "api.github.com" {
		return u.original.RoundTrip(r)
	}
	var data []byte
	status := http.StatusNotFound
	u.mu.Lock()
	if r.Header.Get("Authorization") != "Bearer "+u.token {
		status = http.StatusUnauthorized
	} else if r.URL.Path == "/repos/example/sample/commits/main" || r.URL.Path == "/repos/example/sample/commits/first" || r.URL.Path == "/repos/example/sample/commits/second" {
		data = []byte(fmt.Sprintf(`{"sha":%q}`, u.head))
		status = 200
	} else if r.URL.Path == "/repos/example/sample/releases/tags/v1" {
		data = []byte(`{"assets":[{"id":17,"name":"sample.txt"}]}`)
		status = 200
	} else if r.URL.Path == "/repos/example/sample/releases/assets/17" && r.Header.Get("Accept") == "application/octet-stream" {
		data = []byte(sampleReleaseAsset)
		status = 200
	} else if b, ok := u.commits[strings.TrimPrefix(r.URL.Path, "/repos/example/sample/tarball/")]; ok {
		data = b
		status = 200
	}
	u.mu.Unlock()
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header), Request: r}, nil
}

// portsTaken counts those of LIVE_PORTS that sourceAddress has named or found taken.
var portsTaken atomic.Int32

// sourceAddress is an address of this machine at which nobody listens. One of several
// processes that run beside each other is told in LIVE_PORTS from where on the ports are its
// own: one that the system names may be another's again before the node is there.
func sourceAddress(t *testing.T) string {
	t.Helper()
	from, _ := strconv.Atoi(os.Getenv("LIVE_PORTS"))
	for {
		port := 0
		if from != 0 {
			port = from + int(portsTaken.Add(1))
		}
		l, err := net.Listen("tcp", fmt.Sprint("127.0.0.1:", port))
		if err != nil && port != 0 && portsTaken.Load() < 100 {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		return l.Addr().String()
	}
}

// nodeLogs are the log files of the nodes each test started, by test.
var nodeLogs = struct {
	sync.Mutex
	paths map[*testing.T][]string
}{paths: map[*testing.T][]string{}}

// recordNodeLog notes path as the log file of a node t started.
func recordNodeLog(t *testing.T, path string) {
	nodeLogs.Lock()
	defer nodeLogs.Unlock()
	nodeLogs.paths[t] = append(nodeLogs.paths[t], path)
}

// nodeLogPaths are the log files of the nodes t started, in the order it
// started them.
func nodeLogPaths(t *testing.T) []string {
	nodeLogs.Lock()
	defer nodeLogs.Unlock()
	return slices.Clone(nodeLogs.paths[t])
}

func startSourceTestNode(t *testing.T, ctx context.Context, kind string) (*app.Node, string, string) {
	t.Helper()
	httpAddr, grpcAddr := sourceAddress(t), sourceAddress(t)
	for k, v := range map[string]string{"MEMQL_NODE_TYPE": kind, "MEMQL_NODE_ID": "source-test-" + kind, "MEMQL_SERVER_ADDRESS": httpAddr, "MEMQL_GRPC_ADDRESS": grpcAddr, "MEMQL_NODE_SERVICE_ADDRESS": sourceAddress(t)} {
		t.Setenv(k, v)
	}
	f, err := os.CreateTemp(t.TempDir(), "node-*.log")
	if err != nil {
		t.Fatal(err)
	}
	recordNodeLog(t, f.Name())
	t.Cleanup(func() {
		defer f.Close()
		if t.Failed() {
			_, _ = f.Seek(0, 0)
			dec := json.NewDecoder(f)
			for dec.More() {
				var record map[string]any
				if dec.Decode(&record) != nil {
					break
				}
				if record["msg"] == "public error" || record["msg"] == "source poll failed" {
					msg := fmt.Sprint(record["error"])
					if msg == "<nil>" {
						msg = fmt.Sprint(record["message"])
					}
					t.Log("node error", strings.ReplaceAll(msg, "test-only-source-token", "[redacted]"))
				}
			}
		}
	})
	log := slog.New(slog.NewJSONHandler(f, nil))
	n, err := app.Start(ctx, log)
	if err != nil {
		t.Fatalf("start %s: %v", kind, err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := n.Stop(stop); err != nil {
			t.Error(err)
		}
	})
	if err = n.SeedsDone(ctx); err != nil {
		t.Fatal(err)
	}
	return n, httpAddr, grpcAddr
}

func TestSourceDeliveryLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "repository polling on fresh nodes")
	t.Setenv("MEMQL_DATABASE_DSN", dsn)
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	fixture := sourceFixture(t)
	const manifest = "formatVersion: 1\nname: sample\ndeployables: [{name: docs, kind: static, path: .}]"
	version := func(c string) string { return strings.Repeat(c, 40) }
	fixture.advance(t, version("a"), map[string]string{"memql-package.yaml": manifest, "dist/index.html": "sample A"})
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatal("missing owner")
	}
	ownerID := me[0]["id"].(string)
	caller := auth.ContextWithAccess(auth.ContextWithUserActor(ctx, ownerID), &auth.AccessContext{UserId: ownerID, Role: auth.RoleOwner})
	sources := node.Engine().IntegrationByName("pipelines").(*pipelines.Sources)
	create, err := owner.queries.ExecuteNamed(ctx, "sourceCredentialCreate", call(t, "builtin sourceCredentialCreate", map[string]any{"label": "fixture", "host": "github.com", "token": fixture.token}))
	if err != nil {
		t.Fatalf("store source credential: %v", err)
	}
	credentials := create.Rows()
	if len(credentials) != 1 {
		t.Fatal("missing credential reply")
	}
	id, ok := credentials[0]["credentialId"].(string)
	if !ok {
		t.Fatalf("missing credential ID: %v", credentials[0])
	}
	const packageID = "sample-source"
	owner.mustRows(t, ctx, "createPackage", call(t, "mutation createPackage", map[string]any{"packageId": packageID, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id, "autoDeploy": true}))
	if _, err = owner.queries.ExecuteNamed(ctx, "packagePollUpstream", call(t, "builtin packagePollUpstream", nil)); err == nil {
		t.Fatal("signed-in caller could run the internal poll")
	}
	var published []string
	publish := func(_ context.Context, run pipelines.Run) ([]map[string]any, error) {
		published = append(published, run.Snapshot.Version)
		return []map[string]any{{"name": "docs"}}, nil
	}
	sources.SetPublisher(publish)
	instance, _ := memql.ContextAsInstance(ctx, "system:source-test")
	poll := func() {
		t.Helper()
		r, err := node.Engine().Execute(auth.ContextWithInternalOrigin(instance), "builtin packagePollUpstream()")
		if err != nil {
			t.Fatal(err)
		}
		rows := memql.MaterializeRows(r.OutputPayload())
		if len(rows) != 1 || fmt.Sprint(rows[0]["failed"]) != "0" {
			t.Fatalf("poll failed: %v", rows)
		}
	}
	poll()
	source := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": packageID}))
	if len(source) != 1 || source[0]["latestKnownVersion"] != version("a") || source[0]["updateAvailable"] != true {
		t.Fatalf("poll did not note the version: %v", source)
	}
	runs := func() []map[string]any {
		t.Helper()
		r, err := node.Engine().Execute(caller, call(t, "query packageDeployments", map[string]any{"packageId": packageID}))
		if err != nil {
			t.Fatal(err)
		}
		return memql.MaterializeRows(r.OutputPayload())
	}
	history := runs()
	if len(history) != 1 || history[0]["status"] != "awaiting_confirm" || len(published) != 0 {
		t.Fatalf("first plan did not park: %v", history)
	}
	ref, _ := history[0]["snapshotArtifactId"].(string)
	snapshot, err := sources.ReadSnapshot(caller, packageID, ref)
	if err != nil {
		t.Fatal(err)
	}
	_ = snapshot.Close()
	if _, err = sources.Deploy(caller, map[string]any{"packageId": packageID, "confirm": true, "deploymentId": history[0]["id"]}, publish); err != nil {
		t.Fatal(err)
	}
	fixture.advance(t, version("b"), map[string]string{"memql-package.yaml": manifest, "dist/index.html": "sample B"})
	poll()
	poll()
	if len(published) != 2 || published[0] != version("a") || published[1] != version("b") {
		t.Fatalf("publish calls: %v", published)
	}
	fixture.advance(t, version("c"), map[string]string{"memql-package.yaml": strings.Replace(manifest, "static", "spa", 1), "dist/index.html": "sample C"})
	poll()
	history = runs()
	if len(published) != 2 || len(history) != 3 || history[0]["status"] != "awaiting_confirm" {
		t.Fatalf("changed plan did not park: published %d, runs %v", len(published), history)
	}
	// A source that loses its project layout cannot register under a new ID
	// or advance a previously valid package, even if its manifest still parses.
	badVersion := version("d")
	fixture.advance(t, badVersion, map[string]string{"memql-package.yaml": manifest})
	for _, tc := range []struct {
		name, invoke string
		args         map[string]any
	}{
		{"packageRegisterSource", "builtin packageRegisterSource", map[string]any{"packageId": "invalid-registration", "accountId": "self", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id}},
		{"createPackage", "mutation createPackage", map[string]any{"packageId": "invalid-mutation", "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id}},
	} {
		if _, err := owner.queries.ExecuteNamed(ctx, tc.name, call(t, tc.invoke, tc.args)); err == nil {
			t.Errorf("%s accepted an invalid project", tc.name)
		}
		if rows := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": tc.args["packageId"]})); len(rows) != 0 {
			t.Errorf("%s left a registered package on refusal", tc.name)
		}
	}
	row := map[string]any{"ownerUserId": ownerID, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id, "status": "active"}
	payload, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	const rawID = "v1:deployables:package:invalid-direct"
	if _, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString("v1:deployables:package"), parser.QuoteString(rawID), payload)); err == nil {
		t.Error("a direct package write registered an invalid project")
	}
	if snapshot, err := sources.Fetch(caller, packageID); err == nil {
		snapshot.Close()
		t.Error("a manual fetch accepted a repository that stopped qualifying")
	}
	result, err := node.Engine().Execute(auth.ContextWithInternalOrigin(instance), "builtin packagePollUpstream()")
	if err != nil {
		t.Fatal(err)
	}
	stats := memql.MaterializeRows(result.OutputPayload())
	if len(stats) != 1 || fmt.Sprint(stats[0]["failed"]) != "1" || fmt.Sprint(stats[0]["updated"]) != "0" {
		t.Errorf("poll of invalid project: %v", stats)
	}
	source = owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": packageID}))
	if len(source) != 1 || source[0]["latestKnownVersion"] != version("c") || len(runs()) != len(history) || len(published) != 2 {
		t.Error("invalid revision changed the last accepted version, deployment history or published site")
	}
	fixture.advance(t, version("e"), map[string]string{"memql-package.yaml": manifest, "dist/index.html": "restored sample"})
	poll()
	source = owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": packageID}))
	if len(source) != 1 || source[0]["latestKnownVersion"] != version("e") {
		t.Error("polling did not resume after the project layout was restored")
	}
	// A shared account does not transfer one person's pasted credential.
	member := enrol(t, ctx, identity, owner, "viewer")
	member.connect(t, ctx, api)
	memberMe := member.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	memberID := memberMe[0]["id"].(string)
	if _, err := member.queries.ExecuteNamed(ctx, "packageSetAutoDeploy", call(t, "builtin packageSetAutoDeploy", map[string]any{"packageId": packageID, "autoDeploy": false})); err == nil {
		t.Fatal("another member changed the owner's deployment policy")
	}
	memberCtx := auth.ContextWithAccess(auth.ContextWithUserActor(ctx, memberID), &auth.AccessContext{UserId: memberID, Role: auth.Role("viewer")})
	rawPackage := func(rowID string, data map[string]any) error {
		b, e := json.Marshal(data)
		if e != nil {
			t.Fatal(e)
		}
		_, e = member.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString("v1:deployables:package"), parser.QuoteString("v1:deployables:package:"+rowID), b))
		return e
	}
	if e := rawPackage(packageID, map[string]any{"repoUrl": "https://github.com/example/other"}); e == nil {
		t.Fatal("another person rewrote the repository using the owner's credential")
	}
	const other = "sample-other-source"
	if e := rawPackage(other, map[string]any{"ownerUserId": ownerID, "name": "other", "accountId": "self", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id, "status": "active"}); e == nil {
		rows := member.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": other}))
		if len(rows) != 1 || memql.BareShortId(fmt.Sprint(rows[0]["ownerUserId"])) != memql.BareShortId(memberID) {
			t.Fatal("a direct insert impersonated the credential owner")
		}
	}
	// They may connect repositories themselves, with a connection of their own.
	mayToo(t, ctx, owner, "viewer-one", "pipelines/see", "pipelines/connect")
	if _, err := member.queries.ExecuteNamed(ctx, "packageRegisterSource", call(t, "builtin packageRegisterSource", map[string]any{"packageId": "sample-dev", "accountId": "self", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": id})); err == nil {
		t.Error("a member registered a source with another person's credential")
	}
	if snapshot, e := sources.Fetch(memberCtx, "sample-dev"); e == nil {
		snapshot.Close()
		t.Fatal("a member could fetch with another person's credential")
	}
	if _, err = owner.queries.ExecuteNamed(ctx, "sourceCredentialRevoke", call(t, "builtin sourceCredentialRevoke", map[string]any{"credentialId": id})); err != nil {
		t.Fatal(err)
	}
	if _, err = sources.Fetch(caller, packageID); err == nil {
		t.Fatal("revoked credential fetched the repository")
	}
}
