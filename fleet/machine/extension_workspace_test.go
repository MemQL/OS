package machine

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

func editTask(id string) contract.ExtensionTask {
	return contract.ExtensionTask{ID: id, Model: "example-1", Prompt: delegatedPrompt,
		Workspace: &contract.WorkspaceTask{Output: "one.js", Files: map[string]string{"one.js": "old", "two.txt": "reference"}}}
}

func TestWorkspaceSeparateCapability(t *testing.T) {
	x := extensionHost{checked: time.Now(), list: []contract.Extension{{ID: contract.Codex, Installed: true, Authenticated: true, Version: "0.180.0", Workspace: true}}}
	ctx := t.Context()
	now := x.inventory(ctx)
	task := editTask(contract.Codex)
	if !offeredTask(now, &task) {
		t.Fatal("workspace unavailable")
	}
	x.legacyWorkspace = time.Now()
	old := x.inventory(ctx)
	if offeredTask(old, &task) || !offered(old, task.ID) || !now[0].Workspace || !x.list[0].Workspace {
		t.Fatal("losing text or changing cached capability")
	}
	task.Workspace = nil
	if !offeredTask(old, &task) {
		t.Fatal("text-only support lost")
	}
	x.legacyWorkspace = time.Time{}
	if !x.inventory(ctx)[0].Workspace {
		t.Fatal("legacy fallback persists")
	}
	for _, c := range []struct {
		id, version string
		want        bool
	}{
		{contract.Codex, "0.173.0", true}, {contract.Codex, "0.180.0", true}, {contract.Codex, "0.172.999", false},
		{contract.ClaudeCode, "2.1.358", true}, {contract.ClaudeCode, "2.1.356", false}, {"unknown", "2.1.358", false},
	} {
		if workspaceVersion(c.id, c.version) != c.want {
			t.Error(c)
		}
	}
}

func TestWorkspaceAgentOptions(t *testing.T) {
	for _, id := range []string{contract.Codex, contract.ClaudeCode} {
		task := editTask(id)
		args := strings.Join(extensionArgs(task), " ")
		expected := []string{"--model example-1"}
		if id == contract.Codex {
			expected = append(expected, `features.code_mode={enabled=false,direct_only_tool_namespaces=["functions"]}`, "--disable code_mode_host", "tools.update_plan.enabled=false", "tools.experimental_request_user_input.enabled=false", `permissions.fleet.filesystem={":workspace_roots"="write"}`, "--ignore-user-config", "--ignore-rules", "--disable shell_tool", "--disable apps", "--disable hooks", "--disable plugins", "--disable multi_agent", "permissions.fleet.network.enabled=false", "--ask-for-approval never", "--ephemeral")
			if !strings.HasSuffix(args, " -") || !strings.Contains(workspaceInput(task, "/private/work"), "reference") {
				t.Fatal("missing stdin source")
			}
		} else {
			expected = append(expected, "--safe-mode", "--restricted", "--strict-mcp-config", "--tools Read,Edit,Write", "--permission-mode acceptEdits", "--permission-prompts none", "--verbose", "--output-format stream-json", "--disable-slash-commands")
		}
		for _, flag := range expected {
			if !strings.Contains(args, flag) {
				t.Error("missing", flag)
			}
		}
		for _, blocked := range []string{"--sandbox", "dangerously", "--add-dir", "--allowedTools", task.Prompt, "reference"} {
			if strings.Contains(args, blocked) {
				t.Error("unsafe parameter", blocked)
			}
		}
		if !strings.Contains(workspaceInput(task, "/private/work"), task.Prompt) {
			t.Error("missing assignment")
		}
	}
}

const codexChanged = `{"type":"item.completed","item":{"type":"file_change","status":"completed","changes":[{"path":"one.js","kind":"update"}]}}` + "\n"
const codexDone = `{"type":"turn.completed"}`
const claudeRead = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","id":"a","input":{"file_path":"one.js"}}]}}` + "\n" +
	`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"old"}]}}` + "\n"
const claudeEdited = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","id":"b","input":{"file_path":"/private/work/one.js"}}]}}` + "\n" +
	`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"success"}]}}` + "\n"
const claudeDone = `{"type":"result","subtype":"success","is_error":false,"num_turns":3,"permission_denials":[]}`

func TestWorkspaceToolEvidence(t *testing.T) {
	for _, c := range []struct {
		id, events string
		count      int
	}{
		{contract.Codex, codexStarted + codexChanged + codexDone, 1},
		{contract.Codex, codexStarted + codexDone, 0},
		{contract.Codex, codexStarted + codexChanged, 0},
		{contract.Codex, codexStarted + strings.ReplaceAll(codexChanged, "one.js", "two.txt") + codexDone, 0},
		{contract.Codex, codexStarted + strings.ReplaceAll(codexChanged, "one.js", "../one.js") + codexDone, 0},
		{contract.Codex, codexStarted + strings.ReplaceAll(codexChanged, `"status":"completed"`, `"status":"failed"`) + codexDone, 0},
		{contract.Codex, codexStarted + codexChanged + codexDone + "\n" + codexChanged, 0},
		{contract.ClaudeCode, claudeRead + claudeEdited + claudeDone, 2},
		{contract.ClaudeCode, claudeRead + strings.ReplaceAll(claudeEdited, `"Edit"`, `"Write"`) + claudeDone, 2},
		{contract.ClaudeCode, claudeRead + claudeDone, 0},
		{contract.ClaudeCode, claudeEdited + strings.ReplaceAll(claudeDone, "false", "true"), 0},
		{contract.ClaudeCode, strings.ReplaceAll(claudeRead, "one.js", "/etc/passwd") + claudeEdited + claudeDone, 0},
		{contract.ClaudeCode, strings.ReplaceAll(claudeEdited, "/private/work/", "/private/workers/") + claudeDone, 0},
		{contract.ClaudeCode, strings.ReplaceAll(claudeEdited, `"content":"success"`, `"is_error":true`) + claudeDone, 0},
		{contract.ClaudeCode, strings.ReplaceAll(claudeEdited, `"Edit"`, `"Bash"`) + claudeDone, 0},
	} {
		task := editTask(c.id)
		guard := newWorkspaceTurn(task, "/private/work")
		accepted := true
		for row := range strings.Lines(c.events) {
			if !guard.accept(row) {
				accepted = false
				break
			}
		}
		if c.count > 0 && (!accepted || guard.count() != c.count) || c.count == 0 && accepted && guard.count() != 0 {
			t.Error(c.events)
		}
	}
	for _, event := range []string{
		`{"type":"item.started","item":{"type":"command_execution"}}`,
		`{"type":"item.started","item":{"type":"mcp_tool_call"}}`,
		`{"type":"item.started","item":{"type":"web_search"}}`,
	} {
		ctx, cancel := context.WithCancel(t.Context())
		w := limitedText{max: 4096, cancel: cancel, events: newWorkspaceTurn(editTask(contract.Codex), "/private/work")}
		if _, err := io.WriteString(&w, codexStarted+event+"\n"); err == nil || ctx.Err() == nil {
			t.Error("continued", event)
		}
		cancel()
	}
}

func TestWorkspaceFailurePrivacy(t *testing.T) {
	for _, c := range []struct{ id, events, reason string }{
		{contract.Codex, codexStarted + `{"type":"error","message":"secret"}`, "workspace_client"},
		{contract.Codex, codexStarted + `{"type":"item.started","item":{"type":"command_execution","command":"secret"}}`, "workspace_policy"},
		{contract.Codex, codexStarted + codexDone, "workspace_no_edit"},
		{contract.Codex, codexStarted + `{"type":"item.started","item":{"type":"tool_call","tool":"exec","input":"secret"}}`, "workspace_wrapper"},
		{contract.Codex, codexStarted + `{"type":"item.completed","item":{"type":"tool_call","tool":"apply_patch"}}`, "workspace_tool"},
		{contract.Codex, codexStarted + strings.ReplaceAll(codexChanged, "one.js", "../one.js"), "workspace_target"},
		{contract.Codex, codexStarted + strings.ReplaceAll(codexChanged, `"status":"completed"`, `"status":"failed"`), "workspace_patch"},
		{contract.ClaudeCode, claudeRead + claudeDone, "workspace_no_edit"},
		{contract.ClaudeCode, `{"type":"result","subtype":"error","is_error":true,"result":"secret"}`, "workspace_client"},
		{contract.ClaudeCode, strings.ReplaceAll(claudeRead, "one.js", "/private/secret"), "workspace_policy"},
	} {
		g := newWorkspaceTurn(editTask(c.id), "/private/work")
		for line := range strings.Lines(c.events) {
			if !g.accept(line) {
				break
			}
		}
		if got := g.reason(nil); got != c.reason {
			t.Errorf("got %q, want %s", got, c.reason)
		}
	}
	for _, id := range []string{contract.Codex, contract.ClaudeCode} {
		x := extensionHost{find: func(string) string { return "" }}
		if a := x.run(t.Context(), editTask(id)); a.Failure != "workspace_client" || a.JSON != nil {
			t.Fatal("client unavailable", a.Failure)
		}
	}
}

func TestWorkspaceReturnsOnlyChangedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unsupported workspace platform")
	}
	task := editTask(contract.Codex)
	for _, mode := range []string{"ok", "unchanged", "extra", "other", "symlink", "hardlink", "large", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := seedWorkspace(dir, task.Workspace); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(dir, task.Workspace.Output)
			content := "new\n"
			switch mode {
			case "unchanged":
				content = "old"
			case "large":
				content = strings.Repeat("x", contract.MaxWorkspaceContentBytes+1)
			case "invalid":
				content = "bad\x00"
			}
			if err := os.WriteFile(name, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "extra", "other":
				p := "extra"
				if mode == "other" {
					p = "two.txt"
				}
				if err := os.WriteFile(filepath.Join(dir, p), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("two.txt", name); err != nil {
					t.Skip(err)
				}
			case "hardlink":
				if err := os.Link(name, filepath.Join(t.TempDir(), "other")); err != nil {
					t.Fatal(err)
				}
			}
			text, err := workspaceResult(dir, task.Workspace, 1)
			if mode != "ok" {
				if err == nil || text != "" {
					t.Fatal("returned file", mode)
				}
				return
			}
			var got contract.WorkspaceResult
			if err != nil || json.Unmarshal([]byte(text), &got) != nil || got.Output != "one.js" || got.Content != content || got.Tools != 1 || strings.Contains(text, "reference") {
				t.Fatal(got, err)
			}
			if _, err = workspaceResult(dir, task.Workspace, 0); err == nil {
				t.Fatal("no tools")
			}
			names, _ := os.ReadDir(dir)
			if len(names) != 2 || !slices.ContainsFunc(names, func(f os.DirEntry) bool { return f.Name() == "one.js" }) {
				t.Error("bad seed")
			}
		})
	}
}
