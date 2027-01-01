//go:build unix

package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	handout "github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine/contract"
)

// The one command of the page, from the download to a Mac at work, as a person
// sees it. The instance is a local server that hands out this test's own program
// as MemQL Cockpit. The words are the promise of the guide (fleet/README.md).
func TestTheWholeWayWithOneCommand(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{NoDocker: true, Program: 160_000_000, Bytes: 9_870_000_000})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	w, _ := gzip.NewWriterLevel(&packed, gzip.BestSpeed)
	if _, err := w.Write(program); err != nil || w.Close() != nil {
		t.Fatal(err)
	}
	programs := fstest.MapFS{}
	for _, system := range []string{"darwin", "linux", "windows"} {
		for _, processor := range []string{"amd64", "arm64"} {
			programs["program/"+system+"-"+processor+".gz"] = &fstest.MapFile{Data: packed.Bytes()}
		}
	}
	handOut, err := handout.BundleHandler(m.URL, programs)
	if err != nil {
		t.Fatal(err)
	}
	machines := m.Config.Handler
	m.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handOut.ServeHTTP(w, r)
			return
		}
		machines.ServeHTTP(w, r)
	})
	tools := t.TempDir()
	for name, does := range map[string]string{"uname": "case $1 in -s) echo Darwin;; *) echo arm64;; esac", "sysctl": "echo 1", "sw_vers": "echo 26.1"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	types := func() string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", handout.CommandFor(m.URL, contract.Mac))
		cmd.Env = append(os.Environ(), "HOME="+m.home, "PATH="+tools+":"+os.Getenv("PATH"), "CURL_CA_BUNDLE="+os.Getenv(standInRoots))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		text := strings.ReplaceAll(string(out), strings.TrimPrefix(m.URL, "https://"), "os.example.test")
		return regexp.MustCompile(`until [0-9:]{5}\.`).ReplaceAllString(text, "until 14:32.")
	}
	if got := types(); got != theWholeWay {
		t.Errorf("a person sees\n%s\nwant\n%s", got, theWholeWay)
	}
	eventually(t, "it asks for work", func() bool { return m.count(func(i *instance) int { return len(i.offers) }) > 1 })
	m.readiness(readiness{})
	if got := types(); got != onceMore {
		t.Errorf("the second time a person sees\n%s\nwant\n%s", got, onceMore)
	}
	m.must("remove")
	if left := m.left(); len(left) != 0 {
		t.Error("left behind", left)
	}
	jobs, _ := filepath.Glob(filepath.Join(m.home, "job-*"))
	if entries, _ := os.ReadDir(m.home); len(jobs) != 0 || !slices.EqualFunc(entries, []string{"answer", "docker", "opened", "roots.pem"}, func(e os.DirEntry, name string) bool { return e.Name() == name }) {
		t.Error("the home still has", entries)
	}
}

const theWholeWay = `Getting MemQL Cockpit from os.example.test
Installed in ~/.memql-cockpit, for you only.

This Mac: Apple M4 Max, 64 GB of memory, macOS 26.1

  Inference  Yes. It can run AI models for your fleet.
  Workbench  Yes. It can run tools in a sealed container.

This is what happens now:
  - You approve this Mac with your passkey, in your browser.
  - Ollama is downloaded, the program that runs the models (160 MB).
  - The AI models that fit this Mac are downloaded: qwen3.5:4b and qwen3.5:9b (9.9 GB).
  - Docker Desktop is installed, which holds the workbench (about 620 MB).
  - You read Docker's terms in its window, and accept them if you agree. Docker Desktop is free for personal use, for education, and for companies with fewer than 250 people and less than $10 million a year. Others need one of Docker's paid plans.
  - The downloads go on in the background, and 96.6 GB are free.


To add "Studio Mac" to your fleet, approve it with your passkey on this page:
  https://identity.example.test/approve?request=abc

Type this number there:
  012345

Waiting for you, until 14:32. To stop, press Control-C.

Approved. "Studio Mac" is in the fleet of Jo Baker at "Example Bakery".
It works in the background, and starts again when you log in.

Installing Docker Desktop.
Docker runs.

This Mac gets ready now. That goes on by itself, so you can close this window.
To stop it, press Control-C.

Connected, and waiting for work.
  Inference  Ready.
  Workbench  Ready.

See how it stands:  ~/.memql-cockpit/bin/memql-cockpit status
Take a break:       ~/.memql-cockpit/bin/memql-cockpit pause
Remove it:          ~/.memql-cockpit/bin/memql-cockpit remove
`

const onceMore = `MemQL Cockpit is installed already.

This Mac is already connected to https://os.example.test.
  "Studio Mac" in the fleet of Jo Baker at "Example Bakery"

This Mac: Apple M4 Max, 64 GB of memory, macOS 26.1

  Inference  Yes. It can run AI models for your fleet.
  Workbench  Yes. It can run tools in a sealed container.

Connected, and waiting for work.
  Inference  Ready.
  Workbench  Ready.

See how it stands:  ~/.memql-cockpit/bin/memql-cockpit status
Take a break:       ~/.memql-cockpit/bin/memql-cockpit pause
Remove it:          ~/.memql-cockpit/bin/memql-cockpit remove
`
