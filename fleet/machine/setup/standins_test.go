package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// The test's own program stands in for Ollama when it is started with
// standInOllama, which is the version that it says it is. It keeps the names of
// its models in OLLAMA_MODELS, or in the person's home. standInTrouble makes it
// fail in one way.
const (
	standInOllama  = "MEMQL_SETUP_TEST_OLLAMA"
	standInTrouble = "MEMQL_SETUP_TEST_TROUBLE"
	half           = ".partial" // a model that is not all there
)

func TestMain(m *testing.M) {
	if version := os.Getenv(standInOllama); version != "" && len(os.Args) == 2 {
		anOllama(version)
		return
	}
	os.Exit(m.Run())
}

func anOllama(version string) {
	trouble := os.Getenv(standInTrouble)
	if trouble == "ends" {
		fmt.Fprintln(os.Stderr, "Error: listen tcp: address already in use")
		os.Exit(1)
	}
	models := os.Getenv("OLLAMA_MODELS")
	if models == "" {
		home, _ := os.UserHomeDir()
		models = filepath.Join(home, "models")
	}
	_ = os.MkdirAll(models, 0700)
	// It throws away what is there of a download, as the real one does after an hour.
	if goesOn, _ := strconv.ParseBool(os.Getenv("OLLAMA_NOPRUNE")); !goesOn {
		parts, _ := filepath.Glob(filepath.Join(models, "*"+half))
		for _, part := range parts {
			_ = os.Remove(part)
		}
	}
	name := func(r *http.Request) string {
		var asks struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&asks)
		return filepath.Join(models, strings.ReplaceAll(asks.Model, ":", "@"))
	}
	var hangs atomic.Bool
	http.HandleFunc("/hang", func(http.ResponseWriter, *http.Request) { hangs.Store(true) })
	http.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		if hangs.Load() {
			<-r.Context().Done()
			return
		}
		fmt.Fprintf(w, `{"version":%q}`, version)
	})
	http.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		var list []map[string]string
		files, _ := os.ReadDir(models)
		for _, f := range files {
			info, err := f.Info()
			if err != nil || strings.HasSuffix(f.Name(), half) {
				continue
			}
			list = append(list, map[string]string{"name": strings.ReplaceAll(f.Name(), "@", ":"), "modified_at": info.ModTime().Format(time.RFC3339Nano)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
	})
	http.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(name(r)); err != nil {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"modelfile": "# FROM mine:latest\n\nFROM " + filepath.Join(models, "blobs", "sha256-0a") + "\nTEMPLATE x\n"})
	})
	http.HandleFunc("/api/pull", func(w http.ResponseWriter, r *http.Request) {
		file := name(r)
		say := func(line string) {
			io.WriteString(w, line+"\n")
			w.(http.Flusher).Flush()
		}
		say(`{"status":"pulling manifest"}`)
		_ = os.WriteFile(file+half, nil, 0600)
		say(`{"status":"pulling aa","digest":"sha256:aa","total":3000000000,"completed":1000000000}`)
		switch trouble {
		case "old":
			if os.Getenv("OLLAMA_NO_CLOUD") != "" {
				break // the copy is new enough
			}
			say(`{"error":"pull model manifest: 412: \n\nThe model you are pulling requires a newer version of Ollama.\n"}`)
			return
		case "full":
			say(`{"error":"write /models/blobs/x: no space left on device"}`)
			return
		case "slow", "checks":
			// It takes its time until the file "go on" is there: to fetch, and says the
			// same all along, or to check what it has.
			again := `{"status":"pulling aa","digest":"sha256:aa","total":3000000000,"completed":1000000000}`
			if trouble == "checks" {
				say(`{"status":"verifying sha256 digest"}`)
			}
			for r.Context().Err() == nil {
				if _, err := os.Stat(models + ".go on"); err == nil {
					break
				}
				if trouble == "slow" {
					say(again)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if r.Context().Err() != nil {
				return
			}
		case "line":
			say(`{"error":"max retries exceeded: dial tcp: lookup registry.ollama.ai: no such host"}`)
			return
		case "unknown":
			say(`{"error":"pull model manifest: file does not exist"}`)
			return
		case "breaks":
			// It gets through the third time.
			if _, err := os.Stat(models + ".2"); err != nil {
				if os.Rename(models+".1", models+".2") != nil {
					_ = os.WriteFile(models+".1", nil, 0600)
				}
				return
			}
		}
		say(`{"status":"pulling bb","digest":"sha256:bb","total":320000000,"completed":320000000}`)
		if err := errors.Join(os.Remove(file+half), os.WriteFile(file, nil, 0600)); err != nil {
			say(`{"error":"cannot write"}`)
			return
		}
		say(`{"status":"success"}`)
	})
	http.HandleFunc("/api/delete", func(w http.ResponseWriter, r *http.Request) {
		if os.Remove(name(r)) != nil {
			w.WriteHeader(404)
		}
	})
	http.HandleFunc("/crash", func(http.ResponseWriter, *http.Request) { os.Exit(2) })
	ends := make(chan os.Signal, 1)
	signal.Notify(ends, syscall.SIGTERM)
	go func() { <-ends; os.Exit(0) }()
	if err := http.ListenAndServe(os.Getenv("OLLAMA_HOST"), nil); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// aMachine is one with nothing on it: where Ollama's files come from, and an
// address where nothing answers yet.
func aMachine(t *testing.T) (Ollama, string) {
	t.Helper()
	t.Setenv(standInOllama, ollamaVersion)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// It starts the test's own program, and is no copy of it: macOS checks each program that
	// it has not seen before, and its service for that has crashed over so many copies. exec
	// keeps the process, so that whoever ends it ends the stand-in.
	program := "#!/bin/sh\nexec '" + strings.ReplaceAll(self, "'", `'\''`) + "' \"$@\"\n"
	kind, inside := ".tgz", "ollama"
	switch system() {
	case contract.Linux:
		kind, inside = ".tar.zst", "bin/ollama"
	case contract.Windows:
		kind, inside = ".zip", "ollama.exe"
		whole, err := os.ReadFile(self) // Windows starts no script by that name
		if err != nil {
			t.Fatal(err)
		}
		program = string(whole)
	}
	archived := packed(t, kind, map[string]string{inside: program}, nil)
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archived) }))
	t.Cleanup(shop.Close)
	theirs, err := address()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	folder := filepath.Join(home, "setup")
	o := NewOllama(system(), runtime.GOARCH == "arm64", false, home, folder, string(theirs))
	o.files, o.from, o.shop = quick(), shop.URL+"/", shop.URL+"/"
	o.free = func(string) (uint64, error) { return 300 << 30, nil }
	o.list = []archive{{"ollama-test" + kind, sum(archived), int64(len(archived)), 3 * int64(len(program))}}
	return o, folder
}

func system() string { return thisSystem() }

// unix is for a test about paths that no Windows has.
func unix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("not on Windows")
	}
}
