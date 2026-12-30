package store

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/generate"
	screens "github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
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
var pagePaths = map[string]bool{"/": true, "/identity/enroll": true, "/signed-out": true, "/screens": true, "/sandbox": true, "/look": true, "/deployables": true}

// teamPaths are those about who has the instance, where one person owns it, on every instance.
// Whoever serves the page at some addresses only takes them from here.
var teamPaths = []string{"/identity/ownership", "/identity/manager", "/identity/leave", "/identity/way-back", "/identity/setup"}

// asset is a file of the bundle as the page loads it, as it is and, from
// smallest bytes, gzipped, each form with its own tag.
type asset struct {
	body, gz   []byte // gz is nil for a file under smallest bytes
	tag, gzTag string // strong ETags made from the body
}

func assetOf(body []byte) asset {
	sum := sha256.Sum256(body)
	tag := hex.EncodeToString(sum[:16])
	a := asset{body: body, tag: `"` + tag + `"`}
	if len(body) >= smallest {
		a.gz, a.gzTag = gzipped(body, gzip.BestCompression), `"`+tag+`-gzip"`
	}
	return a
}

// beforeSignIn is what a browser may read of the instance before sign-in.
type beforeSignIn interface {
	// PublicViewIn is the view of a screen shown before sign-in, in the look
	// asked for; ErrNotPublic for any other name.
	PublicViewIn(ctx context.Context, name string, w wear) (view.View, error)
	// PublicWelcome is the welcome's document, as JSON and gzipped.
	PublicWelcome(ctx context.Context) (document, error)
}

// shell serves the page on its host: its document on its addresses, its
// bundles, its settings, the welcome's document and the view of a screen
// shown before sign-in.
type shell struct {
	paths    map[string]bool   // the page's own addresses here
	fixed    map[string][]byte // the views about who has the instance, by the name of the screen
	page     []byte
	policy   string
	settings []byte
	reads    beforeSignIn
	source   fs.FS
	log      *slog.Logger
	code     map[string]string // each bundle's entry, by the path of its files without .js or .css

	once  sync.Once
	built map[string]asset // each file of a bundle that was built, by its path
	skins map[string]asset // the skin of each look that has one, by the look's id
}

// newShell is the page's handler at the place given, with reads what a
// browser reads before sign-in and source the tree it bundles, the first time
// its code is asked for.
func newShell(p shellPlace, reads beforeSignIn, source fs.FS, log *slog.Logger) http.Handler {
	var about []screen.Contents
	paths := maps.Clone(pagePaths)
	firstOwner := os.Getenv("MEMQL_IDENTITY_FIRST_OWNER") == "invitation"
	if firstOwner {
		about = append(about, screens.FirstOwnerContents(), screens.OwnershipContents(false), screens.OwnershipContents(true))
		paths["/identity/setup"] = true
	}
	oneOwner := discovery.ByPlace(func() bool { return false }, func() bool { return true })
	if oneOwner {
		for _, path := range teamPaths {
			paths[path] = true
		}
		about = append(about, screens.TeamContents()...)
	}
	fixed := map[string][]byte{}
	for _, contents := range about {
		fixed[contents.Screen] = ownerView(contents)
	}
	settings, _ := json.Marshal(struct {
		FirstOwner bool `json:"firstOwner,omitempty"`
		OneOwner   bool `json:"oneOwner,omitempty"` // places decide, and one person has everything
		People     bool `json:"people,omitempty"`   // MemQL OS is at this address, with the page about them
		// What the page's own copies of the screens say in other words here.
		Says     map[string]map[string]string `json:"says,omitempty"`
		Identity string                       `json:"identity"`
		API      string                       `json:"api"`
	}{firstOwner, oneOwner, oneOwner && os.Getenv("MEMQL_OS_PAGE") == "on", screens.Says(), p.signIn, p.api})
	code := map[string]string{}
	for _, b := range build.Bundles() {
		code["/"+b.Name] = b.Entry
	}
	return &shell{paths: paths, fixed: fixed,
		page: webapp.Page(), policy: build.Policy(p.signIn, p.api), settings: settings,
		reads: reads, source: source, log: log, code: code,
	}
}

// codePath says whether the path is a file of one of the page's bundles.
func (s *shell) codePath(path string) bool {
	name, ext := strings.CutSuffix(path, ".js")
	if !ext {
		name, ext = strings.CutSuffix(path, ".css")
	}
	_, ok := s.code[name]
	return ext && ok
}

func (s *shell) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer is read as the type it names, and may differ by the
	// encodings the request accepts.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Vary", "Accept-Encoding")
	switch path := r.URL.Path; {
	case path == "/_interface/view" && s.fixed[r.URL.Query().Get("screen")] != nil:
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		s.write(w, r, 200, s.fixed[r.URL.Query().Get("screen")])
	case s.paths[path]:
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", s.policy)
		s.write(w, r, http.StatusOK, s.page)
	case path == "/inter.woff2":
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		s.write(w, r, http.StatusOK, webapp.Inter())
	case s.codePath(path):
		s.serveCode(w, r, path)
	case strings.HasPrefix(path, "/skin/") && strings.HasSuffix(path, ".css"):
		s.serveSkin(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/skin/"), ".css"))
	case path == "/_interface/settings.json":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		s.write(w, r, http.StatusOK, s.settings)
	case path == "/_interface/view":
		s.serveView(w, r)
	case path == "/_interface/welcome":
		s.serveWelcome(w, r)
	default:
		s.fail(w, http.StatusNotFound, "not found")
	}
}

// write answers with the body and its length, or with the length and no
// body to a HEAD.
func (*shell) write(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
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

// serveCode answers a bundle's script or stylesheet. It is checked again on
// every load, so a new release of the page is seen at once.
func (s *shell) serveCode(w http.ResponseWriter, r *http.Request, path string) {
	s.once.Do(s.bundle)
	a, ok := s.built[path]
	if !ok {
		s.fail(w, http.StatusInternalServerError, "the page's code could not be built")
		return
	}
	contentType := "text/javascript; charset=utf-8"
	if strings.HasSuffix(path, ".css") {
		// A script-only bundle has no matching stylesheet.
		if len(a.body) == 0 {
			s.fail(w, http.StatusNotFound, "not found")
			return
		}
		contentType = "text/css; charset=utf-8"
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
// request names the tag. A request that accepts gzip gets a file of
// smallest bytes or more gzipped, with the gzipped form's own tag.
func (s *shell) serveAsset(w http.ResponseWriter, r *http.Request, a asset, contentType string) {
	h := w.Header()
	body, tag := a.body, a.tag
	zipped := a.gz != nil && acceptsGzip(r.Header.Values("Accept-Encoding"))
	if zipped {
		body, tag = a.gz, a.gzTag
	}
	h.Set("ETag", tag)
	h.Set("Cache-Control", "no-cache")
	if matches(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", contentType)
	if zipped {
		h.Set("Content-Encoding", "gzip")
	}
	s.write(w, r, http.StatusOK, body)
}

// serveDocument answers a JSON document, never to be kept by the browser:
// gzipped when the request accepts gzip and it has smallest bytes or more,
// compressed only for a GET (kept with the document when the document is
// kept). A HEAD is never compressed for: it carries the gzipped length only
// when the gzipped form was made already.
func (s *shell) serveDocument(w http.ResponseWriter, r *http.Request, d document) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	body := d.json
	if len(body) >= smallest && acceptsGzip(r.Header.Values("Accept-Encoding")) {
		h.Set("Content-Encoding", "gzip")
		if r.Method == http.MethodHead {
			if n, ok := d.zippedLength(); ok {
				h.Set("Content-Length", strconv.Itoa(n))
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		body = d.zipped()
	}
	s.write(w, r, http.StatusOK, body)
}

// bundle makes the page's bundles once, and the skin of each look that has
// one. A failure is logged and the node goes on: a bundle that fails answers
// 500, a skin that fails 404, everything else as before.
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
	s.built = map[string]asset{}
	for path, entry := range s.code {
		out, err := build.BundleFrom(s.source, entry, true)
		if err != nil {
			s.log.Error("interface: the page's code could not be built", "bundle", strings.TrimPrefix(path, "/"), "error", err)
			continue
		}
		s.built[path+".js"], s.built[path+".css"] = assetOf(out.JS), assetOf(out.CSS)
	}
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

// viewKeys are the keys the view's query may have, each at most once.
var viewKeys = map[string]bool{"screen": true, "look": true, "kit": true, "density": true, "way": true}

// serveView answers the view of the one screen ?screen= names, when it is
// shown before sign-in, in the look, kit, room and way the query asks for.
func (s *shell) serveView(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	names, named := query["screen"]
	for key, values := range query {
		if !viewKeys[key] || len(values) != 1 {
			err = errors.New("a key not known or given twice")
		}
	}
	if err != nil || !named {
		s.fail(w, http.StatusBadRequest, "ask for one screen: ?screen=<name>, and at most one look, kit, density and way")
		return
	}
	v, err := s.reads.PublicViewIn(r.Context(), names[0], wear{
		look: query.Get("look"), kit: query.Get("kit"), density: query.Get("density"), way: query.Get("way"),
	})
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
	s.serveDocument(w, r, document{json: body})
}

// serveWelcome answers the welcome's document. It takes no query.
func (s *shell) serveWelcome(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		s.fail(w, http.StatusBadRequest, "the welcome takes no query")
		return
	}
	d, err := s.reads.PublicWelcome(r.Context())
	if err != nil {
		s.log.Error("interface: the welcome's document could not be made", "error", err)
		s.fail(w, http.StatusInternalServerError, "the welcome could not be made")
		return
	}
	s.serveDocument(w, r, d)
}

// Before ownership there is no saved appearance. Use the default generated view.
func ownerView(c screen.Contents) []byte {
	quiet, ok := look.ByID("quiet")
	if !ok {
		panic("missing default look")
	}
	v, err := view.Assemble(c, generate.Starters(c.Shape())[0].Arrangement, quiet, "normal", view.Brand{Name: "MemQL"}, look.Neutral(), "plain", "")
	if err != nil {
		panic(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
