package sites

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"

	"github.com/MemQL/OS/internal/publicerror"
)

// A notice must work without any files, scripts or settings from the site.
const noticeStyle = `body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f6f8fa;color:#182b36;font:100%/1.6 system-ui,sans-serif}
main{width:min(28rem,84vw);padding:3rem 0}
main:before{content:"";display:block;width:2.75rem;height:.3rem;background:#147665;border-radius:1rem}
h1{font-size:clamp(1.7rem,5vw,2.2rem);line-height:1.2;letter-spacing:-.035em;margin:1.2rem 0 .75rem}
p{margin:0;color:#465b65;font-size:1.075rem}
code{display:block;margin-top:1rem;overflow-wrap:anywhere;font-size:clamp(.7rem,3.5vw,.9rem);user-select:all}`

var noticePolicy = func() string {
	hash := sha256.Sum256([]byte(noticeStyle))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
}()

func noticeHeaders(h http.Header) {
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", noticePolicy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
}

// Only fixed copy and an optional server-generated hexadecimal reference
// belong here. Never interpolate a request, site field or underlying error.
func notice(w http.ResponseWriter, r *http.Request, status int, title, message, id string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if id != "" {
		id = "<code>" + id + "</code>"
	}
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title><style>%s</style></head><body><main><h1>%s</h1><p>%s</p>%s</main></body></html>`, title, noticeStyle, title, message, id)
}

// StoreSetupRequired intercepts navigation, including client-side routes.
// Don't send an HTML success response to a script or other asset request.
func StoreSetupRequired(w http.ResponseWriter, r *http.Request) {
	noticeHeaders(w.Header())
	dest := r.Header.Get("Sec-Fetch-Dest")
	navigation := dest == "document"
	if dest == "" {
		ext := strings.ToLower(path.Ext(r.URL.Path))
		navigation = ext == "" || ext == ".html" || ext == ".htm" || strings.Contains(r.Header.Get("Accept"), "text/html")
	}
	if !navigation {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	notice(w, r, http.StatusOK, "Store setup required", "Assign and connect a Shopify store to make this storefront available.", "")
}

// unavailable is for a visitor of the website, who knows nobody of the instance.
const unavailable = "Something went wrong. Tell whoever runs this website, with this reference."

// Unavailable records the failing operation privately, without logging a
// credential, request URL or error returned by an external service.
func Unavailable(w http.ResponseWriter, r *http.Request, operation string) {
	id := publicerror.NewID()
	slog.ErrorContext(r.Context(), "site unavailable", "error_id", id, "operation", operation)
	noticeHeaders(w.Header())
	w.Header().Set("X-Error-ID", id)
	if r.URL.Path == "/runtime-config.json" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			b, _ := publicerror.Marshal(id)
			_, _ = w.Write(b)
		}
		return
	}
	notice(w, r, http.StatusServiceUnavailable, "Site unavailable", unavailable, id)
}
