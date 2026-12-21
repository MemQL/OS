package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

var asksGzip = map[string]string{"Accept-Encoding": "gzip, deflate, br"}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// offeredOf is the kits of the primary account as the welcome offers them.
func offeredOf(f *fixture) []view.OfferedKit {
	var out []view.OfferedKit
	for _, k := range f.s.kitsOf(f.t.Context(), primaryAccount) {
		out = append(out, view.OfferedKit{ID: k.id, Brand: k.brand, Kit: k.kit})
	}
	return out
}

func TestWelcomeRoute(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	a := ask(t, h, http.MethodGet, "/_interface/welcome", nil)
	if a.status != http.StatusOK {
		t.Fatalf("status %d %s", a.status, a.body)
	}
	for key, want := range map[string]string{
		"Content-Type": "application/json", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
		"Vary": "Accept-Encoding", "Content-Encoding": "",
	} {
		if got := a.header.Get(key); got != want {
			t.Errorf("%s %q, want %q", key, got, want)
		}
	}
	whole := view.NewWelcome(offeredOf(f), look.Looks(), examples.Kinds())
	whole.Account = &view.WelcomeAccount{Look: look.Looks()[0].ID, Kit: "evergreen", Density: "normal"}
	want, err := json.Marshal(whole)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.body, want) {
		t.Errorf("the document differs\ngot  %.200s\nwant %.200s", a.body, want)
	}
	var w view.Welcome
	if err := json.Unmarshal(a.body, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Kits) != 8 || w.Kits[0].ID != "evergreen" || w.Brand != "MemQL" || len(w.Looks) != len(look.Looks()) {
		t.Errorf("%d kits, the first %+v, brand %q, %d looks", len(w.Kits), w.Kits[0], w.Brand, len(w.Looks))
	}
	t.Logf("the welcome with the eight built-in kits and %d looks: %d bytes, %d gzipped",
		len(w.Looks), len(a.body), len(ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip).body))
	if head := ask(t, h, http.MethodHead, "/_interface/welcome", nil); head.status != http.StatusOK || len(head.body) != 0 {
		t.Errorf("HEAD: status %d, %d bytes", head.status, len(head.body))
	}
	for _, target := range []string{"/_interface/welcome?", "/_interface/welcome?kit=evergreen", "/_interface/welcome?x", "/_interface/welcome?;"} {
		a := ask(t, h, http.MethodGet, target, nil)
		if a.status != http.StatusBadRequest {
			t.Errorf("%s: status %d", target, a.status)
		}
		noStore(t, target, a)
	}
	if a := ask(t, h, http.MethodGet, "/_interface/welcome/", nil); a.status != http.StatusNotFound {
		t.Errorf("/_interface/welcome/: status %d", a.status)
	}
}

// The welcome's document offers counters and charts after the list: its
// contents, its sample data, and its four ways, each with its traits.
func TestTheWelcomeListsFiguresWithItsTraits(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	var w view.Welcome
	if err := json.Unmarshal(ask(t, h, http.MethodGet, "/_interface/welcome", nil).body, &w); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, k := range w.Kinds {
		ids = append(ids, k.ID)
	}
	if !slices.Equal(ids, []string{"signin", "form", "detail", "list", "figures"}) {
		t.Fatalf("the welcome offers %v", ids)
	}
	k := w.Kinds[4]
	if k.Name != "Counters and charts" || k.Group != "numbers" || k.Room != "" || k.Contents.Screen != "example/figures" || len(k.State.Pieces["figures"]) == 0 {
		t.Errorf("figures in the welcome: %q, group %q, room %q, screen %q, %d bytes of data", k.Name, k.Group, k.Room, k.Contents.Screen, len(k.State.Pieces["figures"]))
	}
	var ways []string
	for _, way := range k.Ways {
		ways = append(ways, way.ID)
		if !slices.Contains(way.Traits, "figures="+way.ID) {
			t.Errorf("the way %s has the traits %q", way.ID, way.Traits)
		}
	}
	if !slices.Equal(ways, []string{"tiles", "hero", "grid", "table"}) {
		t.Errorf("figures' ways %v", ways)
	}
}

// The welcome's document names the primary account's look, kit and room, as
// a person with none of their own gets them: its look and room as they
// stand, the default ones when it has chosen none, and its default kit.
func TestTheWelcomeNamesTheAccountsLookKitAndRoom(t *testing.T) {
	for _, c := range []struct {
		name string
		row  map[string]any
		want view.WelcomeAccount
	}{
		{"none chosen", nil, view.WelcomeAccount{Look: look.Looks()[0].ID, Kit: "evergreen", Density: "normal"}},
		{"chosen", map[string]any{"accountId": primaryAccount, "look": "paper", "draw": "plain", "density": "roomy", "firstSetBy": owner, "setBy": owner},
			view.WelcomeAccount{Look: "paper", Kit: "evergreen", Density: "roomy"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h := shellOf(t, webapp.Source())
			f.brands.docs[primaryAccount] = builtinDoc(t)
			if c.row != nil {
				f.rows.put(appearanceConcept, appearanceRowID(primaryAccount), c.row)
			}
			a := ask(t, h, http.MethodGet, "/_interface/welcome", nil)
			var w view.Welcome
			if err := json.Unmarshal(a.body, &w); err != nil {
				t.Fatal(err)
			}
			if w.Account == nil || *w.Account != c.want {
				t.Errorf("the account's part %+v, want %+v", w.Account, c.want)
			}
		})
	}
}

// The welcome's document is where every screen of the page takes the looks'
// names (Your look and Screens alike): each look of the instance is in it,
// in order, with a name and a label to show.
func TestTheWelcomeNamesEveryLook(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	var w view.Welcome
	if err := json.Unmarshal(ask(t, h, http.MethodGet, "/_interface/welcome", nil).body, &w); err != nil {
		t.Fatal(err)
	}
	looks := look.Looks()
	if len(w.Looks) != len(looks) {
		t.Fatalf("the welcome lists %d looks, the instance has %d", len(w.Looks), len(looks))
	}
	for i, l := range looks {
		if got := w.Looks[i]; got.ID != l.ID || strings.TrimSpace(got.Name) == "" || strings.TrimSpace(got.Label) == "" {
			t.Errorf("look %d, %s: the welcome has %q named %q, labelled %q", i, l.ID, got.ID, got.Name, got.Label)
		}
	}
}

// With no Branding the welcome offers the neutral kit with the node's name.
func TestWelcomeWithTheNeutralKit(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.s.brands = nil
	var w view.Welcome
	if err := json.Unmarshal(ask(t, h, http.MethodGet, "/_interface/welcome", nil).body, &w); err != nil {
		t.Fatal(err)
	}
	if w.Brand != testBrandName || len(w.Kits) != 1 || w.Kits[0] != (view.WelcomeKit{ID: "neutral", Name: testBrandName}) {
		t.Errorf("brand %q, kits %+v", w.Brand, w.Kits)
	}
}

// signInView is the view the route answers for the query.
func signInView(t *testing.T, h http.Handler, query string) []byte {
	t.Helper()
	a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/sign-in"+query, nil)
	if a.status != http.StatusOK {
		t.Fatalf("%s: status %d %s", query, a.status, a.body)
	}
	return a.body
}

func decodeView(t *testing.T, body []byte) view.View {
	t.Helper()
	var v view.View
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheViewTakesALook(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	today := signInView(t, h, "")
	v0 := decodeView(t, today)
	public, err := f.s.PublicView(t.Context(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := json.Marshal(public); !bytes.Equal(today, want) {
		t.Fatal("with no parameter the view is not today's")
	}

	// Each parameter applied.
	other := look.Looks()[len(look.Looks())-1]
	if other.ID == v0.Look.ID {
		t.Fatal("the last look is the one worn")
	}
	if v := decodeView(t, signInView(t, h, "&look="+other.ID)); v.Look.ID != other.ID || v.Version != v0.Version || v.Brand != v0.Brand {
		t.Errorf("look: %s, version %s, brand %+v", v.Look.ID, v.Version, v.Brand)
	}
	kits := f.s.kitsOf(t.Context(), primaryAccount)
	second := kits[1]
	if v := decodeView(t, signInView(t, h, "&kit="+second.id)); v.Brand != second.brand || v.Look.ID != v0.Look.ID ||
		v.Colours.Light != look.Derive(mustLook(t, v0.Look.ID), second.kit.Light, false) {
		t.Errorf("kit: brand %+v, want %+v", v.Brand, second.brand)
	}
	if v := decodeView(t, signInView(t, h, "&density=roomy")); v.Density != "roomy" || v0.Density == "roomy" {
		t.Errorf("density: %s", v.Density)
	}
	signin, _ := examples.ByID("signin")
	for _, way := range signin.Ways {
		v := decodeView(t, signInView(t, h, "&way="+way.ID))
		if v.Version != way.Arrangement.ID() {
			t.Errorf("way %s: version %s, want %s", way.ID, v.Version, way.Arrangement.ID())
		}
	}
	all := decodeView(t, signInView(t, h, "&look="+other.ID+"&kit="+second.id+"&density=compact&way="+signin.Ways[2].ID))
	if all.Look.ID != other.ID || all.Brand != second.brand || all.Density != "compact" || all.Version != signin.Ways[2].Arrangement.ID() {
		t.Errorf("all four: look %s, kit %s, density %s, version %s", all.Look.ID, all.Brand.Kit, all.Density, all.Version)
	}

	// A value not on its list is ignored: the answer is the one without it.
	for _, query := range []string{"&look=nosuch", "&look=", "&kit=nosuch", "&kit=", "&density=airy", "&density=", "&way=nosuch", "&way=", "&look=Quiet"} {
		if got := signInView(t, h, query); !bytes.Equal(got, today) {
			t.Errorf("%s: the view is not the one without it", query)
		}
	}
	withLook := signInView(t, h, "&look="+other.ID)
	if got := signInView(t, h, "&look="+other.ID+"&kit=nosuch&way=nosuch&density=airy"); !bytes.Equal(got, withLook) {
		t.Error("unknown values beside a known look change the view")
	}

	// way applies to the sign-in screen only.
	out := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/signed-out", nil)
	outWay := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/signed-out&way="+signin.Ways[2].ID, nil)
	if out.status != http.StatusOK || !bytes.Equal(out.body, outWay.body) {
		t.Errorf("way on another screen: status %d, the same view %v", outWay.status, bytes.Equal(out.body, outWay.body))
	}
	// look, kit and density apply to every screen before sign-in.
	if v := decodeView(t, ask(t, h, http.MethodGet, "/_interface/view?screen=identity/signed-out&look="+other.ID+"&kit="+second.id+"&density=roomy", nil).body); v.Look.ID != other.ID || v.Brand != second.brand || v.Density != "roomy" {
		t.Errorf("signed-out: look %s, kit %s, density %s", v.Look.ID, v.Brand.Kit, v.Density)
	}

	// Any other key, or a key given twice, is refused.
	for _, query := range []string{"&look=" + other.ID + "&look=" + other.ID, "&kit=a&kit=b", "&density=roomy&density=roomy", "&way=split&way=split", "&mode=dark", "&Look=quiet", "&colour=x"} {
		if a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/sign-in"+query, nil); a.status != http.StatusBadRequest {
			t.Errorf("%s: status %d", query, a.status)
		}
	}
	// Without a screen, the parameters are refused as before.
	if a := ask(t, h, http.MethodGet, "/_interface/view?look="+other.ID, nil); a.status != http.StatusBadRequest {
		t.Errorf("a look and no screen: status %d", a.status)
	}
}

func mustLook(t *testing.T, id string) look.Look {
	t.Helper()
	l, ok := look.ByID(id)
	if !ok {
		t.Fatalf("no look %s", id)
	}
	return l
}

// A way whose arrangement does not pass the screen's check falls back to
// the version shown today.
func TestAWayThatDoesNotFitFallsBack(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	signed, _ := examples.ByID("signin")
	// The signed-out screen has another shape: a sign-in way does not fit it.
	f.s.screens = func(name string) (catalogue.Entry, bool) {
		if name == "identity/sign-in" {
			e, _ := catalogue.Screen("identity/signed-out")
			e.Contents.Screen = "identity/sign-in"
			return e, true
		}
		return catalogue.Screen(name)
	}
	moved := signInView(t, h, "")
	if got := signInView(t, h, "&way="+signed.Ways[2].ID); !bytes.Equal(got, moved) {
		t.Error("a way that does not fit changed the view")
	}
}

// Each built file and each document, with and without gzip.
func TestAnswersAreGzippedWhenAsked(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	built := map[string][]byte{}
	for _, b := range build.Bundles() {
		out, err := build.BundleFrom(webapp.Source(), b.Entry, true)
		if err != nil {
			t.Fatal(err)
		}
		built["/"+b.Name+".js"], built["/"+b.Name+".css"] = out.JS, out.CSS
	}
	tidy, err := build.Skin(webapp.Source(), "tidy", true)
	if err != nil {
		t.Fatal(err)
	}
	built["/skin/tidy.css"] = tidy
	for path, want := range built {
		plain := ask(t, h, http.MethodGet, path, nil)
		zipped := ask(t, h, http.MethodGet, path, asksGzip)
		if path == "/statistics.css" || path == "/workspace.css" || path == "/guide.css" || path == "/directory.css" || path == "/actions.css" || path == "/generated.css" || path == "/ownership.css" {
			// These modules ship JavaScript only. Neither encoding
			// may publish a stylesheet for them.
			if len(want) != 0 || plain.status != http.StatusNotFound || zipped.status != http.StatusNotFound {
				t.Fatalf("%s: %d bytes, status %d and %d", path, len(want), plain.status, zipped.status)
			}
			noStore(t, path, plain)
			noStore(t, path, zipped)
			continue
		}
		if plain.status != http.StatusOK || zipped.status != http.StatusOK {
			t.Fatalf("%s: status %d and %d", path, plain.status, zipped.status)
		}
		if !bytes.Equal(plain.body, want) || plain.header.Get("Content-Encoding") != "" {
			t.Errorf("%s without gzip: %d bytes, Content-Encoding %q", path, len(plain.body), plain.header.Get("Content-Encoding"))
		}
		for _, a := range []answer{plain, zipped} {
			if a.header.Get("Vary") != "Accept-Encoding" {
				t.Errorf("%s: Vary %q", path, a.header.Get("Vary"))
			}
			if a.header.Get("Content-Length") != strconv.Itoa(len(a.body)) {
				t.Errorf("%s: Content-Length %q for %d bytes", path, a.header.Get("Content-Length"), len(a.body))
			}
		}
		plainTag, zippedTag := plain.header.Get("ETag"), zipped.header.Get("ETag")
		// A file under 1024 bytes is sent as it is, even when gzip is asked.
		if len(want) < smallest {
			if zipped.header.Get("Content-Encoding") != "" || !bytes.Equal(zipped.body, want) || zippedTag != plainTag {
				t.Errorf("%s (%d bytes) with gzip: Content-Encoding %q, tag %q, want the plain form", path, len(want), zipped.header.Get("Content-Encoding"), zippedTag)
			}
			continue
		}
		if zipped.header.Get("Content-Encoding") != "gzip" || !bytes.Equal(gunzip(t, zipped.body), want) {
			t.Errorf("%s with gzip: Content-Encoding %q", path, zipped.header.Get("Content-Encoding"))
		}
		if plainTag == "" || zippedTag == "" || plainTag == zippedTag {
			t.Errorf("%s: tags %q and %q", path, plainTag, zippedTag)
		}
		for _, c := range []struct {
			tag    string
			header map[string]string
		}{{plainTag, nil}, {zippedTag, asksGzip}} {
			header := map[string]string{"If-None-Match": c.tag}
			for k, v := range c.header {
				header[k] = v
			}
			if a := ask(t, h, http.MethodGet, path, header); a.status != http.StatusNotModified || len(a.body) != 0 ||
				a.header.Get("ETag") != c.tag || a.header.Get("Vary") != "Accept-Encoding" {
				t.Errorf("%s with the tag %s: status %d, ETag %q, Vary %q", path, c.tag, a.status, a.header.Get("ETag"), a.header.Get("Vary"))
			}
		}
		// The other form's tag names another body.
		if a := ask(t, h, http.MethodGet, path, map[string]string{"If-None-Match": plainTag, "Accept-Encoding": "gzip"}); a.status != http.StatusOK {
			t.Errorf("%s with gzip and the plain tag: status %d", path, a.status)
		}
	}
	for _, target := range []string{"/_interface/welcome", "/_interface/view?screen=identity/sign-in", "/_interface/view?screen=identity/sign-in&density=roomy"} {
		plain := ask(t, h, http.MethodGet, target, nil)
		zipped := ask(t, h, http.MethodGet, target, asksGzip)
		if plain.status != http.StatusOK || zipped.status != http.StatusOK {
			t.Fatalf("%s: status %d and %d", target, plain.status, zipped.status)
		}
		if plain.header.Get("Content-Encoding") != "" || zipped.header.Get("Content-Encoding") != "gzip" ||
			!bytes.Equal(gunzip(t, zipped.body), plain.body) || len(zipped.body) >= len(plain.body) {
			t.Errorf("%s: Content-Encoding %q and %q, %d and %d bytes", target, plain.header.Get("Content-Encoding"), zipped.header.Get("Content-Encoding"), len(plain.body), len(zipped.body))
		}
		for _, a := range []answer{plain, zipped} {
			if a.header.Get("Vary") != "Accept-Encoding" || a.header.Get("Cache-Control") != "no-store" || a.header.Get("Content-Type") != "application/json" {
				t.Errorf("%s: Vary %q, Cache-Control %q, Content-Type %q", target, a.header.Get("Vary"), a.header.Get("Cache-Control"), a.header.Get("Content-Type"))
			}
			if a.header.Get("Content-Length") != strconv.Itoa(len(a.body)) {
				t.Errorf("%s: Content-Length %q for %d bytes", target, a.header.Get("Content-Length"), len(a.body))
			}
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"": false, "gzip": true, "GZIP": true, "deflate, gzip": true, "gzip;q=1.0, br": true, "gzip; q=0.5": true,
		"gzip;q=0": false, "gzip;q=0.000": false, "identity": false, "br, deflate": false, "x-gzip": false, "gzipped": false, "*": false,
		// Named twice, the highest weight wins.
		"gzip;q=0, gzip": true, "gzip, gzip;q=0": true, "gzip;q=0, gzip;q=0.0": false,
	} {
		if got := acceptsGzip([]string{header}); got != want {
			t.Errorf("Accept-Encoding %q: %v, want %v", header, got, want)
		}
	}
	// Every line of the header is read.
	for _, c := range []struct {
		lines []string
		want  bool
	}{
		{nil, false}, {[]string{"br", "gzip"}, true}, {[]string{"gzip;q=0", "gzip;q=0.5"}, true},
		{[]string{"gzip;q=0.5", "gzip;q=0"}, true}, {[]string{"deflate", "br"}, false},
	} {
		if got := acceptsGzip(c.lines); got != c.want {
			t.Errorf("Accept-Encoding lines %q: %v, want %v", c.lines, got, c.want)
		}
	}
}

// Two Accept-Encoding lines reach the handler as two lines: the second names gzip.
func TestEveryAcceptEncodingLineIsRead(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	req := httptest.NewRequest(http.MethodGet, "/_interface/welcome", nil)
	req.Host = "os.example.test"
	req.Header.Add("Accept-Encoding", "br")
	req.Header.Add("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("status %d, Content-Encoding %q", w.Code, w.Header().Get("Content-Encoding"))
	}
}

// Every answer of the host says it varies by Accept-Encoding, a refusal too.
func TestErrorAnswersVaryByEncoding(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	for target, status := range map[string]int{
		"/_interface/view":                      http.StatusBadRequest,
		"/_interface/welcome?x":                 http.StatusBadRequest,
		"/_interface/view?screen=os/home":       http.StatusNotFound,
		"/nosuch":                               http.StatusNotFound,
		"/skin/nosuch.css":                      http.StatusNotFound,
		"/_interface/view?screen=x&kit=a&kit=b": http.StatusBadRequest,
	} {
		a := ask(t, h, http.MethodGet, target, asksGzip)
		if a.status != status || a.header.Get("Vary") != "Accept-Encoding" {
			t.Errorf("%s: status %d (want %d), Vary %q", target, a.status, status, a.header.Get("Vary"))
		}
	}
	_, broken := shellOf(t, fstest.MapFS{"src/main.ts": {Data: []byte("const = ;\n")}})
	if a := ask(t, broken, http.MethodGet, "/app.js", nil); a.status != http.StatusInternalServerError || a.header.Get("Vary") != "Accept-Encoding" {
		t.Errorf("a bundle that failed: status %d, Vary %q", a.status, a.header.Get("Vary"))
	}
}

// HEAD and GET agree on every header, Content-Length included, for each
// form of a built file and of the welcome's document.
func TestHeadAndGetAgree(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	for _, target := range []string{"/app.js", "/app.css", "/welcome.js", "/skin/tidy.css", "/_interface/welcome", "/_interface/view?screen=identity/sign-in"} {
		for _, header := range []map[string]string{nil, asksGzip} {
			get, head := ask(t, h, http.MethodGet, target, header), ask(t, h, http.MethodHead, target, header)
			if head.status != get.status || len(head.body) != 0 {
				t.Errorf("HEAD %s %v: status %d, %d bytes", target, header, head.status, len(head.body))
			}
			for _, key := range []string{"Content-Type", "Content-Encoding", "ETag", "Vary", "Cache-Control"} {
				if head.header.Get(key) != get.header.Get(key) {
					t.Errorf("HEAD %s %v: %s %q, GET %q", target, header, key, head.header.Get(key), get.header.Get(key))
				}
			}
			if get.header.Get("Content-Length") != strconv.Itoa(len(get.body)) {
				t.Errorf("GET %s %v: Content-Length %q for %d bytes", target, header, get.header.Get("Content-Length"), len(get.body))
			}
			// A view gzipped for a HEAD is not compressed only to be thrown away: it has no length.
			zippedView := header != nil && strings.HasPrefix(target, "/_interface/view") && get.header.Get("Content-Encoding") == "gzip"
			want := get.header.Get("Content-Length")
			if zippedView {
				want = ""
			}
			if head.header.Get("Content-Length") != want {
				t.Errorf("HEAD %s %v: Content-Length %q, want %q", target, header, head.header.Get("Content-Length"), want)
			}
		}
	}
}

// The welcome's document is kept as long as the kit list it was made from,
// and never longer: a change of Branding shows once the kept list lapses,
// and a document made from a failed read is not kept.
func TestTheWelcomeIsKeptWithItsKits(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	kitsIn := func() []string {
		t.Helper()
		var w view.Welcome
		if err := json.Unmarshal(ask(t, h, http.MethodGet, "/_interface/welcome", nil).body, &w); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, k := range w.Kits {
			ids = append(ids, k.ID)
		}
		return ids
	}
	first := kitsIn()
	if len(first) != 8 {
		t.Fatalf("kits %q", first)
	}
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "", nil)
	if got := kitsIn(); !slices.Equal(got, first) {
		t.Errorf("within ten seconds the document changed: %q", got)
	}
	f.clock = f.clock.Add(kitsKept)
	if got := kitsIn(); !slices.Equal(got, []string{"harbor"}) {
		t.Errorf("after the list lapsed: %q, want harbor alone", got)
	}
	// A failed read gives the neutral kit and keeps nothing.
	f.clock = f.clock.Add(kitsKept)
	f.brands.err = errors.New("branding is down")
	if got := kitsIn(); !slices.Equal(got, []string{"neutral"}) {
		t.Errorf("with Branding failing: %q", got)
	}
	f.brands.err = nil
	f.clock = f.clock.Add(failedKept)
	if got := kitsIn(); !slices.Equal(got, []string{"harbor"}) {
		t.Errorf("once Branding answers again, within two seconds: %q", got)
	}
}

// A kept welcome whose list lapsed and was replaced by a failed read is
// dropped: what follows the failure is made from the next read.
func TestAFailureDropsTheKeptWelcome(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip)
	f.clock = f.clock.Add(kitsKept)
	f.brands.err = errors.New("branding is down")
	ask(t, h, http.MethodGet, "/_interface/welcome", nil)
	f.s.kits.mu.Lock()
	held := f.s.kits.byID[primaryAccount]
	f.s.kits.mu.Unlock()
	if held.welcome != nil || held.list[0].id != "neutral" {
		t.Errorf("after the failure the entry is %+v", held)
	}
	f.brands.err = nil
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "", nil)
	f.clock = f.clock.Add(failedKept)
	var w view.Welcome
	if err := json.Unmarshal(ask(t, h, http.MethodGet, "/_interface/welcome", nil).body, &w); err != nil || len(w.Kits) != 1 || w.Kits[0].ID != "harbor" {
		t.Errorf("after recovery: %+v", w.Kits)
	}
}

// While Branding fails nothing is kept, and a welcome is compressed only for
// a GET that accepts gzip: never for a HEAD or a plain GET.
func TestAnUnkeptWelcomeIsCompressedOnlyWhenAsked(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.err = errors.New("branding is down")
	before := compressions.Load()
	for range 5 {
		ask(t, h, http.MethodGet, "/_interface/welcome", nil)
		ask(t, h, http.MethodHead, "/_interface/welcome", nil)
		ask(t, h, http.MethodHead, "/_interface/welcome", asksGzip)
	}
	if n := compressions.Load() - before; n != 0 {
		t.Errorf("%d compressions for HEADs and plain GETs", n)
	}
	plain := ask(t, h, http.MethodGet, "/_interface/welcome", nil)
	zipped := ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip)
	if zipped.header.Get("Content-Encoding") != "gzip" || !bytes.Equal(gunzip(t, zipped.body), plain.body) {
		t.Errorf("GET with gzip: Content-Encoding %q", zipped.header.Get("Content-Encoding"))
	}
	if n := compressions.Load() - before; n != 1 {
		t.Errorf("%d compressions for one GET with gzip", n)
	}
}

// A kept welcome is compressed once, on the first GET that accepts gzip,
// never for a HEAD.
func TestAKeptWelcomeIsCompressedOnce(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	before := compressions.Load()
	ask(t, h, http.MethodGet, "/_interface/welcome", nil)
	ask(t, h, http.MethodHead, "/_interface/welcome", asksGzip)
	if n := compressions.Load() - before; n != 0 {
		t.Errorf("%d compressions before a GET with gzip", n)
	}
	first := ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip)
	second := ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip)
	if n := compressions.Load() - before; n != 1 || !bytes.Equal(first.body, second.body) {
		t.Errorf("%d compressions for two GETs with gzip", n)
	}
	if head := ask(t, h, http.MethodHead, "/_interface/welcome", asksGzip); head.header.Get("Content-Length") != strconv.Itoa(len(first.body)) {
		t.Errorf("HEAD once compressed: Content-Length %q, want %d", head.header.Get("Content-Length"), len(first.body))
	}
}

// At a refill, concurrent asks of the welcome build it once.
func TestConcurrentAsksBuildTheWelcomeOnce(t *testing.T) {
	f, _ := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.s.kitsOf(t.Context(), primaryAccount)
	before := welcomeBuilds.Load()
	var wg sync.WaitGroup
	bodies := make([][]byte, 16)
	for i := range bodies {
		wg.Go(func() {
			d, err := f.s.PublicWelcome(t.Context())
			if err != nil {
				t.Error(err)
			}
			bodies[i] = d.json
		})
	}
	wg.Wait()
	if n := welcomeBuilds.Load() - before; n != 1 {
		t.Errorf("built %d times", n)
	}
	for _, b := range bodies[1:] {
		if !bytes.Equal(b, bodies[0]) {
			t.Error("the bodies differ")
		}
	}
}

// The boundary: a body of 1023 bytes is sent plain, one of 1024 gzipped,
// for a built file and for a document.
func TestGzipFromTheBoundary(t *testing.T) {
	for size, want := range map[int]bool{1023: false, 1024: true} {
		body := bytes.Repeat([]byte("a"), size)
		if a := assetOf(body); (a.gz != nil) != want || (a.gzTag != "" && a.gzTag == a.tag) {
			t.Errorf("a file of %d bytes: gzipped %v", size, a.gz != nil)
		}
		s := &shell{}
		for _, method := range []string{http.MethodGet} {
			req := httptest.NewRequest(method, "/_interface/view", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			s.serveDocument(w, req, document{json: body})
			if got := w.Header().Get("Content-Encoding") == "gzip"; got != want {
				t.Errorf("a document of %d bytes: gzipped %v", size, got)
			}
		}
	}
}

// A pooled writer goes back to the pool holding no answer's buffer.
func TestAPooledWriterHoldsNoBuffer(t *testing.T) {
	compress(bytes.Repeat([]byte("ab"), 4096))
	w := compressors.Get().(*gzip.Writer)
	defer compressors.Put(w)
	if held := reflect.ValueOf(w).Elem().FieldByName("w").Elem().Type(); held != reflect.TypeOf(io.Discard) {
		t.Errorf("the pooled writer writes to a %s", held)
	}
}

// A kept welcome is answered without working it out, marshalling or
// compressing it again.
func TestAKeptWelcomeCostsLittle(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/_interface/welcome", nil)
		req.Host = "os.example.test"
		req.Header.Set("Accept-Encoding", "gzip")
		h.ServeHTTP(httptest.NewRecorder(), req)
		allocs := testing.AllocsPerRun(20, func() { h.ServeHTTP(httptest.NewRecorder(), req) })
		if allocs > 40 {
			t.Errorf("%s of a kept welcome: %.0f allocations", method, allocs)
		}
	}
}

// A view read reads the account's kits once, even when Branding fails and
// nothing is kept.
func TestAViewReadsTheKitsOnce(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.err = errors.New("branding is down")
	f.brands.asked = nil
	if a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/sign-in&kit=neutral&density=roomy", nil); a.status != http.StatusOK {
		t.Fatalf("status %d", a.status)
	}
	if len(f.brands.asked) != 1 {
		t.Errorf("Branding was asked %d times", len(f.brands.asked))
	}
}

func TestTheWelcomeBundleIsServedWithATag(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	want, err := build.BundleFrom(webapp.Source(), "src/welcome/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	for path, c := range map[string]struct {
		contentType string
		body        []byte
	}{"/welcome.js": {"text/javascript; charset=utf-8", want.JS}, "/welcome.css": {"text/css; charset=utf-8", want.CSS}} {
		a := ask(t, h, http.MethodGet, path, nil)
		tag := a.header.Get("ETag")
		if a.status != http.StatusOK || !bytes.Equal(a.body, c.body) || tag == "" ||
			a.header.Get("Content-Type") != c.contentType || a.header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: status %d, %d bytes, ETag %q, Content-Type %q, Cache-Control %q", path, a.status, len(a.body), tag,
				a.header.Get("Content-Type"), a.header.Get("Cache-Control"))
		}
		if again := ask(t, h, http.MethodGet, path, map[string]string{"If-None-Match": tag}); again.status != http.StatusNotModified {
			t.Errorf("%s with its tag: status %d", path, again.status)
		}
	}
	if a, b := ask(t, h, http.MethodGet, "/welcome.js", nil), ask(t, h, http.MethodGet, "/app.js", nil); a.header.Get("ETag") == b.header.Get("ETag") {
		t.Error("welcome.js and app.js have one tag")
	}
	for _, path := range []string{"/later.js", "/welcome.js.map", "/welcome", "/src/welcome/main.ts"} {
		if a := ask(t, h, http.MethodGet, path, nil); a.status != http.StatusNotFound {
			t.Errorf("%s: status %d", path, a.status)
		}
	}
}

// The pieces' bundle, the third, is served as the welcome's is: built from
// the tree the node carries, with a tag of its own.
func TestThePiecesBundleIsServedWithATag(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	want, err := build.BundleFrom(webapp.Source(), "src/pieces/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	for path, c := range map[string]struct {
		contentType string
		body        []byte
	}{"/pieces.js": {"text/javascript; charset=utf-8", want.JS}, "/pieces.css": {"text/css; charset=utf-8", want.CSS}} {
		a := ask(t, h, http.MethodGet, path, nil)
		tag := a.header.Get("ETag")
		if a.status != http.StatusOK || !bytes.Equal(a.body, c.body) || tag == "" || a.header.Get("Content-Type") != c.contentType {
			t.Fatalf("%s: status %d, %d bytes, ETag %q, Content-Type %q", path, a.status, len(a.body), tag, a.header.Get("Content-Type"))
		}
		if again := ask(t, h, http.MethodGet, path, map[string]string{"If-None-Match": tag}); again.status != http.StatusNotModified {
			t.Errorf("%s with its tag: status %d", path, again.status)
		}
	}
}

// A welcome that cannot be built fails alone: the first bundle is served.
func TestAWelcomeThatFailsDoesNotStopThePage(t *testing.T) {
	tree := fstest.MapFS{
		"src/main.ts":         {Data: []byte("export const page = 1;\n")},
		"src/welcome/main.ts": {Data: []byte("const = ;\n")},
	}
	_, h := shellOf(t, tree)
	if a := ask(t, h, http.MethodGet, "/app.js", nil); a.status != http.StatusOK {
		t.Errorf("/app.js: status %d", a.status)
	}
	for _, path := range []string{"/welcome.js", "/welcome.css"} {
		if a := ask(t, h, http.MethodGet, path, nil); a.status != http.StatusInternalServerError {
			t.Errorf("%s: status %d", path, a.status)
		}
	}
	if a := ask(t, h, http.MethodGet, "/_interface/welcome", nil); a.status != http.StatusOK {
		t.Errorf("the welcome's document: status %d", a.status)
	}
}

// twelveKitsDoc is Branding's document for an account holding the most kits
// it may offer, twelve: the eight built-in kits, then five more with the
// marks of the first five for light and dark, under ids and colours of their
// own (moreKits), in hues the seven do not take: red, orange, gold, teal and
// rose. Their series are worked out from their accents.
func twelveKitsDoc(t *testing.T) string {
	t.Helper()
	var doc struct {
		Kits []map[string]any `json:"kits"`
	}
	if err := json.Unmarshal([]byte(builtinDoc(t)), &doc); err != nil {
		t.Fatal(err)
	}
	for i := 0; len(doc.Kits) < 12; i++ {
		extra := maps.Clone(doc.Kits[i])
		extra["id"] = "more-" + strconv.Itoa(i+1)
		extra["name"] = "More " + strconv.Itoa(i+1)
		extra["light"], extra["dark"] = moreKits[i][0], moreKits[i][1]
		doc.Kits = append(doc.Kits, extra)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// moreKits are the colours of twelveKitsDoc's five more kits, light then dark.
var moreKits = [5][2]map[string]string{
	{
		{"background": "#FAF5F4", "text": "#1E1311", "accent": "#B42318", "onAccent": "#FFFFFF"},
		{"background": "#120A09", "text": "#F3E9E7", "accent": "#FF9C8F", "onAccent": "#2A0A06"},
	},
	{
		{"background": "#FAF6F2", "text": "#1F160E", "accent": "#B54708", "onAccent": "#FFFFFF"},
		{"background": "#120D08", "text": "#F4ECE4", "accent": "#FFB066", "onAccent": "#2B1503"},
	},
	{
		{"background": "#F9F7F0", "text": "#1C180B", "accent": "#8A6100", "onAccent": "#FFFFFF"},
		{"background": "#110F07", "text": "#F2EEE2", "accent": "#F2C94C", "onAccent": "#241A00"},
	},
	{
		{"background": "#F3F8F8", "text": "#0C1C1D", "accent": "#0E7C86", "onAccent": "#FFFFFF"},
		{"background": "#071112", "text": "#E5F0F0", "accent": "#5ED3DC", "onAccent": "#022326"},
	},
	{
		{"background": "#FAF5F6", "text": "#201216", "accent": "#C0264F", "onAccent": "#FFFFFF"},
		{"background": "#120A0C", "text": "#F4E8EB", "accent": "#FF94B0", "onAccent": "#2B0611"},
	},
}

// TestTheWelcomesDocumentStaysUnderItsCap caps the welcome's document as it
// is served to an account holding twelve kits, the most it may offer: every
// look's twenty-six colours in light and dark for each kit, the kits' marks,
// the looks and the kinds. On 15 December 2026 it is 288,518 bytes raw and
// 25,640 gzipped (with the five more kits in copies of the seven's colours it
// was 19,263 gzipped: gzip folded the copies). The caps leave room for stage
// 3's six kinds, each at most 16 KiB as JSON in the kinds' list (98,304 bytes
// raw, taken as 24,576 gzipped at a quarter), which makes 386,822 raw and
// 50,216 gzipped, and a margin of about 12% over that: 423 KiB raw (433,152,
// a margin of 46,330) and 55 KiB gzipped (56,320, a margin of 6,104).
func TestTheWelcomesDocumentStaysUnderItsCap(t *testing.T) {
	const capRaw, capGzipped = 423 << 10, 55 << 10
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = twelveKitsDoc(t)
	raw := ask(t, h, http.MethodGet, "/_interface/welcome", nil)
	if raw.status != http.StatusOK {
		t.Fatalf("status %d %s", raw.status, raw.body)
	}
	var w view.Welcome
	if err := json.Unmarshal(raw.body, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Kits) != 12 {
		t.Fatalf("the welcome offers %d kits, want the twelve the account holds", len(w.Kits))
	}
	// Each kit's colours are its own: gzip would fold a copy of a kit's
	// palettes into the kit's, and the document would measure less than
	// twelve kits do.
	for _, l := range w.Looks {
		light, dark := map[look.Palette]bool{}, map[look.Palette]bool{}
		for _, k := range w.Kits {
			light[w.Colours[l.ID][k.ID].Light], dark[w.Colours[l.ID][k.ID].Dark] = true, true
		}
		if len(light) != 12 || len(dark) != 12 {
			t.Fatalf("in look %s the twelve kits have %d palettes of their own in light and %d in dark, want 12", l.ID, len(light), len(dark))
		}
	}
	zipped := ask(t, h, http.MethodGet, "/_interface/welcome", asksGzip)
	if zipped.header.Get("Content-Encoding") != "gzip" || !bytes.Equal(gunzip(t, zipped.body), raw.body) {
		t.Fatalf("the gzipped document is not the document, gzipped")
	}
	t.Logf("the welcome with twelve kits: %d bytes raw, %d gzipped", len(raw.body), len(zipped.body))
	if len(raw.body) > capRaw {
		t.Errorf("the welcome with twelve kits is %d bytes raw, over its cap of %d", len(raw.body), capRaw)
	}
	if len(zipped.body) > capGzipped {
		t.Errorf("the welcome with twelve kits is %d bytes gzipped, over its cap of %d", len(zipped.body), capGzipped)
	}
}

func TestEmailSignInUsesTheSelectedSignInLayoutWithItsField(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	f.brands.docs[primaryAccount] = builtinDoc(t)
	signin, _ := examples.ByID("signin")
	for _, w := range signin.Ways {
		got := decodeView(t, ask(t, h, http.MethodGet, "/_interface/view?screen=identity/email-sign-in&look=tidy&kit=lagoon&way="+w.ID, nil).body)
		a := got.Arrangement
		if a.Frame != w.Arrangement.Frame || a.Options != w.Arrangement.Options || !slices.Contains(a.Regions[screen.RegionMain], screen.RoleFields) || screen.Check(a, got.Contents.Shape()) != nil || got.Brand.Kit != "lagoon" || got.Look.ID != "tidy" {
			t.Errorf("email sign-in did not retain the %s layout with the email field", w.ID)
		}
	}
}
