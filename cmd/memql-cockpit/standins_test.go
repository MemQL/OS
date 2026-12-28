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
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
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
	standInKeys    = "MEMQL_COCKPIT_TEST_NO_KEYS" // when set, the Keychain is locked
)

func TestMain(m *testing.M) {
	if home := os.Getenv(standInHome); home != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
	return &cockpit{
		root: filepath.Join(home, folder), self: self, out: out,
		runtime: os.Getenv(standInRuntime), roots: roots,
		inspect: func() (host.Info, error) {
			info := host.Info{Chip: "Apple M4 Max", System: "macOS 26.1", MemoryGB: 64, FreeBytes: 40 << 30, DiskBytes: 90 << 30}
			if memory > 0 {
				info.MemoryGB = memory
			}
			return info, nil
		},
		name: func() string { return "Studio Mac\n" },
		open: func(address string) error { return os.WriteFile(filepath.Join(home, "opened"), []byte(address), 0600) },
		keys: func(dir string) local.Vault {
			if os.Getenv(standInKeys) != "" {
				return noKeys{}
			}
			return local.FileVault{Dir: dir}
		},
		login: jobs{home}, every: 20 * time.Millisecond, start: 5 * time.Second,
	}
}

// noKeys is a Keychain that is locked.
type noKeys struct{}

func (noKeys) Put(string, string) error   { return errors.New("locked") }
func (noKeys) Get(string) (string, error) { return "", errors.New("locked") }
func (noKeys) Delete(string) error        { return errors.New("locked") }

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
	_ = syscall.Kill(pid, syscall.SIGTERM)
	return os.Remove(j.file(dir))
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
	lasts   time.Duration // how long there is to approve
	approve func(claim int) string
}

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
}

const smallModel = `{"name":"small:4b","digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":3000000000,"details":{"format":"gguf"}}`

func aMac(t *testing.T) *mac {
	t.Helper()
	m := &mac{t: t, home: t.TempDir(), models: smallModel, instance: &instance{lasts: 10 * time.Minute, approve: func(claim int) string {
		if claim < 3 {
			return `{"state":"waiting"}`
		}
		return addedAnswer
	}}}
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		models := m.models
		m.mu.Unlock()
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[`+models+`]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/chat":
			io.WriteString(w, `{"model":"small:4b","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n")
		}
	}))
	t.Cleanup(runtime.Close)
	m.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		defer m.mu.Unlock()
		if path := r.URL.Path; path != "/fleet/v1/join" && path != "/fleet/v1/joined" && r.Header.Get("Authorization") != "Bearer "+machineKey {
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
			m.asked = append(m.asked, ask)
			fmt.Fprintf(w, `{"request":"abc","url":"https://identity.example.test/approve?request=abc","number":"012345","asked":"%s","expires":"%s"}`,
				time.Now().UTC().Format(time.RFC3339Nano), time.Now().Add(m.lasts).UTC().Format(time.RFC3339))
		case "/fleet/v1/joined":
			if m.claims++; m.claims <= m.missed {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, m.approve(m.claims))
		case "/fleet/v1/work":
			m.offers = append(m.offers, string(body))
			m.mu.Unlock()
			select {
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
			}
			m.mu.Lock()
			io.WriteString(w, `{"nothing":true}`)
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
	for name, value := range map[string]string{standInHome: m.home, standInRoots: roots, standInRuntime: runtime.URL} {
		t.Setenv(name, value)
	}
	// Whatever a failed test left running ends with it.
	t.Cleanup(func() {
		left, _ := filepath.Glob(filepath.Join(m.home, "job-*"))
		for _, file := range left {
			if b, err := os.ReadFile(file); err == nil {
				if pid, err := strconv.Atoi(string(b)); err == nil {
					_ = syscall.Kill(pid, syscall.SIGKILL)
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

// left is every file that this Mac's MemQL Cockpit has.
func (m *mac) left() (files []string) {
	_ = filepath.WalkDir(filepath.Join(m.home, folder), func(path string, d os.DirEntry, err error) error {
		if err == nil {
			rel, _ := filepath.Rel(m.home, path)
			files = append(files, rel)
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
