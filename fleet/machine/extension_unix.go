//go:build unix

package machine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Only a verified Codex installation may use the system's admin group
// (GID 80) on these macOS installation directories. The binary itself
// must never be writable by the group or by others.
func adminInstallDir(path string, mode os.FileMode, gid uint32) bool {
	if gid != 80 || !mode.IsDir() || mode&0002 != 0 || filepath.Clean(path) != path {
		return false
	}
	if path == "/Applications" {
		return true
	}
	for _, root := range []string{"/opt/homebrew", "/usr/local"} {
		switch path {
		case root, root + "/bin", root + "/Caskroom", root + "/Cellar", root + "/lib", root + "/lib/node_modules":
			return true
		}
		for _, dir := range []string{"/Caskroom/codex", "/Cellar/codex", "/lib/node_modules/@openai"} {
			if path == root+dir || strings.HasPrefix(path, root+dir+"/") {
				return true
			}
		}
	}
	return false
}

func signedCodex(path string) bool {
	return signedProgram(context.Background(), path, codexRequirement)
}

func singleWorkspaceFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

// The binary and its resolved parent directories must be owned by the
// current user or root. Check the signature after examining every ancestor.
func trustedProgram(path string, requireSignature bool) bool {
	for p := path; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil || st.Mode()&0002 != 0 {
			return false
		}
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 && int(owner.Uid) != os.Geteuid() {
			return false
		}
		if st.Mode()&0020 != 0 && !(requireSignature && runtime.GOOS == "darwin" && adminInstallDir(p, st.Mode(), owner.Gid)) {
			return false
		}
		if p == path {
			if !st.Mode().IsRegular() || st.Mode()&0111 == 0 {
				return false
			}
		} else if !st.IsDir() {
			return false
		}
		if filepath.Dir(p) == p {
			return !requireSignature || runtime.GOOS == "darwin" && signedCodex(path)
		}
	}
}

func extensionProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}

func privateProfile(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&0022 != 0 {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(owner.Uid) == os.Geteuid()
}
