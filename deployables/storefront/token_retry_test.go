package storefront

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

type testGate chan struct{}

func (g testGate) Verify(ctx context.Context) error { return ctx.Err() }
func (g testGate) Release()                         { <-g }
func testTokenGate() func(context.Context, string) (tokenGate, error) {
	g := make(testGate, 1)
	return func(ctx context.Context, name string) (tokenGate, error) {
		select {
		case g <- struct{}{}:
			return g, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type tokenFixture struct {
	t       *testing.T
	setter  tokenSetter
	ctx     context.Context
	mu      sync.Mutex
	rows    map[string]string // secret row id to name
	ref     string
	hide    bool
	failRef bool
}

func newTokenFixture(t *testing.T) *tokenFixture {
	t.Setenv(secret.EnvMasterKey, "abababababababababababababababababababababababababababababababab")
	f := &tokenFixture{t: t, rows: map[string]string{"storefront-demo": "UNRELATED_OPERATOR_SECRET"}, ctx: auth.ContextWithClaims(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "person", Role: auth.RoleOwner}), map[string]any{"sub": "person"})}
	f.setter = tokenSetter{asker: ownersStores, gate: testTokenGate(), call: f.call, find: f.find, probe: func(context.Context, string, string, string) bool { return true }}
	return f
}

func (f *tokenFixture) call(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if auth.ActorFromContext(ctx) != "person" {
		f.t.Fatal("operation lost its caller")
	}
	switch name {
	case "query siteById":
		if f.hide {
			return nil, nil
		}
		return []map[string]any{{"accountId": "self", "kind": storefrontKind, "packageId": "p", "packageDeployableName": "web"}}, nil
	case "query packageDeployments":
		return []map[string]any{{"deployables": []any{map[string]any{"siteId": "s", "name": "web"}}, "report": map[string]any{"deployables": []any{map[string]any{"name": "web", "binding": map[string]any{"store": "demo.myshopify.com"}}}}}}, nil
	case "query storeById":
		return []map[string]any{{"id": "demo", "accountId": "self", "domain": "demo.myshopify.com", "storefrontTokenRef": f.ref}}, nil
	case "mutation setGlobalSecret":
		f.rows[args["id"].(string)] = args["name"].(string)
	case "mutation updateStore":
		if f.failRef {
			f.failRef = false
			return nil, errors.New("interrupted link")
		}
		f.ref = args["storefrontTokenRef"].(string)
	default:
		f.t.Fatalf("unexpected operation %q", name)
	}
	return nil, nil
}

func (f *tokenFixture) find(_ context.Context, name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id, n := range f.rows {
		if n == name {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func TestTokenRetryUsesExistingNamedRowAndPreservesOtherSecrets(t *testing.T) {
	discoverytest.BothWays(t, testTokenRetryUsesExistingNamedRowAndPreservesOtherSecrets)
}

func testTokenRetryUsesExistingNamedRowAndPreservesOtherSecrets(t *testing.T) {
	f := newTokenFixture(t)
	f.failRef = true
	if _, err := f.setter.set(f.ctx, "s", "test-token"); err == nil {
		t.Fatal("lost link failure")
	}
	if r, err := f.setter.set(f.ctx, "s", "test-token"); err != nil || r["reason"] != "ok" {
		t.Fatalf("retry = %v, %v", r, err)
	}
	if f.rows["storefront-demo"] != "UNRELATED_OPERATOR_SECRET" || len(f.rows) != 2 || f.ref != tokenName("demo") {
		t.Fatalf("retry changed an unrelated secret or created an extra row (%d rows)", len(f.rows))
	}
}

func TestTokenProbeLosingAccessWritesNothing(t *testing.T) {
	discoverytest.BothWays(t, testTokenProbeLosingAccessWritesNothing)
}

func testTokenProbeLosingAccessWritesNothing(t *testing.T) {
	f := newTokenFixture(t)
	f.setter.probe = func(context.Context, string, string, string) bool { f.hide = true; return true }
	r, err := f.setter.set(f.ctx, "s", "test-token")
	if err != nil || r["reason"] != "site_not_writable" || len(f.rows) != 1 || f.ref != "" || f.rows["storefront-demo"] != "UNRELATED_OPERATOR_SECRET" {
		t.Fatalf("stale target returned %v, %v or wrote a secret", r, err)
	}
}

func TestOverlappingFirstTokenWritesLookUpTheNameAfterThePreviousLink(t *testing.T) {
	discoverytest.BothWays(t, testOverlappingFirstTokenWritesLookUpTheNameAfterThePreviousLink)
}

func testOverlappingFirstTokenWritesLookUpTheNameAfterThePreviousLink(t *testing.T) {
	f := newTokenFixture(t)
	synctest.Test(t, func(t *testing.T) {
		f.setter.gate = testTokenGate()
		firstLookup := make(chan struct{})
		resume := make(chan struct{})
		var lock sync.Mutex
		lookups := 0
		f.setter.find = func(ctx context.Context, name string) ([]string, error) {
			out, err := f.find(ctx, name)
			lock.Lock()
			lookups++
			first := lookups == 1
			lock.Unlock()
			if first {
				close(firstLookup)
				<-resume
			}
			return out, err
		}
		done := make(chan error, 2)
		set := func(value string) { _, err := f.setter.set(f.ctx, "s", value); done <- err }
		go set("first")
		<-firstLookup
		go set("second")
		synctest.Wait()
		if lookups != 1 {
			t.Error("second token lookup ran while the first was still linking")
		}
		close(resume)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if len(f.rows) != 2 || f.rows["storefront-demo"] != "UNRELATED_OPERATOR_SECRET" {
			t.Fatal("overlapping updates did not preserve one named secret row")
		}
	})
}

func TestTokenUsesOnlyTheDomainNamedStore(t *testing.T) {
	discoverytest.BothWays(t, testTokenUsesOnlyTheDomainNamedStore)
}

func testTokenUsesOnlyTheDomainNamedStore(t *testing.T) {
	f := newTokenFixture(t)
	f.setter.call = func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
		if name == "query storeByDomain" || name == "query storeById" {
			return []map[string]any{{"id": "unrelated", "accountId": "self", "domain": "demo.myshopify.com"}}, nil
		}
		return f.call(ctx, name, args)
	}
	r, err := f.setter.set(f.ctx, "s", "test-token")
	if err != nil || r["reason"] != "store_not_connected" || len(f.rows) != 1 {
		t.Fatalf("target accepted a different store: %v %v", r, err)
	}
}

func TestSecretNameLookupPicksOnlyExactCurrentSecretRows(t *testing.T) {
	name := tokenName("demo")
	rows := []map[string]any{
		{"id": "v1:platform:globalSecret:existing", "payload": map[string]any{"name": name}},
		{"id": "v1:platform:globalSecret:existing", "name": name},
		{"id": "v1:platform:globalSecret:unrelated", "name": "OTHER_SECRET"},
		{"id": "v1:platform:globalSecret:gone", "name": name, "deleted": true},
		{"id": "v1:identity:user:linked", "name": name},
	}
	if ids := secretIDs(rows, name); len(ids) != 1 || ids[0] != "existing" {
		t.Fatalf("secret lookup returned %v", ids)
	}
}
