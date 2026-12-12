package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

const sandboxHost = "test--sample.example.test"

func sandboxRow() app.Row {
	return app.Row{ID: sites.SiteConcept + ":sample", Fields: map[string]any{
		"hostname": "sample.example.test", "status": "draft", "accountId": "v1:accounts:account:self",
		"candidateRef": "blob://sites/sample/v1", "previewBinding": map[string]any{"storeId": "preview"},
	}}
}

func TestSandboxNeedsThePersonAndTheirCurrentAccountRole(t *testing.T) {
	if _, ok := sandboxPerson(context.Background()); ok {
		t.Fatal("no sign-in")
	}
	for _, tc := range []struct {
		account, role string
		allowed       bool
	}{
		{"self", "owner", true}, {"self", "developer", true}, {"self", "admin", false}, {"self", "user", false}, {"self", "viewer", false},
		{"other", "owner", false}, {"other", "developer", false}, {"self", "", false},
	} {
		accounts := []memql.PersonAccount{{AccountID: tc.account, Role: tc.role}}
		if sandboxMember(accounts, "v1:accounts:account:self") != tc.allowed {
			t.Errorf("account=%q role=%q", tc.account, tc.role)
		}
	}
	if sandboxMember(nil, "self") || sandboxMember([]memql.PersonAccount{{AccountID: "self", Role: "owner"}}, "v1:other:account:self") {
		t.Fatal("invalid or no account")
	}
}

func TestSandboxGrantMustMatchBothBrowserAndScope(t *testing.T) {
	now := time.Now().UTC()
	nonce := sandboxSecret()
	ticket := sandboxSecret()
	target, ok := sandboxTargetFor(sandboxRow())
	if !ok {
		t.Fatal("no target")
	}
	challenge := target.browserChallenge(nonce)
	digest := target.digest(challenge, ticket, true)
	if digest == target.digest(target.browserChallenge(sandboxSecret()), ticket, true) || digest == target.digest(challenge, ticket, false) || digest == target.digest(challenge, sandboxSecret(), true) {
		t.Fatal("reused digest outside the browser, ticket or exchange phase")
	}
	for field, value := range map[string]any{"hostname": "moved.example.test", "accountId": "other", "candidateRef": "blob://sites/sample/v2", "previewBinding": map[string]any{"storeId": "other"}} {
		row := sandboxRow()
		row.Fields[field] = value
		changed, ok := sandboxTargetFor(row)
		if !ok || changed.digest(challenge, ticket, true) == digest {
			t.Errorf("grant not tied to %s", field)
		}
	}
	grant := map[string]any{"ownerUserId": "user", "identitySessionId": "session", "identityEpoch": float64(1), "siteId": target.site, "accountId": target.account, "candidateRef": target.candidate, "previewStoreId": target.store, "issuedAt": now, "expiresAt": now.Add(15 * time.Minute)}
	cred, ok := target.credential(grant, true, now)
	if !ok || cred != (verifier.SessionCredential{UserId: "user", SessionId: "session", RevocationEpoch: 1}) {
		t.Fatalf("valid grant denied %v", cred)
	}
	for field, value := range map[string]any{"revokedAt": now, "lastSeenAt": now, "expiresAt": now, "issuedAt": now.Add(time.Second), "ownerUserId": "", "identitySessionId": "", "identityEpoch": -1, "siteId": "other", "accountId": "other", "candidateRef": "other", "previewStoreId": "other"} {
		prev := grant[field]
		grant[field] = value
		if _, ok := target.credential(grant, true, now); ok {
			t.Errorf("accepted invalid %s", field)
		}
		grant[field] = prev
	}
	if _, ok := target.credential(grant, true, now.Add(2*time.Minute)); ok {
		t.Fatal("expired ticket accepted")
	}
	if _, ok := target.credential(grant, false, now); ok {
		t.Fatal("unexchanged grant used directly")
	}
	grant["lastSeenAt"] = now
	if _, ok := target.credential(grant, false, now.Add(3*time.Minute)); !ok {
		t.Fatal("browser grant expired too early")
	}
	if _, ok := target.credential(grant, false, now.Add(15*time.Minute)); ok {
		t.Fatal("expired browser grant accepted")
	}
}

func TestSandboxGrantCannotBeForgedOrReactivated(t *testing.T) {
	ctx := auth.ContextWithInternalOrigin(context.Background())
	for _, mutation := range []string{"", "createSitePreviewGrant", "consumeSitePreviewGrant", "touchSitePreviewGrant"} {
		if err := guardSandboxGrant(ctx, &memql.GuardedWrite{Mutation: mutation}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Fatalf("untrusted write %q: %v", mutation, err)
		}
	}
}

func TestSandboxAnonymousChallengeAndBrowserExchange(t *testing.T) {
	row := sandboxRow()
	gate := sandboxGate{signIn: "https://identity.example.test/auth/webauthn/login/begin"}
	request := func(method, path string, body string, cookies ...*http.Cookie) *http.Request {
		r := httptest.NewRequest(method, "https://"+sandboxHost+path, strings.NewReader(body))
		for _, c := range cookies {
			r.AddCookie(c)
		}
		return r
	}
	deny := func(r *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		if gate.serve(rr, r, row) {
			t.Fatal("unauthorized browser or exchange reached candidate")
		}
		if !strings.Contains(rr.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable challenge")
		}
		return rr
	}
	rr := deny(request("GET", "/asset.js", ""))
	var instruction struct{ Message, SiteId, Hostname, Challenge, SignIn string }
	if err := json.Unmarshal(rr.Body.Bytes(), &instruction); err != nil || rr.Code != 401 || instruction.Message == "" || instruction.SignIn != gate.signIn || !validSandboxSecret(instruction.SiteId) || strings.Contains(rr.Body.String(), row.ID) || instruction.Hostname != sandboxHost {
		t.Fatalf("missing challenge %d %s", rr.Code, rr.Body)
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("need a browser cookie")
	}
	browser := cookies[0]
	target, _ := sandboxTargetFor(row)
	if !browser.HttpOnly || !browser.Secure || browser.Path != "/" || browser.Domain != "" || !strings.HasPrefix(browser.Name, "__Host-") || instruction.Challenge != target.browserChallenge(browser.Value) || instruction.SiteId != sandboxAlias(sandboxHost, instruction.Challenge) || strings.Contains(rr.Body.String(), browser.Value) {
		t.Fatal("browser secret exposed or challenge not bound")
	}
	ticket := sandboxSecret()
	body := `{"ticket":"` + ticket + `"}`
	used := false
	var session string
	gate.admit = func(ctx context.Context, target sandboxTarget, challenge, secret, replacement string) (time.Time, error) {
		if challenge == instruction.Challenge && secret == ticket && replacement != "" && !used {
			used = true
			session = replacement
			return time.Now().Add(time.Minute), nil
		}
		if challenge == instruction.Challenge && secret == session && session != "" && replacement == "" {
			return time.Now().Add(time.Minute), nil
		}
		return time.Time{}, errors.New("private reason")
	}
	enter := func(origin, content, body string, cs ...*http.Cookie) *httptest.ResponseRecorder {
		r := request("POST", "/_memql/sandbox/enter", body, cs...)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", content)
		return deny(r)
	}
	const origin = "https://" + sandboxHost
	const jsonType = "application/json"
	for _, r := range []*httptest.ResponseRecorder{
		enter("https://other.example.test", jsonType, body, browser), enter(origin, "text/plain", body, browser),
		enter(origin, jsonType, body), enter(origin, jsonType, body, browser, browser), enter(origin, jsonType, body+"{}", browser),
	} {
		if r.Code < 400 || used {
			t.Fatal("invalid exchange consumed ticket")
		}
	}
	exchange := enter(origin, jsonType, body, browser)
	if exchange.Code != 204 || !used || exchange.Body.Len() > 0 || len(exchange.Result().Cookies()) != 1 {
		t.Fatalf("exchange failed %d %s", exchange.Code, exchange.Body)
	}
	access := exchange.Result().Cookies()[0]
	if !access.Secure || !access.HttpOnly || access.Value == ticket || access.Value != session {
		t.Fatal("session secret must rotate")
	}
	replay := enter(origin, jsonType, body, browser)
	if replay.Code < 400 || strings.Contains(replay.Body.String(), "private reason") {
		t.Fatal("replay or exposed private failure")
	}
	if !gate.serve(httptest.NewRecorder(), request("GET", "/", "", browser, access), row) {
		t.Fatal("valid session rejected")
	}
	deny(request("GET", "/", "", access))
	deny(request("GET", "/", "", browser, access, access))
	session = ""
	deny(request("HEAD", "/asset.js", "", browser, access))
}

// A grant's references may bring user nodes into the result bundle.
func TestSandboxExtractsExactlyOneGrantAmongReferencedNodes(t *testing.T) {
	sidecar := &memqlv1.MemoryNode{Concept: "v1:identity:user"}
	grant := &memqlv1.MemoryNode{Concept: sandboxGrant}
	if findSandboxGrant([]*memqlv1.MemoryNode{sidecar, grant}) != grant {
		t.Fatal("valid grant rejected")
	}
	if findSandboxGrant([]*memqlv1.MemoryNode{sidecar}) != nil || findSandboxGrant([]*memqlv1.MemoryNode{grant, sidecar, grant}) != nil {
		t.Fatal("absent or ambiguous grant accepted")
	}
}

// Identity's ordinary standing check assumes a verified signed token. A
// sandbox cookie must independently ensure its session still belongs to the
// same person and has not reached its server-side expiry.
func TestSandboxRequiresUnexpiredSessionForTheGrantOwner(t *testing.T) {
	now := time.Now().UTC()
	row := &identity.AuthSessionRow{UserId: "v1:identity:user:owner", ExpiresAt: now.Add(time.Minute)}
	if !sandboxSessionMatches(row, "owner", now) {
		t.Fatal("current session denied")
	}
	if sandboxSessionMatches(row, "other", now) || sandboxSessionMatches(row, "owner", row.ExpiresAt) || sandboxSessionMatches(nil, "owner", now) {
		t.Fatal("foreign, expired or missing session accepted")
	}
}

func TestSandboxRotationRechecksTheDeadlineAfterStanding(t *testing.T) {
	ctx := auth.ContextWithInternalOrigin(t.Context())
	ctx = context.WithValue(ctx, sandboxWriteKey{}, "consumeSitePreviewGrant")
	ctx = memql.ContextWithRowVersionFence(ctx, sandboxGrant, "grant", time.Now())
	w := &memql.GuardedWrite{Mutation: "consumeSitePreviewGrant", ID: "grant", Prior: map[string]any{"issuedAt": time.Now().UTC(), "expiresAt": time.Now().Add(15 * time.Minute)}}
	if err := guardSandboxGrant(ctx, w); err != nil {
		t.Fatal(err)
	}
	w.Prior["issuedAt"] = time.Now().Add(-ticketLifetime)
	if err := guardSandboxGrant(ctx, w); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatal("rotation did not recheck ticket expiry")
	}
	w.Prior["issuedAt"] = time.Now().Add(-time.Minute)
	w.Prior["expiresAt"] = time.Now()
	if err := guardSandboxGrant(ctx, w); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatal("rotation did not recheck grant expiry")
	}
}

func TestSandboxFailureHasOnePrivateRecord(t *testing.T) {
	var log strings.Builder
	original := slog.Default()
	t.Cleanup(func() { slog.SetDefault(original) })
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	rr := httptest.NewRecorder()
	sandboxFailure(rr, httptest.NewRequest(http.MethodPost, "https://"+sandboxHost+"/", nil), errors.New("private reason"))
	var entry struct {
		ID     string `json:"error_id"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(log.String()), &entry) != nil || entry.Reason != "private reason" || !regexp.MustCompile("^ERR-[0-9a-f]{32}$").MatchString(entry.ID) {
		t.Fatal("expected a single correlated refusal in the private log")
	}
	want := `{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + entry.ID + `"}}`
	if rr.Code != http.StatusForbidden || strings.TrimSpace(rr.Body.String()) != want {
		t.Fatal("public failure must contain only the safe message and same reference")
	}
}
