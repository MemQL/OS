package setup

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

const aReference = "ERR-0123456789abcdef0123456789abcdef"

// engine is a Docker of a test. It is what docker info says, or "" when it does
// not run.
type engine struct {
	mu     sync.Mutex
	info   string
	image  bool
	bench  string // what a workbench says, "sealed" when it is
	pull   string // why its image does not come
	closes bool   // Docker is closed while it fetches
	groups string // the person's, on Linux
	now    string // those that this program is in, or "" where that is not said
	starts int
	asked  []string
}

const goodDocker = `{"ID":"d1","OSType":"linux","ServerVersion":"29.8.2","NCPU":8,"MemTotal":8000000000,"MemoryLimit":true,"PidsLimit":true,"CpuCfsQuota":true}`

func (e *engine) run(_ context.Context, _ []string, program string, args ...string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	line := strings.Join(args, " ")
	e.asked = append(e.asked, line)
	switch {
	case program == "sh":
		return e.groups + "\n", nil
	case program == "id":
		return e.now + "\n", nil
	case !strings.HasPrefix(filepath.Base(program), "docker"):
		e.starts++
		return "", nil
	case strings.HasPrefix(line, "context"):
		return "unix:///run/test.sock\n", nil
	case e.info == "":
		return "", errors.New("cannot connect")
	case strings.Contains(line, " info "):
		return e.info, nil
	case strings.Contains(line, "image inspect") && !e.image:
		return "", errors.New("no such image")
	case strings.Contains(line, " pull ") && e.pull != "":
		if e.closes {
			e.info = ""
		}
		return "", errors.New("exit status 1: " + e.pull)
	case strings.Contains(line, " pull "):
		e.image = true
	case strings.Contains(line, " image rm "):
		e.image = false
	case strings.Contains(line, " run "):
		if e.bench != "sealed" {
			return "", errors.New("exit status 1: " + e.bench)
		}
		return "sealed\n", nil
	}
	return "", nil
}
func (e *engine) be(change func(*engine)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change(e)
}

// aKeeper is one at a machine that can do everything, with a Docker that runs.
func aKeeper(t *testing.T) (*Keeper, *engine) {
	t.Helper()
	o, folder := aMachine(t)
	e := &engine{info: goodDocker, bench: "sealed"}
	bin := t.TempDir()
	name := "docker"
	if system() == contract.Windows {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	info := host.Info{Kind: contract.Mac, ARM: true, Chip: "Apple M4 Max", System: "macOS 27.2", MemoryGB: 64, FreeBytes: 40 << 30}
	k := &Keeper{Folder: folder, System: system(), Ollama: o, Inspect: func() (host.Info, error) { return info, nil }, Pace: 10 * time.Millisecond,
		Docker: Docker{OS: contract.Mac, Home: t.TempDir(), Folder: filepath.Join(folder, "docker"), run: e.run, there: func(string) bool { return false }, link: noLink},
		Report: func(context.Context, string, error) string { return aReference }}
	return k, e
}

func noLink(string) (string, error) { return "", os.ErrInvalid }

// theirOwn makes it a Linux with a Docker of the person's own.
func theirOwn(k *Keeper) {
	k.Docker.OS = contract.Linux
	k.Docker.there = func(path string) bool {
		return path == filepath.Join(k.Docker.Home, ".config/systemd/user/docker.service")
	}
}

// runs has the Keeper work until the test ends, or stop is called.
func runs(t *testing.T, k *Keeper) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); k.Run(ctx) }()
	stop = func() { cancel(); <-ended }
	t.Cleanup(stop)
	return stop
}

func until(t *testing.T, k *Keeper, what string, is func(State) bool) State {
	t.Helper()
	var s State
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var alive bool
		if s, alive = Look(k.Folder); alive && is(s) {
			return s
		}
		if time.Now().After(end) {
			t.Fatalf("it never happened: %s. It stands at %+v", what, s)
		}
	}
}

func ready(s State) bool {
	return s.Models.State == contract.Ready && s.Workbench.State == contract.Ready
}

var all = []string{contract.Models[0].Name, contract.Models[1].Name, contract.Models[2].Name}

// A machine with nothing on it gets everything by itself, and nothing outside of
// its folder. What the person deletes stays deleted until they ask again.
func TestFromNothingToReady(t *testing.T) {
	k, e := aKeeper(t)
	agree(t, k, all, true)
	stop := runs(t, k)
	s := until(t, k, "everything is ready", ready)
	if !s.Plain() || s.Doing != "" || s.Ollama == "" || s.Ollama == k.Ollama.Theirs {
		t.Errorf("%+v", s)
	}
	names, err := s.Ollama.names(t.Context())
	if err != nil || len(names) != 3 {
		t.Error(names, err)
	}
	home, _ := os.UserHomeDir()
	if files, _ := os.ReadDir(home); len(files) != 1 {
		t.Error("it wrote outside of its folder", files)
	}
	if left, _ := filepath.Glob(filepath.Join(k.Ollama.Folder, "ollama-*")); len(left) != 0 {
		t.Error("the archive is still there", left)
	}
	e.be(func(e *engine) {
		if !slices.ContainsFunc(e.asked, func(a string) bool {
			return strings.Contains(a, "--network=none") && strings.Contains(a, "--read-only")
		}) {
			t.Error("the workbench was not tested")
		}
	})

	if err := s.Ollama.drop(t.Context(), all[1]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if names, _ := s.Ollama.names(t.Context()); names[all[1]] {
		t.Error("it fetched again what the person deleted")
	}
	agree(t, k, all, true)
	until(t, k, "it is there again", func(State) bool { names, _ := s.Ollama.names(t.Context()); return names[all[1]] })
	// It stays deleted too if they had run the command once more while it was there.
	wants := agree(t, k, all, true)
	until(t, k, "it has seen it", func(s State) bool { return s.Knows(wants) && ready(s) })
	if err := s.Ollama.drop(t.Context(), all[1]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if names, _ := s.Ollama.names(t.Context()); names[all[1]] {
		t.Error("it fetched again what the person deleted after they had asked twice")
	}
	// Whoever deletes all of them wants none.
	for _, name := range []string{all[0], all[2]} {
		if err := s.Ollama.drop(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}
	until(t, k, "it has none", func(s State) bool { return s.Models.State == contract.Declined })
	agree(t, k, all, true)
	until(t, k, "all are there again", func(State) bool { names, _ := s.Ollama.names(t.Context()); return len(names) == 3 })

	// It ends with the Keeper, and starts with the next one, which fetches nothing.
	stop()
	if s.Ollama.Version(t.Context()) != "" {
		t.Error("Ollama still answers")
	}
	if _, alive := Look(k.Folder); alive {
		t.Error("nobody is at work, and the state says so")
	}
	k.Ollama.from = "http://127.0.0.1:1/"
	next := &Keeper{Folder: k.Folder, System: k.System, Inspect: k.Inspect, Ollama: k.Ollama, Docker: k.Docker, Report: k.Report, Pace: k.Pace}
	stop = runs(t, next)
	until(t, next, "ready again", ready)
	stop()
	if left, err := Clear(t.Context(), k.Folder, k.Ollama, k.Docker); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
	if files, _ := os.ReadDir(home); len(files) != 0 {
		t.Error("it left", files)
	}
	if e.image {
		t.Error("the image is still there")
	}
}

// theirs is an Ollama of the person's own, which they open and close.
type theirs struct {
	t   *testing.T
	at  Server
	dir string // its models
	end func()
}

func their(t *testing.T, k *Keeper, models ...string) *theirs {
	t.Helper()
	o := &theirs{t: t, at: k.Ollama.Theirs, dir: t.TempDir(), end: func() {}}
	t.Cleanup(func() { o.end() })
	for _, name := range models {
		if err := os.WriteFile(o.file(name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

func (o *theirs) file(model string) string {
	return filepath.Join(o.dir, strings.ReplaceAll(model, ":", "@"))
}

// opens has it answer, as one of this version.
func (o *theirs) opens(version string) {
	o.t.Helper()
	self, _ := os.Executable()
	cmd := exec.Command(self, "serve")
	cmd.Env = append(os.Environ(), standInOllama+"="+version, "OLLAMA_MODELS="+o.dir, "OLLAMA_HOST="+strings.TrimPrefix(string(o.at), "http://"))
	if err := cmd.Start(); err != nil {
		o.t.Fatal(err)
	}
	o.end = func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); o.end = func() {} }
	for o.at.Version(o.t.Context()) == "" {
		time.Sleep(5 * time.Millisecond)
	}
}

// The person's own Ollama is used as it is while it runs, is never started, and gets
// back to what it was.
func TestThePersonsOwnOllama(t *testing.T) {
	k, _ := aKeeper(t)
	o := their(t, k, "mine:latest", all[0])
	o.opens(ollamaVersion)
	k.Ollama.from = "http://127.0.0.1:1/" // so it fetches no copy
	told := 0
	k.Report = func(context.Context, string, error) string { told++; return aReference }
	agree(t, k, all[:2], false)
	stop := runs(t, k)
	works := func(s State) bool { return s.Models.State == contract.Ready }
	s := until(t, k, "the models are ready", works)
	if s.Workbench.State != contract.Declined || s.Ollama != o.at {
		t.Errorf("%+v", s)
	}
	if got := remembered(k.Folder).Got; len(got) != 1 || got[all[1]].IsZero() {
		t.Error("it fetched", got)
	}
	// One of theirs that they delete stays deleted.
	if err := os.Remove(o.file(all[0])); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(o.file(all[0])); err == nil {
		t.Error("it fetched what they deleted")
	}
	// They close it: then it says so, does nothing else, and goes on when it is there again.
	closed := contract.Part{State: contract.Waiting, Why: contract.WhyStopped}
	o.end()
	until(t, k, "it sees that theirs is closed", func(s State) bool { return s.Models == closed })
	o.opens(ollamaVersion)
	until(t, k, "it is ready again", works)
	// The same after a restart of the machine, on which theirs is not opened.
	o.end()
	stop()
	stop = runs(t, k)
	until(t, k, "it waits for theirs", func(s State) bool { return s.Models == closed })
	o.opens(ollamaVersion)
	until(t, k, "it is ready after the restart", works)
	stop()
	if told != 0 || k.Ollama.Mine() {
		t.Error("it told of trouble", told, "times, or has a copy")
	}

	if err := os.WriteFile(o.file(all[0]), nil, 0600); err != nil {
		t.Fatal(err)
	}
	another := func() string {
		folder := filepath.Join(t.TempDir(), "copy")
		notes, err := local.Read(k.Folder, "notes")
		if err != nil || local.PrivateDir(folder) != nil || local.Write(folder, "notes", notes, false) != nil {
			t.Fatal("fixture", err)
		}
		return folder
	}
	// Without an answer it cannot take its model back, and says so.
	o.end()
	if left, err := Clear(t.Context(), another(), k.Ollama, k.Docker); err != nil || !slices.Equal(left, all[1:2]) {
		t.Error("without an answer:", left, err)
	}
	o.opens(ollamaVersion)
	// One that the person has downloaded since is theirs, by the same name.
	file := o.file(all[1])
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{info.ModTime().Add(time.Hour), info.ModTime().Add(-time.Hour)} {
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
		if left, err := Clear(t.Context(), another(), k.Ollama, k.Docker); err != nil || !slices.Equal(left, all[1:2]) {
			t.Error("another one:", left, err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatal("it deleted what is theirs:", err)
		}
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if left, err := Clear(t.Context(), k.Folder, k.Ollama, k.Docker); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
	names, _ := o.at.names(t.Context())
	if len(names) != 2 || !names["mine:latest"] || !names[all[0]] {
		t.Error("their models are now", names)
	}
}

// Whoever runs the command again while their own Ollama is closed gets a copy, with all
// of the models, and theirs is left alone from then on.
func TestAskingAgainWithoutTheirOwnOllama(t *testing.T) {
	k, _ := aKeeper(t)
	o := their(t, k)
	o.opens(ollamaVersion)
	agree(t, k, all[:1], false)
	runs(t, k)
	until(t, k, "theirs has the model", func(s State) bool { return s.Models.State == contract.Ready && s.Ollama == o.at })
	o.end()
	until(t, k, "it sees that theirs is closed", func(s State) bool { return s.Models.Why == contract.WhyStopped })
	wants := agree(t, k, all[:1], false)
	copied := func(s State) bool { return s.Knows(wants) && s.Models.State == contract.Ready && s.Ollama != o.at }
	s := until(t, k, "a copy has the model", copied)
	if names, _ := s.Ollama.names(t.Context()); !names[all[0]] {
		t.Error("the copy has", names)
	}
	o.opens(ollamaVersion)
	time.Sleep(100 * time.Millisecond)
	if s, _ := Look(k.Folder); !copied(s) {
		t.Errorf("it went back to theirs: %+v", s)
	}
}

// Their own Ollama may start later than this program, when they log in. It is waited for,
// also when the command runs again by itself after a restart that it needed, and nothing
// that they have there is fetched a second time.
func TestTheirOllamaAfterARestart(t *testing.T) {
	works := func(s State) bool { return s.Models.State == contract.Ready }
	const byHand = "somebody runs it right after that"
	for what, again := range map[string]func(w Wants) Wants{
		"nobody runs the command again": nil,
		"it goes on after the restart":  func(w Wants) Wants { return w.Next(all[:1], false, Found{}) },
		byHand:                          func(Wants) Wants { return Wants{Asked: time.Now(), Models: all[:1]} },
	} {
		t.Run(what, func(t *testing.T) {
			k, _ := aKeeper(t)
			o := their(t, k, all[0])
			o.opens(ollamaVersion)
			was, started := booted, time.Now().Add(-time.Hour)
			booted = func() time.Time { return started }
			t.Cleanup(func() { booted = was })
			wants := agree(t, k, all[:1], false)
			stop := runs(t, k)
			until(t, k, "theirs works", func(s State) bool { return works(s) && s.Ollama == o.at })
			wants = wants.AfterRestart()
			if err := wants.Save(k.Folder); err != nil {
				t.Fatal(err)
			}
			stop()
			o.end()
			started = time.Now()

			next := &Keeper{Folder: k.Folder, System: k.System, Inspect: k.Inspect, Ollama: k.Ollama, Docker: k.Docker, Report: k.Report, Pace: k.Pace}
			if what == byHand {
				next.Pace = 0 // it waits two minutes for theirs
			}
			runs(t, next)
			until(t, next, "it looks", func(s State) bool { return s.Models.State != "" })
			if again != nil {
				wants = again(wants)
				if err := wants.Save(k.Folder); err != nil {
					t.Fatal(err)
				}
				until(t, next, "it has heard", func(s State) bool { return s.Heard.Models.Equal(wants.Asked) })
			}
			time.Sleep(300 * time.Millisecond)
			info, _ := k.Inspect()
			m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
			if got := m.Needs(t.Context(), info); wants.restarted() && (got.Program != 0 || got.Bytes != medium+large) {
				t.Errorf("it is to fetch %d bytes for Ollama, and %d for the models", got.Program, got.Bytes)
			}
			o.opens(ollamaVersion)
			s := until(t, next, "it is ready again", func(s State) bool { return works(s) && s.Knows(wants) })
			if s.Ollama != o.at || k.Ollama.Mine() {
				t.Errorf("it has a copy of its own: %+v", s)
			}
		})
	}
}

// Wishes that needed a restart go on after it. Others are new ones, and so is the next run.
func TestWishesAfterARestart(t *testing.T) {
	was, started := booted, time.Now().Add(-time.Hour)
	booted = func() time.Time { return started }
	t.Cleanup(func() { booted = was })
	docker := Found{"/bin/docker", "unix:///a.sock"}
	w := Wants{Asked: time.Now().Add(-time.Minute), Models: all[:1], Workbench: true, Docker: docker}.AfterRestart()
	same := func() Wants { return w.Next(all[:1], true, Found{}) }
	if w.restarted() || same().Asked.Equal(w.Asked) {
		t.Error("it has not restarted yet")
	}
	started = time.Now()
	next := same()
	if !w.restarted() || !next.Asked.Equal(w.Asked) || next.restarted() || next.Docker != docker {
		t.Errorf("the same wish: %+v, want %+v", next, w)
	}
	if next.Next(all[:1], true, Found{}).Asked.Equal(w.Asked) {
		t.Error("the run after that brings no new wish")
	}
	other := Found{"/bin/docker", "unix:///b.sock"}
	if got := w.Next(all[:2], true, other); got.Asked.Equal(w.Asked) || got.Docker != other || !slices.Equal(got.Models, all[:2]) {
		t.Errorf("another model: %+v", got)
	}
	if got := w.Next(all[:1], false, Found{}); got.Asked.Equal(w.Asked) || got.Workbench {
		t.Errorf("no workbench: %+v", got)
	}
	// Whoever runs it an hour after that restart wants something.
	started = time.Now().Add(-time.Hour)
	w.Booted = started.Add(-time.Hour)
	if w.restarted() || same().Asked.Equal(w.Asked) {
		t.Error("a run long after the restart brings no new wish")
	}
}

// Ollama as a service of a Linux may use a graphics card that this person's programs may
// not. Then nothing has to be opened for them.
func TestAClosedCardAndTheSystemsOllama(t *testing.T) {
	const active = "ActiveState=active\nUser=ollama\n"
	for what, c := range map[string]struct {
		service, version     string
		copied, gets, closed bool
	}{
		"a service":                        {active, ollamaVersion, false, false, false},
		"one that the person started":      {"ActiveState=inactive\n", ollamaVersion, false, false, true},
		"a service that is too old":        {active, "0.31.2", false, true, true},
		"a service, and a copy that works": {active, ollamaVersion, true, true, true},
	} {
		t.Run(what, func(t *testing.T) {
			k, _ := aKeeper(t)
			o := their(t, k, all[0])
			o.opens(c.version)
			info := host.Info{Kind: contract.Linux, Systemd: true, Chip: "AMD Ryzen", System: "Ubuntu 24.04", MemoryGB: 64, FreeBytes: 40 << 30, CardClosed: true,
				Cards: []host.Card{{Maker: host.AMD, MemoryGB: 8, Driver: "amdgpu"}}}
			k.Inspect = func() (host.Info, error) { return info, nil }
			k.Ollama.OS = contract.Linux
			k.Ollama.system = func(context.Context, []string, string, ...string) (string, error) { return c.service, nil }
			if c.copied {
				if err := os.MkdirAll(k.Ollama.models(), 0700); err != nil {
					t.Fatal(err)
				}
			}
			m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
			if got := m.Needs(t.Context(), info); got.CardClosed != c.closed || (got.Program != 0) != c.gets || !slices.Equal(got.Models, all[:1]) {
				t.Errorf("%+v", got)
			}
			agree(t, k, all[:1], false)
			runs(t, k)
			want := contract.Part{State: contract.Ready}
			if c.closed {
				want = contract.Part{State: contract.Waiting, Why: contract.WhyCardClosed}
			}
			until(t, k, "it knows", func(s State) bool { return s.Models == want })
		})
	}
}

// A service like that which is stopped, or only starts, is what the person hears of. Their
// card has nothing to do with it.
func TestTheSystemsOllamaThatIsStopped(t *testing.T) {
	k, _ := aKeeper(t)
	o := their(t, k, all[0])
	o.opens(ollamaVersion)
	info := host.Info{Kind: contract.Linux, Systemd: true, Chip: "AMD Ryzen", System: "Ubuntu 24.04", MemoryGB: 64, FreeBytes: 40 << 30, CardClosed: true,
		Cards: []host.Card{{Maker: host.AMD, MemoryGB: 8, Driver: "amdgpu"}}}
	k.Inspect = func() (host.Info, error) { return info, nil }
	k.Ollama.OS = contract.Linux
	var runsNow atomic.Bool
	runsNow.Store(true)
	k.Ollama.system = func(context.Context, []string, string, ...string) (string, error) {
		if runsNow.Load() {
			return "ActiveState=active\nUser=ollama\n", nil
		}
		return "ActiveState=inactive\nUser=ollama\n", nil
	}
	wants := agree(t, k, all[:1], false)
	stop := runs(t, k)
	works := func(s State) bool { return s.Models.State == contract.Ready && s.Ollama == o.at }
	until(t, k, "it works", works)
	runsNow.Store(false)
	o.end()
	until(t, k, "it says that Ollama is closed", func(s State) bool {
		return s.Models == contract.Part{State: contract.Waiting, Why: contract.WhyStopped}
	})
	stop()
	// Right after a login it may still come.
	next := &Keeper{Folder: k.Folder, System: k.System, Inspect: k.Inspect, Ollama: k.Ollama, Docker: k.Docker, Report: k.Report}
	runs(t, next)
	until(t, next, "it looks", func(s State) bool { return s.Knows(wants) })
	time.Sleep(300 * time.Millisecond)
	if s, _ := Look(k.Folder); s.Models.State != contract.Getting {
		t.Errorf("it does not wait: %+v", s.Models)
	}
	// After a restart that the wishes needed, the next window waits for it too.
	was := booted
	booted = func() time.Time { return time.Now().Add(-time.Minute) }
	t.Cleanup(func() { booted = was })
	wants.Booted = time.Now().Add(-time.Hour)
	if err := wants.Save(k.Folder); err != nil {
		t.Fatal(err)
	}
	m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
	if got := m.Needs(t.Context(), info); got.CardClosed || got.Program != 0 {
		t.Errorf("the card is to be opened: %v, and %d bytes are fetched", got.CardClosed, got.Program)
	}
	runsNow.Store(true)
	o.opens(ollamaVersion)
	until(t, next, "it works again", works)
}

// One that is too old is left alone, whether it says so by its version or only when it
// is asked for a model. The machine gets a copy beside it, with every model: also one
// that theirs has.
func TestAnOllamaThatIsTooOld(t *testing.T) {
	for what, version := range map[string]string{"by its version": "0.31.2", "for the model": ollamaVersion} {
		t.Run(what, func(t *testing.T) {
			k, _ := aKeeper(t)
			o := their(t, k, "mine:latest", all[0])
			t.Setenv(standInTrouble, "old")
			o.opens(version)
			agree(t, k, all[:2], false)
			runs(t, k)
			s := until(t, k, "the copy has the models", func(s State) bool { return s.Models.State == contract.Ready })
			if names, _ := s.Ollama.names(t.Context()); s.Ollama == o.at || len(names) != 2 || !names[all[0]] || !names[all[1]] {
				t.Errorf("%+v has %v", s, names)
			}
			if names, _ := o.at.names(t.Context()); len(names) != 2 {
				t.Error("theirs has", names)
			}
		})
	}
}

// A model needs its whole room only before its download begins. From then on what has
// arrived of it has taken its part, also after a restart, and it is kept until then.
// Something else on the disk is told all the same.
func TestTheRoomForADownload(t *testing.T) {
	t.Setenv(standInTrouble, "slow")
	k, _ := aKeeper(t)
	var room atomic.Uint64
	k.Ollama.free = func(string) (uint64, error) { return room.Load(), nil }
	full := func(s State) bool { return s.Models == contract.Part{State: contract.Waiting, Why: contract.WhyDisk} }
	downloads := func(s State) bool { return s.Doing == all[0] && s.Done > 0 }
	part := filepath.Join(k.Ollama.models(), strings.ReplaceAll(all[0], ":", "@")+half)

	room.Store(5 << 30)
	agree(t, k, all[:1], false)
	stop := runs(t, k)
	until(t, k, "there is no room for it", full)
	room.Store(6 << 30)
	until(t, k, "it downloads", downloads)
	room.Store(3 << 30)
	time.Sleep(50 * time.Millisecond)
	stop()
	stop = runs(t, k)
	until(t, k, "it goes on after a restart", downloads)
	if _, err := os.Stat(part); err != nil {
		t.Error("what was there of it is gone:", err)
	}
	room.Store(1 << 30)
	until(t, k, "somebody else fills the disk", full)
	room.Store(3 << 30)
	until(t, k, "it goes on once there is room", downloads)
	if err := os.WriteFile(k.Ollama.models()+".go on", nil, 0600); err != nil {
		t.Fatal(err)
	}
	works := func(s State) bool { return s.Models.State == contract.Ready }
	until(t, k, "it is ready", works)
	stop()
	// With all of them there it is Ollama's to clean up, as always. What began of a model
	// that nobody wants any more goes with that, and takes its whole room once more.
	begins := func(n *notes) { n.Copy.Begun[all[1]] = true }
	if err := errors.Join(os.WriteFile(part, nil, 0600), k.note(begins)); err != nil {
		t.Fatal(err)
	}
	stop = runs(t, k)
	until(t, k, "it is ready again", works)
	stop()
	if _, err := os.Stat(part); err == nil || len(remembered(k.Folder).Copy.Begun) != 0 {
		t.Error("it keeps what nobody goes on with")
	}
}

// Whoever closes their own Ollama during a download hears that it is closed: nothing is
// wrong with it, nor with the line.
func TestTheirOllamaIsClosedDuringADownload(t *testing.T) {
	t.Setenv(standInTrouble, "slow")
	k, _ := aKeeper(t)
	o := their(t, k)
	o.opens(ollamaVersion)
	told := 0
	k.Report = func(context.Context, string, error) string { told++; return aReference }
	agree(t, k, all[:1], false)
	stop := runs(t, k)
	until(t, k, "it downloads", func(s State) bool { return s.Doing == all[0] && s.Done > 0 })
	o.end()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		s, _ := Look(k.Folder)
		if s.Models == (contract.Part{State: contract.Waiting, Why: contract.WhyStopped}) {
			break
		}
		if s.Models.State != contract.Getting || time.Now().After(end) {
			t.Fatalf("it says %+v", s.Models)
		}
	}
	o.opens(ollamaVersion)
	until(t, k, "it downloads again", func(s State) bool { return s.Doing == all[0] && s.Done > 0 })
	stop()
	if told != 0 {
		t.Error("it told of trouble", told, "times")
	}
}

// Where an Ollama has its models, for the free space on that disk.
func TestWhereTheModelsAre(t *testing.T) {
	k, _ := aKeeper(t)
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	service := ""
	o := k.Ollama
	o.OS, o.kept = contract.Linux, "/home/jo/.ollama/models"
	o.system = func(_ context.Context, _ []string, program string, args ...string) (string, error) {
		if program != "systemctl" || args[1] != "ollama.service" || service == "" {
			return "", errors.New("no such thing")
		}
		return service, nil
	}
	check := func(what string, theirs bool, want string) {
		t.Helper()
		if got := o.keeps(t.Context(), theirs); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("the copy", false, o.Folder)
	check("one that the person starts", true, o.kept)
	service = "ActiveState=inactive\nUser=ollama\nEnvironment=\n"
	check("a service that does not run", true, o.kept)
	service = "ActiveState=active\nUser=" + me.Username + "\nEnvironment=PATH=/usr/bin:/bin\n"
	check("a service", true, filepath.Join(me.HomeDir, ".ollama", "models"))
	service = "ActiveState=active\nUser=" + me.Username + "\nEnvironment=PATH=/usr/bin:/bin OLLAMA_MODELS=/data/models OLLAMA_HOST=0.0.0.0\n"
	check("a service with a folder of its own", true, "/data/models")
	service = "ActiveState=active\nUser=\nEnvironment=\n"
	check("a service of the administrator's", true, "/")
	its := their(t, k, "mine:latest")
	its.opens(ollamaVersion)
	check("one that says it itself", true, its.dir)
	o.OS = contract.Mac
	check("one that says it on a Mac", true, its.dir)
	if err := os.Remove(its.file("mine:latest")); err != nil {
		t.Fatal(err)
	}
	check("one without a model", true, o.kept)
}

// An Ollama that ends by itself is started again, and one that does so again and
// again is trouble.
func TestAnOllamaThatCrashes(t *testing.T) {
	k, _ := aKeeper(t)
	agree(t, k, all[:1], false)
	runs(t, k)
	first := until(t, k, "it is ready", func(s State) bool { return s.Models.State == contract.Ready }).Ollama
	if res, err := first.ask(t.Context(), "POST", "/crash", nil); err == nil {
		res.Body.Close()
	}
	until(t, k, "it runs again", func(s State) bool { return s.Ollama != first && s.Models.State == contract.Ready })
}

// Why it ended is told once, and then it is tried again. Whoever runs the command again
// after that hears nothing of before.
func TestWhyAnOllamaEnded(t *testing.T) {
	k, _ := aKeeper(t)
	life, end := context.WithCancel(t.Context())
	k.life, k.began = life, time.Now()
	defer k.parts.Wait()
	defer end()
	info, _ := k.Inspect()
	wants := Wants{Asked: time.Now(), Models: all[:1]}
	serves := func(works bool) Server {
		t.Helper()
		k.set(func(s *State) { s.Heard.Models = wants.Asked })
		at, _, err := k.serves(life, info, wants)
		if works != (err == nil) {
			t.Fatalf("it works: %v (%v)", err == nil, err)
		}
		k.set(func(s *State) { s.Ollama = at })
		return at
	}
	crash := func(at Server) {
		t.Helper()
		if res, err := at.ask(life, "POST", "/crash", nil); err == nil {
			res.Body.Close()
		}
		for crashed := false; !crashed; time.Sleep(time.Millisecond) {
			k.mu.Lock()
			crashed = k.crashed.err != nil
			k.mu.Unlock()
		}
	}
	t.Setenv(standInTrouble, "ends")
	serves(false)
	os.Unsetenv(standInTrouble)
	crash(serves(true))
	serves(false)
	crash(serves(true))
	wants.Asked = time.Now()
	serves(true)
}

// Two connections may have programs of different age. The copy that the newer one has
// fetched works for the older one too, which fetches none, and takes none away.
func TestACopyOfANewerProgram(t *testing.T) {
	k, _ := aKeeper(t)
	agree(t, k, all[:1], false)
	stop := runs(t, k)
	works := func(s State) bool { return s.Models.State == contract.Ready }
	until(t, k, "it is ready", works)
	stop()
	older, newer := filepath.Join(k.Ollama.Folder, ollamaVersion), filepath.Join(k.Ollama.Folder, "0.123.0")
	if err := os.Rename(older, newer); err != nil {
		t.Fatal(err)
	}
	// What is no version, or has no program in it, counts for nothing.
	for _, name := range []string{"0.200.0.new", "0.200.0", "0.39.9"} {
		if err := os.Mkdir(filepath.Join(k.Ollama.Folder, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	k.Ollama.from = "http://127.0.0.1:1/"
	runs(t, k)
	until(t, k, "it is ready with the newer one", works)
	if got := k.Ollama.folder(); got != newer {
		t.Errorf("it works with %s", got)
	}
}

// Another graphics card may be there one day. A copy from before it lacks the part for
// AMD's, and is fetched again as a whole. A newer one that lacks it counts for nothing.
func TestAnotherGraphicsCard(t *testing.T) {
	k, _ := aKeeper(t)
	agree(t, k, all[:1], false)
	stop := runs(t, k)
	works := func(s State) bool { return s.Models.State == contract.Ready }
	until(t, k, "it is ready", works)
	stop()
	k.Inspect = like(k, func(i *host.Info) { i.Cards = []host.Card{{Maker: host.AMD, MemoryGB: 16, Driver: "amdgpu"}} })
	other := k.Ollama
	other.AMD = true
	if !k.Ollama.Copied() || other.Copied() {
		t.Error("the copy is there:", k.Ollama.Copied(), "and it has the part for AMD:", other.Copied())
	}
	newer := filepath.Join(k.Ollama.Folder, "0.123.0")
	if err := os.Rename(k.Ollama.folder(), newer); err != nil {
		t.Fatal(err)
	}
	next := &Keeper{Folder: k.Folder, System: k.System, Inspect: k.Inspect, Ollama: k.Ollama, Docker: k.Docker, Report: k.Report, Pace: k.Pace}
	stop = runs(t, next)
	until(t, next, "it is ready with that card", works)
	if got := other.folder(); !other.Copied() || got != filepath.Join(k.Ollama.Folder, ollamaVersion) {
		t.Errorf("it lacks the part for AMD, or works with %s", got)
	}
	// This one serves both.
	stop()
	k.Ollama.from = "http://127.0.0.1:1/"
	for _, amd := range []bool{true, false} {
		if k.Ollama.AMD = amd; !k.Ollama.Copied() {
			t.Error("it is fetched once more. AMD:", amd)
		}
	}
}

// What was known of the machine before the person ran the command does not count any
// more: they may have installed a driver for its graphics card, as they were told.
func TestAMachineThatWasChanged(t *testing.T) {
	k, _ := aKeeper(t)
	var looks atomic.Int32
	was := forget
	forget = func() { looks.Add(1) }
	t.Cleanup(func() { forget = was }) // after runs has stopped it
	for range 2 {
		wants := agree(t, k, nil, true)
		before := looks.Load()
		stop := runs(t, k)
		until(t, k, "it is ready", func(s State) bool { return s.Knows(wants) && s.Workbench.State == contract.Ready })
		time.Sleep(100 * time.Millisecond)
		stop()
		if n := looks.Load() - before; n != 2 {
			t.Errorf("it looked anew %d times, want once for each part", n)
		}
	}
}

// Nothing is written while nothing changes: a machine that is ready stays so for days.
func TestAStateThatStays(t *testing.T) {
	k, _ := aKeeper(t)
	agree(t, k, nil, true)
	runs(t, k)
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
	time.Sleep(400 * time.Millisecond) // longer than it waits between two that say about the same
	file := filepath.Join(k.Folder, "state")
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if after, err := os.Stat(file); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("it was written again: %v", err)
	}
}

// The models go by what the machine has, and the smallest one is always among
// them.
func TestWhichModels(t *testing.T) {
	mac := func(memory int) host.Info {
		return host.Info{Kind: contract.Mac, Chip: "Apple M4", System: "macOS 27.2", MemoryGB: memory}
	}
	pc := func(card int) host.Info {
		return host.Info{Kind: contract.Windows, MemoryGB: 128, Cards: []host.Card{{Maker: host.NVIDIA, MemoryGB: card, Driver: "566.36"}}}
	}
	for what, c := range map[string]struct {
		info        host.Info
		room        int64
		have, begun map[string]bool
		names       int
		bytes       int64
	}{
		"a large Mac":              {mac(64), 500, nil, nil, 3, 27_610_000_000},
		"a Mac with 16 GB":         {mac(16), 500, nil, nil, 1, 3_320_000_000},
		"a Mac with 24 GB":         {mac(24), 500, nil, nil, 2, 9_870_000_000},
		"a large Mac, nearly full": {mac(64), 22, nil, nil, 2, 9_870_000_000},
		"a full one":               {mac(64), 1, nil, nil, 1, 3_320_000_000},
		"one that has them":        {mac(64), 11, map[string]bool{all[0]: true, all[1]: true, all[2]: true}, nil, 3, 0},
		"one that is half done":    {mac(64), 15, map[string]bool{all[0]: true, all[1]: true}, map[string]bool{all[2]: true}, 3, 17_740_000_000},
		"a card with 8 GB":         {pc(8), 900, nil, nil, 1, 3_320_000_000},
		"a card with 12 GB":        {pc(12), 900, nil, nil, 2, 9_870_000_000},
		"a card with 24 GB":        {pc(24), 900, nil, nil, 3, 27_610_000_000},
	} {
		if names, bytes := Choose(c.info, c.have, c.begun, c.room<<30); !slices.Equal(names, all[:c.names]) || bytes != c.bytes {
			t.Errorf("%s: %v, %d bytes", what, names, bytes)
		}
	}
}

func agree(t *testing.T, k *Keeper, models []string, workbench bool) Wants {
	t.Helper()
	wants := Wants{Asked: time.Now(), Models: models, Workbench: workbench}
	if err := wants.Save(k.Folder); err != nil {
		t.Fatal(err)
	}
	return wants
}

// What keeps a machine from being ready is said in the words that MemQL knows, and
// what the person cannot mend has a reference. It goes on by itself once it can.
func TestWhatHoldsItUp(t *testing.T) {
	models := func(s State) contract.Part { return s.Models }
	bench := func(s State) contract.Part { return s.Workbench }
	for what, c := range map[string]struct {
		change func(*testing.T, *Keeper, *engine)
		part   func(State) contract.Part
		want   contract.Part
		steps  string
	}{
		"a small Mac": {func(_ *testing.T, k *Keeper, _ *engine) {
			k.Inspect = func() (host.Info, error) {
				return host.Info{Kind: contract.Mac, Chip: "Apple M1", System: "macOS 26", MemoryGB: 8}, nil
			}
		}, models, contract.Part{State: contract.Unable, Why: contract.WhyMemory}, ""},
		"a full disk":            {func(t *testing.T, _ *Keeper, _ *engine) { t.Setenv(standInTrouble, "full") }, models, contract.Part{State: contract.Waiting, Why: contract.WhyDisk}, ""},
		"no room for the models": {func(_ *testing.T, k *Keeper, _ *engine) { room(k, 5<<30) }, models, contract.Part{State: contract.Waiting, Why: contract.WhyDisk}, ""},
		"no line to the models": {func(t *testing.T, k *Keeper, _ *engine) {
			t.Setenv(standInTrouble, "line")
			k.Ollama.shop = "http://127.0.0.1:1/"
		}, models, contract.Part{State: contract.Waiting, Why: contract.WhyOffline}, ""},
		"a line that only Ollama lacks": {func(t *testing.T, _ *Keeper, _ *engine) { t.Setenv(standInTrouble, "line") }, models, contract.Part{State: contract.Waiting, Why: contract.WhyOffline}, ""},
		"a model that does not come":    {func(t *testing.T, _ *Keeper, _ *engine) { t.Setenv(standInTrouble, "unknown") }, models, contract.Part{State: contract.Trouble, Reference: aReference}, "model"},
		"a line that breaks":            {func(t *testing.T, _ *Keeper, _ *engine) { t.Setenv(standInTrouble, "breaks") }, models, contract.Part{State: contract.Ready}, ""},
		"no line to Ollama":             {func(_ *testing.T, k *Keeper, _ *engine) { k.Ollama.from = "http://127.0.0.1:1/" }, models, contract.Part{State: contract.Waiting, Why: contract.WhyOffline}, ""},
		"another Ollama than ours":      {func(_ *testing.T, k *Keeper, _ *engine) { k.Ollama.list[0].sum = sum(nil) }, models, contract.Part{State: contract.Trouble, Reference: aReference}, "ollama"},
		"an Ollama that ends":           {func(t *testing.T, _ *Keeper, _ *engine) { t.Setenv(standInTrouble, "ends") }, models, contract.Part{State: contract.Trouble, Reference: aReference}, "ollama"},
		"no Docker": {func(t *testing.T, k *Keeper, _ *engine) {
			t.Setenv("PATH", "")
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyMissing}, ""},
		"no room for Ollama": {func(_ *testing.T, k *Keeper, _ *engine) { room(k, 1<<20) }, models, contract.Part{State: contract.Waiting, Why: contract.WhyDisk}, ""},
		"a macOS that takes no new Ollama": {func(_ *testing.T, k *Keeper, _ *engine) {
			k.Inspect = like(k, func(i *host.Info) { i.System = "macOS 13.7" })
		}, models, contract.Part{State: contract.Unable, Why: contract.WhySystem}, ""},
		"a macOS that takes no new Docker": {func(t *testing.T, k *Keeper, _ *engine) {
			t.Setenv("PATH", "")
			k.Inspect = like(k, func(i *host.Info) { i.System = "macOS 14.8" })
		}, bench, contract.Part{State: contract.Unable, Why: contract.WhySystem}, ""},
		"an old macOS with a Docker": {func(_ *testing.T, k *Keeper, _ *engine) {
			k.Inspect = like(k, func(i *host.Info) { i.System = "macOS 14.8" })
		}, bench, contract.Part{State: contract.Ready}, ""},
		"a graphics card that is closed to them": {func(_ *testing.T, k *Keeper, _ *engine) {
			k.Inspect = like(k, func(i *host.Info) { i.CardClosed = true })
		}, models, contract.Part{State: contract.Waiting, Why: contract.WhyCardClosed}, ""},
		"no line to the workbench": {func(_ *testing.T, k *Keeper, e *engine) {
			e.pull, k.Docker.shop = "dial tcp: no route to host", "http://127.0.0.1:1/"
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyOffline}, ""},
		"a line that only Docker lacks": {func(_ *testing.T, k *Keeper, e *engine) {
			e.pull, k.Docker.shop = `Get "https://registry-1.docker.io/v2/": net/http: TLS handshake timeout`, k.Ollama.shop
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyOffline}, ""},
		"a Docker that is closed while it fetches": {func(_ *testing.T, k *Keeper, e *engine) {
			e.pull, k.Docker.shop, e.closes = "Cannot connect to the Docker daemon at unix:///x: dial unix /x: connect: connection refused", k.Ollama.shop, true
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyStopped}, ""},
		"a workbench that does not come": {func(_ *testing.T, k *Keeper, e *engine) { e.pull, k.Docker.shop = "manifest unknown", k.Ollama.shop }, bench, contract.Part{State: contract.Trouble, Reference: aReference}, "docker"},
		"no room for the workbench":      {func(_ *testing.T, _ *Keeper, e *engine) { e.pull = "write /var/lib/x: no space left on device" }, bench, contract.Part{State: contract.Waiting, Why: contract.WhyDisk}, ""},
		"a Docker that is closed":        {func(_ *testing.T, _ *Keeper, e *engine) { e.info = "" }, bench, contract.Part{State: contract.Waiting, Why: contract.WhyStopped}, ""},
		"a Docker of the system's that they may start": {func(_ *testing.T, k *Keeper, e *engine) {
			e.info, e.groups, k.Docker.OS = "", "jo docker", contract.Linux
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyStopped}, ""},
		"a Docker of the administrator's alone": {func(_ *testing.T, k *Keeper, e *engine) {
			e.info, e.groups, k.Docker.OS = "", "jo", contract.Linux
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyMissing}, ""},
		"a Docker of the administrator's, with another beside it": {func(_ *testing.T, k *Keeper, e *engine) {
			e.info, e.groups, k.Docker.OS = "", "jo", contract.Linux
			k.Docker.there = func(path string) bool { return path == "/usr/bin/"+rootless }
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyMissing}, ""},
		"Docker for Windows' own": {func(_ *testing.T, _ *Keeper, e *engine) { e.info = strings.Replace(goodDocker, "linux", "windows", 1) }, bench, contract.Part{State: contract.Waiting, Why: contract.WhyDockerOther}, ""},
		"a Docker with one core": {func(_ *testing.T, _ *Keeper, e *engine) {
			e.info = strings.Replace(goodDocker, `"NCPU":8`, `"NCPU":1`, 1)
		}, bench, contract.Part{State: contract.Waiting, Why: contract.WhyRoom}, ""},
		"a Docker without limits": {func(_ *testing.T, _ *Keeper, e *engine) {
			e.info = strings.Replace(goodDocker, `"PidsLimit":true`, `"PidsLimit":false`, 1)
		}, bench, contract.Part{State: contract.Trouble, Reference: aReference}, "docker"},
		"a workbench that is open":   {func(_ *testing.T, _ *Keeper, e *engine) { e.bench = "open: network" }, bench, contract.Part{State: contract.Trouble, Reference: aReference}, "workbench"},
		"a PC that is no workbench":  {func(_ *testing.T, k *Keeper, e *engine) { e.info = ""; k.Inspect = noVirtual }, bench, contract.Part{State: contract.Unable, Why: contract.WhyVirtual}, ""},
		"a Docker that shows it can": {func(_ *testing.T, k *Keeper, _ *engine) { k.Inspect = noVirtual }, bench, contract.Part{State: contract.Ready}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			k, e := aKeeper(t)
			k.Log = t.TempDir()
			if err := os.Chmod(k.Log, 0700); err != nil {
				t.Fatal(err)
			}
			var steps []string
			var mu sync.Mutex
			k.Report = func(_ context.Context, step string, err error) string {
				mu.Lock()
				defer mu.Unlock()
				steps = append(steps, step)
				return aReference
			}
			c.change(t, k, e)
			agree(t, k, all[:1], true)
			stop := runs(t, k)
			if s := until(t, k, what, func(s State) bool { return c.part(s) == c.want }); !s.Plain() {
				t.Errorf("MemQL does not take %+v", s.Ability)
			}
			time.Sleep(50 * time.Millisecond)
			stop()
			if said := strings.Join(steps, " "); said != c.steps {
				t.Errorf("it reported %q, want %q", said, c.steps)
			}
			written, _ := os.ReadFile(filepath.Join(k.Log, "log"))
			if offline := strings.Count(string(written), " waits (offline): "); offline != map[bool]int{true: 1}[c.want.Why == contract.WhyOffline] {
				t.Errorf("the log of this machine: %s", written)
			}
		})
	}
}

func noVirtual() (host.Info, error) {
	return host.Info{Kind: contract.Windows, Chip: "AMD Ryzen 9 7950X", System: "Windows 11 24H2", Build: 26100, MemoryGB: 32, NoVirtual: true}, nil
}
func room(k *Keeper, bytes uint64) {
	k.Ollama.free = func(string) (uint64, error) { return bytes, nil }
}

// like is the keeper's machine with one thing about it changed.
func like(k *Keeper, change func(*host.Info)) func() (host.Info, error) {
	i, err := k.Inspect()
	change(&i)
	return func() (host.Info, error) { return i, err }
}

// What has to wait for a restart goes on after it, and not before.
func TestAMachineThatHasToRestart(t *testing.T) {
	k, e := aKeeper(t)
	e.info = ""
	k.Inspect = like(k, func(i *host.Info) { i.CardClosed = true })
	was, started := booted, time.Now().Add(-time.Hour)
	booted = func() time.Time { return started }
	t.Cleanup(func() { booted = was })
	wants := Wants{Asked: time.Now(), Models: all[:1], Workbench: true}.AfterRestart()
	if err := wants.Save(k.Folder); err != nil {
		t.Fatal(err)
	}
	stop := runs(t, k)
	until(t, k, "it waits for the restart", func(s State) bool {
		return s.Workbench.Why == contract.WhyRestart && s.Models.Why == contract.WhyRestart
	})
	stop()
	e.be(func(e *engine) {
		if e.starts != 0 {
			t.Error("it started a Docker that cannot run yet")
		}
	})
	started = time.Now()
	runs(t, k)
	// A graphics card that is still closed was not opened: another restart is no use.
	until(t, k, "it waits for Docker", func(s State) bool {
		return s.Workbench.Why == contract.WhyStopped && s.Models.Why == contract.WhyCardClosed
	})
	e.be(func(e *engine) { e.info = goodDocker })
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
}

// When a machine started is the same whenever it is asked, wherever something goes by it.
func TestWhenTheMachineStarted(t *testing.T) {
	first := booted()
	if system() == contract.Mac {
		if !first.IsZero() {
			t.Error("a Mac never has to restart for this")
		}
		return
	}
	time.Sleep(50 * time.Millisecond)
	if first.After(time.Now()) || first.IsZero() || booted().Sub(first).Abs() > time.Second {
		t.Error("it started at", first, "and at", booted())
	}
}

// A download takes an hour perhaps. What the person decides meanwhile counts at
// once, and the Ollama that runs is the same as before.
func TestANewWishDuringADownload(t *testing.T) {
	t.Setenv(standInTrouble, "slow")
	k, _ := aKeeper(t)
	agree(t, k, all, true)
	runs(t, k)
	was := until(t, k, "it downloads", func(s State) bool { return s.Doing == all[0] && s.Done > 0 })
	wants := agree(t, k, nil, true)
	until(t, k, "it leaves the models out", func(s State) bool { return s.Models.State == contract.Declined && s.Doing == "" && s.Knows(wants) })
	wants = agree(t, k, all[:1], true)
	until(t, k, "it downloads again", func(s State) bool { return s.Doing == all[0] && s.Knows(wants) })
	if err := os.WriteFile(k.Ollama.models()+".go on", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if s := until(t, k, "it is ready", ready); s.Ollama != was.Ollama {
		t.Errorf("Ollama was at %s and is at %s", was.Ollama, s.Ollama)
	}
}

// While a window installs Docker with the person, nobody tells them to do it.
func TestWhileAWindowInstallsDocker(t *testing.T) {
	k, e := aKeeper(t)
	e.info = ""
	theirOwn(k)
	note, itsService := k.Docker.unfinished(), k.Docker.there
	k.Docker.there = func(path string) bool { return itsService(path) || path == note && isFile(note) }
	agree(t, k, nil, true)
	release := guide(k.Folder)
	runs(t, k)
	until(t, k, "it gets ready", func(s State) bool { return !s.Heard.Workbench.IsZero() && s.Workbench.State == contract.Getting })
	time.Sleep(100 * time.Millisecond)
	if s, _ := Look(k.Folder); s.Workbench.State != contract.Getting {
		t.Errorf("it says %+v", s.Workbench)
	}
	// Docker's packages start one for the whole system, which is not the one that stays. The
	// note says that it is from an installation that is not through.
	if err := errors.Join(os.MkdirAll(filepath.Dir(note), 0700), os.WriteFile(note, nil, 0600)); err != nil {
		t.Fatal(err)
	}
	m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
	e.be(func(e *engine) { e.info = goodDocker })
	if err := m.Docker(t.Context()); err != nil { // as another window asks
		t.Error(err)
	}
	time.Sleep(100 * time.Millisecond)
	if s, _ := Look(k.Folder); s.Workbench.State != contract.Getting || !isFile(note) {
		t.Errorf("it says %+v, and the note is there: %v", s.Workbench, isFile(note))
	}
	e.be(func(e *engine) {
		if e.starts != 0 || e.image {
			t.Error("it starts Docker beside the window, or works with the one that goes again")
		}
		e.info = ""
	})
	release()
	until(t, k, "it waits for the person", func(s State) bool { return s.Workbench.Why == contract.WhyMissing })
	// Whichever one answers once no window is at it is the one that they have.
	e.be(func(e *engine) { e.info = goodDocker })
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
	if isFile(note) {
		t.Error("the note is still there")
	}
}

// Whoever has just been let in to the system's Docker is in its group, and the programs that
// run already are not, until the computer restarts.
func TestADockerThatLetsThemInAfterARestart(t *testing.T) {
	k, e := aKeeper(t)
	k.Docker.OS = contract.Linux
	e.info, e.groups, e.now = "", "jo docker", "jo sudo"
	agree(t, k, nil, true)
	runs(t, k)
	until(t, k, "it says so", func(s State) bool {
		return s.Workbench == contract.Part{State: contract.Waiting, Why: contract.WhyRestart}
	})
	guide := newGuide(k.Docker, host.Info{Kind: contract.Linux, Systemd: true, Distribution: "ubuntu"}, k.Folder, Talk{})
	if err := guide.Run(t.Context()); err != ErrRestart {
		t.Error("the window says", err)
	}
	e.be(func(e *engine) { e.now = "jo docker" })
	until(t, k, "it says that Docker does not run", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
}

// Docker is started once after every login, and the person may close it.
func TestDockerIsStartedOnce(t *testing.T) {
	k, e := aKeeper(t)
	e.info = ""
	theirOwn(k)
	agree(t, k, nil, true)
	runs(t, k)
	until(t, k, "it waits", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
	time.Sleep(100 * time.Millisecond)
	e.be(func(e *engine) {
		if e.starts != 1 {
			t.Errorf("started %d times", e.starts)
		}
		e.info = goodDocker
	})
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
	e.be(func(e *engine) { e.info = "" })
	until(t, k, "it sees that Docker is gone", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
}

// One that runs already, and that the person closes then, stays closed.
func TestDockerThatThePersonCloses(t *testing.T) {
	k, e := aKeeper(t)
	theirOwn(k)
	agree(t, k, nil, true)
	runs(t, k)
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
	e.be(func(e *engine) { e.info = "" })
	until(t, k, "it sees that Docker is gone", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
	time.Sleep(100 * time.Millisecond)
	e.be(func(e *engine) {
		if e.starts != 0 {
			t.Errorf("it started Docker %d times", e.starts)
		}
		e.info = goodDocker
	})
	until(t, k, "it is ready again", func(s State) bool { return s.Workbench.State == contract.Ready })
}

// A person who works with another Docker has only that one opened, by themself. Docker
// Desktop may be left from before.
func TestAnotherDockerBesideDockerDesktop(t *testing.T) {
	unix(t)
	for what, c := range map[string]struct {
		context, link, known string
		starts               int
	}{
		"Docker Desktop":                         {".docker/run/docker.sock", "", "", 1},
		"Docker Desktop by its older address":    {"/var/run/docker.sock", ".docker/run/docker.sock", "", 1},
		"OrbStack":                               {".orbstack/run/docker.sock", ".orbstack/run/docker.sock", "", 0},
		"Rancher Desktop at the usual address":   {"/var/run/docker.sock", ".rd/docker.sock", "", 0},
		"one that answered in their window":      {".docker/run/docker.sock", "", ".colima/default/docker.sock", 0},
		"Docker Desktop, as it was their window": {".docker/run/docker.sock", "", ".docker/run/docker.sock", 1},
	} {
		t.Run(what, func(t *testing.T) {
			k, e := aKeeper(t)
			e.info = ""
			at := func(end string) string {
				if end != "" && end[0] != '/' {
					end = "/home/jo/" + end
				}
				return end
			}
			k.Docker.Home, k.Docker.there = "/home/jo", func(path string) bool { return path == "/Applications/Docker.app" }
			k.Docker.run = func(ctx context.Context, env []string, program string, args ...string) (string, error) {
				if args[0] == "context" {
					return "unix://" + at(c.context) + "\n", nil
				}
				return e.run(ctx, env, program, args...)
			}
			k.Docker.link = func(path string) (string, error) {
				if path == "/var/run/docker.sock" && c.link != "" {
					return at(c.link), nil
				}
				return "", os.ErrInvalid
			}
			wants := Wants{Asked: time.Now(), Workbench: true}
			if c.known != "" {
				wants.Docker = Found{"/bin/docker", "unix://" + at(c.known)}
			}
			if err := wants.Save(k.Folder); err != nil {
				t.Fatal(err)
			}
			runs(t, k)
			until(t, k, "it waits", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
			e.be(func(e *engine) {
				if e.starts != c.starts {
					t.Errorf("Docker Desktop was opened %d times, want %d", e.starts, c.starts)
				}
				e.info = goodDocker
			})
			until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
		})
	}
}

// /var/run/docker.sock is a link on a Mac, and gone after a restart, or Docker Desktop's
// again. So what the window finds there is known by where it leads.
func TestWhereTheUsualAddressLeads(t *testing.T) {
	unix(t)
	for its, starts := range map[string]int{"/home/jo/.rd/docker.sock": 0, "/home/jo/.docker/run/docker.sock": 1} {
		k, e := aKeeper(t)
		k.Docker.Home, k.Docker.there = "/home/jo", func(path string) bool { return path == "/Applications/Docker.app" }
		k.Docker.run = func(ctx context.Context, env []string, program string, args ...string) (string, error) {
			if args[0] == "context" {
				return "unix:///var/run/docker.sock\n", nil
			}
			return e.run(ctx, env, program, args...)
		}
		var link atomic.Value
		link.Store(its)
		k.Docker.link = func(path string) (string, error) {
			if to := link.Load().(string); path == "/var/run/docker.sock" && to != "" {
				return to, nil
			}
			return "", os.ErrNotExist
		}
		m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
		info, _ := k.Inspect()
		found := m.Needs(t.Context(), info).Found
		if found.End != "unix://"+its {
			t.Errorf("the window finds %s, want %s", found.End, its)
		}
		if err := (Wants{Asked: time.Now(), Workbench: true, Docker: found}).Save(k.Folder); err != nil {
			t.Fatal(err)
		}
		// The Mac restarts, and whatever they work with is not up yet.
		link.Store("")
		e.be(func(e *engine) { e.info = "" })
		runs(t, k)
		until(t, k, "it waits", func(s State) bool { return s.Workbench.Why == contract.WhyStopped })
		e.be(func(e *engine) {
			if e.starts != starts {
				t.Errorf("%s: Docker Desktop was opened %d times, want %d", its, e.starts, starts)
			}
		})
	}
}

// A Docker that only the person's window finds, by its settings, is known to the program
// in the background from there on, and to the next window too.
func TestADockerThatOnlyTheWindowFinds(t *testing.T) {
	k, e := aKeeper(t)
	const end = "unix:///home/jo/.colima/default/docker.sock"
	theirs := filepath.Join(os.Getenv("PATH"), "docker"+filepath.Ext(k.Ollama.program()))
	k.Docker.there = func(path string) bool { return path == theirs }
	k.Docker.run = func(ctx context.Context, env []string, program string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), " info ") && args[1] != end {
			return "", errors.New("cannot connect")
		}
		return e.run(ctx, env, program, args...)
	}
	m := Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
	info, _ := k.Inspect()
	t.Setenv("DOCKER_HOST", end)
	needs := m.Needs(t.Context(), info)
	if want := (Found{theirs, end}); needs.Docker != nil || needs.Found != want {
		t.Fatalf("the window finds %+v, want %+v (%v)", needs.Found, want, needs.Docker)
	}
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("PATH", t.TempDir())
	if err := m.Docker(t.Context()); err != ErrMissing {
		t.Fatalf("without those settings it is found all the same: %v", err)
	}
	if err := (Wants{Asked: time.Now(), Workbench: true, Docker: needs.Found}).Save(k.Folder); err != nil {
		t.Fatal(err)
	}
	stop := runs(t, k)
	until(t, k, "it is ready", func(s State) bool { return s.Workbench.State == contract.Ready })
	if got := m.Needs(t.Context(), info); got.Docker != nil || got.Found != needs.Found {
		t.Errorf("the next window finds %+v", got)
	}
	stop()
	if left, err := m.Clear(t.Context()); err != nil || len(left) != 0 || e.image {
		t.Errorf("%v %v, and the image is there: %v", left, err, e.image)
	}
}

// Ollama throws away a piece that did not arrive, and fetches it again. What the
// person sees never goes back.
func TestAPieceThatIsFetchedAgain(t *testing.T) {
	k, _ := aKeeper(t)
	if err := local.PrivateDir(k.Folder); err != nil {
		t.Fatal(err)
	}
	var seen []int64
	for _, n := range []int64{0, 100, 300, 200, 250, 400} {
		k.fetching(all[0], n, 1000)
		seen = append(seen, k.state.Done)
	}
	k.fetching(all[1], 50, 1000)
	if seen = append(seen, k.state.Done); !slices.Equal(seen, []int64{0, 100, 300, 300, 300, 400, 50}) {
		t.Error(seen)
	}
	// Whoever asks for it again after an hour is not told at once that nothing arrives.
	k.arrived = time.Now().Add(-time.Hour)
	k.set(func(s *State) { s.Models, s.Doing, s.Done = contract.Part{State: contract.Getting}, "", 0 })
	k.fetching(all[1], 0, 1000)
	k.watch()
	if k.state.Models.State != contract.Getting {
		t.Errorf("%+v", k.state.Models)
	}
}

// One that does not answer any more is ended, and another one takes its place.
func TestAnOllamaThatHangs(t *testing.T) {
	was := patience
	patience = time.Second
	t.Cleanup(func() { patience = was })
	k, _ := aKeeper(t)
	agree(t, k, all[:1], false)
	stop := runs(t, k)
	defer stop()
	works := func(s State) bool { return s.Models.State == contract.Ready && s.Ollama != "" }
	first := until(t, k, "it is ready", works).Ollama
	res, err := http.Get(string(first) + "/hang")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	until(t, k, "another one answers", func(s State) bool { return works(s) && s.Ollama != first })
	if line, err := net.DialTimeout("tcp", strings.TrimPrefix(string(first), "http://"), time.Second); err == nil {
		line.Close()
		t.Error("two run at once")
	}
}

// A line that is up, and delivers nothing. The person hears of it while the download
// goes on trying, and sees how far it is once something arrives again.
func TestALineThatDeliversNothing(t *testing.T) {
	stuck := func(s State) bool {
		return s.Models == contract.Part{State: contract.Waiting, Why: contract.WhyOffline}
	}
	for _, trouble := range []string{"slow", "checks"} {
		k, _ := aKeeper(t)
		k.Quiet = 60 * time.Millisecond
		t.Setenv(standInTrouble, trouble)
		agree(t, k, all[:1], false)
		stop := runs(t, k)
		until(t, k, "it downloads", func(s State) bool { return s.Models.Percent > 0 })
		if trouble == "slow" {
			until(t, k, "it notices", stuck)
		}
		for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if s, _ := Look(k.Folder); stuck(s) != (trouble == "slow") {
				t.Fatalf("%s: %+v", trouble, s)
			}
		}
		if err := os.WriteFile(k.Ollama.models()+".go on", nil, 0600); err != nil {
			t.Fatal(err)
		}
		until(t, k, "it is ready", func(s State) bool { return s.Models.State == contract.Ready })
		stop()
	}
}

// Two instances have one Keeper between them, and the second takes over.
func TestOneKeeperForTheMachine(t *testing.T) {
	first, _ := aKeeper(t)
	agree(t, first, all[:1], true)
	// Copy the configuration before the first Keeper starts updating it.
	second := &Keeper{Folder: first.Folder, System: first.System, Inspect: first.Inspect, Ollama: first.Ollama, Docker: first.Docker, Report: first.Report, Pace: first.Pace}
	stop := runs(t, first)
	was := until(t, first, "it is ready", ready).Ollama
	runs(t, second)
	time.Sleep(50 * time.Millisecond)
	if s, _ := Look(first.Folder); s.Ollama != was {
		t.Error("two at once")
	}
	stop()
	until(t, second, "the second is ready", func(s State) bool { return ready(s) && s.Ollama != was })
}

func TestErrorsInPlainWords(t *testing.T) {
	err := errors.New("open /Users/jobaker/.memql-cockpit/x:\n permission denied for jobaker")
	if got := Plain(err, "/Users/jobaker", "jobaker"); got != "open ~/.memql-cockpit/x: permission denied for (person)" {
		t.Error(got)
	}
	if got := Plain(errors.New("\x1b[101m\x1b[97m[ERROR]\x1b[49m\x1b[39m it failed"), "/", ""); got != "[ERROR] it failed" {
		t.Errorf("%q", got)
	}
	if got := Plain(errors.New(strings.Repeat("ä", 5000)), "/", ""); len([]rune(got)) != 603 {
		t.Error(len([]rune(got)))
	}
	// Nor who signs in at a proxy.
	for said, want := range map[string]string{
		`Get "https://a.example/x": proxyconnect tcp: http://jo:p@ss%21@proxy.example:3128: refused`: `Get "https://a.example/x": proxyconnect tcp: http://proxy.example:3128: refused`,
		"see https://example.org/@jo or mail jo@example.org":                                         "see https://example.org/@jo or mail jo@example.org",
	} {
		if got := Plain(errors.New(said), "/", ""); got != want {
			t.Errorf("%s\nwant %s", got, want)
		}
	}
}

// Ollama writes its whole environment into its log when it starts, with whatever the
// person has set. What is kept of its last words is without that, also where only the
// end of it is left.
func TestTheLastWordsOfAProgram(t *testing.T) {
	config := `time=2026-12-27 level=INFO source=routes.go:1 msg="server config" env="map[HTTPS_PROXY:http://jo:secret@proxy ` + strings.Repeat("x", 1500) + " HTTP_PROXY:http://jo:secret@proxy ]\"\n"
	for what, c := range map[string][2]string{
		"nothing":                 {"", ""},
		"a few words":             {"one\ntwo\n", "one\ntwo"},
		"its settings":            {"one\n" + config + "Error: listen\n", "one\nError: listen"},
		"the end of its settings": {config + strings.Repeat("a line\n", 200) + "Error: listen\n", strings.Repeat("a line\n", 200) + "Error: listen"},
		"one long line":           {strings.Repeat("y", 3000), strings.Repeat("y", 2048)},
	} {
		last := &tail{}
		for text := c[0]; text != ""; {
			n := min(len(text), 100)
			if _, err := last.Write([]byte(text[:n])); err != nil {
				t.Fatal(err)
			}
			text = text[n:]
		}
		if got := last.String(); got != c[1] || strings.Contains(got, "secret") {
			t.Errorf("%s: %q", what, got)
		}
	}
}
