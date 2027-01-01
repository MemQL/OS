package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

const theWindow = "CONIN$"

func openPage(address string) error {
	open, _ := windows.UTF16PtrFromString("open")
	page, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, open, page, nil, nil, windows.SW_SHOWNORMAL)
}

func computerName() string {
	name, _ := os.Hostname()
	return name
}

func keysOf(dir string) local.Vault {
	return local.FileVault{Dir: dir, Seal: host.Seal, Unseal: host.Unseal}
}

// discard gets the running program out of its folder. Windows does not delete a
// program that runs, but it moves it, and another one deletes it a moment later.
func discard(name string) {
	away := filepath.Join(os.TempDir(), fmt.Sprintf("memql-cockpit-%d.old.exe", time.Now().UnixNano()))
	if os.Rename(name, away) != nil {
		return
	}
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine: `cmd.exe /d /c ping -n 4 127.0.0.1 >nul & del /f /q "` + away + `"`}
	_ = cmd.Start()
}

// onceAtLogin is where Windows looks for what this person's next login opens. Only a
// test has it elsewhere.
var onceAtLogin = `Software\Microsoft\Windows\CurrentVersion\RunOnce`

// nextWindow has a window with the command open once, when the person has logged in
// again after a restart, or has it open for this instance no more. It is one of
// PowerShell's, for which every command is written that the person reads in there.
func nextWindow(program, origin string, opens bool, options ...string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, onceAtLogin, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	const name = "MemQL Cockpit"
	command := ` connect ` + origin + ` --yes`
	if opens {
		return key.SetStringValue(name, `powershell.exe -NoLogo -NoProfile -NoExit -Command "& '`+strings.ReplaceAll(program, "'", "''")+"'"+strings.Join(append([]string{command}, options...), " ")+`"`)
	}
	if now, _, err := key.GetStringValue(name); err != nil || !strings.Contains(now, command) {
		return nil
	}
	return key.DeleteValue(name)
}
