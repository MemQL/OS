package browser_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/look"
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
		{"tidy / evergreen / light / os/home / bbbb / step home", `"Sign out" 1.22, needs 4.5`},
		{"tidy / evergreen / dark / os/home / aaaa / step home", `"Sign out" 1.22, needs 4.5`},
		{"tidy / evergreen / light / os/home / aaaa / step home", `"Sign out" 1.22, needs 4.5`},
		{"tidy / evergreen / light / os/home / cccc / step home", `"Sign out" 1.22, needs 4.5`},
		{"tidy / evergreen / light / identity/sign-in / cccc / step start", `field "Email" no edge`},
	}
	want := "5 findings, 2 problems. Each problem once, where it is first found, up to two more places, and how many more drawings have it:\n" +
		"  tidy / evergreen / dark / os/home / aaaa / step home: \"Sign out\" 1.22, needs 4.5\n" +
		"      also at tidy / evergreen / light / os/home / aaaa / step home\n" +
		"      also at tidy / evergreen / light / os/home / bbbb / step home\n" +
		"      and in 1 more\n" +
		"  tidy / evergreen / light / identity/sign-in / cccc / step start: field \"Email\" no edge\n"
	for range 3 {
		if got := findingsText(slices.Clone(all)); got != want {
			t.Fatalf("findingsText:\n%s\nwant:\n%s", got, want)
		}
		slices.Reverse(all)
	}
	var many []found
	for i := range maxShown + 5 {
		many = append(many, found{fmt.Sprintf("where %02d", i), fmt.Sprintf("problem %02d", i)})
	}
	got := strings.Split(strings.TrimSuffix(findingsText(many), "\n"), "\n")
	if len(got) != 1+maxShown+1 || got[len(got)-1] != "  … and 5 more problems" {
		t.Fatalf("%d lines, the last %q; want a header, %d problems and \"  … and 5 more problems\"", len(got), got[len(got)-1], maxShown)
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
		"no job":           {nil, map[int]jobResult{}, "no drawing was measured"},
		"no drawing":       {jobs, map[int]jobResult{0: {ID: 0}, 1: {ID: 1}, 2: {ID: 2}}, "no drawing was measured"},
		"a look with none": {jobs, map[int]jobResult{0: ok[0], 1: ok[1], 2: {ID: 2}}, "tidy: no drawing was measured"},
		"no text read":     {jobs, map[int]jobResult{0: {ID: 0, Drawings: 4}, 1: ok[1], 2: ok[2]}, "quiet / evergreen / identity/sign-in: no text was read"},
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
