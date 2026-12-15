package shopper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var allRefusalPages = []refusalPage{notAvailable, tooLarge, rateLimited, crossOrigin}

func TestRefusalPage(t *testing.T) {
	want := map[string]struct {
		code   string
		status int
	}{
		"notAvailable": {"not_available", http.StatusNotFound},
		"tooLarge":     {"too_large", http.StatusRequestEntityTooLarge},
		"rateLimited":  {"rate_limited", http.StatusTooManyRequests},
		"crossOrigin":  {"origin", http.StatusForbidden},
	}
	kinds := map[string]refusalPage{
		"notAvailable": notAvailable, "tooLarge": tooLarge,
		"rateLimited": rateLimited, "crossOrigin": crossOrigin,
	}
	for name, k := range kinds {
		rec := httptest.NewRecorder()
		refuse(rec, k)
		if rec.Code != want[name].status {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, want[name].status)
		}
		if got := rec.Header().Get("X-Memql-Shopper-Refusal"); got != want[name].code {
			t.Errorf("%s: refusal header = %q, want %q", name, got, want[name].code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q", name, got)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type = %q", name, got)
		}
	}
}

func TestEveryRefusalPageIsUnindexableAndScriptless(t *testing.T) {
	for _, k := range allRefusalPages {
		rec := httptest.NewRecorder()
		refuse(rec, k)
		if got := rec.Header().Get("X-Robots-Tag"); !strings.Contains(got, "noindex") {
			t.Errorf("%s: X-Robots-Tag = %q, want noindex", k.code, got)
		}
		body := rec.Body.String()
		if strings.Contains(body, "<script") {
			t.Errorf("%s: the page carries a script", k.code)
		}
		for _, forbidden := range []string{"MemQL", "memql", "Shopify"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s: the page names %q on a site's own domain", k.code, forbidden)
			}
		}
		if !strings.Contains(body, k.remedy) {
			t.Errorf("%s: the page does not say what to do about it", k.code)
		}
	}
}

func TestRefusalPagesAreConstantText(t *testing.T) {
	for _, k := range allRefusalPages {
		a, b := httptest.NewRecorder(), httptest.NewRecorder()
		refuse(a, k)
		refuse(b, k)
		if a.Body.String() != b.Body.String() {
			t.Errorf("%s: the page differs between renderings", k.code)
		}
	}
}
