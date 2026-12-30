// Package workstation describes the portable configuration of a Fleet machine.
// No member of a Profile is a credential or a command.
package workstation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// The longest supported prefix sets the common sequence ceiling.
const MaxOrdinal = 99999

func Hostname(platform, arch string, ordinal int64) string {
	prefix := map[string]string{"linux": "lnx", "windows": "win", "macos": "mac"}[platform]
	if prefix == "" || (arch != "arm64" && arch != "x64") || ordinal < 1 || ordinal > MaxOrdinal {
		return ""
	}
	return fmt.Sprintf("%s-%s-%03d", prefix, arch, ordinal)
}

type Network struct {
	Mode string `json:"mode"`
	SSID string `json:"ssid,omitempty"`
}
type Storage struct {
	Mode  string `json:"mode"`
	Host  string `json:"host,omitempty"`
	Share string `json:"share,omitempty"`
}
type Backup struct {
	Mode     string `json:"mode"`
	Required bool   `json:"required"`
}
type Profile struct {
	ID       string   `json:"id"`
	Revision int      `json:"revision"`
	Name     string   `json:"name"`
	Network  Network  `json:"network"`
	Storage  Storage  `json:"storage"`
	Backup   Backup   `json:"backup"`
	Tools    []string `json:"tools"`
}

func Default() Profile {
	return Profile{ID: "standard", Revision: 1, Name: "Standard", Network: Network{Mode: "ethernet"}, Storage: Storage{Mode: "none"}, Backup: Backup{Mode: "none"}, Tools: []string{}}
}

var (
	profileID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	shareName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _-]{0,62}$`)
	dnsLabel  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	toolIDs   = []string{"podman", "docker", "git", "gh", "azure-cli", "claude", "codex", "kimi", "ssh", "tailscale", "avahi", "power", "inference", "workbench"}
)

func validHost(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") || strings.HasSuffix(strings.ToLower(s), ".localhost") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		if !dnsLabel.MatchString(l) {
			return false
		}
	}
	return strings.ContainsAny(labels[len(labels)-1], "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
}

func safeText(s string, limit int) bool {
	if s == "" || len(s) > limit || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

func (p Profile) Valid() bool {
	if !profileID.MatchString(p.ID) || p.Revision < 0 || p.Revision > 1000000 || !safeText(p.Name, 80) || p.Tools == nil {
		return false
	}
	switch p.Network.Mode {
	case "ethernet":
		if p.Network.SSID != "" {
			return false
		}
	case "wifi":
		if !safeText(p.Network.SSID, 32) {
			return false
		}
	default:
		return false
	}
	switch s := p.Storage; s.Mode {
	case "none", "local", "later":
		if s.Host != "" || s.Share != "" {
			return false
		}
	case "nas":
		if !validHost(s.Host) || !shareName.MatchString(s.Share) || s.Share != strings.TrimSpace(s.Share) {
			return false
		}
	default:
		return false
	}
	switch p.Backup.Mode {
	case "none":
		if p.Backup.Required {
			return false
		}
	case "restic", "time-machine", "windows":
		if p.Storage.Mode != "nas" && p.Storage.Mode != "local" {
			return false
		}
	default:
		return false
	}
	for i, id := range p.Tools {
		if !slices.Contains(toolIDs, id) || slices.Contains(p.Tools[:i], id) {
			return false
		}
	}
	return true
}

func (p Profile) Supports(platform string) bool {
	if platform == "linux" && slices.Contains(p.Tools, "workbench") && !slices.Contains(p.Tools, "docker") {
		return false
	}
	return p.Valid() && (p.Backup.Mode == "none" || p.Backup.Mode == map[string]string{"linux": "restic", "macos": "time-machine", "windows": "windows"}[platform]) && Hostname(platform, "x64", 1) != ""
}

// Strict JSON also rejects duplicate keys, null fields and case-insensitive
// alternatives which the default decoder would accept. Omitted fields with
// defaults are allowed. Compare field names recursively after decoding.
func Strict(data []byte, dest any) bool {
	if len(data) == 0 || len(data) > 16384 || !utf8.Valid(data) || contract.UniqueJSON(data) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil {
		return false
	}
	canonical, err := json.Marshal(dest)
	var in, out map[string]any
	if err != nil || json.Unmarshal(data, &in) != nil || in == nil || json.Unmarshal(canonical, &out) != nil {
		return false
	}
	return sameFields(in, out)
}
func sameFields(in, out map[string]any) bool {
	for k, v := range in {
		other, exists := out[k]
		if !exists || v == nil {
			return false
		}
		if nested, ok := v.(map[string]any); ok {
			m, isMap := other.(map[string]any)
			if !isMap || !sameFields(nested, m) {
				return false
			}
		}
	}
	return true
}

func ParseProfile(data []byte) (Profile, bool) {
	var p Profile
	ok := Strict(data, &p) && p.Valid()
	return p, ok
}
