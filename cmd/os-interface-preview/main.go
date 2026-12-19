// os-interface-preview opens the gallery on this machine: the screens of the
// catalogue and the example screens, in every look, colour scheme (kit), room,
// light and dark, at a phone's and a desk's width. It also serves a live page
// that signs in against a stand-in for the sign-in node, which it starts beside
// the gallery. Both are served until interrupted; what the stand-in makes
// lives in memory and is gone when it stops.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	builtin "github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/preview"
	"github.com/MemQL/OS/interface/standin"
	"github.com/MemQL/OS/interface/view"
)

// The passkey calls per hour the stand-in takes from one address: the sign-in
// node's own default for sign-in.
const standInLimit = 240

// kitFiles is the -kit flag, which may repeat.
type kitFiles []string

func (k *kitFiles) String() string     { return strings.Join(*k, ",") }
func (k *kitFiles) Set(v string) error { *k = append(*k, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "os-interface-preview:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "localhost:7430", "the address to serve on")
	standInAddr := flag.String("standin", "localhost:7431", "the address to serve the stand-in for the sign-in node on")
	seed := flag.Uint64("seed", 1, "the seed of the first call for more versions")
	open := flag.Bool("open", true, "open the address in the default browser")
	var files kitFiles
	flag.Var(&files, "kit", "a brand kit file `{\"name\", \"mark\", \"light\", \"dark\"}`, added after the built-in kits and the samples; may repeat")
	flag.Parse()

	kits, err := galleryKits(files)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	standInLn, err := net.Listen("tcp", *standInAddr)
	if err != nil {
		ln.Close()
		return err
	}
	origin := originOf(*addr, ln)
	standInOrigin := originOf(*standInAddr, standInLn)
	stand := standin.New(standin.Options{AllowedOrigins: []string{origin}, RelyingParty: "localhost", Limit: standInLimit})
	servers := []struct {
		ln     net.Listener
		server *http.Server
	}{
		{ln, &http.Server{
			Handler: preview.LiveHandler(preview.Options{Kits: kits, Seed: *seed}, preview.LiveOptions{StandIn: standInOrigin},
				func() string { return stand.IssueEnrolment("valid") }),
			ReadHeaderTimeout: 10 * time.Second,
		}},
		{standInLn, &http.Server{Handler: stand, ReadHeaderTimeout: 10 * time.Second}},
	}
	url := origin + "/"
	fmt.Printf("Preview at %s, the stand-in for the sign-in node at %s\n", url, standInOrigin)
	if *open {
		if err := openBrowser(url); err != nil {
			fmt.Fprintln(os.Stderr, "os-interface-preview: open a browser at", url, "yourself:", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, len(servers))
	for _, s := range servers {
		go func() { done <- s.server.Serve(s.ln) }()
	}
	var served error
	select {
	case served = <-done:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		if err := s.server.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) && served == nil {
			served = err
		}
	}
	return served
}

// galleryKits are the kits the gallery offers: the eight built-in kits, each
// under its id; the sample kits; then those of the files, in order.
func galleryKits(files []string) ([]preview.NamedKit, error) {
	kits := append(builtinKits(), preview.SampleKits()...)
	for _, f := range files {
		k, err := preview.ReadKit(f)
		if err != nil {
			return nil, err
		}
		for _, have := range kits {
			if have.Name == k.Name {
				return nil, fmt.Errorf("kit %s: the name %q is taken", f, k.Name)
			}
		}
		kits = append(kits, k)
	}
	return kits, nil
}

// builtinKits are Branding's eight built-in kits as the gallery offers them:
// named by id, with their marks for light and for dark and their suggestions.
func builtinKits() []preview.NamedKit {
	mode := func(m builtin.Mode) look.Mode {
		return look.Mode{Background: m.Background, Text: m.Text, Accent: m.Accent, OnAccent: m.OnAccent, AccentText: m.AccentText, Series: m.Series}
	}
	svg := func(data []byte) string {
		return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(data)
	}
	var out []preview.NamedKit
	for _, k := range builtin.Builtin() {
		out = append(out, preview.NamedKit{
			Name:  k.ID,
			Brand: view.Brand{Name: k.Name, Kit: k.ID, Label: k.Label, Mark: svg(k.MarkLight), MarkDark: svg(k.MarkDark)},
			Kit:   look.Kit{Light: mode(k.Light), Dark: mode(k.Dark)},
		})
	}
	return out
}

// originOf is the address as given, with the port the listener took, as a page
// names it: "http://localhost:7430".
func originOf(addr string, ln net.Listener) string {
	host, _, _ := net.SplitHostPort(addr)
	if host == "" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, fmt.Sprint(ln.Addr().(*net.TCPAddr).Port))
}

// openBrowser opens the address in the default browser.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
