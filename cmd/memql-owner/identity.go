package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/sdk/go/client"

	pages "github.com/MemQL/OS/interface/identity"
)

// Identity talks to the instance's identity service.
type Identity struct {
	Origin string // requests go to Origin+path
	HTTP   *http.Client
}

// The operator's sign-in client, which the instance registers, and where on
// this computer its answers come.
const (
	operatorClient   = "memql-operator"
	operatorHost     = "127.0.0.1:7421"
	operatorRedirect = "http://" + operatorHost + "/callback"
)

const loginFinish = "/auth/webauthn/login/finish"

var errorCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// refusal is an answer of the service that is not the one asked for. It holds
// the HTTP status and the service's error code, with the words of the pages
// when the code is about the person's account. It never holds what was sent or
// the rest of the answer.
type refusal struct {
	path   string
	status int
	code   string // "" without one
}

func (r *refusal) Error() string {
	said := fmt.Sprintf("%s: HTTP %d", r.path, r.status)
	if r.code != "" {
		said += " (" + r.code + ")"
	}
	if words := pages.Refusal(r.code); words != "" {
		said += ". " + words
	}
	return said
}

// alone is id.HTTP that sends a request to the service and to no other address:
// an answer that points somewhere else is an answer like any other.
func (id Identity) alone() *http.Client {
	c := *id.HTTP
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// do sends one request. The error of one that did not arrive says why and
// repeats no address, which can hold more than a host.
func (id Identity) do(req *http.Request) (*http.Response, error) {
	resp, err := id.alone().Do(req)
	if failed := (*url.Error)(nil); errors.As(err, &failed) {
		err = failed.Err
	}
	return resp, err
}

// post sends one request and decodes a 200 answer into out. Without an out the
// answer it wants is an empty one, a 204. Any other answer is a *refusal.
func (id Identity) post(ctx context.Context, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, id.Origin+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := id.do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if out == nil && resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if out == nil || resp.StatusCode != http.StatusOK {
		// Two shapes: {"error": code, ...} and {"error": message, "errorCode": code, ...}.
		var e struct {
			Error     string `json:"error"`
			ErrorCode string `json:"errorCode"`
		}
		_ = json.Unmarshal(answer, &e)
		code := e.ErrorCode
		if code == "" {
			code = e.Error
		}
		if !errorCode.MatchString(code) {
			code = ""
		}
		return &refusal{path: path, status: resp.StatusCode, code: code}
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%s: the answer was not the expected JSON", path)
	}
	return nil
}

func (id Identity) postJSON(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return id.post(ctx, path, "application/json", body, out)
}

func randomText(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return b64url.EncodeToString(b)
}

// pkce makes the secret of one sign-in. The challenge may be seen: it begins
// the sign-in. The verifier ends it, and goes to the service alone.
func pkce() (verifier, challenge string) {
	verifier = randomText(32)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, b64url.EncodeToString(sum[:])
}

// session is one sign-in of this tool. Its tokens stay in this program's
// memory, but for the access token, which os-deploy gets in its environment.
type session struct {
	access, refresh string
	// stays is set by work that is worth nothing without the session.
	stays bool
}

// SignIn signs in as the operator client with p (authorization code with
// PKCE). save runs after the assertion raised the counter and before the
// service records it.
func (id Identity) SignIn(ctx context.Context, p *Passkey, save func(*Passkey) error) (*session, error) {
	state := randomText(16)
	verifier, codeChallenge := pkce()
	var begin struct {
		ChallengeId    string `json:"challengeId"`
		RequestOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		} `json:"requestOptions"`
	}
	err := id.postJSON(ctx, "/auth/webauthn/login/begin", map[string]string{
		"clientId": operatorClient, "redirectUri": operatorRedirect, "state": state,
		"codeChallenge": codeChallenge, "codeChallengeMethod": "S256",
	}, &begin)
	if err != nil {
		return nil, err
	}
	if begin.ChallengeId == "" || begin.RequestOptions.PublicKey.Challenge == "" {
		return nil, errors.New("/auth/webauthn/login/begin: the answer is missing its challenge")
	}
	assertion, err := p.Assert(begin.RequestOptions.PublicKey.Challenge)
	if err != nil {
		return nil, err
	}
	if err := save(p); err != nil {
		return nil, err
	}
	var finish struct {
		Success    bool   `json:"success"`
		RedirectTo string `json:"redirectTo"`
	}
	if err := id.postJSON(ctx, loginFinish, map[string]any{"challengeId": begin.ChallengeId, "credential": assertion}, &finish); err != nil {
		return nil, err
	}
	target, err := url.Parse(finish.RedirectTo)
	if err != nil || !finish.Success || !strings.HasPrefix(finish.RedirectTo, operatorRedirect+"?") {
		return nil, errors.New(loginFinish + ": the answer did not return to the operator client")
	}
	if target.Query().Get("state") != state {
		return nil, errors.New(loginFinish + ": the answer carried another sign-in's state")
	}
	code := target.Query().Get("code")
	if code == "" {
		return nil, errors.New(loginFinish + ": the answer carried no code")
	}
	return id.redeem(ctx, code, verifier)
}

// redeem exchanges a sign-in's code for its session. The exchange is not cut
// short when ctx ends meanwhile: with the code the service opens the session
// in any case, and only who has its answer can end it.
func (id Identity) redeem(ctx context.Context, code, verifier string) (*session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {operatorClient}, "redirect_uri": {operatorRedirect}, "code_verifier": {verifier}}
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	err := id.post(context.WithoutCancel(ctx), "/oauth/token", "application/x-www-form-urlencoded", []byte(form.Encode()), &token)
	if err == nil && (token.AccessToken == "" || token.RefreshToken == "") {
		err = errors.New("/oauth/token: the answer is missing a token")
	}
	if err != nil {
		if !opensNoSession(err) {
			err = fmt.Errorf("%w; the sign-in may have opened a session that nobody can use, and memql-owner signout ends it, with all your others", err)
		}
		return nil, err
	}
	return &session{access: token.AccessToken, refresh: token.RefreshToken}, nil
}

// opensNoSession reports whether the exchange of a code that failed with err
// surely opened no session: the service refused the code, or nobody was
// reached. The service opens the session before it answers, so after anything
// else one may stand whose tokens nobody has.
func opensNoSession(err error) bool {
	if answer := (*refusal)(nil); errors.As(err, &answer) {
		return answer.status >= http.StatusMultipleChoices && answer.status < http.StatusInternalServerError
	}
	unsent := (*net.OpError)(nil)
	return errors.As(err, &unsent) && unsent.Op == "dial"
}

// end ends this one session, and no other of the owner's. It does so also when
// ctx has ended.
func (id Identity) end(ctx context.Context, s *session) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return id.postJSON(ctx, "/auth/logout", map[string]string{"refresh_token": s.refresh}, nil)
}

// claims is what the tool reads in an access token.
type claims struct {
	Role  string `json:"role"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// claimsIn reads an access token, or nothing in what is none. The service sent
// the token itself, so there is nothing to learn from its signature here.
func claimsIn(access string) (c claims) {
	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		return claims{}
	}
	payload, err := b64url.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return claims{}
	}
	return c
}

// roleIn is the role in an access token, as the engine reads it, or "".
func roleIn(access string) string {
	return strings.ToLower(strings.TrimSpace(claimsIn(access).Role))
}

// personIn is whose an access token is: their name and email address, or the
// address alone without a name, or "".
func personIn(access string) string {
	c := claimsIn(access)
	name, email := oneLine(c.Name), oneLine(c.Email)
	if name == "" || email == "" {
		return name + email
	}
	return name + " (" + email + ")"
}

// oneLine is what somebody wrote about themselves, as the tool shows it: one line
// of plain text, which moves nothing on a terminal, of 50 characters at most.
func oneLine(text string) string {
	text = identity.ShownName(text)
	if runes := []rune(text); len(runes) > 50 {
		text = string(runes[:49]) + "…"
	}
	return text
}

// activeOnly refuses the session of somebody the service says nothing of. A
// token without a role says nothing of who that is. The service leaves the role
// out for somebody who is no longer active, and also when it could not read the
// account just then, which is no verdict on anybody.
func (id Identity) activeOnly(ctx context.Context, s *session) error {
	if roleIn(s.access) != "" {
		return nil
	}
	if now, err := client.ReadStanding(ctx, id.alone(), id.Origin, s.access); err == nil && now.SignedOut {
		return errors.New(pages.Refusal("account_not_active"))
	}
	return errors.New(pages.Refusal("account_check_unavailable"))
}

// ownerOnly refuses the session of anybody but an owner too: the service signs
// in whoever touches a passkey on its page.
func (id Identity) ownerOnly(ctx context.Context, s *session) error {
	if err := id.activeOnly(ctx, s); err != nil {
		return err
	}
	if roleIn(s.access) != string(auth.RoleOwner) {
		return errors.New("the account that signed in is not an owner of this instance, so nothing was done")
	}
	return nil
}

// signer signs a person in for one command.
type signer struct {
	id      Identity
	keyPath string  // where a passkey may be saved
	touch   bool    // ask the browser even so
	browser browser // the one of this computer
	notes   io.Writer
}

// signedIn runs work with a new session of an owner.
func (s signer) signedIn(ctx context.Context, work func(*session) error) error {
	return s.session(ctx, s.id.ownerOnly, work)
}

// session runs work with a new session that admit lets through, and ends the
// session after it: also when work fails, and when the person stops the tool.
func (s signer) session(ctx context.Context, admit func(context.Context, *session) error, work func(*session) error) error {
	mine, err := s.signIn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if mine.stays {
			return
		}
		if failed := s.id.end(ctx, mine); failed != nil {
			fmt.Fprintf(s.notes, "This tool's session could not be ended (%v). It ends by itself. memql-owner signout ends it now, with all your others.\n", failed)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err // stopped while the session was opened
	}
	if err := admit(ctx, mine); err != nil {
		return err
	}
	return work(mine)
}

// signIn signs in with the passkey saved for this instance. Without one, or
// with -touch, the browser is asked for one that it holds. A saved passkey that
// does not work is an error: whether to use another is for the person to say.
func (s signer) signIn(ctx context.Context) (*session, error) {
	if s.touch {
		return s.browser.signIn(ctx, s.id, s.notes)
	}
	const instead = "; with -touch you sign in with a passkey your browser holds"
	p, err := LoadPasskey(s.keyPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s.browser.signIn(ctx, s.id, s.notes)
	case err != nil:
		return nil, fmt.Errorf("%w%s", err, instead)
	case !strings.EqualFold(p.Origin, s.id.Origin):
		return nil, fmt.Errorf("the passkey at %s is for %s, not %s%s", s.keyPath, p.Origin, s.id.Origin, instead)
	}
	mine, err := s.id.SignIn(ctx, p, func(p *Passkey) error { return p.Save(s.keyPath) })
	if refusesPasskey(err) {
		err = fmt.Errorf("the instance refused the passkey saved at %s: %w%s", s.keyPath, err, instead)
	}
	return mine, err
}

// refusesPasskey reports whether the service refused the passkey itself.
// Another passkey changes nothing about any other refusal.
func refusesPasskey(err error) bool {
	var r *refusal
	return errors.As(err, &r) && r.path == loginFinish &&
		(r.status == http.StatusUnauthorized || r.code == "sign_count_regression")
}

// check signs in and does nothing else.
func check(ctx context.Context, who signer, out io.Writer) error {
	return who.signedIn(ctx, func(*session) error {
		fmt.Fprintln(out, "Signed in as the owner.")
		return nil
	})
}
