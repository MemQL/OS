package preview_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/preview"
	"github.com/MemQL/OS/interface/view"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

const standIn = "http://localhost:7431"

// serveLive serves the gallery and the live page, with enrol giving the code.
func serveLive(t *testing.T, code string) *httptest.Server {
	t.Helper()
	h := preview.LiveHandler(preview.Options{Kits: preview.SampleKits(), Seed: 1}, preview.LiveOptions{StandIn: standIn},
		func() string { return code })
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func get(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

func post(t *testing.T, url, body string) (*http.Response, []byte) {
	t.Helper()
	res, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, answer
}

func TestSettingsNameTheStandIn(t *testing.T) {
	res, body := get(t, serveLive(t, "c").URL+"/_interface/settings.json")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["identity"] != standIn || got["api"] != "" {
		t.Fatalf("settings %s, want {\"identity\":%q,\"api\":\"\"}", body, standIn)
	}
}

// readView gets the view of the screen from the live routes.
func readView(t *testing.T, base, screen string) (int, view.View) {
	t.Helper()
	res, body := get(t, base+"/_interface/view?screen="+screen)
	var v view.View
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode, v
}

func TestViewFollowsTheChoice(t *testing.T) {
	s := serveLive(t, "c")
	base := s.URL
	var versions []string
	for _, sc := range getState(t, s).Screens {
		if sc.Name == "identity/sign-in" {
			for _, m := range sc.Versions {
				versions = append(versions, m.ID)
			}
		}
	}
	if len(versions) < 3 {
		t.Fatalf("sign-in has %d versions", len(versions))
	}

	status, v := readView(t, base, "identity/sign-in")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if v.Version != versions[0] || v.Look.ID != "quiet" || v.Brand.Name != "Example" || v.Screen != "identity/sign-in" || v.Density != "normal" {
		t.Fatalf("first view: version %s, look %s, brand %q, room %s; want %s, quiet, Example, normal", v.Version, v.Look.ID, v.Brand.Name, v.Density, versions[0])
	}

	choice := `{"screen":"identity/sign-in","version":"` + versions[2] + `","look":"paper","kit":"Harbor","density":"roomy"}`
	if res, body := post(t, base+"/_preview/choose", choice); res.StatusCode != http.StatusNoContent {
		t.Fatalf("choose: status %d: %s", res.StatusCode, body)
	}
	_, v = readView(t, base, "identity/sign-in")
	if v.Version != versions[2] || v.Look.ID != "paper" || v.Brand.Name != "Harbor" || v.Density != "roomy" {
		t.Fatalf("after the choice: version %s, look %s, brand %q, room %s; want %s, paper, Harbor, roomy", v.Version, v.Look.ID, v.Brand.Name, v.Density, versions[2])
	}
	// A choice that names no room is in the room normal.
	choice = `{"screen":"identity/sign-in","version":"` + versions[2] + `","look":"paper","kit":"Harbor"}`
	if res, body := post(t, base+"/_preview/choose", choice); res.StatusCode != http.StatusNoContent {
		t.Fatalf("choose: status %d: %s", res.StatusCode, body)
	}
	if _, v = readView(t, base, "identity/sign-in"); v.Density != "normal" {
		t.Fatalf("a choice with no room: room %s, want normal", v.Density)
	}

	if status, _ := readView(t, base, "identity/none"); status != http.StatusNotFound {
		t.Fatalf("identity/none: status %d, want 404", status)
	}
	for _, bad := range []string{
		`{"screen":"identity/none","version":"` + versions[2] + `","look":"paper","kit":"Harbor"}`,
		`{"screen":"identity/sign-in","version":"nothing","look":"paper","kit":"Harbor"}`,
		`{"screen":"identity/sign-in","version":"` + versions[2] + `","look":"loud","kit":"Harbor"}`,
		`{"screen":"identity/sign-in","version":"` + versions[2] + `","look":"paper","kit":"Nobody"}`,
		`{"screen":"identity/sign-in","version":"` + versions[2] + `","look":"paper","kit":"Harbor","density":"huge"}`,
	} {
		if res, _ := post(t, base+"/_preview/choose", bad); res.StatusCode < 400 {
			t.Errorf("choose %s: status %d, want a refusal", bad, res.StatusCode)
		}
	}
}

func TestLivePagesCarryThePolicy(t *testing.T) {
	base := serveLive(t, "c").URL
	for _, path := range []string{"/live/", "/identity/enroll", "/signed-out"} {
		res, body := get(t, base+path)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", path, res.StatusCode)
			continue
		}
		if got, want := res.Header.Get("Content-Security-Policy"), build.Policy(standIn); got != want {
			t.Errorf("%s: policy %q, want %q", path, got, want)
		}
		if !strings.Contains(string(body), `<script type="module" src="/app.js">`) {
			t.Errorf("%s does not load /app.js", path)
		}
		if string(body) != string(webapp.Page()) {
			t.Errorf("%s is not the page an instance serves", path)
		}
	}
	for _, path := range []string{"/app.js", "/app.css"} {
		if res, body := get(t, base+path); res.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("%s: status %d, %d bytes", path, res.StatusCode, len(body))
		}
	}
}

func TestEnrolGivesAnAddressWithACode(t *testing.T) {
	// The code is escaped as a query escapes it, so the page reads it back exactly.
	for code, written := range map[string]string{"Zm9vYmFy_-x": "Zm9vYmFy_-x", "a+b/c=": "a%2Bb%2Fc%3D"} {
		res, body := post(t, serveLive(t, code).URL+"/_preview/enrol", "")
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status %d", res.StatusCode)
		}
		var got struct {
			Address string `json:"address"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if want := "/identity/enroll#code=" + written; got.Address != want {
			t.Fatalf("address %q, want %q", got.Address, want)
		}
	}
}

// The live page reads the welcome's document as from an instance, with the
// gallery's kits, each by its name, and the look, kit and room of the
// stand-in account, which has chosen none.
func TestLiveServesTheWelcome(t *testing.T) {
	s := serveLive(t, "c")
	res, body := get(t, s.URL+"/_interface/welcome")
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, Content-Type %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var kits []view.OfferedKit
	for _, k := range preview.SampleKits() {
		kits = append(kits, view.OfferedKit{ID: k.Name, Brand: k.Brand, Kit: k.Kit})
	}
	whole := view.NewWelcome(kits, look.Looks(), examples.Kinds())
	whole.Account = &view.WelcomeAccount{Look: look.Looks()[0].ID, Kit: kits[0].ID, Density: "normal"}
	want, err := json.Marshal(whole)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(body)) != string(want) {
		t.Errorf("the document differs\ngot  %.200s\nwant %.200s", body, want)
	}
}

func TestLiveServesTheWelcomeBundle(t *testing.T) {
	s := serveLive(t, "c")
	want, err := build.Bundle("src/welcome/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string][]byte{"/welcome.js": want.JS, "/welcome.css": want.CSS} {
		if res, got := get(t, s.URL+path); res.StatusCode != http.StatusOK || string(got) != string(body) {
			t.Errorf("%s: status %d, %d bytes, want %d", path, res.StatusCode, len(got), len(body))
		}
	}
}

// The view takes a look, a kit, a room and a way as an instance's does: a
// value not on its list is ignored, and the way applies to sign-in only.
func TestLiveViewTakesALook(t *testing.T) {
	s := serveLive(t, "c")
	_, before := readView(t, s.URL, "identity/sign-in")
	signin, _ := examples.ByID("signin")
	split := signin.Ways[2]
	status, v := readView(t, s.URL, "identity/sign-in&look=paper&kit=Harbor&density=roomy&way="+split.ID)
	if status != http.StatusOK || v.Look.ID != "paper" || v.Brand.Name != "Harbor" || v.Density != "roomy" || v.Version != split.Arrangement.ID() {
		t.Errorf("status %d: look %s, brand %s, room %s, version %s", status, v.Look.ID, v.Brand.Name, v.Density, v.Version)
	}
	if _, v := readView(t, s.URL, "identity/sign-in&look=nosuch&kit=Nobody&density=huge&way=nosuch"); !reflect.DeepEqual(v, before) {
		t.Error("values not on their lists changed the view")
	}
	_, out := readView(t, s.URL, "identity/signed-out")
	if _, v := readView(t, s.URL, "identity/signed-out&way="+split.ID); !reflect.DeepEqual(v, out) {
		t.Error("a way changed another screen")
	}
}

// The gallery's page for the welcome is a document of its own, under the
// policy of the page people use, that loads one script and one stylesheet and
// carries none itself. Its script loads the welcome as the page people use
// does, so the welcome it shows is the bundle an instance serves.
func TestLiveServesAPageForTheWelcome(t *testing.T) {
	base := serveLive(t, "c").URL
	res, body := get(t, base+"/welcome/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got, want := res.Header.Get("Content-Security-Policy"), build.Policy(standIn); got != want {
		t.Errorf("policy %q, want %q", got, want)
	}
	doc := string(body)
	for _, part := range []string{`<div id="app">`, `<link rel="stylesheet" href="/welcome-page.css">`, `<script type="module" src="/welcome-page.js">`} {
		if !strings.Contains(doc, part) {
			t.Errorf("the page lacks %s", part)
		}
	}
	if strings.Contains(doc, "style=") || strings.Contains(doc, "<style") || strings.Count(doc, "<script") != 1 {
		t.Error("the page carries a script or a style of its own")
	}
	want, err := build.Bundle("src/preview/welcome.page.ts", false)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string][]byte{"/welcome-page.js": want.JS, "/welcome-page.css": want.CSS} {
		if res, got := get(t, base+path); res.StatusCode != http.StatusOK || len(got) == 0 || string(got) != string(body) {
			t.Errorf("%s: status %d, %d bytes, want %d", path, res.StatusCode, len(got), len(body))
		}
	}
}

// The gallery's first page says where the welcome is.
func TestTheGalleryLinksToTheWelcome(t *testing.T) {
	_, body := get(t, serveLive(t, "c").URL+"/")
	if !strings.Contains(string(body), `<a href="/welcome/">`) {
		t.Error("the gallery does not link to /welcome/")
	}
}
