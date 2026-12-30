//go:build live

package live

// interface_shell_live_test.go -- the page people see, as the script's own
// sites node serves it at the instance's address for it, os.<the sign-in
// node's domain>; and the API node, which does not serve it. Then the whole
// path a person takes through that page, on nodes of the test's own, with
// every request made as the page makes it from https://os.test: adding a
// passkey, signing in, the API, the saved default a signed-out visitor sees,
// a viewer's like and refusal, a sandbox opened through sign-in, and signing
// out.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"

	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/standin"
	"github.com/MemQL/OS/interface/view"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

type shellAnswer struct {
	status int
	header http.Header
	body   []byte
}

// askNode sends a request to the node at the address, for the host os.test,
// as the instance's ingress does.
func askNode(t *testing.T, ctx context.Context, address, method, path string, header map[string]string) shellAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "os.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return shellAnswer{res.StatusCode, res.Header, body}
}

func gzippedSize(t *testing.T, b []byte) int {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Len()
}

func TestInterfaceShellLive(t *testing.T) { eachWay(t, testInterfaceShellLive) }

func testInterfaceShellLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	sites, api := os.Getenv("LIVE_SITES_HTTP"), os.Getenv("LIVE_API_HTTP")
	if sites == "" || api == "" {
		t.Fatal("LIVE_SITES_HTTP and LIVE_API_HTTP name the script's sites and API nodes; run this through make test-live")
	}
	page := webapp.Page()
	pagePaths := []string{"/", "/identity/enroll", "/signed-out", "/screens", "/sandbox", "/deployables"}

	// The page, on each of its addresses.
	policy := build.Policy("https://identity.test", "https://api.example.test")
	for _, path := range pagePaths {
		a := askNode(t, ctx, sites, http.MethodGet, path, nil)
		if a.status != http.StatusOK || !bytes.Equal(a.body, page) {
			t.Fatalf("GET %s: status %d, body %.120q", path, a.status, a.body)
		}
		for key, want := range map[string]string{
			"Content-Type":            "text/html; charset=utf-8",
			"Cache-Control":           "no-store",
			"Referrer-Policy":         "no-referrer",
			"Content-Security-Policy": policy,
		} {
			if got := a.header.Values(key); len(got) != 1 || got[0] != want {
				t.Errorf("GET %s: %s %q, want %q", path, key, got, want)
			}
		}
	}
	if a := askNode(t, ctx, sites, http.MethodHead, "/", nil); a.status != http.StatusOK || len(a.body) != 0 || a.header.Get("Content-Security-Policy") != policy {
		t.Errorf("HEAD /: status %d, %d bytes", a.status, len(a.body))
	}

	// Check the page and its optional pieces and generated app code, including
	// an explicit retry after a failed module load.
	size := 0
	for path, contentType := range map[string]string{
		"/generated.js": "text/javascript; charset=utf-8", "/generated.js?retry=1": "text/javascript; charset=utf-8",
		"/app.js": "text/javascript; charset=utf-8", "/app.css": "text/css; charset=utf-8",
		"/pieces.js": "text/javascript; charset=utf-8", "/pieces.css": "text/css; charset=utf-8",
	} {
		a := askNode(t, ctx, sites, http.MethodGet, path, nil)
		tag := a.header.Get("ETag")
		if a.status != http.StatusOK || len(a.body) == 0 || tag == "" {
			t.Fatalf("GET %s: status %d, %d bytes, ETag %q", path, a.status, len(a.body), tag)
		}
		if a.header.Get("Content-Type") != contentType || a.header.Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s: Content-Type %q, Cache-Control %q", path, a.header.Get("Content-Type"), a.header.Get("Cache-Control"))
		}
		if strings.HasPrefix(path, "/app.") {
			size += gzippedSize(t, a.body)
		}
		again := askNode(t, ctx, sites, http.MethodGet, path, map[string]string{"If-None-Match": tag})
		if again.status != http.StatusNotModified || len(again.body) != 0 {
			t.Errorf("GET %s with its tag: status %d, %d bytes", path, again.status, len(again.body))
		}
	}
	t.Logf("the page's code as the sites node serves it: app.js and app.css, %d bytes after gzip, of a budget of 51200", size)
	if size > 51200 {
		t.Errorf("the page's code is %d bytes after gzip, over 51200", size)
	}

	// Its settings.
	settings := askNode(t, ctx, sites, http.MethodGet, "/_interface/settings.json", nil)
	// Places decide at the nodes that all tests share.
	asBefore := auth.SetPlacesDecide(true)
	says, err := json.Marshal(identity.Says())
	asBefore()
	if err != nil || !strings.Contains(string(says), "Ask the Owner or the Manager") {
		t.Fatalf("the words where places decide: %s, %v", says, err)
	}
	want := `{"oneOwner":true,"says":` + string(says) + `,"identity":"https://identity.test","api":"https://api.example.test"}`
	if settings.status != http.StatusOK || string(settings.body) != want {
		t.Errorf("the settings: status %d, %s", settings.status, settings.body)
	}

	// The view of the sign-in screen: the first starter, in the first of
	// the built-in kits, with its mark for light and for dark. The script's
	// other tests choose no version and no kit for the primary account.
	a := askNode(t, ctx, sites, http.MethodGet, "/_interface/view?screen=identity/sign-in", nil)
	if a.status != http.StatusOK || a.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the view of identity/sign-in: status %d, %s", a.status, a.body)
	}
	var v struct {
		Screen  string `json:"screen"`
		Version string `json:"version"`
		Brand   struct {
			Name     string `json:"name"`
			Kit      string `json:"kit"`
			Label    string `json:"label"`
			Mark     string `json:"mark"`
			MarkDark string `json:"markDark"`
		} `json:"brand"`
	}
	if err := json.Unmarshal(a.body, &v); err != nil {
		t.Fatal(err)
	}
	entry, _ := catalogue.Screen("identity/sign-in")
	first := generate.Starters(entry.Contents.Shape())[0].ID
	if v.Screen != "identity/sign-in" || v.Version != first {
		t.Errorf("the view: screen %q, version %q (want the first starter %q)", v.Screen, v.Version, first)
	}
	svg := "data:image/svg+xml;base64,"
	if b := v.Brand; b.Name != "MemQL" || b.Kit != "evergreen" || b.Label != "Evergreen" ||
		!strings.HasPrefix(b.Mark, svg) || !strings.HasPrefix(b.MarkDark, svg) || b.Mark == b.MarkDark {
		t.Errorf("the view's brand: %q, kit %q, label %q, marks %.40q and %.40q; want MemQL in Evergreen with two SVG marks", b.Name, b.Kit, b.Label, b.Mark, b.MarkDark)
	}
	// The welcome's document before sign-in on a fresh instance: the eight
	// built-in kits, Evergreen first, and every look, with colours for each
	// kit in each look.
	welcome := askNode(t, ctx, sites, http.MethodGet, "/_interface/welcome", nil)
	if welcome.status != http.StatusOK || welcome.header.Get("Cache-Control") != "no-store" || welcome.header.Get("Content-Type") != "application/json" {
		t.Fatalf("the welcome: status %d, Cache-Control %q, Content-Type %q", welcome.status, welcome.header.Get("Cache-Control"), welcome.header.Get("Content-Type"))
	}
	font := askNode(t, ctx, sites, http.MethodGet, "/inter.woff2", nil)
	if font.status != http.StatusOK || font.header.Get("Content-Type") != "font/woff2" || len(font.body) < 4 || string(font.body[:4]) != "wOF2" {
		t.Errorf("Inter font status %d type %s bytes %d", font.status, font.header.Get("Content-Type"), len(font.body))
	}
	var doc view.Welcome
	if err := json.Unmarshal(welcome.body, &doc); err != nil {
		t.Fatal(err)
	}
	var kitIDs []string
	for _, k := range doc.Kits {
		kitIDs = append(kitIDs, k.ID)
	}
	var lookIDs []string
	for _, l := range doc.Looks {
		lookIDs = append(lookIDs, l.ID)
	}
	var wantLooks []string
	for _, l := range look.Looks() {
		wantLooks = append(wantLooks, l.ID)
	}
	if len(kitIDs) != 8 || kitIDs[7] != "graphite" || kitIDs[0] != "evergreen" || doc.Brand != "MemQL" || !slices.Equal(lookIDs, wantLooks) || len(doc.Kinds) == 0 {
		t.Errorf("the welcome: brand %q, kits %q, looks %q (want %q), %d kinds", doc.Brand, kitIDs, lookIDs, wantLooks, len(doc.Kinds))
	}
	for _, l := range lookIDs {
		for _, k := range kitIDs {
			if doc.Colours[l][k].Light.Background == "" || doc.Colours[l][k].Dark.Background == "" {
				t.Errorf("the welcome has no colours for %s in %s", k, l)
			}
		}
	}
	t.Logf("the welcome's document: %d bytes, %d after gzip", len(welcome.body), gzippedSize(t, welcome.body))
	if a := askNode(t, ctx, sites, http.MethodGet, "/_interface/welcome?kit=evergreen", nil); a.status != http.StatusBadRequest {
		t.Errorf("the welcome with a query: status %d", a.status)
	}

	// The sign-in view in a chosen look, kit, room and way.
	last, second := wantLooks[len(wantLooks)-1], kitIDs[1]
	signin, _ := examples.ByID("signin")
	split := signin.Ways[2]
	worn := askNode(t, ctx, sites, http.MethodGet, "/_interface/view?screen=identity/sign-in&look="+last+"&kit="+second+"&density=roomy&way="+split.ID, nil)
	var w view.View
	if worn.status != http.StatusOK || json.Unmarshal(worn.body, &w) != nil {
		t.Fatalf("the view in a chosen look: status %d, %.200s", worn.status, worn.body)
	}
	if w.Look.ID != last || w.Brand.Kit != second || w.Density != "roomy" || w.Version != split.Arrangement.ID() {
		t.Errorf("the view in a chosen look: look %s, kit %s, room %s, version %s; want %s, %s, roomy, %s", w.Look.ID, w.Brand.Kit, w.Density, w.Version, last, second, split.Arrangement.ID())
	}
	if ignored := askNode(t, ctx, sites, http.MethodGet, "/_interface/view?screen=identity/sign-in&look=nosuch&kit=nosuch&density=airy&way=nosuch", nil); ignored.status != http.StatusOK || !bytes.Equal(ignored.body, a.body) {
		t.Errorf("the view with values not on their lists: status %d, the same as without %v", ignored.status, bytes.Equal(ignored.body, a.body))
	}

	// The page's code and documents come gzipped when asked, from 1024
	// bytes; a smaller one comes as it is. The expected encoding follows the
	// plain body's length, so a file that grows past 1024 bytes stays right.
	// A file of code gzipped carries the gzipped form's own tag.
	for _, path := range []string{"/app.js", "/app.css", "/welcome.js", "/welcome.css", "/pieces.js", "/pieces.css", "/generated.js", "/_interface/welcome"} {
		plain := askNode(t, ctx, sites, http.MethodGet, path, map[string]string{"Accept-Encoding": "identity"})
		encoding := ""
		if len(plain.body) >= 1024 {
			encoding = "gzip"
		}
		zipped := askNode(t, ctx, sites, http.MethodGet, path, map[string]string{"Accept-Encoding": "gzip"})
		if zipped.status != http.StatusOK || zipped.header.Get("Content-Encoding") != encoding || zipped.header.Get("Vary") != "Accept-Encoding" ||
			zipped.header.Get("Content-Length") != strconv.Itoa(len(zipped.body)) {
			t.Errorf("GET %s (%d bytes) with gzip: status %d, Content-Encoding %q (want %q), Vary %q, Content-Length %q for %d bytes", path, len(plain.body), zipped.status,
				zipped.header.Get("Content-Encoding"), encoding, zipped.header.Get("Vary"), zipped.header.Get("Content-Length"), len(zipped.body))
		}
		if strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css") {
			tag, want := plain.header.Get("ETag"), plain.header.Get("ETag")
			if encoding == "gzip" {
				want = strings.TrimSuffix(tag, `"`) + `-gzip"`
			}
			if tag == "" || zipped.header.Get("ETag") != want {
				t.Errorf("GET %s with gzip: ETag %q, want %q (its tag plain is %q)", path, zipped.header.Get("ETag"), want, tag)
			}
		}
	}

	for path, status := range map[string]int{
		"/generated.css":                  http.StatusNotFound,
		"/_interface/view?screen=os/home": http.StatusNotFound,
		"/_interface/view":                http.StatusBadRequest,
		"/x":                              http.StatusNotFound,
	} {
		if a := askNode(t, ctx, sites, http.MethodGet, path, nil); a.status != status {
			t.Errorf("GET %s: status %d, want %d", path, a.status, status)
		}
	}

	// The API node does not serve the page.
	for _, path := range append(pagePaths, "/app.js", "/welcome.js", "/pieces.js", "/pieces.css", "/generated.js", "/_interface/settings.json", "/_interface/view?screen=identity/sign-in", "/_interface/welcome") {
		a := askNode(t, ctx, api, http.MethodGet, path, nil)
		if a.status == http.StatusOK || bytes.Equal(a.body, page) || bytes.Equal(a.body, settings.body) {
			t.Errorf("the API node answers GET %s with status %d, %.80q", path, a.status, a.body)
		}
	}
	if t.Failed() {
		return
	}

	provePersonsPath(t, ctx)
}

// The page's address, the sign-in node's and the API's, as the instance's
// ingress presents them.
const (
	shellOrigin  = "https://os.test"
	identityHost = "identity.test"
	apiHost      = "api.example.test"
)

// shellCORS are the six headers the sign-in node sends a page at shellOrigin.
var shellCORS = map[string]string{
	"Access-Control-Allow-Origin":      shellOrigin,
	"Vary":                             "Origin",
	"Access-Control-Allow-Credentials": "true",
	"Access-Control-Allow-Methods":     "GET, POST, OPTIONS",
	"Access-Control-Allow-Headers":     "Content-Type, Authorization",
	"Access-Control-Max-Age":           "600",
}

// signInRoutes are the routes of the sign-in node the page calls.
var signInRoutes = []string{"/auth/webauthn/login/begin", "/auth/webauthn/login/finish", "/auth/webauthn/register/begin",
	"/auth/webauthn/register/finish", "/auth/refresh", "/auth/logout"}

// pageRequest is one request a page at shellOrigin makes.
type pageRequest struct {
	method, address, host, path string
	origin                      string // the Origin header; empty sends none
	authorization               string
	cookies                     []*http.Cookie
	header                      map[string]string
	body                        any // nil sends no body and no Content-Type
}

func (q pageRequest) send(t *testing.T, ctx context.Context) shellAnswer {
	t.Helper()
	var body io.Reader
	if q.body != nil {
		raw, err := json.Marshal(q.body)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, q.method, "http://"+q.address+q.path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = q.host
	req.Header.Set("X-Forwarded-Proto", "https")
	if q.origin != "" {
		req.Header.Set("Origin", q.origin)
	}
	if q.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if q.authorization != "" {
		req.Header.Set("Authorization", q.authorization)
	}
	for k, v := range q.header {
		req.Header.Set(k, v)
	}
	for _, c := range q.cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return shellAnswer{res.StatusCode, res.Header, raw}
}

// said is what a failure message may show of an answer: its status, its
// error code and its keys, never a value.
func said(a shellAnswer) string {
	var m map[string]any
	if json.Unmarshal(a.body, &m) != nil {
		return fmt.Sprintf("%d, %d bytes", a.status, len(a.body))
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	code, _ := m["errorCode"].(string)
	if code == "" {
		code, _ = m["error"].(string)
	}
	return fmt.Sprintf("%d %q, keys %v", a.status, code, keys)
}

// crossAddress checks that an answer to the page carries the six headers it
// needs, or, when the request came from another origin, none.
func crossAddress(t *testing.T, label string, a shellAnswer, forPage bool) {
	t.Helper()
	for name, want := range shellCORS {
		got := a.header.Values(name)
		if forPage && (len(got) != 1 || got[0] != want) {
			t.Errorf("%s: %s %q, want %q", label, name, got, want)
		}
		if !forPage && len(got) != 0 {
			t.Errorf("%s from another origin: carries %s %q", label, name, got)
		}
	}
	if a.header.Get("Access-Control-Expose-Headers") != "" {
		t.Errorf("%s: carries Access-Control-Expose-Headers", label)
	}
}

// pagePerson is a person in a browser at the page: their passkey, which the
// sign-in node knows by the page's origin, the cookies the sign-in node set
// in that browser, and the access token the page holds in memory.
type pagePerson struct {
	name    string
	key     *passkey
	handle  string
	cookies map[string]*http.Cookie
	token   string
}

// thePage makes the calls the page makes, to nodes of the test's own.
type thePage struct {
	t                *testing.T
	ctx              context.Context
	identity, apiURL string
}

// signIn sends a request to the sign-in node from the page, checks the
// cross-address headers of its answer, and keeps the cookies it sets.
func (pg thePage) signIn(label string, p *pagePerson, path, authorization string, body any) shellAnswer {
	pg.t.Helper()
	q := pageRequest{method: http.MethodPost, address: pg.identity, host: identityHost, path: path, origin: shellOrigin, authorization: authorization, body: body}
	if p != nil {
		for _, c := range p.cookies {
			q.cookies = append(q.cookies, c)
		}
	}
	a := q.send(pg.t, pg.ctx)
	crossAddress(pg.t, label, a, true)
	if p != nil {
		for _, c := range (&http.Response{Header: a.header}).Cookies() {
			if c.MaxAge < 0 {
				delete(p.cookies, c.Name)
			} else {
				p.cookies[c.Name] = c
			}
		}
	}
	return a
}

// enrolment is the code of an enrolment link the owner issues for a new
// person of the role, as the owner's screen does.
func enrolment(t *testing.T, ctx context.Context, owner *livePerson, id, role string) string {
	t.Helper()
	createsUser(t, ctx, owner, id, id, id+"@example.test", role)
	return enrolmentCode(t, ctx, owner, id)
}

// suspend switches a person off, or lets them back in, as the owner does.
func suspend(t *testing.T, ctx context.Context, owner *livePerson, id string, suspended bool) {
	t.Helper()
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
		Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: fmt.Sprintf("suspend-%s-%v", id, suspended),
			Request:   &memqlv1.IdentityAdminMsg_SetUserSuspended{SetUserSuspended: &memqlv1.SetUserSuspendedRequest{UserId: id, Suspended: suspended, Reason: "away"}},
		}},
	})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("suspending %s (%v): %v %v", id, suspended, reply.GetIdentityAdminResult(), err)
	}
}

// addPasskey redeems an enrolment code at the register routes, with
// Authorization: Enrolment <code>, as the page's /identity/enroll does.
func (pg thePage) addPasskey(name, code string) *pagePerson {
	pg.t.Helper()
	t := pg.t
	p := &pagePerson{name: name, key: newPasskey(t, shellOrigin), cookies: map[string]*http.Cookie{}}
	p.key.rp = identityHost
	authorization := "Enrolment " + code
	begin := pg.signIn(name+": register/begin", nil, "/auth/webauthn/register/begin", authorization, map[string]string{"label": "This browser"})
	var options struct {
		ChallengeId     string `json:"challengeId"`
		CreationOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
				Rp        struct {
					ID string `json:"id"`
				} `json:"rp"`
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"publicKey"`
		} `json:"creationOptions"`
	}
	if begin.status != http.StatusOK || json.Unmarshal(begin.body, &options) != nil || options.ChallengeId == "" || options.CreationOptions.PublicKey.Rp.ID != identityHost {
		t.Fatalf("%s: register/begin with the enrolment code %s: %s", name, short(code), said(begin))
	}
	handle, err := base64.RawURLEncoding.DecodeString(options.CreationOptions.PublicKey.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.handle = string(handle)
	finish := pg.signIn(name+": register/finish", nil, "/auth/webauthn/register/finish", authorization, map[string]any{
		"challengeId": options.ChallengeId, "label": "This browser", "credential": p.key.create(t, options.CreationOptions.PublicKey.Challenge)})
	var done struct {
		Success bool   `json:"success"`
		Label   string `json:"label"`
	}
	if finish.status != http.StatusOK || json.Unmarshal(finish.body, &done) != nil || !done.Success || done.Label != "This browser" {
		t.Fatalf("%s: register/finish: %s", name, said(finish))
	}
	t.Logf("%s: the enrolment code %s, sent as Authorization: Enrolment from %s, added a passkey for %s: register/begin and register/finish are 200", name, short(code), shellOrigin, identityHost)
	return p
}

// signInAt signs the person in first-party, as the page's sign-in screen
// does, then refreshes for the access token the page keeps.
func (pg thePage) signInAt(p *pagePerson) {
	pg.t.Helper()
	t := pg.t
	begin := pg.signIn(p.name+": login/begin", p, "/auth/webauthn/login/begin", "", map[string]bool{"firstParty": true})
	var options struct {
		ChallengeId    string `json:"challengeId"`
		RequestOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
				RpId      string `json:"rpId"`
			} `json:"publicKey"`
		} `json:"requestOptions"`
	}
	if begin.status != http.StatusOK || json.Unmarshal(begin.body, &options) != nil || options.ChallengeId == "" || options.RequestOptions.PublicKey.RpId != identityHost {
		t.Fatalf("%s: login/begin: %s", p.name, said(begin))
	}
	finish := pg.signIn(p.name+": login/finish", p, "/auth/webauthn/login/finish", "", map[string]any{
		"challengeId": options.ChallengeId, "credential": p.key.assert(t, options.RequestOptions.PublicKey.Challenge, p.handle)})
	var landed struct {
		Success    bool   `json:"success"`
		RedirectTo string `json:"redirectTo"`
	}
	if finish.status != http.StatusOK || json.Unmarshal(finish.body, &landed) != nil || !landed.Success || landed.RedirectTo != shellOrigin+"/" {
		t.Fatalf("%s: login/finish: %s", p.name, said(finish))
	}
	set := (&http.Response{Header: finish.header}).Cookies()
	byName := map[string]*http.Cookie{}
	for _, c := range set {
		byName[c.Name] = c
	}
	for name, httpOnly := range map[string]bool{"memql_admin": true, "memql_refresh": true, "memql_session": false} {
		c := byName[name]
		if c == nil || c.Value == "" || c.HttpOnly != httpOnly || !c.Secure || c.Path != "/" || c.Domain != "" {
			t.Fatalf("%s: login/finish did not set %s as a host-only secure cookie", p.name, name)
		}
	}
	if len(set) != 3 || byName["memql_session"].Value != "1" {
		t.Fatalf("%s: login/finish set %d cookies", p.name, len(set))
	}
	t.Logf("%s: login/begin with {\"firstParty\": true} and login/finish are 200, redirectTo %s, cookies memql_admin %s, memql_refresh %s, memql_session=1", p.name, landed.RedirectTo, short(byName["memql_admin"].Value), short(byName["memql_refresh"].Value))

	before := p.cookies["memql_refresh"].Value
	refreshed := pg.signIn(p.name+": refresh", p, "/auth/refresh", "", nil)
	var tokens struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	if refreshed.status != http.StatusOK || json.Unmarshal(refreshed.body, &tokens) != nil || tokens.AccessToken == "" || tokens.TokenType != "Bearer" || tokens.ExpiresIn != 900 {
		t.Fatalf("%s: refresh with the cookies: %s", p.name, said(refreshed))
	}
	if now := p.cookies["memql_refresh"]; now == nil || now.Value == before || now.Value != tokens.RefreshToken {
		t.Fatalf("%s: refresh did not turn memql_refresh over", p.name)
	}
	p.token = tokens.AccessToken
	t.Logf("%s: refresh with the cookies, no body and no Content-Type is 200: an access token %s for 900 seconds, memql_refresh turned over", p.name, short(p.token))
}

// apiReply is an answer of the API to a call: its rows, or the code of its
// refusal.
type apiReply struct {
	rows           []map[string]any
	code, protocol string
}

// api calls the API as the page does: POST /memql/query with the access
// token and no credentials, the call rendered as the page renders it.
func (pg thePage) api(p *pagePerson, kind, name string, args map[string]any) apiReply {
	pg.t.Helper()
	t := pg.t
	a := pageRequest{method: http.MethodPost, address: pg.apiURL, host: apiHost, path: "/memql/query", origin: shellOrigin,
		authorization: "Bearer " + p.token, body: map[string]any{"query": call(t, kind+" "+name, args), "variables": map[string]any{}}}.send(t, pg.ctx)
	if a.status != http.StatusOK || a.header.Get("Access-Control-Allow-Origin") != shellOrigin || a.header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("%s as %s: status %d, Access-Control-Allow-Origin %q, Access-Control-Allow-Credentials %q", name, p.name, a.status,
			a.header.Get("Access-Control-Allow-Origin"), a.header.Get("Access-Control-Allow-Credentials"))
	}
	var answer struct {
		Result struct {
			Data []map[string]json.RawMessage `json:"data"`
		} `json:"result"`
		Errors []struct {
			Code     string         `json:"code"`
			Metadata map[string]any `json:"metadata"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(a.body, &answer); err != nil {
		t.Fatalf("%s as %s: the answer is not JSON", name, p.name)
	}
	if len(answer.Errors) > 0 {
		protocol, _ := answer.Errors[0].Metadata["code"].(string)
		return apiReply{code: answer.Errors[0].Code, protocol: protocol}
	}
	var reply apiReply
	for _, item := range answer.Result.Data {
		raw, _ := json.Marshal(item)
		if kind == "builtin" {
			// A builtin's row is the payload of the one node it holds.
			if len(item) != 1 {
				t.Fatalf("%s as %s: a builtin's row with %d keys", name, p.name, len(item))
			}
			for _, node := range item {
				var held struct {
					Payload json.RawMessage `json:"payload"`
				}
				if json.Unmarshal(node, &held) != nil {
					t.Fatalf("%s as %s: a builtin's row with no payload", name, p.name)
				}
				raw = held.Payload
			}
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatalf("%s as %s: a row is not an object", name, p.name)
		}
		reply.rows = append(reply.rows, row)
	}
	return reply
}

// one is the single row of a call that must succeed.
func (pg thePage) one(p *pagePerson, kind, name string, args map[string]any) map[string]any {
	pg.t.Helper()
	r := pg.api(p, kind, name, args)
	if r.code != "" || len(r.rows) != 1 {
		pg.t.Fatalf("%s as %s: %d rows, refused %q %q", name, p.name, len(r.rows), r.code, r.protocol)
	}
	return r.rows[0]
}

// listed is the object of the list whose key has the value, or nil.
func listed(list []any, key, value string) map[string]any {
	for _, item := range list {
		if m, _ := item.(map[string]any); m[key] == value {
			return m
		}
	}
	return nil
}

// sameJSON is whether two values encode to the same JSON.
func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// provePersonsPath walks the whole path on an identity node, a workbench, an
// API node and a sites node of the test's own, on an empty database, so that
// no claim here touches the script's instance.
func provePersonsPath(t *testing.T, ctx context.Context) {
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "the page's whole path"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_IDENTITY_BASE_URL", "https://"+identityHost)
	t.Setenv("MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS", shellOrigin)
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, workbench, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+workbench)
	_, apiURL, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	pg := thePage{t: t, ctx: ctx, identity: identity, apiURL: apiURL}
	if a := askNode(t, ctx, public, http.MethodGet, "/", nil); a.status != http.StatusOK || !bytes.Equal(a.body, webapp.Page()) {
		t.Fatalf("the test's own sites node does not serve the page at os.test: %d", a.status)
	}
	t.Log("nodes of the test's own: sign-in (with MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS=https://os.test), workbench, API and sites; the sites node serves the page at os.test")

	// 2. Across addresses: every preflight the page's calls need.
	for _, path := range signInRoutes {
		for _, origin := range []string{shellOrigin, "https://other.test"} {
			a := pageRequest{method: http.MethodOptions, address: identity, host: identityHost, path: path, origin: origin,
				header: map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "content-type, authorization"}}.send(t, ctx)
			if a.status != http.StatusNoContent {
				t.Errorf("OPTIONS %s from %s: %d", path, origin, a.status)
			}
			crossAddress(t, "OPTIONS "+path, a, origin == shellOrigin)
		}
	}
	for _, path := range []string{"/auth/webauthn/login/begin", "/auth/refresh", "/auth/logout"} {
		var body any
		if path == "/auth/webauthn/login/begin" {
			body = map[string]bool{"firstParty": true}
		}
		a := pageRequest{method: http.MethodPost, address: identity, host: identityHost, path: path, origin: "https://other.test", body: body}.send(t, ctx)
		crossAddress(t, "POST "+path+" ("+said(a)+")", a, false)
	}
	t.Logf("across addresses: the preflights of the %d routes the page calls carry the six headers for %s and none for another origin; so do the answers", len(signInRoutes), shellOrigin)

	// 3. A passkey is added: the owner issues an enrolment link for a new
	// developer, whose code the page redeems.
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	dev := pg.addPasskey("the developer", enrolment(t, ctx, owner, "developer-one", "developer"))

	// A link stays good while its person is suspended. The page hears why it
	// adds nothing, in the same answer as from the stand-in the page is tried
	// against, and once the person is back the same link adds the passkey.
	away := enrolment(t, ctx, owner, "viewer-away", "viewer")
	suspend(t, ctx, owner, "viewer-away", true)
	stand := standin.New(standin.Options{AllowedOrigins: []string{shellOrigin}, RelyingParty: identityHost})
	standing := httptest.NewServer(stand)
	t.Cleanup(standing.Close)
	open := func(pg thePage, code string) string {
		return said(pg.signIn("a suspended person: register/begin", nil, "/auth/webauthn/register/begin", "Enrolment "+code, map[string]string{"label": "This browser"}))
	}
	node := open(pg, away)
	if stood := open(thePage{t: t, ctx: ctx, identity: standing.Listener.Addr().String()}, stand.IssueEnrolment("inactive")); node != stood || !strings.Contains(node, `403 "account_not_active"`) {
		t.Errorf("a suspended person's link: %s from the sign-in node, %s from the stand-in", node, stood)
	}
	suspend(t, ctx, owner, "viewer-away", false)
	pg.addPasskey("the viewer who is back", away)

	// 4. Sign-in, from the page, and the refresh that returns a token.
	pg.signInAt(dev)

	// 5. The API accepts that token, with no credentials.
	stands, place := "developer", "developer"
	if auth.PlacesDecide() {
		stands, place = "viewer", "manager" // the first, whatever they are
	}
	me := pg.api(dev, "query", "currentUser", nil)
	if me.code != "" || len(me.rows) != 1 || me.rows[0]["role"] != stands || me.rows[0]["displayName"] != "developer-one" {
		t.Fatalf("currentUser as the developer: %d rows, refused %q", len(me.rows), me.code)
	}
	accounts, _ := pg.one(dev, "builtin", "myAccounts", nil)["accounts"].([]any)
	if self := listed(accounts, "accountId", "self"); self["role"] != place {
		t.Fatalf("myAccounts as the developer: %d accounts, self %v", len(accounts), self)
	}
	screenArgs := func(more map[string]any) map[string]any {
		args := map[string]any{"accountId": "self", "screen": "identity/sign-in"}
		for k, v := range more {
			args[k] = v
		}
		return args
	}
	list := pg.one(dev, "builtin", "interfaceVersionList", screenArgs(nil))
	if listed, _ := list["versions"].([]any); len(listed) != 8 || list["mayManage"] != true {
		t.Fatalf("interfaceVersionList as the developer: %d versions, mayManage %v", len(listed), list["mayManage"])
	}
	generated := pg.one(dev, "builtin", "interfaceVersionGenerate", screenArgs(nil))
	made, _ := generated["versions"].([]any)
	if len(made) != 12 || generated["generated"] != float64(4) {
		t.Fatalf("interfaceVersionGenerate as the developer: %d versions, %v generated", len(made), generated["generated"])
	}
	chosen, _ := made[8].(map[string]any)
	g, _ := chosen["id"].(string)
	if chosen["made"] != "rules" || g == "" {
		t.Fatalf("the first generated version is made %v", chosen["made"])
	}
	if selected := pg.one(dev, "builtin", "interfaceDefaultSelect", screenArgs(map[string]any{"versionId": g})); selected["default"] != g || selected["chosen"] != g {
		t.Fatalf("interfaceDefaultSelect as the developer: default %v", selected["default"])
	}
	if look := pg.one(dev, "builtin", "interfaceAppearanceSet", map[string]any{"accountId": "self", "look": "paper", "draw": "plain"}); look["look"] != "paper" {
		t.Fatalf("interfaceAppearanceSet as the developer: look %v", look["look"])
	}
	t.Logf("the API, called as the page calls it with the developer's token and no credentials: currentUser is the developer, myAccounts has self as developer, interfaceVersionList 8 starters, interfaceVersionGenerate 4 more, interfaceDefaultSelect chose the generated %s…, interfaceAppearanceSet set paper", g[:12])

	// 6. A signed-out visitor sees it.
	var seen struct {
		Version     string          `json:"version"`
		Arrangement json.RawMessage `json:"arrangement"`
		Look        struct {
			ID string `json:"id"`
		} `json:"look"`
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		a := askNode(t, ctx, public, http.MethodGet, "/_interface/view?screen=identity/sign-in", nil)
		if a.status != http.StatusOK || json.Unmarshal(a.body, &seen) != nil {
			t.Fatalf("the view of identity/sign-in on the test's sites node: %d", a.status)
		}
		if seen.Version == g && seen.Look.ID == "paper" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a signed-out visitor sees version %q and look %q, want %q and paper", seen.Version, seen.Look.ID, g)
		}
		time.Sleep(500 * time.Millisecond)
	}
	var arrangement any
	if json.Unmarshal(seen.Arrangement, &arrangement) != nil || !sameJSON(arrangement, chosen["arrangement"]) {
		t.Fatal("a signed-out visitor sees the chosen version's id with another arrangement")
	}
	t.Logf("a signed-out visitor: /_interface/view?screen=identity/sign-in on the sites node has the arrangement of %s… and the look paper", g[:12])

	// 7. A viewer placed in the account likes it through the same calls, and
	// may not choose the default.
	code := enrolment(t, ctx, owner, "viewer-one", "viewer")
	joins(t, ctx, owner, "viewer-one")
	viewer := pg.addPasskey("the viewer", code)
	pg.signInAt(viewer)
	liked := pg.one(viewer, "builtin", "interfaceVersionVote", screenArgs(map[string]any{"versionId": g, "value": "like"}))
	versions, _ := liked["versions"].([]any)
	if mine := listed(versions, "id", g); liked["mayManage"] != false || mine["mine"] != "like" || mine["likes"] != float64(1) {
		t.Fatalf("the viewer's like is not in the list it got back: mayManage %v, mine %v, likes %v", liked["mayManage"], mine["mine"], mine["likes"])
	}
	if r := pg.api(viewer, "builtin", "interfaceDefaultSelect", screenArgs(map[string]any{"versionId": made[9].(map[string]any)["id"]})); r.code != "PermissionDenied" || r.protocol != "capability_not_held" || len(r.rows) != 0 {
		t.Fatalf("interfaceDefaultSelect as the viewer: %d rows, refused %q %q", len(r.rows), r.code, r.protocol)
	}
	t.Log("the viewer, placed in acct-self, added a passkey and signed in at the page; its like is kept; interfaceDefaultSelect is refused with PermissionDenied capability_not_held")

	// Somebody without a place still signs in. The page says so by the code of the refusal, and by
	// that alone: what it reads on every path has it.
	if auth.PlacesDecide() {
		hasNoPlace(t, "viewer-one")
		pg.signInAt(viewer)
		if r := pg.api(viewer, "query", "currentUser", nil); r.code != "" || len(r.rows) != 1 || r.rows[0]["displayName"] != "viewer-one" {
			t.Errorf("currentUser without a place: %v, refused %q %q", r.rows, r.code, r.protocol)
		}
		if mine, _ := pg.one(viewer, "builtin", "myAccounts", nil)["accounts"].([]any); len(mine) != 0 {
			t.Errorf("myAccounts without a place: %v", mine)
		}
		for name, args := range map[string]map[string]any{
			"interfaceViewRead": {"accountId": "self", "screen": "os/home"}, "interfaceLookRead": {"accountId": "self"}, "deployablesInventory": {"accountId": "self"},
		} {
			if r := pg.api(viewer, "builtin", name, args); r.code != "PermissionDenied" || r.protocol != "no_place" || len(r.rows) != 0 {
				t.Errorf("%s without a place: %d rows, refused %q %q", name, len(r.rows), r.code, r.protocol)
			}
		}
		t.Log("the viewer, taken out of the organization, signs in and reads their own row and no account; everything else is refused with PermissionDenied no_place")
	}

	// 9. The sandbox, while the developer is signed in: a draft site, opened
	// through the page with the token of the developer's sign-in.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const draft = "shell-draft"
	const candidate = "the draft's candidate"
	ref, err := sites.UploadBundle(ctx, files, draft, map[string][]byte{"index.html": []byte(candidate)})
	if err != nil {
		t.Fatal(err)
	}
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", map[string]any{
		"siteId": draft, "hostname": draft + ".example.test", "accountId": "self", "kind": "static", "bundleRef": ref, "status": "draft"}))
	owner.mustRows(t, ctx, "setSiteCandidate", call(t, "mutation setSiteCandidate", map[string]any{"siteId": draft, "candidateRef": ref}))
	opened := checkSandboxBrowserWay(t, ctx, public, "test--"+draft+".example.test", "https://"+identityHost+"/auth/webauthn/login/begin", func(args map[string]any) (string, error) {
		r := pg.api(dev, "builtin", "siteSandboxAuthorizeBrowser", args)
		if r.code != "" || len(r.rows) != 1 {
			return "", fmt.Errorf("%d rows, refused %q %q", len(r.rows), r.code, r.protocol)
		}
		ticket, _ := r.rows[0]["ticket"].(string)
		return ticket, nil
	})
	if string(opened) != candidate {
		t.Fatalf("the sandbox opened %d bytes that are not the draft's candidate", len(opened))
	}
	t.Log("the sandbox: a navigation to the draft's sandbox host went to https://os.test/sandbox#…, the developer's token got a ticket, the POST with it was 204, and the draft's candidate opened")

	// 8. Sign-out: logout clears the cookies, and a refresh then is 401.
	kept := map[string]*http.Cookie{}
	for name, c := range dev.cookies {
		kept[name] = c
	}
	out := pg.signIn("the developer: logout", dev, "/auth/logout", "", nil)
	if out.status != http.StatusNoContent || len(dev.cookies) != 0 {
		t.Fatalf("logout: %d, %d cookies left", out.status, len(dev.cookies))
	}
	dev.cookies = kept
	again := pg.signIn("the developer: refresh after logout", dev, "/auth/refresh", "", nil)
	var refusal struct {
		Error string `json:"error"`
	}
	if again.status != http.StatusUnauthorized || json.Unmarshal(again.body, &refusal) != nil || refusal.Error != "invalid_grant" {
		t.Fatalf("refresh after logout: %s", said(again))
	}
	if a := (pageRequest{method: http.MethodPost, address: apiURL, host: apiHost, path: "/memql/query", origin: shellOrigin, authorization: "Bearer " + dev.token,
		body: map[string]any{"query": call(t, "query currentUser", nil), "variables": map[string]any{}}}).send(t, ctx); a.status != http.StatusUnauthorized {
		t.Fatalf("the API with the token of the ended session: %d", a.status)
	}
	t.Log("sign-out: logout is 204 and clears memql_admin, memql_refresh and memql_session; a refresh with the old cookies is then 401 invalid_grant, and the API refuses the old token with 401")
}
