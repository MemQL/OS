package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const sandboxHost = "test--sample.example.test"

// secretLike is a sandbox secret, challenge or alias: 64 hex characters.
var secretLike = regexp.MustCompile(`[0-9a-f]{64}`)

// cut shortens every secret in a failure message to its first 6 characters.
func cut(s string) string {
	return secretLike.ReplaceAllStringFunc(s, func(v string) string { return v[:6] + "…" })
}

func TestCutShowsNoWholeSecret(t *testing.T) {
	secret := sandboxSecret()
	h := http.Header{"Set-Cookie": {browserCookie + "=" + secret + "; Path=/; Secure"}, "Location": {"https://os.example.test/sandbox#challenge=" + secret}}
	got := cut(fmt.Sprint(h))
	if strings.Contains(got, secret) || !strings.Contains(got, secret[:6]+"…") || !strings.Contains(got, "Path=/") {
		t.Fatalf("cut shows %q", got)
	}
}

func sandboxRow() app.Row {
	return app.Row{ID: sites.SiteConcept + ":sample", Fields: map[string]any{
		"hostname": "sample.example.test", "status": "draft", "accountId": "v1:accounts:account:self",
		"candidateRef": "blob://sites/sample/v1", "previewBinding": map[string]any{"storeId": "preview"},
	}}
}

func TestSandboxNeedsThePersonAndTheirCurrentAccountRole(t *testing.T) {
	discoverytest.BothWays(t, testSandboxNeedsThePersonAndTheirCurrentAccountRole)
}

func testSandboxNeedsThePersonAndTheirCurrentAccountRole(t *testing.T) {
	if _, ok := sandboxPerson(context.Background()); ok {
		t.Fatal("no sign-in")
	}
	for _, tc := range []struct {
		account, role string
		cluster       auth.Role // beside the two owner roles alone
		allowed       bool
	}{
		{"self", "instance-owner", "owner", true}, {"self", "organization-owner", "viewer", false}, {"self", "organization-owner", "admin", false}, {"self", "organization-owner", "developer", true},
		{"self", "owner", "", true}, {"self", "developer", "", true}, {"self", "admin", "", false}, {"self", "user", "", false}, {"self", "viewer", "", false},
		{"other", "owner", "", false}, {"other", "developer", "", false}, {"self", "", "", false},
	} {
		accounts := []memql.PersonAccount{{AccountID: tc.account, Role: tc.role, ClusterRole: tc.cluster}}
		if sandboxMember(accounts, "v1:accounts:account:self") != tc.allowed {
			t.Errorf("account=%q role=%q cluster=%q", tc.account, tc.role, tc.cluster)
		}
	}
	if sandboxMember(nil, "self") || sandboxMember([]memql.PersonAccount{{AccountID: "self", Role: "owner"}}, "v1:other:account:self") {
		t.Fatal("invalid or no account")
	}
}

// foundSite is a site as the sandbox finds it, by its id and by its host name.
type foundSite app.Row

func (s foundSite) Get(context.Context, string, string) (app.Row, bool, error) {
	return app.Row(s), true, nil
}
func (s foundSite) Holder(context.Context, string) (string, bool, error) { return s.ID, true, nil }

// A browser gets its ticket to a site's sandbox from a person with a place in
// the site's account, in a session of their own that still stands, and with the
// role that their sign-in read for them.
func TestSandboxTicketNeedsAPersonOfTheSitesAccount(t *testing.T) {
	type claims = map[string]any
	session := func(id string, revokedAt any) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:authSession", ID: id, Fields: map[string]any{
			"userId": theOwner, "expiresAt": time.Now().Add(time.Hour), "revokedAt": revokedAt,
		}}
	}
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", session("s1", nil), session("ended", time.Now()))
	own := func(c claims) context.Context { return signedIn(t, ownersCall(c), engine) }
	for what, tc := range map[string]struct {
		caller  context.Context
		account string // the site's
		want    error
	}{
		"a person of the site's account":       {own(claims{"sid": "s1"}), "self", nil},
		"a person with no place in it":         {own(claims{"sid": "s1"}), "other", sandboxDenied},
		"a role that their sign-in never read": {ownersCall(claims{"sid": "s1"}), "self", sandboxDenied},
		"a token that names no session":        {own(nil), "self", sandboxDenied},
		"a revocation epoch that is no number": {own(claims{"sid": "s1", "revocation_epoch": "1"}), "self", sandboxDenied},
		"a session that was ended":             {own(claims{"sid": "ended"}), "self", verifier.ErrSessionRevoked},
	} {
		site := sandboxRow()
		site.Fields["accountId"] = "v1:accounts:account:" + tc.account
		p := &sitePreview{engine: engine, reader: foundSite(site), names: foundSite(site), identity: &identity.Store{Engine: engine, Logger: engine.Logger}}
		challenge := sandboxSecret()
		args := map[string]any{"siteId": sandboxAlias(sandboxHost, challenge), "hostname": sandboxHost, "challenge": challenge}
		if _, err := p.authorize(tc.caller, args, 0); !errors.Is(err, tc.want) {
			t.Errorf("%s: %s, want %v", what, cut(fmt.Sprint(err)), tc.want)
		}
	}
}

// Behind a browser there is a person. When the browser hands in its ticket, and
// at every request with its pass, the sandbox reads the grant, the person's
// place in the site's account and their session anew, whatever it answered
// before.
func TestSandboxAsksAnewAtEveryRequest(t *testing.T) {
	discoverytest.BothWays(t, testSandboxAsksAnewAtEveryRequest)
}

func testSandboxAsksAnewAtEveryRequest(t *testing.T) {
	site, _ := sandboxTargetFor(sandboxRow())
	challenge, secret := sandboxSecret(), sandboxSecret()
	now := time.Now()
	person := map[string]any{"active": true, "role": auth.RoleOwner}
	session := map[string]any{"userId": theOwner, "expiresAt": now.Add(time.Hour)}
	grant := map[string]any{
		"ownerUserId": theOwner, "identitySessionId": "s1", "identityEpoch": 0,
		"siteId": site.site, "accountId": site.account, "candidateRef": site.candidate, "previewStoreId": site.store,
		"issuedAt": now, "expiresAt": now.Add(sandboxLifetime),
	}
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "",
		discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: person},
		discoverytest.Row{Kind: "v1:identity:authSession", ID: "s1", Fields: session},
		discoverytest.Row{Kind: sandboxGrant, ID: "g1", Fields: grant})
	p := &sitePreview{engine: engine, identity: &identity.Store{Engine: engine, Logger: engine.Logger}}
	// The stand-in reads a record each time it is asked for it, so each case
	// changes one field while the instance runs.
	for _, tc := range []struct {
		what   string
		record map[string]any
		field  string
		value  any
		want   error
	}{
		{"a person of the site's account", person, "role", auth.RoleOwner, nil},
		{"they may only look there now", person, "role", discoverytest.Viewer, sandboxDenied},
		{"their session was ended", session, "revokedAt", now, verifier.ErrSessionRevoked},
		{"their session has run out", session, "expiresAt", now, verifier.ErrSessionUnknown},
		{"the grant is for another site", grant, "siteId", "other", sandboxDenied},
		{"the grant is for another secret", grant, "tokenHash", "other", sandboxDenied},
	} {
		// A ticket has not been seen yet, and is handed in for the secret of a pass.
		for with, replacement := range map[string]string{"a ticket": sandboxSecret(), "a pass": ""} {
			grant["tokenHash"], grant["lastSeenAt"] = site.digest(challenge, secret, replacement != ""), nil
			if replacement == "" {
				grant["lastSeenAt"] = now
			}
			p.kept = nil // where places decide, what somebody may do is kept for a moment
			before := tc.record[tc.field]
			tc.record[tc.field] = tc.value
			if _, err := p.admit(t.Context(), site, challenge, secret, replacement); !errors.Is(err, tc.want) {
				t.Errorf("%s, with %s: %s, want %v", tc.what, with, cut(fmt.Sprint(err)), tc.want)
			}
			tc.record[tc.field] = before
		}
	}
	// Another browser uses the ticket while the sandbox asks about the session.
	grant["tokenHash"], grant["lastSeenAt"] = site.digest(challenge, secret, true), nil
	session["revokedAt"] = discoverytest.WhenRead(func() { grant["lastSeenAt"] = now })
	if _, err := p.admit(t.Context(), site, challenge, secret, sandboxSecret()); !errors.Is(err, sandboxDenied) {
		t.Errorf("a ticket that another browser was quicker with: %s, want %v", cut(fmt.Sprint(err)), sandboxDenied)
	}
	// The pass runs out while the sandbox asks about the session.
	soon := time.Now().Add(300 * time.Millisecond)
	grant["tokenHash"], grant["lastSeenAt"], grant["expiresAt"] = site.digest(challenge, secret, false), now, soon
	session["revokedAt"] = discoverytest.WhenRead(func() { time.Sleep(time.Until(soon)) })
	if _, err := p.admit(t.Context(), site, challenge, secret, ""); !errors.Is(err, sandboxDenied) {
		t.Errorf("a pass that ran out meanwhile: %s, want %v", cut(fmt.Sprint(err)), sandboxDenied)
	}
}

func TestSandboxGrantMustMatchBothBrowserAndScope(t *testing.T) {
	discoverytest.BothWays(t, testSandboxGrantMustMatchBothBrowserAndScope)
}

func testSandboxGrantMustMatchBothBrowserAndScope(t *testing.T) {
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
		t.Fatalf("missing challenge %d %s", rr.Code, cut(rr.Body.String()))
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

func browserNavigation(method, target string, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(method, "https://"+sandboxHost+target, nil)
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Dest", "document")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

// A person's browser that opens the sandbox's address with no pass is sent to
// the sign-in page, carrying what today's JSON carries, in the address's
// fragment, so that it never reaches a server.
func TestGateSendsANavigationToThePage(t *testing.T) {
	row := sandboxRow()
	gate := sandboxGateFor("https://identity.example.test")
	rr := httptest.NewRecorder()
	if gate.serve(rr, browserNavigation(http.MethodGet, "/"), row) {
		t.Fatal("a browser with no pass reached the candidate")
	}
	if rr.Code != http.StatusFound || rr.Body.Len() != 0 {
		t.Fatalf("want 302 with an empty body, got %d %q", rr.Code, cut(rr.Body.String()))
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != browserCookie || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].Path != "/" || cookies[0].Domain != "" || cookies[0].SameSite != http.SameSiteLaxMode || !cookies[0].Expires.IsZero() || !validSandboxSecret(cookies[0].Value) {
		t.Fatalf("the browser cookie is not set as today: %s", cut(fmt.Sprint(rr.Header().Values("Set-Cookie"))))
	}
	target, _ := sandboxTargetFor(row)
	challenge := target.browserChallenge(cookies[0].Value)
	want := "https://os.example.test/sandbox#site=" + sandboxAlias(sandboxHost, challenge) + "&host=" + sandboxHost + "&challenge=" + challenge
	if got := rr.Header().Get("Location"); got != want {
		t.Fatalf("Location = %q, want %q", cut(got), cut(want))
	}
	if rr.Header().Get("Cache-Control") != "private, no-store" || rr.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers changed: %s", cut(fmt.Sprint(rr.Header())))
	}
	if strings.Contains(rr.Header().Get("Location"), cookies[0].Value) {
		t.Fatal("the browser secret is in the address")
	}

	// A browser that already has its cookie keeps its challenge.
	again := httptest.NewRecorder()
	gate.serve(again, browserNavigation(http.MethodGet, "/route", cookies[0]), row)
	if again.Code != http.StatusFound || again.Header().Get("Location") != want || len(again.Result().Cookies()) != 0 {
		t.Fatalf("a second navigation of the same browser: %d %q", again.Code, cut(again.Header().Get("Location")))
	}
}

func TestGateKeepsItsAnswerForAnythingElse(t *testing.T) {
	row := sandboxRow()
	gate := sandboxGateFor("https://identity.example.test")
	for name, r := range map[string]*http.Request{
		"no Sec-Fetch headers": httptest.NewRequest(http.MethodGet, "https://"+sandboxHost+"/", nil),
		"an image": func() *http.Request {
			r := browserNavigation(http.MethodGet, "/logo.png")
			r.Header.Set("Sec-Fetch-Dest", "image")
			return r
		}(),
		"a fetch": func() *http.Request {
			r := browserNavigation(http.MethodGet, "/runtime-config.json")
			r.Header.Set("Sec-Fetch-Mode", "cors")
			return r
		}(),
		"only the mode": func() *http.Request {
			r := browserNavigation(http.MethodGet, "/")
			r.Header.Del("Sec-Fetch-Dest")
			return r
		}(),
		"only the destination": func() *http.Request {
			r := browserNavigation(http.MethodGet, "/")
			r.Header.Del("Sec-Fetch-Mode")
			return r
		}(),
		"a HEAD": browserNavigation(http.MethodHead, "/"),
	} {
		rr := httptest.NewRecorder()
		if gate.serve(rr, r, row) {
			t.Fatalf("%s: reached the candidate", name)
		}
		if rr.Code != http.StatusUnauthorized || rr.Header().Get("Location") != "" || rr.Header().Get("Content-Type") != "application/json" || len(rr.Result().Cookies()) != 1 {
			t.Fatalf("%s: %d %s", name, rr.Code, cut(fmt.Sprint(rr.Header())))
		}
		if r.Method == http.MethodHead {
			if rr.Body.Len() != 0 {
				t.Fatalf("%s: a body", name)
			}
			continue
		}
		var fields map[string]string
		if err := json.Unmarshal(rr.Body.Bytes(), &fields); err != nil || len(fields) != 5 || fields["message"] == "" || fields["signIn"] != "https://identity.example.test/auth/webauthn/login/begin" || fields["hostname"] != sandboxHost || !validSandboxSecret(fields["siteId"]) || !validSandboxSecret(fields["challenge"]) {
			t.Fatalf("%s: not today's five fields: %s", name, cut(rr.Body.String()))
		}
	}
}

func TestGateWithNoPageAddress(t *testing.T) {
	row := sandboxRow()
	for _, setting := range []string{"", "  ", "identity", "https://", "https://sign-in.example.test", "://identity.example.test"} {
		gate := sandboxGateFor(setting)
		rr := httptest.NewRecorder()
		if gate.serve(rr, browserNavigation(http.MethodGet, "/"), row) {
			t.Fatalf("%q: reached the candidate", setting)
		}
		var fields map[string]string
		if rr.Code != http.StatusUnauthorized || rr.Header().Get("Location") != "" || json.Unmarshal(rr.Body.Bytes(), &fields) != nil || len(fields) != 5 {
			t.Fatalf("%q: %d %q", setting, rr.Code, cut(rr.Body.String()))
		}
	}
}

// A post to a site's form on its sandbox host goes through the gate as a GET
// does. With no pass it is refused as any other post is, and the surface never
// sees it, even when the browser posts it as a navigation; with a pass the
// surface is handed the sandbox's own view of the site, whose store is the
// preview store and never the live one.
func TestSandboxFormNeedsAPass(t *testing.T) {
	site := sandboxRow()
	site.Fields["binding"] = map[string]any{"storeId": "live"}
	site.Fields["ownerUserId"] = "v1:identity:user:owner"
	site.Fields["shopperForms"] = true
	target, _ := sandboxTargetFor(site)
	browser := &http.Cookie{Name: browserCookie, Value: sandboxSecret()}
	pass := &http.Cookie{Name: sessionCookie, Value: sandboxSecret()}
	gate := sandboxGateFor("https://identity.example.test")
	admitted := 0
	gate.admit = func(_ context.Context, t sandboxTarget, challenge, secret, replacement string) (time.Time, error) {
		if t != target || challenge != target.browserChallenge(browser.Value) || secret != pass.Value || replacement != "" {
			return time.Time{}, sandboxDenied
		}
		admitted++
		return time.Now().Add(time.Minute), nil
	}
	var rows []app.Row
	var handed []shopper.Site
	hook := shopperHook(func(w http.ResponseWriter, _ *http.Request, s shopper.Site) {
		handed = append(handed, s)
		w.WriteHeader(http.StatusSeeOther)
	})
	h := sites.Handler{
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
			return site, host == site.Fields["hostname"], nil
		},
		AuthorizeSandbox: gate.serve,
		Shopper: func(w http.ResponseWriter, r *http.Request, row app.Row, sandbox bool) {
			rows = append(rows, row)
			hook(w, r, row, sandbox)
		},
	}
	post := func(path string, navigate bool, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "https://"+sandboxHost+path, strings.NewReader("note=hello"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "https://"+sandboxHost)
		if navigate {
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Header.Set("Sec-Fetch-Dest", "document")
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}
	for _, tc := range []struct {
		name     string
		path     string
		navigate bool
		cookies  []*http.Cookie
	}{
		{"no cookie", "/_memql/forms/a/b", false, nil},
		{"only the browser's cookie", "/_memql/forms/a/b", false, []*http.Cookie{browser}},
		{"a pass without the browser's cookie", "/_memql/forms/a/b", false, []*http.Cookie{pass}},
		{"a pass the gate does not accept", "/_memql/forms/a/b", false, []*http.Cookie{browser, {Name: sessionCookie, Value: sandboxSecret()}}},
		{"a navigation with no pass", "/_memql/forms/a/b", true, []*http.Cookie{browser}},
		{"a post to a read, with a pass", "/_memql/reads/a/b", false, []*http.Cookie{browser, pass}},
	} {
		rr := post(tc.path, tc.navigate, tc.cookies...)
		var failure struct {
			Error struct {
				ID string `json:"error_id"`
			} `json:"error"`
		}
		if rr.Code != http.StatusForbidden || json.Unmarshal(rr.Body.Bytes(), &failure) != nil || failure.Error.ID == "" {
			t.Fatalf("%s: %d %s, want the refusal any post gets", tc.name, rr.Code, cut(rr.Body.String()))
		}
		if len(rr.Result().Cookies()) != 0 || rr.Header().Get("Location") != "" || !strings.Contains(rr.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: a refused post set a cookie or a location, or may be kept: %s", tc.name, cut(fmt.Sprint(rr.Header())))
		}
		if len(rows) != 0 || admitted != 0 {
			t.Fatalf("%s: a post the gate refused was admitted %d times and reached the surface %d times", tc.name, admitted, len(rows))
		}
	}

	rr := post("/_memql/forms/a/b", true, browser, pass)
	if rr.Code != http.StatusSeeOther || admitted != 1 || len(rows) != 1 || len(handed) != 1 {
		t.Fatalf("a post with a pass: %d after %d admissions, %d surface calls, want it admitted once and handed on", rr.Code, admitted, len(rows))
	}
	if binding := rows[0].Fields["binding"]; !reflect.DeepEqual(binding, site.Fields["previewBinding"]) {
		t.Fatalf("the surface got the binding %v, want the preview binding %v", binding, site.Fields["previewBinding"])
	}
	want := shopper.Site{ID: site.ID, OwnerUserID: "v1:identity:user:owner", AccountID: "v1:accounts:account:self", StoreID: "preview", Enabled: true, Sandbox: true, Host: sandboxHost}
	if handed[0] != want {
		t.Fatalf("the surface serves %+v, want %+v", handed[0], want)
	}
}

// The site the surface serves is the row the sites node found: its owner, its
// account, the store of the binding in force on the request's host, its
// switch, on only when it is true, and the host it was found for.
func TestTheSurfaceServesTheSiteTheNodeFound(t *testing.T) {
	var handed []shopper.Site
	hook := shopperHook(func(_ http.ResponseWriter, _ *http.Request, s shopper.Site) { handed = append(handed, s) })
	for _, tc := range []struct {
		fields  map[string]any
		sandbox bool
		want    shopper.Site
	}{
		{map[string]any{"ownerUserId": "owner", "accountId": "self", "binding": map[string]any{"storeId": "live"}, "shopperForms": true}, false,
			shopper.Site{ID: "v1:deployables:site:s", OwnerUserID: "owner", AccountID: "self", StoreID: "live", Enabled: true}},
		{map[string]any{"ownerUserId": "owner", "accountId": "self", "binding": map[string]any{"storeId": "test"}, "shopperForms": true}, true,
			shopper.Site{ID: "v1:deployables:site:s", OwnerUserID: "owner", AccountID: "self", StoreID: "test", Enabled: true, Sandbox: true}},
		{map[string]any{"ownerUserId": "owner", "binding": map[string]any{"storeId": "live"}, "shopperForms": "true"}, false,
			shopper.Site{ID: "v1:deployables:site:s", OwnerUserID: "owner", StoreID: "live"}},
		{map[string]any{"binding": "live", "shopperForms": false}, false, shopper.Site{ID: "v1:deployables:site:s"}},
		{map[string]any{}, true, shopper.Site{ID: "v1:deployables:site:s", Sandbox: true}},
		{map[string]any{"hostname": "sample.example.test"}, false, shopper.Site{ID: "v1:deployables:site:s", Host: "sample.example.test"}},
	} {
		handed = nil
		hook(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://sample.example.test/_memql/reads/a/b", nil), app.Row{ID: "v1:deployables:site:s", Fields: tc.fields}, tc.sandbox)
		if len(handed) != 1 || handed[0] != tc.want {
			t.Fatalf("%v (sandbox %t): the surface serves %+v, want %+v", tc.fields, tc.sandbox, handed, tc.want)
		}
	}
}

func TestGateStillAdmitsAPass(t *testing.T) {
	row := sandboxRow()
	gate := sandboxGateFor("https://identity.example.test")
	gate.admit = func(context.Context, sandboxTarget, string, string, string) (time.Time, error) {
		return time.Now().Add(time.Minute), nil
	}
	browser := &http.Cookie{Name: browserCookie, Value: sandboxSecret()}
	pass := &http.Cookie{Name: sessionCookie, Value: sandboxSecret()}
	rr := httptest.NewRecorder()
	if !gate.serve(rr, browserNavigation(http.MethodGet, "/", browser, pass), row) || rr.Code != http.StatusOK || rr.Header().Get("Location") != "" {
		t.Fatalf("a navigation with a valid pass was not served: %d %s", rr.Code, cut(fmt.Sprint(rr.Header())))
	}
}
