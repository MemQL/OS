package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/sdk/go/client"
)

// The owner recovery key is the break-glass credential: it registers a new
// passkey for the owner when every passkey is lost. An install mints one and
// leaves it unclaimed, and the node program no longer has the in-pod
// `recovery-key claim` command that used to hand it over. The engine's
// signed-in route covers that case (identity admin, RotateRecoveryKey): it
// makes a new key, marks it claimed, retires the unclaimed one and returns the
// new key once. This command is that route, run by the signed-in owner.

// keyRotator asks the API for a new recovery key with an owner's token.
type keyRotator func(ctx context.Context, token string) (string, error)

// ownerRecoveryKey signs in with the saved passkey, rotates the owner's
// recovery key and prints the new one. A key that comes with an error is
// printed too: it is live and not shown again.
func ownerRecoveryKey(ctx context.Context, id Identity, keyPath string, rotate keyRotator, out io.Writer) error {
	token, err := signIn(ctx, id, keyPath)
	if err != nil {
		return err
	}
	key, err := rotate(ctx, token)
	if key != "" {
		showRecoveryKey(out, key)
	}
	return err
}

// rotateMessage names no user: the engine then rotates the key of the
// cluster's one owner, and refuses when there are several rather than pick.
func rotateMessage() *memqlv1.MemqlClientMessage {
	return &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{
		IdentityAdmin: &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_RotateRecoveryKey{
			RotateRecoveryKey: &memqlv1.RotateRecoveryKeyRequest{},
		}},
	}}
}

// rotateResult reads the API's answer. The engine creates the new key before
// it retires the old one, so a failure to retire still carries the new key,
// which is live and not shown again: it is returned with the error.
func rotateResult(r *memqlv1.IdentityAdminResult) (string, error) {
	if r == nil {
		return "", errors.New("the API gave no answer to the rotation")
	}
	key := r.GetRecoveryKey()
	if r.GetErrorCode() != 0 || !r.GetOk() {
		if key != "" {
			return key, fmt.Errorf("the new key is live, but the old key may still work (%s)", r.GetErrorMessage())
		}
		return "", fmt.Errorf("the API refused the rotation (code %d: %s)", r.GetErrorCode(), r.GetErrorMessage())
	}
	if key == "" {
		return "", errors.New("the API said the key was rotated but sent no key")
	}
	return key, nil
}

// showRecoveryKey prints the key alone on its own line, so it copies cleanly.
func showRecoveryKey(w io.Writer, key string) {
	fmt.Fprintln(w, "Owner recovery key (shown once; keep it in your password manager):")
	fmt.Fprintln(w, key)
}

// apiRotateRecoveryKey rotates the key through the API at endpoint.
func apiRotateRecoveryKey(endpoint string) keyRotator {
	return func(ctx context.Context, token string) (string, error) {
		dial, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		conn, err := client.Connect(dial, client.ConnectConfig{Endpoint: endpoint, Token: token})
		if err != nil {
			return "", errors.New("could not connect to the API at " + endpoint)
		}
		defer conn.Close()
		wait, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		reply, err := conn.Dispatcher().SendAndWait(wait, rotateMessage())
		if err != nil {
			// The rotation may have happened with the answer lost; running
			// the command again rotates again and retires that key too.
			return "", errors.New("the API did not answer the rotation; run the command again")
		}
		return rotateResult(reply.GetIdentityAdminResult())
	}
}
