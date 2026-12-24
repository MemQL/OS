package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
)

func TestSignOutEndsEverySessionWithTheSavedPasskey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	var tokens []string
	end := func(_ context.Context, token string) (int, error) {
		tokens = append(tokens, token)
		return 3, nil
	}
	n, err := ownerSignOut(context.Background(), f.signer(t, keyPath), end)
	if err != nil || n != 3 {
		t.Fatalf("got %d, %v; want 3 sessions ended", n, err)
	}
	if len(tokens) != 1 || tokens[0] != tok {
		t.Errorf("the sign-out ran with %q, want once with the new sign-in's token", tokens)
	}
}

func TestSignOutNeedsASignIn(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := brokenKey(t)
	ran := false
	_, err := ownerSignOut(context.Background(), f.signer(t, keyPath), func(context.Context, string) (int, error) {
		ran = true
		return 1, nil
	})
	if err == nil || !strings.Contains(err.Error(), keyPath) {
		t.Fatalf("got %v, want an error naming %s", err, keyPath)
	}
	if ran {
		t.Error("the sign-out ran without a sign-in")
	}
}

func TestSignOutReportsTheAPIsRefusal(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	refused := errors.New("the API refused the sign-out (unavailable)")
	n, err := ownerSignOut(context.Background(), f.signer(t, keyPath), func(context.Context, string) (int, error) {
		return 0, refused
	})
	if !errors.Is(err, refused) || n != 0 {
		t.Fatalf("got %d, %v; want the refusal", n, err)
	}
}

// Every session must end, not just the one this command opens: the sandbox
// pass in a browser rests on the session that asked for its ticket.
func TestSignOutAsksTheAPIToEndEverySession(t *testing.T) {
	msg := signOutMessage()
	if msg.GetRevokeAllSessions() == nil {
		t.Fatalf("the message is %T, want a cross-device sign-out", msg.GetPayload())
	}
}

func TestSignOutResultNeedsTheAPIsConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *memqlv1.RevokeAllSessionsResult
		want string
	}{
		{"no result", nil, "no sign-out result"},
		{"refused", &memqlv1.RevokeAllSessionsResult{ErrorCode: "unauthenticated", ErrorMessage: "caller has no resolved subject"}, "unauthenticated"},
		{"nothing ended", &memqlv1.RevokeAllSessionsResult{Success: true}, "ended no session"},
	} {
		if n, err := signOutResult(tc.r); err == nil || !strings.Contains(err.Error(), tc.want) || n != 0 {
			t.Errorf("%s: got %d, %v; want an error with %q", tc.name, n, err, tc.want)
		}
	}
	if n, err := signOutResult(&memqlv1.RevokeAllSessionsResult{Success: true, RevokedCount: 4}); err != nil || n != 4 {
		t.Errorf("got %d, %v; want 4 sessions ended", n, err)
	}
}
