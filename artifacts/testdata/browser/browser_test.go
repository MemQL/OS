package browser_test

// Every page in artifacts/, put together as it is published, with its own tests in
// front of it: each in headless Chromium and in WebKit, the engine of Safari.
// `make test-artifacts` runs this and brings what drives the browsers.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/artifacts"
)

// result is one browser test's outcome, as the reporter says it.
type result struct {
	Name  string `json:"name"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func TestPages(t *testing.T) {
	driver := os.Getenv("PLAYWRIGHT")
	if driver == "" {
		t.Fatal("run this with make test-artifacts, which brings what drives the browsers")
	}
	pages, err := artifacts.Pages(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	// WebKit has no program of its own to name: the driver brings the one it can drive.
	engines := []struct{ name, program string }{{"chromium", chromium(t)}, {"webkit", ""}}
	for _, page := range pages {
		folder := t.TempDir()
		// The page's stand-in goes by the connector of the sample. The assistant has a
		// name that is nowhere in the page, so its tests see that it says the one it got.
		in := artifacts.Instance{Connector: page.Sample.Connector, Assistant: "Joe's Helper"}
		if _, err := page.PutTogether(in, folder); err != nil {
			t.Fatal(err)
		}
		pictures, err := filepath.Abs(filepath.Join("..", "..", "..", ".cache", "artifact-pictures", page.String()))
		if err != nil {
			t.Fatal(err)
		}
		files, err := filepath.Glob(filepath.Join(page.Folder, "test", "*.test.mjs"))
		if err != nil {
			t.Fatal(err)
		}
		for _, engine := range engines {
			t.Run(page.String()+"/"+engine.name, func(t *testing.T) {
				err := run(t.Context(), files, []string{"PAGE=" + folder, "ASSISTANT=" + in.Assistant, "PICTURES=" + pictures, "PLAYWRIGHT=" + driver, "ENGINE=" + engine.name, "BROWSER=" + engine.program}, func(r result) {
					t.Run(r.Name, func(t *testing.T) {
						if !r.OK {
							t.Error(r.Error)
						}
					})
				})
				if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// run runs tests written for Node, tells how each ends as it ends, and answers what
// went wrong beside them.
func run(ctx context.Context, files, env []string, tell func(result)) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()

	// Two files at a time: a page that has to wait for its turn on the machine
	// answers too late for its tests.
	args := []string{"--test", "--test-concurrency=2", "--test-reporter=./reporter.mjs"}
	cmd := exec.CommandContext(ctx, "node", append(args, files...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	told, failed := 0, false
	var unread error
	for dec := json.NewDecoder(out); ; {
		var r result
		if err := dec.Decode(&r); err != nil {
			if !errors.Is(err, io.EOF) {
				unread = fmt.Errorf("what the tests say cannot be read: %w", err)
				cancel()
			}
			break
		}
		told, failed = told+1, failed || !r.OK
		tell(r)
	}
	ended := cmd.Wait()
	switch {
	case unread != nil:
		return unread
	case ctx.Err() != nil:
		return fmt.Errorf("the tests did not end: %w", ctx.Err())
	case ended != nil && !failed:
		return fmt.Errorf("the tests ended with %w\n%s", ended, &diagnostic)
	case told == 0:
		return errors.New("no test ran")
	}
	return nil
}

// Whatever keeps a test from being run counts as a failure, and says why.
func TestARunSaysWhatDidNotPass(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"passes", `test('a', () => {});`, []string{"one.test.mjs: a"}},
		{"fails", `test('a', () => {}); test('b', () => { throw new Error('no'); });`, []string{"one.test.mjs: a", "one.test.mjs: b, Error: no"}},
		{"skipped", `test('a', { skip: true }, () => {});`, []string{"one.test.mjs: a, it was skipped"}},
		{"skipped with a reason", `test('a', { skip: 'later' }, () => {});`, []string{"one.test.mjs: a, it was skipped"}},
		{"planned", `test('a', { todo: true }, () => {});`, []string{"one.test.mjs: a, it is only planned"}},
		{"not JavaScript", `test('a', () => {`, []string{"one.test.mjs, SyntaxError"}},
		{"fails before the tests", `throw new Error('no');`, []string{"one.test.mjs, Error: no"}},
		{"no tests", ``, []string{"one.test.mjs, no test is in it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "one.test.mjs")
			if err := os.WriteFile(file, []byte("import { test } from 'node:test';\n"+tc.text), 0o644); err != nil {
				t.Fatal(err)
			}
			var got []result
			if err := run(t.Context(), []string{file}, nil, func(r result) { got = append(got, r) }); err != nil {
				t.Error(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("it says %+v, want %q", got, tc.want)
			}
			for i, r := range got {
				name, why, fails := strings.Cut(tc.want[i], ", ")
				if r.Name != name || r.OK == fails || !strings.Contains(r.Error, why) {
					t.Errorf("it says %+v, want %q", r, tc.want[i])
				}
			}
		})
	}
	if err := run(t.Context(), []string{"none.test.mjs"}, nil, func(result) {}); err == nil {
		t.Error("tests that are not there passed")
	}
}

func chromium(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("BROWSER"); path != "" {
		return path
	}
	for _, name := range []string{"chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	matches, _ := filepath.Glob("/Applications/*Chrome.app/Contents/MacOS/*Chrome")
	if len(matches) > 0 {
		return matches[0]
	}
	t.Fatal("set BROWSER to a Chromium executable")
	return ""
}
