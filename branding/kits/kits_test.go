package kits

import (
	"bytes"
	"regexp"
	"testing"
)

var hex6 = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

var urlRef = regexp.MustCompile(`url\([^)]*\)`)

var wantIDs = []string{"evergreen", "chartreuse", "lagoon", "ultramarine", "amethyst", "orchid", "onyx", "graphite"}

func TestBuiltinOrderAndNames(t *testing.T) {
	got := Builtin()
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d kits, want %d", len(got), len(wantIDs))
	}
	labels := map[string]bool{}
	for i, k := range got {
		if k.ID != wantIDs[i] {
			t.Errorf("kit %d is %q, want %q", i, k.ID, wantIDs[i])
		}
		if k.Name != "MemQL" {
			t.Errorf("%s: name %q", k.ID, k.Name)
		}
		if k.Label == "" || labels[k.Label] {
			t.Errorf("%s: label %q empty or repeated", k.ID, k.Label)
		}
		labels[k.Label] = true
		if len(k.MarkLight) == 0 || len(k.MarkDark) == 0 {
			t.Errorf("%s: a mark is missing", k.ID)
		}
	}
	if got[0].Label != "Evergreen" {
		t.Errorf("first label %q", got[0].Label)
	}
}

func TestOptionalColours(t *testing.T) {
	for _, k := range Builtin() {
		for name, m := range map[string]Mode{"light": k.Light, "dark": k.Dark} {
			if m.AccentText != "" && !hex6.MatchString(m.AccentText) {
				t.Errorf("%s %s: accentText %q", k.ID, name, m.AccentText)
			}
			if m.Series != nil && len(m.Series) != 3 {
				t.Errorf("%s %s: %d series colours", k.ID, name, len(m.Series))
			}
			for _, c := range m.Series {
				if !hex6.MatchString(c) {
					t.Errorf("%s %s: series colour %q", k.ID, name, c)
				}
			}
		}
	}
}

func TestMarksAreSmallAndPlain(t *testing.T) {
	for _, k := range Builtin() {
		for name, mark := range map[string][]byte{"light": k.MarkLight, "dark": k.MarkDark} {
			if len(mark) >= 4096 {
				t.Errorf("%s %s: %d bytes", k.ID, name, len(mark))
			}
			low := bytes.ToLower(mark)
			for _, bad := range []string{"<script", "href", "style", "http://", "https://", "@import"} {
				// the SVG namespace is the one address a mark may name
				if bad == "http://" {
					low = bytes.ReplaceAll(low, []byte("http://www.w3.org/2000/svg"), nil)
				}
				if bytes.Contains(low, []byte(bad)) {
					t.Errorf("%s %s: holds %q", k.ID, name, bad)
				}
			}
			// a paint may point only at a fragment of the same drawing
			for _, ref := range urlRef.FindAll(low, -1) {
				if !bytes.HasPrefix(ref, []byte("url(#")) {
					t.Errorf("%s %s: external reference %q", k.ID, name, ref)
				}
			}
		}
	}
}

func TestBuiltinReturnsCopies(t *testing.T) {
	a := Builtin()
	a[0].Label = "changed"
	a[0].Light.Accent = "#000000"
	a[0].Light.Series[0] = "#000000"
	a[0].MarkLight[0] = 'X'
	a[1], a[2] = a[2], a[1]
	b := Builtin()
	if b[0].Label != "Evergreen" || b[0].Light.Accent == "#000000" || b[0].Light.Series[0] == "#000000" || b[0].MarkLight[0] == 'X' || b[1].ID != "chartreuse" {
		t.Fatal("a change to one result reached the next call")
	}
}

func TestByID(t *testing.T) {
	for _, id := range wantIDs {
		k, ok := ByID(id)
		if !ok || k.ID != id {
			t.Errorf("ByID(%q) = %q, %v", id, k.ID, ok)
		}
	}
	for _, id := range []string{"", "nope", "Evergreen"} {
		if _, ok := ByID(id); ok {
			t.Errorf("ByID(%q) found a kit", id)
		}
	}
}
