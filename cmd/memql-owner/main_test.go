package main

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func TestIdentityAddressMustBeHTTPSWithoutPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://identity.example.test":  "https://identity.example.test",
		"https://identity.example.test/": "https://identity.example.test",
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
	const want = `usage: memql-owner check -identity URL
       memql-owner deploy -identity URL OS-DEPLOY-COMMAND [OPTIONS]
       memql-owner ticket -identity URL -site ID -host test--NAME.DOMAIN -challenge HEX
       memql-owner signout -identity URL
       memql-owner recovery-key -identity URL
       memql-owner passkey-link -identity URL [-open]
URL is the instance's sign-in address, https://identity.DOMAIN.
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
