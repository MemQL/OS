package machine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// The bundled bin/codex launcher is a shell script. Use its signed native
// executable or the earlier single-file layout directly.
func codexApps(home string) []string {
	var paths []string
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
		for _, app := range []string{"ChatGPT.app", "Codex.app"} {
			root := filepath.Join(dir, app, "Contents", "Resources")
			paths = append(paths, filepath.Join(root, "codex-cli", "CodexCLI.app", "Contents", "MacOS", "codex"), filepath.Join(root, "codex"))
		}
	}
	return paths
}

// npm can install the native package beside the launcher or beneath it.
func npmCodex(prefix, system, arch string) []string {
	cpu, packageArch := "x86_64", "x64"
	if arch == "arm64" {
		cpu, packageArch = "aarch64", "arm64"
	} else if arch != "amd64" {
		return nil
	}
	target := cpu + "-unknown-linux-musl"
	if system == "darwin" {
		target = cpu + "-apple-darwin"
	} else if system != "linux" {
		return nil
	}
	pkg := "codex-" + system + "-" + packageArch
	launcher := filepath.Join(prefix, "codex")
	var paths []string
	for _, root := range []string{filepath.Join(launcher, "node_modules", "@openai", pkg), filepath.Join(prefix, pkg), launcher} {
		for _, dir := range []string{"codex", "bin"} {
			paths = append(paths, filepath.Join(root, "vendor", target, dir, "codex"))
		}
	}
	return paths
}

func brewCodex(path string) bool {
	if filepath.Clean(path) != path {
		return false
	}
	for _, root := range []string{"/opt/homebrew", "/usr/local"} {
		if path == root+"/bin/codex" || strings.HasPrefix(path, root+"/Caskroom/codex/") || strings.HasPrefix(path, root+"/Cellar/codex/") {
			return true
		}
	}
	return false
}

// Only look in known installation directories, even on a service with a
// caller-supplied PATH. Windows script shims would require a shell. Use
// their native executable instead, or report the agent as unavailable.
func findExtension(id string) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	var name string
	switch id {
	case contract.Codex:
		name = "codex"
	case contract.ClaudeCode:
		name = "claude"
	default:
		return ""
	}
	local := filepath.Join(home, ".local")
	packages := filepath.Join(home, ".codex", "packages", "standalone")
	roots := []string{filepath.Join(local, "bin"), filepath.Join(local, "share", "claude"), packages}
	paths := []string{filepath.Join(local, "bin", name)}
	var apps, native []string
	if id == contract.Codex {
		paths = append(paths, filepath.Join(packages, "current", "bin", name))
	}
	switch runtime.GOOS {
	case "windows":
		programs := filepath.Join(home, "AppData", "Local", "Programs", name)
		roots = append(roots, programs)
		paths = append(paths, filepath.Join(programs, name))
		if id == contract.Codex {
			arch, target := "x64", "x86_64-pc-windows-msvc"
			if runtime.GOARCH == "arm64" {
				arch, target = "arm64", "aarch64-pc-windows-msvc"
			}
			npm := filepath.Join(home, "AppData", "Roaming", "npm", "node_modules", "@openai", "codex")
			roots = append(roots, npm)
			for _, root := range []string{npm, filepath.Join(npm, "node_modules", "@openai", "codex-win32-"+arch)} {
				paths = append(paths, filepath.Join(root, "vendor", target, "codex", name))
			}
		}
		for i := range paths {
			paths[i] += ".exe"
		}
	default:
		if id == contract.Codex {
			for _, prefix := range []string{local, filepath.Join(home, ".npm-global"), "/opt/homebrew", "/usr/local", "/usr"} {
				native = append(native, npmCodex(filepath.Join(prefix, "lib", "node_modules", "@openai"), runtime.GOOS, runtime.GOARCH)...)
			}
			paths = append(paths, native...)
		}
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"} {
			roots = append(roots, dir)
			paths = append(paths, filepath.Join(dir, name))
		}
		roots = append(roots, "/opt/homebrew/Cellar", "/opt/homebrew/Caskroom", "/usr/local/Cellar", "/usr/local/Caskroom", "/usr/local/lib/node_modules", "/usr/lib/node_modules", "/opt/homebrew/lib/node_modules")
		if runtime.GOOS == "darwin" && id == contract.Codex {
			apps = codexApps(home)
			paths = append(paths, apps...)
		}
	}
	for _, path := range paths {
		full, err := filepath.EvalSymlinks(path)
		if err != nil || !filepath.IsAbs(full) {
			continue
		}
		// These are exact binary names. A link from an app bundle or
		// vendor directory must never expand the trusted search roots.
		if (slices.Contains(apps, path) || slices.Contains(native, path)) && path != full {
			continue
		}
		app, vendor := slices.Contains(apps, full), slices.Contains(native, full)
		known := app || vendor || slices.ContainsFunc(roots, func(root string) bool {
			rel, err := filepath.Rel(root, full)
			return err == nil && filepath.IsLocal(rel)
		})
		requireSignature := runtime.GOOS == "darwin" && id == contract.Codex && (app || vendor || brewCodex(full) || brewCodex(path))
		if known && trustedProgram(full, requireSignature) {
			return full
		}
	}
	return ""
}

// Keep the local login location, never tokens, API keys, MCP settings,
// injected runtime options, project paths or the pairing secret.
func extensionEnvironment(id string) []string {
	keys := []string{"HOME", "USER", "LANG", "LOGNAME"}
	path := "/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin"
	if runtime.GOOS == "windows" {
		keys = []string{"USERPROFILE", "USERNAME", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT", "WINDIR"}
		path = filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	env := []string{"PATH=" + path}
	// Respect a private login profile configured by the service. Refuse
	// an unsafe override instead of silently using a different account.
	key := ""
	switch id {
	case contract.ClaudeCode:
		key = "CLAUDE_CONFIG_DIR"
		env = append(env, "CLAUDE_CODE_SAFE_MODE=1")
	case contract.Codex:
		key = "CODEX_HOME"
	}
	dir := os.Getenv(key)
	if dir == "" && id == contract.Codex {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return nil
		}
		dir = filepath.Join(home, ".codex")
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			dir = ""
		}
	}
	if dir != "" {
		if !filepath.IsAbs(dir) || !privateProfile(dir) {
			return nil
		}
		// Codex still adds global instructions to model input with
		// --ignore-user-config and project_doc_max_bytes=0. Do not read
		// or expose such a profile or copy its credentials elsewhere.
		if id == contract.Codex {
			for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
				if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					return nil
				}
			}
		}
		env = append(env, key+"="+dir)
	}
	for _, key := range keys {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

var errExtensionOutput = errors.New("agent output exceeded its limit")

// An agent can stream many events even when its final answer is short.
type limitedText struct {
	data   bytes.Buffer
	max    int
	cancel context.CancelFunc
	events agentEvents
	row    int
}

type agentEvents interface{ accept(string) bool }

func (l *limitedText) Write(p []byte) (int, error) {
	if l.data.Len()+len(p) > l.max {
		l.cancel()
		return 0, errExtensionOutput
	}
	start := l.data.Len()
	n, err := l.data.Write(p)
	if l.events != nil {
		// Stop at the first unexpected event, even when it spans pipe reads.
		for i, c := range p[:n] {
			if c != '\n' {
				continue
			}
			end := start + i + 1
			if !l.events.accept(string(l.data.Bytes()[l.row:end])) {
				l.cancel()
				return n, errors.New("unexpected agent event")
			}
			l.row = end
		}
	}
	return n, err
}

func runExtension(parent context.Context, id, path string, args []string, input string) (string, string, error) {
	// Re-check a macOS installation immediately before sending work,
	// including any replacement made since the login probe.
	if runtime.GOOS == "darwin" && id == contract.Codex && input != "" && findExtension(id) != path {
		return "", "", errors.New("agent program changed")
	}
	dir, err := os.MkdirTemp("", "memql-agent-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	var events agentEvents
	if id == contract.Codex && input != "" {
		events = &codexTurn{}
	}
	return callExtension(parent, id, path, dir, dir, args, input, events)
}

func callExtension(parent context.Context, id, path, dir, scratch string, args []string, input string, events agentEvents) (string, string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	env := extensionEnvironment(id)
	if env == nil {
		return "", "", errors.New("invalid local login location")
	}
	cmd.Env = append(env, "TMPDIR="+scratch, "TEMP="+scratch, "TMP="+scratch)
	cmd.Stdin = strings.NewReader(input)
	out, diag := limitedText{max: 256 << 10, cancel: cancel}, limitedText{max: 32 << 10, cancel: cancel}
	out.events = events
	cmd.Stdout, cmd.Stderr = &out, &diag
	cmd.WaitDelay = time.Second
	if err := extensionProcess(cmd); err != nil {
		return "", "", err
	}
	if events != nil && out.row < out.data.Len() && !events.accept(string(out.data.Bytes()[out.row:])) {
		return "", "", errors.New("unexpected agent event")
	}
	return out.data.String(), diag.data.String(), nil
}
