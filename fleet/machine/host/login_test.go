package host

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// unix is for a test about paths that no Windows has.
func unix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("not on Windows")
	}
}

// systemd as a test has it: which services run, and what was asked for.
type systemd struct {
	asked  []string
	runs   map[string]bool
	fails  int // how many of the first questions to systemctl fail
	linger bool
}

func (s *systemd) run(program string, args ...string) error {
	s.asked = append(s.asked, strings.Join(append([]string{program}, args...), " "))
	switch {
	case program == "loginctl":
		s.linger = args[0] == "enable-linger"
		return nil
	case program != "systemctl" || args[0] != "--user":
		return errors.New("not a command of the person's own")
	case s.fails > 0:
		s.fails--
		return errors.New("no bus")
	case args[1] == "enable":
		s.runs[args[3]] = true
	case args[1] == "disable":
		delete(s.runs, args[3])
	}
	return nil
}

func aService(t *testing.T) (service, *systemd, string, string) {
	t.Helper()
	home := t.TempDir()
	exe := filepath.Join(home, `50% of "a" \ program$`)
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	d := &systemd{runs: map[string]bool{}}
	s := service{config: filepath.Join(home, "config"), person: "jo", job: Cockpit.Job, stays: func() bool { return d.linger }, run: d.run}
	return s, d, exe, filepath.Join(home, "instances", "os.example.test")
}

func TestLinuxStartsItAsAService(t *testing.T) {
	unix(t)
	s, d, exe, dir := aService(t)
	if err := s.install(exe, dir); err != nil || !d.runs[s.name(dir)] || !d.linger {
		t.Fatal(err, d.asked)
	}
	file := filepath.Join(s.config, "systemd", "user", s.name(dir))
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`ExecStart="` + strings.NewReplacer(`50% of "a" \ program$`, `50%% of \"a\" \\ program$$`).Replace(exe) + `" run --dir "` + dir + `"`,
		"Restart=always", "WantedBy=default.target",
	} {
		if !strings.Contains(string(body), "\n"+line+"\n") {
			t.Errorf("it lacks %s:\n%s", line, body)
		}
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0600 {
		t.Error(info.Mode())
	}
	// Once more starts it again, and changes nothing.
	delete(d.runs, s.name(dir))
	if err := s.install(exe, dir); err != nil || !d.runs[s.name(dir)] {
		t.Error("a second time:", err)
	}
	second := dir + ".second"
	if err := s.install(exe, second); err != nil || len(d.runs) != 2 {
		t.Error("another instance:", err, d.runs)
	}
	// The person's services go on while another connection needs it, and stop after
	// the last one, as it was before. It makes no difference which one goes first.
	for _, order := range [][]string{{second, dir}, {dir, second}} {
		if err := errors.Join(s.install(exe, dir), s.install(exe, second)); err != nil || !d.linger {
			t.Fatal(err, d.linger)
		}
		if err := s.uninstall(order[0]); err != nil || len(d.runs) != 1 || !d.linger {
			t.Error(err, d.runs, d.linger)
		}
		if err := s.install(exe, order[1]); err != nil {
			t.Error("the other one is no longer as it wrote it:", err)
		}
		if err := s.uninstall(order[1]); err != nil || len(d.runs) != 0 || d.linger {
			t.Error(err, d.runs, d.linger)
		}
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Error("its file is still there")
	}
	if err := s.uninstall(dir); err != nil {
		t.Error("twice:", err)
	}
	// Whoever had that switched on already keeps it.
	d.linger = true
	if s.install(exe, dir) != nil || s.uninstall(dir) != nil || !d.linger {
		t.Error("it took away what the person had chosen")
	}
}

func TestLinuxWithoutServicesIsLeftAsItWas(t *testing.T) {
	unix(t)
	was := patience
	patience = 0
	defer func() { patience = was }()
	s, d, exe, dir := aService(t)
	// They need a moment to start for the first time.
	d.fails = 3
	if err := s.install(exe, dir); err != nil || !d.runs[s.name(dir)] {
		t.Error(err, d.asked)
	}
	if err := s.uninstall(dir); err != nil {
		t.Fatal(err)
	}
	d.fails = 1000
	if err := s.install(exe, dir); !errors.Is(err, ErrLogin) || d.linger {
		t.Error(err, d.linger)
	}
	file := filepath.Join(s.config, "systemd", "user", s.name(dir))
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Error("it left its file")
	}
	d.fails = 0
	if err := os.WriteFile(file, []byte("[Unit]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.install(exe, dir), s.uninstall(dir)); !errors.Is(err, ErrConflict) || len(d.runs) != 0 {
		t.Error("somebody else's service:", err)
	}
	if s.install("relative", dir) == nil || s.install(exe, "relative") == nil || s.install(exe, dir+"\n[Service]") == nil || s.install(filepath.Dir(exe), dir) == nil {
		t.Error("it takes any path")
	}
}

type list map[string]string

func (l list) get(name string) (string, bool, error) { line, ok := l[name]; return line, ok, nil }
func (l list) set(name, line string) error           { l[name] = line; return nil }
func (l list) remove(name string) error              { delete(l, name); return nil }

func TestWindowsStartsItFromThePersonsList(t *testing.T) {
	home := t.TempDir()
	exe, dir := filepath.Join(home, "a program.exe"), filepath.Join(home, "instances", "os.example.test")
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	theirs := list{"OneDrive": "theirs"}
	var started [][]string
	s := startup{job: Cockpit.Job, list: theirs, start: func(executable string, args ...string) error {
		started = append(started, append([]string{executable}, args...))
		return nil
	}}
	if err := s.install(exe, dir); err != nil || theirs[s.name(dir)] != `"`+exe+`" run --dir "`+dir+`"` {
		t.Fatal(err, theirs)
	}
	if err := s.install(exe, dir); err != nil || len(theirs) != 2 || len(started) != 2 || !slices.Equal(started[0], []string{exe, "run", "--dir", dir}) {
		t.Error(err, theirs, started)
	}
	if err := s.uninstall(dir); err != nil || len(theirs) != 1 {
		t.Error(err, theirs)
	}
	if err := s.uninstall(dir); err != nil {
		t.Error("twice:", err)
	}
	// What did not start is not started at the next login either.
	s.start = func(string, ...string) error { return errors.New("blocked") }
	if err := s.install(exe, dir); !errors.Is(err, ErrLogin) || len(theirs) != 1 {
		t.Error(err, theirs)
	}
	theirs[s.name(dir)] = "another.exe"
	if !errors.Is(s.install(exe, dir), ErrConflict) || !errors.Is(s.uninstall(dir), ErrConflict) || theirs[s.name(dir)] != "another.exe" {
		t.Error("it changed what somebody else wrote", theirs)
	}
	if s.install(exe, `C:\a" --dir "b`) == nil || s.install("relative", dir) == nil {
		t.Error("it takes any path")
	}
}
