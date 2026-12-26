package browser_test

// Every page in artifacts/, put together as it is published, with its own tests in
// front of it and with those of everybody.test.mjs, which hold for all of them: each in
// headless Chromium and in WebKit, the engine of Safari.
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
	driver := driver(t)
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
				env := append(opens(t, page, in, folder), "PICTURES="+pictures, "PLAYWRIGHT="+driver, "ENGINE="+engine.name, "BROWSER="+engine.program)
				err := run(t.Context(), append(files, "everybody.test.mjs"), env, func(r result) {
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

// opens is what tells tests which page they open, and in front of which stand-in.
func opens(t *testing.T, page artifacts.Page, in artifacts.Instance, folder string) []string {
	t.Helper()
	standIn, err := filepath.Abs(filepath.Join(page.Folder, "test", "door.js"))
	if err != nil {
		t.Fatal(err)
	}
	return []string{"PAGE=" + folder, "STANDIN=" + standIn, "APP=" + page.App, "CONNECTOR=" + in.Connector, "ASSISTANT=" + in.Assistant}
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

// notes is a small page with a stand-in, for tests of what everybody.test.mjs notices. It is
// published nowhere.
var notes = map[string]string{
	"instance.js": "export const CONNECTOR = 'MemQL - Sample';\nexport const ASSISTANT = 'Sample Helper';\n",
	"index.html":  `<!DOCTYPE html><title>Notes</title><main><p class="busy">Reading</p></main><script type="module" src="notes.js"></script>`,
	"notes.js": `import { CONNECTOR, ASSISTANT } from './instance.js';
const connect = 'Connect ' + CONNECTOR + ' in the settings of ' + ASSISTANT + '. If you have never had access, ask your administrator.';
const lacks = {
  not_allowed: 'Notes is not open to you. Ask your administrator for it.',
  server_not_connected: connect,
  server_not_found: connect,
  needs_reauth: connect,
};
const show = text => { document.querySelector('main').textContent = text; };
try {
  const mcp = await window.claude.use('mcp');
  const { payload } = await mcp.callTool(CONNECTOR, 'read_data', { app: 'notes', task: 'mine' });
  show(payload.value.rows.map(r => r.fields.text).join(', ') || 'You have no note yet.');
} catch (e) {
  show(lacks[e.code === 'tool_error' ? JSON.parse(e.result.content[0].text).refused.code : e.code]);
}
`,
	"test/a.test.mjs": "",
	"test/door.js": `const roles = { 'Instance Owner': 'Milk', 'Organization Owner': 'Bread', Developer: 'Salt', Admin: '', Member: 'Tea', Viewer: null };
window.door = { as(role) { this.note = roles[role]; } };
window.claude = { use: async () => ({
  async callTool(server, tool) {
    if (door.note === null) throw { code: 'tool_error', result: { content: [{ type: 'text', text: '{"refused":{"code":"not_allowed"}}' }] } };
    return { payload: { value: tool === 'describe_app' ? { name: 'Notes' } : { rows: door.note ? [{ fields: { text: door.note } }] : [] } } };
  },
}) };
`,
}

// A page that forgets somebody is noticed, and one that forgets nobody passes. The people
// are tested one by one, so a page can forget several of them, each in a way of its own.
func TestAPageThatForgetsSomebodyIsNoticed(t *testing.T) {
	const (
		lacksApp = "tells somebody without the app which one it is"
		viewer   = "of the role Viewer" // who lacks the app here as well
		admin    = "of the role Admin"
		connect  = "how to connect, and whom to ask"
		ended    = "whose connection has ended"
	)
	for _, tc := range []struct {
		name string
		// edits are what is written otherwise in the page or its stand-in, each once.
		edits [][2]string
		// want is what each test says that fails, by a part of its name.
		want map[string]string
	}{
		{"forgets nobody", nil, nil},
		{"shows nothing, and says nobody how to connect", [][2]string{
			{"'Notes is not open to you. Ask your administrator for it.'", "''"},
			{" || 'You have no note yet.'", ""},
			{"'Connect ' + CONNECTOR + ' in the settings of ' + ASSISTANT + '.", "'This page is not available."},
		}, map[string]string{lacksApp: "it shows nothing", viewer: "it shows nothing", admin: "it shows nothing", connect: "it does not name MemQL - Sample"}},
		{"shows a bare error, and throws", [][2]string{
			{"'Notes is not open to you. Ask your administrator for it.'", "'Error: not_allowed'"},
			{" || 'You have no note yet.'", " || setTimeout(() => { throw new Error('no note'); }) && 'None.'"},
			{"needs_reauth: connect", "needs_reauth: 'Connect ' + CONNECTOR + ' again in ' + ASSISTANT + '.'"},
		}, map[string]string{lacksApp: "whom to ask", viewer: "whom to ask", admin: "the page threw", ended: "whom to ask"}},
		{"does not say which app, and meets a role that its stand-in does not know", [][2]string{
			{"Notes is not open to you.", "This is not open to you."},
			{"this.note = roles[role];", "if (role === 'Admin') throw new Error('who is that'); this.note = roles[role];"},
		}, map[string]string{lacksApp: "that the app is Notes", viewer: "that the app is Notes", admin: "who is that"}},
		{"speaks as a program does, and never comes to an end", [][2]string{
			{"Notes is not open to you.", "Notes: you lack the capability app:notes."},
			{"show(lacks[", "if (e.code !== 'needs_reauth') show(lacks["},
		}, map[string]string{lacksApp: "plain words", viewer: "plain words", ended: "still reading"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, folder := t.TempDir(), t.TempDir()
			made := 0
			for name, text := range notes {
				for _, edit := range tc.edits {
					made += strings.Count(text, edit[0])
					text = strings.ReplaceAll(text, edit[0], edit[1])
				}
				file := filepath.Join(root, "maker", "notes", "page", filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if made != len(tc.edits) {
				t.Fatalf("%d edits were made, want %d", made, len(tc.edits))
			}
			pages, err := artifacts.Pages(root)
			if err != nil {
				t.Fatal(err)
			}
			page := pages[0]
			if _, err := page.PutTogether(page.Sample, folder); err != nil {
				t.Fatal(err)
			}
			noticed := map[string]bool{}
			env := append(opens(t, page, page.Sample, folder), "PLAYWRIGHT="+driver(t), "ENGINE=chromium", "BROWSER="+chromium(t))
			err = run(t.Context(), []string{"everybody.test.mjs"}, env, func(r result) {
				fails, says := false, ""
				for part, want := range tc.want {
					if strings.Contains(r.Name, part) {
						fails, says, noticed[part] = true, want, true
					}
				}
				if r.OK == fails || !strings.Contains(r.Error, says) {
					t.Errorf("%s: it passes is %t, with %q; want an error with %q", r.Name, r.OK, r.Error, says)
				}
			})
			if err != nil {
				t.Error(err)
			}
			if len(noticed) != len(tc.want) {
				t.Errorf("only %v were run, want %v", noticed, tc.want)
			}
		})
	}
}

func driver(t *testing.T) string {
	t.Helper()
	path := os.Getenv("PLAYWRIGHT")
	if path == "" {
		t.Fatal("run this with make test-artifacts, which brings what drives the browsers")
	}
	return path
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
