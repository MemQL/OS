package email

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// The owner's builtin, which checks the instance's one ACS connection and
// seals it as two instance secrets.

// connectionEndpoint is the resource the tests connect.
const connectionEndpoint = "https://x.communication.azure.com"

// connectionKeyBytes is the resource's access key; connectionKey, the base64
// of it, is the key as the owner types it.
var (
	connectionKeyBytes = []byte(strings.Repeat("c", 32))
	connectionKey      = base64.StdEncoding.EncodeToString(connectionKeyBytes)
)

// connectionOwnerContext is a signed-in cluster owner, owner-1.
func connectionOwnerContext() context.Context {
	return signedIn("owner-1", auth.RoleOwner, "", nil)
}

// writesTheConnection is who writes what is sealed for the owner: the instance where places
// decide, and the owner elsewhere.
func writesTheConnection() string {
	if auth.PlacesDecide() {
		return "system:email:connection"
	}
	return "owner-1"
}

// ownersRight is the right to a connection where the Owner alone has it.
func ownersRight(ctx context.Context, account, verb, resource string) bool {
	ac, _ := auth.AccessFromContext(ctx)
	return ac.IsClusterOwner() && connects(ctx, account, verb, resource)
}

// connectionFixture is a Service whose holds, secret lookups, calls and
// requests are recorded in order, as events: "hold <key>", "probe", "find
// <name>", "write <name>" (a setGlobalSecret), "call <op>" (any other call)
// and "release <key>". Its resource, whose key is connectionKeyBytes, answers
// every request with answer: as ACS answered when it was measured
// (acsAsMeasured), unless a case says otherwise. From the lostAt-th Verify on,
// counted from 1, its hold says it is lost.
type connectionFixture struct {
	service  *Service
	events   []string
	found    map[string][]string // what find answers for each name
	fresh    []bool              // whether each find was a fresh read
	written  []map[string]any    // the arguments of each setGlobalSecret
	writers  []string            // the actor each setGlobalSecret ran as
	requests []*http.Request
	bodies   []string // the body of each request, in order
	answer   func(*http.Request) (*http.Response, error)
	lostAt   int
}

// acsAsMeasured answers as an ACS resource whose key is key answered when it
// was measured, in December 2026, though always at once. A request whose
// signature it cannot verify: 401, Denied. A signed POST to emails:send of an
// empty object with no Operation-Id, which names no sender, recipient or
// content and so can never send: 400, BadRequest. A signed GET of an operation
// it does not hold: 504, which ACS gave after about 30 s, never 404. Anything
// else it was never measured answering, and it fails the test.
func acsAsMeasured(t *testing.T, key []byte) func(*http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		_, namesOperation := r.Header[http.CanonicalHeaderKey("Operation-Id")]
		switch {
		case !signedWith(r, body, key):
			return answerStatus(r, http.StatusUnauthorized, `{"error":{"code":"Denied"}}`), nil
		case r.Method == http.MethodPost && r.URL.Path == "/emails:send" && string(body) == "{}" && !namesOperation:
			return answerStatus(r, http.StatusBadRequest, `{"error":{"code":"BadRequest","message":"Request body validation error. See property 'content'"}}`), nil
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/emails/operations/"):
			return answerStatus(r, http.StatusGatewayTimeout, ``), nil
		}
		t.Errorf("the resource was sent %s %s with a body of %d bytes, which it was never measured answering", r.Method, r.URL, len(body))
		return answerStatus(r, http.StatusInternalServerError, ``), nil
	}
}

func newConnectionFixture(t *testing.T) *connectionFixture {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ac", 32))
	f := &connectionFixture{answer: acsAsMeasured(t, connectionKeyBytes)}
	verified := 0
	f.service = &Service{
		rights: rights(ownersRight),
		hold: func(_ context.Context, key string) (acsOperationGate, error) {
			f.events = append(f.events, "hold "+key)
			return connectionGate{
				verify: func(ctx context.Context) error {
					verified++
					if f.lostAt != 0 && verified >= f.lostAt {
						return memql.ErrWriteGateLost
					}
					return ctx.Err()
				},
				release: func() { f.events = append(f.events, "release "+key) },
			}, nil
		},
		find: func(ctx context.Context, name string) ([]string, error) {
			f.events = append(f.events, "find "+name)
			f.fresh = append(f.fresh, memql.FreshReadFromContext(ctx))
			return f.found[name], nil
		},
		call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op != "mutation setGlobalSecret" {
				f.events = append(f.events, "call "+op)
				return nil, nil
			}
			name, _ := args["name"].(string)
			f.events = append(f.events, "write "+name)
			f.written = append(f.written, args)
			writer := ""
			if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
				writer = ac.UserId
			}
			f.writers = append(f.writers, writer)
			return nil, nil
		},
		transport: acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			f.events = append(f.events, "probe")
			var body []byte
			if r.Body != nil {
				body, _ = io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(body)) // for answer, which may read it too
			}
			f.requests = append(f.requests, r)
			f.bodies = append(f.bodies, string(body))
			return f.answer(r)
		}),
	}
	return f
}

// connectionGate is a hold of the fixture's: Verify and Release do as it says.
type connectionGate struct {
	verify  func(context.Context) error
	release func()
}

func (g connectionGate) Verify(ctx context.Context) error { return g.verify(ctx) }
func (g connectionGate) Release()                         { g.release() }

// answerStatus is the resource's answer to r: status, with body.
func answerStatus(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

// connect runs the builtin's handler, the plug-in's capability setConnection,
// as ctx, and returns the reply its one node carries.
func (f *connectionFixture) connect(t *testing.T, ctx context.Context, endpoint, key string) (map[string]any, error) {
	t.Helper()
	for _, capability := range f.service.Capabilities() {
		if capability.Name != "setConnection" {
			continue
		}
		nodes, err := capability.Handler(ctx, map[string]any{"endpoint": endpoint, "accessKey": key}, 0)
		if err != nil {
			return nil, err
		}
		if len(nodes) != 1 || nodes[0].Concept != "integration:email:result" {
			t.Fatalf("the connection answered %+v, want one node of integration:email:result", nodes)
		}
		var reply map[string]any
		if err := json.Unmarshal(nodes[0].Payload, &reply); err != nil {
			t.Fatalf("the connection answered %s: %v", nodes[0].Payload, err)
		}
		return reply, nil
	}
	t.Fatal("the email plug-in has no capability setConnection")
	return nil, nil
}

// TestConnectionNeedsTheClusterOwner: only a signed-in cluster owner connects
// the instance. Nobody, a developer, a synthetic owner, an owner with no user
// and the instance itself are refused before anything is held, asked, looked
// up or written; the owner's call of the builtin is answered ok.
func TestConnectionNeedsTheClusterOwner(t *testing.T) {
	discoverytest.BothWays(t, testConnectionNeedsTheClusterOwner)
}

func testConnectionNeedsTheClusterOwner(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), "system:email:connection-test")
	if err != nil {
		t.Fatal(err)
	}
	as := func(ac *auth.AccessContext) context.Context {
		return auth.ContextWithClaims(auth.ContextWithAccess(context.Background(), ac), map[string]any{"sub": ac.UserId})
	}
	for name, ctx := range map[string]context.Context{
		"no access":             context.Background(),
		"a developer":           as(&auth.AccessContext{UserId: "developer-1", Role: auth.RoleDeveloper}),
		"a synthetic owner":     as(&auth.AccessContext{UserId: "owner-1", Role: auth.RoleOwner, Synthetic: true}),
		"an owner with no user": as(&auth.AccessContext{Role: auth.RoleOwner}),
		"the instance":          instance,
	} {
		t.Run(name, func(t *testing.T) {
			f := newConnectionFixture(t)
			reply, err := f.connect(t, ctx, connectionEndpoint, connectionKey)
			if !errors.Is(err, memql.ErrCapabilityNotHeld) || reply != nil {
				t.Errorf("the connection answered %v (%v), want a refusal of a capability not held", reply, err)
			}
			if len(f.events) != 0 {
				t.Errorf("a refused connection made %v, want nothing", f.events)
			}
		})
	}
	f := newConnectionFixture(t)
	reply, err := f.connect(t, connectionOwnerContext(), connectionEndpoint, connectionKey)
	if err != nil || reply["reason"] != "ok" {
		t.Errorf("the owner's connection answered %v (%v), want ok", reply, err)
	}
}

// TestConnectionRefusesABadEndpointOrKey: an endpoint that is not
// https://<name>.communication.azure.com alone, or a key that is not the base64
// of at least 32 bytes, is refused by its reason, with nothing held, asked or
// written.
func TestConnectionRefusesABadEndpointOrKey(t *testing.T) {
	discoverytest.BothWays(t, testConnectionRefusesABadEndpointOrKey)
}

func testConnectionRefusesABadEndpointOrKey(t *testing.T) {
	short := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("c", 31)))
	for _, tc := range []struct{ name, endpoint, key, reason string }{
		{"plain http", "http://x.communication.azure.com", connectionKey, "endpoint_invalid"},
		{"a port", "https://x.communication.azure.com:443", connectionKey, "endpoint_invalid"},
		{"a user", "https://u@x.communication.azure.com", connectionKey, "endpoint_invalid"},
		{"a path", "https://x.communication.azure.com/emails", connectionKey, "endpoint_invalid"},
		{"a query", "https://x.communication.azure.com?a=1", connectionKey, "endpoint_invalid"},
		{"a bare query mark", "https://x.communication.azure.com?", connectionKey, "endpoint_invalid"},
		{"a host outside ACS", "https://x.example.com", connectionKey, "endpoint_invalid"},
		{"no endpoint", "", connectionKey, "endpoint_invalid"},
		{"no key", connectionEndpoint, "", "access_key_invalid"},
		{"a key that is not base64", connectionEndpoint, "not base64", "access_key_invalid"},
		{"a key of 31 bytes", connectionEndpoint, short, "access_key_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConnectionFixture(t)
			reply, err := f.service.setConnection(connectionOwnerContext(), tc.endpoint, tc.key)
			if err != nil || !maps.Equal(reply, map[string]any{"reason": tc.reason}) {
				t.Errorf("the connection answered %v (%v), want only the reason %s", reply, err, tc.reason)
			}
			if len(f.events) != 0 {
				t.Errorf("a refused connection made %v, want nothing", f.events)
			}
		})
	}
}

// TestConnectionProbeSendsNoMail: a good endpoint and key are checked with one
// request, which sends no mail: a POST to emails:send of exactly {}, with no
// Operation-Id, signed with the key, under a 20 s bound. An empty object names
// no sender, recipient or content, so it can never send. No operation is asked
// about: with the right key, ACS answers that GET with 504 after about 30 s,
// never 404, so it never confirms a key. Only a 400 whose error code is exactly
// BadRequest, the resource's refusal of a signed request it could read,
// passes. Any other answer, or none within the bound, refuses the connection,
// and nothing is looked up or written.
func TestConnectionProbeSendsNoMail(t *testing.T) {
	discoverytest.BothWays(t, testConnectionProbeSendsNoMail)
}

func testConnectionProbeSendsNoMail(t *testing.T) {
	t.Run("the resource's key", func(t *testing.T) {
		f := newConnectionFixture(t)
		reply, err := f.service.setConnection(connectionOwnerContext(), connectionEndpoint, connectionKey)
		if err != nil || reply["reason"] != "ok" {
			t.Fatalf("the connection answered %v (%v), want ok", reply, err)
		}
		if len(f.requests) != 1 {
			t.Fatalf("the connection made %d requests, want 1", len(f.requests))
		}
		r := f.requests[0]
		if r.Method != http.MethodPost || r.URL.String() != "https://x.communication.azure.com/emails:send?api-version=2025-09-01" {
			t.Fatalf("the probe was %s %s, want POST https://x.communication.azure.com/emails:send?api-version=2025-09-01", r.Method, r.URL)
		}
		if f.bodies[0] != "{}" {
			t.Errorf("the probe carried %q, want exactly {}", f.bodies[0])
		}
		if id, named := r.Header[http.CanonicalHeaderKey("Operation-Id")]; named {
			t.Errorf("the probe named the Operation-Id %q, want none", id)
		}
		digest := sha256.Sum256([]byte("{}"))
		hash := base64.StdEncoding.EncodeToString(digest[:])
		if got := r.Header.Get("x-ms-content-sha256"); got != hash {
			t.Errorf("x-ms-content-sha256 is %q, want %q, the hash of {}", got, hash)
		}
		date := r.Header.Get("x-ms-date")
		if at, err := time.Parse(http.TimeFormat, date); err != nil || at.Location() != time.UTC || at.Format(http.TimeFormat) != date || time.Since(at).Abs() >= time.Minute {
			t.Errorf("x-ms-date is %q, want an HTTP date in UTC, of now", date)
		}
		mac := hmac.New(sha256.New, connectionKeyBytes)
		_, _ = io.WriteString(mac, "POST\n/emails:send?api-version=2025-09-01\n"+date+";x.communication.azure.com;"+hash)
		want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if got := r.Header.Get("Authorization"); got != want {
			t.Errorf("the probe's Authorization is %q, want %q", got, want)
		}
		if deadline, bounded := r.Context().Deadline(); !bounded || time.Until(deadline) > 20*time.Second {
			t.Errorf("the probe waits until %v (bounded %v), want at most 20 s", deadline, bounded)
		}
	})
	status := func(code int, body string) func(*http.Request) (*http.Response, error) {
		return func(r *http.Request) (*http.Response, error) { return answerStatus(r, code, body), nil }
	}
	oneBitOff := slices.Clone(connectionKeyBytes)
	oneBitOff[len(oneBitOff)-1] ^= 1
	for _, tc := range []struct {
		name   string
		key    string
		answer func(*http.Request) (*http.Response, error) // nil: as measured
	}{
		{"a key one bit off, which the resource answers 401 Denied", base64.StdEncoding.EncodeToString(oneBitOff), nil},
		{"a 401", connectionKey, status(http.StatusUnauthorized, `{"error":{"code":"Denied"}}`)},
		{"a 403", connectionKey, status(http.StatusForbidden, `{"error":{"code":"Forbidden"}}`)},
		{"a 404, which the GET's check took for the key", connectionKey, status(http.StatusNotFound, `{}`)},
		{"a 500", connectionKey, status(http.StatusInternalServerError, `{}`)},
		{"a 504", connectionKey, status(http.StatusGatewayTimeout, ``)},
		{"a 400 of another code", connectionKey, status(http.StatusBadRequest, `{"error":{"code":"UnsupportedApiVersion","message":"The requested api-version is unsupported."}}`)},
		{"a 400 whose code is BadRequest in another case", connectionKey, status(http.StatusBadRequest, `{"error":{"code":"badrequest"}}`)},
		{"a 400 with no body", connectionKey, status(http.StatusBadRequest, ``)},
		{"a 400 whose body is not JSON", connectionKey, status(http.StatusBadRequest, `Bad Request`)},
		{"a 202, as for a message taken", connectionKey, func(r *http.Request) (*http.Response, error) {
			answer := answerStatus(r, http.StatusAccepted, `{"id":"11111111-1111-1111-1111-111111111111","status":"Running"}`)
			answer.Header.Set("Operation-Location", "https://x.communication.azure.com/emails/operations/11111111-1111-1111-1111-111111111111?api-version=2025-09-01")
			return answer, nil
		}},
		{"a 200 that names BadRequest", connectionKey, status(http.StatusOK, `{"error":{"code":"BadRequest"}}`)},
		{"a redirect, which is not followed", connectionKey, func(r *http.Request) (*http.Response, error) {
			answer := answerStatus(r, http.StatusTemporaryRedirect, ``)
			answer.Header.Set("Location", "https://elsewhere.example.test/emails:send?api-version=2025-09-01")
			return answer, nil
		}},
		{"a transport error", connectionKey, func(*http.Request) (*http.Response, error) {
			return nil, errors.New("the resource could not be reached")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConnectionFixture(t)
			if tc.answer != nil {
				f.answer = tc.answer
			}
			reply, err := f.service.setConnection(connectionOwnerContext(), connectionEndpoint, tc.key)
			if err != nil || !maps.Equal(reply, map[string]any{"reason": "connection_refused"}) {
				t.Errorf("the connection answered %v (%v), want only the reason connection_refused", reply, err)
			}
			if want := []string{"hold email:connection", "probe", "release email:connection"}; !slices.Equal(f.events, want) {
				t.Errorf("the connection made %v, want %v: one request, no lookup and no write", f.events, want)
			}
		})
	}
	// No answer: the resource holds the request until the probe gives up. The
	// caller's own deadline, shorter than the probe's 20 s, stands in for it.
	t.Run("no answer within the probe's time", func(t *testing.T) {
		f := newConnectionFixture(t)
		f.answer = func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		ctx, cancel := context.WithTimeout(connectionOwnerContext(), 100*time.Millisecond)
		defer cancel()
		reply, err := f.service.setConnection(ctx, connectionEndpoint, connectionKey)
		if err != nil || !maps.Equal(reply, map[string]any{"reason": "connection_refused"}) {
			t.Errorf("the connection answered %v (%v), want only the reason connection_refused", reply, err)
		}
		if want := []string{"hold email:connection", "probe", "release email:connection"}; !slices.Equal(f.events, want) {
			t.Errorf("the connection made %v, want %v: one request, no lookup and no write", f.events, want)
		}
	})
}

// TestConnectionReplacesTheRowItFinds: the connection is sealed as two
// instance secrets, written as the owner under the hold email:connection: the
// endpoint, without its slash, and then the key. A secret's row found by its
// name, read fresh, is written again under its id; a name with no row gets a
// fresh id. Two rows under either name are ambiguous, and nothing is written.
func TestConnectionReplacesTheRowItFinds(t *testing.T) {
	discoverytest.BothWays(t, testConnectionReplacesTheRowItFinds)
}

func testConnectionReplacesTheRowItFinds(t *testing.T) {
	f := newConnectionFixture(t)
	f.found = map[string][]string{AccessKeySecret: {"stored-key-row"}}
	reply, err := f.service.setConnection(connectionOwnerContext(), connectionEndpoint+"/", connectionKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"reason": "ok", "endpoint": connectionEndpoint, "fingerprint": secret.Fingerprint(connectionKey)}; !maps.Equal(reply, want) {
		t.Errorf("the connection answered %v, want %v", reply, want)
	}
	if want := []string{"hold email:connection", "probe", "find EMAIL_ACS_ENDPOINT", "find EMAIL_ACS_ACCESS_KEY", "write EMAIL_ACS_ENDPOINT", "write EMAIL_ACS_ACCESS_KEY", "release email:connection"}; !slices.Equal(f.events, want) {
		t.Errorf("the connection made %v, want %v", f.events, want)
	}
	if slices.Contains(f.fresh, false) {
		t.Errorf("the secrets were looked up through this node's cache (fresh reads %v), want every lookup fresh", f.fresh)
	}
	if len(f.written) != 2 {
		t.Fatalf("%d setGlobalSecret, want 2", len(f.written))
	}
	for i, tc := range []struct{ name, value string }{{EndpointSecret, connectionEndpoint}, {AccessKeySecret, connectionKey}} {
		row := f.written[i]
		if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, []string{"addedBy", "encryptedValue", "fingerprint", "id", "kind", "name"}) {
			t.Errorf("%s was written with %v, want exactly id, name, encryptedValue, fingerprint, kind and addedBy", tc.name, keys)
		}
		sealed, _ := row["encryptedValue"].(string)
		if value, err := secret.Decrypt(sealed); err != nil || value != tc.value {
			t.Errorf("%s was sealed as %q (%v), want %q", tc.name, value, err, tc.value)
		}
		if row["name"] != tc.name || row["fingerprint"] != secret.Fingerprint(tc.value) || row["kind"] != "vendor_api_key" || row["addedBy"] != "owner-1" || f.writers[i] != writesTheConnection() {
			t.Errorf("%s was written as %v by %q, want its name and fingerprint, kind vendor_api_key, added by owner-1 and written as %s", tc.name, row, f.writers[i], writesTheConnection())
		}
	}
	if id := f.written[1]["id"]; id != "stored-key-row" {
		t.Errorf("the key's row was written under %v, want the row found, stored-key-row", id)
	}
	if id, _ := f.written[0]["id"].(string); id == "" || id == "stored-key-row" {
		t.Errorf("the endpoint's row was written under %q, want a fresh id", id)
	}

	for _, name := range []string{EndpointSecret, AccessKeySecret} {
		t.Run("two rows named "+name, func(t *testing.T) {
			f := newConnectionFixture(t)
			f.found = map[string][]string{name: {"one-row", "another-row"}}
			reply, err := f.service.setConnection(connectionOwnerContext(), connectionEndpoint, connectionKey)
			if err != nil || !maps.Equal(reply, map[string]any{"reason": "secret_name_ambiguous"}) {
				t.Errorf("the connection answered %v (%v), want only the reason secret_name_ambiguous", reply, err)
			}
			if len(f.written) != 0 || !slices.Contains(f.events, "release email:connection") {
				t.Errorf("the connection made %v, want no write and the hold released", f.events)
			}
		})
	}
}

// TestConnectionWritesNothingOnceItsHoldIsLost: the hold is checked after the
// probe, before the secrets are looked up, and again once they are sealed,
// before they are written. A hold lost by then ends the connection with that
// error, and nothing is written.
func TestConnectionWritesNothingOnceItsHoldIsLost(t *testing.T) {
	discoverytest.BothWays(t, testConnectionWritesNothingOnceItsHoldIsLost)
}

func testConnectionWritesNothingOnceItsHoldIsLost(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lostAt int
		finds  int
	}{
		{"lost before the lookups", 1, 0},
		{"lost before the writes", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConnectionFixture(t)
			f.lostAt = tc.lostAt
			reply, err := f.service.setConnection(connectionOwnerContext(), connectionEndpoint, connectionKey)
			if !errors.Is(err, memql.ErrWriteGateLost) || reply != nil {
				t.Errorf("the connection answered %v (%v), want the hold's loss", reply, err)
			}
			if len(f.fresh) != tc.finds || len(f.written) != 0 || !slices.Contains(f.events, "release email:connection") {
				t.Errorf("the connection made %v, want %d lookups, no write and the hold released", f.events, tc.finds)
			}
		})
	}
}

// TestSecretNameLookupPicksOnlyExactCurrentSecretRows: a lookup of a secret's
// rows by name counts each instance secret of exactly that name once, and no
// deleted row and no related node of another concept. (A copy of
// deployables/storefront's, with its copy of secretIDs, and one more row: a
// deleted row whose payload still names the secret.)
func TestSecretNameLookupPicksOnlyExactCurrentSecretRows(t *testing.T) {
	rows := []map[string]any{
		{"id": "v1:platform:globalSecret:existing", "payload": map[string]any{"name": AccessKeySecret}},
		{"id": "v1:platform:globalSecret:existing", "name": AccessKeySecret},
		{"id": "v1:platform:globalSecret:unrelated", "name": "OTHER_SECRET"},
		{"id": "v1:platform:globalSecret:gone", "name": AccessKeySecret, "deleted": true},
		{"id": "v1:platform:globalSecret:removed", "deleted": true, "payload": map[string]any{"name": AccessKeySecret}},
		{"id": "v1:identity:user:linked", "name": AccessKeySecret},
	}
	if ids := secretIDs(rows, AccessKeySecret); len(ids) != 1 || ids[0] != "existing" {
		t.Fatalf("secret lookup returned %v", ids)
	}
}
