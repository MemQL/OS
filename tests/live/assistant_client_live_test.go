//go:build live

package live

// assistant_client_live_test.go -- an outside assistant's program and the
// person who connects it, for the live tests of the door for assistants.
//
// The program's half is the client library's own: from what the door answers
// it finds the sign-in node and goes through the approval, as any client does.
// The person's half, the sign-in node's pages and their passkey, is done here
// as the scripts of those pages do it.
//
// A test names its nodes in the settings `make test-live` makes for the nodes
// it starts: MEMQL_ASSISTANT_DOOR_URL, which both nodes read as well, and the
// HTTP addresses of the sign-in node in LIVE_SIGNIN_HTTP and of the API node
// in LIVE_API_HTTP. A test with nodes of its own sets all three.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MemQL/Engine/component/memql"
)

// The made-up assistant, as `make test-live` lists it with the sign-in node.
const (
	assistantClient   = "https://assistant.example/client.json"
	assistantCallback = "https://assistant.example/callback"
	assistantName     = "Helper"
	assistantLabel    = "helper"
)

// doorAddress is the door of the nodes a test runs against.
func doorAddress(t *testing.T) *url.URL {
	t.Helper()
	door, err := url.Parse(os.Getenv("MEMQL_ASSISTANT_DOOR_URL"))
	if err != nil || door.Host == "" || os.Getenv("LIVE_SIGNIN_HTTP") == "" || os.Getenv("LIVE_API_HTTP") == "" {
		t.Fatal("no node here has a door for assistants: MEMQL_ASSISTANT_DOOR_URL, LIVE_SIGNIN_HTTP and LIVE_API_HTTP have to be set")
	}
	return door
}

// doorPointer is what the door answers a request it does not let in: where the
// document is that says who signs people in.
func doorPointer(t *testing.T) string {
	door := doorAddress(t)
	return `Bearer resource_metadata="` + door.Scheme + "://" + door.Host + "/.well-known/oauth-protected-resource" + door.Path + `"`
}

// road takes a program's requests to the instance, each to the node that
// answers at its address, as the proxy in front of an instance does: under the
// public host, and as one that came over https. It leads nowhere else. It keeps
// where the program went, and how it was answered.
type road struct {
	nodes map[string]string // a public host, and the address of its node
	went  []string
}

func newRoad(t *testing.T) *road {
	t.Helper()
	door := doorAddress(t)
	return &road{nodes: map[string]string{identityHost: os.Getenv("LIVE_SIGNIN_HTTP"), door.Host: os.Getenv("LIVE_API_HTTP")}}
}

func (w *road) RoundTrip(r *http.Request) (*http.Response, error) {
	node, ok := w.nodes[r.URL.Host]
	if !ok {
		return nil, fmt.Errorf("%s is no address of the instance", r.URL.Host)
	}
	to := r.Clone(r.Context())
	to.Host, to.URL.Scheme, to.URL.Host = r.URL.Host, "http", node
	if r.URL.Scheme == "https" {
		to.Header.Set("X-Forwarded-Proto", "https")
	}
	// The library keeps the verifier to itself: this is the one place it passes.
	if r.URL.Path == "/oauth/token" {
		sent, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		form, _ := url.ParseQuery(string(sent))
		connectionSecret("code", form.Get("code"))
		connectionSecret("code verifier", form.Get("code_verifier"))
		to.Body = io.NopCloser(bytes.NewReader(sent))
	}
	answer, err := http.DefaultTransport.RoundTrip(to)
	if err != nil {
		return nil, err
	}
	// A cookie would be the person's own session, which they did not hand over.
	if len(answer.Cookies()) > 0 {
		answer.Body.Close()
		return nil, fmt.Errorf("%s%s gives the program a cookie", r.URL.Host, r.URL.Path)
	}
	w.went = append(w.went, fmt.Sprintf("%s %s://%s%s %d", r.Method, r.URL.Scheme, r.URL.Host, r.URL.Path, answer.StatusCode))
	return answer, nil
}

// connectAssistant has the person connect the made-up assistant in the
// instance's own account, and returns the connection's first tokens.
func connectAssistant(t *testing.T, ctx context.Context, p *livePerson) (access, refresh string) {
	t.Helper()
	return connectAssistantIn(t, ctx, p, "self")
}

// connectAssistantIn is connectAssistant in one of the person's accounts. It
// fails when the program had to go any other way than this one: the door
// without a token, the document its answer points to, the sign-in node's own,
// the page, and the exchange of the code.
func connectAssistantIn(t *testing.T, ctx context.Context, p *livePerson, account string) (access, refresh string) {
	t.Helper()
	door, way := doorAddress(t), newRoad(t)
	program := &http.Client{Transport: way, Timeout: 30 * time.Second}
	signIn, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		ClientIDMetadataDocumentConfig: &mcpauth.ClientIDMetadataDocumentConfig{URL: assistantClient},
		RedirectURL:                    assistantCallback,
		Client:                         program,
		// The program opens the address in the person's browser, and has the
		// callback back from it.
		AuthorizationCodeFetcher: func(ctx context.Context, asked *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
			callback := approve(t, ctx, p, program, asked.URL, account)
			return &mcpauth.AuthorizationResult{Code: callback.Get("code"), State: callback.Get("state"), Iss: callback.Get("iss")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, door.String(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	refused, err := program.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := refused.Header.Get("WWW-Authenticate"); refused.StatusCode != http.StatusUnauthorized || got != doorPointer(t) {
		t.Fatalf("the door without a token: %d with WWW-Authenticate %q, want 401 with %q", refused.StatusCode, got, doorPointer(t))
	}
	if err := signIn.Authorize(ctx, req, refused); err != nil {
		t.Fatalf("connecting the assistant: %v\nit went\n%s", err, strings.Join(way.went, "\n"))
	}
	// The library asks for the tokens twice. It first names the client in a
	// header, as one with a secret does. The sign-in node refuses that before it
	// looks at the code, so the code is still good for the second request.
	want := []string{
		"POST " + door.String() + " 401",
		"GET " + door.Scheme + "://" + door.Host + "/.well-known/oauth-protected-resource" + door.Path + " 200",
		"GET " + liveOrigin + "/.well-known/oauth-authorization-server 200",
		"GET " + liveOrigin + "/authorize 200",
		"POST " + liveOrigin + "/oauth/token 400",
		"POST " + liveOrigin + "/oauth/token 200",
	}
	if !slices.Equal(way.went, want) {
		t.Fatalf("connecting the assistant, it went\n%s\nwant\n%s", strings.Join(way.went, "\n"), strings.Join(want, "\n"))
	}
	source, err := signIn.TokenSource(ctx)
	if err != nil || source == nil {
		t.Fatal("the exchange left the program without tokens")
	}
	tokens, err := source.Token()
	if err != nil || tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatal("the exchange left the program without an access token or a refresh token")
	}
	connectionSecret("access token", tokens.AccessToken)
	connectionSecret("refresh token", tokens.RefreshToken)
	if claims := connectionClaims(t, tokens.AccessToken); memql.BareShortId(claims.Account) != account || claims.Assistant != assistantLabel {
		t.Fatalf("the connection is for account %q and the assistant %q, want %q and %q", claims.Account, claims.Assistant, account, assistantLabel)
	}
	return tokens.AccessToken, tokens.RefreshToken
}

// pageData finds what the sign-in node wrote into a page for its script, and
// pageFiles the script and the other files the page names.
var (
	pageData  = regexp.MustCompile(`data-([a-z-]+)="([^"]*)"`)
	pageFiles = regexp.MustCompile(`(?:src|href)="(/assistant/[^"]+)"`)
)

// filesOf fetches the files a page of the sign-in node names, as a browser does.
func filesOf(t *testing.T, ctx context.Context, page []byte) {
	t.Helper()
	files := pageFiles.FindAllSubmatch(page, -1)
	if len(files) == 0 {
		t.Fatal("a page of the sign-in node names no script")
	}
	for _, file := range files {
		if got := fromSignIn(t, ctx, http.MethodGet, string(file[1]), nil); got.status != http.StatusOK || len(got.body) == 0 {
			t.Errorf("%s, which the page needs: %d, %d bytes", file[1], got.status, len(got.body))
		}
	}
}

// fromSignIn is a request of the person's browser on one of the sign-in node's
// own pages. These pages sign nobody in, so none of them sets a cookie.
func fromSignIn(t *testing.T, ctx context.Context, method, path string, body any) shellAnswer {
	t.Helper()
	answer := pageRequest{method: method, address: os.Getenv("LIVE_SIGNIN_HTTP"), host: identityHost, path: path, origin: liveOrigin, body: body}.send(t, ctx)
	if len(answer.header.Values("Set-Cookie")) > 0 {
		t.Errorf("%s sets a cookie", path)
	}
	return answer
}

// approve is the person's half of connecting an assistant: the page at the
// address the program opened, their passkey on it, and their account when they
// have several. It returns what the callback carries.
func approve(t *testing.T, ctx context.Context, p *livePerson, browser *http.Client, address, account string) url.Values {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := browser.Do(req)
	if err != nil {
		t.Fatalf("the page to approve on: %v", err)
	}
	page, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Contains(page, []byte(assistantName)) {
		t.Fatalf("the page to approve on: %d, %d bytes, and it has to name %s", resp.StatusCode, len(page), assistantName)
	}
	filesOf(t, ctx, page)
	given := map[string]string{}
	for _, attribute := range pageData.FindAllStringSubmatch(string(page), -1) {
		given[attribute[1]] = html.UnescapeString(attribute[2])
	}
	// The page's script sends what the page was given, and nothing else.
	answer := touch(t, ctx, p, map[string]string{
		"clientId": given["client-id"], "redirectUri": given["callback"], "state": given["state"],
		"codeChallenge": given["code-challenge"], "codeChallengeMethod": given["code-challenge-method"], "resource": given["resource"],
	})
	if answer.RedirectTo == "" {
		at := slices.IndexFunc(answer.Accounts, func(a struct{ ID, Name string }) bool { return memql.BareShortId(a.ID) == account })
		if at < 0 {
			t.Fatalf("the page offers the accounts %v, and not %s", answer.Accounts, account)
		}
		pick := map[string]string{"ticket": answer.Ticket, "accountId": answer.Accounts[at].ID}
		fromPage(t, ctx, "/authorize/approve", pick, &answer)
	}
	callback, err := url.Parse(answer.RedirectTo)
	if err != nil {
		t.Fatal("the approval leads to no address")
	}
	carries := callback.Query()
	if callback.RawQuery = ""; callback.String() != assistantCallback {
		t.Fatalf("the approval leads to %s, want %s", callback, assistantCallback)
	}
	return carries
}

// touched is what the sign-in node answers when a person touched their passkey
// on one of its pages: the way back to the program, that they approved what they
// were asked or, with a ticket for the page's next request, what the page lets
// them pick from.
type touched struct {
	RedirectTo  string
	Approved    bool
	LinkKey     string // for the link that an approved change leaves for the person
	Ticket      string
	Accounts    []struct{ ID, Name string }
	Connections []connection
}

// connection is one of a person's connections, as the page lists it.
type connection struct{ ID, Assistant, Account, Door, Since, LastUsed string }

// touch has the person touch their passkey on a page of the sign-in node, for
// what that page asks.
func touch(t *testing.T, ctx context.Context, p *livePerson, asked map[string]string) (answer touched) {
	t.Helper()
	var begun struct {
		ChallengeID    string
		RequestOptions struct{ PublicKey struct{ Challenge string } }
	}
	fromPage(t, ctx, "/auth/webauthn/login/begin", asked, &begun)
	fromPage(t, ctx, "/auth/webauthn/login/finish", fm{"challengeId": begun.ChallengeID,
		"credential": p.passkey.assert(t, begun.RequestOptions.PublicKey.Challenge, p.handle)}, &answer)
	connectionSecret("ticket", answer.Ticket)
	return answer
}

// fromPage is what a page's script posts, and has to be answered.
func fromPage(t *testing.T, ctx context.Context, path string, body, into any) {
	t.Helper()
	if answer := fromSignIn(t, ctx, http.MethodPost, path, body); answer.status != http.StatusOK || json.Unmarshal(answer.body, into) != nil {
		t.Fatalf("%s: %s", path, said(answer))
	}
}

// refreshAssistant trades a connection's refresh token for new tokens. refused
// is the sign-in node's error when it gives none, as "invalid_grant" is.
func refreshAssistant(t *testing.T, ctx context.Context, refresh string) (access, next, refused string) {
	t.Helper()
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {assistantClient}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, liveOrigin+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Transport: newRoad(t), Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Error   string `json:"error"`
	}
	if json.NewDecoder(resp.Body).Decode(&answer) != nil || (resp.StatusCode == http.StatusOK) != (answer.Access != "" && answer.Refresh != "" && answer.Error == "") {
		t.Fatalf("the refresh was answered %d with the error %q", resp.StatusCode, answer.Error)
	}
	connectionSecret("access token", answer.Access)
	connectionSecret("refresh token", answer.Refresh)
	return answer.Access, answer.Refresh, answer.Error
}

// endConnection has the person end the connection an access token belongs to,
// on the page of their connections. It returns what the page listed before
// that, and what it lists after it.
func endConnection(t *testing.T, ctx context.Context, p *livePerson, access string) (before, after []connection) {
	t.Helper()
	page := fromSignIn(t, ctx, http.MethodGet, "/connections", nil)
	if page.status != http.StatusOK {
		t.Fatalf("the page of the person's connections: %d", page.status)
	}
	filesOf(t, ctx, page.body)
	shown := touch(t, ctx, p, map[string]string{"purpose": "connections"})
	var left touched
	fromPage(t, ctx, "/connections/end", map[string]string{"ticket": shown.Ticket, "sessionId": connectionClaims(t, access).ID}, &left)
	return shown.Connections, left.Connections
}

// claimsOfConnection are what an access token says of its connection. ID is
// what the page of the person's connections calls it.
type claimsOfConnection struct {
	ID        string `json:"sid"`
	Account   string `json:"account"`
	Assistant string `json:"assistant"`
}

func connectionClaims(t *testing.T, access string) (claims claimsOfConnection) {
	t.Helper()
	parts := strings.Split(access, ".")
	if len(parts) == 3 {
		if raw, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil && json.Unmarshal(raw, &claims) == nil && claims.ID != "" {
			return claims
		}
	}
	t.Fatal("the access token names no connection")
	return claims
}

// doorSession is a session of the assistant's program at the door, with one
// access token.
func doorSession(t *testing.T, ctx context.Context, access string) *mcp.ClientSession {
	t.Helper()
	return openDoor(t, ctx, access).session
}

// doorClient is a session at the door with what the last answer to it was. The
// library makes an error of a refused request, without its headers.
type doorClient struct {
	session *mcp.ClientSession
	access  string
	way     http.RoundTripper

	sync.Mutex
	status    int
	pointer   string // the WWW-Authenticate header
	reference string // the error_id of a refused request
	body      []byte
}

func openDoor(t *testing.T, ctx context.Context, access string) *doorClient {
	t.Helper()
	d := &doorClient{access: access, way: newRoad(t)}
	session, err := mcp.NewClient(&mcp.Implementation{Name: assistantName, Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: doorAddress(t).String(), HTTPClient: &http.Client{Transport: d}}, nil)
	if err != nil {
		t.Fatalf("a session at the door: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	d.session = session
	return d
}

func (d *doorClient) RoundTrip(r *http.Request) (*http.Response, error) {
	d.Lock()
	defer d.Unlock()
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+d.access)
	answer, err := d.way.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(answer.Body)
	answer.Body.Close()
	if err != nil {
		return nil, err
	}
	answer.Body = io.NopCloser(bytes.NewReader(body))
	// Only what is posted is a message of the program's.
	if r.Method == http.MethodPost {
		var refused struct {
			Reference string `json:"error_id"`
		}
		_ = json.Unmarshal(body, &refused)
		d.status, d.pointer, d.reference, d.body = answer.StatusCode, answer.Header.Get("WWW-Authenticate"), refused.Reference, body
	}
	return answer, nil
}

// ask calls one of the door's tools and puts what it answers into value, which
// is the refusal when the answer is one. It returns the refusal's code then. A
// failure, or an answer of any other form, fails the test.
//
// The door lets an assistant ask for one person sixty times at once, and four
// times a second after that. These tests can be faster, and then wait the second
// that the door tells them. A read that failed has a longer time in its refusal,
// and is one here.
func (d *doorClient) ask(t *testing.T, ctx context.Context, tool string, inputs fm, value any) (refused string) {
	t.Helper()
	if inputs == nil {
		inputs = fm{}
	}
	asked, _ := json.Marshal(inputs)
	start := time.Now()
	result, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: inputs})
	took := time.Since(start)
	if err != nil {
		t.Fatalf("%s %s: %d, %v", tool, asked, d.status, err)
	}
	var text string
	if len(result.Content) == 1 {
		if block, ok := result.Content[0].(*mcp.TextContent); ok {
			text = block.Text
		}
	}
	var answer struct{ Value, Refused, Error json.RawMessage }
	var refusal struct {
		Code              string
		RetryAfterSeconds int
	}
	keys := fm{}
	if json.Unmarshal([]byte(text), &answer) != nil || json.Unmarshal([]byte(text), &keys) != nil || len(keys) != 1 || answer.Error != nil ||
		result.IsError != (answer.Refused != nil) ||
		answer.Refused != nil && (json.Unmarshal(answer.Refused, &refusal) != nil || refusal.Code == "") {
		t.Fatalf("%s %s answered %s", tool, asked, text)
	}
	if refusal.Code == "try_again" && refusal.RetryAfterSeconds == 1 {
		time.Sleep(time.Second)
		return d.ask(t, ctx, tool, inputs, value)
	}
	outcome, told := "value", answer.Value
	if answer.Refused != nil {
		outcome, told = "refused "+refusal.Code, answer.Refused
	}
	if value != nil {
		// A row read into one of an earlier answer would keep what it lacks.
		reflect.ValueOf(value).Elem().SetZero()
		if err := json.Unmarshal(told, value); err != nil {
			t.Fatalf("%s %s answered %s: %v", tool, asked, text, err)
		}
	}
	t.Logf("%-12s %-22s %6.1f ms %6d bytes, %6d of them the answer's  %s", tool, outcome, float64(took.Microseconds())/1000, len(d.body), len(text), asked)
	return refusal.Code
}

// tell is ask for an answer that has to be a value.
func (d *doorClient) tell(t *testing.T, ctx context.Context, tool string, inputs fm, value any) {
	t.Helper()
	if refused := d.ask(t, ctx, tool, inputs, value); refused != "" {
		t.Fatalf("%s %v is refused: %s", tool, inputs, refused)
	}
}

// shut makes a call of a tool that has to be answered as one without a token
// is: 401, and where to sign in. Why is on the API node's log alone, under the
// reference it returns.
func (d *doorClient) shut(t *testing.T, ctx context.Context, when string) (reference string) {
	t.Helper()
	_, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: "list_apps"})
	if err == nil || d.status != http.StatusUnauthorized || d.pointer != doorPointer(t) {
		t.Errorf("%s, the next call is answered %d with WWW-Authenticate %q (%v), want 401 with %q", when, d.status, d.pointer, err, doorPointer(t))
	}
	return d.reference
}

// connectionSecrets are the secrets of every connection made in this run, and of
// the people and machines that signed in, each with what it is.
var connectionSecrets = struct {
	sync.Mutex
	what map[string]string
}{what: map[string]string{}}

func connectionSecret(what, secret string) {
	if secret == "" {
		return
	}
	connectionSecrets.Lock()
	defer connectionSecrets.Unlock()
	connectionSecrets.what[secret] = what
}

// scriptLogs are the logs of the script's own four nodes.
func scriptLogs(t *testing.T) (logs []string) {
	t.Helper()
	for _, name := range []string{"LIVE_SIGNIN_LOG", "LIVE_API_LOG", "LIVE_WORKBENCH_LOG", "LIVE_SITES_LOG"} {
		if os.Getenv(name) == "" {
			t.Fatal("run this through `make test-live`, which starts the nodes and names their logs")
		}
		logs = append(logs, os.Getenv(name))
	}
	return logs
}

// nothingLogged fails when a node's log holds a secret of any connection made so
// far, of a person or a machine that signed in, or the key that seals the
// instance's own secrets.
func nothingLogged(t *testing.T, logs ...string) {
	t.Helper()
	connectionSecrets.Lock()
	secrets := maps.Clone(connectionSecrets.what)
	connectionSecrets.Unlock()
	if len(secrets) == 0 || os.Getenv("MEMQL_MASTER_KEY") == "" {
		t.Fatal("there is nothing to look for")
	}
	secrets[os.Getenv("MEMQL_MASTER_KEY")] = "master key"
	looked := map[string]int{}
	for _, what := range secrets {
		looked[what]++
	}
	for _, path := range logs {
		log, err := os.ReadFile(path)
		if err != nil || len(log) == 0 {
			t.Fatalf("the log %s: %d bytes, %v", filepath.Base(path), len(log), err)
		}
		for secret, what := range secrets {
			if bytes.Contains(log, []byte(secret)) {
				t.Errorf("%s holds a secret: the %s", filepath.Base(path), what)
			}
		}
		t.Logf("%s, %d bytes, was searched for %v", filepath.Base(path), len(log), looked)
	}
}
