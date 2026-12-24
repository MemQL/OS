package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// browser signs the tool in with a passkey that a browser holds. The tool
// waits at an address of this computer, and the browser opens the sign-in
// service's own page, which has the person touch their passkey. The page then
// hands the tool a code, which is worth nothing without the secret that this
// program keeps (RFC 8252 and RFC 7636).
//
// THE CODE COMES IN A FORM. It never stands in an address, where a history
// would keep it and somebody could ask the person to copy it from. So a code
// in an address is not the page's, and is refused.
type browser struct {
	listen func(network, address string) (net.Listener, error)
	open   func(ctx context.Context, address string) error
	wait   time.Duration // how long the person has
}

// thisBrowser is the one a command uses. Tests replace it.
var thisBrowser = browser{
	listen: net.Listen,
	open:   func(ctx context.Context, address string) error { return openInBrowser(ctx, address) },
	wait:   5 * time.Minute,
}

// lastPageTime is how long the browser has to come for the last page. It is on
// this computer, and is sent there by the answer it waits for.
const lastPageTime = 3 * time.Second

// signIn has the person touch a passkey in their browser, and returns the
// session that gives. notes is where they read what to do, and whom that signed
// in.
func (b browser) signIn(ctx context.Context, id Identity, notes io.Writer) (*session, error) {
	if !keepsSecrets(id.Origin) {
		return nil, errors.New("the sign-in address must start with https://")
	}
	verifier, challenge := pkce()
	code, err := b.code(ctx, id, challenge, notes)
	if err != nil {
		return nil, err
	}
	mine, err := id.redeem(ctx, code, verifier)
	if err != nil {
		// The code works for a minute, and a browser that asks the person
		// something first can bring it later than that.
		if late := (*refusal)(nil); errors.As(err, &late) && late.code == "invalid_grant" {
			err = fmt.Errorf("the browser's answer came more than a minute after the touch: %w; run this command again", err)
		}
		return nil, err
	}
	// The browser can hold the passkeys of several people, and the tool acts
	// for whoever touched one.
	if person := personIn(mine.access); person != "" {
		fmt.Fprintf(notes, "Signed in: %s.\n", person)
	}
	return mine, nil
}

// keepsSecrets reports whether what is sent to origin stays between the two:
// it is reached over https, or is on this computer.
func keepsSecrets(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	local := host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback()
	return u.Scheme == "https" || u.Scheme == "http" && local
}

// code waits for the browser to bring the code of a sign-in that begins with
// challenge. Nothing listens any more when it returns.
func (b browser) code(ctx context.Context, id Identity, challenge string, notes io.Writer) (string, error) {
	listener, err := b.listen("tcp", operatorHost)
	if errors.Is(err, syscall.EADDRINUSE) {
		_, port, _ := net.SplitHostPort(operatorHost)
		return "", fmt.Errorf("port %s of this computer is in use, perhaps by another memql-owner that waits for a touch; end it, then run this command again", port)
	}
	if err != nil {
		return "", fmt.Errorf("could not wait for the browser at %s: %w", operatorHost, err)
	}
	defer listener.Close()

	c := &callback{state: randomText(16), issuer: id.Origin, answers: make(chan answer, 1), seen: make(chan struct{})}
	address := id.Origin + "/authorize?" + url.Values{
		"client_id": {operatorClient}, "redirect_uri": {operatorRedirect}, "response_type": {"code"}, "response_mode": {"form_post"},
		"state": {c.state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}.Encode()
	if err := id.checkPage(ctx, address); err != nil {
		return "", err
	}

	server := &http.Server{Handler: c, ReadTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	broken := make(chan error, 1)
	go func() { broken <- server.Serve(listener) }()
	defer server.Close()

	fmt.Fprintf(notes, "Your browser opens and asks for a touch of your passkey. If Safari then asks about a non-secure form, press Send: the form goes to this computer only.\nIf your browser does not open, use this address on this computer:\n%s\n", address)
	go b.open(ctx, address)

	late := time.NewTimer(b.wait)
	defer late.Stop()
	select {
	case got := <-c.answers:
		// The sign-in is as good without the last page: that is for the person.
		select {
		case <-c.seen:
		case <-time.After(lastPageTime):
		case <-ctx.Done():
		}
		return got.code, got.failure
	case err := <-broken:
		return "", fmt.Errorf("could not wait for the browser at %s: %w", operatorHost, err)
	case <-late.C:
		return "", errors.New("nobody signed in in the browser, so the tool stopped waiting and nothing was done")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// checkPage asks for the sign-in page without a browser, which makes nothing at
// the service, and says in plain words why there is none.
func (id Identity) checkPage(ctx context.Context, address string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := id.do(req)
	if err != nil {
		return fmt.Errorf("the sign-in page cannot be reached: %w", err)
	}
	resp.Body.Close()
	switch status := resp.StatusCode; {
	case status == http.StatusOK:
		return nil
	case status == http.StatusNotFound || status == http.StatusBadRequest:
		return fmt.Errorf("this instance cannot sign a tool in with a touch yet: its sign-in service has no page for memql-owner (HTTP %d)", status)
	case status >= http.StatusInternalServerError || status == http.StatusTooManyRequests:
		return fmt.Errorf("the sign-in page could not be opened just now (HTTP %d); try again", status)
	default:
		return fmt.Errorf("the sign-in page answered HTTP %d", status)
	}
}

// answer is how a sign-in ended in the browser.
type answer struct {
	code    string
	failure error
}

// callback takes the one answer to a sign-in, and shows the browser the last
// page of it. Whatever else comes is refused, and the wait goes on.
type callback struct {
	state, issuer string
	answers       chan answer   // gets the first answer
	seen          chan struct{} // closed once the browser has the last page

	mu       sync.Mutex
	answered bool
	shown    sync.Once
}

func (c *callback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	// A page elsewhere can have a name of its own lead to this computer. What
	// it sends here comes with that name.
	if r.Host == operatorHost {
		switch r.URL.Path {
		case "/callback":
			if got, ok := c.read(w, r); ok {
				c.take(got)
				http.Redirect(w, r, "/done", http.StatusSeeOther)
				return
			}
			// Safari can warn about this address before it sends a form here.
			// Whoever goes on from the warning comes without the form.
			if r.Method == http.MethodGet && r.URL.RawQuery == "" {
				showPage(w, http.StatusBadRequest, `The sign-in did not arrive. If Safari warned you about this connection, it left the sign-in out: turn off "Warn before connecting to a website over HTTP" in its Security settings for this sign-in, or use a different browser, and open the address in your terminal again.`)
				return
			}
		case "/done":
			if r.Method == http.MethodGet && c.hasAnswer() {
				showPage(w, http.StatusOK, "You can close this window.")
				c.shown.Do(func() { close(c.seen) })
				return
			}
		}
	}
	showPage(w, http.StatusBadRequest, "The tool does not wait for this.")
}

// read returns what a request says about the sign-in, if it is the answer: it
// has this sign-in's state, names no other service, and holds either a code or
// an error.
func (c *callback) read(w http.ResponseWriter, r *http.Request) (answer, bool) {
	var said url.Values
	switch r.Method {
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if r.URL.RawQuery != "" || r.ParseForm() != nil {
			return answer{}, false
		}
		said = r.PostForm
	case http.MethodGet:
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || q.Has("code") {
			return answer{}, false
		}
		said = q
	}
	for _, name := range []string{"state", "iss", "code", "error"} {
		if len(said[name]) > 1 {
			return answer{}, false
		}
	}
	code, failure := said.Get("code"), said.Get("error")
	if subtle.ConstantTimeCompare([]byte(said.Get("state")), []byte(c.state)) != 1 ||
		said.Has("iss") && !strings.EqualFold(said.Get("iss"), c.issuer) ||
		(code == "") == (failure == "") {
		return answer{}, false
	}
	switch {
	case failure == "":
		return answer{code: code}, true
	case failure == "access_denied":
		return answer{failure: errors.New("the sign-in was cancelled in the browser, so nothing was done")}, true
	case errorCode.MatchString(failure):
		return answer{failure: fmt.Errorf("the instance ended the sign-in (%s), so nothing was done", failure)}, true
	}
	return answer{failure: errors.New("the instance ended the sign-in, so nothing was done")}, true
}

// take keeps the first answer. A second one, from a page that was open twice or
// a button that was pressed twice, changes nothing.
func (c *callback) take(got answer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.answered {
		c.answered = true
		c.answers <- got
	}
}

func (c *callback) hasAnswer() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answered
}

// showPage writes a page of one paragraph, whole, so that it has arrived when
// the tool closes the connection.
func showPage(w http.ResponseWriter, status int, says string) {
	page := `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>memql-owner</title>
<style>:root{color-scheme:light dark}body{font:1.125rem/1.5 system-ui,sans-serif;margin:20vh 1.5rem;text-align:center}</style>
<p>` + says + `</p>
</html>
`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(page)))
	w.WriteHeader(status)
	io.WriteString(w, page)
	http.NewResponseController(w).Flush()
}
