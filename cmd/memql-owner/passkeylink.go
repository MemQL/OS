package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"time"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/sdk/go/client"
)

// To add a passkey in a browser, the owner asks the engine for their own
// enrolment link (identity admin, IssueEnrolmentLink, which an owner may issue
// for themself) and opens it on the instance's page for people, which adds the
// passkey: https://os.DOMAIN/identity/enroll#code=CODE. The link works once,
// for 15 minutes, and anyone holding it can add a passkey for the owner, so it
// is never logged, never put in an error and printed only when asked for.

// linkIssuer asks the API for the signed-in owner's own enrolment link.
type linkIssuer func(ctx context.Context, token string) (string, error)

// ownerPasskeyLink signs in with the saved passkey, asks for the owner's
// enrolment link and returns the address of the page that redeems it.
func ownerPasskeyLink(ctx context.Context, id Identity, keyPath string, issue linkIssuer) (string, error) {
	token, err := signIn(ctx, id, keyPath)
	if err != nil {
		return "", err
	}
	enrolment, err := issue(ctx, token)
	if err != nil {
		return "", err
	}
	return shellAddress(id.Origin, enrolment)
}

// linkMessage asks for an enrolment link for userID, with the engine's
// default lifetime of 15 minutes.
func linkMessage(userID string) *memqlv1.MemqlClientMessage {
	return &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{
		IdentityAdmin: &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{
			IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: userID},
		}},
	}}
}

// linkResult reads the API's answer: the enrolment address, or why there is
// none.
func linkResult(r *memqlv1.IdentityAdminResult) (string, error) {
	if r == nil {
		return "", errors.New("the API gave no answer")
	}
	if r.GetErrorCode() != 0 || !r.GetOk() {
		return "", fmt.Errorf("the API refused to issue the link (code %d: %s)", r.GetErrorCode(), r.GetErrorMessage())
	}
	if r.GetEnrolmentUrl() == "" {
		return "", errors.New("the API said the link was issued but sent none")
	}
	return r.GetEnrolmentUrl(), nil
}

var errUnrecognizedLink = errors.New("the API returned an address this tool does not recognize")

// shellAddress turns the engine's enrolment address,
// https://identity.DOMAIN/enroll?code=CODE, into the page's,
// https://os.DOMAIN/identity/enroll#code=CODE. It accepts only an address on
// the sign-in node at identityOrigin with exactly one non-empty code and
// nothing else, and its one error never repeats the address or the code.
func shellAddress(identityOrigin, enrolment string) (string, error) {
	home, err := url.Parse(identity.ShellHomeURL("", identityOrigin))
	if err != nil || home.Host == "" {
		return "", errUnrecognizedLink
	}
	origin, err := url.Parse(identityOrigin)
	if err != nil || origin.Host == "" {
		return "", errUnrecognizedLink
	}
	u, err := url.Parse(enrolment)
	if err != nil || u.Scheme != "https" || u.Host != origin.Host || u.Path != "/enroll" || u.Opaque != "" ||
		u.User != nil || strings.Contains(enrolment, "#") {
		return "", errUnrecognizedLink
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 || len(query["code"]) != 1 || query["code"][0] == "" {
		return "", errUnrecognizedLink
	}
	// The page reads the fragment as a form (URLSearchParams), so the code is
	// written the way a form writes it.
	return "https://" + home.Host + "/identity/enroll#code=" + url.QueryEscape(query["code"][0]), nil
}

// signedInID reads the signed-in person's id from the row currentUser
// returns. It is the bare id the engine's user rows carry, the form
// IssueEnrolmentLink looks the person up by.
func signedInID(rows []map[string]any) (string, error) {
	if len(rows) != 1 {
		return "", errors.New("the API did not say who is signed in")
	}
	id, _ := rows[0]["id"].(string)
	if strings.TrimSpace(id) == "" {
		return "", errors.New("the API did not say who is signed in")
	}
	return id, nil
}

// apiIssueLink asks the API at endpoint for the signed-in owner's own
// enrolment link, on one connection: currentUser names the owner, then the
// link is issued for that id.
func apiIssueLink(endpoint string) linkIssuer {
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
		me, err := client.NewQueryClient(conn.Dispatcher()).CurrentUser(wait, client.CurrentUserArgs{})
		if err != nil {
			return "", errors.New("the API did not say who is signed in")
		}
		userID, err := signedInID(me.Rows())
		if err != nil {
			return "", err
		}
		reply, err := conn.Dispatcher().SendAndWait(wait, linkMessage(userID))
		if err != nil {
			// A link may have been issued with the answer lost; it is unused
			// and expires on its own.
			return "", errors.New("the API did not answer; run the command again")
		}
		return linkResult(reply.GetIdentityAdminResult())
	}
}

// showPasskeyLink prints the address alone on its own line, so it copies
// cleanly.
func showPasskeyLink(w io.Writer, address string) {
	fmt.Fprintln(w, "Open this address in the browser that should hold the passkey. It works once, for 15 minutes:")
	fmt.Fprintln(w, address)
}

// openInBrowser opens address in the default browser with macOS's open. Its
// output is discarded; tests replace it.
var openInBrowser = func(ctx context.Context, address string) error {
	cmd := exec.CommandContext(ctx, "open", address)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	return cmd.Run()
}

// givePasskeyLink opens the page in the browser, or prints its address. When
// the browser cannot be opened it prints nothing: the address is shown only
// when the person asks for it to be shown.
func givePasskeyLink(ctx context.Context, w io.Writer, address string, open bool) error {
	if !open {
		showPasskeyLink(w, address)
		return nil
	}
	if err := openInBrowser(ctx, address); err != nil {
		return errors.New("could not open the browser; run the command again without -open")
	}
	fmt.Fprintln(w, "Opened the page for adding a passkey in your browser. The link works once, for 15 minutes.")
	return nil
}
