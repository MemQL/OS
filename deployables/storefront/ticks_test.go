package storefront

// ticks_test.go -- stores and their tokens where places decide: the permission for them is
// enough, and nothing else is.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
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
	bound        []map[string]any
	calls, wrote int
	unread       func(op string) bool // which reads fail
}

// fails says whether this read does, as the Engine does: it shows nothing, and notes why.
func (w *storeWorld) fails(ctx context.Context, op string) bool {
	if w.unread == nil || !w.unread(op) {
		return false
	}
	auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
	return true
}

func newStoreWorld(t *testing.T, may holds) *storeWorld {
	f := newTokenFixture(t)
	w := &storeWorld{
		site:  map[string]any{"id": "v1:deployables:site:s", "accountId": "v1:accounts:account:self", "kind": storefrontKind, "packageId": "p", "packageDeployableName": "web", "createdAt": "2026-01-02T03:04:05Z"},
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
		w.fails(ctx, "find")
		return nil, nil
	}
	w.setter.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		w.calls++
		instance(ctx, op, op != "query siteById" && op != "query packageDeployments")
		if w.fails(ctx, op) {
			return nil, nil
		}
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
			return w.bound, nil
		}
		if w.wrote++; auth.ActorFromContext(ctx) != "member-1" {
			t.Errorf("%s is on record for %q", op, auth.ActorFromContext(ctx))
		}
		switch op {
		case "mutation createStore":
			account, _ := auth.CallAccountFromContext(ctx)
			w.store = map[string]any{"id": "v1:deployables:store:demo", "accountId": account, "domain": args["domain"]}
		case "mutation updateSiteStoreSettings":
			w.site["storeSettings"] = args["storeSettings"]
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

// Whoever loses the permission while the store is asked about their token stores nothing.
func TestAStoresTokenTakesThePermissionWhenItIsStored(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for what, token := range map[string]string{"a token": "private-fixture", "no token": ""} {
		left := 1
		w := newStoreWorld(t, func(ctx context.Context, account, resource string) bool {
			left--
			return left >= 0 && holding("store", "app:deployables")(ctx, account, resource)
		})
		w.store["storefrontTokenRef"] = tokenName("other")
		if _, err := w.setter.set(person(nil), "s", token); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), `"Connect a store"`) || w.wrote != 0 {
			t.Errorf("%s: %v after %d writes", what, err, w.wrote)
		}
	}
}

// What the settings per store say is written by the instance, for whoever has the permission.
func TestSettingsPerStoreTakeThePermissionForStores(t *testing.T) {
	settings := map[string]any{"demo": map[string]any{"greeting": "hello"}}
	t.Cleanup(auth.SetPlacesDecide(true))
	w := newStoreWorld(t, holding("store", "app:deployables"))
	if r, err := w.setter.setSettings(person(nil), "s", settings); err != nil || r["reason"] != "ok" || !reflect.DeepEqual(w.site["storeSettings"], settings) || w.wrote != 1 {
		t.Errorf("with it: %v, %v, %d writes", r, err, w.wrote)
	}
	w = newStoreWorld(t, holding(append(otherParts, "app:deployables")...))
	if _, err := w.setter.setSettings(person(nil), "s", settings); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), `"Connect a store"`) || w.wrote != 0 {
		t.Errorf("with all the others: %v, %d writes", err, w.wrote)
	}
	w = newStoreWorld(t, holding("store", "app:deployables"))
	if _, err := w.setter.setSettings(person(map[string]any{"pat_id": "pat-1"}), "s", settings); !auth.IsPersonSessionRequired(err) || w.wrote != 0 {
		t.Errorf("an access token: %v, %d writes", err, w.wrote)
	}
	if _, err := w.setter.setSettings(person(nil), "s", nil); !errors.Is(err, memql.ErrInvalidArgument) || w.wrote != 0 {
		t.Errorf("no settings: %v, %d writes", err, w.wrote)
	}
}

// A program that runs for the Instance Owner sets them for them, but where places decide that
// takes a session of their own. A badge sets none either way.
func TestSettingsPerStoreByAProgramOrABadge(t *testing.T) {
	settings := map[string]any{"demo": map[string]any{"greeting": "hello"}}
	for _, c := range []struct {
		class          string
		places, served bool
	}{{"app_session", false, true}, {"app_session", true, false}, {"badge", false, false}, {"badge", true, false}} {
		undo := auth.SetPlacesDecide(c.places)
		w := newStoreWorld(t, holding("store", "app:deployables"))
		wrote, read := 0, w.setter.call
		w.setter.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op == "mutation updateSiteStoreSettings" {
				wrote++
				return nil, nil
			}
			return read(ctx, op, args)
		}
		ctx := auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"class": c.class, "role_ceiling": "owner", "sub": "person-fixture", "role": "owner"}))
		if _, err := w.setter.setSettings(ctx, "s", settings); (err == nil) != c.served || (wrote == 1) != c.served || c.places && !auth.IsPersonSessionRequired(err) {
			t.Errorf("%s, places decide %t: %v, %d writes", c.class, c.places, err, wrote)
		}
		undo()
	}
}

// A store's API version and whether it is for development are set for whoever has the
// permission for stores in its account, and the instance writes them. Where places don't decide
// it is the caller's own change.
func TestAStoresDetailsTakeThePermissionForStores(t *testing.T) {
	discoverytest.RolesDecide(t)
	asks := func(may holds, account string, claims, args map[string]any) (reply map[string]any, wrote []map[string]any, instance bool, err error) {
		s := &tokenSetter{asker: may, call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			ac, _ := auth.AccessFromContext(ctx)
			switch {
			case op == "mutation updateStore":
				wrote, instance = append(wrote, args), ac.Synthetic
				if auth.ActorFromContext(ctx) != "member-1" {
					t.Errorf("on record for %q", auth.ActorFromContext(ctx))
				}
			case op != "query storeById" || ac.Synthetic:
				t.Errorf("unexpected %s", op)
			case args["storeId"] != "demo":
				return nil, nil
			}
			return []map[string]any{{"id": "v1:deployables:store:demo", "accountId": account, "domain": "demo.myshopify.com", "createdAt": "2026-01-02T03:04:05Z"}}, nil
		}}
		reply, err = s.setDetails(person(claims), args)
		return reply, wrote, instance, err
	}
	const ours = "v1:accounts:account:self"
	may := holding("store", "app:deployables")
	both := map[string]any{"storeId": "demo", "apiVersion": "2026-07", "isDevelopment": false}
	if r, wrote, instance, err := asks(nil, ours, map[string]any{"class": "app_session"}, both); err != nil || r["storeId"] != "demo" || len(wrote) != 1 || !reflect.DeepEqual(wrote[0], both) || instance {
		t.Errorf("without places: %v, %v, %v", r, wrote, err)
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, args := range []map[string]any{both, {"storeId": "demo", "apiVersion": "2026-07"}, {"storeId": "demo", "isDevelopment": true}, {"storeId": "demo", "apiVersion": ""}} {
		if r, wrote, instance, err := asks(may, ours, nil, args); err != nil || r["storeId"] != "demo" || len(wrote) != 1 || !reflect.DeepEqual(wrote[0], args) || !instance {
			t.Errorf("%v: %v, %v, %v", args, r, wrote, err)
		}
	}
	notHeld := func(err error) bool { return errors.Is(err, memql.ErrCapabilityNotHeld) }
	invalid := func(err error) bool { return errors.Is(err, memql.ErrInvalidArgument) }
	unread := holds(func(ctx context.Context, _, _ string) bool {
		auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
		return false
	})
	for who, no := range map[string]struct {
		may     holds
		account string
		claims  map[string]any
		args    map[string]any
		is      func(error) bool
	}{
		"all the others":  {holding(append(otherParts, "app:deployables")...), ours, nil, both, notHeld},
		"another account": {may, "v1:accounts:account:other", nil, both, notHeld},
		"no such store":   {may, ours, nil, map[string]any{"storeId": "none", "isDevelopment": true}, notHeld},
		"an access token": {may, ours, map[string]any{"pat_id": "pat-1"}, both, auth.IsPersonSessionRequired},
		"a program":       {may, ours, map[string]any{"class": "app_session"}, both, auth.IsPersonSessionRequired},
		"a failed read":   {unread, ours, nil, both, discoverytest.TriesAgain},
		"nothing to set":  {may, ours, nil, map[string]any{"storeId": "demo"}, invalid},
		"no version":      {may, ours, nil, map[string]any{"storeId": "demo", "apiVersion": "newest"}, invalid},
	} {
		if _, wrote, _, err := asks(no.may, no.account, no.claims, no.args); err == nil || !no.is(err) || len(wrote) != 0 {
			t.Errorf("%s: %v, %v", who, err, wrote)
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

// What could not be read is no answer about the website or its store: whoever asks is told to
// try again, and nothing was changed.
func TestAStoreThatCannotBeReadIsAskedForAgain(t *testing.T) {
	const raw = "private-fixture"
	all := holding("store", "app:deployables")
	noRight := holds(func(ctx context.Context, _, _ string) bool {
		auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
		return false
	})
	token := func(token string) func(*tokenSetter, context.Context) (map[string]any, error) {
		return func(s *tokenSetter, ctx context.Context) (map[string]any, error) { return s.set(ctx, "s", token) }
	}
	ensure := func(s *tokenSetter, ctx context.Context) (map[string]any, error) {
		return s.ensureStore(ctx, "s", "demo.myshopify.com", "")
	}
	for what, c := range map[string]struct {
		may   holds
		op    string
		after int // so many reads of it go well first
		ask   func(*tokenSetter, context.Context) (map[string]any, error)
	}{
		"the right, for a token":            {noRight, "", 0, token(raw)},
		"the right, for a store":            {noRight, "", 0, ensure},
		"the website, for a token":          {all, "query siteById", 0, token(raw)},
		"the website, for a store":          {all, "query siteById", 0, ensure},
		"the website, looked at again":      {all, "query siteById", 1, token(raw)},
		"the website, a store":              {all, "query siteById", 1, ensure},
		"what was built":                    {all, "query packageDeployments", 0, token(raw)},
		"the store":                         {all, "query storeById", 0, token(raw)},
		"whether the token is there":        {all, "find", 0, token(raw)},
		"which websites the store is of":    {all, "query sitesBoundToStore", 0, token("")},
		"the website, after a slow answer":  {all, "query siteById", 3, token(raw)},
		"the store, when a new one is made": {all, "query storeById", 0, ensure},
	} {
		t.Run(what, func(t *testing.T) {
			t.Cleanup(auth.SetPlacesDecide(true))
			w, seen := newStoreWorld(t, c.may), 0
			w.unread = func(op string) bool {
				if op != c.op {
					return false
				}
				seen++
				return seen > c.after
			}
			ctx, heard := auth.ContextWithReadFailures(person(nil))
			if r, err := c.ask(&w.setter, ctx); !discoverytest.TriesAgain(err) || r["reason"] != nil && r["reason"] != "" || w.wrote != 0 {
				t.Errorf("%v, %v after %d writes", r, err, w.wrote)
			}
			if heard.Err() == nil {
				t.Error("whoever called hears of no failed read")
			}
		})
	}
	// Once the token is kept, the call has failed halfway.
	t.Cleanup(auth.SetPlacesDecide(true))
	w := newStoreWorld(t, all)
	w.unread = func(op string) bool { return op == "query siteById" && w.wrote > 0 }
	if r, err := w.setter.set(person(nil), "s", raw); err == nil || discoverytest.TriesAgain(err) || errors.Is(err, memql.ErrCapabilityNotHeld) || w.wrote != 1 {
		t.Errorf("halfway: %v, %v after %d writes", r, err, w.wrote)
	}
}

// A store that is changed takes the permission where it is. One that moves takes it on both sides.
func TestTheGuardOfAStoreAsksWhereItIs(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	const own, other = "v1:accounts:account:self", "v1:accounts:account:other"
	in := func(part string, accounts ...string) func(account, verb, resource string) bool {
		return func(account, verb, resource string) bool {
			return verb == auth.VerbExecute && resource == "app:deployables/"+part && slices.Contains(accounts, account)
		}
	}
	for what, c := range map[string]struct {
		from, to string
		holds    func(account, verb, resource string) bool
		want     bool
	}{
		"a new one":                          {"", own, in("store", own), true},
		"a new one of no account yet":        {"", "", in("store", "self"), true},
		"a change":                           {own, own, in("store", own), true},
		"a change, with another permission":  {own, own, in("publish", own), false},
		"another account's":                  {other, other, in("store", own), false},
		"a move, with both":                  {own, other, in("store", own, other), true},
		"a move, without where it goes":      {own, other, in("store", own), false},
		"a move, without where it came from": {other, own, in("store", own), false},
	} {
		w := &memql.GuardedWrite{}
		if c.from != "" {
			w.Prior = map[string]any{"accountId": c.from}
		}
		if got := mayChangeStores(person(nil), discoverytest.Write(w, map[string]any{"accountId": c.to}, c.holds)); got != c.want {
			t.Errorf("%s: %v", what, got)
		}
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
