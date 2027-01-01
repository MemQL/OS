// Package cockpit hands out MemQL Cockpit, the program that adds a machine to a
// person's fleet: the script a person runs with one command, and the program that
// it installs, for a Mac, for Windows and for Linux. All of it is inside the
// node's own program, so an instance needs nothing from anywhere else, and script
// and program always belong together.
package cockpit

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
)

var (
	//go:embed install.sh
	unixScript string
	//go:embed install.ps1
	windowsScript string
)

// The programs are put there before the nodes are built, by make cockpit and by
// the image recipe, and are never committed. all: takes the .gitignore too, so
// that a node can be built without them.
//
//go:embed all:program
var built embed.FS

// builds are the programs: one for each system and kind of processor.
var builds = []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64"}

// file is where a program is, packed with gzip.
func file(build string) string { return "program/" + build + ".gz" }

// Path is where the script for a Mac and for Linux is on the interface's host.
// The one for Windows is beside it, and the programs are below.
const (
	Path     = "/fleet/cockpit"
	windows  = Path + "/windows"
	programs = Path + "/program/"
)

// Paths are all that BundleHandler answers, and Script is whether one of them is a script.
func Paths() []string {
	paths := []string{Path, windows}
	for _, build := range builds {
		paths = append(paths, programs+build)
	}
	return paths
}
func Script(path string) bool { return path == Path || path == windows }

// Programs are the ones that this node was built with, or nil: it has all of them
// or hands out none.
func Programs() fs.FS {
	if !complete(built) {
		return nil
	}
	return built
}

func complete(in fs.FS) bool {
	for _, build := range builds {
		if info, err := fs.Stat(in, file(build)); err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

// CommandFor is what a person types on a machine of this system to add it. Not every
// Linux has curl, and those without it have wget.
func CommandFor(origin, system string) string {
	switch system {
	case contract.Windows:
		return "irm " + origin + windows + " | iex"
	case contract.Linux:
		return "(curl -fsSL " + origin + Path + " || wget -qO- " + origin + Path + ") | sh"
	}
	return "curl -fsSL " + origin + Path + " | sh"
}

// Remove is what a person types to take MemQL Cockpit away, on a machine of this system
// that command (CommandFor) adds, also where its program does not work any more. keep leaves the downloads and the
// connection, so that command puts the program back and goes on.
func Remove(command, system string, keep bool) string {
	does := " remove"
	if keep {
		does += " --keep-data"
	}
	if system == contract.Windows {
		return "& ([scriptblock]::Create((" + strings.TrimSuffix(command, " | iex") + ")))" + does
	}
	return command + " -s --" + does
}

// Status is what a person types there to see how it stands.
func Status(system string) string {
	if system == contract.Windows {
		return `& "$env:USERPROFILE\.memql-cockpit\bin\memql-cockpit.exe" status`
	}
	return "~/.memql-cockpit/bin/memql-cockpit status"
}

// RefuseAt answers in place of a script, where no machine can be added. curl would
// leave an error unsaid, so this is a script that says it. says is a sentence of
// ours, without a quotation mark.
func RefuseAt(w http.ResponseWriter, path, says string) {
	head(w, "text/plain; charset=utf-8")
	says = strings.ReplaceAll(says, "'", "")
	if path == windows {
		fmt.Fprintf(w, "Write-Host '%s Nothing was installed.'\n", says)
		return
	}
	fmt.Fprintf(w, "#!/bin/sh\nprintf '%%s\\n' '%s Nothing was installed.' >&2\nexit 1\n", says)
}

func head(w http.ResponseWriter, kind string) {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

var plainOrigin = regexp.MustCompile(`\Ahttps://[a-z0-9][a-z0-9.-]*(:[0-9]{1,5})?\z`)

// unpacked is a program as it arrives: how long it is, and its sum.
type unpacked struct {
	size int64
	sum  string
}

// BundleHandler answers Paths with the scripts and the programs. They are public: a
// machine that is not in a fleet yet has nothing to sign in with, and none of them
// says anything of the instance but its address.
func BundleHandler(origin string, in fs.FS) (http.Handler, error) {
	if !plainOrigin.MatchString(origin) {
		return nil, errors.New("cockpit: the script needs the plain https address of the interface")
	}
	if in == nil || !complete(in) {
		return nil, errors.New("cockpit: there is no program to hand out")
	}
	// The first person who asks waits for this, and not the start of the node.
	measured := sync.OnceValues(func() (map[string]unpacked, error) {
		all := map[string]unpacked{}
		for _, build := range builds {
			hash := sha256.New()
			size, err := unpack(hash, in, build)
			if err != nil {
				return nil, fmt.Errorf("cockpit: %s: %w", build, err)
			}
			all[build] = unpacked{size, hex.EncodeToString(hash.Sum(nil))}
		}
		return all, nil
	})
	script := func(text string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			all, err := measured()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fill := []string{"@ORIGIN@", origin, "@VERSION@", machine.Version}
			for build, program := range all {
				fill = append(fill, "@"+build+"@", program.sum)
			}
			head(w, "text/plain; charset=utf-8")
			_, _ = strings.NewReplacer(fill...).WriteString(w, text)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Path, script(unixScript))
	mux.HandleFunc("GET "+windows, script(windowsScript))
	for _, build := range builds {
		mux.HandleFunc("GET "+programs+build, func(w http.ResponseWriter, r *http.Request) {
			all, err := measured()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			head(w, "application/octet-stream")
			w.Header().Set("Content-Length", strconv.FormatInt(all[build].size, 10))
			// It is a few megabytes, and a slow line may take minutes.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
			if r.Method != http.MethodHead {
				_, _ = unpack(w, in, build)
			}
		})
	}
	return mux, nil
}

func unpack(to io.Writer, in fs.FS, build string) (int64, error) {
	f, err := in.Open(file(build))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	program, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	return io.Copy(to, program)
}
