package browser_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
	"github.com/MemQL/OS/interface/web/app/build"
)

// measuredScreen is a screen the measurement draws: its name in a finding,
// its contents, the arrangements to draw it in (its starters when there are
// none), the sample a gallery or the page draws it with, if it has one, and
// the shell the page draws around it, if it draws one.
type measuredScreen struct {
	name         string
	contents     screen.Contents
	arrangements []screen.Arrangement
	sample       any
	shell        *shell
}

// screenSources are where the screens to measure come from, in order. To
// measure more screens, add a source: a name and a function that returns
// them.
var screenSources = []struct {
	name    string
	screens func() []measuredScreen
}{
	// Every screen of the catalogue, in each of its starter arrangements.
	{"catalogue", func() []measuredScreen {
		var out []measuredScreen
		for _, e := range catalogue.All() {
			out = append(out, measuredScreen{name: e.Contents.Screen, contents: e.Contents})
		}
		return out
	}},
	// Every example, in each of its ways, with its sample: those the welcome
	// offers and those it does not offer yet.
	{"examples", func() []measuredScreen {
		var out []measuredScreen
		for _, k := range examples.All() {
			m := measuredScreen{name: "example/" + k.ID, contents: k.Contents, sample: k.State}
			for _, w := range k.Ways {
				m.arrangements = append(m.arrangements, w.Arrangement)
			}
			out = append(out, m)
		}
		return out
	}},
	// The workspace's screens inside the shell the signed-in page draws
	// around them: Home, an app's screen, a kind's, a page's and a record's.
	{"workspace", workspaceScreens},
}

// link is one link of the shell around a workspace screen, as the page
// hands it to the drawing: its words, its address, whether it is the
// current one ("page", or "true" for the place a deeper screen is in), and
// the links inside it. A link with no address is drawn as a button.
type link struct {
	Label   string `json:"label"`
	Href    string `json:"href,omitempty"`
	Current string `json:"current,omitempty"`
	Links   []link `json:"links,omitempty"`
}

// shell is what the signed-in page draws around a workspace screen: the
// account's name, Home and the person's apps with the places of the open
// one, the breadcrumbs from Home, and the person's menu.
type shell struct {
	Account string `json:"account,omitempty"`
	Places  []link `json:"places"`
	Crumbs  []link `json:"crumbs"`
	Menu    []link `json:"menu"`
}

// item is one item of a workspace screen's list as the page hands it to the
// drawing: what its button says, and the links it holds.
type item struct {
	ID    string            `json:"id"`
	Label string            `json:"label"`
	Note  string            `json:"note,omitempty"`
	Marks []string          `json:"marks,omitempty"`
	Says  map[string]string `json:"says,omitempty"`
	Links []link            `json:"links,omitempty"`
}

// workspaceState is the state the page draws a workspace screen with.
type workspaceState struct {
	Step  string            `json:"step"`
	Facts map[string]string `json:"facts,omitempty"`
	Items []item            `json:"items,omitempty"`
}

// workspaceScreens are the screens of the workspace, each with the shell
// the page draws around it and the state it draws it with: Home, the
// catalogue's, with the person's apps and each app's kinds as links
// (test/looks.ts adds the list of apps to it, as the page does); then
// Campaigns' screen, its audiences, its delivery page and one audience,
// each drawn as the page draws it.
func workspaceScreens() []measuredScreen {
	at := func(path string) string { return "/apps/" + path + "?account=self" }
	kinds := []link{
		{Label: "Audiences", Href: at("campaigns/audience")},
		{Label: "Templates", Href: at("campaigns/template")},
		{Label: "Senders", Href: at("campaigns/sender")},
		{Label: "Journeys", Href: at("campaigns/journey")},
	}
	// Home and the person's apps. Inside Campaigns, its kinds and its page
	// are listed below it, and the one named is current.
	places := func(inside bool, named, current string) []link {
		campaigns := link{Label: "Campaigns", Href: at("campaigns")}
		home := link{Label: "Home", Href: "/"}
		if !inside {
			home.Current = "page"
		} else {
			campaigns.Links = append(slices.Clone(kinds), link{Label: "Delivery", Href: at("campaigns/delivery")})
			for i := range campaigns.Links {
				if campaigns.Links[i].Label == named {
					campaigns.Links[i].Current = current
				}
			}
			if named == "" {
				campaigns.Current = "page"
			}
		}
		return []link{home, campaigns, {Label: "Branding", Href: at("branding")}, {Label: "Fleet", Href: at("fleet")}, {Label: "Deployables", Href: at("deployables")}}
	}
	around := func(p []link, crumbs ...link) *shell {
		return &shell{Account: "Example Organization", Places: p, Crumbs: crumbs,
			Menu: []link{{Label: "Appearance", Href: "/look"}, {Label: "Screens", Href: "/screens"}, {Label: "Sign out"}}}
	}
	home, app, audiences := link{Label: "Home", Href: "/"}, link{Label: "Campaigns", Href: at("campaigns")}, link{Label: "Audiences", Href: at("campaigns/audience")}

	back := screen.Action{ID: "back", Label: "Back", Weight: "secondary", Does: "back"}
	open := screen.Action{ID: "open", Label: "Open", Weight: "secondary", Does: "open"}
	apps := func(step screen.Step) screen.Contents {
		return screen.Contents{Format: screen.Format, Screen: "os/apps", Steps: []screen.Step{step}}
	}
	options := func(label string) *screen.Collection {
		return &screen.Collection{ID: "options", Label: label, Empty: "Nothing available here.", Actions: []screen.Action{open}}
	}
	says := func(words string) map[string]string { return map[string]string{"open": words} }

	start, _ := catalogue.Screen("os/home")
	return []measuredScreen{
		{name: "workspace/home", contents: start.Contents, shell: around(places(false, "", ""), link{Label: "Home"}),
			sample: workspaceState{Step: "home", Facts: map[string]string{"name": "Sample Person", "account": "Example Organization", "role": "Owner"}, Items: []item{
				{ID: "campaigns", Label: "Campaigns", Note: "Manage audiences and email journeys.", Links: kinds},
				{ID: "branding", Label: "Branding", Note: "Inspect brand kits and their available outputs.", Links: []link{{Label: "Brand kits", Href: at("branding/kit")}}},
				{ID: "fleet", Label: "Fleet", Note: "Inspect machines and manage your own.", Links: []link{{Label: "Machines", Href: at("fleet/machine")}}},
				{ID: "deployables", Label: "Deployables", Note: "Browse websites and their available sections.", Links: []link{{Label: "Websites", Href: at("deployables/website")}}},
			}}},
		{name: "workspace/app", shell: around(places(true, "", ""), home, link{Label: "Campaigns"}),
			contents: apps(screen.Step{ID: "app", Title: "Campaigns", Lead: "Manage audiences and email journeys.", Actions: []screen.Action{back}, Collection: options("Options")}),
			sample: workspaceState{Step: "app", Items: []item{
				{ID: "0", Label: "Audiences", Note: "4 actions", Says: says("Browse")},
				{ID: "1", Label: "Templates", Note: "6 actions", Says: says("Browse")},
				{ID: "2", Label: "Senders", Note: "2 actions", Says: says("Browse")},
				{ID: "3", Label: "Journeys", Note: "4 actions", Says: says("Browse")},
				{ID: "4", Label: "Delivery", Note: "1 action", Says: says("Open")},
			}}},
		{name: "workspace/kind", shell: around(places(true, "Audiences", "page"), home, app, link{Label: "Audiences"}),
			contents: apps(screen.Step{ID: "records", Title: "Audiences",
				Fields:     []screen.Field{{ID: "filter", Kind: "text", Label: "Filter this list"}},
				Submit:     "filter",
				Actions:    []screen.Action{back, {ID: "filter", Label: "Filter", Weight: "primary", Does: "filter"}, {ID: "next", Label: "Next", Weight: "secondary", Does: "next"}, {ID: "refresh", Label: "Refresh", Weight: "secondary", Does: "refresh"}},
				Collection: options("Records · 1–8 of 12")}),
			sample: workspaceState{Step: "records", Items: []item{
				{ID: "0", Label: "Members", Says: says("Open")},
				{ID: "1", Label: "Newsletter readers", Says: says("Open")},
				{ID: "2", Label: "Early access", Says: says("Open")},
				{ID: "3", Label: "Create", Note: "Creates an audience.", Marks: []string{"Action"}, Says: says("Open form")},
			}}},
		{name: "workspace/page", shell: around(places(true, "Delivery", "page"), home, app, link{Label: "Delivery"}),
			contents: apps(screen.Step{ID: "actions", Title: "Delivery", Actions: []screen.Action{back}, Collection: options("Options")}),
			sample: workspaceState{Step: "actions", Items: []item{
				{ID: "0", Label: "Check", Note: "Checks whether email can be sent from this account.", Marks: []string{"View"}, Says: says("Details")},
			}}},
		{name: "workspace/record", shell: around(places(true, "Audiences", "true"), home, app, audiences, link{Label: "Members"}),
			contents: apps(screen.Step{ID: "record", Title: "Members", Actions: []screen.Action{back}, Collection: options("Options")}),
			sample: workspaceState{Step: "record", Items: []item{
				{ID: "0", Label: "View audience", Note: "Reads the audience.", Marks: []string{"View"}, Says: says("Details")},
				{ID: "1", Label: "Edit", Note: "Changes the audience's name, description, confirmation and status.", Marks: []string{"Action"}, Says: says("Open form")},
				{ID: "2", Label: "Changes with consequences", Note: "Review each change and its effects before continuing.", Says: says("Open")},
			}}},
	}
}

// screensToMeasure are the screens of every source, in order.
func screensToMeasure() []measuredScreen {
	var out []measuredScreen
	for _, s := range screenSources {
		out = append(out, s.screens()...)
	}
	return out
}

// widths are the widths a drawing is measured at, for contrast and for fit,
// in pixels: the host's width, which the drawing answers to. A look may
// change surfaces below a width, so contrast is measured at each too.
var widths = []int{320, 768, 1280}

// measuredKit is a brand kit the measurement draws: its id, the brand a
// screen shows, and its colours as the product hands them to look.Derive.
type measuredKit struct {
	ID    string
	Brand view.Brand
	Kit   look.Kit
}

// builtinKits are the built-in kits as the product offers them, Evergreen
// first, each with its name and its marks for light and for dark.
func builtinKits() []measuredKit {
	var out []measuredKit
	for _, k := range offeredKits() {
		out = append(out, measuredKit{ID: k.ID, Brand: k.Brand, Kit: k.Kit})
	}
	return out
}

// hardKits are three kits made to be hard to draw, each one Branding
// accepts:
//   - hard-lowest: the lowest contrast Branding accepts, text on the page and
//     onAccent on the accent each just above 4.5;
//   - hard-pale: a very pale accent on a light page, and a very dark accent on
//     a dark page;
//   - hard-deep: a near-black accent on a light page, and a near-white accent
//     on a dark page.
func hardKits() []measuredKit {
	mode := func(background, text, accent, onAccent string) look.Mode {
		return look.Mode{Background: background, Text: text, Accent: accent, OnAccent: onAccent}
	}
	brand := view.Brand{Name: "Example"}
	return []measuredKit{
		{"hard-lowest", brand, look.Kit{
			Light: mode("#F4F1EA", "#6F6E6C", "#2E6BD6", "#EEF3FC"),
			Dark:  mode("#1B1D22", "#838486", "#5B8DEF", "#1A2845"),
		}},
		{"hard-pale", brand, look.Kit{
			Light: mode("#FFFFFF", "#1A1A1A", "#E9F7B0", "#2B3300"),
			Dark:  mode("#101010", "#EEEEEE", "#1C2414", "#E8F0D8"),
		}},
		{"hard-deep", brand, look.Kit{
			Light: mode("#FAFAFA", "#202020", "#0D0D0D", "#FFFFFF"),
			Dark:  mode("#121212", "#F0F0F0", "#F7F7F7", "#111111"),
		}},
	}
}

// measuredKits are the kits the measurement draws: the built-in ones, then
// the hard ones.
func measuredKits() []measuredKit {
	return append(builtinKits(), hardKits()...)
}

// pick returns the items of all that the comma-separated list names, in the
// order of all; every item when the list is empty. A name that is not the id
// of an item is an error naming the ids there are.
func pick[T any](list string, all []T, id func(T) string, what string) ([]T, error) {
	if list == "" {
		return all, nil
	}
	named := map[string]bool{}
	for _, n := range strings.Split(list, ",") {
		if n = strings.TrimSpace(n); n != "" {
			named[n] = true
		}
	}
	var out []T
	var ids []string
	for _, x := range all {
		ids = append(ids, id(x))
		if named[id(x)] {
			out = append(out, x)
			delete(named, id(x))
		}
	}
	for n := range named {
		return nil, fmt.Errorf("no %s %q; the %ss are: %s", what, n, what, strings.Join(ids, ", "))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%q names no %s; the %ss are: %s", list, what, what, strings.Join(ids, ", "))
	}
	return out, nil
}

// plan is what a run of the measurement draws.
type plan struct {
	looks []look.Look
	kits  []measuredKit
	// fitKit is the kit fit is measured with, in light.
	fitKit measuredKit
	// starters is how many starter arrangements of each screen are drawn; 0
	// for all of them.
	starters  int
	densities []string
}

// job is one unit of work for a page: the views of one screen in one look,
// to draw in each mode at each width at every step and notice, and measure.
type job struct {
	ID   int    `json:"id"`
	Kind string `json:"kind"` // "contrast" or "fit"
	Look string `json:"look"`
	Kit  string `json:"kit"`
	// Screen is the screen's name.
	Screen string   `json:"screen"`
	Modes  []string `json:"modes"`
	Widths []int    `json:"widths"`
	// Views are the screen in each arrangement, and for fit in each room.
	Views []view.View `json:"views"`
	// Previews are drawn small in the items of a list, one for each item in
	// turn.
	Previews []view.View `json:"previews"`
	// Sample is the state a gallery or the page draws the screen with at its
	// step, if it has one.
	Sample any `json:"sample,omitempty"`
	// Shell is what the page draws around the screen, if it draws anything.
	Shell *shell `json:"shell,omitempty"`
	// Focus says to measure the focus ring of each control, in the first
	// view at the widest width.
	Focus bool `json:"focus,omitempty"`
}

// found is a finding as the page reports it: where in the run, and what;
// for glare, its cause apart from its numbers.
type found struct {
	Where string `json:"where"`
	What  string `json:"what"`
	// Kind is the rule: contrast, edge, mark, brand, focus, glare, cannot,
	// sideways, clipped, spill, target, small, faint (a mark of a picture
	// under its floor) or picture (text inside a picture).
	Kind  string     `json:"kind"`
	Glare glareCause `json:"glare"`
}

// glareCause is a glare finding's element, and the share of the screen it
// covers, its colour and its luminance in one drawing. At is empty for a
// finding that is not glare.
type glareCause struct {
	At        string  `json:"at"`
	Share     float64 `json:"share"`
	Colour    string  `json:"colour"`
	Luminance float64 `json:"luminance"`
}

// jobResult is what a page reports for a job.
type jobResult struct {
	ID       int `json:"id"`
	Drawings int `json:"drawings"`
	// Texts is how many pieces of text were read, for contrast.
	Texts       int      `json:"texts"`
	Findings    []found  `json:"findings"`
	NotMeasured []string `json:"notMeasured"`
	Error       string   `json:"error"`
}

// jobs assembles the views of the plan, each with view.Assemble as the
// product does, and splits them into jobs: for each look, one for each kit
// and screen measuring contrast in light and dark, and one for each screen
// measuring fit in every room at every width.
func (p plan) jobs(t *testing.T) []job {
	t.Helper()
	screens := screensToMeasure()
	if len(screens) == 0 {
		t.Fatal("no screen to measure")
	}
	assemble := func(c screen.Contents, a screen.Arrangement, l look.Look, density string, k measuredKit) view.View {
		v, err := view.Assemble(c, a, l, density, k.Brand, k.Kit, "plain", "")
		if err != nil {
			t.Fatalf("%s in %s, kit %s, room %s: %v", c.Screen, l.ID, k.ID, density, err)
		}
		return v
	}
	arrangements := func(s measuredScreen) []screen.Arrangement {
		out := s.arrangements
		if out == nil {
			for _, m := range generate.Starters(s.contents.Shape()) {
				out = append(out, m.Arrangement)
			}
		}
		if p.starters > 0 && len(out) > p.starters {
			out = out[:p.starters]
		}
		return out
	}
	// A list's items show previews of the first screen in up to three of its
	// arrangements, in the same look and kit.
	previews := func(l look.Look, k measuredKit) []view.View {
		shown := arrangements(screens[0])
		var out []view.View
		for _, a := range shown[:min(3, len(shown))] {
			out = append(out, assemble(screens[0].contents, a, l, "normal", k))
		}
		return out
	}
	var out []job
	add := func(j job) {
		j.ID = len(out)
		out = append(out, j)
	}
	for _, l := range p.looks {
		for _, k := range p.kits {
			shown := previews(l, k)
			for _, s := range screens {
				j := job{Kind: "contrast", Look: l.ID, Kit: k.ID, Screen: s.name, Modes: []string{"light", "dark"}, Widths: widths,
					Previews: shown, Sample: s.sample, Shell: s.shell, Focus: true}
				for _, a := range arrangements(s) {
					j.Views = append(j.Views, assemble(s.contents, a, l, "normal", k))
				}
				add(j)
			}
		}
		shown := previews(l, p.fitKit)
		for _, s := range screens {
			j := job{Kind: "fit", Look: l.ID, Kit: p.fitKit.ID, Screen: s.name, Modes: []string{"light"}, Widths: widths, Previews: shown, Sample: s.sample, Shell: s.shell}
			for _, a := range arrangements(s) {
				for _, d := range p.densities {
					j.Views = append(j.Views, assemble(s.contents, a, l, d, p.fitKit))
				}
			}
			add(j)
		}
	}
	return out
}

// TestLooks is make test-looks: every screen in every look, kit and mode,
// drawn in headless Chromium and measured for contrast and fit. It runs only
// when TEST_LOOKS is 1. LOOKS and KITS name the looks and kits to measure,
// comma-separated; all by default. Fit is measured with the first built-in
// kit, whichever kits are named.
func TestLooks(t *testing.T) {
	if os.Getenv("TEST_LOOKS") != "1" {
		t.Skip("make test-looks runs this")
	}
	looks, err := pick(os.Getenv("LOOKS"), look.Looks(), func(l look.Look) string { return l.ID }, "look")
	if err != nil {
		t.Fatal(err)
	}
	all := measuredKits()
	chosen, err := pick(os.Getenv("KITS"), all, func(k measuredKit) string { return k.ID }, "kit")
	if err != nil {
		t.Fatal(err)
	}
	measure(t, plan{looks: looks, kits: chosen, fitKit: all[0], densities: view.Densities})
}

// TestLooksQuick is the quick part of the measurement that make test-web
// runs: every look once, with the first built-in kit, in light and dark, in
// the first starter arrangement of each screen, for contrast and for fit in
// the normal room.
func TestLooksQuick(t *testing.T) {
	first := measuredKits()[0]
	measure(t, plan{looks: look.Looks(), kits: []measuredKit{first}, fitKit: first, starters: 1, densities: []string{"normal"}})
}

// idleLimit is how long a run may go with no job handed out and none
// reported before it fails. A loaded machine is slow, not stopped: the run
// has no deadline of its own, only go test's -timeout as the outer bound.
const idleLimit = 5 * time.Minute

// watchdog waits for every job of a run to be reported, and fails the run
// when nothing moves for its idle time: no job handed out to a page and none
// reported. Only every job reported is a pass.
type watchdog struct {
	jobs    []job
	idle    time.Duration
	results chan jobResult
	moved   chan struct{}

	mu     sync.Mutex
	handed map[int]bool
}

func newWatchdog(jobs []job, idle time.Duration) *watchdog {
	return &watchdog{jobs: jobs, idle: idle, results: make(chan jobResult, len(jobs)), moved: make(chan struct{}, 1), handed: map[int]bool{}}
}

// handedOut records that a page took the job.
func (w *watchdog) handedOut(id int) {
	w.mu.Lock()
	w.handed[id] = true
	w.mu.Unlock()
	select {
	case w.moved <- struct{}{}:
	default:
	}
}

// wait returns every job's result, or an error: when nothing moves for the
// idle time, naming the jobs handed out and not reported; when a browser
// exits; when the context ends.
func (w *watchdog) wait(ctx context.Context, exited <-chan string) (map[int]jobResult, error) {
	byID := map[int]jobResult{}
	timer := time.NewTimer(w.idle)
	defer timer.Stop()
	moved := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(w.idle)
	}
	for len(byID) < len(w.jobs) {
		select {
		case r := <-w.results:
			byID[r.ID] = r
			moved()
		case <-w.moved:
			moved()
		case why := <-exited:
			return byID, fmt.Errorf("a browser exited with %d of %d jobs reported: %s", len(byID), len(w.jobs), why)
		case <-ctx.Done():
			return byID, fmt.Errorf("%d of %d jobs reported when the run ended: %v; %s", len(byID), len(w.jobs), ctx.Err(), w.waiting(byID))
		case <-timer.C:
			return byID, fmt.Errorf("%d of %d jobs reported, and no job handed out or reported for %v; %s", len(byID), len(w.jobs), w.idle, w.waiting(byID))
		}
	}
	return byID, nil
}

// waiting names the jobs handed out and not reported.
func (w *watchdog) waiting(byID map[int]jobResult) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var names []string
	for _, j := range w.jobs {
		if _, ok := byID[j.ID]; w.handed[j.ID] && !ok {
			names = append(names, fmt.Sprintf("%s / %s / %s (%s)", j.Look, j.Kit, j.Screen, j.Kind))
		}
	}
	if len(names) == 0 {
		return "none was handed out and not reported"
	}
	return "handed out and not reported: " + strings.Join(names, ", ")
}

// maxShown is the most problems printed for a look; a count says how many
// more there are.
const maxShown = 40

// measure runs the plan's jobs in headless Chromium, several pages at once,
// and reports each look as a subtest: its findings, sorted, each on its own
// line, and anything it could not measure.
func measure(t *testing.T, p plan) {
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := time.Now()

	jobs := p.jobs(t)
	bundle, err := build.Bundle("test/looks.ts", false)
	if err != nil {
		t.Fatal(err)
	}
	browser := chromium(t)

	var mu sync.Mutex
	next := 0
	dog := newWatchdog(jobs, idleLimit)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", build.Policy())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /test.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(bundle.JS)
	})
	mux.HandleFunc("GET /test.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(bundle.CSS)
	})
	mux.HandleFunc("GET /skin/{file}", skins(t))
	// The pieces' bundle, which a screen with a piece loads, as an instance serves it.
	laterBundles(t, mux)
	mux.HandleFunc("GET /next", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		if next >= len(jobs) {
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		j := jobs[next]
		next++
		mu.Unlock()
		dog.handedOut(j.ID)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(j)
	})
	mux.HandleFunc("POST /done", func(w http.ResponseWriter, r *http.Request) {
		var got jobResult
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		dog.results <- got
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Pages at once: half the processors, at least two, at most one a job.
	pages := min(len(jobs), max(2, runtime.NumCPU()/2))
	exited := make(chan string, pages)
	dir := t.TempDir()
	for i := range pages {
		var diagnostic bytes.Buffer
		// A tall window keeps most of a drawing in view, so the hit test that
		// finds what is behind a text seldom has to scroll.
		cmd := exec.CommandContext(ctx, browser, "--headless", "--no-first-run", "--disable-background-networking", "--window-size=1400,4000",
			"--disable-component-update", "--user-data-dir="+filepath.Join(dir, fmt.Sprintf("profile-%d", i)), server.URL)
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 3 * time.Second
		cmd.Stderr = &diagnostic
		if err := cmd.Start(); err != nil {
			t.Fatalf("start browser: %v", err)
		}
		done := make(chan struct{})
		go func() {
			err := cmd.Wait()
			exited <- fmt.Sprintf("%v\n%s", err, &diagnostic)
			close(done)
		}()
		t.Cleanup(func() { cancel(); <-done })
	}

	byID, err := dog.wait(ctx, exited)
	if err != nil {
		t.Fatal(err)
	}
	cancel()

	reports := map[string]*lookReport{}
	total := 0
	for _, j := range jobs {
		r := byID[j.ID]
		rep := reports[j.Look]
		if rep == nil {
			rep = &lookReport{findings: map[found]bool{}, notMeasured: map[string]bool{}}
			reports[j.Look] = rep
		}
		rep.drawings += r.Drawings
		total += r.Drawings
		for _, f := range r.Findings {
			rep.findings[f] = true
		}
		for _, n := range r.NotMeasured {
			rep.notMeasured[n] = true
		}
		if r.Error != "" {
			rep.errors = append(rep.errors, fmt.Sprintf("%s / %s / %s (%s): the page failed: %s", j.Look, j.Kit, j.Screen, j.Kind, r.Error))
		}
	}
	t.Logf("%d drawings measured in %d looks and %d kits in %v, %d pages at once",
		total, len(p.looks), len(p.kits), time.Since(started).Round(time.Second), pages)
	for _, e := range emptiness(jobs, byID) {
		t.Error(e)
	}
	for _, l := range p.looks {
		rep := reports[l.ID]
		t.Run(l.ID, func(t *testing.T) {
			t.Logf("%d drawings measured", rep.drawings)
			for _, n := range slices.Sorted(maps.Keys(rep.notMeasured)) {
				t.Logf("not measured: %s", n)
			}
			for _, e := range lookVerdict(l.ID, rep) {
				t.Error(e)
			}
			t.Log(notesTally(slices.Sorted(maps.Keys(rep.notMeasured))))
		})
	}
}

// lookReport is what a measurement found in one look.
type lookReport struct {
	drawings    int
	findings    map[found]bool
	notMeasured map[string]bool
	errors      []string
}

// lookVerdict is what fails a look: its pages' errors, its findings (as
// text) and its notes "not measured" that nobody has judged. A look passes
// when it is empty. It is the only place that decides, so the test reads it.
func lookVerdict(look string, rep *lookReport) []string {
	out := slices.Clone(rep.errors)
	if len(rep.findings) > 0 {
		out = append(out, findingsText(slices.Collect(maps.Keys(rep.findings)), rep.drawings))
	}
	return append(out, unjudgedNotes(look, slices.Sorted(maps.Keys(rep.notMeasured)))...)
}

// emptiness is what makes a run measure nothing it should: no drawing at
// all, a look with no drawing, or a contrast job that read no text. A run
// that says it passed must have looked.
func emptiness(jobs []job, results map[int]jobResult) []string {
	var out []string
	total := 0
	byLook := map[string]int{}
	var looks []string
	for _, j := range jobs {
		if _, ok := byLook[j.Look]; !ok {
			looks = append(looks, j.Look)
			byLook[j.Look] = 0
		}
		r := results[j.ID]
		total += r.Drawings
		byLook[j.Look] += r.Drawings
		if r.Drawings == 0 && r.Error == "" {
			out = append(out, fmt.Sprintf("%s / %s / %s (%s): drew nothing", j.Look, j.Kit, j.Screen, j.Kind))
		}
		if j.Kind == "contrast" && r.Drawings > 0 && r.Texts == 0 && r.Error == "" {
			out = append(out, fmt.Sprintf("%s / %s / %s: no text was read in %d drawings", j.Look, j.Kit, j.Screen, r.Drawings))
		}
	}
	if total == 0 {
		return append([]string{"no drawing was measured"}, out...)
	}
	for _, l := range looks {
		if byLook[l] == 0 {
			out = append(out, l+": no drawing was measured")
		}
	}
	return out
}

// shownPlaces is how many places a problem is printed at.
const shownPlaces = 3

// noteKinds name the kinds of note "not measured", each by how the effect
// it is about begins: the words of the note after its screen and before
// " at " and the place. The place is never read: its class names may hold
// any word.
var noteKinds = []struct{ effect, kind string }{
	{"backdrop-filter ", "a backdrop filter"},
	{"filter ", "a filter"},
	{"mix-blend-mode ", "a blend mode"},
	{"a blurred inset box-shadow", "a blurred inset shadow"},
}

// judgedNotes are the notes "not measured" a look may end with and still
// pass, by look and kind (as noteKind names it), each with why it is safe. Any
// other note fails its look until someone has judged the place and added it
// here. An entry's reason covers every place of that kind in that look.
var judgedNotes = map[string]map[string]string{
	"soft": {
		"a blurred inset shadow": "the shade is 16 to 35 percent, blurred 4 to 10 px, at edges the text keeps its padding from, and the text there is still read without it",
	},
	"glass": {
		"a backdrop filter": "saturate() acts on a near-neutral page, and the text there is still read without the effect",
	},
}

// noteKind is the kind of a note "not measured", "<screen>: <effect> at
// <place>", by its effect alone: a background on a pseudo-element whose box
// is not placed (a note of its own form, its place inside it), something in
// front of a picture, else the first of noteKinds the effect begins with,
// else "other".
func noteKind(note string) string {
	_, words, ok := strings.Cut(note, ": ")
	if !ok {
		words = note
	}
	if strings.HasPrefix(words, "a background on ") && strings.HasSuffix(words, ", whose box is not placed") {
		return "an unplaced pseudo-element"
	}
	effect, _, _ := strings.Cut(words, " at ")
	if strings.HasSuffix(effect, " in front of a picture") {
		return "a picture"
	}
	for _, k := range noteKinds {
		if strings.HasPrefix(effect, k.effect) {
			return k.kind
		}
	}
	return "other"
}

// unjudgedNotes are the messages for the notes of a look that are not in
// judgedNotes: one for each kind, with a place it was seen at.
func unjudgedNotes(look string, notes []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range notes {
		kind := noteKind(n)
		if _, ok := judgedNotes[look][kind]; ok || seen[kind] {
			continue
		}
		seen[kind] = true
		out = append(out, fmt.Sprintf("%s: a place is not measured (%s, for example %q) and has not been judged: judge it, and add its kind to the list judgedNotes with the reason, before it can pass", look, kind, n))
	}
	return out
}

// notesTally is the line that ends a look's output: its notes "not
// measured", counted by kind.
func notesTally(notes []string) string {
	if len(notes) == 0 {
		return "not measured: nothing"
	}
	count := map[string]int{}
	for _, n := range notes {
		count[noteKind(n)]++
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(count)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, count[k]))
	}
	return "not measured, by kind: " + strings.Join(parts, ", ")
}

// findingsText is a look's findings, for a person. The same cause is
// usually found in many drawings (every arrangement, every step), so each
// cause is printed once, as "where: what" at the first place it is found,
// then up to two more places, then how many more drawings have it. A cause is
// the finding's words, except for glare, whose words carry numbers that
// change with the width: a glare cause is the look, kit, mode, screen and
// element, printed with the largest share and the worst colour seen. The
// lines are sorted, at most maxShown causes, then a count of the causes left
// out.
func findingsText(all []found, drawings int) string {
	slices.SortFunc(all, func(a, b found) int {
		return cmp.Or(strings.Compare(a.Where, b.Where), strings.Compare(a.What, b.What))
	})
	type cause struct {
		kind   string
		places []string
		what   string
		worst  glareCause
		share  float64
	}
	byKey := map[string]*cause{}
	var keys []string
	for _, f := range all {
		key := f.What
		if f.Glare.At != "" {
			look, _, _ := strings.Cut(f.Where, " / ")
			key = "glare\n" + look + "\n" + f.Glare.At
		}
		c := byKey[key]
		if c == nil {
			c = &cause{what: f.What, kind: cmp.Or(f.Kind, "other")}
			byKey[key] = c
			keys = append(keys, key)
		}
		c.places = append(c.places, f.Where)
		if f.Glare.At != "" {
			c.share = max(c.share, f.Glare.Share)
			if f.Glare.Luminance > c.worst.Luminance {
				c.worst = f.Glare
			}
			c.what = fmt.Sprintf("glare: up to %.0f%% of the screen, at worst %s (luminance %.3f) in dark; needs 0.20 or less at %s",
				c.share*100, c.worst.Colour, c.worst.Luminance, f.Glare.At)
		}
	}
	var b strings.Builder
	kinds := map[string]int{}
	for _, c := range byKey {
		kinds[c.kind]++
	}
	var tally []string
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		tally = append(tally, fmt.Sprintf("%s %d", k, kinds[k]))
	}
	fmt.Fprintf(&b, "%d findings in %d drawings, %d causes: %s. Each cause once, where it is first found, up to two more places, and how many more drawings have it:\n",
		len(all), drawings, len(keys), strings.Join(tally, ", "))
	for _, key := range keys[:min(maxShown, len(keys))] {
		c := byKey[key]
		fmt.Fprintf(&b, "  %s: %s\n", c.places[0], c.what)
		for _, where := range c.places[1:min(shownPlaces, len(c.places))] {
			fmt.Fprintf(&b, "      also at %s\n", where)
		}
		if n := len(c.places) - shownPlaces; n > 0 {
			fmt.Fprintf(&b, "      and in %d more\n", n)
		}
	}
	if len(keys) > maxShown {
		fmt.Fprintf(&b, "  … and %d more causes\n", len(keys)-maxShown)
	}
	return b.String()
}
