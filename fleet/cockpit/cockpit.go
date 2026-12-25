// Package cockpit hands out MemQL Cockpit, the program that adds a Mac to a
// person's fleet: the script a person runs with one command, and the program
// that it installs. Both are inside the node's own program, so an instance needs
// nothing from anywhere else, and the two always belong together.
package cockpit

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"time"
)

//go:embed install.sh
var script string

// The program is put there before the nodes are built, by make cockpit and by
// the image recipe, and is never committed. all: takes the .gitignore too, so
// that a node can be built without the program.
//
//go:embed all:program
var built embed.FS

const file = "program/memql-cockpit"

// Path is where the script is on the interface's host.
const Path = "/fleet/cockpit"

// Included is whether this node's program has a Cockpit to hand out.
func Included() bool {
	info, err := fs.Stat(built, file)
	return err == nil && info.Size() > 0
}

// Program is the program to hand out, or nil when it was not included.
func Program() []byte {
	b, _ := built.ReadFile(file)
	return b
}

// Command is what a person types on the Mac they add.
func Command(origin string) string { return "curl -fsSL " + origin + Path + " | sh" }

// Refuse answers in place of the script, where no machine can be added. curl
// would leave an error unsaid, so this is a script that says it. says is a
// sentence of ours, without a quotation mark.
func Refuse(w http.ResponseWriter, says string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	fmt.Fprintf(w, "#!/bin/sh\nprintf '%%s\\n' '%s Nothing was installed.' >&2\nexit 1\n", strings.ReplaceAll(says, "'", ""))
}

var plainOrigin = regexp.MustCompile(`\Ahttps://[a-z0-9][a-z0-9.-]*(:[0-9]{1,5})?\z`)

// Handler answers GET /fleet/cockpit with the script and /fleet/cockpit/program
// with the program. Both are public: a Mac that is not in a fleet yet has
// nothing to sign in with, and neither says anything of the instance but its
// address.
func Handler(origin string, program []byte) (http.Handler, error) {
	if !plainOrigin.MatchString(origin) {
		return nil, errors.New("cockpit: the script needs the plain https address of the interface")
	}
	if len(program) == 0 {
		return nil, errors.New("cockpit: there is no program to hand out")
	}
	sum := sha256.Sum256(program)
	filled := strings.NewReplacer("@ORIGIN@", origin, "@SHA256@", hex.EncodeToString(sum[:])).Replace(script)
	answer := func(kind string, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			// The program is a few megabytes, and a slow line may take minutes.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Path, answer("text/plain; charset=utf-8", []byte(filled)))
	mux.HandleFunc("GET "+Path+"/program", answer("application/octet-stream", program))
	return mux, nil
}
