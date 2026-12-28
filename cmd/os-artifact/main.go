// os-artifact puts a page of artifacts/ together for an instance. make artifact and
// make artifact-preview run it. What it is told is read from the environment, where the
// Makefile puts it as it was typed: APP as ARTIFACT_APP, and so on.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/MemQL/OS/artifacts"
)

func main() {
	preview := flag.Bool("preview", false, "serve the page on this machine in front of its stand-in, until interrupted")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	env := func(name string) string { return os.Getenv("ARTIFACT_" + name) }
	if err := run(ctx, ".", *preview, env, os.Stdout); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "os-artifact:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, root string, preview bool, env func(string) string, out io.Writer) error {
	pages, err := artifacts.Pages(filepath.Join(root, "artifacts"))
	if err != nil {
		return err
	}
	var named []artifacts.Page
	for _, p := range pages {
		if p.App == env("APP") && p.Name == env("NAME") && (env("BY") == "" || p.By == env("BY")) {
			named = append(named, p)
		}
	}
	if len(named) != 1 {
		return fmt.Errorf("say which page with APP and NAME, and with BY whose it is where two have the same name: %s", list(pages))
	}
	page := named[0]
	if preview {
		return serve(ctx, page, out)
	}
	in := artifacts.Instance{Connector: env("CONNECTOR"), Assistant: env("ASSISTANT")}
	if in.Connector == "" {
		return errors.New("say with CONNECTOR what the instance's connector is called, exactly as the assistant shows it")
	}
	if in.Assistant == "" {
		return errors.New("say with ASSISTANT what the assistant is called, as people read it on the page")
	}
	if err := asTyped(env("TYPED"), map[string]string{"CONNECTOR": in.Connector, "ASSISTANT": in.Assistant}); err != nil {
		return err
	}
	into := filepath.Join(root, "bin", "artifacts", page.By, page.App, page.Name)
	names, err := page.PutTogether(in, into)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s\nfor the connector %s\nin %s:\n  %s\n", into, in.Connector, in.Assistant, strings.Join(names, "\n  "))
	return nil
}

// asTyped refuses a name that is not what was typed. make takes a blank at the beginning
// away before anything in the Makefile can read it, and only its own command line still
// shows it. ps writes a tab there as \011.
func asTyped(line string, names map[string]string) error {
	if strings.TrimSpace(line) == "" {
		return errors.New("cannot see how make was called, so a name may not be what was typed. Nothing was written")
	}
	for _, which := range slices.Sorted(maps.Keys(names)) {
		given := regexp.MustCompile(`(?:^|\s)` + which + `\s*[:+?]?=(\s|\\01[1-5])`)
		for _, m := range given.FindAllStringSubmatch(line, -1) {
			if !strings.HasPrefix(names[which], m[1]) {
				return fmt.Errorf("%s has a blank at its beginning, which make takes away. Write the name without it", which)
			}
		}
	}
	return nil
}

func list(pages []artifacts.Page) string {
	var names []string
	for _, p := range pages {
		names = append(names, p.String())
	}
	return strings.Join(names, ", ")
}

// serve shows the page as a person would try it by hand: its own test/serve.mjs puts
// the stand-in for the assistant and the instance in front of it.
func serve(ctx context.Context, page artifacts.Page, out io.Writer) error {
	folder, err := os.MkdirTemp("", "os-artifact-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	if _, err := page.PutTogether(page.Sample, folder); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "node", filepath.Join(page.Folder, "test", "serve.mjs"))
	cmd.Env = append(os.Environ(), "PAGE="+folder)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	return cmd.Run()
}
