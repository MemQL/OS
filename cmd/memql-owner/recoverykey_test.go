package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
)

const testRecoveryKey = "mql_rec_test-only-not-a-real-key"

func TestRecoveryKeyRotatesWithTheSavedPasskey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	var tokens []string
	rotate := func(_ context.Context, token string) (string, error) {
		tokens = append(tokens, token)
		return testRecoveryKey, nil
	}
	var out strings.Builder
	if err := ownerRecoveryKey(context.Background(), f.signer(t, keyPath), rotate, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "\n"+testRecoveryKey+"\n") {
		t.Errorf("printed %q, want the new key on its own line", out.String())
	}
	if len(tokens) != 1 || tokens[0] != tok {
		t.Errorf("the rotation ran with %q, want once with the new sign-in's token", tokens)
	}
}

// A new key that comes with an error is live and not shown again.
func TestRecoveryKeyIsPrintedEvenWithAnError(t *testing.T) {
	f := newFakeIdentity(t)
	failed := errors.New("the new key is live, but")
	for _, key := range []string{testRecoveryKey, ""} {
		var out strings.Builder
		err := ownerRecoveryKey(context.Background(), f.signer(t, savedPasskey(t, f)), func(context.Context, string) (string, error) {
			return key, failed
		}, &out)
		if err != failed {
			t.Errorf("key %q: got %v, want the API's error", key, err)
		}
		if printed := strings.Contains(out.String(), testRecoveryKey); printed != (key != "") || (key == "" && out.Len() != 0) {
			t.Errorf("key %q: printed %q", key, out.String())
		}
	}
}

func TestRecoveryKeyNeedsASignIn(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := brokenKey(t)
	ran := false
	err := ownerRecoveryKey(context.Background(), f.signer(t, keyPath), func(context.Context, string) (string, error) {
		ran = true
		return testRecoveryKey, nil
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), keyPath) {
		t.Fatalf("got %v, want an error naming %s", err, keyPath)
	}
	if ran {
		t.Error("the rotation ran without a sign-in")
	}
}

// An empty user id is the engine's "the cluster's one owner"; with several
// owners the engine refuses rather than picking one.
func TestRecoveryKeyAsksTheAPIToRotateTheOwnersKey(t *testing.T) {
	r := rotateMessage().GetIdentityAdmin().GetRotateRecoveryKey()
	if r == nil {
		t.Fatalf("the message is %T, want an identity-admin recovery key rotation", rotateMessage().GetPayload())
	}
	if r.GetUserId() != "" {
		t.Errorf("the rotation names user %q, want the cluster's one owner", r.GetUserId())
	}
}

func TestRecoveryKeyResultNeedsTheAPIsKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *memqlv1.IdentityAdminResult
		want string
	}{
		{"no result", nil, "no answer"},
		{"refused", &memqlv1.IdentityAdminResult{ErrorCode: 7, ErrorMessage: "identity admin: rotating the recovery key requires the owner or admin role"}, "requires the owner"},
		{"no key", &memqlv1.IdentityAdminResult{Ok: true}, "sent no key"},
	} {
		if key, err := rotateResult(tc.r); err == nil || !strings.Contains(err.Error(), tc.want) || key != "" {
			t.Errorf("%s: got %q, %v; want no key and an error with %q", tc.name, key, err, tc.want)
		}
	}
	if key, err := rotateResult(&memqlv1.IdentityAdminResult{Ok: true, RecoveryKey: testRecoveryKey}); err != nil || key != testRecoveryKey {
		t.Errorf("got %q, %v; want the new key", key, err)
	}
}

// The engine makes the new key live before it retires the old one, and when
// the retiring fails it still returns the new key: it is live and is not
// shown again, so it has to reach the owner along with the error.
func TestRecoveryKeyIsShownEvenWhenTheOldOneWasNotRetired(t *testing.T) {
	key, err := rotateResult(&memqlv1.IdentityAdminResult{ErrorCode: 13, ErrorMessage: "retire previous key", RecoveryKey: testRecoveryKey})
	if key != testRecoveryKey || err == nil || !strings.Contains(err.Error(), "old key") {
		t.Fatalf("got %q, %v; want the new key and an error about the old one", key, err)
	}
}

func TestRecoveryKeyIsPrintedOnItsOwnLine(t *testing.T) {
	var out strings.Builder
	showRecoveryKey(&out, testRecoveryKey)
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || lines[1] != testRecoveryKey || !strings.Contains(lines[0], "shown once") {
		t.Errorf("printed %q, want a heading saying it is shown once, then the key alone", out.String())
	}
}
