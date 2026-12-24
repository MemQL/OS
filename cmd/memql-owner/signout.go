package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
)

// sessionEnder ends every session of the person a token belongs to and says
// how many it ended.
type sessionEnder func(ctx context.Context, token string) (int, error)

// ownerSignOut signs in, then ends every session the owner holds, the new one
// included. A browser's sandbox pass rests on the session that asked for its
// ticket, so this closes those passes too.
func ownerSignOut(ctx context.Context, who signer, end sessionEnder) (ended int, err error) {
	err = who.signedIn(ctx, func(mine *session) (err error) {
		ended, err = end(ctx, mine.access)
		return err
	})
	return ended, err
}

// signOutMessage is the API's cross-device sign-out: every session of the
// caller, not only the one the stream runs on.
func signOutMessage() *memqlv1.MemqlClientMessage {
	return &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_RevokeAllSessions{
		RevokeAllSessions: &memqlv1.RevokeAllSessionsMsg{},
	}}
}

// signOutResult reads the API's answer. Success with no session ended means
// the API did not end even the caller's own session, so it is not a sign-out.
func signOutResult(r *memqlv1.RevokeAllSessionsResult) (int, error) {
	if r == nil {
		return 0, errors.New("the API gave no sign-out result")
	}
	if !r.GetSuccess() {
		return 0, fmt.Errorf("the API refused the sign-out (%s: %s)", r.GetErrorCode(), r.GetErrorMessage())
	}
	if r.GetRevokedCount() < 1 {
		return 0, errors.New("the API ended no session, not even this one")
	}
	return int(r.GetRevokedCount()), nil
}

// apiSignOut ends the sessions through the API at endpoint.
func apiSignOut(endpoint string) sessionEnder {
	return func(ctx context.Context, token string) (int, error) {
		api, end, err := connect(ctx, endpoint, token)
		if err != nil {
			return 0, err
		}
		defer end()
		wait, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		reply, err := api.SendAndWait(wait, signOutMessage())
		if err != nil {
			return 0, errors.New("the API did not answer the sign-out")
		}
		return signOutResult(reply.GetRevokeAllSessionsResult())
	}
}
