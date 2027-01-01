package host

import (
	"os"
	"path/filepath"
	"strings"
)

// startup has Windows start a program when the person logs in, from their own
// list of programs. That takes no administrator, and the person finds it in the
// Task Manager under "Startup apps".
type startup struct {
	job   string
	list  programs
	start func(executable string, args ...string) error
}

// programs is the list: a command line under each name.
type programs interface {
	get(name string) (string, bool, error)
	set(name, line string) error
	remove(name string) error
}

func (s startup) name(dir string) string { return s.job + "." + mark(dir) }

// commandLine is what Windows takes apart again into the program and its
// arguments. A path there cannot have a quotation mark.
func commandLine(executable, dir string) string {
	return `"` + executable + `" run --dir "` + dir + `"`
}

func (s startup) install(executable, dir string) error {
	if !validText(executable) || !validText(dir) || strings.Contains(executable+dir, `"`) || !filepath.IsAbs(executable) || !filepath.IsAbs(dir) {
		return ErrLogin
	}
	if exe, err := os.Stat(executable); err != nil || !exe.Mode().IsRegular() {
		return ErrLogin
	}
	old, exists, err := s.list.get(s.name(dir))
	switch {
	case err != nil:
		return ErrLogin
	case exists && old != commandLine(executable, dir):
		return ErrConflict
	case !exists:
		if s.list.set(s.name(dir), commandLine(executable, dir)) != nil {
			return ErrLogin
		}
	}
	// One that runs already keeps its folder's lock, and the second one ends.
	if s.start(executable, "run", "--dir", dir) != nil {
		if !exists {
			_ = s.list.remove(s.name(dir))
		}
		return ErrLogin
	}
	return nil
}

func (s startup) uninstall(dir string) error {
	old, exists, err := s.list.get(s.name(dir))
	switch {
	case err != nil:
		return ErrLogin
	case !exists:
		return nil
	case !strings.HasSuffix(old, `run --dir "`+dir+`"`):
		return ErrConflict
	case s.list.remove(s.name(dir)) != nil:
		return ErrLogin
	}
	return nil
}
