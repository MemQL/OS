package machine

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// The native permission policies confine file tools. Validate the actual
// stream as an independent condition for returning the result. No provider
// log, path, message, command, or tool arguments are included in the answer.
type workspaceTurn struct {
	task         contract.ExtensionTask
	dir          string
	codex        codexTurn
	pending      map[string]bool
	edited, done bool
	tools        int
	failure      string
}

func newWorkspaceTurn(task contract.ExtensionTask, dir string) *workspaceTurn {
	return &workspaceTurn{task: task, dir: dir, pending: make(map[string]bool)}
}

func (g *workspaceTurn) count() int {
	if !g.done || !g.edited || len(g.pending) != 0 {
		return 0
	}
	return g.tools
}

func (g *workspaceTurn) reason(err error) string {
	switch {
	case g.failure != "":
		return g.failure
	case err != nil || !g.done:
		return workspaceClientFailed
	case g.count() == 0:
		return workspaceNoEdit
	default:
		return ""
	}
}

func (g *workspaceTurn) acceptsFile(path string, write bool) bool {
	// These are macOS provider events. Compare without resolving event
	// paths on the machine reading the transcript.
	name := strings.TrimPrefix(path, g.dir+"/")
	name = strings.TrimPrefix(name, "./")
	_, ok := g.task.Workspace.Files[name]
	return ok && (!write || name == g.task.Workspace.Output)
}

func (g *workspaceTurn) accept(row string) (ok bool) {
	defer func() {
		if !ok && g.failure == "" {
			g.failure = workspaceRefused
		}
	}()
	if g.done || !utf8.ValidString(row) {
		return false
	}
	if g.task.ID == contract.ClaudeCode {
		return g.claudeEvent(row)
	}
	var e struct {
		Type string
		Item struct {
			Type, Status, Tool string
			Changes            []struct{ Path, Kind string }
		}
	}
	if !cleanResult(row, &e) {
		return false
	}
	if e.Type == "error" || e.Type == "turn.failed" {
		g.failure = workspaceClientFailed
		return false
	}
	// Return only a small fixed diagnostic vocabulary. Never accept an
	// execution wrapper as evidence of a patch or echo its contents.
	if e.Item.Type == "tool_call" && e.Item.Tool == "exec" {
		g.failure = "workspace_wrapper"
		return false
	}
	if e.Item.Type == "tool_call" || e.Item.Type == "function_call_output" {
		g.failure = "workspace_tool"
		return false
	}
	if e.Item.Type != "file_change" {
		if !g.codex.accept(row) {
			return false
		}
		g.done = g.codex.complete
		return true
	}
	if !g.codex.started || len(e.Item.Changes) != 1 || !g.acceptsFile(e.Item.Changes[0].Path, true) || e.Item.Changes[0].Kind != "update" {
		g.failure = "workspace_target"
		return false
	}
	switch e.Type {
	case "item.started":
		return e.Item.Status == "in_progress"
	case "item.completed":
		if e.Item.Status != "completed" {
			if e.Item.Status == "failed" {
				g.failure = "workspace_patch"
			}
			return false
		}
		g.tools++
		g.edited = true
		return g.tools <= 64
	}
	return false
}

type claudePart struct {
	Type, Name, ID string
	Input          struct {
		FilePath string `json:"file_path"`
	}
	ToolUse string `json:"tool_use_id"`
	Error   bool   `json:"is_error"`
}

func (g *workspaceTurn) claudeEvent(row string) bool {
	var e struct {
		Type, Subtype string
		Parent        string            `json:"parent_tool_use_id"`
		Error         *bool             `json:"is_error"`
		Denials       []json.RawMessage `json:"permission_denials"`
		Message       json.RawMessage
	}
	if !cleanResult(row, &e) || e.Parent != "" {
		return false
	}
	switch e.Type {
	case "system", "rate_limit_event":
		return true
	case "assistant", "user":
		var message struct{ Content []claudePart }
		if json.Unmarshal(e.Message, &message) != nil {
			return false
		}
		for _, part := range message.Content {
			switch part.Type {
			case "thinking", "redacted_thinking", "text":
			case "tool_use":
				write := part.Name == "Edit" || part.Name == "Write"
				_, duplicate := g.pending[part.ID]
				if e.Type != "assistant" || (!write && part.Name != "Read") || part.ID == "" || duplicate ||
					!g.acceptsFile(part.Input.FilePath, write) || len(g.pending)+g.tools >= 64 {
					return false
				}
				g.pending[part.ID] = write
			case "tool_result":
				write, ok := g.pending[part.ToolUse]
				if e.Type != "user" || !ok || part.Error {
					return false
				}
				delete(g.pending, part.ToolUse)
				g.edited = g.edited || write
				g.tools++
			default:
				return false
			}
		}
		return true
	case "result":
		g.done = e.Subtype == "success" && e.Error != nil && !*e.Error && len(e.Denials) == 0 && len(g.pending) == 0
		if !g.done && len(e.Denials) == 0 && e.Error != nil && *e.Error {
			g.failure = workspaceClientFailed
		}
		return g.done
	}
	return false
}
