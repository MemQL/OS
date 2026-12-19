package measure

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// runtimeStandIn answers the housekeeping requests of the runtime's own API
// as the runtime does, and keeps what it was asked.
type runtimeStandIn struct {
	mu      sync.Mutex
	asked   []string
	loaded  bool
	staysIn int // how many more reads of the loaded list still show the model
}

func (r *runtimeStandIn) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.asked = append(r.asked, req.Method+" "+req.URL.Path+" "+string(body))
		switch req.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.40.6"}`)
		case "/api/tags":
			io.WriteString(w, `{"models":[
				{"name":"other:1b","size":111,"details":{"format":"gguf"}},
				{"name":"small-model:4b","size":3320000000,"digest":"abc","details":{"format":"gguf","family":"fam","parameter_size":"4.2B","quantization_level":"Q4_K_M"}}]}`)
		case "/api/show":
			io.WriteString(w, `{"details":{"format":"gguf","family":"fam","parameter_size":"4.2B","quantization_level":"Q4_K_M"},
				"capabilities":["completion","thinking"],"license":"a long licence text"}`)
		case "/api/ps":
			if r.loaded && r.staysIn > 0 {
				r.staysIn--
			} else if r.loaded && r.staysIn == 0 && r.unloading() {
				r.loaded = false
			}
			if r.loaded {
				io.WriteString(w, `{"models":[{"name":"small-model:4b","size":4100000000,"size_vram":4100000000,"context_length":8192,"runner":"llama"}]}`)
			} else {
				io.WriteString(w, `{"models":[]}`)
			}
		case "/api/generate":
			io.WriteString(w, `{"model":"small-model:4b","done":true,"done_reason":"unload"}`)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// unloading reports whether the model was told to go.
func (r *runtimeStandIn) unloading() bool {
	for _, a := range r.asked {
		if strings.HasPrefix(a, "POST /api/generate") {
			return true
		}
	}
	return false
}

func TestOllama_DescribesAModelFromWhatTheRuntimeSays(t *testing.T) {
	r := &runtimeStandIn{}
	srv := r.serve(t)
	o := NewOllama(srv.URL, srv.Client())

	version, err := o.Version(context.Background())
	if err != nil || version != "0.40.6" {
		t.Fatalf("version = %q, %v", version, err)
	}
	m, err := o.Describe(context.Background(), "small-model:4b")
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	want := Model{Name: "small-model:4b", Format: "gguf", Family: "fam", Parameters: "4.2B", Quantization: "Q4_K_M",
		DiskBytes: 3320000000, Capabilities: []string{"completion", "thinking"}}
	if m.Name != want.Name || m.Format != want.Format || m.Family != want.Family || m.Parameters != want.Parameters ||
		m.Quantization != want.Quantization || m.DiskBytes != want.DiskBytes || strings.Join(m.Capabilities, ",") != "completion,thinking" {
		t.Errorf("model = %+v, want %+v", m, want)
	}
}

func TestOllama_AModelTheRuntimeDoesNotHoldIsAnError(t *testing.T) {
	r := &runtimeStandIn{}
	srv := r.serve(t)
	_, err := NewOllama(srv.URL, srv.Client()).Describe(context.Background(), "absent:9b")
	if err == nil || !strings.Contains(err.Error(), "absent:9b") {
		t.Fatalf("error = %v, want one naming the model", err)
	}
}

func TestOllama_SaysWhatALoadedModelTakes(t *testing.T) {
	r := &runtimeStandIn{loaded: true, staysIn: 5}
	srv := r.serve(t)
	o := NewOllama(srv.URL, srv.Client())
	got, ok, err := o.Loaded(context.Background(), "small-model:4b")
	if err != nil || !ok {
		t.Fatalf("Loaded: %v, %v", ok, err)
	}
	if got != (Loaded{Bytes: 4100000000, GraphicsBytes: 4100000000, ContextTokens: 8192, Runner: "llama"}) {
		t.Errorf("loaded = %+v", got)
	}
	if _, ok, _ := o.Loaded(context.Background(), "other:1b"); ok {
		t.Error("a model that is not loaded was reported loaded")
	}
}

// Unloading asks the runtime to keep the model for no time, and returns only
// when the runtime no longer lists it: a cold call made earlier would find
// the model still in memory and be a warm one.
func TestOllama_UnloadWaitsUntilTheModelIsGone(t *testing.T) {
	r := &runtimeStandIn{loaded: true, staysIn: 2}
	srv := r.serve(t)
	o := NewOllama(srv.URL, srv.Client())
	o.poll = time.Millisecond

	if err := o.Unload(context.Background(), "small-model:4b"); err != nil {
		t.Fatalf("Unload: %v", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		t.Fatal("Unload returned while the runtime still listed the model")
	}
	var sent map[string]any
	for _, a := range r.asked {
		if rest, ok := strings.CutPrefix(a, "POST /api/generate "); ok {
			if err := json.Unmarshal([]byte(rest), &sent); err != nil {
				t.Fatalf("unload body: %v", err)
			}
		}
	}
	if sent["model"] != "small-model:4b" || sent["keep_alive"] != float64(0) {
		t.Errorf("unload sent %v, want the model kept for no time", sent)
	}
}

func TestOllama_UnloadGivesUpWhenTheModelStays(t *testing.T) {
	r := &runtimeStandIn{loaded: true, staysIn: 1 << 30}
	srv := r.serve(t)
	o := NewOllama(srv.URL, srv.Client())
	o.poll = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := o.Unload(ctx, "small-model:4b"); err == nil {
		t.Fatal("Unload returned no error for a model that stayed loaded")
	}
}

func TestOllama_AFailedRequestKeepsTheRuntimesWords(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"error":"the runtime is closing"}`)
	}))
	t.Cleanup(srv.Close)
	_, err := NewOllama(srv.URL, srv.Client()).Version(context.Background())
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "the runtime is closing") {
		t.Fatalf("error = %v, want the status and the runtime's words", err)
	}
}
