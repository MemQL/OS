package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"

	"github.com/MemQL/Engine/sdk/go/client"

	pages "github.com/MemQL/OS/interface/identity"
)

// connect opens a connection to the API at endpoint as the person the token
// belongs to. When the API refuses that person's account, the error says why
// in the words of the pages. Any other error names the address and nothing
// else.
func connect(ctx context.Context, endpoint, token string) (*client.Connection, error) {
	dial, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := client.Connect(dial, client.ConnectConfig{Endpoint: endpoint, Token: token})
	if err == nil {
		return conn, nil
	}
	for _, detail := range status.Convert(err).Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok {
			if words := pages.Refusal(info.GetReason()); words != "" {
				return nil, fmt.Errorf("the API at %s refused the sign-in (%s). %s", endpoint, info.GetReason(), words)
			}
		}
	}
	return nil, errors.New("could not connect to the API at " + endpoint)
}
