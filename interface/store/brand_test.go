package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	builtin "github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

var (
	harborLight = look.Mode{Background: "#f7f9fc", Text: "#101828", Accent: "#1d4ed8", OnAccent: "#ffffff"}
	harborDark  = look.Mode{Background: "#0b1220", Text: "#e6eaf2", Accent: "#7aa2ff", OnAccent: "#0b1220"}
	harborMark  = []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><path d="M0 0h1v1z"/></svg>`)
	harborNight = []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><path fill="#fff" d="M0 0h1v1z"/></svg>`)
)

const harborColours = `"light":{"background":"#f7f9fc","text":"#101828","accent":"#1d4ed8","onAccent":"#ffffff"},` +
	`"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"}`

// failingColours are colours whose light text is too close to its background.
const failingColours = `"light":{"background":"#ffffff","text":"#fefefe","accent":"#1d4ed8","onAccent":"#ffffff"},` +
	`"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"}`

// markJSON is a mark as Branding writes it.
func markJSON(mediaType string, data []byte) string {
	return `{"mediaType":"` + mediaType + `","data":"` + base64.StdEncoding.EncodeToString(data) + `"}`
}

// kitJSON is a kit as Branding writes it, with the Harbor colours; extra
// adds its marks, written as `,"mark":{…}`.
func kitJSON(id, name, label, extra string) string {
	return `{"id":` + quote(id) + `,"name":` + quote(name) + `,"label":` + quote(label) + `,` + harborColours + extra + `}`
}

// listDoc is Branding's document of the kits given.
func listDoc(kits ...string) string { return `{"kits":[` + strings.Join(kits, ",") + `]}` }

// brandDoc is a document of one kit, harbor, as Branding writes it, with
// one mark for both modes when mediaType is given.
func brandDoc(name, mediaType string, mark []byte) string {
	extra := ""
	if mediaType != "" {
		extra = `,"mark":` + markJSON(mediaType, mark)
	}
	return listDoc(kitJSON("harbor", name, "Harbor", extra))
}

// builtinDoc is the document Branding answers with when no kit is chosen
// anywhere: the eight built-in kits, each with its marks for light and dark.
func builtinDoc(t *testing.T) string {
	t.Helper()
	type mark struct {
		MediaType string `json:"mediaType"`
		Data      []byte `json:"data"`
	}
	type kit struct {
		ID        string       `json:"id"`
		Name      string       `json:"name"`
		Label     string       `json:"label"`
		Light     builtin.Mode `json:"light"`
		Dark      builtin.Mode `json:"dark"`
		MarkLight mark         `json:"markLight"`
		MarkDark  mark         `json:"markDark"`
	}
	var list []kit
	for _, k := range builtin.Builtin() {
		list = append(list, kit{k.ID, k.Name, k.Label, k.Light, k.Dark, mark{"image/svg+xml", k.MarkLight}, mark{"image/svg+xml", k.MarkDark}})
	}
	doc, err := json.Marshal(map[string]any{"kits": list})
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

func dataAddress(mediaType string, data []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// lookMode is a built-in kit's mode as the interface reads it.
func lookMode(m builtin.Mode) look.Mode {
	return look.Mode{Background: m.Background, Text: m.Text, Accent: m.Accent, OnAccent: m.OnAccent, AccentText: m.AccentText, Series: m.Series}
}

// viewOf is the view of the sign-in screen a viewer of the primary account
// reads.
func (f *fixture) viewOf(extra map[string]any) view.View {
	f.t.Helper()
	v, err := f.s.viewRead(as(viewer), signIn(extra))
	if err != nil {
		f.t.Fatalf("the view: %v", err)
	}
	return v
}

func neutralBrand(t *testing.T, v view.View, name string) {
	t.Helper()
	quiet, _ := look.ByID("quiet")
	n := look.Neutral()
	if v.Brand != (view.Brand{Name: name, Kit: "neutral"}) {
		t.Errorf("brand %+v, want the name %q, the kit neutral and no mark", v.Brand, name)
	}
	if v.Colours.Light != look.Derive(quiet, n.Light, false) || v.Colours.Dark != look.Derive(quiet, n.Dark, true) {
		t.Errorf("the colours are not the neutral ones: %+v", v.Colours)
	}
}

// neutralList checks that the list is the neutral fallback alone.
func neutralList(t *testing.T, list []wornKit) {
	t.Helper()
	if len(list) != 1 || list[0].id != "neutral" || list[0].brand != (view.Brand{Name: testBrandName, Kit: "neutral"}) || !reflect.DeepEqual(list[0].kit, look.Neutral()) {
		t.Errorf("list %+v, want the neutral kit alone with the node's name", list)
	}
}

func TestKitsOfTheBuiltIns(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	list := f.s.kitsOf(context.Background(), primaryAccount)
	want := builtin.Builtin()
	if len(list) != 8 || len(want) != 8 {
		t.Fatalf("%d kits, want 8 of %d", len(list), len(want))
	}
	for i, k := range want {
		got := list[i]
		if got.id != k.ID {
			t.Errorf("kit %d is %s, want %s", i, got.id, k.ID)
		}
		b := view.Brand{Name: k.Name, Kit: k.ID, Label: k.Label, Mark: dataAddress("image/svg+xml", k.MarkLight), MarkDark: dataAddress("image/svg+xml", k.MarkDark)}
		if got.brand != b {
			t.Errorf("%s: brand %.200v", k.ID, got.brand)
		}
		if wantKit := (look.Kit{Light: lookMode(k.Light), Dark: lookMode(k.Dark)}); !reflect.DeepEqual(got.kit, wantKit) {
			t.Errorf("%s: kit %+v, want %+v", k.ID, got.kit, wantKit)
		}
		if got.kit.Light.AccentText == "" || len(got.kit.Dark.Series) == 0 {
			t.Errorf("%s: the kit's suggestions were not carried", k.ID)
		}
	}
}

func TestAViewBeforeSignInWearsTheFirstBuiltIn(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	b := v.Brand
	if b.Name != "MemQL" || b.Kit != "evergreen" || b.Label != "Evergreen" {
		t.Errorf("brand %s, kit %s, label %s", b.Name, b.Kit, b.Label)
	}
	if !strings.HasPrefix(b.Mark, "data:image/svg+xml;base64,") || !strings.HasPrefix(b.MarkDark, "data:image/svg+xml;base64,") || b.Mark == b.MarkDark {
		t.Errorf("marks %.60s and %.60s, want two SVG data addresses", b.Mark, b.MarkDark)
	}
	evergreen := builtin.Builtin()[0]
	quiet, _ := look.ByID("quiet")
	light, dark := lookMode(evergreen.Light), lookMode(evergreen.Dark)
	if v.Colours.Light != look.Derive(quiet, light, false) || v.Colours.Dark != look.Derive(quiet, dark, true) {
		t.Errorf("colours %+v are not worked out from Evergreen", v.Colours)
	}
	// The accent ink Evergreen suggests for dark keeps the floors and is
	// used. (Its ink for light does not keep them under today's looks, so it
	// is worked out.)
	if v.Colours.Dark.AccentText != evergreen.Dark.AccentText {
		t.Errorf("dark accent ink %s, want the suggested %s", v.Colours.Dark.AccentText, evergreen.Dark.AccentText)
	}
}

func TestASuggestedAccentInkIsUsed(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = listDoc(`{"id":"harbor","name":"Harbor","label":"Harbor",` +
		`"light":{"background":"#f7f9fc","text":"#101828","accent":"#1d4ed8","onAccent":"#ffffff","accentText":"#101828","series":["#101828"]},` +
		`"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220","accentText":"#e6eaf2"}}`)
	_, k := f.s.brandOf(context.Background(), primaryAccount, "")
	if k.Light.AccentText != "#101828" || !reflect.DeepEqual(k.Light.Series, []string{"#101828"}) || k.Dark.AccentText != "#e6eaf2" {
		t.Errorf("the kit's suggestions were not carried: %+v", k)
	}
	quiet, _ := look.ByID("quiet")
	worked := look.Derive(quiet, harborLight, false).AccentText
	if v := f.viewOf(nil); v.Colours.Light.AccentText != "#101828" || v.Colours.Dark.AccentText != "#E6EAF2" || worked == "#101828" {
		t.Errorf("accent ink %s and %s, want the suggested #101828 and #E6EAF2 (worked out: %s)", v.Colours.Light.AccentText, v.Colours.Dark.AccentText, worked)
	}
}

func TestViewCarriesTheBrand(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "image/svg+xml", harborMark)
	v := f.viewOf(nil)
	if v.Brand != (view.Brand{Name: "Harbor", Kit: "harbor", Label: "Harbor", Mark: dataAddress("image/svg+xml", harborMark)}) {
		t.Errorf("brand %+v", v.Brand)
	}
	quiet, _ := look.ByID("quiet")
	if v.Colours.Light != look.Derive(quiet, harborLight, false) || v.Colours.Dark != look.Derive(quiet, harborDark, true) {
		t.Errorf("colours %+v", v.Colours)
	}
	if len(f.brands.asked) != 1 || f.brands.asked[0] != primaryAccount {
		t.Errorf("Branding was asked for %v", f.brands.asked)
	}
	for _, mediaType := range []string{"image/png", "image/webp"} {
		f := newFixture(t)
		f.brands.docs[primaryAccount] = brandDoc("Harbor", mediaType, []byte{1, 2, 3})
		if v := f.viewOf(nil); v.Brand.Mark != "data:"+mediaType+";base64,AQID" {
			t.Errorf("%s: mark %q", mediaType, v.Brand.Mark)
		}
	}
}

func TestTheMarksOfAKit(t *testing.T) {
	svg := func(data []byte) string { return markJSON("image/svg+xml", data) }
	light, dark := dataAddress("image/svg+xml", harborMark), dataAddress("image/svg+xml", harborNight)
	for _, tc := range []struct {
		name           string
		marks          string
		mark, markDark string
	}{
		{"none", ``, "", ""},
		{"one for both modes", `,"mark":` + svg(harborMark), light, ""},
		{"one for light and one for dark", `,"markLight":` + svg(harborMark) + `,"markDark":` + svg(harborNight), light, dark},
		{"one for light over one for both", `,"mark":` + svg(harborNight) + `,"markLight":` + svg(harborMark), light, ""},
		{"one for both and one for dark", `,"mark":` + svg(harborMark) + `,"markDark":` + svg(harborNight), light, dark},
		{"a dark one the same as the light one", `,"markLight":` + svg(harborMark) + `,"markDark":` + svg(harborMark), light, ""},
		{"one for dark only", `,"markDark":` + svg(harborNight), "", dark},
		{"a light one of type text/html", `,"mark":` + svg(harborMark) + `,"markLight":` + markJSON("text/html", []byte("<p>hello</p>")), light, ""},
		{"a light one with no data", `,"mark":` + svg(harborMark) + `,"markLight":` + markJSON("image/svg+xml", nil), light, ""},
		{"a dark one of type image/svg", `,"mark":` + svg(harborMark) + `,"markDark":` + markJSON("image/svg", harborNight), light, ""},
		{"a dark one with no data", `,"mark":` + svg(harborMark) + `,"markDark":` + markJSON("image/png", nil), light, ""},
		{"a mark that is null", `,"mark":null,"markDark":` + svg(harborNight), "", dark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.brands.docs[primaryAccount] = listDoc(kitJSON("harbor", "Harbor", "Harbor", tc.marks))
			b := f.viewOf(nil).Brand
			if b.Mark != tc.mark || b.MarkDark != tc.markDark {
				t.Errorf("mark %.60q, dark %.60q; want %.60q, %.60q", b.Mark, b.MarkDark, tc.mark, tc.markDark)
			}
		})
	}
}

func TestKitsThatCannotBeWornAreLeftOut(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = listDoc(
		`{"id":"pale","name":"Pale","label":"Pale",`+failingColours+`}`,
		`{"id":"words","name":"Words","label":"Words","light":{"background":"white"}}`,
		kitJSON("a kit", "Spaced", "Spaced", ""),
		kitJSON("", "Nameless", "Nameless", ""),
		kitJSON(strings.Repeat("k", 81), "Long", "Long", ""),
		kitJSON("ünï", "Accented", "Accented", ""),
		`{"id":"badmark","name":"Bad","label":"Bad",`+harborColours+`,"mark":{"mediaType":"image/png","data":"%%%"}}`,
		`["not a kit"]`,
		kitJSON("v1:branding:brandKit:GQGUMBGUNE4NKGMIWAQTEDSMXA", "Harbor", "Harbor", ""),
		kitJSON("beacon", "Harbor", "Beacon", ""),
	)
	list := f.s.kitsOf(context.Background(), primaryAccount)
	var ids []string
	for _, k := range list {
		ids = append(ids, k.id)
	}
	if want := []string{"v1:branding:brandKit:GQGUMBGUNE4NKGMIWAQTEDSMXA", "beacon"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("kits %v, want %v", ids, want)
	}
	if v := f.viewOf(nil); v.Brand.Kit != "v1:branding:brandKit:GQGUMBGUNE4NKGMIWAQTEDSMXA" || v.Brand.Label != "Harbor" {
		t.Errorf("the view wears %s (%s), want the first kit left", v.Brand.Kit, v.Brand.Label)
	}
}

func TestNamesAndLabelsOfAKit(t *testing.T) {
	long := strings.Repeat("Harbor ", 28) + "Harb" // 200 characters
	for _, tc := range []struct {
		name, label         string
		wantName, wantLabel string
	}{
		{long, long, string([]rune(long)[:80]), string([]rune(long)[:80])},
		{strings.Repeat("é", 200), strings.Repeat("é", 81), strings.Repeat("é", 80), strings.Repeat("é", 80)},
		{"  Harbor  ", "  Beacon ", "Harbor", "Beacon"},
		{"   ", "", testBrandName, ""},
	} {
		f := newFixture(t)
		f.brands.docs[primaryAccount] = listDoc(kitJSON("harbor", tc.name, tc.label, `,"mark":`+markJSON("image/svg+xml", harborMark)))
		b := f.viewOf(nil).Brand
		if b.Name != tc.wantName || b.Label != tc.wantLabel || b.Mark == "" {
			t.Errorf("%.20q, %.20q: name %q, label %q, mark %t", tc.name, tc.label, b.Name, b.Label, b.Mark != "")
		}
	}
	// A kit with no name at all.
	f := newFixture(t)
	f.brands.docs[primaryAccount] = listDoc(`{"id":"harbor",` + harborColours + `}`)
	if b := f.viewOf(nil).Brand; b.Name != testBrandName || b.Kit != "harbor" {
		t.Errorf("brand %+v, want the node's name", b)
	}
}

func TestTheNeutralFallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(f *fixture)
	}{
		{"Branding returns an error", func(f *fixture) { f.brands.err = errors.New("storage unavailable: secret detail") }},
		{"no plug-in", func(f *fixture) { f.s.brands = nil }},
		{"a document that is not JSON", func(f *fixture) { f.brands.docs[primaryAccount] = "{not json" }},
		{"a document that is not an object", func(f *fixture) { f.brands.docs[primaryAccount] = `["Harbor"]` }},
		{"a list that is not a list", func(f *fixture) { f.brands.docs[primaryAccount] = `{"kits":{"id":"harbor"}}` }},
		{"an empty document", func(f *fixture) { f.brands.docs[primaryAccount] = `{}` }},
		{"an empty list", func(f *fixture) { f.brands.docs[primaryAccount] = `{"kits":[]}` }},
		{"no kit left", func(f *fixture) {
			f.brands.docs[primaryAccount] = listDoc(`{"id":"pale","name":"Pale","label":"Pale",` + failingColours + `}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.set(f)
			neutralList(t, f.s.kitsOf(context.Background(), primaryAccount))
			neutralBrand(t, f.viewOf(nil), testBrandName)
		})
	}
}

func TestBrandOf(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	ctx := context.Background()
	for id, want := range map[string]string{"lagoon": "lagoon", "onyx": "onyx", "": "evergreen", "nosuch": "evergreen", "neutral": "evergreen"} {
		b, k := f.s.brandOf(ctx, primaryAccount, id)
		if b.Kit != want {
			t.Errorf("brandOf(%q) wears %s, want %s", id, b.Kit, want)
			continue
		}
		for _, bk := range builtin.Builtin() {
			if bk.ID == want && (b.Label != bk.Label || k.Light.Accent != bk.Light.Accent || k.Dark.Accent != bk.Dark.Accent) {
				t.Errorf("brandOf(%q): label %s, accents %s %s", id, b.Label, k.Light.Accent, k.Dark.Accent)
			}
		}
	}
	// With the neutral fallback, its one kit whatever the id.
	f = newFixture(t)
	f.s.brands = nil
	for _, id := range []string{"", "neutral", "evergreen"} {
		if b, k := f.s.brandOf(ctx, primaryAccount, id); b.Kit != "neutral" || !reflect.DeepEqual(k, look.Neutral()) {
			t.Errorf("brandOf(%q) with no Branding: %+v", id, b)
		}
	}
}

func TestTheListIsKeptTenSeconds(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "", nil)
	ctx := context.Background()
	for range 5 {
		f.s.kitsOf(ctx, primaryAccount)
		f.s.PublicView(ctx, "identity/sign-in")
	}
	if len(f.brands.asked) != 1 {
		t.Fatalf("Branding was asked %d times in a burst, want once", len(f.brands.asked))
	}
	f.brands.docs[primaryAccount] = brandDoc("Beacon", "", nil)
	f.clock = f.clock.Add(10*time.Second - time.Nanosecond)
	if b, _ := f.s.brandOf(ctx, primaryAccount, ""); b.Name != "Harbor" || len(f.brands.asked) != 1 {
		t.Errorf("before ten seconds: %s, asked %d times", b.Name, len(f.brands.asked))
	}
	f.clock = f.clock.Add(time.Nanosecond)
	if b, _ := f.s.brandOf(ctx, primaryAccount, ""); b.Name != "Beacon" || len(f.brands.asked) != 2 {
		t.Errorf("after ten seconds: %s, asked %d times", b.Name, len(f.brands.asked))
	}
	// Each account has its own list.
	f.brands.docs[otherAccount] = brandDoc("Other", "", nil)
	if b, _ := f.s.brandOf(ctx, otherAccount, ""); b.Name != "Other" || len(f.brands.asked) != 3 {
		t.Errorf("another account: %s, asked %d times", b.Name, len(f.brands.asked))
	}
	if b, _ := f.s.brandOf(ctx, primaryAccount, ""); b.Name != "Beacon" || len(f.brands.asked) != 3 {
		t.Errorf("the primary account again: %s, asked %d times", b.Name, len(f.brands.asked))
	}
}

// A failed read is held for two seconds from its end, not ten: here the read
// takes no time on the service's clock, and its recovery shows two seconds
// after it.
func TestAFailedReadIsHeldTwoSeconds(t *testing.T) {
	ctx := context.Background()
	for name, fail := range map[string]func(f *fixture){
		"an error":             func(f *fixture) { f.brands.err = errors.New("storage unavailable") },
		"an unreadable answer": func(f *fixture) { f.brands.docs[primaryAccount] = "{not json" },
		"no kit to wear":       func(f *fixture) { f.brands.docs[primaryAccount] = `{"kits":[]}` },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			fail(f)
			neutralList(t, f.s.kitsOf(ctx, primaryAccount))
			f.brands.err = nil
			f.brands.docs[primaryAccount] = brandDoc("Harbor", "", nil)
			f.clock = f.clock.Add(failedKept - time.Millisecond)
			neutralList(t, f.s.kitsOf(ctx, primaryAccount))
			if len(f.brands.asked) != 1 {
				t.Errorf("within two seconds Branding was asked %d times", len(f.brands.asked))
			}
			f.clock = f.clock.Add(time.Millisecond)
			if b, _ := f.s.brandOf(ctx, primaryAccount, ""); b.Name != "Harbor" || len(f.brands.asked) != 2 {
				t.Errorf("after the failure: %s, asked %d times", b.Name, len(f.brands.asked))
			}
		})
	}
}

// testClock is a service's clock that a test and a fake Branding move.
type testClock struct {
	mu    sync.Mutex
	at    time.Time
	reads int // how many times the service took the time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return c.at
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func (c *testClock) taken() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// slowBrands stands in for a Branding that is slow and then fails, as a
// struggling store times out: a read waits until the test lets reads end
// (or its caller's context ends), moves the clock on by took and fails.
type slowBrands struct {
	clock   *testClock
	took    time.Duration
	release chan struct{} // closed when the reads may end
	started chan struct{} // closed when the first read starts
	first   sync.Once
	mu      sync.Mutex
	reads   int
}

func newSlowBrands(clock *testClock, took time.Duration) *slowBrands {
	return &slowBrands{clock: clock, took: took, release: make(chan struct{}), started: make(chan struct{})}
}

func (b *slowBrands) PublicBrand(ctx context.Context, _ string) ([]byte, error) {
	b.mu.Lock()
	b.reads++
	b.mu.Unlock()
	b.first.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	b.clock.add(b.took)
	return nil, errors.New("storage timed out")
}

func (b *slowBrands) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads
}

// A slow failing Branding is read once by concurrent asks: those that come
// while the read runs wait for it and answer its neutral list. The neutral
// answer is held for two seconds from the end of the read, however long the
// read took, so no read follows for two seconds after it ends.
func TestASlowFailedReadIsReadOnceAndHeldFromItsEnd(t *testing.T) {
	f := newFixture(t)
	clock := &testClock{at: f.clock}
	f.s.now = clock.now
	slow := newSlowBrands(clock, 3*time.Second) // longer than the hold
	f.s.brands = slow
	ctx := context.Background()
	const asks = 8
	lists := make([][]wornKit, asks)
	var wg sync.WaitGroup
	wg.Go(func() { lists[0] = f.s.kitsOf(ctx, primaryAccount) })
	<-slow.started
	for i := 1; i < asks; i++ {
		wg.Go(func() { lists[i] = f.s.kitsOf(ctx, primaryAccount) })
	}
	// Each ask takes the time first; give the others a moment to reach the
	// read in flight before it ends.
	for deadline := time.Now().Add(5 * time.Second); clock.taken() < asks && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(slow.release)
	wg.Wait()
	if n := slow.count(); n != 1 {
		t.Errorf("%d concurrent asks read Branding %d times, want once", asks, n)
	}
	for _, list := range lists {
		neutralList(t, list)
	}
	ended := clock.now()
	clock.add(failedKept - time.Nanosecond)
	neutralList(t, f.s.kitsOf(ctx, primaryAccount))
	if n := slow.count(); n != 1 {
		t.Errorf("within two seconds of the end of the failed read Branding was read %d times, want once", n)
	}
	clock.add(time.Nanosecond)
	f.s.kitsOf(ctx, primaryAccount)
	if n := slow.count(); n != 2 {
		t.Errorf("two seconds after the end of the failed read (%s) Branding was read %d times, want twice", ended.Format(time.TimeOnly), n)
	}
}

// An ask whose own context ends while it waits for a read in flight stops
// waiting: it answers the neutral list and reads nothing itself.
func TestAnAskThatStopsWaitingAnswersTheNeutralKit(t *testing.T) {
	f := newFixture(t)
	clock := &testClock{at: f.clock}
	f.s.now = clock.now
	slow := newSlowBrands(clock, time.Second)
	f.s.brands = slow
	var wg sync.WaitGroup
	wg.Go(func() { f.s.kitsOf(context.Background(), primaryAccount) })
	<-slow.started
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	neutralList(t, f.s.kitsOf(gone, primaryAccount))
	if n := slow.count(); n != 1 {
		t.Errorf("Branding was read %d times, want once: by the ask that started the read", n)
	}
	close(slow.release)
	wg.Wait()
}

// panickingBrands stands in for a Branding whose read panics.
type panickingBrands struct{ memoryBrands }

func (b *panickingBrands) PublicBrand(ctx context.Context, account string) ([]byte, error) {
	b.memoryBrands.PublicBrand(ctx, account)
	panic("a read that panics")
}

// A read that panics ends all the same: nothing is kept, and the next ask
// reads again rather than waiting for it.
func TestAReadThatPanicsEnds(t *testing.T) {
	f := newFixture(t)
	b := &panickingBrands{memoryBrands{docs: map[string]string{}}}
	f.s.brands = b
	for range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic was not passed on")
				}
			}()
			f.s.kitsOf(context.Background(), primaryAccount)
		}()
	}
	if len(b.asked) != 2 {
		t.Errorf("Branding was read %d times, want twice", len(b.asked))
	}
}

// gatedBrands stands in for a Branding whose reads wait until the test lets
// them end, and then answer the account's document, or panic.
type gatedBrands struct {
	memoryBrands
	panics  bool
	release chan struct{} // closed when the reads may end
	started chan struct{} // closed when the first read starts
	first   sync.Once
	mu      sync.Mutex
	reads   int
}

func newGatedBrands(panics bool) *gatedBrands {
	return &gatedBrands{memoryBrands: memoryBrands{docs: map[string]string{}}, panics: panics, release: make(chan struct{}), started: make(chan struct{})}
}

func (b *gatedBrands) PublicBrand(ctx context.Context, account string) ([]byte, error) {
	b.mu.Lock()
	b.reads++
	b.mu.Unlock()
	b.first.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if b.panics {
		panic("a read that panics")
	}
	return b.memoryBrands.PublicBrand(ctx, account)
}

func (b *gatedBrands) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads
}

// waitingOn starts the first ask of the account's read and then asks more
// times, each of which the read in flight makes wait. It gives the asks'
// lists, by ask, once the test has let the read end (done) and they have
// all answered. A panic is caught in every ask. One in the first ask is the
// read's own; one in an ask that should have waited fails the test, since
// that ask reached the read only after it ended and read for itself.
func waitingOn(t *testing.T, f *fixture, b *gatedBrands, more int) (done func() [][]wornKit) {
	t.Helper()
	clock := &testClock{at: f.clock}
	f.s.now = clock.now
	f.s.brands = b
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	lists := make([][]wornKit, more+1)
	panicked := make([]bool, more+1)
	ask := func(i int) {
		defer func() {
			if recover() != nil {
				panicked[i] = true
			}
		}()
		lists[i] = f.s.kitsOf(ctx, primaryAccount)
	}
	var wg sync.WaitGroup
	wg.Go(func() { ask(0) })
	<-b.started
	for i := 1; i <= more; i++ {
		wg.Go(func() { ask(i) })
	}
	// Each ask takes the time first; give the others a moment to reach the
	// read in flight before it ends.
	for deadline := time.Now().Add(5 * time.Second); clock.taken() < more+1 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	return func() [][]wornKit {
		t.Helper()
		close(b.release)
		wg.Wait()
		for i := 1; i <= more; i++ {
			if panicked[i] {
				t.Fatalf("ask %d panicked: it reached the read only after the read ended, and read for itself", i)
			}
		}
		return lists
	}
}

// Asks that wait on a slow read that then succeeds each answer the account's
// list, and it is the very list that is kept: the welcome's document is kept
// with the list and found by its identity.
func TestAsksWaitingOnASlowReadAnswerTheListThatIsKept(t *testing.T) {
	f := newFixture(t)
	b := newGatedBrands(false)
	b.docs[primaryAccount] = brandDoc("Harbor", "", nil)
	done := waitingOn(t, f, b, 6)
	lists := done()
	if n := b.count(); n != 1 {
		t.Errorf("seven asks read Branding %d times, want once", n)
	}
	kept := f.s.kitsOf(context.Background(), primaryAccount)
	if n := b.count(); n != 1 {
		t.Fatalf("the list was not kept: Branding was read %d times", n)
	}
	if len(kept) == 0 || kept[0].brand.Name != "Harbor" {
		t.Fatalf("the kept list is %+v, want the account's", kept)
	}
	for i, list := range lists {
		if len(list) == 0 || &list[0] != &kept[0] {
			t.Errorf("ask %d did not answer the very list that is kept: %+v", i, list)
		}
	}
}

// An ask waiting on a read that panics answers the neutral list, and the
// next ask reads again.
func TestAnAskWaitingOnAReadThatPanicsAnswersTheNeutralKit(t *testing.T) {
	f := newFixture(t)
	b := newGatedBrands(true)
	done := waitingOn(t, f, b, 1)
	lists := done()
	neutralList(t, lists[1])
	if n := b.count(); n != 1 {
		t.Fatalf("two asks read Branding %d times, want once", n)
	}
	// Bounded, so that a read left in flight fails the test and does not hang it.
	next, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the next ask did not read again")
			}
		}()
		f.s.kitsOf(next, primaryAccount)
	}()
	if n := b.count(); n != 2 {
		t.Errorf("the next ask made %d reads in all, want 2", n)
	}
}

func TestTheFallbackName(t *testing.T) {
	for setting, want := range map[string]string{
		"  Example Organization ":     "Example Organization",
		"Example":                     "Example",
		"":                            "MemQL OS",
		"   ":                         "MemQL OS",
		strings.Repeat("a", 80):       strings.Repeat("a", 80),
		strings.Repeat("a", 81):       "MemQL OS",
		" " + strings.Repeat("é", 80): strings.Repeat("é", 80),
	} {
		if got := fallbackName(setting); got != want {
			t.Errorf("%q gives %q, want %q", setting, got, want)
		}
	}
}
