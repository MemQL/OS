// os-interface-preview opens the generated sign-in screens in every version,
// look and mode on this machine. It serves the gallery until interrupted;
// the versions it makes live in memory and are gone when it stops.
package main

import (
	"context"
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

	"github.com/MemQL/OS/interface/preview"
)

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
	seed := flag.Uint64("seed", 1, "the seed of the first call for more versions")
	open := flag.Bool("open", true, "open the address in the default browser")
	var files kitFiles
	flag.Var(&files, "kit", "a brand kit file `{\"name\", \"mark\", \"light\", \"dark\"}`, added after the samples; may repeat")
	flag.Parse()

	kits := preview.SampleKits()
	for _, f := range files {
		k, err := preview.ReadKit(f)
		if err != nil {
			return err
		}
		for _, have := range kits {
			if have.Name == k.Name {
				return fmt.Errorf("kit %s: the name %q is taken", f, k.Name)
			}
		}
		kits = append(kits, k)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	// The address as given, with the port the listener took.
	host, _, _ := net.SplitHostPort(*addr)
	if host == "" {
		host = "localhost"
	}
	url := "http://" + net.JoinHostPort(host, fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)) + "/"
	server := &http.Server{
		Handler:           preview.Handler(preview.Options{Kits: kits, Seed: *seed}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("Preview at %s\n", url)
	if *open {
		if err := openBrowser(url); err != nil {
			fmt.Fprintln(os.Stderr, "os-interface-preview: open a browser at", url, "yourself:", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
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
