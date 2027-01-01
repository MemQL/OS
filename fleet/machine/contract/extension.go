package contract

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Extension is a local observation. It conveys no right to run the program.
// A missing inventory means the machine has not reported one.
type Extension struct {
	ID            string `json:"id"`
	Installed     bool   `json:"installed"`
	Version       string `json:"version,omitempty"`
	Authenticated bool   `json:"authenticated"`
	Workspace     bool   `json:"workspace,omitempty"`
}

const (
	Codex      = "codex"
	ClaudeCode = "claude-code"

	MaxExtensionPromptBytes = 16 << 10
	MaxExtensionBytes       = 8 << 10
	MaxExtensionSeconds     = 300
)

func knownExtension(id string) bool { return id == Codex || id == ClaudeCode }

var extensionVersion = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)

func plainExtensions(list []Extension) bool {
	if len(list) > 2 || len(list) == 2 && list[0].ID == list[1].ID {
		return false
	}
	for _, x := range list {
		if x.Workspace && !x.Authenticated || !knownExtension(x.ID) || x.Version != "" && (!x.Installed || !extensionVersion.MatchString(x.Version)) || x.Authenticated && x.Version == "" {
			return false
		}
	}
	return true
}

// A workspace assignment carries a separate copy of supplied files. The
// program, options and environment are fixed by the worker.
type ExtensionTask struct {
	ID        string         `json:"id"`
	Prompt    string         `json:"prompt"`
	Model     string         `json:"model,omitempty"`
	Workspace *WorkspaceTask `json:"workspace,omitempty"`
}

var extensionModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)

func (t ExtensionTask) Plain() bool {

	if t.Workspace != nil && !t.Workspace.Plain() || !knownExtension(t.ID) || t.Model != "" && !extensionModel.MatchString(t.Model) ||
		len(t.Prompt) > MaxExtensionPromptBytes || !utf8.ValidString(t.Prompt) ||
		strings.TrimSpace(t.Prompt) == "" || strings.ContainsRune(t.Prompt, 0) {
		return false
	}
	// The complete /work reply, including JSON escaping, must fit the 64 KiB
	// poll limit. Leave a KiB for the ticket, heartbeat and deadline.
	b, err := json.Marshal(t)
	return err == nil && len(b) <= 63<<10
}
