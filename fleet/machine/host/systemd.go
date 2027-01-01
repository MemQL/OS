package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// service has systemd start a program on Linux, as a service of the person's own.
type service struct {
	config string // the person's folder for settings
	person string
	job    string
	stays  func() bool // whether the person's services run without them
	run    func(program string, args ...string) error
}

func (s service) name(dir string) string { return s.job + "." + mark(dir) + ".service" }

// quoted is an argument as a unit file has it.
func quoted(argument string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(argument) + `"`
}

const lingering = "# It also had this person's services run while they are not logged in.\n"

func unit(executable, dir string, turnedOn bool) []byte {
	note := ""
	if turnedOn {
		note = lingering
	}
	return fmt.Appendf(nil, `# MemQL Cockpit wrote this, and takes it away with "memql-cockpit remove".
%s[Unit]
Description=MemQL Cockpit
StartLimitIntervalSec=0

[Service]
ExecStart=%s run --dir %s
Restart=always
RestartSec=15

[Install]
WantedBy=default.target
`, note, quoted(executable), quoted(dir))
}

func (s service) install(executable, dir string) error {
	if !validText(executable) || !filepath.IsAbs(executable) || !validText(dir) || !filepath.IsAbs(dir) {
		return ErrLogin
	}
	exe, err := os.Stat(executable)
	if err != nil || !exe.Mode().IsRegular() || exe.Mode().Perm()&0111 == 0 {
		return ErrLogin
	}
	path := filepath.Join(s.config, "systemd", "user", s.name(dir))
	old, err := read(path)
	switch {
	case err == nil:
		// Any other file of this name is somebody's own.
		if !bytes.Equal(old, unit(executable, dir, false)) && !bytes.Equal(old, unit(executable, dir, true)) {
			return ErrConflict
		}
	case errors.Is(err, os.ErrNotExist):
		// Without it a server would stop working for the fleet when they log out. It
		// also starts this person's services where nothing has yet.
		turnedOn := !s.stays() && s.run("loginctl", "enable-linger", s.person) == nil
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, unit(executable, dir, turnedOn), 0600) != nil {
			return ErrLogin
		}
	default:
		return ErrConflict
	}
	for i := 0; ; i++ {
		if s.run("systemctl", "--user", "daemon-reload") == nil && s.run("systemctl", "--user", "enable", "--now", s.name(dir)) == nil {
			return nil
		}
		if i == 5 {
			break
		}
		time.Sleep(patience)
	}
	if old == nil {
		_ = s.uninstall(dir)
	}
	return ErrLogin
}

// patience is how long the person's services get to start for the first time.
var patience = time.Second

func (s service) uninstall(dir string) error {
	path := filepath.Join(s.config, "systemd", "user", s.name(dir))
	old, err := read(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !bytes.HasPrefix(old, []byte("# MemQL Cockpit wrote this")) {
		return ErrConflict
	}
	stopped := s.run("systemctl", "--user", "disable", "--now", s.name(dir))
	if os.Remove(path) != nil {
		return ErrLogin
	}
	if bytes.Contains(old, []byte(lingering)) {
		if others, _ := filepath.Glob(filepath.Join(filepath.Dir(path), s.job+".*.service")); len(others) == 0 {
			_ = s.run("loginctl", "disable-linger", s.person)
		} else if other, err := read(others[0]); err == nil && !bytes.Contains(other, []byte(lingering)) {
			// That one takes it back, then.
			first, rest, _ := bytes.Cut(other, []byte("\n"))
			_ = os.WriteFile(others[0], slices.Concat(first, []byte("\n"+lingering), rest), 0600)
		}
	}
	_ = s.run("systemctl", "--user", "daemon-reload")
	if stopped != nil {
		return ErrLogin
	}
	return nil
}

// read takes a regular file only, and no large one.
func read(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, ErrConflict
	}
	return os.ReadFile(path)
}
