package sites

import (
	_ "embed"
	"net/http"
	"strings"
)

// The page that takes a sandbox ticket on the sandbox's own address. A person
// is sent here by the sign-in page with the ticket in the address's fragment,
// which never reaches a server; the script exchanges it for a pass.
var (
	//go:embed enter.html
	enterPage []byte
	//go:embed enter.js
	enterScript []byte
)

type enterAsset struct {
	media string
	data  []byte
}

// enterFile is the page or its script a GET asks for by its exact address,
// with no query, or nil.
func enterFile(r *http.Request) *enterAsset {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return nil
	}
	switch r.URL.EscapedPath() {
	case SandboxEnterPath:
		return &enterAsset{"text/html; charset=utf-8", enterPage}
	case SandboxEnterPath + ".js":
		return &enterAsset{"text/javascript; charset=utf-8", enterScript}
	}
	return nil
}

func serveEnterFile(w http.ResponseWriter, r *http.Request) {
	file := enterFile(r)
	// Neither file holds an inline style, so the page needs none.
	policy := w.Header().Get("Content-Security-Policy")
	w.Header().Set("Content-Security-Policy", strings.Replace(policy, "style-src 'self' 'unsafe-inline'", "style-src 'self'", 1))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", file.media)
	_, _ = w.Write(file.data)
}
