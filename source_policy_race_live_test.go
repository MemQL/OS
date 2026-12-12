//go:build live

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
)

// Let the poll inspect a commit from the old branch after the owner has
// successfully changed branches. Its late result must have no effect.
type pausedArchive struct {
	upstream        http.RoundTripper
	waiting, resume chan struct{}
	armed           atomic.Bool
}

func (p *pausedArchive) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.github.com" && strings.Contains(r.URL.Path, "/tarball/") && p.armed.CompareAndSwap(true, false) {
		close(p.waiting)
		select {
		case <-p.resume:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return p.upstream.RoundTrip(r)
}

func TestSourcePolicyConcurrentEditLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "source change during qualification"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	fixture := sourceFixture(t)
	paused := &pausedArchive{upstream: fixture, waiting: make(chan struct{}), resume: make(chan struct{})}
	http.DefaultTransport = paused
	const manifest = "formatVersion: 1\nname: sample\ndeployables: [{name: web, path: web, kind: static}]"
	fixture.advance(t, strings.Repeat("a", 40), map[string]string{"memql-package.yaml": manifest, "web/dist/index.html": "sample"})
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	cred := owner.mustRows(t, ctx, "sourceCredentialCreate", call(t, "builtin sourceCredentialCreate", map[string]any{"label": "fixture", "host": "github.com", "token": fixture.token}))[0]["credentialId"]
	const id = "racing-project"
	sourceArgs := map[string]any{"packageId": id, "accountId": "self", "credentialId": cred, "repoUrl": fixture.repoURL, "repoRef": "first"}
	owner.mustRows(t, ctx, "packageRegisterSource", call(t, "builtin packageRegisterSource", sourceArgs))
	instance, err := memql.ContextAsInstance(ctx, "system:source-test")
	if err != nil {
		t.Fatal(err)
	}
	paused.armed.Store(true)
	result := make(chan error, 1)
	go func() {
		r, err := node.Engine().Execute(auth.ContextWithInternalOrigin(instance), "builtin packagePollUpstream()")
		if err == nil {
			stats := memql.MaterializeRows(r.OutputPayload())
			if len(stats) != 1 || fmt.Sprint(stats[0]["failed"]) != "1" || fmt.Sprint(stats[0]["updated"]) != "0" {
				err = fmt.Errorf("stale qualification updated the source: %v", stats)
			}
		}
		result <- err
	}()
	editCtx, release := context.WithTimeout(ctx, 20*time.Second)
	defer release()
	select {
	case <-paused.waiting:
	case <-editCtx.Done():
		t.Fatal("scheduled poll did not reach the archive")
	}
	func() {
		defer close(paused.resume)
		edit, _ := json.Marshal(map[string]any{"repoRef": "second"})
		_, err = owner.queries.ExecuteNamed(editCtx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString("v1:deployables:package"), parser.QuoteString("v1:deployables:package:"+id), edit))
		if err != nil {
			t.Fatalf("change to another qualifying branch: %v", err)
		}
	}()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	rows := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": id}))
	if len(rows) != 1 || rows[0]["repoRef"] != "second" || rows[0]["latestKnownVersion"] == strings.Repeat("a", 40) {
		t.Fatal("the previous branch stamped the new source")
	}
}
