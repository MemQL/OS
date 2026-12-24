package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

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

// apiOpener connects to the API with an owner's token. The function it returns
// ends the connection.
type apiOpener func(ctx context.Context, token string) (namedCaller, func(), error)

// apiAt connects to the API at endpoint.
func apiAt(endpoint string) apiOpener {
	return func(ctx context.Context, token string) (namedCaller, func(), error) {
		return apiCaller(ctx, endpoint, token)
	}
}

// apiCaller connects to the API at endpoint as the signed-in owner. The
// function it returns ends the connection.
func apiCaller(ctx context.Context, endpoint, token string) (namedCaller, func(), error) {
	api, end, err := connect(ctx, endpoint, token)
	if err != nil {
		return nil, nil, err
	}
	queries := client.NewQueryClient(api)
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
	return call, end, nil
}

// ownerTicket signs in and returns a browser ticket. The ticket, and the pass
// that a browser gets for it, are good while the session of who asked for the
// ticket stands. So that session stays when the tool has ended.
func ownerTicket(ctx context.Context, who signer, open apiOpener, siteID, host, challenge string) (ticket string, err error) {
	domain, err := instanceDomain(who.id.Origin)
	if err != nil {
		return "", err
	}
	// Check the input before signing in, so a typo costs no sign-in.
	if _, err := authorizeBrowser(ctx, func(context.Context, string, string) ([]map[string]any, error) {
		return nil, errCheckedOnly
	}, domain, siteID, host, challenge); !errors.Is(err, errCheckedOnly) {
		return "", err
	}
	err = who.signedIn(ctx, func(mine *session) error {
		call, closeConn, err := open(ctx, mine.access)
		if err != nil {
			return err
		}
		defer closeConn()
		if ticket, err = authorizeBrowser(ctx, call, domain, siteID, host, challenge); err != nil {
			return err
		}
		mine.stays = true
		fmt.Fprintln(who.notes, "The ticket works while this tool's session stands, so that one stays open. memql-owner signout ends it, with all your others.")
		return nil
	})
	return ticket, err
}

var errCheckedOnly = errors.New("input checked")
