// Package standin answers in the sign-in node's shapes, so a page on another
// address can run sign-in and adding a passkey without an instance. It checks
// no signature and proves nothing about passkeys: a known credential id is
// enough to sign in.
package standin

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configure a stand-in.
type Options struct {
	AllowedOrigins []string         // the addresses a page may call from
	RelyingParty   string           // "localhost"
	Limit          int              // passkey calls per hour per address before it answers 429; 0 means no limit
	Now            func() time.Time // defaults to time.Now
}

// The sign-in node's sentence for every refusal; the reference says which.
const sentence = "Something went wrong. Contact an administrator with this reference."

const (
	ceremony   = 5 * time.Minute  // how long a begun passkey ceremony lasts
	grace      = 30 * time.Second // how long a replaced refresh value is still taken
	accessLife = 900              // seconds
)

// The cookies of a session.
const (
	adminCookie   = "memql_admin"
	refreshCookie = "memql_refresh"
	sessionCookie = "memql_session"
)

// algs are the signature algorithms the sign-in node accepts, in its order.
var algs = []int{-7, -35, -36, -257, -258, -259, -37, -38, -39, -8}

// session is one signed-in browser: its current refresh value, and the value
// it replaced last with the time of that replacement.
type session struct {
	admin         string
	current, last string
	replacedAt    time.Time
	ended         bool
}

// challenge is a begun ceremony: sign-in, or adding a passkey with a code.
type challenge struct {
	register bool
	code     string
	expires  time.Time
}

// budget is one address's passkey calls left, and when it last got one back.
type budget struct {
	left int
	at   time.Time
}

// Server is a stand-in for the sign-in node, with its sessions, credentials
// and codes in memory.
type Server struct {
	o   Options
	mux *http.ServeMux

	mu          sync.Mutex
	challenges  map[string]challenge
	credentials []string
	codes       map[string]string   // code to its state, as IssueEnrolment names them
	sessions    map[string]*session // every refresh value ever given, to its session
	admins      map[string]*session // every memql_admin value given, one per session
	budgets     map[string]*budget  // a group of routes and an address, to its calls left
}

// New returns a stand-in with no session, no credential and no code.
func New(o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Server{
		o:          o,
		mux:        http.NewServeMux(),
		challenges: map[string]challenge{},
		codes:      map[string]string{},
		sessions:   map[string]*session{},
		admins:     map[string]*session{},
		budgets:    map[string]*budget{},
	}
	s.route("/auth/webauthn/login/begin", s.limited("login", s.loginBegin))
	s.route("/auth/webauthn/login/finish", s.limited("login", s.loginFinish))
	s.route("/auth/webauthn/register/begin", s.limited("register", s.registerBegin))
	s.route("/auth/webauthn/register/finish", s.limited("register", s.registerFinish))
	s.route("/auth/refresh", s.refresh)
	s.route("/auth/logout", s.logout)
	s.mux.HandleFunc("GET /.well-known/webauthn", s.wellKnown)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// IssueEnrolment returns a new code in the state, which is "valid",
// "expired", "used" or "revoked", or for a good code "inactive" when the
// account it is for is not active and "unchecked" when nobody could tell.
func (s *Server) IssueEnrolment(state string) string {
	switch state {
	case "valid", "expired", "used", "revoked", "inactive", "unchecked":
	default:
		panic("standin: no enrolment state " + strconv.Quote(state))
	}
	code := random()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes[code] = state
	return code
}

// AddCredential keeps a passkey id, as if it had been added before.
func (s *Server) AddCredential(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credentials = append(s.credentials, id)
}

// Sessions is the number of sessions that have not ended.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, x := range s.admins {
		if !x.ended {
			n++
		}
	}
	return n
}

// route answers POST and its preflight at the path, with the cross-address
// headers for an allowed origin.
func (s *Server) route(path string, h http.HandlerFunc) {
	s.mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		s.cors(w, r)
		h(w, r)
	})
	s.mux.HandleFunc("OPTIONS "+path, func(w http.ResponseWriter, r *http.Request) {
		s.cors(w, r)
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *Server) cors(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" || !slices.Contains(s.o.AllowedOrigins, origin) {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Vary", "Origin")
	h.Set("Access-Control-Allow-Credentials", "true")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	h.Set("Access-Control-Max-Age", "600")
}

// limited spends one of the address's calls in the group's budget before h,
// and answers 429 when none is left.
func (s *Server) limited(group string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.o.Limit > 0 && !s.spend(group+" "+address(r)) {
			wait := (3600 + s.o.Limit - 1) / s.o.Limit
			w.Header().Set("Retry-After", strconv.Itoa(wait))
			refuse(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		h(w, r)
	}
}

// spend takes one call from the key's budget, which gets one back every
// 3600/Limit seconds up to Limit.
func (s *Server) spend(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	every := time.Hour / time.Duration(s.o.Limit)
	b := s.budgets[key]
	if b == nil {
		b = &budget{left: s.o.Limit, at: now}
		s.budgets[key] = b
	}
	if back := int(now.Sub(b.at) / every); back > 0 {
		b.left += back
		b.at = b.at.Add(time.Duration(back) * every)
	}
	if b.left >= s.o.Limit {
		b.left, b.at = s.o.Limit, now
	}
	if b.left == 0 {
		return false
	}
	b.left--
	return true
}

// address is the first X-Forwarded-For entry, else the remote address
// without its port.
func address(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		first, _, _ := strings.Cut(f, ",")
		return strings.TrimSpace(first)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) loginBegin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FirstParty *bool `json:"firstParty"`
	}
	if !read(w, r, &body) {
		return
	}
	if body.FirstParty == nil || !*body.FirstParty {
		refuse(w, http.StatusBadRequest, "client_required")
		return
	}
	id, expires := s.begin(challenge{})
	answer(w, http.StatusOK, map[string]any{
		"success":        true,
		"challengeId":    id,
		"expiresAt":      expires.UTC().Format(time.RFC3339),
		"relyingPartyId": s.o.RelyingParty,
		"requestOptions": map[string]any{"publicKey": map[string]any{
			"challenge":        random(),
			"timeout":          ceremony.Milliseconds(),
			"rpId":             s.o.RelyingParty,
			"userVerification": "required",
		}},
	})
}

func (s *Server) loginFinish(w http.ResponseWriter, r *http.Request) {
	var body finishBody
	if !read(w, r, &body) || !body.complete(w) {
		return
	}
	if !s.finish(body.ChallengeID, challenge{}) {
		refuse(w, http.StatusBadRequest, "challenge_not_found")
		return
	}
	if !s.known(body.credentialID()) {
		refuse(w, http.StatusUnauthorized, "assertion_rejected")
		return
	}
	x := &session{admin: random(), current: random()}
	s.mu.Lock()
	s.admins[x.admin] = x
	s.sessions[x.current] = x
	s.mu.Unlock()
	setCookie(w, r, adminCookie, x.admin, true)
	setCookie(w, r, refreshCookie, x.current, true)
	setCookie(w, r, sessionCookie, "1", false)
	to := "/"
	if len(s.o.AllowedOrigins) > 0 {
		to = s.o.AllowedOrigins[0] + "/"
	}
	answer(w, http.StatusOK, map[string]any{"success": true, "redirectTo": to})
}

func (s *Server) registerBegin(w http.ResponseWriter, r *http.Request) {
	code, ok := s.enrolment(w, r)
	if !ok {
		return
	}
	var body struct {
		Label string `json:"label"`
	}
	if !read(w, r, &body) {
		return
	}
	id, expires := s.begin(challenge{register: true, code: code})
	options := map[string]any{
		"rp":               map[string]any{"name": "Stand-in", "id": s.o.RelyingParty},
		"user":             map[string]any{"name": "preview@example.test", "displayName": "Preview", "id": random()},
		"challenge":        random(),
		"pubKeyCredParams": params(),
		"timeout":          ceremony.Milliseconds(),
		"authenticatorSelection": map[string]any{
			"requireResidentKey": true, "residentKey": "required", "userVerification": "required",
		},
	}
	if exclude := s.exclude(); len(exclude) > 0 {
		options["excludeCredentials"] = exclude
	}
	answer(w, http.StatusOK, map[string]any{
		"success":         true,
		"challengeId":     id,
		"expiresAt":       expires.UTC().Format(time.RFC3339),
		"relyingPartyId":  s.o.RelyingParty,
		"creationOptions": map[string]any{"publicKey": options},
	})
}

func (s *Server) registerFinish(w http.ResponseWriter, r *http.Request) {
	code, ok := s.enrolment(w, r)
	if !ok {
		return
	}
	var body finishBody
	if !read(w, r, &body) || !body.complete(w) {
		return
	}
	if !s.finish(body.ChallengeID, challenge{register: true, code: code}) {
		refuse(w, http.StatusBadRequest, "challenge_not_found")
		return
	}
	id := body.credentialID()
	if id == "" {
		refuse(w, http.StatusBadRequest, "bad_request")
		return
	}
	s.mu.Lock()
	duplicate := slices.Contains(s.credentials, id)
	if !duplicate {
		s.credentials = append(s.credentials, id)
		s.codes[code] = "used"
	}
	s.mu.Unlock()
	if duplicate {
		refuse(w, http.StatusConflict, "duplicate_credential")
		return
	}
	answer(w, http.StatusOK, map[string]any{
		"success":        true,
		"identityId":     random(),
		"label":          body.Label,
		"credentialId":   id,
		"backupEligible": true,
		"backupState":    true,
		"transports":     []string{"internal", "hybrid"},
	})
}

// finishBody is what both finish routes take: the ceremony and the
// credential the browser made, kept as it came.
type finishBody struct {
	ChallengeID string          `json:"challengeId"`
	Label       string          `json:"label"`
	Credential  json.RawMessage `json:"credential"`
}

// complete answers 400 bad_request when the ceremony or the credential is
// missing, before any ceremony is spent, as the sign-in node does.
func (b finishBody) complete(w http.ResponseWriter) bool {
	if strings.TrimSpace(b.ChallengeID) == "" || len(b.Credential) == 0 {
		refuse(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

// credentialID is the credential's id, or "" when it has none.
func (b finishBody) credentialID() string {
	var c struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b.Credential, &c) != nil {
		return ""
	}
	return c.ID
}

// enrolment reads the code of an Authorization: Enrolment header and answers
// the refusal its state calls for.
func (s *Server) enrolment(w http.ResponseWriter, r *http.Request) (string, bool) {
	code, found := strings.CutPrefix(r.Header.Get("Authorization"), "Enrolment ")
	code = strings.TrimSpace(code)
	if !found || code == "" {
		refuse(w, http.StatusUnauthorized, "unauthenticated")
		return "", false
	}
	s.mu.Lock()
	state := s.codes[code]
	s.mu.Unlock()
	switch state {
	case "valid":
		return code, true
	case "expired":
		refuse(w, http.StatusGone, "enrolment_expired")
	case "used":
		refuse(w, http.StatusConflict, "enrolment_already_used")
	case "revoked":
		refuse(w, http.StatusForbidden, "enrolment_revoked")
	case "inactive":
		refuse(w, http.StatusForbidden, "account_not_active")
	case "unchecked":
		w.Header().Set("Retry-After", "1")
		refuse(w, http.StatusServiceUnavailable, "account_check_unavailable")
	default:
		refuse(w, http.StatusUnauthorized, "enrolment_invalid")
	}
	return "", false
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(refreshCookie)
	if err != nil {
		refuseGrant(w)
		return
	}
	s.mu.Lock()
	now := s.o.Now()
	x := s.sessions[c.Value]
	next := ""
	switch {
	case x == nil || x.ended:
	case c.Value == x.current, c.Value == x.last && now.Sub(x.replacedAt) <= grace:
		next = random()
		x.last, x.replacedAt, x.current = x.current, now, next
		s.sessions[next] = x
	default:
		x.ended = true
	}
	s.mu.Unlock()
	if next == "" {
		clearCookie(w, r, refreshCookie, true)
		clearCookie(w, r, sessionCookie, false)
		refuseGrant(w)
		return
	}
	setCookie(w, r, refreshCookie, next, true)
	setCookie(w, r, sessionCookie, "1", false)
	answer(w, http.StatusOK, map[string]any{
		"access_token":  random(),
		"token_type":    "Bearer",
		"expires_in":    accessLife,
		"refresh_token": next,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if c, err := r.Cookie(refreshCookie); err == nil && s.sessions[c.Value] != nil {
		s.sessions[c.Value].ended = true
	}
	if c, err := r.Cookie(adminCookie); err == nil && s.admins[c.Value] != nil {
		s.admins[c.Value].ended = true
	}
	s.mu.Unlock()
	clearCookie(w, r, adminCookie, true)
	clearCookie(w, r, refreshCookie, true)
	clearCookie(w, r, sessionCookie, false)
	w.WriteHeader(http.StatusNoContent)
}

// wellKnown lists the origins that may use this relying party's passkeys. It
// is not answered by the sign-in routes' rules: any origin gets itself back,
// never with credentials.
func (s *Server) wellKnown(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	if origin := r.Header.Get("Origin"); origin != "" {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Vary", "Origin")
	}
	h.Set("Cache-Control", "public, max-age=300")
	origins := s.o.AllowedOrigins
	if origins == nil {
		origins = []string{}
	}
	answer(w, http.StatusOK, map[string]any{"origins": origins})
}

// begin keeps a new ceremony and returns its id and when it ends.
func (s *Server) begin(c challenge) (string, time.Time) {
	id := random()
	s.mu.Lock()
	defer s.mu.Unlock()
	c.expires = s.o.Now().Add(ceremony)
	s.challenges[id] = c
	return id, c.expires
}

// finish spends the ceremony with the id when it is of the kind wanted and
// has not ended.
func (s *Server) finish(id string, want challenge) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.challenges[id]
	if !ok || c.register != want.register || c.code != want.code {
		return false
	}
	delete(s.challenges, id)
	return s.o.Now().Before(c.expires)
}

// known is whether the stand-in keeps the passkey id.
func (s *Server) known(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.credentials, id)
}

// exclude lists every kept passkey, each id written as the unpadded
// base64url of its bytes, as a browser requires.
func (s *Server) exclude() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, c := range s.credentials {
		out = append(out, map[string]any{
			"type":       "public-key",
			"id":         base64.RawURLEncoding.EncodeToString([]byte(c)),
			"transports": []string{"internal"},
		})
	}
	return out
}

func params() []map[string]any {
	out := make([]map[string]any, len(algs))
	for i, a := range algs {
		out[i] = map[string]any{"type": "public-key", "alg": a}
	}
	return out
}

// read decodes the body into v, and answers 400 bad_request when it cannot.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		refuse(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// refuse answers a passkey route's refusal.
func refuse(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]any{"success": false, "error": sentence, "errorCode": code, "errorId": reference()})
}

// refuseGrant answers a refresh's refusal.
func refuseGrant(w http.ResponseWriter) {
	answer(w, http.StatusUnauthorized, map[string]any{"error": "invalid_grant", "message": sentence, "errorId": reference()})
}

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil})
}

func clearCookie(w http.ResponseWriter, r *http.Request, name string, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil})
}

// random is 32 random bytes as unpadded base64url.
func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// reference is a failure's reference, as the sign-in node gives one to quote.
func reference() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
