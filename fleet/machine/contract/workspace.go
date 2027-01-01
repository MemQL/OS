package contract

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// WorkspaceTask is a snapshot. No path on the machine is addressable.
type WorkspaceTask struct {
	Files  map[string]string `json:"files"`
	Output string            `json:"output"`
}

// WorkspaceResult describes the changed file and native tool events the worker observed.
type WorkspaceResult struct {
	Output  string `json:"output"`
	Content string `json:"content"`
	Tools   int    `json:"tools"`
}

const (
	MaxWorkspaceSourceBytes  = 16 << 10
	MaxWorkspaceContentBytes = 6 << 10
)

var sourceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}\.(go|py|js|ts|css|html|json|txt|md|csv|jsx|tsx|rs|java|c|h)$`)

func plainSource(name, content string) bool {
	if !sourceName.MatchString(name) || strings.Contains(name, "..") || !utf8.ValidString(content) || strings.ContainsAny(content, "\x00\uFFFD") {
		return false
	}
	switch strings.ToLower(name) {
	case "claude.md", "claude.local.md", "agents.md", "agents.override.md", "settings.json", "mcp.json", "package.json", "tsconfig.json", "jsconfig.json", "config.json", "instructions.md":
		return false
	}
	return true
}

func (w WorkspaceTask) Plain() bool {
	if len(w.Files) < 1 || len(w.Files) > 6 {
		return false
	}
	if _, ok := w.Files[w.Output]; !ok {
		return false
	}
	size := 0
	seen := map[string]bool{}
	for name, content := range w.Files {
		key := strings.ToLower(name)
		size += len(content)
		if size > MaxWorkspaceSourceBytes || seen[key] || !plainSource(name, content) {
			return false
		}
		seen[key] = true
	}
	return true
}
func (r WorkspaceResult) Plain() bool {
	if r.Tools < 1 || r.Tools > 64 || len(r.Content) > MaxWorkspaceContentBytes || strings.TrimSpace(r.Content) == "" || !plainSource(r.Output, r.Content) {
		return false
	}
	b, err := json.Marshal(r)
	return err == nil && len(b) <= MaxExtensionBytes
}
