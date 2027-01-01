package machine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

const delegatedPrompt = "--model unsafe\n\nReview the example `$(false)`."
const codexStarted = "{\"type\":\"thread.started\"}\n{\"type\":\"turn.started\"}\n"

func fakeAgents(t *testing.T, id string, answer func(context.Context, []string) string) extensionHost {
	t.Helper()
	return extensionHost{find: func(name string) string {
		if name == id {
			return "/approved/" + name
		}
		return ""
	},
		call: func(ctx context.Context, _ string, path string, args []string, input string) (string, string, error) {
			if path != "/approved/"+id {
				t.Error(path)
			}
			switch {
			case len(args) == 1 && args[0] == "--version":
				if id == contract.ClaudeCode {
					return "2.1.357 (Claude Code)\n", "", nil
				}
				return "codex-cli 0.173.0\n", "", nil
			case input == "" && slices.Contains(args, "login"):
				return "", "Logged in using ChatGPT\n", nil
			case input == "" && slices.Contains(args, "auth"):
				return `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"private@example.com"}`, "", nil
			}
			if !strings.Contains(input, delegatedPrompt) || strings.Contains(strings.Join(args, " "), "unsafe") {
				t.Error("unsafe transport")
			}
			return answer(ctx, args), "", nil
		}}
}

func TestExtensionAuthAndDiscovery(t *testing.T) {
	for _, id := range []string{contract.Codex, contract.ClaudeCode} {
		x := fakeAgents(t, id, nil)
		a := x.inventory(t.Context())
		if len(a) != 2 || !offered(a, id) {
			t.Fatal(a)
		}
		data, _ := json.Marshal(a)
		if strings.Contains(string(data), "private") || strings.Contains(string(data), "approved") {
			t.Fatal("exposed account or location")
		}
		x.find = func(string) string { return "" }
		if !offered(x.inventory(t.Context()), id) {
			t.Fatal("unexpected discovery on every poll")
		}
		x.checked = time.Time{}
		if offered(x.inventory(t.Context()), id) {
			t.Fatal("kept a removed program")
		}
	}
	for _, c := range []struct{ id, version, out, err string }{
		{contract.Codex, "codex-cli 0.173.0", "", "Not logged in"},
		{contract.Codex, "codex-cli 0.173.0", "", "Logged in using an API key"},
		{contract.Codex, "codex-cli 0.173.0\nprivate@example.com", "", "Logged in using ChatGPT"},
		{contract.ClaudeCode, "2.1.357 (Claude Code)", `{"loggedIn":false,"authMethod":"claude.ai","apiProvider":"firstParty"}`, ""},
		{contract.ClaudeCode, "2.1.357 (Claude Code)", `{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`, ""},
		{contract.ClaudeCode, "2.1.357 (Claude Code)", `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"custom"}`, ""},
	} {
		x := fakeAgents(t, c.id, nil)
		x.call = func(_ context.Context, _, _ string, args []string, _ string) (string, string, error) {
			if args[0] == "--version" {
				return c.version, "", nil
			}
			return c.out, c.err, nil
		}
		if got := x.inventory(t.Context()); offered(got, c.id) {
			t.Error(got)
		}
	}
}

func TestExtensionProgramsIgnoreProjectPATH(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"codex", "claude", "codex.exe", "claude.exe", "codex.cmd"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("echo fake"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{contract.Codex, contract.ClaudeCode, "foo"} {
		file := findExtension(id)
		if strings.HasPrefix(file, dir) || id == "foo" && file != "" {
			t.Fatal("resolved untrusted binary")
		}
	}
	t.Setenv("OPENAI_API_KEY", "private")
	t.Setenv("ANTHROPIC_API_KEY", "private")
	t.Setenv("FLEET_TOKEN", "private")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("NODE_OPTIONS", "private")
	for _, id := range []string{contract.Codex, contract.ClaudeCode} {
		env := extensionEnvironment(id)
		if len(env) == 0 || strings.Contains(strings.Join(env, "\n"), "=private") {
			t.Fatal("inherited secrets or runtime overrides")
		}
	}
}

func TestExtensionCodexPrereleaseVersion(t *testing.T) {
	for _, suffix := range []string{"-alpha.5.1", "-beta.1", "-rc.12", ""} {
		x := fakeAgents(t, contract.Codex, nil)
		call := x.call
		x.call = func(ctx context.Context, id, path string, args []string, input string) (string, string, error) {
			if args[0] == "--version" {
				return "codex-cli 0.180.0" + suffix + "\n", "", nil
			}
			return call(ctx, id, path, args, input)
		}
		e, _ := x.probe(t.Context(), contract.Codex)
		if !e.Authenticated || e.Version != "0.180.0" {
			t.Errorf("invalid legacy inventory for %q: %+v", suffix, e)
		}
	}
	for _, suffix := range []string{"-alpha.", "-alpha.1.2.3.4", "-beta.1234567", "-rc.alice", "-nightly.2", "-alpha.1\nprivate"} {
		if codexVersion.MatchString("codex-cli 0.180.0" + suffix) {
			t.Errorf("unbounded suffix accepted %q", suffix)
		}
	}
}

func TestExtensionCommandAndOutput(t *testing.T) {
	for _, id := range []string{contract.Codex, contract.ClaudeCode} {
		x := fakeAgents(t, id, func(_ context.Context, args []string) string {
			got := strings.Join(args, " ")
			for _, no := range []string{"dangerously", "--allow", "--resume", "--remote"} {
				if strings.Contains(got, no) {
					t.Error("unexpected privilege", got)
				}
			}
			if !strings.Contains(got, "--model custom-model") {
				t.Error(got)
			}
			if id == contract.ClaudeCode {
				for _, flag := range []string{"--safe-mode", "--restricted", "--strict-mcp-config", "--tools  ", "--permission-mode dontAsk", "--permission-prompts none", "--system-prompt-snapshot off", "--disable-slash-commands", "--no-session-persistence", "--max-turns 1"} {
					if !strings.Contains(got, flag) {
						t.Error("missing", flag)
					}
				}
				return `{"type":"result","subtype":"success","is_error":false,"result":"checked","num_turns":1,"session_id":"private"}`
			}
			if slices.Contains(args, "--sandbox") {
				t.Error("sandbox flag overrides the narrower permissions profile")
			}
			for _, flag := range []string{
				`default_permissions="fleet"`, `permissions.fleet.filesystem={":workspace_roots"="read"}`, "permissions.fleet.network.enabled=false",
				`shell_environment_policy.inherit="none"`, `web_search="disabled"`, `forced_login_method="chatgpt"`,
				"skills.include_instructions=false", "project_doc_max_bytes=0", "skills.bundled.enabled=false", "developer_instructions=",
				"--disable shell_tool", "--disable shell_snapshot", "--disable multi_agent", "--disable multi_agent_v2",
				"--disable plugins", "--disable apps", "--disable hooks", "--disable mcp_connection_sharing", "--disable goals",
				"--ignore-user-config", "--ignore-rules", "--strict-config", "--no-daemon", "--ephemeral", "--ask-for-approval never", "--json",
			} {
				if !strings.Contains(got, flag) {
					t.Error("missing", flag)
				}
			}
			return "{\"type\":\"thread.started\",\"thread_id\":\"private\"}\n{\"type\":\"turn.started\"}\n{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"checked\"}}\n{\"type\":\"turn.completed\"}\n"
		})
		task := contract.ExtensionTask{ID: id, Prompt: delegatedPrompt, Model: "custom-model"}
		got := x.run(t.Context(), task)
		if got.Failure != "" || got.Model != task.Model || got.Attempt != 1 || string(got.JSON) != `{"text":"checked"}` {
			t.Fatal(got)
		}
		x.find = func(string) string { return "" }
		if got := x.run(t.Context(), task); got.Failure != "model_failed" || got.JSON != nil {
			t.Fatal("did not recheck auth")
		}
	}
	for _, c := range []struct{ id, data, failure string }{
		{contract.ClaudeCode, `{"type":"result","subtype":"success","is_error":true,"result":"error"}`, "model_failed"},
		{contract.ClaudeCode, `{"type":"result","subtype":"error","result":"error"}`, "model_failed"},
		{contract.ClaudeCode, `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"` + strings.Repeat("a", 8193) + `"}`, "too_large"},
		{contract.Codex, codexStarted + `{"type":"item.completed","item":{"type":"agent_message","text":"not ended"}}`, "model_failed"},
		{contract.Codex, codexStarted + `{"type":"item.completed","item":{"type":"command_execution"}}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":"bad"}}` + "\n" + `{"type":"turn.completed"}`, "model_failed"},
		{contract.Codex, `{"type":"error","message":"private"}`, "model_failed"},
		{contract.Codex, codexStarted + "{\"type\":\"turn.started\"}\n{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"bad\"}}\n{\"type\":\"turn.completed\"}", "model_failed"},
	} {
		x := fakeAgents(t, c.id, func(context.Context, []string) string { return c.data })
		if got := x.run(t.Context(), contract.ExtensionTask{ID: c.id, Prompt: delegatedPrompt}); got.Failure != c.failure || got.JSON != nil {
			t.Error(c.id, got.Failure, got.JSON != nil)
		}
	}
}

func TestExtensionCodexOnlyExpectedStartupNotice(t *testing.T) {
	const thread = "{\"type\":\"thread.started\"}\n"
	const turn = "{\"type\":\"turn.started\"}\n"
	const end = `{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}` + "\n" + `{"type":"turn.completed"}`
	const message = "Code Mode is unavailable because code-mode host is disabled. Code mode will fail closed; enable `features.code_mode_host` and install `codex-code-mode-host`."
	const notice = `{"type":"item.completed","item":{"type":"error","message":"` + message + `"}}` + "\n"
	if extensionText(contract.Codex, thread+notice+turn+end) != "ok" {
		t.Error("safe startup notice broke default-model response")
	}
	for _, events := range []string{
		thread + strings.Replace(notice, "disabled", "other", 1) + turn + end,
		thread + turn + notice + end, thread + notice + notice + turn + end, notice + thread + turn + end,
	} {
		if extensionText(contract.Codex, events) != "" {
			t.Error("unexpected diagnostic accepted")
		}
	}
}

func TestExtensionCancelsUnrequestedTool(t *testing.T) {
	for _, kind := range []string{"command_execution", "file_change", "mcp_tool_call", "collab_tool_call", "web_search", "new_tool"} {
		ctx, cancel := context.WithCancel(t.Context())
		w := limitedText{max: 1024, cancel: cancel, events: &codexTurn{}}
		for _, chunk := range []string{"{\"type\":\"thread.started\"}\n{\"type\":\"turn.started\"}\n{\"type\":", "\"item.started\",\"item\":{\"type\":\"" + kind + "\"}}"} {
			if _, err := io.WriteString(&w, chunk); err != nil || ctx.Err() != nil {
				t.Fatal("partial event triggered cancellation", err)
			}
		}
		if _, err := io.WriteString(&w, "\n"); err == nil || ctx.Err() == nil {
			t.Error("allowed", kind)
		}
		cancel()
	}
}

func TestExtensionRefusesCodexGlobalInstructions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []string{"", dir} {
		t.Setenv("CODEX_HOME", profile)
		for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
			if extensionEnvironment(contract.Codex) == nil {
				t.Fatal("clean profile blocked")
			}
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("private instructions"), 0600); err != nil {
				t.Fatal(err)
			}
			if extensionEnvironment(contract.Codex) != nil {
				t.Fatal("global instructions could leak")
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestExtensionLease(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		runs   int32
		result error
	}{
		{"success", 1, nil}, {"disabled", 0, errProtocol}, {"revoke", 0, errStale}, {"old", 0, nil}, {"cancel", 1, errStale}, {"unknown", 0, errProtocol}, {"mixed", 0, errProtocol}, {"duplicate", 0, errProtocol},
		{"battery", 0, nil}, {"allowed", 1, nil}, {"unplugBefore", 0, nil}, {"unplugDuring", 1, nil}, {"noGPU", 1, nil}, {"inspectionFailure", 0, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var called, beats, done, asks atomic.Int32
			unplug := tc.mode == "unplugBefore" || tc.mode == "unplugDuring"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var m map[string]any
				if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
					t.Error(err)
				}
				if r.Header.Get("Authorization") != "Bearer "+testKey {
					t.Error("missing worker auth")
				}
				switch r.URL.Path {
				case "/fleet/v1/work":
					seen := asks.Add(1)
					can := m["can"].(map[string]any)
					if tc.mode == "battery" || tc.mode == "inspectionFailure" {
						if can["extensions"] != nil {
							t.Error("offered an ineligible machine")
						}
						io.WriteString(w, `{"nothing":true}`)
						return
					}
					if tc.mode == "old" {
						if can["extensions"] != nil {
							w.WriteHeader(401)
							return
						}
						if m["jobs"] == nil || can["workbench"] == nil {
							t.Error("lost original capabilities")
						}
						io.WriteString(w, `{"nothing":true}`)
						return
					}
					if (tc.mode == "disabled") != (can["extensions"] == nil) || seen != 1 {
						t.Error("unexpected advertisement")
					}
					id := "codex"
					if tc.mode == "unknown" {
						id = "claude-code"
					}
					body := map[string]any{"ticket": "123", "attempt": 1, "heartbeat": 1, "deadline": time.Now().Add(time.Minute), "extension": contract.ExtensionTask{ID: id, Prompt: delegatedPrompt}}
					if tc.mode == "duplicate" {
						body["attempt"] = 2
					}
					if tc.mode == "mixed" {
						body["job"] = contract.Job{}
					}
					json.NewEncoder(w).Encode(body)
				case "/fleet/v1/extensions/123/alive":
					n := beats.Add(1)
					if m["attempt"] != 1.0 || m["progress"] != 0.0 {
						t.Error("wrong heartbeat")
					}
					json.NewEncoder(w).Encode(map[string]bool{"continue": tc.mode != "revoke" && (n == 1 || tc.mode != "cancel")})
				case "/fleet/v1/extensions/123/answer":
					done.Add(1)
					if unplug {
						if m["failure"] != "model_failed" || m["json"] != nil {
							t.Error("returned content after power loss")
						}
					} else if m["attempt"] != 1.0 || m["model"] != "" || m["seconds"] == nil || !reflect.DeepEqual(m["json"], map[string]any{"text": "checked"}) {
						t.Error(m)
					}
					io.WriteString(w, `{"accepted":true}`)
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer server.Close()
			a := anAbleMachine(t, ready(contract.Mac), host.Info{})
			c := a.c
			c.inspect = func() (host.Info, error) {
				info, _ := goodHost()
				switch tc.mode {
				case "noGPU":
					info.Kind = contract.Linux
					info.Systemd = true
				case "inspectionFailure":
					return info, errors.New("host unavailable")
				case "battery", "allowed":
					info.OnBattery = true
				case "unplugBefore":
					info.OnBattery = beats.Load() > 0
				case "unplugDuring":
					info.OnBattery = called.Load() > 0
				}
				return info, nil
			}
			c.origin, c.remote = server.URL, server.Client()
			c.Cockpit = true
			c.ExtensionAgents = tc.mode != "disabled"
			c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
				t.Error("workbench")
				return contract.Done{}, nil
			}
			c.extensions = fakeAgents(t, contract.Codex, func(ctx context.Context, _ []string) string {
				called.Add(1)
				if tc.mode == "cancel" || tc.mode == "unplugDuring" {
					select {
					case <-ctx.Done():
					case <-time.After(5 * time.Second):
						t.Error("lease cancellation lost")
					}
				}
				return codexStarted + `{"type":"item.completed","item":{"type":"agent_message","text":"checked"}}` + "\n" + `{"type":"turn.completed"}`
			})
			s := Settings{AnyModel: true, AllowBattery: tc.mode == "allowed"}
			if err := c.once(t.Context(), &s, testKey, nil); !errors.Is(err, tc.result) {
				t.Fatal(err)
			}
			wantAnswer := tc.mode == "success" || tc.mode == "allowed" || tc.mode == "noGPU" || unplug
			if called.Load() != tc.runs || wantAnswer != (done.Load() == 1) {
				t.Fatal(called.Load(), done.Load())
			}
			if tc.mode == "old" {
				if err := c.once(t.Context(), &s, testKey, nil); err != nil || asks.Load() != 3 {
					t.Fatal("unstable compatibility fallback", err, asks.Load())
				}
			}
		})
	}
}

func TestExtensionProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	path := "/bin/cat"
	got, _, err := runExtension(t.Context(), "", path, nil, delegatedPrompt)
	if err != nil || got != delegatedPrompt {
		t.Fatal("stdin", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := runExtension(ctx, "", "/bin/sleep", []string{"5"}, ""); err == nil || time.Since(start) > time.Second {
		t.Fatal("process kept running", err)
	}
}

func TestExtensionPrivateLoginDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	path := filepath.Join(t.TempDir(), "claude-code")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", path)
	pair := "CLAUDE_CONFIG_DIR=" + path
	if !slices.Contains(extensionEnvironment(contract.ClaudeCode), pair) {
		t.Error("lost private login profile")
	}
	if err := os.Chmod(path, 0777); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(extensionEnvironment(contract.ClaudeCode), pair) {
		t.Error("accepted shared profile")
	}
}

func TestExtensionMalformedTranscript(t *testing.T) {
	for _, row := range []struct{ id, body string }{
		{contract.ClaudeCode, `{"type":"result","subtype":"success","result":"first","result":"second","num_turns":1,"is_error":false}`},
		{contract.Codex, codexStarted + `{"type":"item.completed","item":{"type":"agent_message","text":"first","text":"second"}}` + "\n" + `{"type":"turn.completed"}`},
	} {
		if extensionText(row.id, row.body) != "" {
			t.Errorf("duplicate %s result accepted", row.id)
		}
	}
}
