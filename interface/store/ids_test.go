package store

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestRowIDs(t *testing.T) {
	const (
		account = "v1:accounts:account:self"
		name    = "identity/sign-in"
		user    = "v1:identity:user:u1"
	)
	version := strings.Repeat("a", 64)
	hex32 := regexp.MustCompile(`^[0-9a-f]{32}$`)
	for _, tc := range []struct{ got, want, prefix string }{
		{versionRowID(account, name, version), "v1:interface:interfaceVersion:0051adc1b672e94e235646000bebf04c", "v1:interface:interfaceVersion:"},
		{voteRowID(account, name, version, user), "v1:interface:interfaceVote:4a75cf6179d4e514420b52930a978217", "v1:interface:interfaceVote:"},
		{choiceRowID(account, name), "v1:interface:interfaceChoice:95c2b679948f7e97d6da3303e0a049c3", "v1:interface:interfaceChoice:"},
		{preferenceRowID(account, user), "v1:interface:interfacePreference:749e83625219d0bbbe26549ee6af8fc9", "v1:interface:interfacePreference:"},
		{ownChoiceRowID(account, user, name), "v1:interface:interfaceOwnChoice:f89c9b8f2da191f65760664d450418f4", "v1:interface:interfaceOwnChoice:"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %s, want %s", tc.got, tc.want)
		}
		if !strings.HasPrefix(tc.got, tc.prefix) || !hex32.MatchString(strings.TrimPrefix(tc.got, tc.prefix)) {
			t.Errorf("%s is not its concept's prefix and 32 lower-case hex", tc.got)
		}
	}
}

func TestAccountsInEitherForm(t *testing.T) {
	for _, raw := range []string{"self", "v1:accounts:account:self"} {
		if got, err := fullAccount(raw); err != nil || got != primaryAccount {
			t.Errorf("%q: %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", " ", "v1:identity:user:self", "a:b", "v1:accounts:account:", "v1:accounts:account:a:b"} {
		if _, err := fullAccount(raw); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%q: want a bad argument, got %v", raw, err)
		}
	}
}

func TestVersionIDForm(t *testing.T) {
	good := strings.Repeat("0123456789abcdef", 4)
	if !versionIDForm.MatchString(good) {
		t.Errorf("%s refused", good)
	}
	for _, bad := range []string{"", strings.ToUpper(good), good[:63], good + "0", strings.Repeat("g", 64)} {
		if versionIDForm.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
