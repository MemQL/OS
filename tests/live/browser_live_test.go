//go:build live

package live

// browser_live_test.go -- people in front of the instance's own pages: one headless Chromium, with a
// window of its own for each of them and a virtual passkey device in it. It reaches the nodes by the
// names that people use, through a proxy that ends TLS as the one of a hosted instance does.

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type browser struct {
	to      io.Writer
	mu      sync.Mutex
	asked   int
	waiting map[int]chan browserAnswer
	front   atomic.Pointer[string] // a page that answers at / of the page's host in the place of its node
}

type browserAnswer struct {
	Result json.RawMessage
	Error  *struct{ Message string }
}

// startBrowser starts Chromium for the hosts, each with the address of the node behind it. page is the
// host that the front page of the browser is for.
func startBrowser(t *testing.T, ctx context.Context, page string, hosts map[string]string) *browser {
	t.Helper()
	b := &browser{waiting: map[int]chan browserAnswer{}}
	var visitor atomic.Uint32
	to := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: "http", Host: hosts[r.In.Host]})
		r.Out.Host = r.In.Host
		r.Out.Header.Set("X-Forwarded-Proto", "https")
		// How often one address may ask is no matter of these pages.
		n := visitor.Add(1)
		r.Out.Header.Set("X-Forwarded-For", fmt.Sprintf("10.0.%d.%d", n>>8&255, n&255))
	}}
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if front := b.front.Load(); front != nil && r.Host == page && r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, *front)
			return
		}
		to.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)

	in, send, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	receive, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(ctx)
	// A window behind others stays one that is seen, for only such a window asks for a passkey.
	cmd := exec.CommandContext(ctx, chromium(t), "--headless", "--disable-backgrounding-occluded-windows", "--no-first-run", "--disable-background-networking", "--disable-component-update",
		"--remote-debugging-pipe", "--user-data-dir="+t.TempDir(), "--ignore-certificate-errors",
		"--host-resolver-rules=MAP * "+proxy.Listener.Addr().String(), "about:blank")
	cmd.ExtraFiles = []*os.File{in, out} // 3 and 4, where Chromium reads and answers
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the browser: %v", err)
	}
	in.Close()
	out.Close()
	t.Cleanup(func() { stop(); _ = cmd.Wait(); send.Close(); receive.Close() })

	b.to = send
	go func() {
		for lines := bufio.NewReader(receive); ; {
			line, err := lines.ReadBytes(0)
			if err != nil {
				return
			}
			var said struct {
				ID int
				browserAnswer
			}
			if json.Unmarshal(line[:len(line)-1], &said) != nil || said.ID == 0 {
				continue
			}
			b.mu.Lock()
			answer := b.waiting[said.ID]
			delete(b.waiting, said.ID)
			b.mu.Unlock()
			if answer != nil {
				answer <- said.browserAnswer
			}
		}
	}()
	return b
}

// chromium is the browser that BROWSER names, or the one that is installed.
func chromium(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("BROWSER"); path != "" {
		return path
	}
	for _, name := range []string{"chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	if found, _ := filepath.Glob("/Applications/*Chrome.app/Contents/MacOS/*Chrome"); len(found) > 0 {
		return found[0]
	}
	t.Fatal("set BROWSER to a Chromium executable")
	return ""
}

// call has the browser do something, in a window or with none, and reads into what it answers.
func (b *browser) call(window, method string, params map[string]any, into any) error {
	answer := make(chan browserAnswer, 1)
	b.mu.Lock()
	b.asked++
	id := b.asked
	b.waiting[id] = answer
	request := map[string]any{"id": id, "method": method, "params": params}
	if window != "" {
		request["sessionId"] = window
	}
	line, err := json.Marshal(request)
	if err == nil {
		_, err = b.to.Write(append(line, 0))
	}
	b.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case said := <-answer:
		if said.Error != nil {
			return errors.New(said.Error.Message)
		}
		if into == nil {
			return nil
		}
		return json.Unmarshal(said.Result, into)
	case <-time.After(20 * time.Second):
		return errors.New("the browser does not answer")
	}
}

// inFront is somebody in front of the pages. What they do fails the test when it can't be done.
type inFront struct {
	t      *testing.T
	b      *browser
	name   string
	window string
	device string
}

// person opens a window with nothing in it but the passkey of p, or an empty device where p is nil.
// Whoever opens it has seen the welcome.
func (b *browser) person(t *testing.T, name string, p *livePerson, rp string) *inFront {
	t.Helper()
	is := &inFront{t: t, b: b, name: name}
	var made struct{ BrowserContextID, TargetID, SessionID, AuthenticatorID string }
	is.must("Target.createBrowserContext", nil, &made)
	is.must("Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": made.BrowserContextID}, &made)
	is.must("Target.attachToTarget", map[string]any{"targetId": made.TargetID, "flatten": true}, &made)
	is.window = made.SessionID
	is.must("Page.enable", nil, nil)
	is.must("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": `try { localStorage.setItem("memql.interface.welcome", "seen") } catch {}`}, nil)
	is.must("WebAuthn.enable", nil, nil)
	is.must("WebAuthn.addVirtualAuthenticator", map[string]any{"options": map[string]any{"protocol": "ctap2", "transport": "internal",
		"hasResidentKey": true, "hasUserVerification": true, "isUserVerified": true, "automaticPresenceSimulation": true,
		"defaultBackupEligibility": true, "defaultBackupState": true}}, &made)
	is.device = made.AuthenticatorID
	if p != nil {
		key, err := x509.MarshalPKCS8PrivateKey(p.passkey.key)
		if err != nil {
			t.Fatal(err)
		}
		is.must("WebAuthn.addCredential", map[string]any{"authenticatorId": is.device, "credential": map[string]any{
			"credentialId": base64.StdEncoding.EncodeToString(p.passkey.credentialID), "isResidentCredential": true, "rpId": rp,
			"privateKey": base64.StdEncoding.EncodeToString(key), "userHandle": base64.StdEncoding.EncodeToString([]byte(p.handle)),
			"signCount": p.passkey.signCount + 1, "backupEligibility": true, "backupState": true}}, nil)
	}
	return is
}

func (p *inFront) must(method string, params map[string]any, into any) {
	p.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if err := p.b.call(p.window, method, params, into); err != nil {
		p.t.Fatalf("%s: %s: %v", p.name, method, err)
	}
}

// takesACopyOf puts the passkeys of somebody's device on this one.
func (p *inFront) takesACopyOf(other *inFront) {
	p.t.Helper()
	var on struct{ Credentials []map[string]any }
	other.must("WebAuthn.getCredentials", map[string]any{"authenticatorId": other.device}, &on)
	if len(on.Credentials) == 0 {
		p.t.Fatalf("%s has no passkey to copy", other.name)
	}
	for _, credential := range on.Credentials {
		p.must("WebAuthn.addCredential", map[string]any{"authenticatorId": p.device, "credential": credential}, nil)
	}
}

// losesTheDevice takes the passkeys and the session.
func (p *inFront) losesTheDevice() {
	p.t.Helper()
	p.must("Network.clearBrowserCookies", nil, nil)
	p.must("WebAuthn.clearCredentials", map[string]any{"authenticatorId": p.device}, nil)
}

// opens loads an address anew. What it held behind the # is not said, for it may let somebody in.
func (p *inFront) opens(address string) {
	p.t.Helper()
	p.must("Page.navigate", map[string]any{"url": "about:blank"}, nil)
	var went struct{ ErrorText string }
	if p.must("Page.navigate", map[string]any{"url": address}, &went); went.ErrorText != "" {
		page, _, _ := strings.Cut(address, "#")
		p.t.Fatalf("%s: %s does not open: %s", p.name, page, went.ErrorText)
	}
}

// js is what an expression comes to on the page, as text. While a page loads it is "".
func (p *inFront) js(expression string, args ...any) string {
	for i, arg := range args {
		quoted, _ := json.Marshal(arg)
		args[i] = string(quoted)
	}
	var out struct {
		Result struct{ Value any }
	}
	err := p.b.call(p.window, "Runtime.evaluate", map[string]any{"expression": fmt.Sprintf(expression, args...), "returnByValue": true, "userGesture": true}, &out)
	if err != nil || out.Result.Value == nil {
		return ""
	}
	return fmt.Sprint(out.Result.Value)
}

// until waits for something to be so on the page.
func (p *inFront) until(what string, so func() bool) {
	p.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if so() {
			return
		}
	}
	p.t.Fatalf("%s: %s never came. The page is at %q and says\n%s", p.name, what, p.step(), p.says())
}

func (p *inFront) step() string { return p.js(`document.getElementById("app")?.dataset.step`) }
func (p *inFront) says() string { return p.js(`document.getElementById("app")?.innerText`) }

// at waits for a step of the page, which has to say these words.
func (p *inFront) at(step string, words ...string) {
	p.t.Helper()
	p.until("the step "+step, func() bool { return p.step() == step })
	for _, one := range words {
		p.until(fmt.Sprintf("%q", one), func() bool { return strings.Contains(p.says(), one) })
	}
}

// refused waits for a step with a refusal that is read out at once and says these words.
func (p *inFront) refused(step, words string) {
	p.t.Helper()
	p.at(step)
	p.until(fmt.Sprintf("the refusal %q", words), func() bool {
		return strings.Contains(p.js(`document.querySelector('.mi-notice[role="alert"]')?.innerText`), words)
	})
}

// aMoment is longer than a page waits after a change before it takes a press (PAUSE_MS of flow/gate.ts).
const aMoment = 700 * time.Millisecond

// press presses a button once it can be pressed, as a person does who has read the step.
func (p *inFront) press(button string) {
	p.t.Helper()
	time.Sleep(aMoment)
	p.until(button, func() bool {
		return p.js(`(() => { const b = document.querySelector(%s); if (!b || b.disabled || b.ariaDisabled === "true") return ""; b.click(); return "yes" })()`, button) == "yes"
	})
}

func (p *inFront) does(action string) {
	p.t.Helper()
	p.press(`[data-action="` + action + `"]`)
}

// goes does an action and waits for the step that it leads to.
func (p *inFront) goes(action, step string, words ...string) {
	p.t.Helper()
	p.does(action)
	p.at(step, words...)
}

// picks presses the button beside somebody or something on the page's list.
func (p *inFront) picks(label string) {
	p.t.Helper()
	time.Sleep(aMoment)
	p.until("the button of "+label, func() bool {
		return p.js(`(() => { const li = [...document.querySelectorAll("li[data-item]")].find((li) => li.innerText.split("\n")[0].trim() === %s);
			const b = li?.querySelector("[data-item-action]"); if (!b || b.disabled) return ""; b.click(); return "yes" })()`, label) == "yes"
	})
}

func (p *inFront) types(field, text string) {
	p.t.Helper()
	p.until("the field "+field, func() bool {
		return p.js(`(() => { const i = document.querySelector("input[name=" + %s + "]"); if (!i) return ""; i.value = %s; i.dispatchEvent(new Event("input", { bubbles: true })); return "yes" })()`, field, text) == "yes"
	})
}

func (p *inFront) chooses(field, option string) {
	p.t.Helper()
	p.press(`input[name="` + field + `"][value="` + option + `"]`)
}

// signsIn touches the passkey on the sign-in page.
func (p *inFront) signsIn() {
	p.t.Helper()
	p.press(`[data-does="passkeySignIn"]`)
}
