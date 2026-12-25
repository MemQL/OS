package cockpit

import (
	"bytes"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// theProgram stands in for MemQL Cockpit: it writes down how it was started and
// what it was given to read.
const theProgram = `#!/bin/sh
printf '%s\n' "$*" >> "$HOME/started"
cat >> "$HOME/read"
echo "connecting"
`

// visitor is a person at a Mac of this test: a home of their own, and stand-ins
// for the commands that say what Mac it is. The instance is a local server.
type visitor struct {
	t      *testing.T
	home   string
	tools  string
	origin string
	env    []string
	mu     sync.Mutex // its requests come from another process
	asked  []string
}

// heard is what it has asked for since the last time.
func (v *visitor) heard() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	asked := v.asked
	v.asked = nil
	return asked
}

func aVisitor(t *testing.T, program []byte) *visitor {
	t.Helper()
	for _, tool := range []string{"curl", "shasum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs", tool)
		}
	}
	v := &visitor{t: t, home: t.TempDir(), tools: t.TempDir()}
	var handler http.Handler
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		v.asked = append(v.asked, r.Method+" "+r.URL.Path)
		v.mu.Unlock()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	v.origin = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	var err error
	if handler, err = Handler(v.origin, program); err != nil {
		t.Fatal(err)
	}
	// The test's certificate is for example.com and 127.0.0.1.
	v.origin = server.URL
	if handler, err = Handler(v.origin, program); err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	v.env = []string{"HOME=" + v.home, "PATH=" + v.tools + ":" + os.Getenv("PATH"), "CURL_CA_BUNDLE=" + roots, "TMPDIR=" + os.TempDir()}
	v.tool("uname", "echo Darwin")
	v.tool("sysctl", "echo 1")
	v.tool("sw_vers", "echo 26.1")
	v.tool("sudo", `echo "$*" >> "$HOME/sudo"`)
	v.tool("launchctl", `echo "$*" >> "$HOME/launchctl"`)
	return v
}

// tool replaces a command of this Mac.
func (v *visitor) tool(name, does string) {
	v.t.Helper()
	if err := os.WriteFile(filepath.Join(v.tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
		v.t.Fatal(err)
	}
}

// types is the command of the page, with whatever is added to it.
func (v *visitor) types(more string) (string, error) {
	cmd := exec.Command("/bin/sh", "-c", Command(v.origin)+more)
	cmd.Env = v.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// pipes runs a script as it arrives through the pipe.
func (v *visitor) pipes(shell, script string) (string, error) {
	cmd := exec.Command(shell)
	cmd.Env, cmd.Stdin = v.env, strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
func (v *visitor) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(v.home, name))
	return string(b)
}

// has is every file and folder in the home.
func (v *visitor) has() (files []string) {
	_ = filepath.WalkDir(v.home, func(path string, _ os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(v.home, path); err == nil && rel != "." {
			files = append(files, rel)
		}
		return nil
	})
	return files
}

func TestOneCommandInstallsAndConnects(t *testing.T) {
	v := aVisitor(t, []byte(theProgram))
	said, err := v.types("")
	want := "Getting MemQL Cockpit from " + strings.TrimPrefix(v.origin, "https://") + "\nInstalled in ~/.memql-cockpit, for you only.\n\nconnecting\n"
	if err != nil || said != want {
		t.Fatalf("%v\n%s\nwant\n%s", err, said, want)
	}
	if got := v.has(); !slices.Equal(got, []string{".memql-cockpit", ".memql-cockpit/bin", ".memql-cockpit/bin/memql-cockpit", "read", "started"}) {
		t.Error("the home has", got)
	}
	for name, mode := range map[string]os.FileMode{".memql-cockpit": 0700, ".memql-cockpit/bin": 0700, ".memql-cockpit/bin/memql-cockpit": 0700} {
		if info, err := os.Stat(filepath.Join(v.home, name)); err != nil || info.Mode().Perm() != mode {
			t.Error(name, info.Mode(), err)
		}
	}
	if v.read(".memql-cockpit/bin/memql-cockpit") != theProgram || v.read("started") != "connect "+v.origin+"\n" || v.read("read") != "" {
		t.Errorf("it started %q with %q to read", v.read("started"), v.read("read"))
	}

	// Again, it downloads nothing it has.
	v.heard()
	said, err = v.types(" -s -- --name 'Studio Mac'")
	if asked := v.heard(); err != nil || said != "MemQL Cockpit is installed already.\n\nconnecting\n" || !slices.Equal(asked, []string{"GET /fleet/cockpit"}) {
		t.Errorf("a second time: %v %q, and it asked for %q", err, said, asked)
	}
	if !strings.HasSuffix(v.read("started"), "connect "+v.origin+" --name Studio Mac\n") {
		t.Error("what is added to the command is lost", v.read("started"))
	}

	// A newer program of another instance takes the place of this one.
	if err := os.WriteFile(filepath.Join(v.home, ".memql-cockpit/bin/memql-cockpit"), []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := v.types(""); err != nil || v.read(".memql-cockpit/bin/memql-cockpit") != theProgram {
		t.Error("an old program stayed", err)
	}
	for _, never := range []string{"sudo", "launchctl"} {
		if ran := v.read(never); ran != "" {
			t.Error("it ran", never, ran)
		}
	}
}

// Only this folder is the script's. The older Cockpit, memql-fleet and the Mac
// app keep what they have.
func TestTheInstallerTouchesNothingElse(t *testing.T) {
	v := aVisitor(t, []byte(theProgram))
	others := []string{".memql/config", ".local/bin/memql", ".local/bin/memql-cockpit", ".local/bin/memql-fleet", ".zshrc", ".zprofile",
		"Library/LaunchAgents/io.memql.fleet.abc.plist", "Library/Application Support/MemQL/Fleet/key", "Applications/MemQL Cockpit.app/Contents/Info.plist"}
	for _, name := range others {
		path := filepath.Join(v.home, name)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, []byte("theirs"), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	before := v.has()
	if said, err := v.types(""); err != nil {
		t.Fatal(err, said)
	}
	for _, name := range others {
		if v.read(name) != "theirs" {
			t.Error("changed", name)
		}
	}
	for _, name := range v.has() {
		if !slices.Contains(before, name) && !strings.HasPrefix(name, ".memql-cockpit") && name != "read" && name != "started" {
			t.Error("made", name)
		}
	}
}

func TestAMacThatCannotIsTold(t *testing.T) {
	for what, c := range map[string]struct{ tool, does, says string }{
		"another system":   {"uname", "echo Linux", "MemQL Cockpit runs on a Mac."},
		"an Intel Mac":     {"sysctl", "exit 1", "needs a Mac with Apple Silicon."},
		"an old macOS":     {"sw_vers", "echo 12.7.6", "needs macOS 13 or later. This Mac has macOS 12.7.6."},
		"an odd macOS":     {"sw_vers", "echo unknown", "does not say which macOS it has."},
		"an administrator": {"id", "echo 0", "without sudo."},
		"a broken line":    {"curl.program", "", "The download did not arrive."},
		"another download": {"curl.other", "", "is not the program that"},
	} {
		v := aVisitor(t, []byte(theProgram))
		curl, _ := exec.LookPath("curl")
		script := `for last; do :; done; case $last in */program) %s;; *) exec ` + curl + ` "$@";; esac`
		switch c.tool {
		case "curl.program":
			v.tool("curl", strings.Replace(script, "%s", "exit 18", 1))
		case "curl.other":
			v.tool("curl", strings.Replace(script, "%s", `while [ "$1" != -o ]; do shift; done; echo other > "$2"`, 1))
		default:
			v.tool(c.tool, c.does)
		}
		said, err := v.types("")
		if err == nil || !strings.Contains(said, c.says) || !strings.HasSuffix(said, "Nothing was installed.\n") {
			t.Errorf("%s: %v %q", what, err, said)
		}
		if v.read("started") != "" || v.read(".memql-cockpit/bin/memql-cockpit") != "" {
			t.Errorf("%s: something was installed or started", what)
		}
		if left, _ := filepath.Glob(filepath.Join(v.home, ".memql-cockpit", ".download*")); len(left) != 0 {
			t.Errorf("%s: it left %q", what, left)
		}
	}
}

// A script that arrives in part does nothing at all, wherever it breaks off.
func TestADownloadThatBreaksOffDoesNothing(t *testing.T) {
	v := aVisitor(t, []byte(theProgram))
	whole := v.script()
	end := strings.LastIndex(whole, "main \"$@\"")
	if end < 0 || strings.TrimSpace(whole[end:]) != `main "$@"` {
		t.Fatal("the script does not end with its one call")
	}
	var cuts []int
	for i := range whole[:end+len(`main "$@`)] {
		if whole[i] == '\n' || i%101 == 0 || i >= end-3 && i != end+len("main") && i != end+len("main ") {
			cuts = append(cuts, i)
		}
	}
	for _, shell := range []string{"/bin/sh", "/bin/dash"} {
		if _, err := os.Stat(shell); err != nil {
			continue
		}
		for _, cut := range cuts {
			if said, _ := v.pipes(shell, whole[:cut]); len(v.has()) != 0 {
				t.Fatalf("%s: cut after %q it made %q and said %q", shell, whole[max(0, cut-30):cut], v.has(), said)
			}
		}
		if said, err := v.pipes(shell, whole); err != nil || !strings.HasSuffix(said, "connecting\n") {
			t.Errorf("%s: the whole script: %v %s", shell, err, said)
		}
		if err := os.RemoveAll(v.home); err != nil || os.Mkdir(v.home, 0700) != nil {
			t.Fatal(err)
		}
	}
}
func (v *visitor) script() string {
	v.t.Helper()
	handler, err := Handler(v.origin, []byte(theProgram))
	if err != nil {
		v.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", v.origin+Path, nil))
	return w.Body.String()
}

func TestWhatIsHandedOut(t *testing.T) {
	program := bytes.Repeat([]byte("program"), 1000)
	handler, err := Handler("https://os.example.test", program)
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *http.Response {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "https://os.example.test"+path, nil))
		return w.Result()
	}
	script := get("GET", "/fleet/cockpit")
	text, _ := io.ReadAll(script.Body)
	if script.StatusCode != 200 || script.Header.Get("Content-Type") != "text/plain; charset=utf-8" || script.Header.Get("Cache-Control") != "no-store" ||
		!bytes.HasPrefix(text, []byte("#!/bin/sh\n")) || bytes.Contains(text, []byte("@")) && strings.Contains(strings.ReplaceAll(string(text), `"$@"`, ""), "@") || !bytes.Contains(text, []byte("origin='https://os.example.test'\n")) {
		t.Errorf("the script: %d %v\n%s", script.StatusCode, script.Header, text)
	}
	got := get("GET", "/fleet/cockpit/program")
	if b, _ := io.ReadAll(got.Body); got.StatusCode != 200 || !bytes.Equal(b, program) || got.Header.Get("Content-Type") != "application/octet-stream" {
		t.Error("the program:", got.StatusCode, len(b))
	}
	for path, method := range map[string]string{"/fleet/cockpit/": "GET", "/fleet/cockpit/other": "GET", "/fleet/cockpit": "POST"} {
		if r := get(method, path); r.StatusCode < 400 {
			t.Error(method, path, r.StatusCode)
		}
	}
	if got := Command("https://os.example.test"); got != "curl -fsSL https://os.example.test/fleet/cockpit | sh" {
		t.Error(got)
	}
	// An address that could end the quotation it is written into is refused.
	for _, origin := range []string{"", "http://os.example.test", "https://os.example.test/", "https://os.example.test'; rm -rf ~; '", "https://os.example.test\n", "https://$(id)"} {
		if _, err := Handler(origin, program); err == nil {
			t.Errorf("a script for %q", origin)
		}
	}
	if _, err := Handler("https://os.example.test", nil); err == nil {
		t.Error("a script without a program")
	}
}

// What a node was built with is a program for the Macs it is meant for, and
// nothing else. A checkout has none, and then nothing is handed out.
func TestTheIncludedProgramIsForAMac(t *testing.T) {
	program := Program()
	if Included() != (len(program) > 0) {
		t.Fatal("whether a program is included")
	}
	if program == nil {
		t.Skip("this checkout has no program: make cockpit builds one")
	}
	if !bytes.HasPrefix(program, []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0, 0, 1}) {
		t.Errorf("it begins with % x, and is no program for Apple Silicon", program[:8])
	}
}

func TestTheScriptIsClean(t *testing.T) {
	check, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("needs shellcheck")
	}
	if out, err := exec.Command(check, "-s", "sh", "install.sh").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
