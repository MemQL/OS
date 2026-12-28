package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
)

// apiAddress turns the identity service's address, https://identity.DOMAIN,
// into the API's web address, wss://api.DOMAIN.
func apiAddress(origin string) (string, error) {
	domain, err := instanceDomain(origin)
	if err != nil {
		return "", err
	}
	return "wss://api." + domain, nil
}

// instanceDomain returns DOMAIN from the identity service's address,
// https://identity.DOMAIN.
func instanceDomain(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Port() != "" {
		return "", errors.New("the identity address must be https://identity.DOMAIN")
	}
	domain, ok := strings.CutPrefix(u.Hostname(), "identity.")
	if !ok || domain == "" || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", errors.New("the identity address must be https://identity.DOMAIN")
	}
	return domain, nil
}

// secretFor names the variable os-deploy reads a command's secret from, and
// what to ask for. Commands without a secret return two empty strings.
func secretFor(command string) (variable, prompt string) {
	switch command {
	case "credential":
		return "MEMQL_REPO_TOKEN", "Read-only GitHub token for the repository"
	case "store", "sandbox-store":
		return "MEMQL_STOREFRONT_TOKEN", "Storefront token for the shop"
	case "email-connection":
		return "MEMQL_ACS_ACCESS_KEY", "Access key of the Azure Communication Services resource"
	case "email-feedback":
		return "MEMQL_ACS_FEEDBACK_SECRET", "Secret Event Grid sends with each delivery report"
	}
	return "", ""
}

// changedKeyBound is how long the resource may take to refuse a key with one
// character changed. Its probe gives up after 20 seconds with the same
// refusal, so a refusal at or after this bound may be a silence.
const changedKeyBound = 10 * time.Second

// acsRefusal is os-deploy's sentence for a key that was not accepted.
const acsRefusal = "the resource refused the access key, or did not answer; nothing was stored"

const keyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// changedKey returns key with its first character replaced by the next one of
// the base64 alphabet: A after /, and for any character outside it.
func changedKey(key string) string {
	if key == "" {
		return key
	}
	i := strings.IndexByte(keyAlphabet, key[0])
	return string(keyAlphabet[(i+1)%len(keyAlphabet)]) + key[1:]
}

// deployer runs os-deploy as the person signed in.
type deployer struct {
	binary     string
	endpoint   string
	readSecret func(prompt string) (string, error)
	stdout     io.Writer
	stderr     io.Writer
	now        func() time.Time // nil means time.Now
}

// run gives os-deploy only the API endpoint, the person's token and, for the
// commands that take one, the secret typed at the prompt. It prints
// os-deploy's output only when that output shows neither the token nor the
// secret.
func (d deployer) run(ctx context.Context, token string, args []string) error {
	if len(args) == 0 {
		return errors.New("name an os-deploy command, such as list")
	}
	base := []string{"MEMQL_ENDPOINT=" + d.endpoint, "MEMQL_ACCESS_TOKEN=" + token}
	env := slices.Clone(base)
	var secret, variable string
	var prompt string
	if variable, prompt = secretFor(args[0]); variable != "" {
		typed, err := d.readSecret(prompt)
		if err != nil {
			return err
		}
		if secret = strings.TrimSpace(typed); secret == "" {
			return errors.New("nothing was typed; nothing was sent")
		}
		env = append(env, variable+"="+secret)
	}
	wrong := changedKey(secret)
	secrets := []string{token, secret, wrong}
	if args[0] == "email-connection" {
		trial := append(slices.Clone(base), variable+"="+wrong)
		if err := d.refuseChangedKey(ctx, trial, secrets, args); err != nil {
			return err
		}
	}
	out, errOut, ok, err := d.exec(ctx, env, secrets, args)
	if err != nil {
		return err
	}
	d.stdout.Write(out)
	d.stderr.Write(errOut)
	if !ok {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("os-deploy %s did not succeed", args[0])
	}
	return nil
}

// exec runs os-deploy once and says whether it succeeded. The error is for a
// run with nothing to show: os-deploy did not start, or its output showed the
// token or the secret and is withheld.
func (d deployer) exec(ctx context.Context, env []string, secrets []string, args []string) (out, errOut []byte, ok bool, err error) {
	var o, e bytes.Buffer
	cmd := exec.CommandContext(ctx, d.binary, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, &o, &e
	if err := cmd.Start(); err != nil {
		return nil, nil, false, fmt.Errorf("os-deploy did not start: %w", err)
	}
	ok = cmd.Wait() == nil
	for _, v := range secrets {
		if v != "" && (bytes.Contains(o.Bytes(), []byte(v)) || bytes.Contains(e.Bytes(), []byte(v))) {
			return nil, nil, false, errors.New("os-deploy's output showed a credential, so it was withheld")
		}
	}
	return o.Bytes(), e.Bytes(), ok, nil
}

// refuseChangedKey tries a copy of the key with one character changed. The
// real key is sent only when that copy is not accepted and the answer comes
// within changedKeyBound, so an instance that accepts any key never gets the
// real one.
func (d deployer) refuseChangedKey(ctx context.Context, trial, secrets []string, args []string) error {
	now := d.now
	if now == nil {
		now = time.Now
	}
	started := now()
	_, errOut, ok, err := d.exec(ctx, trial, secrets, args)
	took := now().Sub(started)
	if err != nil {
		return err
	}
	if ok {
		return errors.New("the resource accepted a key with one character changed, so its check proves nothing; the instance now holds that changed key, and the real key was not sent")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !strings.Contains(string(errOut), acsRefusal) {
		d.stderr.Write(errOut)
		return fmt.Errorf("os-deploy %s did not succeed", args[0])
	}
	if took >= changedKeyBound {
		return errors.New("the resource took 10 seconds or more to refuse a key with one character changed, which may mean it did not answer; nothing was stored and the real key was not sent; run it again")
	}
	fmt.Fprintln(d.stderr, "A key with one character changed was not accepted, as it must be.")
	return nil
}

// ownerDeploy asks for the command's secret, if it takes one, then signs in
// and runs os-deploy. The secret comes first because the token is short-lived:
// signed in first, a slow paste at the prompt can outlive it. Anybody with a
// sign-in may try: the instance decides what each person may do.
func ownerDeploy(ctx context.Context, who signer, d deployer, args []string) error {
	if len(args) > 0 {
		if _, prompt := secretFor(args[0]); prompt != "" {
			typed, err := d.readSecret(prompt)
			if err != nil {
				return err
			}
			d.readSecret = func(string) (string, error) { return typed, nil }
		}
	}
	return who.session(ctx, who.id.activeOnly, func(mine *session) error {
		person := personIn(mine.access)
		if person == "" {
			person = "somebody the instance does not name"
		}
		fmt.Fprintf(who.notes, "The command runs as %s.\n", person)
		return d.run(ctx, mine.access, args)
	})
}

// terminalSecret reads a secret from the terminal without showing it.
func terminalSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("this command asks for a secret; run it in a terminal")
	}
	fmt.Fprint(os.Stderr, prompt+" (what you type stays hidden): ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", errors.New("could not read from the terminal")
	}
	return string(b), nil
}
