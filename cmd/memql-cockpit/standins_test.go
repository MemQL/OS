package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
	"github.com/MemQL/OS/fleet/machine/setup"
)

// No test here touches this Mac's own home, Keychain or login jobs. The test's
// own program stands in for memql-cockpit: started with standInHome, it is the
// command with a home, a key store and login jobs of the test, so what a test
// starts is a program of its own, as on a real Mac.
const (
	standInHome    = "MEMQL_COCKPIT_TEST_HOME"
	standInRoots   = "MEMQL_COCKPIT_TEST_ROOTS"
	standInRuntime = "MEMQL_COCKPIT_TEST_RUNTIME"
	standInMemory  = "MEMQL_COCKPIT_TEST_MEMORY"
	standInSetup   = "MEMQL_COCKPIT_TEST_SETUP"
	// "all": the Keychain is locked, "later": once it was tried, "far": this window opens no
	// key and keeps none, as one of another computer on Windows
	standInKeys = "MEMQL_COCKPIT_TEST_NO_KEYS"
)

// theProgram is what it is called on this system.
var theProgram = (&cockpit{}).executable()

func TestMain(m *testing.M) {
	if home := os.Getenv(standInHome); home != "" {
		ctx, stop := untilStopped()
		err := standIn(home, os.Stdout).command(ctx, os.Args[1:])
		stop()
		if err != nil {
			fmt.Fprint(os.Stderr, "\n", sentence(err), "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func standIn(home string, out io.Writer) *cockpit {
	self, _ := os.Executable()
	roots := x509.NewCertPool()
	file, _ := os.ReadFile(os.Getenv(standInRoots))
	roots.AppendCertsFromPEM(file)
	memory, _ := strconv.Atoi(os.Getenv(standInMemory))
	root := filepath.Join(home, folder)
	getting := &readiness{home: home, folder: filepath.Join(root, "setup")}
	_ = json.Unmarshal([]byte(os.Getenv(standInSetup)), getting)
	return &cockpit{
		root: root, self: self, system: contract.Mac, out: out, still: true, setup: getting,
		ask: func(string) (string, bool) {
			b, err := os.ReadFile(filepath.Join(home, "answer"))
			return string(b), err == nil
		},
		runtime: os.Getenv(standInRuntime), roots: roots,
		inspect: func() (host.Info, error) {
			info := host.Info{Chip: "Apple M4 Max", System: "macOS 26.1", MemoryGB: 64, FreeBytes: 40 << 30}
			if memory > 0 {
				info.MemoryGB = memory
			}
			return info, nil
		},
		name: func() string { return "Studio Mac\n" },
		open: func(address string) error { return os.WriteFile(filepath.Join(home, "opened"), []byte(address), 0600) },
		keys: func(dir string) local.Vault {
			if no := os.Getenv(standInKeys); no != "" {
				return noKeys{trial: no == "later", far: no == "far"}
			}
			return local.FileVault{Dir: dir}
		},
		login: jobs{home}, every: 60 * time.Millisecond, start: 5 * time.Second,
		// Only Windows has a window like that. Here one is there with the folder "next".
		next: func(origin string, opens bool, options ...string) error {
			window := filepath.Join(home, "next", "window")
			if opens {
				return os.WriteFile(window, []byte(strings.Join(append([]string{origin}, options...), " ")), 0600)
			}
			if b, _ := os.ReadFile(window); strings.HasPrefix(string(b)+" ", origin+" ") {
				return os.Remove(window)
			}
			return nil
		},
	}
}

// readiness stands in for what gets a machine ready. What it is to be stands in
// the environment, so that the programs of a test that work in the background are
// the same. Docker is there once the file "docker" is, and the models are on their
// way as long as the file "slow" is there.
type readiness struct {
	home, folder          string
	NoModels, NoWorkbench string
	Program, Bytes        int64
	CardClosed            bool     // and stays so
	NoDocker              bool     // it is missing until it is installed
	Becomes               string   // what becomes of that: "", "advice", "restart" or "broken"
	Broken                string   // the reference to why the models are in trouble
	Left                  []string // what it cannot take away again
	Stuck                 bool     // it cannot take away anything
}

var theirDocker = setup.Found{Program: "/their/docker", End: "unix:///their.sock"}

func (r *readiness) docker() bool {
	_, err := os.Stat(filepath.Join(r.home, "docker"))
	return !r.NoDocker || err == nil
}
func (r *readiness) Docker(context.Context) error {
	if !r.docker() {
		return setup.ErrMissing
	}
	return nil
}
func (r *readiness) DockerBytes() int64 { return 620_000_000 }
func (r *readiness) Needs(ctx context.Context, _ host.Info) setup.Needs {
	n := setup.Needs{NoModels: r.NoModels, NoWorkbench: r.NoWorkbench, Models: []string{"qwen3.5:4b-q4_K_M", "qwen3.5:9b-q4_K_M"}, Bytes: r.Bytes, Program: r.Program, Room: 90 << 30, Docker: r.Docker(ctx), CardClosed: r.CardClosed}
	if n.Docker == nil {
		n.Found = theirDocker
	}
	return n
}
func (r *readiness) Install(_ context.Context, _ host.Info, talk setup.Talk) error {
	talk.Say("Installing Docker Desktop.")
	switch r.Becomes {
	case "advice":
		return setup.Advice("Only an administrator of this Mac can install Docker Desktop.")
	case "restart":
		return setup.ErrRestart
	case "broken":
		return errors.New("hdiutil: exit status 1: " + r.home + "/x is no image")
	}
	return os.WriteFile(filepath.Join(r.home, "docker"), nil, 0600)
}
func (r *readiness) OpenCard(context.Context, host.Info, setup.Talk) error {
	return setup.Advice("Only an administrator can open the graphics card.")
}
func (r *readiness) Bench(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
	return contract.Done{State: contract.Passed}, nil
}
func (r *readiness) Clear(ctx context.Context) ([]string, error) {
	if ctx.Err() != nil {
		return []string{"all of it, as it was told to stop"}, nil
	}
	if r.Stuck {
		return nil, errors.New("busy")
	}
	return r.Left, os.RemoveAll(r.folder)
}

// Keep says how the machine stands, as the real one does.
func (r *readiness) Keep(ctx context.Context, report func(context.Context, string, error) string) {
	if local.PrivateDir(r.folder) != nil {
		return
	}
	lock, err := local.TryLock(r.folder)
	if err != nil {
		return
	}
	defer lock.Close()
	defer os.Remove(filepath.Join(r.folder, "state"))
	part := func(why string, wanted bool, otherwise contract.Part) contract.Part {
		switch {
		case why != "":
			return contract.Part{State: contract.Unable, Why: why}
		case !wanted:
			return contract.Part{State: contract.Declined}
		}
		return otherwise
	}
	for ; ctx.Err() == nil; time.Sleep(20 * time.Millisecond) {
		wants, _ := setup.Agreed(r.folder)
		s := setup.State{Ollama: setup.Server(os.Getenv(standInRuntime))}
		models, bench := contract.Part{State: contract.Ready}, contract.Part{State: contract.Ready}
		if _, err := os.Stat(filepath.Join(r.home, "slow")); err == nil {
			models = contract.Part{State: contract.Getting, Percent: 34}
			s.Doing, s.Done, s.Total = "qwen3.5:9b-q4_K_M", 3_400_000_000, 10_000_000_000
		}
		if r.CardClosed {
			models = contract.Part{State: contract.Waiting, Why: contract.WhyCardClosed}
		}
		if r.Broken != "" {
			models = contract.Part{State: contract.Trouble, Reference: report(ctx, contract.StepModel, errors.New(r.Broken))}
		}
		if !r.docker() {
			bench = contract.Part{State: contract.Waiting, Why: contract.WhyMissing}
			if !wants.Booted.IsZero() || r.Becomes == "restart" {
				bench.Why = contract.WhyRestart
			}
		}
		s.System, s.Models, s.Workbench = contract.Mac, part(r.NoModels, len(wants.Models) > 0, models), part(r.NoWorkbench, wants.Workbench, bench)
		s.Heard.Models, s.Heard.Workbench = wants.Asked, wants.Asked
		b, _ := json.Marshal(s)
		_ = local.Write(r.folder, "state", b, true)
	}
}

// noKeys is a Keychain that is locked, but takes a trial perhaps. Windows says of a key
// that it cannot open what it says of one that is gone.
type noKeys struct{ trial, far bool }

func (n noKeys) Put(id, _ string) error {
	if n.trial && id == "trial" {
		return nil
	}
	return errors.New("locked")
}
func (n noKeys) Get(string) (string, error) {
	if n.far {
		return "", os.ErrNotExist
	}
	return "", errors.New("locked")
}
func (n noKeys) Delete(id string) error { return n.Put(id, "") }

// jobs starts what launchd would, and stops it.
type jobs struct{ home string }

func (j jobs) file(dir string) string { return filepath.Join(j.home, "job-"+filepath.Base(dir)) }
func (j jobs) Install(executable, dir string) error {
	if _, err := os.Lstat(j.file(dir)); err == nil {
		return nil
	}
	cmd := exec.Command(executable, "run", "--dir", dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return os.WriteFile(j.file(dir), []byte(strconv.Itoa(cmd.Process.Pid)), 0600)
}
func (j jobs) Uninstall(dir string) error {
	b, err := os.ReadFile(j.file(dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		return err
	}
	end(pid, false)
	return os.Remove(j.file(dir))
}

// Stay is what the test has written down for it.
func (j jobs) Stay() string {
	command, _ := os.ReadFile(filepath.Join(j.home, "stay"))
	return string(command)
}

// instance is one that a Mac asks to be added to. approve answers what became
// of a request, by how often it was asked.
type instance struct {
	*httptest.Server
	mu      sync.Mutex
	asked   []map[string]any
	claims  int
	offers  []string
	byes    int
	refuses int           // the status that every request to be added gets, or 0
	missed  int           // how many of the first questions what became of it get 401
	trouble []string      // what it was told of trouble
	older   bool          // it cannot be told of any
	gone    bool          // the machine was removed on the page
	paused  bool          // it is paused there
	lasts   time.Duration // how long there is to approve
	holds   time.Duration // how long it keeps a question for work when it has none
	approve func(claim int) string
}

const aReference = "ERR-0123456789abcdef0123456789abcdef"
const machineKey = "flm_KKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKK"
const addedAnswer = `{"state":"added","id":"abcdefghijklmnopqrstuvwx","key":"` + machineKey + `","company":"Example Bakery","owner":"Jo Baker"}`

func (i *instance) count(what func(*instance) int) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return what(i)
}

// mac is one Mac of a test, with its own home, and an Ollama with these models.
type mac struct {
	t    *testing.T
	home string
	*instance
	models string // the runtime's list, as JSON objects
	mute   bool   // none of them answers
}

const smallModel = `{"name":"small:4b","digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":3000000000,"details":{"format":"gguf"}}`

func aMac(t *testing.T) *mac {
	t.Helper()
	m := &mac{t: t, home: t.TempDir(), models: smallModel, instance: &instance{lasts: 10 * time.Minute, holds: 50 * time.Millisecond, approve: func(claim int) string {
		if claim < 3 {
			return `{"state":"waiting"}`
		}
		return addedAnswer
	}}}
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-MemQL-Cockpit-Version") != "" {
			t.Error("Cockpit version reached the runtime")
		}
		m.mu.Lock()
		models, mute := m.models, m.mute
		m.mu.Unlock()
		var asks struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&asks)
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[`+models+`]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/chat":
			if mute {
				w.WriteHeader(500)
				return
			}
			io.WriteString(w, `{"model":"`+asks.Model+`","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n")
		}
	}))
	t.Cleanup(runtime.Close)
	m.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		defer m.mu.Unlock()
		want := ""
		if r.URL.Path == "/fleet/v1/work" {
			want = contract.CockpitVersion
		}
		if got := r.Header.Get(contract.CockpitVersionHeader); got != want {
			t.Errorf("unexpected Cockpit version %q on %s", got, r.URL.Path)
		}
		if path := r.URL.Path; path != "/fleet/v1/join" && path != "/fleet/v1/joined" && path != "/fleet/v1/trouble" && r.Header.Get("Authorization") != "Bearer "+machineKey {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/fleet/v1/join":
			if m.refuses != 0 {
				w.WriteHeader(m.refuses)
				return
			}
			var ask map[string]any
			_ = json.Unmarshal(body, &ask)
			m.asked, m.gone = append(m.asked, ask), false
			fmt.Fprintf(w, `{"request":"abc","url":"https://identity.example.test/approve?request=abc","number":"012345","asked":"%s","expires":"%s"}`,
				time.Now().UTC().Format(time.RFC3339Nano), time.Now().Add(m.lasts).UTC().Format(time.RFC3339))
		case "/fleet/v1/joined":
			if m.claims++; m.claims <= m.missed {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, m.approve(m.claims))
		case "/fleet/v1/work":
			if m.gone || m.paused {
				w.WriteHeader(map[bool]int{true: http.StatusGone, false: http.StatusLocked}[m.gone])
				return
			}
			m.offers = append(m.offers, string(body))
			holds := m.holds
			m.mu.Unlock()
			select {
			case <-r.Context().Done():
			case <-time.After(holds):
			}
			m.mu.Lock()
			io.WriteString(w, `{"nothing":true}`)
		case "/fleet/v1/trouble":
			if m.older {
				w.WriteHeader(404)
				return
			}
			m.trouble = append(m.trouble, r.Header.Get("Authorization")+" "+string(body))
			io.WriteString(w, `{"reference":"`+aReference+`"}`)
		case "/fleet/v1/bye":
			m.byes++
			io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(m.Server.Close)
	roots := filepath.Join(m.home, "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: m.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	// They press Return.
	if err := os.WriteFile(filepath.Join(m.home, "answer"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{standInHome: m.home, standInRoots: roots, standInRuntime: runtime.URL} {
		t.Setenv(name, value)
	}
	// Whatever a failed test left running ends with it.
	t.Cleanup(func() {
		left, _ := filepath.Glob(filepath.Join(m.home, "job-*"))
		for _, file := range left {
			if b, err := os.ReadFile(file); err == nil {
				if pid, err := strconv.Atoi(string(b)); err == nil {
					end(pid, true)
				}
			}
		}
	})
	return m
}

// do runs one command in this process and returns what it said.
func (m *mac) do(args ...string) (string, error) {
	m.t.Helper()
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(m.t.Context(), 20*time.Second)
	defer cancel()
	err := standIn(m.home, &out).command(ctx, args)
	return out.String(), err
}
func (m *mac) must(args ...string) string {
	m.t.Helper()
	said, err := m.do(args...)
	if err != nil {
		m.t.Fatalf("%q: %v\n%s", args, err, said)
	}
	return said
}

// site is the instance as a person reads it.
func (m *mac) site() string { return strings.TrimPrefix(m.URL, "https://") }

// dir is the folder of this Mac's connection.
func (m *mac) dir() string {
	return filepath.Join(m.home, folder, "instances", strings.NewReplacer("https://", "", ":", "_").Replace(m.URL))
}

// turnedOff has nothing work in the background any more, as after a logout.
func (m *mac) turnedOff() {
	m.t.Helper()
	works := jobs{m.home}
	b, _ := os.ReadFile(works.file(m.dir()))
	pid, err := strconv.Atoi(string(b))
	if err = errors.Join(err, works.Uninstall(m.dir())); err != nil {
		m.t.Fatal(err)
	}
	logout(pid)
	eventually(m.t, "its program ends", func() bool { return !local.Locked(m.dir()) })
}

// left is every file that this Mac's MemQL Cockpit has.
func (m *mac) left() (files []string) {
	_ = filepath.WalkDir(filepath.Join(m.home, folder), func(path string, d os.DirEntry, err error) error {
		if err == nil {
			rel, _ := filepath.Rel(m.home, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}
func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for until := time.Now().Add(10 * time.Second); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("it never happened:", what)
		}
	}
}
