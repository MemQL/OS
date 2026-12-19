package preview_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/preview"
	"github.com/MemQL/OS/interface/view"
	"github.com/MemQL/OS/interface/web/app/build"
)

func TestSampleKitsPass(t *testing.T) {
	kits := preview.SampleKits()
	var names []string
	for _, k := range kits {
		names = append(names, k.Name)
		if err := k.Kit.Check(); err != nil {
			t.Errorf("%s: %v", k.Name, err)
		}
		if k.Brand.Mark != "" {
			t.Errorf("%s has a mark", k.Name)
		}
	}
	if want := []string{"Neutral", "Harbor", "Ember"}; !slices.Equal(names, want) {
		t.Fatalf("kits %v, want %v", names, want)
	}
}

func TestReadKit(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	good := write("good.json", `{"name": "Shore",
	  "light": {"background": "#FFFFFF", "text": "#171717", "accent": "#1D4ED8", "onAccent": "#FFFFFF"},
	  "dark": {"background": "#171717", "text": "#F5F5F5", "accent": "#7AA2FF", "onAccent": "#171717"}}`)
	k, err := preview.ReadKit(good)
	if err != nil {
		t.Fatalf("ReadKit: %v", err)
	}
	if k.Name != "Shore" || k.Brand.Name != "Shore" || k.Kit.Light.Accent != "#1D4ED8" || k.Kit.Dark.Accent != "#7AA2FF" {
		t.Fatalf("read %+v", k)
	}

	grey := write("grey.json", `{"name": "Grey",
	  "light": {"background": "#FFFFFF", "text": "#777777", "accent": "#1D4ED8", "onAccent": "#FFFFFF"},
	  "dark": {"background": "#171717", "text": "#F5F5F5", "accent": "#7AA2FF", "onAccent": "#171717"}}`)
	if _, err := preview.ReadKit(grey); err == nil || !strings.Contains(err.Error(), grey) {
		t.Fatalf("ReadKit of a failing kit: %v, want an error naming %s", err, grey)
	}
}

// state is what GET /_preview/state answers.
type state struct {
	Screens []struct {
		Name     string          `json:"name"`
		Contents json.RawMessage `json:"contents"`
		Versions []generate.Made `json:"versions"`
	} `json:"screens"`
	Looks []view.LookValues `json:"looks"`
	Kits  []struct {
		Name    string                  `json:"name"`
		Brand   view.Brand              `json:"brand"`
		Colours map[string]view.Colours `json:"colours"`
	} `json:"kits"`
	Examples []examples.Kind `json:"examples"`
}

func serve(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(preview.Handler(preview.Options{Kits: preview.SampleKits(), Seed: 1}))
	t.Cleanup(s.Close)
	return s
}

func getState(t *testing.T, s *httptest.Server) state {
	t.Helper()
	res, err := http.Get(s.URL + "/_preview/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("state: status %d", res.StatusCode)
	}
	var st state
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStateHasEveryStarterForEveryScreen(t *testing.T) {
	st := getState(t, serve(t))
	var names []string
	for _, sc := range st.Screens {
		names = append(names, sc.Name)
		if len(sc.Versions) != 8 {
			t.Errorf("%s: %d versions, want 8", sc.Name, len(sc.Versions))
		}
		if len(sc.Contents) == 0 {
			t.Errorf("%s: no contents", sc.Name)
		}
	}
	if want := []string{"identity/sign-in", "identity/add-passkey", "identity/signed-out", "identity/email-sign-in", "os/home", "os/screens", "os/sandbox", "os/look", "deployables/sites"}; !slices.Equal(names, want) {
		t.Fatalf("screens %v, want %v", names, want)
	}
	if len(st.Looks) != 16 {
		t.Fatalf("%d looks, want 16", len(st.Looks))
	}
	if len(st.Kits) != 3 {
		t.Fatalf("%d kits, want 3", len(st.Kits))
	}
	for _, k := range st.Kits {
		for _, l := range []string{"quiet", "tidy", "square", "grouped", "paper", "tonal", "soft", "glass", "bold", "playful", "raised", "swiss", "terminal", "editorial", "blueprint", "sketch"} {
			if c, ok := k.Colours[l]; !ok || c.Light.Background == "" || c.Dark.Background == "" {
				t.Errorf("kit %s has no colours for %s", k.Name, l)
			}
		}
	}
}

func TestStateHasTheExamples(t *testing.T) {
	got := getState(t, serve(t)).Examples
	want := examples.All()
	if len(got) != len(want) {
		t.Fatalf("%d kinds of example, want %d", len(got), len(want))
	}
	for i, k := range want {
		if got[i].ID != k.ID || len(got[i].Ways) != len(k.Ways) || got[i].State.Step != k.State.Step {
			t.Errorf("example %d is %s with %d ways at %q; want %s with %d at %q",
				i, got[i].ID, len(got[i].Ways), got[i].State.Step, k.ID, len(k.Ways), k.State.Step)
		}
	}
}

func more(t *testing.T, s *httptest.Server, body string) (int, []generate.Made) {
	t.Helper()
	res, err := http.Post(s.URL+"/_preview/more", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, res.Body)
		return res.StatusCode, nil
	}
	var got struct {
		Versions []generate.Made `json:"versions"`
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, got.Versions
}

func TestMoreAddsDistinctVersions(t *testing.T) {
	s := serve(t)
	for call := range 2 {
		status, made := more(t, s, `{"screen":"identity/sign-in","count":4}`)
		if status != http.StatusOK || len(made) != 4 {
			t.Fatalf("call %d: status %d, %d versions, want 200 and 4", call+1, status, len(made))
		}
	}
	var signIn []generate.Made
	for _, sc := range getState(t, s).Screens {
		if sc.Name == "identity/sign-in" {
			signIn = sc.Versions
		}
	}
	if len(signIn) != 16 {
		t.Fatalf("sign-in lists %d versions, want 16", len(signIn))
	}
	seen := map[string]bool{}
	for _, m := range signIn {
		if seen[m.ID] {
			t.Fatalf("id %s is listed twice", m.ID)
		}
		seen[m.ID] = true
	}

	for body, want := range map[string]int{
		`{"screen":"identity/sign-in","count":0}`:  http.StatusBadRequest,
		`{"screen":"identity/sign-in","count":13}`: http.StatusBadRequest,
		`{"screen":"identity/nowhere","count":4}`:  http.StatusNotFound,
	} {
		if status, _ := more(t, s, body); status != want {
			t.Errorf("%s: status %d, want %d", body, status, want)
		}
	}
}

func TestPageIsServedWithThePolicy(t *testing.T) {
	res, err := http.Get(serve(t).URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != build.Policy() {
		t.Fatalf("policy %q, want %q", got, build.Policy())
	}
}

func TestPreviewBundleBuilds(t *testing.T) {
	res, err := http.Get(serve(t).URL + "/preview.js")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("status %d, %d bytes", res.StatusCode, len(body))
	}
}

// The gallery serves each look's skin where the page asks for it, so its
// drawings wear their skins.
func TestTheGalleryServesTheSkins(t *testing.T) {
	s := serve(t)
	want, err := build.Skin(os.DirFS(build.Dir()), "tidy", true)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(s.URL + "/skin/tidy.css")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != string(want) || res.Header.Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("/skin/tidy.css: status %d, %q, %d bytes; want %d", res.StatusCode, res.Header.Get("Content-Type"), len(body), len(want))
	}
	for _, path := range []string{"/skin/quiet.css", "/skin/nope.css", "/skin/..%2Fapp.css", "/skin/a.b.css"} {
		res, err := http.Get(s.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, res.StatusCode)
		}
	}
}
