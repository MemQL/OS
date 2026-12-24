package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestIdentityAddressMustBeHTTPSWithoutPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://identity.example.test":  "https://identity.example.test",
		"https://identity.example.test/": "https://identity.example.test",
		"HTTPS://Identity.EXAMPLE.test":  "https://identity.example.test",
		"http://example.test":            "",
		"https://example.test/path":      "",
		"https://user@example.test":      "",
		"https://example.test?x=1":       "",
		"https://example.test#x":         "",
		"example.test":                   "",
		"https://":                       "",
	} {
		got, err := identityOrigin(in)
		if want == "" {
			if err == nil {
				t.Errorf("accepted %q", in)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("identityOrigin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// Whoever runs the tool names the instance: no command falls back to one.
func TestEveryCommandNeedsTheInstancesAddress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{
		{"check"}, {"deploy", "list"}, {"ticket"}, {"signout"}, {"recovery-key"}, {"passkey-link"},
		{"deploy", "list", "-identity", "https://identity.example.test"}, // the address belongs before the command
	} {
		var refusal strings.Builder
		if code := run(args, io.Discard, &refusal); code != 2 || !strings.HasPrefix(refusal.String(), "-identity must be") {
			t.Errorf("%q: exit %d, %q; want it to ask for -identity", args, code, refusal.String())
		}
	}
}

// The API's address follows from the sign-in node's, so no command starts with
// one it does not follow from.
func TestEveryCommandNeedsAnAddressTheAPIsFollowsFrom(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{"check"}, {"deploy", "list"}, {"ticket"}, {"signout"}, {"recovery-key"}, {"passkey-link"}} {
		args = slices.Insert(args, 1, "-identity", "https://login.example.test")
		var refusal strings.Builder
		if code := run(args, io.Discard, &refusal); code != 2 || refusal.String() != "the identity address must be https://identity.DOMAIN\n" {
			t.Errorf("%q: exit %d, %q; want the address refused", args, code, refusal.String())
		}
	}
}

func TestUsageOffersEveryCommand(t *testing.T) {
	const want = `usage: memql-owner check -identity URL [-touch]
       memql-owner deploy -identity URL [-touch] OS-DEPLOY-COMMAND [OPTIONS]
       memql-owner ticket -identity URL [-touch] -site ID -host test--NAME.DOMAIN -challenge HEX
       memql-owner signout -identity URL [-touch]
       memql-owner recovery-key -identity URL [-touch]
       memql-owner passkey-link -identity URL [-touch] [-open]
URL is the instance's sign-in address, https://identity.DOMAIN.
The tool signs in with the passkey that is saved on this computer. Without one,
or with -touch, your browser opens and asks for a touch of a passkey it holds.
`
	for _, args := range [][]string{nil, {"claim"}, {"--help"},
		{"check", "someone"}, {"deploy", "-identity", "https://identity.example.test"},
		{"signout", "everything"}, {"recovery-key", "someone"}, {"passkey-link", "someone"},
	} {
		var out strings.Builder
		if code := run(args, io.Discard, &out); code != 2 || out.String() != want {
			t.Errorf("%q: exit %d, %q; want the usage", args, code, out.String())
		}
	}
}

// starts runs the tool as a person starts it, at a service with a real name,
// and at its address unless args have one. The test gives it a home folder.
func starts(t *testing.T, f *fakeIdentity, b browser, out, errOut io.Writer, args ...string) int {
	t.Helper()
	if !slices.Contains(args, "-identity") {
		args = append(args, "-identity", f.URL)
	}
	transport, own := http.DefaultTransport, thisBrowser
	http.DefaultTransport, thisBrowser = f, b
	defer func() { http.DefaultTransport, thisBrowser = transport, own }()
	return run(args, out, errOut)
}

// command starts the tool and returns what it printed.
func command(t *testing.T, f *fakeIdentity, b browser, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	code = starts(t, f, b, &o, &e, args...)
	return code, o.String(), e.String()
}

// saves keeps p where the tool looks for it, in a home folder of the test's.
func saves(t *testing.T, f *fakeIdentity, p *Passkey) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	origin, err := identityOrigin(f.URL)
	if err != nil {
		t.Fatal(err)
	}
	keyPath, err := KeyPath(origin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(keyPath); err != nil {
		t.Fatal(err)
	}
}

func TestACommandSignsInFromStartToEnd(t *testing.T) {
	const done = "Signed in as the owner.\n"
	f := newFakeIdentity(t, atARealName(t))
	t.Setenv("HOME", t.TempDir())
	touched := func(args ...string) {
		t.Helper()
		d := newDesk(t, f)
		code, out, errOut := command(t, f, d.sits(func(p *signInPage) { p.sends(p.touches()) }), args...)
		d.isDone()
		if code != 0 || out != done || !strings.HasSuffix(errOut, d.opened[0]+"\nSigned in: Example Owner (owner@example.test).\n") {
			t.Errorf("%q: exit %d, printed %q and %q", args, code, out, errOut)
		}
	}
	touched("check")
	saves(t, f, registered(t, f))
	if code, out, errOut := command(t, f, f.signer(t, "").browser, "check"); code != 0 || out != done || errOut != "" {
		t.Errorf("with a saved passkey: exit %d, printed %q and %q", code, out, errOut)
	}
	touched("check", "-touch")
	saves(t, f, newPasskey(t, f.URL))
	if code, out, errOut := command(t, f, f.signer(t, "").browser, "check"); code != 1 || out != "" || !strings.HasPrefix(errOut, "memql-owner: the instance refused the passkey saved at ") {
		t.Errorf("with a passkey the service does not know: exit %d, printed %q and %q", code, out, errOut)
	}
	if opened, standing := f.standing(); opened != 3 || standing != 0 {
		t.Errorf("%d of %d sessions stand", standing, opened)
	}
}

// An address in capitals is the same address. The tool has it in lower case, as
// browsers do, and finds a saved passkey by it. A person can type capitals. The
// service's settings can have them too: then its answer to a touch names it with
// them, and so does a passkey that was saved for it.
func TestTheAddressCanBeInCapitals(t *testing.T) {
	const capitals, done = "https://identity.Example.TEST", "Signed in as the owner.\n"
	for name, tc := range map[string]struct{ typed, settings string }{
		"the person types them":            {capitals, engineOrigin},
		"the service's settings have them": {engineOrigin, capitals},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIdentity(t, named(t, tc.settings), func(f *fakeIdentity) { f.namesItself = true })
			t.Setenv("HOME", t.TempDir())
			d := newDesk(t, f)
			if code, out, errOut := command(t, f, d.sits(func(p *signInPage) { p.sends(p.touches()) }), "check", "-identity", tc.typed); code != 0 || out != done {
				t.Errorf("with a touch: exit %d, printed %q and %q", code, out, errOut)
			}
			d.isDone()
			saves(t, f, registered(t, f))
			if code, out, errOut := command(t, f, f.signer(t, "").browser, "check", "-identity", tc.typed); code != 0 || out != done || errOut != "" {
				t.Errorf("with a saved passkey: exit %d, printed %q and %q", code, out, errOut)
			}
		})
	}
}

// A person stops the tool with a key, by closing the terminal, or by ending the
// program. Each time it stops in order.
func TestACommandIsInterrupted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		f := newFakeIdentity(t, atARealName(t))
		d := newDesk(t, f)
		code, out, errOut := command(t, f, d.sits(func(*signInPage) { syscall.Kill(syscall.Getpid(), signal) }), "check")
		d.isDone()
		if code != 1 || out != "" || !strings.HasSuffix(errOut, "\nmemql-owner: interrupted\n") {
			t.Errorf("%s: exit %d, printed %q and %q", signal, code, out, errOut)
		}
	}
}

// Whoever reads the tool's output can leave early, as head does. The tool ends
// its session even so.
func TestAReaderThatLeftDoesNotStopTheTool(t *testing.T) {
	const left = "MEMQL_OWNER_TEST_READER_LEFT"
	if os.Getenv(left) == "" {
		// The test starts itself once more, with nobody at the other end.
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		reader.Close()
		var errOut strings.Builder
		again := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
		again.Env, again.Stdout, again.Stderr = []string{left + "=1", "TMPDIR=" + t.TempDir()}, writer, &errOut
		if err := again.Run(); err != nil {
			t.Errorf("%v\n%s", err, &errOut)
		}
		return
	}
	f := newFakeIdentity(t, atARealName(t))
	saves(t, f, registered(t, f))
	code := starts(t, f, f.signer(t, "").browser, os.Stdout, os.Stderr, "check")
	if opened, standing := f.standing(); code != 0 || opened != 1 || standing != 0 {
		t.Fail()
		fmt.Fprintf(os.Stderr, "exit %d, and %d of %d sessions stand\n", code, standing, opened) // nobody reads what t says
	}
}
