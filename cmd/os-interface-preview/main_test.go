package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	builtin "github.com/MemQL/OS/branding/kits"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/preview"
	"github.com/MemQL/OS/interface/view"
)

func svgAddress(data []byte) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(data)
}

func TestTheGalleryOffersTheBuiltInKitsFirst(t *testing.T) {
	kits, err := galleryKits(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := builtin.Builtin()
	samples := preview.SampleKits()
	if len(kits) != len(want)+len(samples) || len(want) != 7 {
		t.Fatalf("%d kits, want the 7 built-in ones and %d samples", len(kits), len(samples))
	}
	for i, b := range want {
		k := kits[i]
		if k.Name != b.ID {
			t.Errorf("kit %d is %q, want %q", i, k.Name, b.ID)
		}
		wantBrand := view.Brand{Name: b.Name, Kit: b.ID, Label: b.Label, Mark: svgAddress(b.MarkLight), MarkDark: svgAddress(b.MarkDark)}
		if k.Brand != wantBrand {
			t.Errorf("%s: brand %.200v", b.ID, k.Brand)
		}
		mode := func(m builtin.Mode) look.Mode {
			return look.Mode{Background: m.Background, Text: m.Text, Accent: m.Accent, OnAccent: m.OnAccent, AccentText: m.AccentText, Series: m.Series}
		}
		if wantKit := (look.Kit{Light: mode(b.Light), Dark: mode(b.Dark)}); !reflect.DeepEqual(k.Kit, wantKit) || k.Kit.Light.AccentText == "" || len(k.Kit.Dark.Series) == 0 {
			t.Errorf("%s: kit %+v, want %+v with its suggestions", b.ID, k.Kit, wantKit)
		}
	}
	for i, s := range samples {
		if !reflect.DeepEqual(kits[len(want)+i], s) {
			t.Errorf("kit %d is %q, want the sample %q", len(want)+i, kits[len(want)+i].Name, s.Name)
		}
	}
}

func TestKitFilesComeAfter(t *testing.T) {
	dir := t.TempDir()
	write := func(name, kit string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(kit), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	colours := `"light":{"background":"#f7f9fc","text":"#101828","accent":"#1d4ed8","onAccent":"#ffffff"},` +
		`"dark":{"background":"#0b1220","text":"#e6eaf2","accent":"#7aa2ff","onAccent":"#0b1220"}`
	kits, err := galleryKits([]string{write("beacon.json", `{"name":"Beacon",`+colours+`}`)})
	if err != nil {
		t.Fatal(err)
	}
	if last := kits[len(kits)-1]; last.Name != "Beacon" || len(kits) != 7+len(preview.SampleKits())+1 {
		t.Errorf("%d kits, the last %q; want Beacon after the built-in ones and the samples", len(kits), last.Name)
	}
	for _, taken := range []string{"Harbor", "evergreen"} {
		if _, err := galleryKits([]string{write(taken+".json", `{"name":"`+taken+`",`+colours+`}`)}); err == nil || !strings.Contains(err.Error(), "taken") {
			t.Errorf("a kit file named %s: %v, want the name taken", taken, err)
		}
	}
}

// TestTheGalleryShowsAScreenInABuiltInKit chooses each built-in kit by its
// id, as the gallery's ?kit=<id> does, and reads the view the live page draws.
func TestTheGalleryShowsAScreenInABuiltInKit(t *testing.T) {
	kits, err := galleryKits(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(preview.LiveHandler(preview.Options{Kits: kits, Seed: 1}, preview.LiveOptions{StandIn: "http://localhost:7431"}, func() string { return "c" }))
	defer s.Close()
	read := func(method, path, body string) []byte {
		t.Helper()
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 400 {
			t.Fatalf("%s %s: status %d: %s", method, path, res.StatusCode, out)
		}
		return out
	}
	var state struct {
		Screens []struct {
			Name     string `json:"name"`
			Versions []struct {
				ID string `json:"id"`
			} `json:"versions"`
		} `json:"screens"`
		Kits []struct {
			Name  string     `json:"name"`
			Brand view.Brand `json:"brand"`
		} `json:"kits"`
	}
	if err := json.Unmarshal(read("GET", "/_preview/state", ""), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Kits) != len(kits) || state.Kits[0].Name != "evergreen" || state.Kits[0].Brand.MarkDark == "" {
		t.Fatalf("the gallery's kits start %+v", state.Kits[0])
	}
	version := state.Screens[0].Versions[0].ID
	for _, b := range builtin.Builtin() {
		read("POST", "/_preview/choose", `{"screen":"`+state.Screens[0].Name+`","version":"`+version+`","look":"quiet","kit":"`+b.ID+`"}`)
		var v view.View
		if err := json.Unmarshal(read("GET", "/_interface/view?screen="+state.Screens[0].Name, ""), &v); err != nil {
			t.Fatal(err)
		}
		if v.Brand.Kit != b.ID || v.Brand.Label != b.Label || v.Brand.MarkDark != svgAddress(b.MarkDark) {
			t.Errorf("kit %s: the view wears %s (%s)", b.ID, v.Brand.Kit, v.Brand.Label)
		}
	}
}
