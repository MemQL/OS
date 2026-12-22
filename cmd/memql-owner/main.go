// Command memql-owner lets the owner of an instance run it from a terminal,
// signed in with a passkey kept in a private file on their machine. README.md
// describes the commands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = `usage: memql-owner check -identity URL
       memql-owner deploy -identity URL OS-DEPLOY-COMMAND [OPTIONS]
       memql-owner ticket -identity URL -site ID -host test--NAME.DOMAIN -challenge HEX
       memql-owner signout -identity URL
       memql-owner recovery-key -identity URL
       memql-owner passkey-link -identity URL [-open]
URL is the instance's sign-in address, https://identity.DOMAIN.
`

var commands = []string{"check", "deploy", "ticket", "signout", "recovery-key", "passkey-link"}

// identityOrigin accepts only an https address with no path, user, query or
// fragment, and returns it as scheme://host.
func identityOrigin(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery {
		return "", errors.New("-identity must be the instance's sign-in address, https://identity.DOMAIN")
	}
	return "https://" + u.Host, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || !slices.Contains(commands, args[0]) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	address := flags.String("identity", "", "the instance's sign-in address, https://identity.DOMAIN")
	site := flags.String("site", "", "ticket: the siteId from the sandbox page")
	host := flags.String("host", "", "ticket: the sandbox address, test--NAME.DOMAIN")
	challenge := flags.String("challenge", "", "ticket: the challenge from the sandbox page")
	open := flags.Bool("open", false, "passkey-link: open the page in the default browser instead of printing its address")
	// deploy passes everything after its own flags to os-deploy.
	if err := flags.Parse(args[1:]); err != nil || (args[0] == "deploy") != (flags.NArg() != 0) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	origin, err := identityOrigin(*address)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	endpoint, err := grpcEndpoint(origin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	keyPath, err := KeyPath(origin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	id := Identity{Origin: origin, HTTP: &http.Client{Timeout: 30 * time.Second}}
	switch args[0] {
	case "check":
		err = check(ctx, id, keyPath, stdout)
	case "deploy":
		err = deployNextToThisTool(ctx, id, keyPath, endpoint, flags.Args(), stdout, stderr)
	case "ticket":
		var ticket string
		if ticket, err = ownerTicket(ctx, id, keyPath, *site, *host, *challenge); err == nil {
			fmt.Fprintln(stdout, ticket)
		}
	case "signout":
		var ended int
		if ended, err = ownerSignOut(ctx, id, keyPath, apiSignOut(endpoint)); err == nil {
			fmt.Fprintf(stdout, "Signed out: %d sessions ended, this one included.\n", ended)
		}
	case "recovery-key":
		err = ownerRecoveryKey(ctx, id, keyPath, apiRotateRecoveryKey(endpoint), stdout)
	case "passkey-link":
		var link string
		if link, err = ownerPasskeyLink(ctx, id, keyPath, apiIssueLink(endpoint)); err == nil {
			err = givePasskeyLink(ctx, stdout, link, *open)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "memql-owner:", err)
		return 1
	}
	return 0
}

// deployNextToThisTool runs the os-deploy kept in the same folder as this tool.
func deployNextToThisTool(ctx context.Context, id Identity, keyPath, endpoint string, args []string, stdout, stderr io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	binary := filepath.Join(filepath.Dir(self), "os-deploy")
	if _, err := os.Stat(binary); err != nil {
		return fmt.Errorf("os-deploy is missing; it belongs at %s", binary)
	}
	d := deployer{binary: binary, endpoint: endpoint, readSecret: terminalSecret, stdout: stdout, stderr: stderr}
	return ownerDeploy(ctx, id, keyPath, d, args)
}
