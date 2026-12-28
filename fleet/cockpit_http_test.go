package fleet

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/cockpit"
)

// Whoever types the command where nothing can be added reads why. They do not
// get a 404, which the shell would pass over in silence.
func TestTheCommandSaysWhyNothingIsAdded(t *testing.T) {
	const origin = "https://os.example.test"
	get := func(p *provider, program []byte, path string) *httptest.ResponseRecorder {
		handler, err := p.handOut(origin, program)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", origin+path, nil))
		return w
	}
	program := []byte("a program")
	for _, c := range []struct {
		program []byte
		noPage  bool
		why     string
	}{{program, true, notSwitchedOn}, {nil, false, noCockpit}} {
		p, _, _ := withAYard(t)
		p.noPage = func(context.Context) bool { return c.noPage }
		p.noProgram = func(context.Context) bool { return c.program == nil }
		w := get(p, c.program, cockpit.Path)
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Header())
		}
		cmd := exec.Command("/bin/sh")
		cmd.Stdin, cmd.Env = w.Body, []string{"HOME=" + t.TempDir()}
		var said, out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &said
		if err := cmd.Run(); err == nil || said.String() != c.why+" Nothing was installed.\n" || out.Len() != 0 {
			t.Errorf("%v: %q %q", err, said.String(), out.String())
		}
		if w := get(p, c.program, cockpit.Path+"/program"); w.Code != 404 {
			t.Error("a program is handed out", w.Code)
		}
	}
	p, _, _ := withAYard(t)
	handsOut(p)
	if w := get(p, program, cockpit.Path); w.Code != 200 || !strings.Contains(w.Body.String(), "origin='"+origin+"'") {
		t.Error("the script", w.Code)
	}
	if w := get(p, program, cockpit.Path+"/program"); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), program) {
		t.Error("the program", w.Code)
	}
}

// The program is a few megabytes, and anybody can ask for it. A visitor gets it
// often enough for an office, and not without end.
func TestTheProgramIsHandedOutWithALimit(t *testing.T) {
	const origin = "https://os.example.test"
	p, _, _ := withAYard(t)
	handsOut(p)
	handler, err := p.handOut(origin, []byte("a program"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path, through string) int {
		r := httptest.NewRequest("GET", origin+path, nil)
		r.Header.Set("X-Forwarded-For", through)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for i := range programsPerMinute {
		if code := get(cockpit.Path+"/program", "203.0.113.7"); code != 200 {
			t.Fatal(i, code)
		}
	}
	if code := get(cockpit.Path+"/program", "203.0.113.7"); code != 429 {
		t.Error("one more", code)
	}
	if code := get(cockpit.Path+"/program", "198.51.100.4"); code != 200 {
		t.Error("another visitor", code)
	}
	if code := get(cockpit.Path, "203.0.113.7"); code != 200 {
		t.Error("the script", code)
	}
}

// Only the sites node hands Cockpit out, so the others go by what it has written.
// The API node of a company with an app of its own is built apart from it, and then
// it has no Cockpit inside, whatever the sites node has.
func TestTheNodeThatHandsItOutDecides(t *testing.T) {
	p, y, _ := withAYard(t)
	p.noProgram = p.cockpitMissing // as every node but the sites node has it
	expect := func(what string, command, why any) {
		t.Helper()
		if got := status(t, p); got["command"] != command || got["why"] != why {
			t.Errorf("%s: %v", what, got)
		}
	}
	// Before the sites node has started, or while an older one is there. The script
	// itself says why, should there be none.
	expect("nothing is written yet", theCommand, nil)
	for _, included := range []bool{false, true, false} {
		if err := p.writeCockpit(t.Context(), included); err != nil {
			t.Fatal(err)
		}
		if included {
			expect("the sites node has one", theCommand, nil)
		} else {
			expect("the sites node has none", nil, noCockpit)
		}
	}
	// A moment's silence switches nothing off.
	y.fails = "SELECT included FROM fleet_cockpit"
	expect("the storage is away", theCommand, nil)
}

// Only the sign-in node knows whether it has the page. A node that cannot ask it
// goes by what it heard last, and else by the page being there: a moment's
// silence switches nothing off.
func TestWhetherTheSignInNodeHasThePage(t *testing.T) {
	status, asked := 0, 0
	signIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/assistant/static/approve.js" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error(r.URL.Path, r.Header)
		}
		w.WriteHeader(status)
	}))
	defer signIn.Close()
	now := readAt
	page := &approvalPage{signIn: signIn.URL + "/", now: func() time.Time { return now }}
	expect := func(what string, missing bool, requests int) {
		t.Helper()
		if got := page.missing(t.Context()); got != missing || asked != requests {
			t.Errorf("%s: missing is %v after %d requests, want %v after %d", what, got, asked, missing, requests)
		}
	}
	status = 503
	expect("nothing heard yet", false, 1)
	expect("and not asked again at once", false, 1)
	now, status = now.Add(10*time.Second), 404
	expect("off", true, 2)
	now, status = now.Add(59*time.Second), 200
	expect("within the minute", true, 2)
	now, status = now.Add(time.Second), 500
	expect("silent, as it was", true, 3)
	now, status = now.Add(10*time.Second), 200
	expect("on", false, 4)
	// A caller who hangs up does not make it unknown for the others.
	now, status = now.Add(time.Minute), 404
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if !page.missing(gone) {
		t.Error("a caller who left decided")
	}
	// And a node that is gone altogether changes nothing.
	signIn.Close()
	now = now.Add(time.Minute)
	expect("away", true, 5)
}
