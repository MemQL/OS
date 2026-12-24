package standin_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	identityhttp "github.com/MemQL/Engine/component/identity/http"

	"github.com/MemQL/OS/interface/standin"
)

const page = "http://page.localhost:8080"

// corsHeaders are the six headers an allowed origin gets on a sign-in route.
var corsHeaders = map[string]string{
	"Access-Control-Allow-Origin":      page,
	"Vary":                             "Origin",
	"Access-Control-Allow-Credentials": "true",
	"Access-Control-Allow-Methods":     "GET, POST, OPTIONS",
	"Access-Control-Allow-Headers":     "Content-Type, Authorization",
	"Access-Control-Max-Age":           "600",
}

// clock is a time a test moves on by hand.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) advance(d time.Duration) { c.now = c.now.Add(d) }

func newServer(limit int) (*standin.Server, *clock) {
	c := &clock{now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	return standin.New(standin.Options{
		AllowedOrigins: []string{page},
		RelyingParty:   "localhost",
		Limit:          limit,
		Now:            c.Now,
	}), c
}

// req is one call to the stand-in.
type req struct {
	method, path, body, origin, authorization string
	cookies                                   []*http.Cookie
}

func do(s *standin.Server, q req) *http.Response {
	if q.method == "" {
		q.method = http.MethodPost
	}
	r := httptest.NewRequest(q.method, q.path, strings.NewReader(q.body))
	if q.body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if q.origin != "" {
		r.Header.Set("Origin", q.origin)
	}
	if q.authorization != "" {
		r.Header.Set("Authorization", q.authorization)
	}
	for _, c := range q.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w.Result()
}

func decode(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatalf("answer is not JSON: %v", err)
	}
	return got
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// refusal checks a refusal's status and code, and that it carries a reference.
func refusal(t *testing.T, res *http.Response, status int, code string) {
	t.Helper()
	if res.StatusCode != status {
		t.Fatalf("status %d, want %d", res.StatusCode, status)
	}
	got := decode(t, res)
	if got["errorCode"] != code {
		t.Fatalf("errorCode %v, want %q", got["errorCode"], code)
	}
	if got["success"] != false {
		t.Fatalf("success %v, want false", got["success"])
	}
	if got["error"] != "Something went wrong. Contact an administrator with this reference." {
		t.Fatalf("error %v", got["error"])
	}
	if id, _ := got["errorId"].(string); id == "" {
		t.Fatal("errorId is empty")
	}
}

func status(t *testing.T, res *http.Response, want int) {
	t.Helper()
	if res.StatusCode != want {
		t.Fatalf("status %d, want %d", res.StatusCode, want)
	}
}

func loginBegin(t *testing.T, s *standin.Server) string {
	t.Helper()
	res := do(s, req{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`})
	status(t, res, http.StatusOK)
	id, _ := decode(t, res)["challengeId"].(string)
	if id == "" {
		t.Fatal("no challengeId")
	}
	return id
}

func loginFinish(s *standin.Server, challenge, credential string) *http.Response {
	return do(s, req{path: "/auth/webauthn/login/finish",
		body: `{"challengeId": "` + challenge + `", "credential": {"id": "` + credential + `", "type": "public-key"}}`})
}

// signIn signs in with c1 and returns the session's cookies.
func signIn(t *testing.T, s *standin.Server) *http.Response {
	t.Helper()
	res := loginFinish(s, loginBegin(t, s), "c1")
	status(t, res, http.StatusOK)
	return res
}

func cookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// setCookieLine is the raw Set-Cookie line for the name, or "".
func setCookieLine(res *http.Response, name string) string {
	for _, line := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(line, name+"=") {
			return line
		}
	}
	return ""
}

func cleared(t *testing.T, res *http.Response, names ...string) {
	t.Helper()
	for _, name := range names {
		c := cookie(res, name)
		if c == nil || c.MaxAge >= 0 || c.Value != "" {
			t.Fatalf("%s is not cleared: %q", name, setCookieLine(res, name))
		}
		if !strings.Contains(setCookieLine(res, name), "Max-Age=0") {
			t.Fatalf("%s is cleared without Max-Age=0: %q", name, setCookieLine(res, name))
		}
	}
}

func refresh(s *standin.Server, value string) *http.Response {
	q := req{path: "/auth/refresh"}
	if value != "" {
		q.cookies = []*http.Cookie{{Name: "memql_refresh", Value: value}}
	}
	return do(s, q)
}

func invalidGrant(t *testing.T, res *http.Response) {
	t.Helper()
	status(t, res, http.StatusUnauthorized)
	got := decode(t, res)
	if got["error"] != "invalid_grant" {
		t.Fatalf("error %v, want invalid_grant", got["error"])
	}
	if got["message"] != "Something went wrong. Contact an administrator with this reference." {
		t.Fatalf("message %v", got["message"])
	}
	if id, _ := got["errorId"].(string); id == "" {
		t.Fatal("errorId is empty")
	}
}

func registerBegin(s *standin.Server, code string) *http.Response {
	return do(s, req{path: "/auth/webauthn/register/begin", authorization: "Enrolment " + code, body: `{"label": "Laptop"}`})
}

func registerFinish(t *testing.T, s *standin.Server, code, credential string) *http.Response {
	t.Helper()
	res := registerBegin(s, code)
	status(t, res, http.StatusOK)
	challenge, _ := decode(t, res)["challengeId"].(string)
	return do(s, req{path: "/auth/webauthn/register/finish", authorization: "Enrolment " + code,
		body: `{"challengeId": "` + challenge + `", "label": "Laptop", "credential": {"id": "` + credential + `", "type": "public-key"}}`})
}

func TestAnswersAcrossAddressesAsTheSignInNodeDoes(t *testing.T) {
	s, _ := newServer(0)
	s.AddCredential("c1")
	code := s.IssueEnrolment("valid")
	routes := []req{
		{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`},
		{path: "/auth/webauthn/login/finish", body: `{"challengeId": "none", "credential": {"id": "c1"}}`},
		{path: "/auth/webauthn/register/begin", body: `{"label": "Laptop"}`, authorization: "Enrolment " + code},
		{path: "/auth/webauthn/register/finish", body: `{}`, authorization: "Enrolment garbage"},
		{path: "/auth/refresh"},
		{path: "/auth/logout"},
		{method: http.MethodOptions, path: "/auth/refresh"},
		{method: http.MethodOptions, path: "/auth/webauthn/login/begin"},
		{method: http.MethodOptions, path: "/auth/webauthn/register/finish"},
	}
	for _, q := range routes {
		q.origin = page
		res := do(s, q)
		for name, want := range corsHeaders {
			if got := res.Header.Values(name); len(got) != 1 || got[0] != want {
				t.Errorf("%s %s from the page: %s is %q, want %q", q.method, q.path, name, got, want)
			}
		}
		if res.Header.Get("Access-Control-Expose-Headers") != "" {
			t.Errorf("%s %s: carries Access-Control-Expose-Headers", q.method, q.path)
		}
		if q.method == http.MethodOptions && res.StatusCode != http.StatusNoContent {
			t.Errorf("OPTIONS %s: status %d, want 204", q.path, res.StatusCode)
		}
		q.origin = "https://other.example"
		res = do(s, q)
		for name := range corsHeaders {
			if res.Header.Get(name) != "" {
				t.Errorf("%s %s from another origin: carries %s", q.method, q.path, name)
			}
		}
	}

	for _, origin := range []string{page, "https://other.example"} {
		res := do(s, req{method: http.MethodGet, path: "/.well-known/webauthn", origin: origin})
		status(t, res, http.StatusOK)
		if got := res.Header.Get("Access-Control-Allow-Origin"); got != origin {
			t.Errorf("well-known from %s: Access-Control-Allow-Origin %q", origin, got)
		}
		if got := res.Header.Get("Vary"); got != "Origin" {
			t.Errorf("well-known from %s: Vary %q", origin, got)
		}
		if res.Header.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("well-known from %s: carries Access-Control-Allow-Credentials", origin)
		}
	}
	res := do(s, req{method: http.MethodGet, path: "/.well-known/webauthn"})
	status(t, res, http.StatusOK)
	for _, name := range []string{"Access-Control-Allow-Origin", "Vary", "Access-Control-Allow-Credentials"} {
		if res.Header.Get(name) != "" {
			t.Errorf("well-known with no Origin: carries %s", name)
		}
	}
	if got := res.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("well-known Content-Type %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=300" {
		t.Errorf("well-known Cache-Control %q", got)
	}
	if got := decode(t, res); !slices.Equal(keys(got), []string{"origins"}) ||
		len(got["origins"].([]any)) != 1 || got["origins"].([]any)[0] != page {
		t.Errorf("well-known body %v", got)
	}
}

// strict decodes the answer into v, refusing fields v does not have.
func strict(t *testing.T, res *http.Response, v any) {
	t.Helper()
	d := json.NewDecoder(res.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("%T: %v", v, err)
	}
}

func TestShapesMatchTheSignInNode(t *testing.T) {
	s, _ := newServer(0)
	s.AddCredential("c1")

	res := do(s, req{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`})
	status(t, res, http.StatusOK)
	var lb identityhttp.WebAuthnLoginBeginResponse
	strict(t, res, &lb)
	if !lb.Success || lb.ChallengeId == "" || lb.RelyingPartyId != "localhost" || lb.RequestOptions == nil {
		t.Fatalf("login begin %+v", lb)
	}
	res = loginFinish(s, lb.ChallengeId, "c1")
	status(t, res, http.StatusOK)
	var lf identityhttp.WebAuthnLoginFinishResponse
	strict(t, res, &lf)
	if !lf.Success || lf.RedirectTo != page+"/" {
		t.Fatalf("login finish %+v", lf)
	}

	code := s.IssueEnrolment("valid")
	res = registerBegin(s, code)
	status(t, res, http.StatusOK)
	var rb identityhttp.WebAuthnRegisterBeginResponse
	strict(t, res, &rb)
	if !rb.Success || rb.ChallengeId == "" || rb.RelyingPartyId != "localhost" || rb.CreationOptions == nil {
		t.Fatalf("register begin %+v", rb)
	}
	res = do(s, req{path: "/auth/webauthn/register/finish", authorization: "Enrolment " + code,
		body: `{"challengeId": "` + rb.ChallengeId + `", "label": "Laptop", "credential": {"id": "c2"}}`})
	status(t, res, http.StatusOK)
	var rf identityhttp.WebAuthnRegisterFinishResponse
	strict(t, res, &rf)
	if !rf.Success || rf.IdentityId == "" || rf.Label != "Laptop" || rf.CredentialId != "c2" ||
		!rf.BackupEligible || !rf.BackupState || !slices.Equal(rf.Transports, []string{"internal", "hybrid"}) {
		t.Fatalf("register finish %+v", rf)
	}

	res = refresh(s, cookie(signIn(t, s), "memql_refresh").Value)
	status(t, res, http.StatusOK)
	got := decode(t, res)
	if !slices.Equal(keys(got), []string{"access_token", "expires_in", "refresh_token", "token_type"}) {
		t.Fatalf("refresh keys %v", keys(got))
	}
	if got["token_type"] != "Bearer" || got["expires_in"] != float64(900) {
		t.Fatalf("refresh %v", got)
	}
}

func TestSignInStartsASessionThatCanBeContinued(t *testing.T) {
	s, c := newServer(0)
	s.AddCredential("c1")

	res := signIn(t, s)
	for _, name := range []string{"memql_admin", "memql_refresh"} {
		line := setCookieLine(res, name)
		if !strings.Contains(line, "HttpOnly") || !strings.Contains(line, "SameSite=Lax") || !strings.Contains(line, "Path=/") {
			t.Fatalf("%s: %q", name, line)
		}
		if strings.Contains(line, "Domain") || strings.Contains(line, "Max-Age") || strings.Contains(line, "Expires") || strings.Contains(line, "Secure") {
			t.Fatalf("%s carries more than it should: %q", name, line)
		}
	}
	line := setCookieLine(res, "memql_session")
	if !strings.HasPrefix(line, "memql_session=1;") || strings.Contains(line, "HttpOnly") ||
		!strings.Contains(line, "SameSite=Lax") || !strings.Contains(line, "Path=/") {
		t.Fatalf("memql_session: %q", line)
	}
	if s.Sessions() != 1 {
		t.Fatalf("sessions %d, want 1", s.Sessions())
	}
	first := cookie(res, "memql_refresh").Value

	res = refresh(s, first)
	status(t, res, http.StatusOK)
	second := cookie(res, "memql_refresh")
	if second == nil || second.Value == "" || second.Value == first {
		t.Fatalf("no new memql_refresh: %q", res.Header.Values("Set-Cookie"))
	}
	if setCookieLine(res, "memql_admin") != "" {
		t.Fatal("refresh sets memql_admin again")
	}
	if !strings.HasPrefix(setCookieLine(res, "memql_session"), "memql_session=1;") {
		t.Fatal("refresh does not set memql_session")
	}
	if decode(t, res)["refresh_token"] != second.Value {
		t.Fatal("the body's refresh_token is not the cookie's")
	}

	res = refresh(s, first)
	status(t, res, http.StatusOK)
	newest := cookie(res, "memql_refresh").Value

	c.advance(31 * time.Second)
	res = refresh(s, first)
	invalidGrant(t, res)
	cleared(t, res, "memql_refresh", "memql_session")
	if setCookieLine(res, "memql_admin") != "" {
		t.Fatal("a refused refresh clears memql_admin")
	}
	invalidGrant(t, refresh(s, newest))
	if s.Sessions() != 0 {
		t.Fatalf("sessions %d, want 0 once a replaced value was used", s.Sessions())
	}

	again := cookie(signIn(t, s), "memql_refresh")
	res = do(s, req{path: "/auth/logout", cookies: []*http.Cookie{again}})
	status(t, res, http.StatusNoContent)
	cleared(t, res, "memql_admin", "memql_refresh", "memql_session")
	invalidGrant(t, refresh(s, again.Value))

	res = do(s, req{path: "/auth/logout"})
	status(t, res, http.StatusNoContent)
	cleared(t, res, "memql_admin", "memql_refresh", "memql_session")

	res = refresh(s, "")
	invalidGrant(t, res)
	if got := res.Header.Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("refresh with no cookie sets cookies: %q", got)
	}
	invalidGrant(t, refresh(s, "never-given"))
}

func TestAnUnknownPasskeyIsRejected(t *testing.T) {
	s, _ := newServer(0)
	s.AddCredential("c1")
	refusal(t, loginFinish(s, loginBegin(t, s), "nope"), http.StatusUnauthorized, "assertion_rejected")
	refusal(t, loginFinish(s, "never-given", "c1"), http.StatusBadRequest, "challenge_not_found")
	challenge := loginBegin(t, s)
	status(t, loginFinish(s, challenge, "c1"), http.StatusOK)
	refusal(t, loginFinish(s, challenge, "c1"), http.StatusBadRequest, "challenge_not_found")
}

// A finish that names no ceremony or carries no credential is refused before
// the ceremony is looked at, as the sign-in node does; the ceremony is still
// there to finish.
func TestAFinishWithAMissingPartKeepsItsCeremony(t *testing.T) {
	s, _ := newServer(0)
	s.AddCredential("c1")
	challenge := loginBegin(t, s)
	for _, body := range []string{
		`{"challengeId": "` + challenge + `"}`,
		`{"credential": {"id": "c1", "type": "public-key"}}`,
		`{"challengeId": "", "credential": {"id": "c1", "type": "public-key"}}`,
		`{"challengeId": "  ", "credential": {"id": "c1", "type": "public-key"}}`,
	} {
		refusal(t, do(s, req{path: "/auth/webauthn/login/finish", body: body}), http.StatusBadRequest, "bad_request")
	}
	status(t, loginFinish(s, challenge, "c1"), http.StatusOK)

	code := s.IssueEnrolment("valid")
	res := registerBegin(s, code)
	status(t, res, http.StatusOK)
	ceremony, _ := decode(t, res)["challengeId"].(string)
	for _, body := range []string{
		`{"challengeId": "` + ceremony + `", "label": "Laptop"}`,
		`{"label": "Laptop", "credential": {"id": "k1", "type": "public-key"}}`,
	} {
		refusal(t, do(s, req{path: "/auth/webauthn/register/finish", authorization: "Enrolment " + code, body: body}),
			http.StatusBadRequest, "bad_request")
	}
	status(t, do(s, req{path: "/auth/webauthn/register/finish", authorization: "Enrolment " + code,
		body: `{"challengeId": "` + ceremony + `", "label": "Laptop", "credential": {"id": "k1", "type": "public-key"}}`}), http.StatusOK)
}

// A replaced refresh value is taken for 30 seconds; after that it is a
// replay, and the session ends.
func TestAReplacedRefreshValueEndsItsSessionAfterThirtySeconds(t *testing.T) {
	s, c := newServer(0)
	s.AddCredential("c1")
	first := cookie(signIn(t, s), "memql_refresh").Value
	res := refresh(s, first)
	status(t, res, http.StatusOK)
	current := cookie(res, "memql_refresh").Value

	c.advance(31 * time.Second)
	res = refresh(s, first)
	invalidGrant(t, res)
	cleared(t, res, "memql_refresh", "memql_session")
	if s.Sessions() != 0 {
		t.Fatalf("sessions %d, want 0 once a replaced value came back after 30 seconds", s.Sessions())
	}
	invalidGrant(t, refresh(s, current))
}

func TestBeginWithAnotherBody(t *testing.T) {
	s, _ := newServer(0)
	refusal(t, do(s, req{path: "/auth/webauthn/login/begin", body: `{}`}), http.StatusBadRequest, "client_required")
	refusal(t, do(s, req{path: "/auth/webauthn/login/begin", body: `nope`}), http.StatusBadRequest, "bad_request")
}

func TestTooManyTriesAnswerWithAWaitOnlyInAHeader(t *testing.T) {
	s, c := newServer(3)
	s.AddCredential("c1")
	challenge := loginBegin(t, s)
	status(t, loginFinish(s, challenge, "c1"), http.StatusOK)
	loginBegin(t, s)

	res := do(s, req{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`, origin: page})
	if got := res.Header.Get("Retry-After"); got != "1200" {
		t.Fatalf("Retry-After %q, want 1200", got)
	}
	if res.Header.Get("Access-Control-Allow-Origin") != page {
		t.Fatal("a 429 does not carry the cross-address headers")
	}
	status(t, res, http.StatusTooManyRequests)
	var body bytes.Buffer
	body.ReadFrom(res.Body)
	var got map[string]any
	if err := json.Unmarshal(body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keys(got), []string{"error", "errorCode", "errorId", "success"}) {
		t.Fatalf("429 keys %v", keys(got))
	}
	if got["errorCode"] != "rate_limited" {
		t.Fatalf("errorCode %v", got["errorCode"])
	}
	if strings.Contains(body.String(), "1200") {
		t.Fatal("the body carries the wait")
	}

	// The register routes keep a budget of their own.
	status(t, registerBegin(s, s.IssueEnrolment("valid")), http.StatusOK)

	c.advance(1200 * time.Second)
	loginBegin(t, s)
	res = do(s, req{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`})
	refusal(t, res, http.StatusTooManyRequests, "rate_limited")
}

func TestTriesAreCountedByAddress(t *testing.T) {
	s, _ := newServer(1)
	loginBegin(t, s)
	r := httptest.NewRequest(http.MethodPost, "/auth/webauthn/login/begin", strings.NewReader(`{"firstParty": true}`))
	r.RemoteAddr = "192.0.2.1:5555" // the same address from another port
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("another port of the same address: status %d, want 429", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/auth/webauthn/login/begin", strings.NewReader(`{"firstParty": true}`))
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 192.0.2.1")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("another forwarded address: status %d, want 200", w.Code)
	}
}

func TestEnrolmentCodes(t *testing.T) {
	s, _ := newServer(0)
	code := s.IssueEnrolment("valid")
	status(t, registerFinish(t, s, code, "k1"), http.StatusOK)
	refusal(t, registerBegin(s, code), http.StatusConflict, "enrolment_already_used")

	refusal(t, registerBegin(s, s.IssueEnrolment("expired")), http.StatusGone, "enrolment_expired")
	refusal(t, registerBegin(s, s.IssueEnrolment("used")), http.StatusConflict, "enrolment_already_used")
	refusal(t, registerBegin(s, s.IssueEnrolment("revoked")), http.StatusForbidden, "enrolment_revoked")
	refusal(t, registerBegin(s, "garbage"), http.StatusUnauthorized, "enrolment_invalid")
	refusal(t, registerBegin(s, s.IssueEnrolment("inactive")), http.StatusForbidden, "account_not_active")
	unchecked := registerBegin(s, s.IssueEnrolment("unchecked"))
	refusal(t, unchecked, http.StatusServiceUnavailable, "account_check_unavailable")
	if got := unchecked.Header.Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After %q of an account that could not be checked, want 1", got)
	}
	refusal(t, registerFinish(t, s, s.IssueEnrolment("valid"), "k1"), http.StatusConflict, "duplicate_credential")

	refusal(t, do(s, req{path: "/auth/webauthn/register/begin", authorization: "Enrolment ", body: `{"label": "Laptop"}`}),
		http.StatusUnauthorized, "unauthenticated")
	refusal(t, do(s, req{path: "/auth/webauthn/register/begin", body: `{"label": "Laptop"}`}),
		http.StatusUnauthorized, "unauthenticated")
}

func TestPasskeyOptionsAskForWhatTheSignInNodeAsks(t *testing.T) {
	s, _ := newServer(0)
	res := do(s, req{path: "/auth/webauthn/login/begin", body: `{"firstParty": true}`})
	status(t, res, http.StatusOK)
	var login struct {
		ExpiresAt      string `json:"expiresAt"`
		RequestOptions struct {
			PublicKey map[string]any `json:"publicKey"`
		} `json:"requestOptions"`
	}
	json.NewDecoder(res.Body).Decode(&login)
	pk := login.RequestOptions.PublicKey
	if pk["userVerification"] != "required" || pk["rpId"] != "localhost" || pk["timeout"] != float64(300000) {
		t.Fatalf("login options %v", pk)
	}
	if challenge, _ := pk["challenge"].(string); challenge == "" || strings.ContainsAny(challenge, "+/=") {
		t.Fatalf("login challenge %q is not unpadded base64url", challenge)
	}
	if at, err := time.Parse(time.RFC3339, login.ExpiresAt); err != nil ||
		!at.Equal(time.Date(2026, 12, 14, 12, 5, 0, 0, time.UTC)) {
		t.Fatalf("expiresAt %q, want five minutes on", login.ExpiresAt)
	}

	creation := func() map[string]any {
		res := registerBegin(s, s.IssueEnrolment("valid"))
		status(t, res, http.StatusOK)
		var got struct {
			CreationOptions struct {
				PublicKey map[string]any `json:"publicKey"`
			} `json:"creationOptions"`
		}
		json.NewDecoder(res.Body).Decode(&got)
		return got.CreationOptions.PublicKey
	}
	pk = creation()
	selection, _ := pk["authenticatorSelection"].(map[string]any)
	if selection["residentKey"] != "required" || selection["userVerification"] != "required" || selection["requireResidentKey"] != true {
		t.Fatalf("authenticatorSelection %v", selection)
	}
	if _, ok := pk["attestation"]; ok {
		t.Fatal("creation options carry attestation")
	}
	if _, ok := pk["excludeCredentials"]; ok {
		t.Fatal("creation options exclude credentials when none is kept")
	}
	if pk["timeout"] != float64(300000) {
		t.Fatalf("timeout %v", pk["timeout"])
	}
	var algs []string
	for _, p := range pk["pubKeyCredParams"].([]any) {
		p := p.(map[string]any)
		if p["type"] != "public-key" {
			t.Fatalf("pubKeyCredParam %v", p)
		}
		algs = append(algs, strconv.FormatFloat(p["alg"].(float64), 'f', -1, 64))
	}
	if want := []string{"-7", "-35", "-36", "-257", "-258", "-259", "-37", "-38", "-39", "-8"}; !slices.Equal(algs, want) {
		t.Fatalf("algs %v, want %v", algs, want)
	}
	rp, _ := pk["rp"].(map[string]any)
	if rp["name"] != "Stand-in" || rp["id"] != "localhost" {
		t.Fatalf("rp %v", rp)
	}
	user, _ := pk["user"].(map[string]any)
	if user["name"] != "preview@example.test" || user["displayName"] != "Preview" || user["id"] == "" {
		t.Fatalf("user %v", user)
	}

	s.AddCredential("c1")
	pk = creation()
	exclude, _ := pk["excludeCredentials"].([]any)
	want := []any{map[string]any{"type": "public-key", "id": "YzE", "transports": []any{"internal"}}}
	a, _ := json.Marshal(exclude)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		t.Fatalf("excludeCredentials %s, want %s", a, b)
	}
}
