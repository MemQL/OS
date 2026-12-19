package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
)

type agent struct {
	home string
	uid  int
	run  func(...string) error
}

func label(dir string) string {
	digest := sha256.Sum256([]byte(filepath.Clean(dir)))
	return fmt.Sprintf("io.memql.fleet.%x", digest[:12])
}

func plist(executable, dir string) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
 <key>Label</key><string>%s</string>
 <key>ProgramArguments</key>
 <array>
  <string>%s</string>
  <string>run</string>
  <string>--dir</string>
  <string>%s</string>
 </array>
 <key>RunAtLoad</key><true/>
 <key>KeepAlive</key><true/>
 <key>ThrottleInterval</key><integer>15</integer>
</dict>
</plist>
`, label(dir), html.EscapeString(executable), html.EscapeString(dir))
}

const loginDir = "Library/LaunchAgents"

var errLogin = errors.New("cannot manage the Fleet login job")
var errConflict = errors.New("existing login job differs from this Fleet configuration")

func Install(executable, configDir string) error {
	a, err := platformAgent()
	if err != nil {
		return err
	}
	return a.install(executable, configDir)
}
func Uninstall(configDir string) error {
	a, err := platformAgent()
	if err != nil {
		return err
	}
	return a.uninstall(configDir)
}

func (a agent) install(executable, dir string) error {
	if !validText(executable) || !filepath.IsAbs(executable) {
		return errLogin
	}
	exe, err := os.Stat(executable)
	if err != nil || !exe.Mode().IsRegular() || exe.Mode().Perm()&0111 == 0 {
		return errLogin
	}
	return a.configure(executable, dir)
}
func (a agent) uninstall(dir string) error { return a.configure("", dir) }

// configure never invokes a shell. A job is scoped to one config directory,
// so removing one instance cannot stop another worker on the same Mac.
func (a agent) configure(executable, dir string) error {
	if !validText(dir) || !filepath.IsAbs(dir) || a.uid <= 0 || !filepath.IsAbs(a.home) {
		return errLogin
	}
	dir = filepath.Clean(dir)
	root, err := os.OpenRoot(a.home)
	if err != nil {
		return errLogin
	}
	defer root.Close()
	name := label(dir)
	path := filepath.Join(loginDir, name+".plist")
	domain := fmt.Sprintf("gui/%d", a.uid)
	target := domain + "/" + name
	info, err := root.Lstat(path)
	exists := err == nil
	if exists {
		// Leave any foreign or modified file untouched, including symlinks.
		if !info.Mode().IsRegular() || info.Size() > 65536 {
			return errConflict
		}
		body, err := root.ReadFile(path)
		if err != nil {
			return errLogin
		}
		var old struct {
			Args []string `xml:"dict>array>string"`
		}
		if xml.Unmarshal(body, &old) != nil || len(old.Args) != 4 || !bytes.Equal(body, plist(old.Args[0], dir)) ||
			executable != "" && old.Args[0] != executable {
			return errConflict
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errLogin
	}
	if !exists && executable == "" {
		return nil
	}

	err = a.run("print", target)
	loaded := err == nil
	if !loaded && !errors.Is(err, os.ErrNotExist) {
		return errLogin
	}
	if executable == "" {
		if loaded && a.run("bootout", target) != nil {
			return errLogin
		}
		if root.Remove(path) != nil {
			return errLogin
		}
		return nil
	}
	if loaded {
		if !exists {
			return errConflict
		}
		return nil
	}
	if !exists {
		if root.MkdirAll(loginDir, 0700) != nil {
			return errLogin
		}
		f, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return errLogin
		}
		_, writeErr := f.Write(plist(executable, dir))
		if closeErr := f.Close(); writeErr != nil || closeErr != nil {
			_ = root.Remove(path)
			return errLogin
		}
	}
	if a.run("bootstrap", domain, filepath.Join(a.home, path)) != nil {
		if !exists {
			_ = root.Remove(path)
		}
		return errLogin
	}
	return nil
}
