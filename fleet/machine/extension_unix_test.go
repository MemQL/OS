//go:build unix

package machine

import (
	"os"
	"slices"
	"testing"
)

func TestExtensionCodexNativePaths(t *testing.T) {
	const home = "/Users/sample"
	got := codexApps(home)
	for _, p := range []string{
		"/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex",
		"/Applications/Codex.app/Contents/Resources/codex",
		home + "/Applications/Codex.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex",
	} {
		if !slices.Contains(got, p) {
			t.Error("missing app candidate", p)
		}
	}
	const prefix = "/opt/homebrew/lib/node_modules/@openai"
	paths := npmCodex(prefix, "darwin", "arm64")
	for _, p := range []string{
		prefix + "/codex/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/codex/codex",
		prefix + "/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex",
	} {
		if !slices.Contains(paths, p) {
			t.Error("missing native package", p)
		}
	}
}

func TestExtensionCodexAdminDirectories(t *testing.T) {
	if !brewCodex("/opt/homebrew/Caskroom/codex/0.173.0/codex-aarch64-apple-darwin") ||
		!brewCodex("/usr/local/Cellar/codex/0.173.0/bin/codex") ||
		brewCodex("/opt/homebrew/Caskroom/codex/../other/codex") ||
		brewCodex("/opt/homebrew/Caskroom/codex-fake/0.173.0/codex") {
		t.Error("incorrect package boundary")
	}
	dir := os.ModeDir | 0775
	for _, p := range []string{"/Applications", "/opt/homebrew/Caskroom", "/usr/local/bin", "/opt/homebrew/lib/node_modules"} {
		if !adminInstallDir(p, dir, 80) {
			t.Error("missed known admin directory", p)
		}
		if adminInstallDir(p, dir, 20) || adminInstallDir(p, dir|0002, 80) || adminInstallDir(p, 0775, 80) {
			t.Error("unsafe exception", p)
		}
	}
	for _, p := range []string{"/", "/Users/sample", "/opt/homebrew/other", "/Applications-other", "/opt/homebrew/Caskroom/codex/../../other"} {
		if adminInstallDir(p, dir, 80) {
			t.Error("unexpected trusted directory", p)
		}
	}
}
