package workstation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestShortNames(t *testing.T) {
	for _, c := range []struct {
		os, arch string
		n        int64
		want     string
	}{
		{"linux", "x64", 1, "lnx-x64-001"}, {"windows", "x64", 2, "win-x64-002"},
		{"macos", "arm64", 3, "mac-arm64-003"}, {"linux", "arm64", 1000, "lnx-arm64-1000"},
		{"linux", "x64", 99999, "lnx-x64-99999"}, {"macos", "arm64", 100000, ""},
		{"linux", "x64", 0, ""}, {"unknown", "arm64", 1, ""}, {"macos", "x86", 1, ""},
	} {
		if got := Hostname(c.os, c.arch, c.n); got != c.want {
			t.Errorf("%+v -> %s", c, got)
		}
	}
}

func TestProfileStrict(t *testing.T) {
	p := Default()
	if !p.Valid() || !p.Supports("linux") || p.Storage.Mode != "none" || p.Backup.Required || p.Network.Mode != "ethernet" || p.Tools == nil {
		t.Fatalf("%+v", p)
	}
	p.Network = Network{"wifi", "Office 2"}
	p.Storage = Storage{"nas", "backup.example.test", "workstations"}
	p.Backup = Backup{"restic", true}
	p.Tools = []string{"docker", "podman", "tailscale", "claude", "codex", "kimi", "azure-cli", "gh", "ssh", "avahi"}
	b, _ := json.Marshal(p)
	if _, ok := ParseProfile(b); !ok {
		t.Fatalf("rejected a valid profile %s", b)
	}
	for _, bad := range []string{
		strings.Replace(string(b), `"wifi"`, `"wifi","password":"x"`, 1),
		strings.Replace(string(b), `"wifi"`, `"wifi","mode":"wifi"`, 1),
		strings.Replace(string(b), `"network"`, `"NETWORK"`, 1),
		strings.Replace(string(b), "Office 2", strings.Repeat("z", 33), 1),
		strings.Replace(string(b), "Office 2", `x\nnext`, 1),
		strings.Replace(string(b), "backup.example.test", "evil@elsewhere", 1),
		strings.Replace(string(b), "backup.example.test", "localhost", 1),
		strings.Replace(string(b), "backup.example.test", "127.0.0.1", 1),
		strings.Replace(string(b), "workstations", "../dir", 1),
		strings.Replace(string(b), "restic", "none", 1),
		strings.Replace(string(b), "docker", "podman", 1),
		strings.Replace(string(b), "docker", "do-something", 1),
		string(b) + "{}", "null",
	} {
		if _, ok := ParseProfile([]byte(bad)); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	p.Backup.Mode = "time-machine"
	if p.Supports("linux") || !p.Supports("macos") {
		t.Fatal("wrong native provider")
	}
	p.Storage = Storage{Mode: "later"}
	if p.Valid() {
		t.Fatal("required storage deferred")
	}
}

func TestUbuntuWorkbenchDependencies(t *testing.T) {
	p := Default()
	p.Tools = []string{"workbench"}
	if p.Supports("linux") {
		t.Fatal("optional tool consent cannot be inferred")
	}
	p.Tools = append(p.Tools, "docker")
	if !p.Supports("linux") {
		t.Fatal("dependency included")
	}
}
