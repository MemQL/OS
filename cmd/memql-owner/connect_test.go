package main

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity/verifier"

	pages "github.com/MemQL/OS/interface/identity"
)

// madeUpAPI ends every stream with the refusal, as the API does for a sign-in
// that does not stand. Without one it says hello and answers a sign-out.
type madeUpAPI struct {
	memqlv1.UnimplementedMemqlServiceServer
	refusal error
}

func (a madeUpAPI) Stream(stream memqlv1.MemqlService_StreamServer) error {
	for {
		asked, err := stream.Recv()
		if err != nil {
			return err
		}
		if a.refusal != nil {
			return a.refusal
		}
		answer := &memqlv1.MemqlServerMessage{CorrelateTo: asked.GetMessageId()}
		if asked.GetClientHello() != nil {
			answer.Payload = &memqlv1.MemqlServerMessage_ServerHello{ServerHello: &memqlv1.ServerHello{}}
		} else {
			answer.Payload = &memqlv1.MemqlServerMessage_RevokeAllSessionsResult{
				RevokeAllSessionsResult: &memqlv1.RevokeAllSessionsResult{Success: true, RevokedCount: 3}}
		}
		if err := stream.Send(answer); err != nil {
			return err
		}
	}
}

// startAPI starts such an API and returns its address.
func startAPI(t *testing.T, refusal error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	memqlv1.RegisterMemqlServiceServer(server, madeUpAPI{refusal: refusal})
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	return "http://" + listener.Addr().String()
}

// A command that the API lets in works over its connection.
func TestASignOutGoesOverTheConnection(t *testing.T) {
	if ended, err := apiSignOut(startAPI(t, nil))(t.Context(), "tok"); err != nil || ended != 3 {
		t.Errorf("ended %d sessions, %v, want 3", ended, err)
	}
}

// Somebody whose account the API refuses hears it from each command in the
// words of the pages. Every other failure names the address and nothing else.
func TestEachCommandSaysThatTheAccountIsRefused(t *testing.T) {
	commands := map[string]func(ctx context.Context, endpoint string) error{
		"recovery-key": func(ctx context.Context, endpoint string) error {
			_, err := apiRotateRecoveryKey(endpoint)(ctx, "tok")
			return err
		},
		"passkey-link": func(ctx context.Context, endpoint string) error {
			_, err := apiIssueLink(endpoint)(ctx, "tok")
			return err
		},
		"signout": func(ctx context.Context, endpoint string) error {
			_, err := apiSignOut(endpoint)(ctx, "tok")
			return err
		},
		"ticket": func(ctx context.Context, endpoint string) error {
			_, _, err := apiCaller(ctx, endpoint, "tok")
			return err
		},
	}
	inactive := startAPI(t, verifier.StandingStatus(verifier.ErrPersonInactive))
	ended := startAPI(t, verifier.StandingStatus(verifier.ErrSessionRevoked))
	broken := startAPI(t, status.Error(codes.Unavailable, "no upstream at 192.0.2.1"))
	for command, call := range commands {
		for endpoint, want := range map[string]string{
			inactive: "the API at " + inactive + " refused the sign-in (account_not_active). " + pages.Refusal("account_not_active"),
			ended:    "could not connect to the API at " + ended,
			broken:   "could not connect to the API at " + broken,
		} {
			if err := call(t.Context(), endpoint); err == nil || err.Error() != want {
				t.Errorf("%s: got %v, want %s", command, err, want)
			}
		}
	}
}
