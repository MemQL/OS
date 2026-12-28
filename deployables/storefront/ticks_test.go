package storefront

// ticks_test.go -- stores and their tokens where places decide: the permission for them is
// enough, and nothing else is.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

type holds func(ctx context.Context, account, resource string) bool

func (h holds) OrganizationCapable(ctx context.Context, account, _, resource string) bool {
	return h(ctx, account, resource)
}

func holding(parts ...string) holds {
	return func(_ context.Context, account, resource string) bool {
		return sameAccount(account, "self") && slices.Contains(parts, strings.TrimPrefix(resource, "app:deployables/"))
	}
}

var otherParts = []string{"deploy", "preview", "publish", "domains", "access", "retire", "health"}

type storeWorld struct {
	setter       tokenSetter
	site, store  map[string]any
	secret       map[string]any
	calls, wrote int
}

func newStoreWorld(t *testing.T, may holds) *storeWorld {
	f := newTokenFixture(t)
	w := &storeWorld{
		site:  map[string]any{"id": "v1:deployables:site:s", "accountId": "v1:accounts:account:self", "kind": storefrontKind, "packageId": "p", "packageDeployableName": "web"},
		store: map[string]any{"id": "v1:deployables:store:demo", "accountId": "v1:accounts:account:self", "domain": "demo.myshopify.com"},
	}
	w.setter = f.setter
	w.setter.asker = may
	instance := func(ctx context.Context, what string, want bool) {
		if ac, _ := auth.AccessFromContext(ctx); ac == nil || ac.Synthetic != want {
			t.Errorf("%s ran as %+v", what, ac)
		}
	}
	w.setter.find = func(ctx context.Context, name string) ([]string, error) {
		instance(ctx, "the search for the token", true)
		return nil, nil
	}
	w.setter.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		w.calls++
		instance(ctx, op, op != "query siteById" && op != "query packageDeployments")
		switch op {
		case "query siteById":
			return []map[string]any{w.site}, nil
		case "query packageDeployments":
			return []map[string]any{{"deployables": []any{map[string]any{"siteId": "s", "name": "web"}}, "report": map[string]any{"deployables": []any{map[string]any{"name": "web", "binding": map[string]any{"store": "demo.myshopify.com"}}}}}}, nil
		case "query storeById":
			if w.store == nil {
				return nil, nil
			}
			return []map[string]any{w.store}, nil
		case "query sitesBoundToStore":
			return nil, nil
		}
		w.wrote++
		switch op {
		case "mutation createStore":
			account, _ := auth.CallAccountFromContext(ctx)
			w.store = map[string]any{"id": "v1:deployables:store:demo", "accountId": account, "domain": args["domain"]}
		case "mutation setGlobalSecret":
			w.secret = args
		case "mutation updateStore":
			w.store["storefrontTokenRef"] = args["storefrontTokenRef"]
		default:
			t.Errorf("unexpected %s", op)
		}
		return nil, nil
	}
	return w
}

func person(claims map[string]any) context.Context {
	all := map[string]any{"sub": "member-1"}
	for k, v := range claims {
		all[k] = v
	}
	return auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: "member-1", Role: auth.RoleMember})
}

func TestAStoreTakesItsPermission(t *testing.T) {
	const raw = "private-fixture"
	t.Cleanup(auth.SetPlacesDecide(true))
	w := newStoreWorld(t, holding("store", "app:deployables"))
	w.store = nil
	if r, err := w.setter.ensureStore(person(nil), "s", "demo.myshopify.com", ""); err != nil || r["reason"] != "ok" || !sameAccount(w.store["accountId"].(string), "self") {
		t.Fatalf("a new store: %v, %v", r, err)
	}
	r, err := w.setter.set(person(nil), "s", raw)
	if err != nil || r["reason"] != "ok" || w.secret["addedBy"] != "member-1" || w.store["storefrontTokenRef"] != tokenName("demo") {
		t.Fatalf("its token: %v, %v, by %v", r, err, w.secret["addedBy"])
	}
	if said, _ := json.Marshal([]any{r, w.secret, w.store}); strings.Contains(string(said), raw) {
		t.Error("the token is in an answer or a record")
	}
	if r, err := w.setter.set(person(nil), "s", ""); err != nil || r["reason"] != "ok" || w.store["storefrontTokenRef"] != "" {
		t.Errorf("clearing it: %v, %v", r, err)
	}

	unread := holds(func(ctx context.Context, _, _ string) bool {
		auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
		return false
	})
	instance, err := memql.ContextAsInstance(context.Background(), "system:test")
	if err != nil {
		t.Fatal(err)
	}
	all := holding("store", "app:deployables")
	for who, c := range map[string]struct {
		ctx     context.Context
		may     holds
		session bool
	}{
		"somebody with all the others": {person(nil), holding(append(otherParts, "app:deployables")...), false},
		"rights not read":              {person(nil), unread, false},
		"nobody":                       {context.Background(), all, false},
		"the instance":                 {instance, all, false},
		"an access token":              {person(map[string]any{"pat_id": "pat-1"}), all, true},
	} {
		for what, ask := range map[string]func(*tokenSetter) error{
			"token": func(s *tokenSetter) error { _, err := s.set(c.ctx, "s", raw); return err },
			"store": func(s *tokenSetter) error {
				_, err := s.ensureStore(c.ctx, "s", "demo.myshopify.com", "")
				return err
			},
		} {
			w := newStoreWorld(t, c.may)
			err := ask(&w.setter)
			if auth.IsPersonSessionRequired(err) != c.session || !c.session && !errors.Is(err, memql.ErrCapabilityNotHeld) || w.wrote != 0 || w.calls > 1 {
				t.Errorf("%s of %s: %v after %d calls and %d writes", what, who, err, w.calls, w.wrote)
			}
		}
	}
}

// The instance reads every account's stores. A website gets none but its own account's, and
// one that moves meanwhile gets none.
func TestAStoreOfAnotherAccountStaysClosed(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	w := newStoreWorld(t, holding("store", "app:deployables"))
	w.store["accountId"] = "v1:accounts:account:other"
	if r, err := w.setter.set(person(nil), "s", "private-fixture"); err != nil || r["reason"] != "store_not_connected" || w.wrote != 0 {
		t.Errorf("another account's store: %v, %v, %d writes", r, err, w.wrote)
	}
	w = newStoreWorld(t, holding("store", "app:deployables"))
	w.setter.probe = func(context.Context, string, string, string) bool {
		w.site["accountId"], w.store["accountId"] = "v1:accounts:account:other", "v1:accounts:account:other"
		return true
	}
	if r, err := w.setter.set(person(nil), "s", "private-fixture"); err != nil || r["reason"] != "site_not_writable" || w.wrote != 0 {
		t.Errorf("a website that moved: %v, %v, %d writes", r, err, w.wrote)
	}
}

func TestTheGuardOfAStoreAsksFirst(t *testing.T) {
	for _, places := range []bool{false, true} {
		restore := auth.SetPlacesDecide(places)
		if mayChangeStores(person(nil), &memql.GuardedWrite{}) == places {
			t.Error("the permission is asked where places decide, and nowhere else", places)
		}
		instance, _ := memql.ContextAsInstance(context.Background(), "system:test")
		if !mayChangeStores(instance, &memql.GuardedWrite{}) {
			t.Error("the instance is asked", places)
		}
		badge := auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"sub": "member-1", "class": "badge"}))
		if mayChangeStores(badge, &memql.GuardedWrite{}) == places {
			t.Error("a badge is asked where places decide, and nowhere else", places)
		}
		restore()
	}
}
