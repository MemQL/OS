// os-commerce replaces a verified shop's aggregate report. The private
// credential arrives over a pipe or a hidden terminal prompt, never argv.
package commercecli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
	"golang.org/x/term"
)

var invalid = errors.New("check private input and store configuration")

func run(ctx context.Context, args []string, in io.Reader) error {
	return collect(ctx, nil, args, in)
}

func collect(ctx context.Context, rt http.RoundTripper, args []string, in io.Reader) error {
	var key commerce.Store
	var dir string
	flags := flag.NewFlagSet("commerce", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	clientPair := flags.Bool("client-credentials", false, "exchange an app credential pair from a private input pipe")
	flags.StringVar(&key.Account, "account", "", "bare account")
	flags.StringVar(&key.ID, "store", "", "bare store")
	flags.StringVar(&key.Domain, "domain", "", "myshopify.com domain")
	flags.BoolVar(&key.Development, "development", true, "expect a development store")
	flags.StringVar(&dir, "directory", "", "private report directory")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || !key.Valid(dir) {
		return invalid
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0007 != 0 {
		return invalid
	}
	var raw []byte
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if *clientPair {
			return invalid
		}
		fmt.Fprint(os.Stderr, "Shopify Admin read token (hidden) > ")
		raw, err = term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		raw, err = io.ReadAll(io.LimitReader(in, 4097))
	}
	defer clear(raw)
	if err != nil || len(raw) > 4096 {
		return invalid
	}
	var token string
	var references *bool
	if *clientPair && key.Development && os.Getenv("MEMQL_COMMERCE_REFERENCES") == "on" {
		references = new(bool)
	}
	if *clientPair {
		token, err = exchangeForRead(ctx, rt, key.Domain, raw, references)
		if err != nil {
			return err
		}
	} else {
		token = strings.TrimSpace(string(raw))
	}
	fetch := commerce.Fetch
	if references != nil && *references {
		fetch = commerce.FetchDetailed
	}
	data, err := fetch(ctx, rt, key.Binding, token, time.Now())
	if err != nil {
		return err
	}
	return commerce.Publish(dir, key, data)
}
func Main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, "Sales report not replaced. Check source access, scope and completeness.")
		os.Exit(1)
	}
	fmt.Println("Store verified and aggregate report replaced.")
}
