package browser_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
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

	"github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
	"github.com/MemQL/OS/interface/web/app/build"
)

// screenSources are where the screens to measure come from, in order. Every
// screen of every source is drawn in each of its starter arrangements. To
// measure more screens, add a source: a name and a function that returns
// their contents.
var screenSources = []struct {
	name    string
	screens func() []screen.Contents
}{
	{"catalogue", func() []screen.Contents {
		var out []screen.Contents
		for _, e := range catalogue.All() {
			out = append(out, e.Contents)
		}
		return out
	}},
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

// lookMode is a kit's mode as look.Derive takes it, suggestions included, as
// the product passes it on.
func lookMode(m kits.Mode) look.Mode {
	return look.Mode{Background: m.Background, Text: m.Text, Accent: m.Accent, OnAccent: m.OnAccent, AccentText: m.AccentText, Series: m.Series}
}

// builtinKits are the built-in kits of branding/kits, Evergreen first, each
// with its name and its light mark.
func builtinKits() []measuredKit {
	var out []measuredKit
	for _, k := range kits.Builtin() {
		out = append(out, measuredKit{
			ID:    k.ID,
			Brand: view.Brand{Name: k.Name, Mark: "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(k.MarkLight)},
			Kit:   look.Kit{Light: lookMode(k.Light), Dark: lookMode(k.Dark)},
		})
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
	if strings.TrimSpace(list) == "" {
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
}

// found is a finding as the page reports it: where in the run, and what.
type found struct {
	Where string `json:"where"`
	What  string `json:"what"`
}

// jobResult is what a page reports for a job.
type jobResult struct {
	ID          int      `json:"id"`
	Drawings    int      `json:"drawings"`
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
	var screens []screen.Contents
	for _, s := range screenSources {
		screens = append(screens, s.screens()...)
	}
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
	arrangements := func(c screen.Contents) []screen.Arrangement {
		var out []screen.Arrangement
		for _, m := range generate.Starters(c.Shape()) {
			out = append(out, m.Arrangement)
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
			out = append(out, assemble(screens[0], a, l, "normal", k))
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
			for _, c := range screens {
				j := job{Kind: "contrast", Look: l.ID, Kit: k.ID, Screen: c.Screen, Modes: []string{"light", "dark"}, Widths: widths, Previews: shown}
				for _, a := range arrangements(c) {
					j.Views = append(j.Views, assemble(c, a, l, "normal", k))
				}
				add(j)
			}
		}
		shown := previews(l, p.fitKit)
		for _, c := range screens {
			j := job{Kind: "fit", Look: l.ID, Kit: p.fitKit.ID, Screen: c.Screen, Modes: []string{"light"}, Widths: widths, Previews: shown}
			for _, a := range arrangements(c) {
				for _, d := range p.densities {
					j.Views = append(j.Views, assemble(c, a, l, d, p.fitKit))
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
	measure(t, plan{looks: looks, kits: chosen, fitKit: all[0], densities: view.Densities}, 15*time.Minute)
}

// TestLooksQuick is the quick part of the measurement that make test-web
// runs: every look once, with the first built-in kit, in light and dark, in
// the first starter arrangement of each screen, for contrast and for fit in
// the normal room.
func TestLooksQuick(t *testing.T) {
	first := measuredKits()[0]
	measure(t, plan{looks: look.Looks(), kits: []measuredKit{first}, fitKit: first, starters: 1, densities: []string{"normal"}}, 3*time.Minute)
}

// maxShown is the most problems printed for a look; a count says how many
// more there are.
const maxShown = 40

// measure runs the plan's jobs in headless Chromium, several pages at once,
// and reports each look as a subtest: its findings, sorted, each on its own
// line, and anything it could not measure.
func measure(t *testing.T, p plan, limit time.Duration) {
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, limit)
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
	results := make(chan jobResult, len(jobs))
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
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(j)
	})
	mux.HandleFunc("POST /done", func(w http.ResponseWriter, r *http.Request) {
		var got jobResult
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		results <- got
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
		cmd := exec.CommandContext(ctx, browser, "--headless", "--no-first-run", "--disable-background-networking",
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

	byID := map[int]jobResult{}
	for len(byID) < len(jobs) {
		select {
		case r := <-results:
			byID[r.ID] = r
		case why := <-exited:
			t.Fatalf("a browser exited with %d of %d jobs reported: %s", len(byID), len(jobs), why)
		case <-ctx.Done():
			t.Fatalf("%d of %d jobs reported in %v: %v", len(byID), len(jobs), limit, ctx.Err())
		}
	}
	cancel()

	type report struct {
		drawings    int
		findings    map[found]bool
		notMeasured map[string]bool
		errors      []string
	}
	reports := map[string]*report{}
	total := 0
	for _, j := range jobs {
		r := byID[j.ID]
		rep := reports[j.Look]
		if rep == nil {
			rep = &report{findings: map[found]bool{}, notMeasured: map[string]bool{}}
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
	for _, l := range p.looks {
		rep := reports[l.ID]
		t.Run(l.ID, func(t *testing.T) {
			t.Logf("%d drawings measured", rep.drawings)
			for _, n := range slices.Sorted(maps.Keys(rep.notMeasured)) {
				t.Logf("not measured: %s", n)
			}
			for _, e := range rep.errors {
				t.Error(e)
			}
			if len(rep.findings) > 0 {
				t.Error(findingsText(slices.Collect(maps.Keys(rep.findings))))
			}
		})
	}
}

// findingsText is a look's findings, for a person. The same problem is
// usually found in many drawings (every arrangement, every step), so each
// problem is printed once, as "where: what" at the first place it is found,
// with how many more drawings have it. The lines are sorted, at most
// maxShown, then a count of the problems left out.
func findingsText(all []found) string {
	slices.SortFunc(all, func(a, b found) int {
		return cmp.Or(strings.Compare(a.Where, b.Where), strings.Compare(a.What, b.What))
	})
	first := map[string]found{}
	more := map[string]int{}
	var problems []found
	for _, f := range all {
		if _, ok := first[f.What]; ok {
			more[f.What]++
			continue
		}
		first[f.What] = f
		problems = append(problems, f)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d findings, %d problems. Each problem once, where it is first found, and how many more drawings have it:\n", len(all), len(problems))
	for _, f := range problems[:min(maxShown, len(problems))] {
		fmt.Fprintf(&b, "  %s: %s", f.Where, f.What)
		if n := more[f.What]; n > 0 {
			fmt.Fprintf(&b, " (and %d more)", n)
		}
		b.WriteString("\n")
	}
	if len(problems) > maxShown {
		fmt.Fprintf(&b, "  … and %d more problems\n", len(problems)-maxShown)
	}
	return b.String()
}
