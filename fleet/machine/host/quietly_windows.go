package host

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// quietly keeps a program of the system from opening a window of its own.
func quietly(cmd *exec.Cmd) {
	cmd.Env = append(os.Environ(), WindowsModules())
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
