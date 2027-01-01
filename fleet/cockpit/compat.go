package cockpit

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Keep the original API for nodes that serve a single Apple Silicon
// program. New nodes use Programs and BundleHandler for all platforms.

//go:embed install_mac.sh
var macScript string

const singleFile = "program/memql-cockpit"

// Included reports whether the original Mac program is available.
func Included() bool {
	if Programs() != nil {
		return true
	}
	b, _ := built.ReadFile(singleFile)
	return len(b) != 0
}

// Program returns the uncompressed Apple Silicon executable.
func Program() []byte {
	if all := Programs(); all != nil {
		var raw bytes.Buffer
		if _, err := unpack(&raw, all, "darwin-arm64"); err != nil {
			return nil
		}
		return raw.Bytes()
	}
	b, _ := built.ReadFile(singleFile)
	return b
}

// Command returns the Mac installation command.
func Command(origin string) string { return CommandFor(origin, contract.Mac) }

// Refuse returns the shell response for unavailable enrollment.
func Refuse(w http.ResponseWriter, says string) { RefuseAt(w, Path, says) }

// Handler serves a single Mac installer and its original download URL.
func Handler(origin string, program []byte) (http.Handler, error) {
	if !plainOrigin.MatchString(origin) {
		return nil, errors.New("cockpit: the script needs a plain HTTPS origin")
	}
	if len(program) == 0 {
		return nil, errors.New("cockpit: there is no program to hand out")
	}
	sum := sha256.Sum256(program)
	filled := strings.NewReplacer("@ORIGIN@", origin, "@SHA256@", hex.EncodeToString(sum[:])).Replace(macScript)
	answer := func(kind string, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			head(w, kind)
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Path, answer("text/plain; charset=utf-8", []byte(filled)))
	mux.HandleFunc("GET "+Path+"/program", answer("application/octet-stream", program))
	return mux, nil
}
