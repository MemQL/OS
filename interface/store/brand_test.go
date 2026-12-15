package store

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

var (
	harborLight = look.Mode{Background: "#f7f9fc", Text: "#101828", Accent: "#1d4ed8", OnAccent: "#ffffff"}
	harborDark  = look.Mode{Background: "#0b1220", Text: "#e6eaf2", Accent: "#7aa2ff", OnAccent: "#0b1220"}
	harborMark  = []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><path d="M0 0h1v1z"/></svg>`)
)

const harborColours = `"light":{"background":"#f7f9fc","text":"#101828","accent":"#1d4ed8","onAccent":"#ffffff"},` +
	`"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"}`

// brandDoc is a document as Branding writes it.
func brandDoc(name, mediaType string, mark []byte) string {
	doc := `{"name":` + quote(name) + `,` + harborColours
	if mediaType != "" {
		doc += `,"mark":{"mediaType":"` + mediaType + `","data":"` + base64.StdEncoding.EncodeToString(mark) + `"}`
	}
	return doc + "}"
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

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
	if v.Brand.Name != name || v.Brand.Mark != "" {
		t.Errorf("brand %+v, want the name %q and no mark", v.Brand, name)
	}
	if v.Colours.Light != look.Derive(quiet, n.Light, false) || v.Colours.Dark != look.Derive(quiet, n.Dark, true) {
		t.Errorf("the colours are not the neutral ones: %+v", v.Colours)
	}
}

func TestViewCarriesTheBrand(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "image/svg+xml", harborMark)
	v := f.viewOf(nil)
	if v.Brand.Name != "Harbor" || v.Brand.Mark != "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString(harborMark) {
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
		f.brands.docs[primaryAccount] = brandDoc("Harbor", mediaType, []byte{1, 2, 3})
		if v := f.viewOf(nil); v.Brand.Mark != "data:"+mediaType+";base64,AQID" {
			t.Errorf("%s: mark %q", mediaType, v.Brand.Mark)
		}
	}
}

func TestViewWithAHardBrand(t *testing.T) {
	long := strings.Repeat("Harbor ", 28) + "Harb" // 200 characters
	for _, tc := range []struct {
		name     string
		set      func(b *memoryBrands)
		wantName string
		neutral  bool // the neutral colours
		wantMark bool
	}{
		{"a name of 200 characters", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc(long, "", nil) }, string([]rune(long)[:80]), false, false},
		{"a name of 200 characters, not ASCII", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc(strings.Repeat("é", 200), "", nil) }, strings.Repeat("é", 80), false, false},
		{"a name with spaces around it", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc("  Harbor  ", "", nil) }, "Harbor", false, false},
		{"a name of spaces", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc("   ", "", nil) }, testBrandName, false, false},
		{"no name", func(b *memoryBrands) { b.docs[primaryAccount] = `{` + harborColours + `}` }, testBrandName, false, false},
		{"colours that fail the check", func(b *memoryBrands) {
			b.docs[primaryAccount] = `{"name":"Harbor","light":{"background":"#ffffff","text":"#fefefe","accent":"#1d4ed8","onAccent":"#ffffff"},"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"}}`
		}, "Harbor", true, false},
		{"colours that are not colours", func(b *memoryBrands) { b.docs[primaryAccount] = `{"name":"Harbor","light":{"background":"white"}}` }, "Harbor", true, false},
		{"a mark of media type text/html", func(b *memoryBrands) {
			b.docs[primaryAccount] = brandDoc("Harbor", "text/html", []byte("<p>hello</p>"))
		}, "Harbor", false, false},
		{"a mark of media type image/svg", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc("Harbor", "image/svg", harborMark) }, "Harbor", false, false},
		{"a mark with no data", func(b *memoryBrands) { b.docs[primaryAccount] = brandDoc("Harbor", "image/svg+xml", nil) }, "Harbor", false, false},
		{"Branding returns an error", func(b *memoryBrands) { b.err = errors.New("storage unavailable: secret detail") }, testBrandName, true, false},
		{"Branding has no choice", func(b *memoryBrands) {}, testBrandName, true, false},
		{"a document that is not JSON", func(b *memoryBrands) { b.docs[primaryAccount] = "{not json" }, testBrandName, true, false},
		{"a document that is not an object", func(b *memoryBrands) { b.docs[primaryAccount] = `["Harbor"]` }, testBrandName, true, false},
		{"a name of 200 characters with a mark", func(b *memoryBrands) {
			b.docs[primaryAccount] = brandDoc(long, "image/svg+xml", harborMark)
		}, string([]rune(long)[:80]), false, true},
		{"Branding answers an empty document", func(b *memoryBrands) { b.ok = true }, testBrandName, true, false},
		{"a mark that is not base64", func(b *memoryBrands) {
			b.docs[primaryAccount] = `{"name":"Harbor",` + harborColours + `,"mark":{"mediaType":"image/png","data":"%%%"}}`
		}, testBrandName, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.set(f.brands)
			v := f.viewOf(nil)
			if tc.neutral {
				neutralBrand(t, v, tc.wantName)
				return
			}
			if v.Brand.Name != tc.wantName || (v.Brand.Mark != "") != tc.wantMark {
				t.Errorf("brand %+v, want the name %q", v.Brand, tc.wantName)
			}
			quiet, _ := look.ByID("quiet")
			n := look.Neutral()
			isNeutral := v.Colours.Light == look.Derive(quiet, n.Light, false)
			if isNeutral {
				t.Error("the kit's colours were not used")
			}
		})
	}
	// No Branding on the node.
	f := newFixture(t)
	f.s.brands = nil
	neutralBrand(t, f.viewOf(nil), testBrandName)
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
