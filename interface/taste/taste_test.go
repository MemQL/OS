package taste_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
)

var known = taste.Known{
	Looks: []string{"tonal", "glass", "paper"},
	Ways:  map[string][]string{"list": {"rows", "cards"}, "form": {"single", "steps"}},
}

func TestParseAcceptsAllThreeMaps(t *testing.T) {
	got, err := taste.Parse([]byte(`{"v":1,
		"looks":{"tonal":2,"glass":-0.33},
		"traits":{"frame=split":1,"surface=plain":1.67,"align=start":-50},
		"ways":{"list":"rows","form":"steps"}}`), known)
	if err != nil {
		t.Fatal(err)
	}
	if got.V != 1 || got.Looks["glass"] != -0.33 || got.Traits["surface=plain"] != 1.67 ||
		got.Traits["align=start"] != -50 || got.Ways["form"] != "steps" || len(got.Looks) != 2 ||
		len(got.Traits) != 3 || len(got.Ways) != 2 {
		t.Fatalf("read %+v", got)
	}
}

func TestParseReadsAMissingMapAsEmptyAndNeverNil(t *testing.T) {
	got, err := taste.Parse([]byte(`{"v":1}`), known)
	if err != nil {
		t.Fatal(err)
	}
	if got.Looks == nil || got.Traits == nil || got.Ways == nil {
		t.Fatalf("a map is nil: %+v", got)
	}
	if len(got.Looks)+len(got.Traits)+len(got.Ways) != 0 {
		t.Fatalf("not empty: %+v", got)
	}
	got, err = taste.Parse([]byte(`{"v":1,"looks":null,"traits":{},"ways":null}`), known)
	if err != nil {
		t.Fatal(err)
	}
	if got.Looks == nil || got.Traits == nil || got.Ways == nil {
		t.Fatalf("a map is nil: %+v", got)
	}
}

// many returns a JSON object of n entries, named by name(i), each worth 1.
func many(n int, name func(int) string, value string) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf("%q:%s", name(i), value)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func TestParseRefuses(t *testing.T) {
	manyLooks := taste.Known{Ways: known.Ways}
	for i := range 65 {
		manyLooks.Looks = append(manyLooks.Looks, fmt.Sprintf("look%d", i))
	}
	manyWays := taste.Known{Looks: known.Looks, Ways: map[string][]string{}}
	for i := range 65 {
		manyWays.Ways[fmt.Sprintf("kind%d", i)] = []string{"rows"}
	}
	cases := []struct {
		name string
		raw  string
		k    taste.Known
		want string
	}{
		{"more than 8192 bytes", `{"v":1}` + strings.Repeat(" ", 8192), known, "bytes"},
		{"not JSON", `{"v":1`, known, "taste"},
		{"an array", `[]`, known, "object"},
		{"null", `null`, known, "object"},
		{"a number", `1`, known, "object"},
		{"two objects", `{"v":1}{"v":1}`, known, "after"},
		{"an unknown field", `{"v":1,"mode":"dark"}`, known, "unknown field"},
		{"no v", `{}`, known, "v 0"},
		{"v 2", `{"v":2}`, known, "v 2"},
		{"an unknown look", `{"v":1,"looks":{"neon":1}}`, known, `look "neon"`},
		{"more than 64 looks", `{"v":1,"looks":` + many(65, func(i int) string { return fmt.Sprintf("look%d", i) }, "1") + `}`, manyLooks, "65 looks"},
		{"an unknown trait", `{"v":1,"traits":{"surface=glass":1}}`, known, `trait "surface=glass"`},
		{"a trait without =", `{"v":1,"traits":{"surface":1}}`, known, `trait "surface"`},
		{"more than 128 traits", `{"v":1,"traits":` + many(129, func(i int) string { return fmt.Sprintf("t%d=x", i) }, "1") + `}`, known, "129 traits"},
		{"an unknown kind", `{"v":1,"ways":{"chart":"bars"}}`, known, `kind "chart"`},
		{"a way not of its kind", `{"v":1,"ways":{"list":"steps"}}`, known, `way "steps"`},
		{"more than 64 ways", `{"v":1,"ways":` + many(65, func(i int) string { return fmt.Sprintf("kind%d", i) }, `"rows"`) + `}`, manyWays, "65 ways"},
		{"a number too large to read", `{"v":1,"looks":{"tonal":1e400}}`, known, "taste"},
		{"a score above 50", `{"v":1,"looks":{"tonal":50.01}}`, known, "between -50 and 50"},
		{"a score below -50", `{"v":1,"traits":{"frame=split":-51}}`, known, "between -50 and 50"},
		{"a score that is not a number", `{"v":1,"looks":{"tonal":"1"}}`, known, "taste"},
		{"a null score", `{"v":1,"looks":{"tonal":null}}`, known, "not a number"},
		{"a null v", `{"v":null}`, known, "not a number"},
		{"a field in another case", `{"v":1,"LOOKS":{"tonal":1}}`, known, `key "LOOKS"`},
		{"V in capitals", `{"V":1}`, known, `key "V"`},
		{"a repeated field", `{"v":1,"traits":{"frame=split":1},"traits":{"frame=top":1}}`, known, `key "traits" repeated`},
		{"a repeated look", `{"v":1,"looks":{"tonal":1,"tonal":-1}}`, known, `key "tonal" repeated`},
		{"a repeated trait", `{"v":1,"traits":{"frame=split":1,"frame=split":2}}`, known, `key "frame=split" repeated`},
		{"a repeated kind", `{"v":1,"ways":{"list":"rows","list":"cards"}}`, known, `key "list" repeated`},
		{"a null way", `{"v":1,"ways":{"list":null}}`, known, "not a string"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := taste.Parse([]byte(c.raw), c.k)
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestTasteJSONIsCanonical(t *testing.T) {
	got, err := taste.Parse([]byte(` {"ways":{"list":"rows"}, "v":1,"looks":null,
		"traits":{"surface=plain":1.50,"frame=split":1e0}} `), known)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"v":1,"looks":{},"traits":{"frame=split":1,"surface=plain":1.5},"ways":{"list":"rows"}}`
	if string(got.JSON()) != want {
		t.Fatalf("JSON %s, want %s", got.JSON(), want)
	}
	if string((taste.Taste{V: 1}).JSON()) != `{"v":1,"looks":{},"traits":{},"ways":{}}` {
		t.Fatalf("JSON of a taste with nil maps: %s", (taste.Taste{V: 1}).JSON())
	}
}

func TestEmpty(t *testing.T) {
	looksOnly := taste.Taste{V: 1, Looks: map[string]float64{"tonal": 2}}
	if !looksOnly.Empty() {
		t.Fatal("a taste with only look scores is not empty")
	}
	if !(taste.Taste{}).Empty() {
		t.Fatal("the zero taste is not empty")
	}
	if (taste.Taste{Traits: map[string]float64{"frame=split": 1}}).Empty() {
		t.Fatal("a taste with a trait is empty")
	}
	if (taste.Taste{Ways: map[string]string{"list": "rows"}}).Empty() {
		t.Fatal("a taste with a way is empty")
	}
}

func TestScoreIsTheSumOfTheTraitsTheArrangementHas(t *testing.T) {
	a := starters(t)[0]
	other := screen.FrameSplit
	if a.Frame == other {
		other = screen.FrameTop
	}
	tt := taste.Taste{Traits: map[string]float64{
		"frame=" + string(a.Frame):     2,
		"frame=" + string(other):       10,
		"surface=" + a.Options.Surface: 0.5,
		"align=" + a.Options.Align:     1.25,
		"align=nowhere":                7,
	}, Looks: map[string]float64{"tonal": 30}}
	if got := taste.Score(tt, a); got != 3.75 {
		t.Fatalf("score %v, want 3.75", got)
	}
	tt.Traits["align="+a.Options.Align] = -4
	if got := taste.Score(tt, a); got != -1.5 {
		t.Fatalf("score %v, want -1.5", got)
	}
	if got := taste.Score(taste.Taste{}, a); got != 0 {
		t.Fatalf("empty taste scores %v", got)
	}
}

func TestBest(t *testing.T) {
	all := starters(t)
	a, b, c := all[0], all[1], all[2]
	ids := func(as ...screen.Arrangement) map[string]bool {
		m := map[string]bool{}
		for _, x := range as {
			m[x.ID()] = true
		}
		return m
	}
	only := func(x screen.Arrangement) taste.Taste {
		// Every trait of x, each worth 1: x scores highest, since no two
		// starters have every trait in common.
		tt := taste.Taste{Traits: map[string]float64{}}
		for _, trait := range taste.Traits(x) {
			tt.Traits[trait] = 1
		}
		return tt
	}
	cands := []screen.Arrangement{a, b, c}

	if got, ok := taste.Best(only(b), cands, nil, ""); !ok || got.ID() != b.ID() {
		t.Fatal("the highest score did not win")
	}
	if got, ok := taste.Best(only(b), cands, nil, a.ID()); !ok || got.ID() != b.ID() {
		t.Fatal("prefer won over a higher score")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, nil, c.ID()); !ok || got.ID() != c.ID() {
		t.Fatal("a tie did not go to prefer")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, nil, ""); !ok || got.ID() != a.ID() {
		t.Fatal("a tie without prefer did not go to the first")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, nil, "not-a-candidate"); !ok || got.ID() != a.ID() {
		t.Fatal("a tie with prefer elsewhere did not go to the first")
	}
	if got, ok := taste.Best(only(b), cands, ids(b), ""); !ok || got.ID() == b.ID() {
		t.Fatal("an avoided id was returned")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, ids(a), c.ID()); !ok || got.ID() != c.ID() {
		t.Fatal("a tie after avoiding did not go to prefer")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, ids(a), ""); !ok || got.ID() != b.ID() {
		t.Fatal("a tie after avoiding did not go to the first left")
	}
	if got, ok := taste.Best(taste.Taste{}, cands, ids(a), a.ID()); !ok || got.ID() != b.ID() {
		t.Fatal("an avoided prefer was returned")
	}
	// x and y share a frame and tie; z has another frame and scores less.
	x, y, z := a, a, a
	y.Options.Surface = "plain"
	if x.Options.Surface == "plain" {
		y.Options.Surface = "panel"
	}
	z.Frame = screen.FrameSplit
	if x.Frame == screen.FrameSplit {
		z.Frame = screen.FrameTop
	}
	byFrame := taste.Taste{Traits: map[string]float64{"frame=" + string(x.Frame): 1}}
	tied := []screen.Arrangement{z, x, y}
	if got, ok := taste.Best(byFrame, tied, nil, y.ID()); !ok || got.ID() != y.ID() {
		t.Fatal("a tie did not go to prefer among the best")
	}
	if got, ok := taste.Best(byFrame, tied, nil, z.ID()); !ok || got.ID() != x.ID() {
		t.Fatal("a tie went to prefer, which is not among the best")
	}
	if _, ok := taste.Best(only(a), cands, ids(a, b, c), ""); ok {
		t.Fatal("ok with every candidate avoided")
	}
	if _, ok := taste.Best(only(a), nil, nil, ""); ok {
		t.Fatal("ok with no candidate")
	}
}
