package sites

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/shopper"
)

// Use only self-declared automation indicators. Never retain the header.
func declaredBot(agent string) bool {
	lower := strings.ToLower(agent)
	return strings.Contains(lower, "bot") || strings.Contains(lower, "spider") || strings.Contains(lower, "crawler") || strings.Contains(lower, "headlesschrome")
}

type Handler struct {
	Audience func(http.ResponseWriter, *http.Request, string, string)
	Observe  func(string, string, int, int64, time.Duration, bool)
	Lookup   func(context.Context, string) (app.Row, bool, error)
	// Alias finds the site a live custom domain serves, for a host that no
	// site holds. It is asked for production only: a sandbox never answers at
	// a custom domain.
	Alias func(context.Context, string) (app.Row, bool, error)
	Files interface {
		ReadWithLimit(context.Context, string, int64) ([]byte, error)
	}
	Runtime func(http.ResponseWriter, *http.Request, app.Row) bool
	// AuthorizeSandbox checks every request and writes the response on refusal
	// or ticket exchange. Without a gate no sandbox is served.
	AuthorizeSandbox func(http.ResponseWriter, *http.Request, app.Row) bool
	// Shopper answers a request for one of a site's forms or reads, whatever
	// its method, once the site is found and served at the request's host and,
	// on its sandbox host, the visitor admitted; and a request for one of the
	// pages apps register, the same way, on a production host alone. row is
	// the site as found for that host: on a sandbox host, the sandbox's own
	// view, whose binding is the preview binding. Without it those paths are
	// refused as every other system path is.
	Access  func(http.ResponseWriter, *http.Request, app.Row)
	Shopper func(w http.ResponseWriter, r *http.Request, row app.Row, sandbox bool)
}

const (
	SystemPath       = "/_memql"
	SandboxEnterPath = SystemPath + "/sandbox/enter"
	SandboxPrefix    = "test--"
)

// SandboxHost returns the reserved sibling of a canonical site hostname.
func SandboxHost(host string) string {
	if h, err := memql.CanonicalHostname(host); err != nil || host != h || strings.HasPrefix(host, SandboxPrefix) {
		return ""
	}
	name, err := memql.CanonicalHostname(SandboxPrefix + host)
	if err != nil {
		return ""
	}
	return name
}

// Use a request-local view. A missing candidate, setting or store must never
// take its value from the public site, even when the site is already live.
// The owner and the switch of the site's forms and reads are the site's own on
// either host.
func sandboxRow(site app.Row, host string) app.Row {
	fields := site.Fields
	return app.Row{ID: site.ID, Fields: map[string]any{
		"hostname": host, "kind": fields["kind"], "resolutionTail": fields["resolutionTail"],
		"accountId": fields["accountId"], "bundleRef": fields["candidateRef"],
		"binding": fields["previewBinding"], "settings": fields["sandboxSettings"],
		"storeSettings": fields["storeSettings"],
		"ownerUserId":   fields["ownerUserId"], "shopperForms": fields["shopperForms"],
	}}
}

// aliasRow is a request-local view of a site at one of its custom domains:
// the site as it is, answering at the request's host.
func aliasRow(site app.Row, host string) app.Row {
	fields := make(map[string]any, len(site.Fields))
	for k, v := range site.Fields {
		fields[k] = v
	}
	fields["hostname"] = host
	return app.Row{ID: site.ID, Fields: fields}
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host, err := memql.CanonicalHostname(host)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	lookup, sandbox := strings.CutPrefix(host, SandboxPrefix)
	if sandbox {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Content-Security-Policy", w.Header().Get("Content-Security-Policy")+"; worker-src 'none'")
		if h.AuthorizeSandbox == nil || SandboxHost(lookup) != host {
			http.NotFound(w, r)
			return
		}
	}
	// The bundle cannot implement missing system calls. Check the decoded
	// path before looking up either runtime settings or a fallback page.
	route := path.Clean(r.URL.Path)
	exchange := r.Method == http.MethodPost && r.URL.EscapedPath() == SandboxEnterPath
	page := sandbox && enterFile(r) != nil
	// A site's forms and reads, and the pages apps register, are the system
	// calls this node implements. The surface answers them, and decides their
	// method, after the same checks as any other request. A page is never
	// served on a sandbox host: there its path is refused as every other
	// system path is, before the site is looked up or the visitor admitted.
	_, shopperPath := shopper.IsSurfacePath(route)
	surface := (shopperPath || !sandbox && shopper.IsPagePath(route)) && h.Shopper != nil
	access := !sandbox && h.Access != nil && route == r.URL.EscapedPath() && (route == SystemPath+"/access" || route == SystemPath+"/access/guest" || route == SystemPath+"/access/leave" || route == SystemPath+"/access/call")
	audience := !sandbox && h.Audience != nil && r.Method == "POST" && r.URL.EscapedPath() == SystemPath+"/audience"
	if !access && !audience && !exchange && !page && !surface && (route == SystemPath || strings.HasPrefix(route, SystemPath+"/")) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	if surface || access {
		// No cache keeps an answer to a system path, so where no site is
		// served a surface path answers exactly as every other one does.
		w.Header().Set("Cache-Control", "no-store")
	}
	enter := sandbox && exchange
	if !access && !audience && !enter && !surface && r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	start := time.Now()
	alias := false
	row, found, err := h.Lookup(r.Context(), lookup)
	if err == nil && !found && !sandbox && h.Alias != nil {
		row, found, err = h.Alias(r.Context(), lookup)
		if found {
			alias = true
			row = aliasRow(row, lookup)
		}
	}
	if err != nil {
		Unavailable(w, r, "site lookup")
		return
	}
	if !found || row.Fields["hostname"] != lookup || row.Fields["deleted"] == true {
		http.NotFound(w, r)
		return
	}
	if alias && h.Observe != nil {
		counter := &counted{ResponseWriter: w}
		w = counter
		account, _ := row.Fields["accountId"].(string)
		defer func() {
			if counter.status == 0 {
				counter.status = http.StatusOK
			}
			h.Observe(account, siteSegment(row.ID), counter.status, counter.size, time.Since(start), declaredBot(r.UserAgent()))
		}()
	}
	if row.Fields["status"] == "disabled" {
		Unavailable(w, r, "site disabled")
		return
	}
	if row.Fields["status"] != "live" && !(sandbox && row.Fields["status"] == "draft") {
		http.NotFound(w, r)
		return
	}
	if access {
		h.Access(w, r, row)
		return
	}
	if audience {
		settings, _ := row.Fields["settings"].(map[string]any)
		if !alias || settings["consentBanner"] != "on" || settings["audienceAnalytics"] != "on" {
			http.NotFound(w, r)
			return
		}
		account, _ := row.Fields["accountId"].(string)
		h.Audience(w, r, account, siteSegment(row.ID))
		return
	}
	if page {
		// A browser opens this page before it holds a pass.
		serveEnterFile(w, r)
		return
	}
	if sandbox {
		if !h.AuthorizeSandbox(w, r, row) {
			return
		}
		if enter {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		row = sandboxRow(row, host)
	}
	if surface {
		h.Shopper(w, r, row, sandbox)
		return
	}
	ref, _ := row.Fields["bundleRef"].(string)
	prefix, ok := BundlePrefix(row.ID, ref)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if h.Runtime == nil && row.Fields["kind"] == packages.KindStorefront {
		Unavailable(w, r, "storefront runtime missing")
		return
	}
	if h.Runtime != nil && h.Runtime(w, r, row) {
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if !filestore.ValidKey(name) {
		http.NotFound(w, r)
		return
	}
	read := func(key string) ([]byte, error) {
		return h.Files.ReadWithLimit(r.Context(), prefix+key, packages.DefaultMaxFileBytes)
	}
	data, err := read(name)
	if errors.Is(err, filestore.ErrNotFound) && path.Ext(name) == "" {
		for _, candidate := range []string{name + "/index.html", name + ".html"} {
			data, err = read(candidate)
			if err == nil {
				name = candidate
				break
			}
			if !errors.Is(err, filestore.ErrNotFound) {
				Unavailable(w, r, "file lookup")
				return
			}
		}
	}
	tail, _ := row.Fields["resolutionTail"].(string)
	if errors.Is(err, filestore.ErrNotFound) && (tail == "fallback" || tail == "" && row.Fields["kind"] != "static") {
		name = "index.html"
		data, err = read(name)
	}
	if errors.Is(err, filestore.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		Unavailable(w, r, "file read")
		return
	}
	if typ := mime.TypeByExtension(path.Ext(name)); typ != "" {
		w.Header().Set("Content-Type", typ)
		if media, _, _ := strings.Cut(typ, ";"); media == "text/html" {
			if hashes := inlineScriptHashes(data); hashes != "" {
				const script = "script-src 'self'"
				policy := w.Header().Get("Content-Security-Policy")
				w.Header().Set("Content-Security-Policy", strings.Replace(policy, script+";", script+" "+hashes+";", 1))
			}
		}
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
