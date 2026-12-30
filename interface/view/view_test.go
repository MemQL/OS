package view_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

var update = flag.Bool("update", false, "rewrite the files the browser tests read")

// data is where the browser tests read the files these tests write.
const data = "../web/app/test/data"

// builtin is the file of views the page carries in itself.
const builtin = "../web/app/src/builtin/views.json"

// app is the file with the whole view of the screen of an app. It comes with the app's code.
const app = "../web/app/src/builtin/app.json"

// mark is an 8 by 8 filled square, as an SVG data: address.
const mark = "data:image/svg+xml,%3Csvg%20xmlns%3D%22http%3A%2F%2Fwww.w3.org%2F2000%2Fsvg%22%20viewBox%3D%220%200%208%208%22%3E%3Crect%20width%3D%228%22%20height%3D%228%22%2F%3E%3C%2Fsvg%3E"

// darkMark is an 8 by 16 white rectangle, as an SVG data: address: a mark
// for dark, of another width than mark, so a test can tell which is shown.
const darkMark = "data:image/svg+xml,%3Csvg%20xmlns%3D%22http%3A%2F%2Fwww.w3.org%2F2000%2Fsvg%22%20viewBox%3D%220%200%2016%208%22%3E%3Crect%20width%3D%2216%22%20height%3D%228%22%20fill%3D%22%23fff%22%2F%3E%3C%2Fsvg%3E"

func contents(t *testing.T, name string) screen.Contents {
	t.Helper()
	c, ok := identity.Screen("identity/" + name)
	if !ok {
		t.Fatalf("no screen %s", name)
	}
	return c
}

// starter returns the named starter for the contents.
func starter(t *testing.T, c screen.Contents, name string) screen.Arrangement {
	t.Helper()
	for _, m := range generate.Starters(c.Shape()) {
		if m.Origin.Choices["name"] == name {
			return m.Arrangement
		}
	}
	t.Fatalf("no starter %s for %s", name, c.Screen)
	return screen.Arrangement{}
}

func quiet(t *testing.T) look.Look {
	t.Helper()
	l, ok := look.ByID("quiet")
	if !ok {
		t.Fatal("no look quiet")
	}
	return l
}

func TestAssembleRefusesWhatFailsACheck(t *testing.T) {
	signIn := contents(t, "sign-in")
	a := starter(t, signIn, "split-brand")
	brand := view.Brand{Name: "Example"}

	refused := map[string]func() (view.View, error){
		"add-passkey's arrangement with sign-in's contents": func() (view.View, error) {
			other := starter(t, contents(t, "add-passkey"), "split-brand")
			return view.Assemble(signIn, other, quiet(t), "normal", brand, look.Neutral(), "plain", "")
		},
		"a kit whose light text is #777777": func() (view.View, error) {
			k := look.Neutral()
			k.Light.Text = "#777777"
			return view.Assemble(signIn, a, quiet(t), "normal", brand, k, "plain", "")
		},
		`draw "canvas"`: func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "normal", brand, look.Neutral(), "canvas", "")
		},
		"a mark on another address": func() (view.View, error) {
			b := view.Brand{Name: "Example", Mark: "https://example.com/logo.png"}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a mark on another address, written from the root": func() (view.View, error) {
			b := view.Brand{Name: "Example", Mark: "//example.com/logo.png"}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a brand name of 81 characters": func() (view.View, error) {
			b := view.Brand{Name: strings.Repeat("M", 81)}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a dark mark on another address": func() (view.View, error) {
			b := view.Brand{Name: "Example", Mark: mark, MarkDark: "https://example.com/logo.png"}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a dark mark on another address, written from the root": func() (view.View, error) {
			b := view.Brand{Name: "Example", MarkDark: `/\example.com/logo.png`}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a kit id of 81 characters": func() (view.View, error) {
			b := view.Brand{Name: "Example", Kit: strings.Repeat("k", 81)}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"a kit label of 81 characters": func() (view.View, error) {
			b := view.Brand{Name: "Example", Label: strings.Repeat("É", 81)}
			return view.Assemble(signIn, a, quiet(t), "normal", b, look.Neutral(), "plain", "")
		},
		"an empty brand name": func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "normal", view.Brand{}, look.Neutral(), "plain", "")
		},
		`density "huge"`: func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "huge", brand, look.Neutral(), "plain", "")
		},
		"no density": func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "", brand, look.Neutral(), "plain", "")
		},
		`density "Roomy"`: func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "Roomy", brand, look.Neutral(), "plain", "")
		},
		`mode "dim"`: func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "normal", brand, look.Neutral(), "plain", "dim")
		},
		`mode "Dark"`: func() (view.View, error) {
			return view.Assemble(signIn, a, quiet(t), "normal", brand, look.Neutral(), "plain", "Dark")
		},
	}
	for _, mode := range []string{"auto", "light", "dark", ""} {
		t.Run("mode "+mode, func(t *testing.T) {
			v, err := view.Assemble(signIn, a, quiet(t), "normal", brand, look.Neutral(), "plain", mode)
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if v.Mode != mode || (mode == "") == strings.Contains(string(raw), `"mode"`) ||
				mode != "" && !strings.Contains(string(raw), `"mode":"`+mode+`"`) {
				t.Fatalf("Mode %q, want %q; JSON %.80s…", v.Mode, mode, raw)
			}
		})
	}
	for _, density := range []string{"compact", "normal", "roomy"} {
		t.Run("density "+density, func(t *testing.T) {
			v, err := view.Assemble(signIn, a, quiet(t), density, brand, look.Neutral(), "plain", "")
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			if v.Density != density {
				t.Fatalf("Density %q, want %q", v.Density, density)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"density":"`+density+`"`) {
				t.Fatalf("the view's JSON carries no density %s", density)
			}
		})
	}
	for name, assemble := range refused {
		t.Run(name, func(t *testing.T) {
			if _, err := assemble(); err == nil {
				t.Fatal("Assemble gave no error")
			}
		})
	}

	lower := look.Kit{
		Light: look.Mode{Background: "#ffffff", Text: "#171717", Accent: "#404040", OnAccent: "#ffffff"},
		Dark:  look.Mode{Background: "#171717", Text: "#f5f5f5", Accent: "#d4d4d4", OnAccent: "#171717"},
	}
	accepted := map[string]struct {
		brand view.Brand
		kit   look.Kit
	}{
		"everything valid":                     {brand, look.Neutral()},
		"a kit written in lower case":          {brand, lower},
		"a mark on the page's own origin":      {view.Brand{Name: "Example", Mark: "/brand/mark.png"}, look.Neutral()},
		"a mark as a data: address":            {view.Brand{Name: "Example", Mark: mark}, look.Neutral()},
		"a brand name of 80 characters":        {view.Brand{Name: strings.Repeat("M", 80)}, look.Neutral()},
		"a mark for light and one for dark":    {view.Brand{Name: "Example", Mark: mark, MarkDark: darkMark}, look.Neutral()},
		"a dark mark on the page's own origin": {view.Brand{Name: "Example", Mark: mark, MarkDark: "/brand/dark.png"}, look.Neutral()},
		"a kit and a label of 80 characters":   {view.Brand{Name: "Example", Kit: strings.Repeat("k", 80), Label: strings.Repeat("É", 80)}, look.Neutral()},
		"a brand name of 80 non-ASCII letters": {view.Brand{Name: strings.Repeat("É", 80)}, look.Neutral()},
	}
	for name, c := range accepted {
		t.Run(name, func(t *testing.T) {
			v, err := view.Assemble(signIn, a, quiet(t), "normal", c.brand, c.kit, "plain", "")
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			if v.Version != a.ID() {
				t.Fatalf("Version %q, want the arrangement's ID %q", v.Version, a.ID())
			}
			if v.Format != view.Format || v.Screen != signIn.Screen || v.Draw != "plain" {
				t.Fatalf("format %d, screen %q, draw %q", v.Format, v.Screen, v.Draw)
			}
		})
	}
}

func TestAssembleLeavesOutHowColoursAreWorkedOut(t *testing.T) {
	signIn := contents(t, "sign-in")
	v, err := view.Assemble(signIn, starter(t, signIn, "split-brand"), quiet(t), "normal", view.Brand{Name: "Example"}, look.Neutral(), "plain", "")
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	lookDoc, _ := doc["look"].(map[string]any)
	typeDoc, _ := lookDoc["type"].(map[string]any)
	if text, _ := typeDoc["text"].(string); text == "" {
		t.Error("no look.type.text")
	}
	colours, _ := doc["colours"].(map[string]any)
	light, _ := colours["light"].(map[string]any)
	if bg, _ := light["background"].(string); bg != "#FFFFFF" {
		t.Errorf("colours.light.background %q, want #FFFFFF", bg)
	}
	var walk func(path string, value any)
	walk = func(path string, value any) {
		switch value := value.(type) {
		case map[string]any:
			for k, v := range value {
				if k == "colour" {
					t.Errorf("%s has the key colour", path)
				}
				walk(path+"."+k, v)
			}
		case []any:
			for _, v := range value {
				walk(path+"[]", v)
			}
		}
	}
	walk("look", lookDoc)
}

func TestValuesCarryNameFamilyAndSkin(t *testing.T) {
	for _, l := range look.Looks() {
		l.Skin = true
		v := view.Values(l)
		if v.ID != l.ID || v.Name != l.Name || v.Family != l.Family || !v.Skin {
			t.Errorf("Values(%s) = id %q, name %q, family %q, skin %v; want %q, %q, %q, true",
				l.ID, v.ID, v.Name, v.Family, v.Skin, l.ID, l.Name, l.Family)
		}
	}
	paper, _ := look.ByID("paper")
	if v := view.Values(paper); v.Name != "Paper" || v.Family != "soft" || v.Skin {
		t.Errorf("Values(paper) = name %q, family %q, skin %v", v.Name, v.Family, v.Skin)
	}
}

func TestGoldenView(t *testing.T) {
	signIn := contents(t, "sign-in")
	v, err := view.Assemble(signIn, starter(t, signIn, "split-brand"), quiet(t), "normal", view.Brand{Name: "Example"}, look.Neutral(), "plain", "")
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	golden(t, "view.sign-in.json", v)
}

// kitPart is a kit of parts.json: a brand, and its colours worked out by each
// look.
type kitPart struct {
	Brand   view.Brand              `json:"brand"`
	Colours map[string]view.Colours `json:"colours"`
}

// shipped returns the contents of every screen of the catalogue, in its order.
func shipped() []screen.Contents {
	var all []screen.Contents
	for _, e := range catalogue.All() {
		all = append(all, e.Contents)
	}
	return all
}

type parts struct {
	Screens  []screen.Contents          `json:"screens"`
	Versions map[string][]generate.Made `json:"versions"`
	Looks    []view.LookValues          `json:"looks"`
	Kits     map[string]kitPart         `json:"kits"`
	Examples []examples.Kind            `json:"examples"` // every example screen, each with its ways
}

func TestGoldenParts(t *testing.T) {
	p := parts{Screens: shipped(), Versions: map[string][]generate.Made{}, Kits: map[string]kitPart{}, Examples: examples.All()}
	for _, c := range p.Screens {
		made := generate.Starters(c.Shape())
		if len(made) != 8 {
			t.Fatalf("%s has %d starters, want 8", c.Screen, len(made))
		}
		p.Versions[c.Screen] = made
	}
	for _, l := range look.Looks() {
		p.Looks = append(p.Looks, view.Values(l))
	}
	hard := look.Kit{
		Light: look.Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#FFFFFF", OnAccent: "#171717"},
		Dark:  look.Mode{Background: "#171717", Text: "#F5F5F5", Accent: "#171717", OnAccent: "#F5F5F5"},
	}
	kits := map[string]struct {
		brand view.Brand
		kit   look.Kit
	}{
		"neutral": {view.Brand{Name: "Example"}, look.Neutral()},
		"marked":  {view.Brand{Name: "Example", Mark: mark}, look.Neutral()},
		"duo":     {view.Brand{Name: "Example", Kit: "duo", Label: "Duo", Mark: mark, MarkDark: darkMark}, look.Neutral()},
		"hard":    {view.Brand{Name: strings.Repeat("M", 80)}, hard},
	}
	signIn := p.Screens[0]
	a := p.Versions[signIn.Screen][0].Arrangement
	for name, k := range kits {
		part := kitPart{Brand: k.brand, Colours: map[string]view.Colours{}}
		for _, l := range look.Looks() {
			// Through Assemble, so every kit here is one a view may carry.
			v, err := view.Assemble(signIn, a, l, "normal", k.brand, k.kit, "plain", "")
			if err != nil {
				t.Fatalf("kit %s, look %s: %v", name, l.ID, err)
			}
			part.Colours[l.ID] = v.Colours
		}
		p.Kits[name] = part
	}
	if len(p.Screens) != 9 || p.Screens[0].Screen != "identity/sign-in" {
		t.Fatalf("parts.json would hold %d screens, the first %s; want nine, sign-in first", len(p.Screens), p.Screens[0].Screen)
	}
	var kinds []string
	for _, k := range p.Examples {
		kinds = append(kinds, k.ID)
	}
	// The welcome's four, then figures; a later kind follows them.
	if first := []string{"signin", "form", "detail", "list", "figures"}; len(kinds) < len(first) || !slices.Equal(kinds[:len(first)], first) {
		t.Fatalf("parts.json would hold the kinds of example %v, want %v first", kinds, first)
	}
	golden(t, "parts.json", p)
}

// TestGoldenSample writes the versions the browser tests hold to the house
// rules: for each of the nine screens, 60 versions made by rules far from its
// starters.
func TestGoldenSample(t *testing.T) {
	sample := map[string][]screen.Arrangement{}
	for _, c := range shipped() {
		s := c.Shape()
		var starters []screen.Arrangement
		for _, m := range generate.Starters(s) {
			starters = append(starters, m.Arrangement)
		}
		more := generate.More(s, starters, nil, 1, 60)
		if len(more) != 60 {
			t.Fatalf("%s: %d versions, want 60", c.Screen, len(more))
		}
		for _, m := range more {
			sample[c.Screen] = append(sample[c.Screen], m.Arrangement)
		}
	}
	if len(sample) != 9 {
		t.Fatalf("%d screens, want 9", len(sample))
	}
	golden(t, "sample.json", sample)
}

// TestBuiltInViews writes the views the page draws when it cannot read one:
// each of the nine screens in the starter centered-plain, the look quiet, the
// room normal and the neutral kit, by screen name. A visitor of any instance
// may see them, so their name is the one true anywhere: MemQL OS, the store's
// own fallback. Of an app's screen the page carries what it shows until the
// app's code has come.
func TestBuiltInViews(t *testing.T) {
	views := map[string]view.View{}
	for _, c := range shipped() {
		v, err := view.Assemble(c, starter(t, c, "centered-plain"), quiet(t), "normal", view.Brand{Name: "MemQL OS"}, look.Neutral(), "plain", "")
		if err != nil {
			t.Fatalf("%s: %v", c.Screen, err)
		}
		views[c.Screen] = v
	}
	for _, name := range []string{"identity/sign-in", "identity/add-passkey", "identity/signed-out", "identity/email-sign-in", "os/home", "os/screens", "os/sandbox", "os/look", "deployables/sites"} {
		if _, ok := views[name]; !ok {
			t.Fatalf("no screen %s", name)
		}
	}
	if len(views) != 9 {
		t.Fatalf("%d screens, want 9", len(views))
	}
	const screenOfApp = "deployables/sites"
	whole := views[screenOfApp]
	goldenAt(t, app, whole)
	begins := whole
	begins.Contents.Steps = nil
	for _, step := range whole.Contents.Steps {
		if step.ID == "loading" || step.ID == "problem" {
			begins.Contents.Steps = append(begins.Contents.Steps, step)
		}
	}
	if len(begins.Contents.Steps) != 2 {
		t.Fatalf("%s has no steps loading and problem", screenOfApp)
	}
	views[screenOfApp] = begins
	goldenAt(t, builtin, views)
}

// golden holds the file under data equal to the value as JSON, indented by
// two spaces; with -update it writes the file first.
func golden(t *testing.T, name string, value any) {
	t.Helper()
	goldenAt(t, filepath.Join(data, name), value)
}

// goldenAt is golden for the file at the path.
func goldenAt(t *testing.T, path string, value any) {
	t.Helper()
	want, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the tests with -update to write it)", err)
	}
	if !bytes.Equal(have, want) {
		t.Fatalf("%s is not what Go produces; run the tests with -update and read the difference", path)
	}
}
