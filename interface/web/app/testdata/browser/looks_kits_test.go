package browser_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
)

func TestTheHardKitsPassTheKitCheck(t *testing.T) {
	hard := hardKits()
	if len(hard) != 3 {
		t.Fatalf("%d hard kits, want 3", len(hard))
	}
	for _, k := range hard {
		if err := k.Kit.Check(); err != nil {
			t.Errorf("%s: %v", k.ID, err)
		}
	}
	byID := map[string]look.Kit{}
	for _, k := range hard {
		byID[k.ID] = k.Kit
	}
	lowest, pale, deep := byID["hard-lowest"], byID["hard-pale"], byID["hard-deep"]
	for mode, m := range map[string]look.Mode{"light": lowest.Light, "dark": lowest.Dark} {
		if c := look.Contrast(m.Text, m.Background); c < 4.5 || c >= 4.6 {
			t.Errorf("hard-lowest %s: text on the background is %.3f, want just above 4.5", mode, c)
		}
		if c := look.Contrast(m.OnAccent, m.Accent); c < 4.5 || c >= 4.6 {
			t.Errorf("hard-lowest %s: onAccent on the accent is %.3f, want just above 4.5", mode, c)
		}
	}
	if c := look.Contrast(pale.Light.Accent, pale.Light.Background); c > 1.3 {
		t.Errorf("hard-pale light: the accent on the page is %.2f, want a very pale accent (at most 1.3)", c)
	}
	if c := look.Contrast(pale.Dark.Accent, pale.Dark.Background); c > 1.3 {
		t.Errorf("hard-pale dark: the accent on the page is %.2f, want a very dark accent (at most 1.3)", c)
	}
	if c := look.Contrast(deep.Light.Accent, deep.Light.Background); c < 15 {
		t.Errorf("hard-deep light: the accent on the page is %.2f, want a near-black accent (at least 15)", c)
	}
	if c := look.Contrast(deep.Dark.Accent, deep.Dark.Background); c < 15 {
		t.Errorf("hard-deep dark: the accent on the page is %.2f, want a near-white accent (at least 15)", c)
	}
}

func TestTheMeasuredKitsAreTheBuiltInOnesThenTheHardOnes(t *testing.T) {
	var got []string
	for _, k := range measuredKits() {
		got = append(got, k.ID)
	}
	var want []string
	for _, k := range kits.Builtin() {
		want = append(want, k.ID)
	}
	want = append(want, "hard-lowest", "hard-pale", "hard-deep")
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("kits %v, want %v", got, want)
	}
	first := measuredKits()[0]
	builtin := kits.Builtin()[0]
	if first.Kit.Light.AccentText != builtin.Light.AccentText || first.Kit.Dark.AccentText != builtin.Dark.AccentText {
		t.Errorf("%s: the kit's suggested accent ink is not passed through: %+v", first.ID, first.Kit)
	}
	if !strings.HasPrefix(first.Brand.Mark, "data:image/svg+xml;base64,") || !strings.HasPrefix(first.Brand.MarkDark, "data:image/svg+xml;base64,") ||
		first.Brand.Mark == first.Brand.MarkDark || first.Brand.Name != builtin.Name {
		t.Errorf("%s: brand %q with marks of %d and %d bytes, want the kit's name and its mark for light and for dark",
			first.ID, first.Brand.Name, len(first.Brand.Mark), len(first.Brand.MarkDark))
	}
}

func TestTheFindingsTextShowsEachProblemOnceWithUpToThreePlacesSortedAndCapped(t *testing.T) {
	all := []found{
		{Where: "tidy / evergreen / light / os/home / bbbb / step home", What: `"Sign out" 1.22, needs 4.5`, Kind: "contrast"},
		{Where: "tidy / evergreen / dark / os/home / aaaa / step home", What: `"Sign out" 1.22, needs 4.5`, Kind: "contrast"},
		{Where: "tidy / evergreen / light / os/home / aaaa / step home", What: `"Sign out" 1.22, needs 4.5`, Kind: "contrast"},
		{Where: "tidy / evergreen / light / os/home / cccc / step home", What: `"Sign out" 1.22, needs 4.5`, Kind: "contrast"},
		{Where: "tidy / evergreen / light / identity/sign-in / cccc / step start", What: `field "Email" no edge`, Kind: "edge"},
	}
	want := "5 findings in 40 drawings, 2 causes: contrast 1, edge 1. Each cause once, where it is first found, up to two more places, and how many more drawings have it:\n" +
		"  tidy / evergreen / dark / os/home / aaaa / step home: \"Sign out\" 1.22, needs 4.5\n" +
		"      also at tidy / evergreen / light / os/home / aaaa / step home\n" +
		"      also at tidy / evergreen / light / os/home / bbbb / step home\n" +
		"      and in 1 more\n" +
		"  tidy / evergreen / light / identity/sign-in / cccc / step start: field \"Email\" no edge\n"
	for range 3 {
		if got := findingsText(slices.Clone(all), 40); got != want {
			t.Fatalf("findingsText:\n%s\nwant:\n%s", got, want)
		}
		slices.Reverse(all)
	}
	var many []found
	for i := range maxShown + 5 {
		many = append(many, found{Where: fmt.Sprintf("where %02d", i), What: fmt.Sprintf("problem %02d", i), Kind: "contrast"})
	}
	got := strings.Split(strings.TrimSuffix(findingsText(many, 100), "\n"), "\n")
	if len(got) != 1+maxShown+1 || got[len(got)-1] != "  … and 5 more causes" {
		t.Fatalf("%d lines, the last %q; want a header, %d causes and \"  … and 5 more causes\"", len(got), got[len(got)-1], maxShown)
	}
}

func TestAGlareCauseIsOneFindingWithItsLargestShareAndWorstLuminance(t *testing.T) {
	const aside = `div.mi-frame div[data-region="aside"]`
	glare := func(where string, share float64, colour string, luminance float64) found {
		return found{
			Where: where,
			What:  fmt.Sprintf("glare: %.0f%% of the screen is %s (luminance %.3f) in dark; needs 0.20 or less at %s", share*100, colour, luminance, aside),
			Kind:  "glare",
			Glare: glareCause{At: aside, Share: share, Colour: colour, Luminance: luminance},
		}
	}
	all := []found{
		glare("quiet / onyx / dark / os/home / aaaa / step home, filled / 320 pixels", 0.45, "#F0F1F2", 0.878),
		glare("quiet / onyx / dark / os/home / aaaa / step home, filled / 768 pixels", 0.30, "#F0F1F2", 0.878),
		glare("quiet / onyx / dark / os/home / bbbb / step home, filled / 1280 pixels", 0.21, "#FFFFFF", 1),
		// Another kit and another screen: the same cause in the skin.
		glare("quiet / amethyst / dark / os/screens / dddd / step browse, filled / 320 pixels", 0.50, "#D1B3FF", 0.530),
		// Another element is another cause.
		{Where: "quiet / onyx / dark / os/home / aaaa / step home, filled / 320 pixels", What: "glare: 30% … at div.mi-panel", Kind: "glare",
			Glare: glareCause{At: "div.mi-panel", Share: 0.3, Colour: "#EEEEEE", Luminance: 0.855}},
	}
	want := "5 findings in 90 drawings, 2 causes: glare 2. Each cause once, where it is first found, up to two more places, and how many more drawings have it:\n" +
		"  quiet / amethyst / dark / os/screens / dddd / step browse, filled / 320 pixels: glare: up to 50% of the screen, at worst #FFFFFF (luminance 1.000) in dark; needs 0.20 or less at " + aside + "\n" +
		"      also at quiet / onyx / dark / os/home / aaaa / step home, filled / 320 pixels\n" +
		"      also at quiet / onyx / dark / os/home / aaaa / step home, filled / 768 pixels\n" +
		"      and in 1 more\n" +
		"  quiet / onyx / dark / os/home / aaaa / step home, filled / 320 pixels: glare: up to 30% of the screen, at worst #EEEEEE (luminance 0.855) in dark; needs 0.20 or less at div.mi-panel\n"
	if got := findingsText(all, 90); got != want {
		t.Fatalf("findingsText:\n%s\nwant:\n%s", got, want)
	}
}

func TestARunThatMeasuresNothingFails(t *testing.T) {
	jobs := []job{
		{ID: 0, Kind: "contrast", Look: "quiet", Kit: "evergreen", Screen: "identity/sign-in"},
		{ID: 1, Kind: "fit", Look: "quiet", Kit: "evergreen", Screen: "identity/sign-in"},
		{ID: 2, Kind: "contrast", Look: "tidy", Kit: "evergreen", Screen: "identity/sign-in"},
	}
	ok := map[int]jobResult{0: {ID: 0, Drawings: 4, Texts: 9}, 1: {ID: 1, Drawings: 3}, 2: {ID: 2, Drawings: 4, Texts: 9}}
	if got := emptiness(jobs, ok); len(got) != 0 {
		t.Errorf("a full run: %v", got)
	}
	for name, tc := range map[string]struct {
		jobs    []job
		results map[int]jobResult
		want    string
	}{
		"no job":                 {nil, map[int]jobResult{}, "no drawing was measured"},
		"no drawing":             {jobs, map[int]jobResult{0: {ID: 0}, 1: {ID: 1}, 2: {ID: 2}}, "no drawing was measured"},
		"a look with none":       {jobs, map[int]jobResult{0: ok[0], 1: ok[1], 2: {ID: 2}}, "tidy: no drawing was measured"},
		"no text read":           {jobs, map[int]jobResult{0: {ID: 0, Drawings: 4}, 1: ok[1], 2: ok[2]}, "quiet / evergreen / identity/sign-in: no text was read"},
		"a fit job drew nothing": {jobs, map[int]jobResult{0: ok[0], 1: {ID: 1}, 2: ok[2]}, "quiet / evergreen / identity/sign-in (fit): drew nothing"},
	} {
		got := strings.Join(emptiness(tc.jobs, tc.results), "; ")
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want it to say %q", name, got, tc.want)
		}
	}
}

func TestTheExampleScreensAreMeasuredInEachOfTheirWays(t *testing.T) {
	var names []string
	ways := 0
	for _, s := range screensToMeasure() {
		names = append(names, s.contents.Screen)
		if strings.HasPrefix(s.contents.Screen, "example/") {
			if s.sample == nil || len(s.arrangements) < 2 {
				t.Errorf("%s: sample %v, %d ways; want its sample and every way", s.contents.Screen, s.sample != nil, len(s.arrangements))
			}
			ways += len(s.arrangements)
		}
	}
	for _, want := range []string{"identity/sign-in", "os/screens", "example/form", "example/list"} {
		if !slices.Contains(names, want) {
			t.Errorf("screens %v lack %s", names, want)
		}
	}
	if ways == 0 {
		t.Error("no example's way is measured")
	}
}

// The workspace's screens are measured inside the shell the page draws:
// Home, an app's, a kind's, a page's and a record's, each at one of its
// steps, with one current place, breadcrumbs that are links down to the
// screen's own, which ends them and is the screen's title, and the person's
// menu.
func TestTheWorkspaceScreensAreMeasuredInsideTheShell(t *testing.T) {
	var got []string
	for _, s := range screensToMeasure() {
		if s.shell == nil {
			continue
		}
		got = append(got, s.name)
		state, ok := s.sample.(workspaceState)
		at := slices.IndexFunc(s.contents.Steps, func(st screen.Step) bool { return ok && st.ID == state.Step })
		if at < 0 {
			t.Errorf("%s: its state %v is at none of its steps", s.name, s.sample)
			continue
		}
		var current []string
		var walk func([]link)
		walk = func(links []link) {
			for _, l := range links {
				if l.Current != "" {
					current = append(current, l.Label)
				}
				walk(l.Links)
			}
		}
		walk(s.shell.Places)
		if len(current) != 1 {
			t.Errorf("%s: current places %v, want one", s.name, current)
		}
		crumbs := s.shell.Crumbs
		last := len(crumbs) - 1
		if last < 0 || crumbs[last].Href != "" || slices.ContainsFunc(crumbs[:last], func(l link) bool { return l.Href == "" }) {
			t.Errorf("%s: crumbs %v, want links down to the screen's own, which is none", s.name, crumbs)
		} else if s.contents.Screen != "os/home" && crumbs[last].Label != s.contents.Steps[at].Title {
			t.Errorf("%s: the last crumb %q is not the title %q", s.name, crumbs[last].Label, s.contents.Steps[at].Title)
		}
		var menu []string
		for _, l := range s.shell.Menu {
			menu = append(menu, l.Label)
		}
		if s.shell.Account == "" || !slices.Equal(menu, []string{"Appearance", "Screens", "Sign out"}) {
			t.Errorf("%s: account %q, menu %v", s.name, s.shell.Account, menu)
		}
	}
	if want := []string{"workspace/home", "workspace/app", "workspace/kind", "workspace/page", "workspace/record"}; !slices.Equal(got, want) {
		t.Errorf("workspace screens measured %v, want %v", got, want)
	}
}

func TestPickTakesTheNamedOnesAndRefusesAnUnknownName(t *testing.T) {
	all := []string{"quiet", "tidy", "paper"}
	id := func(s string) string { return s }
	for _, tc := range []struct{ list, want string }{
		{"", "quiet,tidy,paper"},
		{"tidy", "tidy"},
		{"paper, quiet", "quiet,paper"},
	} {
		got, err := pick(tc.list, all, id, "look")
		if err != nil || strings.Join(got, ",") != tc.want {
			t.Errorf("pick(%q) = %v, %v; want %s", tc.list, got, err, tc.want)
		}
	}
	if _, err := pick(",", all, id, "look"); err == nil || !strings.Contains(err.Error(), "names no look") {
		t.Errorf("pick of a list naming none: %v; want an error", err)
	}
	_, err := pick("tidy,nope", all, id, "look")
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "quiet, tidy, paper") {
		t.Errorf("pick of an unknown look: %v; want an error naming it and the known looks", err)
	}
}

func TestTheWatchdogFailsARunThatStopsMovingAndNeverAHungOne(t *testing.T) {
	jobs := []job{
		{ID: 0, Kind: "contrast", Look: "quiet", Kit: "evergreen", Screen: "os/home"},
		{ID: 1, Kind: "fit", Look: "quiet", Kit: "evergreen", Screen: "os/home"},
		{ID: 2, Kind: "contrast", Look: "tidy", Kit: "evergreen", Screen: "os/screens"},
	}
	const idle = 200 * time.Millisecond

	// A slow run that keeps moving passes, though it takes longer than idle in all.
	w := newWatchdog(jobs, idle)
	go func() {
		for _, j := range jobs {
			time.Sleep(idle / 2)
			w.handedOut(j.ID)
			time.Sleep(idle / 2)
			w.results <- jobResult{ID: j.ID, Drawings: 1, Texts: 1}
		}
	}()
	got, err := w.wait(t.Context(), make(chan string))
	if err != nil || len(got) != len(jobs) {
		t.Fatalf("a run that kept moving: %d results, %v", len(got), err)
	}

	// A run that stops moving fails, naming the jobs handed out and not reported.
	w = newWatchdog(jobs, idle)
	w.handedOut(0)
	w.handedOut(2)
	w.results <- jobResult{ID: 0, Drawings: 1, Texts: 1}
	started := time.Now()
	_, err = w.wait(t.Context(), make(chan string))
	if err == nil {
		t.Fatal("a run that stopped moving passed")
	}
	if took := time.Since(started); took < idle || took > 20*idle {
		t.Errorf("failed after %v, want about %v", took, idle)
	}
	for _, want := range []string{"1 of 3 jobs reported", "no job handed out or reported for 200ms", "tidy / evergreen / os/screens (contrast)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "quiet / evergreen / os/home (contrast)") {
		t.Errorf("%q names a job that reported", err)
	}

	// A browser that exits fails at once; so does the end of the test's time.
	w = newWatchdog(jobs, time.Hour)
	exited := make(chan string, 1)
	exited <- "signal: killed"
	if _, err := w.wait(t.Context(), exited); err == nil || !strings.Contains(err.Error(), "signal: killed") {
		t.Errorf("a browser that exited: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := newWatchdog(jobs, time.Hour).wait(ctx, make(chan string)); err == nil {
		t.Error("a run whose time ran out passed")
	}
}

func TestTheLooksRunHasTimeForSixteenLooksAndTenKits(t *testing.T) {
	data, err := os.ReadFile("../../../../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^test-looks:\n\t.*-timeout (\d+)m `).FindSubmatch(data)
	if m == nil {
		t.Fatal("the Makefile's test-looks passes no -timeout in minutes")
	}
	// The line's nine looks and ten kits took 3 min 25 s when quiet, and a
	// loaded machine was five times slower: sixteen looks need at least
	// 16/9 * 3.5 * 5, about 31 minutes, and room on top.
	if minutes, _ := strconv.Atoi(string(m[1])); minutes < 60 {
		t.Errorf("test-looks has %d minutes, want at least 60", minutes)
	}
}

func TestEveryScreenIsFocusedInItsFirstStarter(t *testing.T) {
	first := measuredKits()[0]
	p := plan{looks: look.Looks()[:1], kits: []measuredKit{first}, fitKit: first, starters: 1, densities: []string{"normal"}}
	contrast := 0
	for _, j := range p.jobs(t) {
		switch j.Kind {
		case "contrast":
			contrast++
			if !j.Focus {
				t.Errorf("%s: its focus is not measured", j.Screen)
			}
		case "fit":
			if j.Focus {
				t.Errorf("%s: focus measured in a fit job", j.Screen)
			}
		}
	}
	if contrast < 2 {
		t.Fatalf("%d contrast jobs, want one for each screen", contrast)
	}
}

func TestTheNotesNotMeasuredAreTalliedByKind(t *testing.T) {
	notes := []string{
		"os/home: filter blur(2px) at div.a",
		"os/home: filter brightness(2) at div.b",
		"os/home: mix-blend-mode multiply at div.c",
		"os/screens: text in front of a picture at div.d",
		"os/screens: a control in front of a picture at div.e",
		"os/screens: a blurred inset box-shadow at div.f",
		"os/screens: a background on ::before of div.g, whose box is not placed",
		"os/screens: backdrop-filter saturate(2) at div.h",
		// A place's class names say nothing of the note's kind.
		"os/screens: a blurred inset box-shadow at div.mi-x-picture",
		"os/screens: a background on ::after of div.mi-picture.mi-filter, whose box is not placed",
	}
	want := "not measured, by kind: a backdrop filter 1, a blend mode 1, a blurred inset shadow 2, a filter 2, a picture 2, an unplaced pseudo-element 2"
	if got := notesTally(notes); got != want {
		t.Errorf("notesTally:\n%s\nwant:\n%s", got, want)
	}
	if got := notesTally(nil); got != "not measured: nothing" {
		t.Errorf("notesTally of none: %q", got)
	}
}

func TestOnlyJudgedNotesPassAMeasurement(t *testing.T) {
	soft := "os/screens: a blurred inset box-shadow at div.a"
	glass := "os/home: backdrop-filter saturate(1.6) at div.b"
	for _, c := range []struct {
		name, look string
		notes      []string
		refused    int
	}{
		{"no notes", "soft", nil, 0},
		{"soft's blurred inset shadow", "soft", []string{soft}, 0},
		{"glass's backdrop filter", "glass", []string{glass}, 0},
		{"both, each in its own look", "glass", []string{glass, glass + "x"}, 0},
		{"a listed kind in another look", "glass", []string{soft}, 1},
		{"the other listed kind in another look", "soft", []string{glass}, 1},
		{"an unlisted kind", "soft", []string{soft, "os/home: filter blur(2px) at div.c"}, 1},
		{"a note of no known kind", "glass", []string{"os/home: something new at div.d"}, 1},
		{"a look with none listed", "bold", []string{soft}, 1},
		{"a judged shadow at a class holding picture", "soft", []string{"example/figures: a blurred inset box-shadow at div.mi-x-picture"}, 0},
		{"a judged backdrop filter at a class holding picture", "glass", []string{"os/home: backdrop-filter saturate(1.6) at div.mi-picture"}, 0},
		{"an unjudged filter at a class holding backdrop-filter", "glass", []string{"os/home: filter blur(2px) at div.mi-backdrop-filter"}, 1},
		{"an unjudged blend mode at a class holding blurred inset box-shadow", "soft", []string{"os/home: mix-blend-mode multiply at div[data-x=\"a blurred inset box-shadow\"]"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := unjudgedNotes(c.look, c.notes)
			if len(got) != c.refused {
				t.Fatalf("%d refused, want %d: %v", len(got), c.refused, got)
			}
			for _, g := range got {
				if !strings.Contains(g, "not measured") || !strings.Contains(g, "judged") || !strings.Contains(g, "list") {
					t.Errorf("the message does not say the place is not measured and must be judged and listed: %q", g)
				}
			}
		})
	}
	for look, kinds := range judgedNotes {
		for kind, reason := range kinds {
			if strings.TrimSpace(reason) == "" {
				t.Errorf("%s / %s: no reason", look, kind)
			}
		}
	}
}

func TestALooksVerdictFailsOnErrorsFindingsAndUnjudgedNotes(t *testing.T) {
	rep := func() *lookReport {
		return &lookReport{drawings: 3, findings: map[found]bool{}, notMeasured: map[string]bool{}}
	}
	if got := lookVerdict("soft", rep()); len(got) != 0 {
		t.Errorf("a clean look: %v", got)
	}
	r := rep()
	r.notMeasured["os/screens: a blurred inset box-shadow at div.a"] = true
	if got := lookVerdict("soft", r); len(got) != 0 {
		t.Errorf("a judged note: %v", got)
	}
	if got := lookVerdict("glass", r); len(got) != 1 {
		t.Errorf("an unjudged note in another look: %v", got)
	}
	r = rep()
	r.errors = []string{"the page failed"}
	if got := lookVerdict("soft", r); len(got) != 1 {
		t.Errorf("an error: %v", got)
	}
	r = rep()
	r.findings[found{Where: "os/home", What: "a problem"}] = true
	if got := lookVerdict("soft", r); len(got) != 1 {
		t.Errorf("a finding: %v", got)
	}
}

func TestTidysQuietActionCarriesNoDeadRules(t *testing.T) {
	data, err := os.ReadFile("../../src/draw/plain/skins/tidy.css")
	if err != nil {
		t.Fatal(err)
	}
	// The underline shows at rest in the action's own ink, so a transition of
	// its colour and a hover that sets it to currentColor change nothing.
	for _, dead := range []string{"transition-property: text-decoration-color", `.mi-action[data-weight="quiet"]:hover { text-decoration-color: currentColor; }`} {
		if strings.Contains(string(data), dead) {
			t.Errorf("tidy.css still carries %q", dead)
		}
	}
}
