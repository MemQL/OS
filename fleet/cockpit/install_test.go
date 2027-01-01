package cockpit

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// theProgram stands in for MemQL Cockpit: it writes down how it was started and
// what it was given to read.
const theProgram = `#!/bin/sh
[ "$1" != help ] || exit 0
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
	system string // contract.Mac, or Linux
	origin string
	env    []string
	mu     sync.Mutex // its requests come from another process
	asked  []string
	told   []string // what the instance was told of trouble
	deaf   bool     // it cannot be told
}

const aReference = "ERR-0123456789abcdef0123456789abcdef"

// heard is what it has asked for since the last time.
func (v *visitor) heard() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	asked := v.asked
	v.asked = nil
	return asked
}

// packed are the programs of a node, all of them this one.
func packed(program string) fs.FS {
	all := fstest.MapFS{}
	for _, build := range builds {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = io.WriteString(w, program)
		_ = w.Close()
		all[file(build)] = &fstest.MapFile{Data: b.Bytes()}
	}
	return all
}

func aVisitor(t *testing.T, program string) *visitor {
	t.Helper()
	for _, tool := range []string{"curl", "shasum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs", tool)
		}
	}
	v := &visitor{t: t, home: t.TempDir(), tools: t.TempDir()}
	var handler http.Handler
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		v.asked = append(v.asked, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/fleet/v1/trouble" {
			v.told = append(v.told, string(body))
		}
		deaf := v.deaf
		v.mu.Unlock()
		switch {
		case r.URL.Path != "/fleet/v1/trouble":
			handler.ServeHTTP(w, r)
		case deaf:
			w.WriteHeader(503)
		default:
			io.WriteString(w, `{"reference":"`+aReference+`"}`)
		}
	}))
	t.Cleanup(server.Close)
	v.origin = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	var err error
	if handler, err = BundleHandler(v.origin, packed(program)); err != nil {
		t.Fatal(err)
	}
	// The test's certificate is for example.com and 127.0.0.1.
	v.origin = server.URL
	if handler, err = BundleHandler(v.origin, packed(program)); err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	v.env = []string{"HOME=" + v.home, "PATH=" + v.tools + ":" + os.Getenv("PATH"), "CURL_CA_BUNDLE=" + roots, "TMPDIR=" + os.TempDir()}
	v.isA(contract.Mac, "arm64")
	v.tool("sysctl", "echo 1")
	v.tool("sw_vers", "echo 26.1")
	v.tool("sudo", `echo "$*" >> "$HOME/sudo"`)
	v.tool("launchctl", `echo "$*" >> "$HOME/launchctl"`)
	return v
}

// isA has the visitor sit at a machine of this system and processor.
func (v *visitor) isA(system, processor string) {
	v.system = system
	says := map[string]string{contract.Mac: "Darwin", contract.Linux: "Linux"}[system]
	v.tool("uname", `case $1 in -s) echo `+says+`;; -m) echo `+processor+`;; -r) echo 6.14.0-37-generic;; esac`)
}

// tool replaces a command of this machine.
func (v *visitor) tool(name, does string) {
	v.t.Helper()
	if err := os.WriteFile(filepath.Join(v.tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
		v.t.Fatal(err)
	}
}

// types is the command of the page, with whatever is added to it.
func (v *visitor) types(more string) (string, error) {
	cmd := exec.Command("/bin/sh", "-c", CommandFor(v.origin, v.system)+more)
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
	v := aVisitor(t, theProgram)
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
	v := aVisitor(t, theProgram)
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

func TestAMachineThatCannotIsTold(t *testing.T) {
	for what, c := range map[string]struct{ tool, does, says string }{
		"another system":            {"uname", "echo FreeBSD", "MemQL Cockpit runs on a Mac, on Windows and on Linux."},
		"a shell on Windows":        {"uname", "echo MINGW64_NT-10.0-26100", "This is Windows. Open PowerShell"},
		"a Linux inside Windows":    {"uname", "case $1 in -r) echo 6.6.87.2-microsoft-standard-WSL2;; *) echo Linux;; esac", "This is a Linux inside Windows. Open PowerShell"},
		"a processor of long ago":   {"uname", "case $1 in -m) echo i686;; -r) echo 6.1.0;; *) echo Linux;; esac", "needs a 64-bit processor"},
		"an old macOS":              {"sw_vers", "echo 12.7.6", "needs macOS 13 or later. This Mac has macOS 12.7.6."},
		"an odd macOS":              {"sw_vers", "echo unknown", "does not say which macOS it has."},
		"an administrator":          {"id", "echo 0", "without sudo."},
		"a broken line":             {"curl.program", "exit 6", "The download did not arrive."},
		"a line that breaks":        {"curl.program", "echo half; exit 18", "The download did not arrive."},
		"another download":          {"curl.other", "", "is not the program that"},
		"a disk that takes nothing": {"mktemp", "exit 1", "This cannot write to "},
	} {
		v := aVisitor(t, theProgram)
		curl, _ := exec.LookPath("curl")
		script := `for last; do :; done; case $last in */program/*) %s;; *) exec ` + curl + ` "$@";; esac`
		switch c.tool {
		case "curl.program":
			v.tool("curl", strings.Replace(script, "%s", c.does, 1))
		case "curl.other":
			v.tool("curl", strings.Replace(script, "%s", "echo other", 1))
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

// Every machine gets the program of its own system and processor.
func TestEachMachineGetsItsOwnProgram(t *testing.T) {
	for _, c := range []struct{ system, processor, tool, does, gets string }{
		{contract.Mac, "arm64", "", "", "darwin-arm64"},
		{contract.Mac, "x86_64", "", "", "darwin-arm64"},              // a shell under Rosetta
		{contract.Mac, "arm64", "sysctl", "exit 127", "darwin-arm64"}, // a window that does not find the system's tools
		{contract.Mac, "x86_64", "sysctl", "exit 1", "darwin-amd64"},
		{contract.Linux, "x86_64", "", "", "linux-amd64"},
		{contract.Linux, "aarch64", "", "", "linux-arm64"},
	} {
		v := aVisitor(t, theProgram)
		v.isA(c.system, c.processor)
		if c.tool != "" {
			v.tool(c.tool, c.does)
		}
		said, err := v.types("")
		if asked := v.heard(); err != nil || !slices.Equal(asked, []string{"GET /fleet/cockpit", "GET /fleet/cockpit/program/" + c.gets}) || v.read("started") == "" {
			t.Errorf("%s: %v %q, and it asked for %q", c.gets, err, said, asked)
		}
	}
}

// Some ways to install curl on Linux keep it out of folders whose names begin with a
// dot, also where something else has opened the file for it.
func TestACurlThatIsKeptOutOfHiddenFolders(t *testing.T) {
	v := aVisitor(t, theProgram)
	curl, _ := exec.LookPath("curl")
	v.tool("curl", `for a; do case $a in -o | --output) exit 23;; esac; done; [ ! -f /dev/stdout ] || exit 23; exec `+curl+` "$@"`)
	if said, err := v.types(""); err != nil || !strings.HasSuffix(said, "Installed in ~/.memql-cockpit, for you only.\n\nconnecting\n") {
		t.Error(err, said)
	}
}

// A Linux without curl has wget, and one without shasum has sha256sum.
func TestALinuxWithOtherTools(t *testing.T) {
	wget, err := exec.LookPath("wget")
	if err != nil {
		t.Skip("needs wget")
	}
	v := aVisitor(t, theProgram)
	v.isA(contract.Linux, "x86_64")
	// Only what is named here is there.
	for _, tool := range []string{"sh", "id", "mkdir", "chmod", "mktemp", "mv", "rm", "cat", "tr", "awk", "sed", "test"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(v.tools, tool)); err != nil {
			t.Fatal(err)
		}
	}
	shasum, _ := exec.LookPath("shasum")
	v.tool("sha256sum", `exec `+shasum+` -a 256 "$@"`)
	v.tool("wget", `exec `+wget+` --no-check-certificate "$@"`)
	for i, setting := range v.env {
		if strings.HasPrefix(setting, "PATH=") {
			v.env[i] = "PATH=" + v.tools
		}
	}
	if said, err := v.types(""); err != nil || !strings.HasSuffix(said, "Installed in ~/.memql-cockpit, for you only.\n\nconnecting\n") {
		t.Error(err, said)
	}
}

// What nobody expected goes to the instance, and the person sees the reference to
// it and nothing else.
func TestTroubleOfTheScriptHasAReference(t *testing.T) {
	broken := "#!/bin/sh\necho \"$0: cannot 'execute' \\\"binary\\\"\" >&2\nexit 126\n"
	v := aVisitor(t, broken)
	said, err := v.types("")
	site := strings.TrimPrefix(v.origin, "https://")
	want := "Getting MemQL Cockpit from " + site + "\nSomething went wrong on this Mac. Nothing was installed.\nContact an administrator of " + site + " with this reference:\n  " + aReference + "\n"
	if err == nil || said != want {
		t.Errorf("%v\n%s\nwant\n%s", err, said, want)
	}
	var report contract.Report
	if len(v.told) != 1 || json.Unmarshal([]byte(v.told[0]), &report) != nil || !report.Plain() || report.Step != contract.StepScript || report.System != contract.Mac ||
		!strings.HasPrefix(report.Detail, "darwin-arm64: HOME/.memql-cockpit/.download.") || !strings.Contains(report.Detail, "cannot execute binary") || strings.Contains(report.Detail, v.home) {
		t.Errorf("the instance was told %q", v.told)
	}
	if left := v.has(); !slices.Equal(left, []string{".memql-cockpit", ".memql-cockpit/bin"}) {
		t.Error("it left", left)
	}
	v.mu.Lock()
	v.deaf = true
	v.mu.Unlock()
	if said, err := v.types(""); err == nil || !strings.HasSuffix(said, "Something went wrong on this Mac. Nothing was installed.\n"+site+" could not be told of it. Run the command again in a while.\n") {
		t.Errorf("%v %s", err, said)
	}
}

// A script that arrives in part does nothing at all, wherever it breaks off.
func TestADownloadThatBreaksOffDoesNothing(t *testing.T) {
	v := aVisitor(t, theProgram)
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
	handler, err := BundleHandler(v.origin, packed(theProgram))
	if err != nil {
		v.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", v.origin+Path, nil))
	return w.Body.String()
}

func TestWhatIsHandedOut(t *testing.T) {
	program := strings.Repeat("program", 1000)
	handler, err := BundleHandler("https://os.example.test", packed(program))
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *http.Response {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "https://os.example.test"+path, nil))
		return w.Result()
	}
	if len(Paths()) != 8 {
		t.Error("it answers", Paths())
	}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(program)))
	for _, path := range Paths() {
		got := get("GET", path)
		body, _ := io.ReadAll(got.Body)
		if got.StatusCode != 200 || got.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", path, got.StatusCode, got.Header)
		}
		if !Script(path) {
			if string(body) != program || got.Header.Get("Content-Type") != "application/octet-stream" || got.Header.Get("Content-Length") != "7000" {
				t.Errorf("%s: %d bytes, %v", path, len(body), got.Header)
			}
			continue
		}
		// Every blank is filled in.
		text := strings.NewReplacer(`"$@"`, "", "@{ ", "", "@args", "").Replace(string(body))
		if got.Header.Get("Content-Type") != "text/plain; charset=utf-8" || strings.Contains(text, "@") || !strings.Contains(text, "origin = 'https://os.example.test'\n") && !strings.Contains(text, "origin='https://os.example.test'\n") || !strings.Contains(text, sum) {
			t.Errorf("%s:\n%s", path, text)
		}
	}
	for path, method := range map[string]string{"/fleet/cockpit/": "GET", "/fleet/cockpit/other": "GET", "/fleet/cockpit/program": "GET", "/fleet/cockpit/program/beos-amd64": "GET", "/fleet/cockpit": "POST"} {
		if r := get(method, path); r.StatusCode < 400 {
			t.Error(method, path, r.StatusCode)
		}
	}
	for system, want := range map[string]string{
		contract.Mac:     "curl -fsSL https://os.example.test/fleet/cockpit | sh",
		contract.Windows: "irm https://os.example.test/fleet/cockpit/windows | iex",
		contract.Linux:   "(curl -fsSL https://os.example.test/fleet/cockpit || wget -qO- https://os.example.test/fleet/cockpit) | sh",
	} {
		if got := CommandFor("https://os.example.test", system); got != want {
			t.Error(got)
		}
	}
	// An address that could end the quotation it is written into is refused.
	for _, origin := range []string{"", "http://os.example.test", "https://os.example.test/", "https://os.example.test'; rm -rf ~; '", "https://os.example.test\n", "https://$(id)"} {
		if _, err := BundleHandler(origin, packed(program)); err == nil {
			t.Errorf("a script for %q", origin)
		}
	}
	// A node has the program for every machine or hands out none.
	some := packed(program).(fstest.MapFS)
	delete(some, file("linux-arm64"))
	for _, in := range []fs.FS{nil, fstest.MapFS{}, some} {
		if _, err := BundleHandler("https://os.example.test", in); err == nil {
			t.Error("a script without a program")
		}
	}
}

// What a node was built with are programs for the machines they are meant for, and
// nothing else. A checkout has none, and then nothing is handed out.
func TestTheIncludedProgramsAreForTheirMachines(t *testing.T) {
	in := Programs()
	if in == nil {
		t.Skip("this checkout has no programs: make cockpit builds them")
	}
	for build, begins := range map[string]string{
		"darwin-amd64": "\xcf\xfa\xed\xfe\x07\x00\x00\x01", "darwin-arm64": "\xcf\xfa\xed\xfe\x0c\x00\x00\x01",
		"linux-amd64": "\x7fELF\x02\x01", "linux-arm64": "\x7fELF\x02\x01", "windows-amd64": "MZ", "windows-arm64": "MZ",
	} {
		var program bytes.Buffer
		if _, err := unpack(&program, in, build); err != nil || !strings.HasPrefix(program.String(), begins) {
			t.Errorf("%s: %v, and it begins with % x", build, err, program.Bytes()[:min(8, program.Len())])
			continue
		}
		b := program.Bytes()
		var kind uint16
		switch {
		case strings.HasPrefix(build, "linux"):
			kind = binary.LittleEndian.Uint16(b[18:])
		case strings.HasPrefix(build, "windows"):
			kind = binary.LittleEndian.Uint16(b[binary.LittleEndian.Uint32(b[0x3c:])+4:])
		}
		if want := map[string]uint16{"linux-amd64": 62, "linux-arm64": 183, "windows-amd64": 0x8664, "windows-arm64": 0xaa64}[build]; kind != want {
			t.Errorf("%s is for the processor %#x", build, kind)
		}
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

// The same script takes MemQL Cockpit away, also where its program is broken or gone.
func TestTheScriptRemovesToo(t *testing.T) {
	v := aVisitor(t, theProgram)
	if said, err := v.types(" -s -- remove"); err != nil || !strings.Contains(said, "There is nothing to remove.") || len(v.has()) != 0 {
		t.Errorf("where it is not: %v %s, and the home has %v", err, said, v.has())
	}
	if _, err := v.types(""); err != nil {
		t.Fatal(err)
	}
	for _, broken := range []bool{false, true} {
		for _, does := range []string{"remove", "remove --keep-data"} {
			if broken {
				if err := os.WriteFile(filepath.Join(v.home, ".memql-cockpit/bin/memql-cockpit"), []byte("broken"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if said, err := v.types(" -s -- " + does); err != nil || !strings.HasSuffix(v.read("started"), "\n"+does+"\n") {
				t.Errorf("%s: %v %s, and it started %q", does, err, said, v.read("started"))
			}
		}
	}
	for system, want := range map[string]string{
		contract.Mac:     "curl -fsSL https://os.example.test/fleet/cockpit | sh -s -- remove",
		contract.Windows: "& ([scriptblock]::Create((irm https://os.example.test/fleet/cockpit/windows))) remove",
	} {
		command := CommandFor("https://os.example.test", system)
		if got := Remove(command, system, false); got != want || Remove(command, system, true) != want+" --keep-data" {
			t.Error(system, got)
		}
	}
}
