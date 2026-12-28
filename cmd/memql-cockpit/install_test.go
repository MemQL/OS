package main

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	handout "github.com/MemQL/OS/fleet/cockpit"
)

// The one command of the page, from the download to a Mac at work, as a person
// sees it. The instance is a local server that hands out this test's own program
// as MemQL Cockpit. The words are the promise of the guide (fleet/README.md).
func TestTheWholeWayWithOneCommand(t *testing.T) {
	m := aMac(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	handOut, err := handout.Handler(m.URL, program)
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
	for name, says := range map[string]string{"uname": "Darwin", "sysctl": "1", "sw_vers": "26.1"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\necho "+says+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	types := func() string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", handout.Command(m.URL))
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
	if got := types(); got != onceMore {
		t.Errorf("the second time a person sees\n%s\nwant\n%s", got, onceMore)
	}
	m.must("remove")
	if left := m.left(); len(left) != 0 {
		t.Error("left behind", left)
	}
	jobs, _ := filepath.Glob(filepath.Join(m.home, "job-*"))
	if entries, _ := os.ReadDir(m.home); len(jobs) != 0 || !slices.EqualFunc(entries, []string{"opened", "roots.pem"}, func(e os.DirEntry, name string) bool { return e.Name() == name }) {
		t.Error("the home still has", entries)
	}
}

const theWholeWay = `Getting MemQL Cockpit from os.example.test
Installed in ~/.memql-cockpit, for you only.

This Mac: Apple M4 Max, 64 GB of memory, macOS 26.1
Ollama is running. Testing a model, which can take two minutes.
small:4b works on this Mac.

To add "Studio Mac" to your fleet, approve it with your passkey on this page:
  https://identity.example.test/approve?request=abc

Type this number there:
  012345

Waiting for you, until 14:32. To stop, press Control-C.

Approved. "Studio Mac" is in the fleet of Jo Baker at "Example Bakery".
It works in the background, and starts again when you log in.
Connected, and waiting for work.

See how it stands:        ~/.memql-cockpit/bin/memql-cockpit status
Take a break:             ~/.memql-cockpit/bin/memql-cockpit pause
Remove it from this Mac:  ~/.memql-cockpit/bin/memql-cockpit remove
`

const onceMore = `MemQL Cockpit is installed already.

This Mac is already connected to https://os.example.test.
  "Studio Mac" in the fleet of Jo Baker at "Example Bakery"
If you removed it there, disconnect it here first and run the command again:
  ~/.memql-cockpit/bin/memql-cockpit disconnect https://os.example.test
`
