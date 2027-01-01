package cockpit_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine"
)

// Downstream nodes can still embed a single Apple Silicon worker. Keep the
// original Go signatures as well as the two routes and the installer digest.
func TestSingleProgramAPI(t *testing.T) {
	const origin = "https://os.example.test"
	var command func(string) string = cockpit.Command
	var refuse func(http.ResponseWriter, string) = cockpit.Refuse
	var handler func(string, []byte) (http.Handler, error) = cockpit.Handler
	if command(origin) != "curl -fsSL "+origin+cockpit.Path+" | sh" {
		t.Fatal(command(origin))
	}
	w := httptest.NewRecorder()
	refuse(w, "Unavailable.")
	if !strings.Contains(w.Body.String(), "Unavailable. Nothing was installed.") {
		t.Fatal(w.Body.String())
	}
	program := cockpit.Program()
	if (len(program) > 0) != cockpit.Included() {
		t.Fatal("program does not match availability")
	}
	if program == nil {
		program = []byte("mac program")
	}
	if _, err := handler(origin, nil); err == nil {
		t.Fatal("accepted an empty program")
	}
	if _, err := handler("http://os.example.test", program); err == nil {
		t.Fatal("accepted an insecure origin")
	}
	h, err := handler(origin, program)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) []byte {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", origin+cockpit.Path+path, nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %v", path, w.Code, w.Header())
		}
		return w.Body.Bytes()
	}
	script := string(get(""))
	if !strings.Contains(script, origin) || !strings.Contains(script, fmt.Sprintf("%x", sha256.Sum256(program))) ||
		!strings.Contains(script, cockpit.Path+"/program") || !bytes.Equal(get("/program"), program) {
		t.Fatal("script and program disagree")
	}
}

func TestOriginalWorkerMessages(t *testing.T) {
	if machine.Spare != 2<<30 || machine.Explain("waiting for work", "os.test") != "Connected, and waiting for work." ||
		!strings.Contains(machine.Trouble(machine.ErrOffline, "os.test"), "os.test") {
		t.Fatal("lost the original worker interface")
	}
}
