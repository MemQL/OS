package setup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

const aDocker = `{"ID":"d","OSType":"linux","ServerVersion":"29.0","NCPU":4,"MemTotal":8000000000,"MemoryLimit":true,"PidsLimit":true,"CpuCfsQuota":true}`

// What is sent to a workbench is the command and the files, through its input. No folder of
// the machine and no network are named, and whatever happens, no workbench stays.
func TestAWorkbenchForOneCommand(t *testing.T) {
	var ran [][]string
	var got []byte
	said, failed := `{"state":"passed","exit":0,"seconds":0.5,"output":"fine\n","cut":false}`, error(nil)
	d := Docker{OS: contract.Linux, Home: "/home/jo", Folder: t.TempDir(), link: func(string) (string, error) { return "", os.ErrNotExist }, there: func(string) bool { return true }}
	d.run = func(_ context.Context, _ []string, _ string, args ...string) (string, error) {
		ran = append(ran, args)
		if slices.Contains(args, "info") {
			return aDocker, nil
		}
		return "", nil
	}
	d.feed = func(_ context.Context, _ []string, in io.Reader, _ string, args ...string) ([]byte, error) {
		ran = append(ran, args)
		got, _ = io.ReadAll(in)
		return []byte(said), failed
	}
	step := contract.Step{Name: "one", Run: []string{"sh", "-c", "echo $HOME; rm -rf /"}}
	done, err := d.Do(t.Context(), []byte("packed"), step, 30*time.Second)
	if err != nil || done != (contract.Done{State: contract.Passed, Seconds: 0.5, Output: "fine\n"}) {
		t.Fatal(done, err)
	}
	line, files, _ := bytes.Cut(got, []byte("\n"))
	var ask struct {
		Run     []string
		Seconds int
	}
	if json.Unmarshal(line, &ask) != nil || !slices.Equal(ask.Run, step.Run) || ask.Seconds != 30 || string(files) != "packed" {
		t.Errorf("the workbench reads %s", got)
	}
	args := ran[len(ran)-1]
	for _, must := range []string{"--interactive", "--rm", "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=128", "--memory=1536m", "--memory-swap=1536m", "--cpus=1", "--user=65532:65532", "--pull=never", Image} {
		if !slices.Contains(args, must) {
			t.Errorf("it starts without %s: %q", must, args)
		}
	}
	for _, never := range []string{"--volume", "-v", "--mount", "--privileged", "--env-file", "rm -rf"} {
		if slices.ContainsFunc(args[:len(args)-1], func(arg string) bool { return strings.Contains(arg, never) && (never != "-v" || arg == never) }) {
			t.Errorf("it starts with %s: %q", never, args)
		}
	}
	name := args[slices.Index(args, "--name")+1]

	for what, words := range map[string]string{"nothing": "", "something else": "sealed", "more than an end": `{"state":"passed","who":"me"}`, "an end that cannot be": `{"state":"passed","exit":3}`} {
		said = words
		if done, err := d.Do(t.Context(), nil, step, time.Second); err == nil || done != (contract.Done{}) {
			t.Errorf("%s: %+v", what, done)
		}
	}
	failed = errors.New("exit status 137")
	if _, err := d.Do(t.Context(), nil, step, time.Second); err != failed {
		t.Error(err)
	}
	if last := ran[len(ran)-1]; !slices.Contains(last, "rm") || !slices.Contains(last, "--force") || last[len(last)-1] == name || !strings.HasPrefix(last[len(last)-1], "memql-workbench-") {
		t.Error("what was cut off is still there", last)
	}
}

// pack is the files of a job.
func pack(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zip := gzip.NewWriter(&buf)
	out := tar.NewWriter(zip)
	for name, text := range files {
		if err := out.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0700, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = out.Write([]byte(text))
	}
	if err := errors.Join(out.Close(), zip.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The real thing: commands in the workbenches of this machine's Docker.
func TestRealCommands(t *testing.T) {
	dir := live(t)
	home, _ := os.UserHomeDir()
	d := NewDocker(thisSystem(), home, filepath.Join(dir, "docker"))
	e, err := d.Look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Prepare(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	files := pack(t, map[string]string{"a.txt": "words\n", "deep/run.sh": "#!/bin/sh\necho from a file\n"})
	sh := func(line string) contract.Step {
		return contract.Step{Name: "one", Run: []string{"/bin/sh", "-euc", line}}
	}
	for name, c := range map[string]struct {
		step   contract.Step
		files  []byte
		limit  time.Duration
		state  string
		exit   int
		output string // a part of it
		cut    bool
	}{
		"it reads its files":         {step: sh("cat a.txt; deep/run.sh; pwd"), state: "passed", output: "words\nfrom a file\n/workspace\n"},
		"it fails":                   {step: sh("echo before; exit 7; echo after"), state: "failed", exit: 7, output: "before\n"},
		"what it says to both":       {step: sh("echo one; echo two >&2"), state: "passed", output: "one\ntwo\n"},
		"it writes in its folder":    {step: sh("echo x > new; cat new"), state: "passed", output: "x\n"},
		"it changes the system":      {step: sh("echo x > /usr/new"), state: "failed", exit: 2, output: "Read-only file system"},
		"it wants the network":       {step: contract.Step{Name: "n", Run: []string{"python3", "-c", "import socket; socket.create_connection(('1.1.1.1', 443), 3)"}}, state: "failed", exit: 1, output: "Network is unreachable"},
		"it is nobody":               {step: sh("id -u"), state: "passed", output: "65532\n"},
		"there is no such program":   {step: contract.Step{Name: "n", Run: []string{"no-such-program"}}, state: "failed", exit: 127, output: "could not start"},
		"it takes too long":          {step: sh("echo begun; sleep 60"), limit: 2 * time.Second, state: "timed_out", output: "begun\n"},
		"it leaves a program behind": {step: sh("sleep 60 & echo gone"), state: "passed", output: "gone\n"},
		"it writes without an end":   {step: sh("yes no | head -c 3000000; echo; echo last; exit 1"), state: "failed", exit: 1, output: "\nlast\n", cut: true},
		"it writes no text":          {step: sh(`printf '\377\000\001'; exit 1`), state: "failed", exit: 1, output: "�\x00\x01"},
		"it takes all memory":        {step: contract.Step{Name: "n", Run: []string{"python3", "-c", "a = bytearray(3 << 30)\nfor i in range(0, len(a), 4096): a[i] = 1"}}, state: "failed", exit: -9},
		"files that are none":        {step: sh("true"), files: []byte("no archive"), state: "failed", exit: 125, output: "could not be unpacked"},
		"files that leave it":        {step: sh("true"), files: pack(t, map[string]string{"../../etc/x": "x"}), state: "failed", exit: 125, output: "could not be unpacked"},
		"files that are too large":   {step: sh("true"), files: pack(t, map[string]string{"big": strings.Repeat("0", 300<<20)}), state: "failed", exit: 125, output: "could not be unpacked"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if c.files == nil {
				c.files = files
			}
			if c.limit == 0 {
				c.limit = 30 * time.Second
			}
			began := time.Now()
			done, err := d.Do(t.Context(), c.files, c.step, c.limit)
			if err != nil || done.State != c.state || done.Exit != c.exit || !strings.Contains(done.Output, c.output) || done.Cut != c.cut {
				t.Errorf("after %v: %s %d %v, %d bytes: %.300q (%v)", time.Since(began), done.State, done.Exit, done.Cut, len(done.Output), done.Output, err)
			}
			if time.Since(began) > 25*time.Second {
				t.Error("it took", time.Since(began))
			}
		})
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if done, err := d.Do(ctx, nil, sh("sleep 60"), 50*time.Second); err == nil {
			t.Error("one that was cancelled ended", done)
		}
		cancel()
		said, err := exec.Command(e.Program, "--host", e.End, "ps", "--all", "--quiet", "--filter", "label=io.memql.workbench=1").Output()
		if err != nil || len(bytes.TrimSpace(said)) != 0 {
			t.Errorf("workbenches that stayed: %s (%v)", said, err)
		}
	})
}
