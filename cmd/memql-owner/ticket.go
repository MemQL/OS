package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/sdk/go/client"
)

// namedCaller runs one named operation on the API and returns its rows.
type namedCaller func(ctx context.Context, name, text string) ([]map[string]any, error)

// authorizeBrowser asks the API for the one-use ticket that lets the browser
// holding this challenge into the gated site at host. The ticket only
// works with that browser's challenge cookie, and only once.
func authorizeBrowser(ctx context.Context, call namedCaller, domain, siteID, host, challenge string) (string, error) {
	name, ok := strings.CutSuffix(host, "."+domain)
	name, sandbox := strings.CutPrefix(name, "test--")
	if !ok || !sandbox || name == "" || strings.Contains(name, ".") {
		return "", errors.New("-host must be the sandbox address, test--NAME." + domain)
	}
	if len(siteID) != 64 || strings.ContainsAny(siteID, ": \t\r\n") {
		return "", errors.New("-site must be the 64-character siteId from the sandbox page")
	}
	if len(challenge) != 64 || strings.ContainsAny(challenge, " \t\r\n") {
		return "", errors.New("-challenge must be the 64-character challenge from the sandbox page")
	}
	const op = "siteSandboxAuthorizeBrowser"
	text, err := parser.RenderCall("builtin "+op, map[string]any{"siteId": siteID, "hostname": host, "challenge": challenge})
	if err != nil {
		return "", errors.New("could not prepare the request")
	}
	rows, err := call(ctx, op, text)
	if err != nil {
		return "", err
	}
	if len(rows) != 1 {
		return "", errors.New("the API did not return one ticket")
	}
	ticket, _ := rows[0]["ticket"].(string)
	if len(ticket) != 64 {
		return "", errors.New("the API did not return a ticket")
	}
	return ticket, nil
}

// apiCaller connects to the API's gRPC address as the signed-in owner.
func apiCaller(ctx context.Context, endpoint, token string) (namedCaller, func(), error) {
	dial, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := client.Connect(dial, client.ConnectConfig{Endpoint: endpoint, Token: token})
	if err != nil {
		return nil, nil, errors.New("could not connect to the API at " + endpoint)
	}
	queries := client.NewQueryClient(conn.Dispatcher())
	call := func(ctx context.Context, name, text string) ([]map[string]any, error) {
		result, err := queries.ExecuteNamed(ctx, name, text)
		if err != nil {
			var refused *client.QueryError
			if errors.As(err, &refused) && refused.Reference != "" {
				return nil, errors.New("the API refused; reference " + refused.Reference)
			}
			return nil, errors.New("the API could not complete the request")
		}
		return result.Rows(), nil
	}
	return call, conn.Close, nil
}

// ownerTicket signs in with the saved passkey and returns a browser ticket.
func ownerTicket(ctx context.Context, id Identity, keyPath, siteID, host, challenge string) (string, error) {
	domain, err := instanceDomain(id.Origin)
	if err != nil {
		return "", err
	}
	endpoint, err := grpcEndpoint(id.Origin)
	if err != nil {
		return "", err
	}
	// Check the input before signing in, so a typo costs no sign-in.
	if _, err := authorizeBrowser(ctx, func(context.Context, string, string) ([]map[string]any, error) {
		return nil, errCheckedOnly
	}, domain, siteID, host, challenge); !errors.Is(err, errCheckedOnly) {
		return "", err
	}
	token, err := signIn(ctx, id, keyPath)
	if err != nil {
		return "", err
	}
	call, closeConn, err := apiCaller(ctx, endpoint, token)
	if err != nil {
		return "", err
	}
	defer closeConn()
	return authorizeBrowser(ctx, call, domain, siteID, host, challenge)
}

var errCheckedOnly = errors.New("input checked")
