package local

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
)

// A machine that offers any model keeps which ones passed its test, so that a
// restart or a pause does not test them again. Its settings never hold the key.
func TestTestedModelsAreKept(t *testing.T) {
	digest := strings.Repeat("a", 64)
	tests, polls := make(chan bool, 8), make(chan string, 8)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"small:4b","digest":"`+digest+`","size":3000000000,"details":{"format":"gguf"}}]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/chat":
			tests <- true
			io.WriteString(w, `{"model":"small:4b","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n")
		}
	}))
	defer runtime.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/work") {
			b, _ := io.ReadAll(r.Body)
			polls <- string(b)
			select {
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
			}
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	client := func() *machine.Client {
		c, err := machine.New(server.URL, runtime.URL, server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) {
			return host.Info{Chip: "Apple M2", System: "macOS 14.1", MemoryGB: 16, FreeBytes: 10 << 30}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	dir := filepath.Join(t.TempDir(), "machine")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	key := "flm_" + strings.Repeat("m", 43)
	config := Config{Settings: machine.Settings{Instance: server.URL, ID: strings.Repeat("c", 24), AnyModel: true}, FileKey: true}
	if err := config.Save(dir, false); err != nil {
		t.Fatal(err)
	}
	vault := FileVault{Dir: dir}
	if err := vault.Put(config.Account(), key); err != nil {
		t.Fatal(err)
	}
	for start := range 2 {
		loaded, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		done := make(chan error, 1)
		go func() { done <- Pairing{Dir: dir, Config: loaded, Client: client(), Keys: vault}.Run(ctx) }()
		if body := <-polls; !strings.Contains(body, `"small:4b"`) {
			t.Error("it does not offer the model", body)
		}
		if start == 0 {
			// A pause ends the loop, and a resume starts another.
			if Pause(dir) != nil {
				t.Fatal("pause")
			}
			time.Sleep(600 * time.Millisecond)
			if err := Resume(dir); err != nil {
				t.Fatal(err)
			}
			<-polls
		}
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(tests) != 1 {
		t.Error("the model was tested", len(tests), "times")
	}
	kept, err := Read(dir, "settings.json")
	if err != nil || !strings.Contains(string(kept), digest) || strings.Contains(string(kept), key) {
		t.Errorf("the settings: %s %v", kept, err)
	}
}
