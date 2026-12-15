package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

// shellPlace is where the page answers and what it calls: its host, the
// sign-in node's address and the API's.
type shellPlace struct {
	host   string // such as os.example.test
	signIn string // such as https://identity.example.test, with no slash at its end
	api    string // such as https://api.example.test
}

// shellPlaceFor works out the page's place on a node from the node's type,
// its sign-in address (MEMQL_IDENTITY_BASE_URL) and its domain
// (MEMQL_DOMAIN). Only the sites node serves the page, at the host the engine
// names for it from the sign-in address, as the passkey origins and the
// sandbox gate do. When the node serves no page, why says the reason.
func shellPlaceFor(nodeType, signIn, domain string) (p shellPlace, why string) {
	if nodeType != "sites" {
		return shellPlace{}, fmt.Sprintf("the page is served by the sites node, not by a node of type %q", nodeType)
	}
	signIn = strings.TrimRight(strings.TrimSpace(signIn), "/")
	u, err := url.Parse(signIn)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return shellPlace{}, "MEMQL_IDENTITY_BASE_URL is not the address of a sign-in node, such as https://identity.example.com"
	}
	home, err := url.Parse(identity.ShellHomeURL("", signIn))
	if err != nil || home.Host == "" {
		return shellPlace{}, "MEMQL_IDENTITY_BASE_URL names no host for the page: its host does not start with identity."
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if canonical, err := memql.CanonicalHostname(domain); err != nil || canonical != domain {
		return shellPlace{}, "MEMQL_DOMAIN is not a domain, such as example.com"
	}
	// The route's pattern takes a host name with no port: the mux matches the
	// request's host without its port.
	return shellPlace{host: home.Hostname(), signIn: signIn, api: "https://api." + domain}, ""
}

// The page's own addresses: each answers with its document, and the page
// draws the screen the address names.
var pagePaths = map[string]bool{"/": true, "/identity/enroll": true, "/signed-out": true, "/screens": true, "/sandbox": true}

// asset is a file of the bundle as the page loads it.
type asset struct {
	body []byte
	tag  string // a strong ETag made from the body
}

func assetOf(body []byte) asset {
	sum := sha256.Sum256(body)
	return asset{body: body, tag: `"` + hex.EncodeToString(sum[:16]) + `"`}
}

// shell serves the page on its host: its document on its addresses, its
// bundle, its settings and the view of a screen shown before sign-in.
type shell struct {
	page     []byte
	policy   string
	settings []byte
	views    func(ctx context.Context, name string) (view.View, error)
	source   fs.FS
	log      *slog.Logger

	once    sync.Once
	js, css asset
	bundled bool
	skins   map[string]asset // the skin of each look that has one, by the look's id
}

// newShell is the page's handler at the place given, with views the view of a
// screen before sign-in and source the tree it bundles, the first time its
// code is asked for.
func newShell(p shellPlace, views func(context.Context, string) (view.View, error), source fs.FS, log *slog.Logger) http.Handler {
	settings, _ := json.Marshal(struct {
		Identity string `json:"identity"`
		API      string `json:"api"`
	}{p.signIn, p.api})
	return &shell{
		page: webapp.Page(), policy: build.Policy(p.signIn, p.api), settings: settings,
		views: views, source: source, log: log,
	}
}

func (s *shell) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer is read as the type it names.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch path := r.URL.Path; {
	case pagePaths[path]:
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", s.policy)
		s.write(w, r, http.StatusOK, s.page)
	case path == "/app.js" || path == "/app.css":
		s.serveCode(w, r, path)
	case strings.HasPrefix(path, "/skin/") && strings.HasSuffix(path, ".css"):
		s.serveSkin(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/skin/"), ".css"))
	case path == "/_interface/settings.json":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		s.write(w, r, http.StatusOK, s.settings)
	case path == "/_interface/view":
		s.serveView(w, r)
	default:
		s.fail(w, http.StatusNotFound, "not found")
	}
}

// write answers with the body, or with none to a HEAD.
func (*shell) write(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// fail answers with the status and a line of plain text, never kept.
func (*shell) fail(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, text, status)
}

// serveCode answers the bundle's script or stylesheet. It is checked again on
// every load, so a new release of the page is seen at once.
func (s *shell) serveCode(w http.ResponseWriter, r *http.Request, path string) {
	s.once.Do(s.bundle)
	if !s.bundled {
		s.fail(w, http.StatusInternalServerError, "the page's code could not be built")
		return
	}
	a, contentType := s.js, "text/javascript; charset=utf-8"
	if path == "/app.css" {
		a, contentType = s.css, "text/css; charset=utf-8"
	}
	s.serveAsset(w, r, a, contentType)
}

// serveSkin answers the skin of the look id, as the bundle is answered. A
// look with no skin, or whose skin could not be built, has none: 404.
func (s *shell) serveSkin(w http.ResponseWriter, r *http.Request, id string) {
	s.once.Do(s.bundle)
	a, ok := s.skins[id]
	if !ok {
		s.fail(w, http.StatusNotFound, "not found")
		return
	}
	s.serveAsset(w, r, a, "text/css; charset=utf-8")
}

// serveAsset answers a file of the bundle with its tag: 304 when the
// request names the tag.
func (s *shell) serveAsset(w http.ResponseWriter, r *http.Request, a asset, contentType string) {
	h := w.Header()
	h.Set("ETag", a.tag)
	h.Set("Cache-Control", "no-cache")
	if matches(r.Header.Get("If-None-Match"), a.tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", contentType)
	s.write(w, r, http.StatusOK, a.body)
}

// bundle makes the page's code once, and the skin of each look that has one.
// A failure is logged and the node goes on: the code answers 500, a skin that
// fails 404, everything else as before.
func (s *shell) bundle() {
	s.skins = map[string]asset{}
	for _, l := range look.Looks() {
		if !l.Skin {
			continue
		}
		css, err := build.Skin(s.source, l.ID, true)
		if err != nil {
			s.log.Error("interface: a look's skin could not be built", "look", l.ID, "error", err)
			continue
		}
		s.skins[l.ID] = assetOf(css)
	}
	out, err := build.BundleFrom(s.source, "src/main.ts", true)
	if err != nil {
		s.log.Error("interface: the page's code could not be built", "error", err)
		return
	}
	s.js, s.css, s.bundled = assetOf(out.JS), assetOf(out.CSS), true
}

// matches says whether an If-None-Match header names the tag, as a weak
// comparison does.
func matches(header, tag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || strings.TrimPrefix(t, "W/") == tag {
			return true
		}
	}
	return false
}

// serveView answers the view of the one screen ?screen= names, when it is
// shown before sign-in.
func (s *shell) serveView(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	names, named := query["screen"]
	if err != nil || len(query) != 1 || !named || len(names) != 1 {
		s.fail(w, http.StatusBadRequest, "ask for one screen: ?screen=<name>")
		return
	}
	v, err := s.views(r.Context(), names[0])
	if errors.Is(err, ErrNotPublic) {
		s.fail(w, http.StatusNotFound, "no screen shown before sign-in has this name")
		return
	}
	var body []byte
	if err == nil {
		body, err = json.Marshal(v)
	}
	if err != nil {
		s.log.Error("interface: the view of a screen before sign-in could not be made", "screen", names[0], "error", err)
		s.fail(w, http.StatusInternalServerError, "the view could not be made")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	s.write(w, r, http.StatusOK, body)
}
