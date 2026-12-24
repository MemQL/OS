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

	"google.golang.org/grpc/codes"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/sdk/go/client"
)

// To add a passkey in a browser, the owner asks the engine for their own
// enrolment link (identity admin, IssueEnrolmentLink, which an owner may issue
// for themself) and opens it on the instance's page for people, which adds the
// passkey: https://os.DOMAIN/identity/enroll#code=CODE. The link works once,
// for 15 minutes, and anyone holding it can add a passkey for the owner, so it
// is never logged, never put in an error and printed only when asked for. The
// engine gives one to a session that a passkey opened a moment ago, which every
// command of this tool has.

// linkIssuer asks the API for the signed-in owner's own enrolment link.
type linkIssuer func(ctx context.Context, token string) (string, error)

// ownerPasskeyLink signs in, asks for the owner's enrolment link and returns
// the address of the page that redeems it.
func ownerPasskeyLink(ctx context.Context, who signer, issue linkIssuer) (address string, err error) {
	err = who.signedIn(ctx, func(mine *session) error {
		enrolment, err := issue(ctx, mine.access)
		if err != nil {
			return err
		}
		address, err = shellAddress(who.id.Origin, enrolment)
		return err
	})
	return address, err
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
// none, in the API's own words. One that could not tell now has refused nobody.
func linkResult(r *memqlv1.IdentityAdminResult) (string, error) {
	if r == nil {
		return "", errors.New("the API gave no answer")
	}
	if r.GetErrorCode() != 0 || !r.GetOk() {
		said := fmt.Sprintf("code %d", r.GetErrorCode())
		for _, part := range []string{r.GetErrorReason(), r.GetErrorId()} {
			if part != "" {
				said += ", " + part
			}
		}
		if codes.Code(r.GetErrorCode()) == codes.Unavailable {
			return "", fmt.Errorf("the API could not issue the link just now (%s: %s); try again", said, r.GetErrorMessage())
		}
		return "", fmt.Errorf("the API refused to issue the link (%s: %s)", said, r.GetErrorMessage())
	}
	if r.GetEnrolmentUrl() == "" {
		return "", errors.New("the API said the link was issued but sent none")
	}
	return r.GetEnrolmentUrl(), nil
}

var errUnrecognizedLink = errors.New("the API returned an address this tool does not recognize")

// shellAddress returns the page's address for the enrolment address that the
// engine gave: the page's own, https://os.DOMAIN/identity/enroll#code=CODE, or
// the sign-in node's, https://identity.DOMAIN/enroll?code=CODE, which leads
// there. It accepts only these two, beside the sign-in node at identityOrigin,
// with exactly one non-empty code and nothing else, and its one error never
// repeats the address or the code. The service's settings can have capitals in
// the address. They make no difference, and only the code is taken from it.
func shellAddress(identityOrigin, enrolment string) (string, error) {
	home, err := url.Parse(identity.ShellHomeURL("", identityOrigin))
	if err != nil || home.Host == "" {
		return "", errUnrecognizedLink
	}
	origin, err := url.Parse(identityOrigin)
	if err != nil || origin.Host == "" {
		return "", errUnrecognizedLink
	}
	// The code stands after the first # or ?, and is all that stands there.
	page := "https://" + home.Host + "/identity/enroll#"
	after := func(address string) (string, bool) {
		if len(enrolment) < len(address) || !strings.EqualFold(enrolment[:len(address)], address) {
			return "", false
		}
		return enrolment[len(address):], true
	}
	form, ok := after(page)
	if !ok {
		form, ok = after("https://" + origin.Host + "/enroll?")
	}
	code, err := url.ParseQuery(form)
	if !ok || err != nil || strings.Contains(form, "#") || len(code) != 1 || len(code["code"]) != 1 || code.Get("code") == "" {
		return "", errUnrecognizedLink
	}
	// The page reads the fragment as a form (URLSearchParams), so the code is
	// written the way a form writes it.
	return page + "code=" + url.QueryEscape(code.Get("code")), nil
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
		api, end, err := connect(ctx, endpoint, token)
		if err != nil {
			return "", err
		}
		defer end()
		wait, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		me, err := client.NewQueryClient(api).CurrentUser(wait, client.CurrentUserArgs{})
		if err != nil {
			return "", errors.New("the API did not say who is signed in")
		}
		userID, err := signedInID(me.Rows())
		if err != nil {
			return "", err
		}
		reply, err := api.SendAndWait(wait, linkMessage(userID))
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
