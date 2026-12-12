package sites

import (
	"context"
	"errors"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
)

type failedFiles struct{}

func (failedFiles) ReadWithLimit(context.Context, string, int64) ([]byte, error) {
	return nil, errors.New("private file failure")
}

func TestSiteFailuresHaveOnlySafePublicReferences(t *testing.T) {
	for _, failure := range []string{"lookup", "disabled", "files"} {
		t.Run(failure, func(t *testing.T) {
			h := Handler{Files: failedFiles{}, Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
				if failure == "lookup" {
					return app.Row{}, false, errors.New("private lookup failure")
				}
				status := "live"
				if failure == "disabled" {
					status = "disabled"
				}
				return app.Row{ID: SiteConcept + ":sample", Fields: map[string]any{"hostname": host, "status": status, "kind": "static", "bundleRef": "blob://sites/sample/live/"}}, true, nil
			}}
			for _, method := range []string{"GET", "HEAD"} {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(method, "https://sample.example.test/?private", nil))
				id := w.Header().Get("X-Error-ID")
				if w.Code != 503 || !regexp.MustCompile(`^ERR-[a-f0-9]{32}$`).MatchString(id) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
					method == "GET" && (!strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), "private")) || method == "HEAD" && w.Body.Len() != 0 {
					t.Fatalf("unexpected %s error response %d %v %q", method, w.Code, w.Header(), w.Body)
				}
			}
		})
	}
}

func TestSetupNoticeIsForNavigationsOnly(t *testing.T) {
	for _, tc := range []struct {
		path, destination, accept string
		status                    int
	}{
		{"/products/item.v2", "document", "", 200},
		{"/products/item.v2", "", "text/html,application/xhtml+xml", 200},
		{"/bundle", "script", "text/html", 404},
		{"/app.js", "script", "*/*", 404},
		{"/assets/data", "empty", "application/json", 404},
		{"/service-worker", "serviceworker", "", 404},
		{"/images/logo", "image", "", 404},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Sec-Fetch-Dest", tc.destination)
		r.Header.Set("Accept", tc.accept)
		w := httptest.NewRecorder()
		StoreSetupRequired(w, r)
		if w.Code != tc.status || (w.Body.Len() != 0) != (tc.status == 200) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("%s %s returned %d with body size %d", tc.destination, tc.path, w.Code, w.Body.Len())
		}
	}
}
