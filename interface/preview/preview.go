// Package preview serves the gallery: every version of the generated screens,
// those before sign-in and those after, side by side, and every example
// screen in each of its ways, in each look, mode and brand kit, on one
// machine. It is a development tool. The gallery's own controls are drawn by hand, not
// from a description.
package preview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
	"github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

//go:embed page.html
var page []byte

// The most versions one call of /_preview/more makes.
const maxMore = 12

// Options are what the gallery shows: the brand kits, in order, and the seed
// the first call for more versions uses.
type Options struct {
	Kits []NamedKit
	Seed uint64
}

// screenState is one screen and the versions made of it so far.
type screenState struct {
	Name     string          `json:"name"`
	Contents screen.Contents `json:"contents"`
	Versions []generate.Made `json:"versions"`
}

// kitState is a kit as the gallery reads it: its colours worked out by each
// look, by look id.
type kitState struct {
	Name    string                  `json:"name"`
	Brand   view.Brand              `json:"brand"`
	Colours map[string]view.Colours `json:"colours"`
}

type state struct {
	Screens  []screenState     `json:"screens"`
	Looks    []view.LookValues `json:"looks"`
	Kits     []kitState        `json:"kits"`
	Examples []examples.Kind   `json:"examples"` // drawn in their ways only: no more versions, not live
}

// gallery holds the versions in memory; they are gone when the process stops.
type gallery struct {
	kits []NamedKit // the kits, in the order of state.Kits

	mu     sync.Mutex
	state  state
	seed   uint64
	calls  uint64 // the calls for more versions answered so far
	chosen choice // what the live page shows, as last chosen in the gallery
}

// Handler serves the gallery page, its script and stylesheet, each look's
// skin at /skin/<id>.css, the state the page reads, and more versions on
// request. Each screen's versions start as
// its starters. The script is bundled when the handler is made; a bundle
// that fails is answered with status 500 and its error. Every kit must pass
// the checks ReadKit makes; one that does not panics.
func Handler(o Options) http.Handler {
	mux, _ := newGallery(o)
	return mux
}

// newGallery makes the gallery and the routes Handler serves.
func newGallery(o Options) (*http.ServeMux, *gallery) {
	g := &gallery{seed: o.Seed, kits: o.Kits}
	g.state.Examples = examples.All()
	for _, e := range catalogue.All() {
		c := e.Contents
		g.state.Screens = append(g.state.Screens, screenState{Name: c.Screen, Contents: c, Versions: generate.Starters(c.Shape())})
	}
	for _, l := range look.Looks() {
		g.state.Looks = append(g.state.Looks, view.Values(l))
	}
	for _, k := range o.Kits {
		c, err := colours(k)
		if err != nil {
			panic(fmt.Sprintf("preview: kit %s: %v", k.Name, err))
		}
		g.state.Kits = append(g.state.Kits, kitState{Name: k.Name, Brand: k.Brand, Colours: c})
	}

	bundle, bundleErr := build.Bundle("src/preview/preview.ts", false)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", build.Policy())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /preview.js", asset("text/javascript", func() []byte { return bundle.JS }, bundleErr))
	mux.HandleFunc("GET /preview.css", asset("text/css", func() []byte { return bundle.CSS }, bundleErr))
	// A skin is read from the checkout at each request, so a change to it
	// shows on the next load. One that cannot be built is not found: the look
	// is drawn in its values alone, as on an instance.
	mux.HandleFunc("GET /inter.woff2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "font/woff2")
		w.Write(webapp.Inter())
	})
	mux.HandleFunc("GET /skin/{file}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutSuffix(r.PathValue("file"), ".css")
		l, found := look.ByID(id)
		var css []byte
		var err error
		if ok && found && l.Skin {
			css, err = build.Skin(os.DirFS(build.Dir()), id, true)
		}
		if css == nil || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(css)
	})
	mux.HandleFunc("GET /_preview/state", g.serveState)
	mux.HandleFunc("POST /_preview/more", g.serveMore)
	return mux, g
}

// asset serves the body as the kind, or the bundle's error with status 500.
func asset(kind string, body func() []byte, bundleErr error) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if bundleErr != nil {
			http.Error(w, bundleErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", kind+"; charset=utf-8")
		w.Write(body())
	}
}

func (g *gallery) serveState(w http.ResponseWriter, _ *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	writeJSON(w, g.state)
}

// serveMore answers {"screen", "count"} with count more versions of that
// screen, far from those it has, and adds them to its list.
func (g *gallery) serveMore(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Screen string `json:"screen"`
		Count  int    `json:"count"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&ask); err != nil {
		http.Error(w, "the request is not {\"screen\", \"count\"}", http.StatusBadRequest)
		return
	}
	if ask.Count < 1 || ask.Count > maxMore {
		http.Error(w, fmt.Sprintf("count %d is not 1 to %d", ask.Count, maxMore), http.StatusBadRequest)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.IndexFunc(g.state.Screens, func(s screenState) bool { return s.Name == ask.Screen })
	if i < 0 {
		http.Error(w, fmt.Sprintf("no screen %q", ask.Screen), http.StatusNotFound)
		return
	}
	s := &g.state.Screens[i]
	have := make([]screen.Arrangement, len(s.Versions))
	for j, m := range s.Versions {
		have[j] = m.Arrangement
	}
	made := generate.More(s.Contents.Shape(), have, nil, g.seed+g.calls, ask.Count)
	g.calls++
	if made == nil {
		made = []generate.Made{}
	}
	s.Versions = append(s.Versions, made...)
	writeJSON(w, struct {
		Versions []generate.Made `json:"versions"`
	}{Versions: made})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
