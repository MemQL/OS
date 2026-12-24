package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/MemQL/Engine/sdk/go/client"

	pages "github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/internal/apistream"
)

// connect opens a connection to the API at endpoint, its web address, as the
// person the token belongs to. The function it returns ends the connection.
// When the API refuses that person's account, the error says why in the words
// of the pages. Any other error names the address and what the API answered.
func connect(ctx context.Context, endpoint, token string) (*client.Dispatcher, func(), error) {
	stream, err := apistream.Dial(ctx, endpoint, apistream.Options{Token: token})
	if err != nil {
		var refusal *apistream.Refusal
		if errors.As(err, &refusal) && refusal.Status < http.StatusInternalServerError {
			if words := pages.Refusal(refusal.Code); words != "" {
				return nil, nil, fmt.Errorf("the API at %s refused the sign-in (%s). %s", endpoint, refusal.Code, words)
			}
		}
		return nil, nil, fmt.Errorf("could not connect to the API at %s: %w", endpoint, err)
	}
	api := client.NewDispatcher(stream, nil)
	go api.Run()
	return api, func() { stream.CloseSend() }, nil
}
