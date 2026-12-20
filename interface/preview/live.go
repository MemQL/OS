package preview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

// welcomePage is the gallery's page for the welcome: one stylesheet and one
// script of its own, and no style or script written in it.
//
//go:embed welcome.html
var welcomePage []byte

// LiveOptions are what the live page needs beside the gallery.
type LiveOptions struct {
	StandIn string // the stand-in's address, as the page reaches it
}

// choice is what the live page shows: a version for each screen chosen, and
// the look, kit and room chosen last. An empty value is the first of its
// list; an empty room is normal.
type choice struct {
	versions map[string]string // a screen's name to a version's id
	look     string
	kit      string
	density  string
}

// LiveHandler serves what Handler serves, and the live page: the page itself
// at /live/, /identity/enroll and /signed-out, its minified bundles, its
// settings naming the stand-in, the view of each screen as last chosen in the
// gallery or as the query asks, the welcome's document with the gallery's
// kits, the route the gallery chooses by, and a link to add a passkey with a
// code from enrol. At /welcome/ it serves the gallery's page for the welcome,
// under the live page's policy, which loads the welcome as the live page does
// and begins it where its query says.
func LiveHandler(o Options, live LiveOptions, enrol func() string) http.Handler {
	mux, g := newGallery(o)
	for _, b := range build.Bundles() {
		out, err := build.Bundle(b.Entry, true)
		mux.HandleFunc("GET /"+b.Name+".js", asset("text/javascript", func() []byte { return out.JS }, err))
		if len(out.CSS) > 0 {
			mux.HandleFunc("GET /"+b.Name+".css", asset("text/css", func() []byte { return out.CSS }, err))
		}
	}
	welcomeBundle, welcomeErr := build.Bundle("src/preview/welcome.page.ts", false)
	mux.HandleFunc("GET /welcome-page.js", asset("text/javascript", func() []byte { return welcomeBundle.JS }, welcomeErr))
	mux.HandleFunc("GET /welcome-page.css", asset("text/css", func() []byte { return welcomeBundle.CSS }, welcomeErr))
	offered := make([]view.OfferedKit, len(g.kits))
	for i, k := range g.kits {
		offered[i] = view.OfferedKit{ID: k.Name, Brand: k.Brand, Kit: k.Kit}
	}
	welcome := view.NewWelcome(offered, look.Looks(), examples.Kinds())
	// The stand-in account has chosen no look: the instance names the first
	// look, its default kit and the room normal, as for such an account.
	if len(offered) > 0 {
		welcome.Account = &view.WelcomeAccount{Look: look.Looks()[0].ID, Kit: offered[0].ID, Density: "normal"}
	}
	policy := build.Policy(live.StandIn)
	page := webapp.Page() // the document an instance serves

	serve := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	}
	for _, path := range []string{"/live/{$}", "/identity/enroll", "/signed-out"} {
		mux.HandleFunc("GET "+path, serve)
	}
	mux.HandleFunc("GET /welcome/{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(welcomePage)
	})
	mux.HandleFunc("GET /_interface/welcome", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, welcome) })
	mux.HandleFunc("GET /_interface/settings.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{"identity": live.StandIn, "api": ""})
	})
	mux.HandleFunc("GET /_interface/view", g.serveView)
	mux.HandleFunc("POST /_preview/choose", g.serveChoose)
	mux.HandleFunc("POST /_preview/enrol", func(w http.ResponseWriter, _ *http.Request) {
		// The code is escaped as a query escapes it; the page reads it back exactly.
		writeJSON(w, map[string]string{"address": "/identity/enroll#code=" + url.QueryEscape(enrol())})
	})
	return mux
}

// screenOf finds the screen by name; the caller holds g.mu.
func (g *gallery) screenOf(name string) (*screenState, bool) {
	i := slices.IndexFunc(g.state.Screens, func(s screenState) bool { return s.Name == name })
	if i < 0 {
		return nil, false
	}
	return &g.state.Screens[i], true
}

// serveChoose takes {"screen", "version", "look", "kit"} and an optional
// "density" as what the live page shows next.
func (g *gallery) serveChoose(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Screen  string `json:"screen"`
		Version string `json:"version"`
		Look    string `json:"look"`
		Kit     string `json:"kit"`
		Density string `json:"density"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&ask); err != nil {
		http.Error(w, `the request is not {"screen", "version", "look", "kit", "density"}`, http.StatusBadRequest)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.screenOf(ask.Screen)
	if !ok {
		http.Error(w, fmt.Sprintf("no screen %q", ask.Screen), http.StatusNotFound)
		return
	}
	if !slices.ContainsFunc(s.Versions, func(m generate.Made) bool { return m.ID == ask.Version }) {
		http.Error(w, fmt.Sprintf("no version %q of %s", ask.Version, ask.Screen), http.StatusBadRequest)
		return
	}
	if _, ok := look.ByID(ask.Look); !ok {
		http.Error(w, fmt.Sprintf("no look %q", ask.Look), http.StatusBadRequest)
		return
	}
	if !slices.ContainsFunc(g.kits, func(k NamedKit) bool { return k.Name == ask.Kit }) {
		http.Error(w, fmt.Sprintf("no kit %q", ask.Kit), http.StatusBadRequest)
		return
	}
	if ask.Density != "" && !slices.Contains(view.Densities, ask.Density) {
		http.Error(w, fmt.Sprintf("no room %q", ask.Density), http.StatusBadRequest)
		return
	}
	if g.chosen.versions == nil {
		g.chosen.versions = map[string]string{}
	}
	g.chosen.versions[ask.Screen] = ask.Version
	g.chosen.look = ask.Look
	g.chosen.kit = ask.Kit
	g.chosen.density = ask.Density
	w.WriteHeader(http.StatusNoContent)
}

// serveView answers the view of ?screen=<name>: the version chosen for that
// screen, or its first; the look and kit chosen last, or the first of each;
// the room chosen last, or normal. As on an instance, ?look=, ?kit= (a kit's
// name), ?density= and, for identity/sign-in, ?way= (a way of the sign-in
// example) are taken over the choice when they are on their lists.
func (g *gallery) serveView(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	name := query.Get("screen")
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.screenOf(name)
	if !ok {
		http.Error(w, fmt.Sprintf("no screen %q", name), http.StatusNotFound)
		return
	}
	made := s.Versions[0]
	if i := slices.IndexFunc(s.Versions, func(m generate.Made) bool { return m.ID == g.chosen.versions[name] }); i >= 0 {
		made = s.Versions[i]
	}
	arrangement := made.Arrangement
	if signin, ok := examples.ByID("signin"); ok && name == "identity/sign-in" {
		for _, way := range signin.Ways {
			if way.ID == query.Get("way") && screen.Check(way.Arrangement, s.Contents.Shape()) == nil {
				arrangement = way.Arrangement
			}
		}
	}
	l := look.Looks()[0]
	if chosen, ok := look.ByID(g.chosen.look); ok {
		l = chosen
	}
	if asked, ok := look.ByID(query.Get("look")); ok {
		l = asked
	}
	if len(g.kits) == 0 {
		http.Error(w, "the preview has no kit", http.StatusInternalServerError)
		return
	}
	k := g.kits[0]
	if i := slices.IndexFunc(g.kits, func(k NamedKit) bool { return k.Name == g.chosen.kit }); i >= 0 {
		k = g.kits[i]
	}
	if i := slices.IndexFunc(g.kits, func(k NamedKit) bool { return k.Name == query.Get("kit") }); i >= 0 {
		k = g.kits[i]
	}
	density := g.chosen.density
	if density == "" {
		density = "normal"
	}
	if asked := query.Get("density"); slices.Contains(view.Densities, asked) {
		density = asked
	}
	v, err := view.Assemble(s.Contents, arrangement, l, density, k.Brand, k.Kit, "plain", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, v)
}
