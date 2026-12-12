package sites

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/filestore"
)

func TestOnlyExecutableInlineScriptsInTheResolvedDocumentEnterItsPolicy(t *testing.T) {
	const (
		host  = "demo.example.test"
		one   = "'sha256-HyBrEcI+KMwlDe1/wAmNOCOoRnpUNA8axOU1y4VEST8='" // x=1
		two   = "'sha256-UhmjnsS5y53J5R2rogJZ1Nssebi34s+ck3+meO17Kik='" // console.log("x")
		lf    = "'sha256-J8+4/wmqNoqVGih0Xof49bzVEIwR8aHhR5HvZK1wlzY='" // LF, alert(1), LF
		inert = `<!-- <script>ignored</script> -->
			<template><script>inTemplate</script></template>
			<textarea><script>inText</script></textarea>
			<noscript><script>noScript</script></noscript>
			<div title="<script>inAttribute</script>"></div>
			<script type="application/ld+json">{"public":true}</script>
			<script type="text/template">templateText</script>
			<script type="application/json">data</script>
			<script type="module" SRC="/external.js">external</script>
			<script src="">emptyURL</script><script>  </script>
			<script>unclosed`
	)
	files, err := filestore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
		"hostname": host, "status": "live", "kind": "shopify_storefront", "resolutionTail": "fallback",
	}}
	var many strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&many, "<script>x=%d</script>", i)
	}
	public, err := UploadBundle(context.Background(), files, site.ID, map[string][]byte{
		"index.html":   []byte(`<script>x=1</script><script type="MODULE">console.log("x")</script><script>x=1</script>` + inert),
		"article.html": []byte("<script type='text/javascript'>\r\nalert(1)\r</script>"),
		"data.html":    []byte(inert),
		"text.txt":     []byte(`<script>x=1</script>`),
		"large.html":   []byte(many.String()),
	})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := UploadBundle(context.Background(), files, site.ID, map[string][]byte{
		"index.html": []byte(`<SCRIPT data-info=" src=example">console.log("x")</SCRIPT>`),
	})
	if err != nil {
		t.Fatal(err)
	}
	site.Fields["bundleRef"], site.Fields["candidateRef"] = public, candidate
	h := Handler{Files: files,
		// Exercise an admitted storefront. The runtime allows its bundle through.
		Runtime:          func(http.ResponseWriter, *http.Request, app.Row) bool { return false },
		Lookup:           func(_ context.Context, name string) (app.Row, bool, error) { return site, name == host, nil },
		AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
	}
	for _, tc := range []struct{ host, path, hashes string }{
		{host, "/", one + " " + two},
		{host, "/missing-page", one + " " + two},
		{host, "/article", lf},
		{host, "/data", ""},
		{host, "/text.txt", ""},
		{host, "/large", ""},
		{"test--" + host, "/missing-page", two},
	} {
		for _, method := range []string{"GET", "HEAD"} {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(method, "https://"+tc.host+tc.path, nil))
			policy := rr.Header().Get("Content-Security-Policy")
			want := "script-src 'self'"
			if tc.hashes != "" {
				want += " " + tc.hashes
			}
			if rr.Code != 200 || !strings.Contains(policy, "; "+want+";") ||
				strings.Count(policy, "script-src") != 1 || !strings.Contains(policy, "frame-ancestors 'none'") ||
				strings.Count(policy, "sha256-") != strings.Count(tc.hashes, "sha256-") {
				t.Errorf("%s %s%s = %d, wrong policy %q", method, tc.host, tc.path, rr.Code, policy)
			}
		}
	}
}
