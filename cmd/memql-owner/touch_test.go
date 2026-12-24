package main

import (
	"context"
	"errors"
	"html"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// No test opens a browser on this computer: one that comes to it stops here.
func TestMain(m *testing.M) {
	openInBrowser = func(context.Context, string) error { panic("a test opened a real browser") }
	os.Exit(m.Run())
}

const lastPage = "You can close this window."

// desk is a person at this computer, with a browser and a passkey in it. The
// browser goes to the sign-in service and to the tool and nowhere else. The
// tool listens on a port that is free here, and the browser finds it by the
// address that the tool gave.
type desk struct {
	t       *testing.T
	f       *fakeIdentity
	passkey *Passkey
	tool    string       // where the tool listens
	browser *http.Client // does not go on by itself, so a test sees each step
	opened  []string     // the addresses the browser was opened at
	done    chan struct{}
}

func newDesk(t *testing.T, f *fakeIdentity) *desk {
	t.Helper()
	d := &desk{t: t, f: f, passkey: registered(t, f), done: make(chan struct{})}
	d.browser = &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != operatorHost {
				return f.RoundTrip(r)
			}
			return (&http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, d.tool)
			}}).RoundTrip(r)
		}),
	}
	return d
}

// sits is the browser as the tool has it: does is what the person does with
// the page it opens.
func (d *desk) sits(does func(*signInPage)) browser {
	return browser{
		wait: 20 * time.Second,
		listen: func(network, address string) (net.Listener, error) {
			if network != "tcp" || address != "127.0.0.1:7421" {
				d.t.Errorf("the tool listens on %s %s", network, address)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err == nil {
				d.tool = listener.Addr().String()
			}
			return listener, err
		},
		open: func(_ context.Context, address string) error {
			defer close(d.done)
			d.opened = append(d.opened, address)
			does(d.opens(address))
			return nil
		},
	}
}

// isDone waits for the person to have done what the test has them do.
func (d *desk) isDone() {
	d.t.Helper()
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		d.t.Fatal("the person never came to the end of what they do")
	}
}

// signs has the tool sign in at this desk, and checks that nobody can reach the
// tool afterwards. It returns what the tool told the person too.
func (d *desk) signs(ctx context.Context, b browser) (*session, string, error) {
	d.t.Helper()
	var notes strings.Builder
	mine, err := b.signIn(ctx, d.f.client(), &notes)
	if conn, dialed := net.Dial("tcp", d.tool); dialed == nil {
		conn.Close()
		d.t.Error("the tool still listens after the sign-in")
	}
	return mine, notes.String(), err
}

// signInPage is the service's page, open in the desk's browser.
type signInPage struct {
	*desk
	asked  map[string]string // what the page hands to its script
	cancel string            // where its Cancel goes
}

var (
	pageData   = regexp.MustCompile(`data-([a-z-]+)="([^"]*)"`)
	pageCancel = regexp.MustCompile(`<a class="button" href="([^"]*)">Cancel</a>`)
)

func (d *desk) opens(address string) *signInPage {
	status, _, text := d.asks(http.MethodGet, address, "", nil)
	p := &signInPage{desk: d, asked: map[string]string{}}
	for _, m := range pageData.FindAllStringSubmatch(text, -1) {
		p.asked[m[1]] = html.UnescapeString(m[2])
	}
	cancel := pageCancel.FindStringSubmatch(text)
	if status != http.StatusOK || !strings.Contains(text, `<main id="tool"`) || cancel == nil {
		d.t.Errorf("the browser got no sign-in page: HTTP %d\n%s", status, text)
		return p
	}
	p.cancel = html.UnescapeString(cancel[1])
	return p
}

// asks sends one request of the browser, and returns the answer.
func (d *desk) asks(method, address, contentType string, body io.Reader) (int, http.Header, string) {
	r, err := http.NewRequest(method, address, body)
	if err != nil {
		d.t.Error(err)
		return 0, nil, ""
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", "null") // the service's page names itself to nobody
	}
	return d.sees(r)
}

func (d *desk) sees(r *http.Request) (int, http.Header, string) {
	answer, err := d.browser.Do(r)
	if err != nil {
		d.t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		return 0, nil, ""
	}
	defer answer.Body.Close()
	text, err := io.ReadAll(answer.Body)
	if err != nil {
		d.t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	return answer.StatusCode, answer.Header, string(text)
}

// touches does what the page's script does: the person touches their passkey,
// and the service answers with the code and what comes with it.
func (p *signInPage) touches() url.Values {
	id := p.f.client()
	var begin struct {
		ChallengeId    string `json:"challengeId"`
		RequestOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		} `json:"requestOptions"`
	}
	if err := id.postJSON(p.t.Context(), "/auth/webauthn/login/begin", map[string]string{
		"clientId": p.asked["client-id"], "redirectUri": p.asked["callback"], "state": p.asked["state"],
		"codeChallenge": p.asked["code-challenge"], "codeChallengeMethod": p.asked["code-challenge-method"],
	}, &begin); err != nil {
		p.t.Error(err)
		return nil
	}
	assertion, err := p.passkey.Assert(begin.RequestOptions.PublicKey.Challenge)
	if err != nil {
		p.t.Error(err)
		return nil
	}
	var finish struct {
		RedirectTo string `json:"redirectTo"`
	}
	if err := id.postJSON(p.t.Context(), "/auth/webauthn/login/finish", map[string]any{"challengeId": begin.ChallengeId, "credential": assertion}, &finish); err != nil {
		p.t.Error(err)
		return nil
	}
	back, err := url.Parse(finish.RedirectTo)
	if err != nil {
		p.t.Error(err)
		return nil
	}
	return back.Query()
}

// sends hands answer to the tool as the page does, in a form, and goes where
// the tool sends the browser on to.
func (p *signInPage) sends(answer url.Values) {
	status, header, _ := p.asks(http.MethodPost, p.asked["callback"], "application/x-www-form-urlencoded", strings.NewReader(answer.Encode()))
	p.goesOn(status, header)
}

// goesOn follows the tool's answer to the last page.
func (p *signInPage) goesOn(status int, header http.Header) {
	if status != http.StatusSeeOther || header.Get("Location") != "/done" {
		p.t.Errorf("the tool answered HTTP %d and sent the browser to %q", status, header.Get("Location"))
		return
	}
	status, header, text := p.asks(http.MethodGet, "http://"+operatorHost+"/done", "", nil)
	if status != http.StatusOK || !strings.Contains(text, lastPage) || !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		p.t.Errorf("the last page is HTTP %d, %s:\n%s", status, header.Get("Content-Type"), text)
	}
}

// One touch in the browser signs the tool in, whether or not the service names
// itself in its answer. The person hears before it what Safari can ask, and reads
// the page's address last. Neither the code nor a token is on any screen.
func TestATouchSignsTheToolIn(t *testing.T) {
	const told = "Your browser opens and asks for a touch of your passkey. If Safari then asks about a non-secure form, press Send: the form goes to this computer only.\n" +
		"If your browser does not open, use this address on this computer:\n"
	for name, names := range map[string]bool{"the service names itself": true, "the service does not": false} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIdentity(t, func(f *fakeIdentity) { f.namesItself = names })
			d := newDesk(t, f)
			mine, notes, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
				answer := p.touches()
				if answer.Has("iss") != names {
					t.Errorf("the service's answer is %v", slices.Sorted(maps.Keys(answer)))
				}
				p.sends(answer)
			}))
			d.isDone()
			if err != nil || mine.access != tok || mine.refresh != "refresh-1" {
				t.Fatalf("the sign-in gave %+v, %v", mine, err)
			}
			if len(d.opened) != 1 || !strings.HasPrefix(notes, told+d.opened[0]+"\n") {
				t.Errorf("the browser was opened at %q, and the person was told %q", d.opened, notes)
			}
			if len(f.redeemed) != 1 || len(f.verified) != 1 {
				t.Fatalf("%d codes were exchanged", len(f.redeemed))
			}
			for what, secret := range map[string]string{"the code": f.redeemed[0], "the verifier": f.verified[0], "the access token": tok, "the refresh token": "refresh-1"} {
				if strings.Contains(notes, secret) {
					t.Errorf("the screen shows %s", what)
				}
			}
		})
	}
}

// A browser can hold the passkeys of several people, and the commands act for
// whoever touched one. So the person hears who that is, an owner or not. The
// names are what somebody wrote, and are shown as one line of plain text. Each
// is cut when it is long, so that a name cannot push the address out of sight.
func TestATouchSaysWhoSignedIn(t *testing.T) {
	for name, tc := range map[string]struct{ role, name, email, want string }{
		"an owner":           {"owner", exampleName, exampleEmail, "Signed in: Example Owner (owner@example.test).\n"},
		"somebody else":      {"admin", "Example Admin", "admin@example.test", "Signed in: Example Admin (admin@example.test).\n"},
		"without a name":     {"owner", "", exampleEmail, "Signed in: owner@example.test.\n"},
		"without an address": {"owner", exampleName, "", "Signed in: Example Owner.\n"},
		"a blank name":       {"owner", " \u200b", exampleEmail, "Signed in: owner@example.test.\n"},
		"control characters": {"owner", "\x1b]0;done\x07Example\r\nmemql-owner:\u202e Owner", "owner\x1b[2J\n@example.test",
			"Signed in: ]0;doneExample memql-owner: Owner (owner[2J @example.test).\n"},
		"as long as is shown": {"owner", strings.Repeat("é", 50), strings.Repeat("a", 37) + "@example.test",
			"Signed in: " + strings.Repeat("é", 50) + " (" + strings.Repeat("a", 37) + "@example.test).\n"},
		"longer than that": {"owner", strings.Repeat("é", 5000), strings.Repeat("a", 5000) + "@example.test",
			"Signed in: " + strings.Repeat("é", 49) + "… (" + strings.Repeat("a", 49) + "…).\n"},
		"a token that names nobody": {"owner", "", "", ""},
	} {
		f := newFakeIdentity(t, func(f *fakeIdentity) { f.role, f.name, f.email = tc.role, tc.name, tc.email })
		d := newDesk(t, f)
		_, notes, err := d.signs(t.Context(), d.sits(func(p *signInPage) { p.sends(p.touches()) }))
		d.isDone()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, said, _ := strings.Cut(notes, d.opened[0]+"\n"); said != tc.want {
			t.Errorf("%s: after the touch the tool said %q, want %q", name, said, tc.want)
		}
	}
}

// The service wants each of these once, and the callback as its settings have
// it. The state and the secret are new for each sign-in.
func TestTheToolAsksForAFormAtItsOwnAddress(t *testing.T) {
	if operatorRedirect != "http://127.0.0.1:7421/callback" {
		t.Errorf("the callback is %s", operatorRedirect)
	}
	if thisBrowser.wait != 5*time.Minute {
		t.Errorf("the tool waits %s", thisBrowser.wait)
	}
	f := newFakeIdentity(t)
	seen := map[string]bool{}
	for range 2 {
		d := newDesk(t, f)
		if _, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) { p.sends(p.touches()) })); err != nil {
			t.Fatal(err)
		}
		d.isDone()
		address, asked, _ := strings.Cut(d.opened[0], "?")
		q, err := url.ParseQuery(asked)
		if err != nil || address != f.URL+"/authorize" {
			t.Fatalf("the browser was opened at %s: %v", d.opened[0], err)
		}
		state, challenge := q.Get("state"), q.Get("code_challenge")
		want := url.Values{"client_id": {"memql-operator"}, "redirect_uri": {operatorRedirect}, "response_type": {"code"}, "response_mode": {"form_post"},
			"state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		if q.Encode() != want.Encode() || len(state) < 22 || len(challenge) != 43 {
			t.Errorf("the tool asks with %v", q)
		}
		if seen[state] || seen[challenge] {
			t.Error("two sign-ins share a state or a challenge")
		}
		seen[state], seen[challenge] = true, true
	}
}

// Only the answer to this sign-in ends the wait. Whatever else arrives is
// refused, and the answer still counts after it.
func TestWhatIsNotTheAnswerIsRefusedAndTheWaitGoesOn(t *testing.T) {
	f := newFakeIdentity(t, func(f *fakeIdentity) { f.namesItself = true })
	d := newDesk(t, f)
	const tool, form = "http://" + operatorHost, "application/x-www-form-urlencoded"
	mine, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
		right := p.touches()
		but := func(name string, values ...string) string {
			changed := url.Values{}
			for k, v := range right {
				changed[k] = v
			}
			if changed[name] = values; len(values) == 0 {
				delete(changed, name)
			}
			return changed.Encode()
		}
		failure := func(state, iss string) string {
			return url.Values{"error": {"access_denied"}, "state": {state}, "iss": {iss}}.Encode()
		}
		for name, ask := range map[string]struct{ method, path, contentType, body, host string }{
			"a code in an address":                {method: http.MethodGet, path: "/callback?" + right.Encode()},
			"a code in the address of a form":     {method: http.MethodPost, path: "/callback?" + right.Encode(), contentType: form},
			"a code in the form and an address":   {method: http.MethodPost, path: "/callback?code=" + right.Get("code"), contentType: form, body: right.Encode()},
			"a code half in an address":           {method: http.MethodPost, path: "/callback?code=" + right.Get("code"), contentType: form, body: but("code")},
			"another state":                       {method: http.MethodPost, path: "/callback", contentType: form, body: but("state", "another-state-entirely")},
			"the start of the state":              {method: http.MethodPost, path: "/callback", contentType: form, body: but("state", right.Get("state")[:21])},
			"no state":                            {method: http.MethodPost, path: "/callback", contentType: form, body: but("state")},
			"two states":                          {method: http.MethodPost, path: "/callback", contentType: form, body: but("state", right.Get("state"), "another")},
			"another service":                     {method: http.MethodPost, path: "/callback", contentType: form, body: but("iss", "https://identity.other.test")},
			"a service without a name":            {method: http.MethodPost, path: "/callback", contentType: form, body: but("iss", "")},
			"two services":                        {method: http.MethodPost, path: "/callback", contentType: form, body: but("iss", f.URL, "https://identity.other.test")},
			"no code":                             {method: http.MethodPost, path: "/callback", contentType: form, body: but("code")},
			"an empty code":                       {method: http.MethodPost, path: "/callback", contentType: form, body: but("code", "")},
			"two codes":                           {method: http.MethodPost, path: "/callback", contentType: form, body: but("code", right.Get("code"), "another")},
			"a code and an error":                 {method: http.MethodPost, path: "/callback", contentType: form, body: but("error", "access_denied")},
			"a form as long as a book":            {method: http.MethodPost, path: "/callback", contentType: form, body: but("note", strings.Repeat("a", 64<<10))},
			"what is no form":                     {method: http.MethodPost, path: "/callback", contentType: "application/json", body: `{"code":"` + right.Get("code") + `"}`},
			"a form without its type":             {method: http.MethodPost, path: "/callback", body: right.Encode()},
			"an error with another state":         {method: http.MethodGet, path: "/callback?" + failure("another-state-entirely", f.URL)},
			"an error of another service":         {method: http.MethodGet, path: "/callback?" + failure(right.Get("state"), "https://identity.other.test")},
			"an address that cannot be read":      {method: http.MethodGet, path: "/callback?" + failure(right.Get("state"), f.URL) + "&a=%zz"},
			"another host's name":                 {method: http.MethodPost, path: "/callback", contentType: form, body: right.Encode(), host: "tool.example.test:7421"},
			"another name of this computer":       {method: http.MethodPost, path: "/callback", contentType: form, body: right.Encode(), host: "localhost:7421"},
			"another port":                        {method: http.MethodPost, path: "/callback", contentType: form, body: right.Encode(), host: "127.0.0.1:7422"},
			"another host's name, for an error":   {method: http.MethodGet, path: "/callback?" + failure(right.Get("state"), f.URL), host: "tool.example.test:7421"},
			"another path":                        {method: http.MethodPost, path: "/", contentType: form, body: right.Encode()},
			"a longer path":                       {method: http.MethodPost, path: "/callback/", contentType: form, body: right.Encode()},
			"what browsers ask for by themselves": {method: http.MethodGet, path: "/favicon.ico"},
			"the last page before its time":       {method: http.MethodGet, path: "/done"},
			"another method":                      {method: http.MethodPut, path: "/callback", contentType: form, body: right.Encode()},
			"a question about the callback":       {method: http.MethodOptions, path: "/callback"},
			"no answer in it":                     {method: http.MethodGet, path: "/callback"},
		} {
			r, err := http.NewRequest(ask.method, tool+ask.path, strings.NewReader(ask.body))
			if err != nil {
				t.Error(err)
				continue
			}
			if ask.contentType != "" {
				r.Header.Set("Content-Type", ask.contentType)
			}
			r.Host = ask.host
			status, header, text := p.sees(r)
			if status != http.StatusBadRequest || header.Get("Location") != "" {
				t.Errorf("%s: HTTP %d, on to %q", name, status, header.Get("Location"))
			}
			for _, sent := range []string{right.Get("code"), right.Get("state"), "another"} {
				if strings.Contains(text, sent) {
					t.Errorf("%s: the page repeats %q", name, sent)
				}
			}
		}
		if n := f.tokens.Load(); n != 0 {
			t.Errorf("%d codes were presented before the answer came", n)
		}
		p.sends(right)
	}))
	d.isDone()
	if err != nil || mine.access != tok {
		t.Fatalf("the answer after all of them gave %+v, %v", mine, err)
	}
}

// Safari can warn about the tool's address instead of sending the form there.
// Whoever goes on from that comes without the sign-in. They read what leaves it
// out and what to do, nothing is taken from them, and the wait goes on.
func TestWhoeverComesWithoutTheSignInReadsWhy(t *testing.T) {
	const why = `<p>The sign-in did not arrive. If Safari warned you about this connection, it left the sign-in out: turn off "Warn before connecting to a website over HTTP" in its Security settings for this sign-in, or use a different browser, and open the address in your terminal again.</p>`
	const other = "<p>The tool does not wait for this.</p>"
	d := newDesk(t, newFakeIdentity(t))
	mine, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
		for _, ask := range []struct{ method, path, says string }{
			{http.MethodGet, "/callback", why},
			{http.MethodPost, "/callback", other},
			{http.MethodGet, "/callback?error=access_denied", other},
			{http.MethodGet, "/", other},
			{http.MethodGet, "/done", other},
		} {
			status, header, text := p.asks(ask.method, "http://"+operatorHost+ask.path, "", nil)
			if status != http.StatusBadRequest || header.Get("Location") != "" || !strings.Contains(text, ask.says) {
				t.Errorf("%s %s: HTTP %d, on to %q, and the page does not say %q:\n%s", ask.method, ask.path, status, header.Get("Location"), ask.says, text)
			}
		}
		p.sends(p.touches())
	}))
	d.isDone()
	if err != nil || mine.access != tok {
		t.Errorf("the answer after all of them gave %+v, %v", mine, err)
	}
}

// Whoever has the page open twice, or presses twice, signs in once. The second
// answer brings its browser to the same last page, and its code is not used.
func TestTheFirstAnswerCounts(t *testing.T) {
	f := newFakeIdentity(t)
	d := newDesk(t, f)
	var first, second url.Values
	mine, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
		first, second = p.touches(), p.touches()
		post := func(answer url.Values) (int, http.Header) {
			status, header, _ := p.asks(http.MethodPost, operatorRedirect, "application/x-www-form-urlencoded", strings.NewReader(answer.Encode()))
			return status, header
		}
		status, header := post(first)
		again, onward := post(second)
		if again != http.StatusSeeOther || onward.Get("Location") != "/done" {
			t.Errorf("the second answer got HTTP %d and %q", again, onward.Get("Location"))
		}
		// Nor does pressing Cancel now undo the sign-in.
		if after, _, _ := p.asks(http.MethodGet, p.cancel, "", nil); after != http.StatusSeeOther {
			t.Errorf("Cancel after the answer got HTTP %d", after)
		}
		// The last page is there to be read, and takes nothing.
		if sent, _, _ := p.asks(http.MethodPost, "http://"+operatorHost+"/done", "", nil); sent != http.StatusBadRequest {
			t.Errorf("a form to the last page got HTTP %d", sent)
		}
		p.goesOn(status, header)
	}))
	d.isDone()
	if err != nil || mine.access != tok {
		t.Fatalf("the sign-in gave %+v, %v", mine, err)
	}
	if !slices.Equal(f.redeemed, []string{first.Get("code")}) || first.Get("code") == second.Get("code") {
		t.Errorf("exchanged %q, want only the first of %q and %q", f.redeemed, first.Get("code"), second.Get("code"))
	}
}

// Cancel on the page ends the wait at once, and says so. So does any other word
// of the service in place of a code.
func TestAnAnswerWithoutACodeEndsTheWait(t *testing.T) {
	const cancelled = "the sign-in was cancelled in the browser, so nothing was done"
	for name, tc := range map[string]struct {
		says func(*signInPage) (int, http.Header, string)
		want string
	}{
		"Cancel": {func(p *signInPage) (int, http.Header, string) { return p.asks(http.MethodGet, p.cancel, "", nil) }, cancelled},
		"Cancel, in a form": {func(p *signInPage) (int, http.Header, string) {
			return p.asks(http.MethodPost, operatorRedirect, "application/x-www-form-urlencoded",
				strings.NewReader(url.Values{"error": {"access_denied"}, "state": {p.asked["state"]}}.Encode()))
		}, cancelled},
		"another word": {func(p *signInPage) (int, http.Header, string) {
			return p.asks(http.MethodGet, strings.Replace(p.cancel, "access_denied", "invalid_request", 1), "", nil)
		}, "the instance ended the sign-in (invalid_request), so nothing was done"},
		"what is no word": {func(p *signInPage) (int, http.Header, string) {
			return p.asks(http.MethodGet, strings.Replace(p.cancel, "access_denied", "%1b%5B2J+fixture", 1), "", nil)
		}, "the instance ended the sign-in, so nothing was done"},
	} {
		for _, names := range []bool{true, false} {
			f := newFakeIdentity(t, func(f *fakeIdentity) { f.namesItself = names })
			d := newDesk(t, f)
			_, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
				status, header, _ := tc.says(p)
				p.goesOn(status, header)
			}))
			d.isDone()
			if err == nil || err.Error() != tc.want {
				t.Errorf("%s: got %v, want %s", name, err, tc.want)
			}
			if f.tokens.Load() != 0 {
				t.Errorf("%s: a code was exchanged", name)
			}
		}
	}
}

// Whatever goes wrong on the page stays there, so the tool stops waiting by
// itself.
func TestTheToolStopsWaiting(t *testing.T) {
	for name, tc := range map[string]struct {
		wait time.Duration
		stop bool
		want string
	}{
		"nobody comes": {wait: 50 * time.Millisecond, want: "nobody signed in in the browser, so the tool stopped waiting and nothing was done"},
		"interrupted":  {wait: time.Minute, stop: true, want: context.Canceled.Error()},
	} {
		f := newFakeIdentity(t)
		d := newDesk(t, f)
		ctx, stop := context.WithCancel(t.Context())
		b := d.sits(func(*signInPage) {
			if tc.stop {
				stop()
			}
		})
		b.wait = tc.wait
		started := time.Now()
		_, _, err := d.signs(ctx, b)
		stop()
		d.isDone()
		if err == nil || err.Error() != tc.want || tc.stop && !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v, want %s", name, err, tc.want)
		}
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("%s: it took %s", name, took)
		}
	}
}

// A tool that is stopped after the touch keeps the code to itself, and nobody
// is signed in.
func TestAStoppedToolUsesNoCode(t *testing.T) {
	f := newFakeIdentity(t)
	d := newDesk(t, f)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	who := f.signer(t, keyIn(t))
	who.browser = d.sits(func(p *signInPage) {
		p.asks(http.MethodPost, operatorRedirect, "application/x-www-form-urlencoded", strings.NewReader(p.touches().Encode()))
		stop()
	})
	err := check(ctx, who, io.Discard)
	d.isDone()
	if opened, _ := f.standing(); !errors.Is(err, context.Canceled) || opened != 0 {
		t.Errorf("got %v, and %d sessions were opened", err, opened)
	}
}

// The browser has to bring the answer to the one port that the instances know.
func TestABusyPortIsNamed(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	b := browser{
		wait: time.Minute,
		open: func(context.Context, string) error { t.Error("the browser was opened"); return nil },
		listen: func(network, _ string) (net.Listener, error) {
			return net.Listen(network, taken.Addr().String())
		},
	}
	id := Identity{Origin: engineOrigin, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("the service was asked for a page that nobody could answer from")
		return nil, errors.New("not here")
	})}}
	const want = "port 7421 of this computer is in use, perhaps by another memql-owner that waits for a touch; end it, then run this command again"
	if _, err := b.signIn(t.Context(), id, io.Discard); err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	b.listen = func(string, string) (net.Listener, error) { return nil, errors.New("not allowed here") }
	if _, err := b.signIn(t.Context(), id, io.Discard); err == nil || err.Error() != "could not wait for the browser at 127.0.0.1:7421: not allowed here" {
		t.Errorf("another reason: got %v", err)
	}
}

// The tool asks for the page itself before it opens a browser. A page that is
// not there is no reason to send anybody to it, or to have them wait.
func TestNoBrowserOpensWithoutAPage(t *testing.T) {
	const notYet = "this instance cannot sign a tool in with a touch yet: its sign-in service has no page for memql-owner "
	const later = "the sign-in page could not be opened just now "
	answers := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://identity.other.test/")
			w.WriteHeader(status)
			io.WriteString(w, "<p>fixture</p>")
		}
	}
	for status, want := range map[int]string{
		http.StatusNotFound:            notYet + "(HTTP 404)",
		http.StatusBadRequest:          notYet + "(HTTP 400)",
		http.StatusInternalServerError: later + "(HTTP 500); try again",
		http.StatusBadGateway:          later + "(HTTP 502); try again",
		http.StatusTooManyRequests:     later + "(HTTP 429); try again",
		http.StatusFound:               "the sign-in page answered HTTP 302",
		http.StatusForbidden:           "the sign-in page answered HTTP 403",
	} {
		f := newFakeIdentity(t, func(f *fakeIdentity) { f.instead["GET /authorize"] = answers(status) })
		d := newDesk(t, f)
		b := d.sits(func(*signInPage) {})
		b.open = func(context.Context, string) error { t.Errorf("HTTP %d: the browser was opened", status); return nil }
		_, notes, err := d.signs(t.Context(), b)
		if err == nil || err.Error() != want || notes != "" {
			t.Errorf("HTTP %d: got %v, and it said %q; want %s", status, err, notes, want)
		}
	}
	d := newDesk(t, newFakeIdentity(t))
	d.f.address = "127.0.0.1:1"
	b := d.sits(func(*signInPage) {})
	b.open = func(context.Context, string) error { t.Error("the browser was opened"); return nil }
	const gone = "the sign-in page cannot be reached: dial tcp 127.0.0.1:1: connect: connection refused"
	if _, _, err := d.signs(t.Context(), b); err == nil || err.Error() != gone {
		t.Errorf("a service that is not there: got %v, want %s", err, gone)
	}
}

// The code and the secret that goes with it travel to the service, so its
// address is one that keeps them, or one on this computer.
func TestATouchNeedsAnAddressThatKeepsTheCode(t *testing.T) {
	reached := errors.New("as far as the listener")
	b := browser{listen: func(string, string) (net.Listener, error) { return nil, reached }}
	for origin, kept := range map[string]bool{
		"https://identity.example.test":  true,
		"http://localhost:8085":          true,
		"http://identity.localhost:8085": true,
		"http://127.0.0.1:8085":          true,
		"http://[::1]:8085":              true,
		"http://identity.example.test":   false,
		"http://192.0.2.7:8085":          false,
		"http://localhost.example.test":  false,
		"ftp://localhost":                false,
	} {
		_, err := b.signIn(t.Context(), Identity{Origin: origin, HTTP: http.DefaultClient}, io.Discard)
		if errors.Is(err, reached) != kept {
			t.Errorf("%s: %v", origin, err)
		}
		if !kept && (err == nil || err.Error() != "the sign-in address must start with https://") {
			t.Errorf("%s: got %v", origin, err)
		}
	}
}

// A browser that does not open is no failure: the person has the address. Nor
// is one that never comes for the last page, which the tool does not wait for
// long.
func TestTheSignInNeedsNoBrowserThatObeys(t *testing.T) {
	f := newFakeIdentity(t)
	d := newDesk(t, f)
	b := d.sits(nil)
	b.open = func(_ context.Context, address string) error {
		go func() { // the person, with the address from the screen
			defer close(d.done)
			p := d.opens(address)
			p.asks(http.MethodPost, operatorRedirect, "application/x-www-form-urlencoded", strings.NewReader(p.touches().Encode()))
		}()
		return errors.New("no browser here")
	}
	started := time.Now()
	mine, notes, err := d.signs(t.Context(), b)
	d.isDone()
	if err != nil || mine.access != tok {
		t.Errorf("the sign-in gave %+v, %v", mine, err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
	if !strings.Contains(notes, "If your browser does not open") {
		t.Errorf("the person was told %q", notes)
	}
}

// The tool listens for the answer while the browser is still being opened: the
// program that opens it may take long, or never come back.
func TestTheToolDoesNotWaitForTheBrowserToOpen(t *testing.T) {
	d := newDesk(t, newFakeIdentity(t))
	b := d.sits(func(p *signInPage) { p.sends(p.touches()) })
	opens := b.open
	b.open = func(ctx context.Context, address string) error {
		go opens(ctx, address)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if mine, _, err := d.signs(ctx, b); err != nil || mine.access != tok {
		t.Errorf("the sign-in gave %+v, %v", mine, err)
	}
	d.isDone()
}

// The tool goes on, and closes its connections, as soon as the browser has the
// last page. So the page is sent whole before that, and says how long it is:
// nothing that comes after it is needed.
func TestTheLastPageIsWholeBeforeTheToolCloses(t *testing.T) {
	c := &callback{answers: make(chan answer, 1), seen: make(chan struct{})}
	c.take(answer{code: "a-code"})
	over := make(chan struct{})
	tool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.ServeHTTP(w, r)
		<-over // the server would send the rest now
	}))
	defer tool.Close()
	defer close(over)
	go func() {
		<-c.seen
		tool.CloseClientConnections()
	}()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tool.URL+"/done", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = operatorHost
	got, err := tool.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	if page, err := io.ReadAll(got.Body); err != nil || !strings.HasSuffix(string(page), "<p>"+lastPage+"</p>\n</html>\n") {
		t.Errorf("the browser got %q, %v", page, err)
	}
}

// The tool's pages load nothing, stay in no cache and tell nobody of
// themselves, whichever answer it is.
func TestTheToolsPagesKeepToThemselves(t *testing.T) {
	d := newDesk(t, newFakeIdentity(t))
	_, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
		answers := map[string]http.Header{}
		_, answers["a refusal"], _ = p.asks(http.MethodGet, "http://"+operatorHost+"/", "", nil)
		_, answers["the way on"], _ = p.asks(http.MethodGet, p.cancel, "", nil)
		_, answers["the last page"], _ = p.asks(http.MethodGet, "http://"+operatorHost+"/done", "", nil)
		for name, header := range answers {
			for field, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
				if got := header.Get(field); got != want {
					t.Errorf("%s: %s is %q", name, field, got)
				}
			}
			policy := header.Get("Content-Security-Policy")
			for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'"} {
				if !strings.Contains(policy, want) {
					t.Errorf("%s: the policy %q lacks %s", name, policy, want)
				}
			}
		}
	}))
	d.isDone()
	if err == nil {
		t.Error("a cancelled sign-in succeeded")
	}
}

// With the sign-in over the tool holds no connection either: browsers open some
// that they do not use yet.
func TestNoConnectionOutlivesTheSignIn(t *testing.T) {
	d := newDesk(t, newFakeIdentity(t))
	var early net.Conn
	_, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) {
		var err error
		if early, err = net.Dial("tcp", d.tool); err != nil {
			t.Error(err)
		}
		p.sends(p.touches())
	}))
	d.isDone()
	if err != nil || early == nil {
		t.Fatal(err)
	}
	defer early.Close()
	early.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := early.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a connection from before is still open: %v", err)
	}
}

// The exchange that follows a touch can fail like any other, and says so. A code
// works for a minute, and a person can take longer to have their browser bring it.
// So one that the service does not take came too late, and they hear that and what
// to do. A saved passkey's code never waits for anybody.
func TestACodeTheServiceDoesNotTakeIsAnError(t *testing.T) {
	const late = "the browser's answer came more than a minute after the touch: /oauth/token: HTTP 400 (invalid_grant); run this command again"
	for want, says := range map[string]struct {
		status int
		code   string
	}{
		late:                                     {http.StatusBadRequest, "invalid_grant"},
		"/oauth/token: HTTP 400 (access_denied)": {http.StatusBadRequest, "access_denied"},
		"/oauth/token: HTTP 500 (internal_error)" + maySignOut: {http.StatusInternalServerError, "internal_error"},
	} {
		f := newFakeIdentity(t, func(f *fakeIdentity) {
			f.instead["POST /oauth/token"] = func(w http.ResponseWriter, _ *http.Request) { codeError(w, says.status, says.code) }
		})
		d := newDesk(t, f)
		_, _, err := d.signs(t.Context(), d.sits(func(p *signInPage) { p.sends(p.touches()) }))
		d.isDone()
		if err == nil || err.Error() != want {
			t.Errorf("after a touch: got %v, want %s", err, want)
		}
	}
	f := newFakeIdentity(t, func(f *fakeIdentity) { f.failToken = true })
	_, err := f.client().SignIn(t.Context(), registered(t, f), f.countSaves)
	if want := "/oauth/token: HTTP 400 (invalid_grant)"; err == nil || err.Error() != want {
		t.Errorf("with a saved passkey: got %v, want %s", err, want)
	}
}
