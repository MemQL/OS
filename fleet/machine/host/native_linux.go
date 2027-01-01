package host

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

func inspectPlatform() (Info, error) {
	return machineFiles{root: "/", arm: runtime.GOARCH == "arm64", run: graphics.ask, disk: diskSpace}.inspect(context.Background())
}

// There is no store for keys that every Linux has. The key is in a private file
// of the person's own, as their SSH keys are (local.FileVault).
func platformKey(string, keyAction, string, []byte) ([]byte, error) { return nil, errUnsupported }

func platformLogin(name string) (login, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, ErrLogin
	}
	me, err := user.Current()
	if err != nil {
		return nil, ErrLogin
	}
	return service{config: config, person: me.Username, job: name, stays: func() bool { return lingers(me.Username) }, run: func(program string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		// A shell that somebody became this person in knows nothing of their services.
		runtime := "/run/user/" + strconv.Itoa(os.Getuid())
		cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+runtime, "DBUS_SESSION_BUS_ADDRESS=unix:path="+runtime+"/bus")
		return cmd.Run()
	}}, nil
}

func platformStay() string {
	me, err := user.Current()
	if err != nil || lingers(me.Username) {
		return ""
	}
	return "sudo loginctl enable-linger " + me.Username
}

// lingers is whether this person's services run while they are not logged in.
func lingers(name string) bool {
	_, err := os.Stat(filepath.Join("/var/lib/systemd/linger", filepath.Base(name)))
	return err == nil
}
