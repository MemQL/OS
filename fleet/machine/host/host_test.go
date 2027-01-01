package host

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSupportFloor(t *testing.T) {
	for _, tc := range []struct {
		chip, system string
		memory       int
		ok           bool
	}{
		{"Apple M1", "macOS 13", 16, true}, {"Apple M4 Max", "macOS 15.1.2", 36, true},
		{"Apple A18 Pro", "macOS 26.0", 16, true}, {"Apple M2", "macOS 12.9", 64, false},
		{"Apple M1", "macOS 14", 8, false}, {"Intel i9", "macOS 14", 16, false},
		{"Apple", "macOS 14", 16, false}, {"Apple M2", "macOS 13.invalid", 16, false},
		{"Apple M2", "Linux 18.1", 16, false},
	} {
		if Supported(Info{Chip: tc.chip, System: tc.system, MemoryGB: tc.memory}) != tc.ok {
			t.Error(tc)
		}
	}
}

// What this machine says of itself is in the test's log, to be held against what its
// person knows of it.
func TestThisMachine(t *testing.T) {
	info, err := Inspect()
	if errors.Is(err, errUnsupported) {
		t.Skip(err)
	}
	t.Logf("%+v", info)
	t.Logf("models: %q, workbench: %q", info.NoModels(), info.NoWorkbench())
	if err != nil || info.Chip == "" || info.System == "" || info.MemoryGB < 1 || info.DiskBytes == 0 {
		t.Error("it does not know itself:", err)
	}
}

func TestReadings(t *testing.T) {
	counters := map[string]uint64{"hw.memsize": 16 << 30, "hw.pagesize": 16384, "vm.page_free_count": 10, "vm.page_purgeable_count": 20, "vm.page_pageable_external_count": 30, "kern.memorystatus_vm_pressure_level": 2}
	p := probe{
		counter: func(name string) (uint64, error) {
			v, ok := counters[name]
			if !ok {
				return 0, errors.New("missing")
			}
			return v, nil
		},
		text: func(name string) (string, error) {
			return map[string]string{"machdep.cpu.brand_string": "Apple M4", "kern.osproductversion": "14.2"}[name], nil
		},
		battery: func() (bool, error) { return true, nil },
		disk:    func() (uint64, error) { return 300 << 30, nil },
	}
	got, err := p.inspect()
	if err != nil || !Supported(got) || got.MemoryGB != 16 || !got.OnBattery || got.DiskBytes != 300<<30 || got.FreeBytes != 60*16384 {
		t.Fatal(got, err)
	}
	counters["vm.page_free_count"] = 1 << 24
	if got, err := p.inspect(); err != nil || got.FreeBytes != 16<<30 {
		t.Fatal("available exceeds memory")
	}
	counters["vm.page_free_count"] = ^uint64(0)
	if _, err := p.inspect(); err == nil {
		t.Fatal("overflow")
	}
	counters["vm.page_free_count"] = 10
	for _, level := range []uint64{0, 4, 8} {
		counters["kern.memorystatus_vm_pressure_level"] = level
		if got, err := p.inspect(); err != nil || got.FreeBytes != 0 {
			t.Fatal("ignored critical or unknown pressure")
		}
	}
	delete(counters, "vm.page_free_count")
	if _, err := p.inspect(); err == nil {
		t.Fatal("missing counter")
	}
	counters["vm.page_free_count"] = 10
	p.battery = func() (bool, error) { return false, errors.New("unknown") }
	if _, err := p.inspect(); err == nil {
		t.Fatal("unknown power")
	}
}

func TestKeychainUsesSeparateItemsAndScrubsBuffers(t *testing.T) {
	store := map[string][]byte{}
	var last []byte
	f := Keychain{call: func(op keyAction, id string, data []byte) ([]byte, error) {
		switch op {
		case put:
			if store[id] != nil {
				return nil, os.ErrExist
			}
			last = data
			store[id] = bytes.Clone(data)
		case get:
			if store[id] == nil {
				return nil, os.ErrNotExist
			}
			last = bytes.Clone(store[id])
			return last, nil
		case remove:
			if store[id] == nil {
				return nil, os.ErrNotExist
			}
			delete(store, id)
		default:
			t.Fatal("unexpected action")
		}
		return nil, nil
	}}
	if f.Put("node-1", "synthetic") != nil || !bytes.Equal(last, make([]byte, len(last))) {
		t.Fatal("write")
	}
	if !errors.Is(f.Put("node-1", "replacement"), os.ErrExist) {
		t.Fatal("overwrote key")
	}
	if _, err := f.Get("node-2"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("scope")
	}
	if v, err := f.Get("node-1"); v != "synthetic" || err != nil || !bytes.Equal(last, make([]byte, len(last))) {
		t.Fatal("get")
	}
	if f.Delete("node-1") != nil || f.Delete("node-1") != nil || len(store) != 0 {
		t.Fatal("delete")
	}
	f.call = func(keyAction, string, []byte) ([]byte, error) { return nil, errors.New("do not print synthetic") }
	if err := f.Put("node-1", "synthetic"); err == nil || strings.Contains(err.Error(), "synthetic") {
		t.Fatal("error disclosure")
	}
	f.call = func(keyAction, string, []byte) ([]byte, error) { t.Fatal("invalid input reached API"); return nil, nil }
	if f.Put("", "value") == nil || f.Put("node", "") == nil || f.Put("node", "bad\nvalue") == nil || f.Delete("bad\x00id") == nil {
		t.Fatal("bad input")
	}
}

func TestLaunchPlan(t *testing.T) {
	unix(t)
	home := t.TempDir()
	cfg := filepath.Join(home, "test & <profile>")
	exe := filepath.Join(home, "executable with spaces")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	started := false
	calls := 0
	job := agent{home: home, uid: 501, run: func(args ...string) error {
		calls++
		if len(args) < 2 || !strings.HasPrefix(args[1], "gui/501") {
			t.Fatal("domain")
		}
		switch args[0] {
		case "print":
			if !started {
				return os.ErrNotExist
			}
		case "bootstrap":
			if len(args) != 3 || started {
				t.Fatal("bootstrap")
			}
			started = true
		case "bootout":
			if !started {
				t.Fatal("bootout")
			}
			started = false
		default:
			t.Fatal("unexpected launch command")
		}
		return nil
	}}
	if err := job.install(exe, cfg); err != nil || !started {
		t.Fatal("install", err)
	}
	if err := job.install(exe, cfg); err != nil || !started {
		t.Fatal("duplicate", err)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", label(cfg)+".plist")
	body, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Args  []string `xml:"dict>array>string"`
		Label string   `xml:"dict>string"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil || doc.Label != label(cfg) || !slices.Equal(doc.Args, []string{exe, "run", "--dir", cfg}) {
		t.Fatal("program arguments", err)
	}
	if !bytes.Contains(body, []byte("RunAtLoad")) || !bytes.Contains(body, []byte("KeepAlive")) {
		t.Fatal("missing restart policy")
	}
	info, err := os.Stat(plist)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("permissions")
	}
	if err := job.uninstall(cfg); err != nil || started {
		t.Fatal("uninstall", err)
	}
	if err := job.uninstall(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left startup job")
	}
	n := calls
	if job.install(exe, "relative") == nil || job.install("relative", cfg) == nil || calls != n {
		t.Fatal("relative paths")
	}
	if err := os.Symlink(exe, plist); err != nil {
		t.Fatal(err)
	}
	if job.install(exe, cfg) == nil || job.uninstall(cfg) == nil || calls != n {
		t.Fatal("followed symlink")
	}
}
func TestLaunchFailureRollsBackOnlyNewFile(t *testing.T) {
	unix(t)
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	exe := filepath.Join(home, "worker")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	job := agent{home: home, uid: 501, run: func(args ...string) error {
		if args[0] == "print" {
			return os.ErrNotExist
		}
		return errors.New("bootstrap failed")
	}}
	if job.install(exe, cfg) == nil {
		t.Fatal("hidden bootstrap failure")
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", label(cfg)+".plist")
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left startup job")
	}
	if err := os.WriteFile(plist, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if job.install(exe, cfg) == nil || job.uninstall(cfg) == nil {
		t.Fatal("overwrote unrelated file")
	}
	if body, _ := os.ReadFile(plist); string(body) != "unrelated" {
		t.Fatal("foreign file changed")
	}
}

// Two programs on one Mac, with one folder and one id: neither finds, replaces
// or removes the other's login job or key.
func TestTwoProgramsStayApart(t *testing.T) {
	unix(t)
	home := t.TempDir()
	cfg, exe := filepath.Join(home, "cfg"), filepath.Join(home, "worker")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	loaded := map[string]bool{}
	launch := func(args ...string) error {
		name := filepath.Base(strings.TrimSuffix(args[len(args)-1], ".plist"))
		switch args[0] {
		case "print":
			if !loaded[name] {
				return os.ErrNotExist
			}
		case "bootstrap":
			loaded[name] = true
		case "bootout":
			delete(loaded, name)
		}
		return nil
	}
	first := agent{home: home, uid: 501, run: launch}
	second := agent{home: home, uid: 501, run: launch, job: Cockpit.Job}
	if first.install(exe, cfg) != nil || second.install(exe, cfg) != nil || len(loaded) != 2 {
		t.Fatal("one job for two programs", loaded)
	}
	if err := second.uninstall(cfg); err != nil || len(loaded) != 1 || !loaded[label(cfg)] {
		t.Fatal("the other program's job was taken away", err, loaded)
	}

	if Fleet.Job != "io.memql.fleet" || (Keychain{}).service() != "io.memql.fleet" {
		t.Error("the names of memql-fleet changed: its login jobs and keys are out there")
	}
	for _, taken := range []string{"io.memql.fleet", "io.memql.cockpit", "com."} {
		if strings.HasPrefix(Cockpit.Job, taken) || strings.HasPrefix(Cockpit.Keys, taken) {
			t.Errorf("%+v uses the names of %s", Cockpit, taken)
		}
	}
	if (Keychain{Service: Cockpit.Keys}).service() != Cockpit.Keys {
		t.Error("the key is stored under another name")
	}
}
