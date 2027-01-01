//go:build unix

package setup

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// tether keeps a program that this one starts from outliving it. launchd and
// systemd end everything that a job has started, so there is nothing to do.
func tether(*exec.Cmd) {}

func hold(*os.Process) (release func()) { return func() {} }

func stop(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

// start is only of use on Windows. The other systems have a command for it.
func start(string, bool) error { return errors.ErrUnsupported }

// booted is when this machine started. A Mac never has to restart for this.
var booted = func() time.Time {
	said, _ := os.ReadFile("/proc/uptime")
	first, _, _ := strings.Cut(string(said), " ")
	up, err := strconv.ParseFloat(first, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Now().Add(-time.Duration(up * float64(time.Second)))
}
