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
)

type Handler struct {
	Lookup func(context.Context, string) (app.Row, bool, error)
	Files  interface {
		ReadWithLimit(context.Context, string, int64) ([]byte, error)
	}
	Runtime func(http.ResponseWriter, *http.Request, app.Row) bool
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host, err := memql.CanonicalHostname(host)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	row, found, err := h.Lookup(r.Context(), host)
	if err != nil {
		h.unavailable(w)
		return
	}
	if !found || row.Fields["hostname"] != host || row.Fields["deleted"] == true {
		http.NotFound(w, r)
		return
	}
	if row.Fields["status"] == "disabled" {
		h.unavailable(w)
		return
	}
	ref, _ := row.Fields["bundleRef"].(string)
	prefix, ok := BundlePrefix(row.ID, ref)
	if !ok || row.Fields["status"] != "live" {
		http.NotFound(w, r)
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
				h.unavailable(w)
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
		h.unavailable(w)
		return
	}
	if typ := mime.TypeByExtension(path.Ext(name)); typ != "" {
		w.Header().Set("Content-Type", typ)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func (Handler) unavailable(w http.ResponseWriter) {
	http.Error(w, "Site unavailable", http.StatusServiceUnavailable)
}
