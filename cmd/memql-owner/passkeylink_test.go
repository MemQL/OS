package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity/webauthn"
)

func TestLinkMessageNamesTheOwner(t *testing.T) {
	r := linkMessage("u1").GetIdentityAdmin().GetIssueEnrolmentLink()
	if r == nil {
		t.Fatalf("the message is %T, want an identity-admin enrolment link", linkMessage("u1").GetPayload())
	}
	if r.GetUserId() != "u1" || r.GetTtlSeconds() != 0 {
		t.Errorf("the link is for %q with ttl %d, want u1 with the engine's default", r.GetUserId(), r.GetTtlSeconds())
	}
}

func TestLinkResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *memqlv1.IdentityAdminResult
		want string
	}{
		{"no result", nil, "the API gave no answer"},
		{"refused", &memqlv1.IdentityAdminResult{ErrorCode: 7, ErrorMessage: "no"}, "the API refused to issue the link (code 7: no)"},
		{"no address", &memqlv1.IdentityAdminResult{Ok: true}, "the API said the link was issued but sent none"},
	} {
		if got, err := linkResult(tc.r); err == nil || err.Error() != tc.want || got != "" {
			t.Errorf("%s: got %q, %v; want no address and %q", tc.name, got, err, tc.want)
		}
	}
	const link = "https://identity.example.test/enroll?code=abc"
	if got, err := linkResult(&memqlv1.IdentityAdminResult{Ok: true, EnrolmentUrl: link}); err != nil || got != link {
		t.Errorf("got %q, %v; want the address", got, err)
	}
}

func TestShellAddress(t *testing.T) {
	const origin = "https://identity.example.test"
	got, err := shellAddress(origin, "https://identity.example.test/enroll?code=a%2Bb%2Fc%3D")
	if err != nil || got != "https://os.example.test/identity/enroll#code=a%2Bb%2Fc%3D" {
		t.Fatalf("got %q, %v; want the page's address with the code unchanged", got, err)
	}
	// The page reads the fragment as a form, so the code it reads back is the
	// one the API sent.
	page, _ := url.Parse(got)
	if form, _ := url.ParseQuery(page.EscapedFragment()); form.Get("code") != "a+b/c=" {
		t.Errorf("the page would read the code %q, want a+b/c=", form.Get("code"))
	}
	for _, bad := range []string{
		"http://identity.example.test/enroll?code=secret",
		"https://evil.example.test/enroll?code=secret",
		"https://identity.example.test/other?code=secret",
		"https://identity.example.test/enroll",
		"https://identity.example.test/enroll?code=",
		"https://identity.example.test/enroll?code=secret&code=again",
		"https://identity.example.test/enroll?code=secret&next=x",
		"https://identity.example.test/enroll?code=secret#x",
		"https://user@identity.example.test/enroll?code=secret",
		"://",
	} {
		got, err := shellAddress(origin, bad)
		if err == nil || got != "" {
			t.Errorf("%s: got %q, %v; want a refusal", bad, got, err)
			continue
		}
		host := "://"
		if u, perr := url.Parse(bad); perr == nil {
			host = u.Hostname()
		}
		if err.Error() != "the API returned an address this tool does not recognize" ||
			strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), host) {
			t.Errorf("%s: the refusal %q is not the one error, or repeats the address", bad, err)
		}
	}
	if got, err := shellAddress("https://api.example.test", "https://api.example.test/enroll?code=secret"); err == nil || got != "" {
		t.Errorf("an identity address with no page beside it: got %q, %v; want a refusal", got, err)
	}
}

// signInAsIdentityHost names the test sign-in node identity.localhost, so
// that the page's host can be derived from it as on a real instance.
func signInAsIdentityHost(t *testing.T) func(*fakeIdentity) {
	return func(f *fakeIdentity) {
		u, err := url.Parse(f.URL)
		if err != nil {
			t.Fatal(err)
		}
		f.URL = "http://" + net.JoinHostPort("identity.localhost", u.Port())
		if f.ceremony, err = webauthn.New(webauthn.Config{BaseURL: f.URL}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOwnerPasskeyLinkSignsInThenIssues(t *testing.T) {
	f := newFakeIdentity(t, signInAsIdentityHost(t))
	keyPath := savedPasskey(t, f)
	host := strings.TrimPrefix(f.URL, "http://")
	var tokens []string
	issue := func(_ context.Context, token string) (string, error) {
		tokens = append(tokens, token)
		return "https://" + host + "/enroll?code=a%2Bb", nil
	}
	got, err := ownerPasskeyLink(context.Background(), f.client(), keyPath, issue)
	want := "https://os." + strings.TrimPrefix(host, "identity.") + "/identity/enroll#code=a%2Bb"
	if err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	if len(tokens) != 1 || tokens[0] != "tok" {
		t.Errorf("the issuer ran with %q, want once with the new sign-in's token", tokens)
	}
}

func TestOwnerPasskeyLinkNeedsASavedKey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := keyIn(t)
	ran := false
	_, err := ownerPasskeyLink(context.Background(), f.client(), keyPath, func(context.Context, string) (string, error) {
		ran = true
		return "", nil
	})
	if err == nil || !strings.Contains(err.Error(), keyPath) {
		t.Fatalf("got %v, want an error naming %s", err, keyPath)
	}
	if ran {
		t.Error("the issuer ran without a sign-in")
	}
}

func TestSignedInIDReadsTheOwnersRow(t *testing.T) {
	if id, err := signedInID([]map[string]any{{"id": "owner-handle", "role": "owner"}}); err != nil || id != "owner-handle" {
		t.Errorf("got %q, %v; want the row's id", id, err)
	}
	for name, rows := range map[string][]map[string]any{
		"no row":   nil,
		"no id":    {{"role": "owner"}},
		"empty id": {{"id": ""}},
		"not text": {{"id": 7}},
		"two rows": {{"id": "a"}, {"id": "b"}},
	} {
		if id, err := signedInID(rows); err == nil || err.Error() != "the API did not say who is signed in" || id != "" {
			t.Errorf("%s: got %q, %v; want the API did not say who is signed in", name, id, err)
		}
	}
}

func TestShowPasskeyLink(t *testing.T) {
	const address = "https://os.example.test/identity/enroll#code=abc"
	var out strings.Builder
	showPasskeyLink(&out, address)
	want := "Open this address in the browser that should hold the passkey. It works once, for 15 minutes:\n" + address + "\n"
	if out.String() != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
}

func TestGivePasskeyLinkOpensTheBrowserWithoutPrinting(t *testing.T) {
	const address = "https://os.example.test/identity/enroll#code=secret"
	defer func(saved func(context.Context, string) error) { openInBrowser = saved }(openInBrowser)
	var opened []string
	openInBrowser = func(_ context.Context, a string) error {
		opened = append(opened, a)
		return nil
	}
	var out strings.Builder
	if err := givePasskeyLink(context.Background(), &out, address, true); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != address {
		t.Errorf("opened %q, want the address once", opened)
	}
	if out.String() != "Opened the page for adding a passkey in your browser. The link works once, for 15 minutes.\n" {
		t.Errorf("printed %q", out.String())
	}

	openInBrowser = func(context.Context, string) error { return errors.New("exit status 1: " + address) }
	out.Reset()
	err := givePasskeyLink(context.Background(), &out, address, true)
	if err == nil || err.Error() != "could not open the browser; run the command again without -open" {
		t.Errorf("got %v, want the advice to run without -open", err)
	}
	if out.String() != "" {
		t.Errorf("printed %q when the browser did not open, want nothing", out.String())
	}

	openInBrowser = func(context.Context, string) error {
		t.Error("the browser opened without -open")
		return nil
	}
	out.Reset()
	if err := givePasskeyLink(context.Background(), &out, address, false); err != nil || !strings.HasSuffix(out.String(), "\n"+address+"\n") {
		t.Errorf("without -open: %v, printed %q; want the address shown", err, out.String())
	}
}
