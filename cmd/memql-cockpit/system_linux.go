package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/MemQL/OS/fleet/machine/local"
)

const theWindow = "/dev/tty"

// patience is how long it takes until a page that does not open says so.
var patience = 5 * time.Second

// openPage opens the person's browser, if they sit at a screen of this computer. What
// opens it may turn into the browser itself, which stays when this window closes.
func openPage(address string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("there is no screen")
	}
	cmd := exec.Command("xdg-open", address)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(patience):
		return nil
	}
}

func computerName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return name
}

func keysOf(dir string) local.Vault { return local.FileVault{Dir: dir} }
