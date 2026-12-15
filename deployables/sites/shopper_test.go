package sites

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
)

// countingFiles counts the reads of a site's files.
type countingFiles struct {
	files interface {
		ReadWithLimit(context.Context, string, int64) ([]byte, error)
	}
	reads int
}

func (f *countingFiles) ReadWithLimit(ctx context.Context, key string, limit int64) ([]byte, error) {
	f.reads++
	return f.files.ReadWithLimit(ctx, key, limit)
}

// surfaceCall is one request the surface was handed.
type surfaceCall struct {
	r       *http.Request
	row     app.Row
	sandbox bool
}

// surfaceSpy records what the surface is handed, and answers as a form does.
func surfaceSpy(calls *[]surfaceCall) func(http.ResponseWriter, *http.Request, app.Row, bool) {
	return func(w http.ResponseWriter, r *http.Request, row app.Row, sandbox bool) {
		*calls = append(*calls, surfaceCall{r, row, sandbox})
		w.WriteHeader(http.StatusSeeOther)
	}
}

// surfaceSite is a site whose forms and reads are on, with a live store and a
// sandbox store.
func surfaceSite() app.Row {
	return app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
		"hostname": "demo.example.test", "kind": "shopify_storefront", "status": "live", "accountId": "self",
		"ownerUserId": "v1:identity:user:owner", "shopperForms": true,
		"bundleRef": "blob://sites/demo/vlive", "candidateRef": "blob://sites/demo/vtest",
		"binding": map[string]any{"storeId": "live"}, "previewBinding": map[string]any{"storeId": "test"},
	}}
}

type arrivedKey struct{}

// The surface is handed the request as it arrived, its context included, and
// the site as the node found it for the request's host: the site's own row at
// its hostname, the same row answering at a custom domain, and on the sandbox
// host the sandbox's own view of it, whose store is the preview binding's.
func TestTheSurfaceGetsTheRequestAndTheSiteAsFound(t *testing.T) {
	const own, domain, sandbox = "demo.example.test", "www.example.com", "test--demo.example.test"
	site := surfaceSite()
	var calls []surfaceCall
	gated := 0
	h := Handler{
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) { return site, host == own, nil },
		Alias:  func(_ context.Context, host string) (app.Row, bool, error) { return site, host == domain, nil },
		AuthorizeSandbox: func(_ http.ResponseWriter, _ *http.Request, row app.Row) bool {
			gated++
			if row.Fields["hostname"] != own {
				t.Fatalf("the gate was asked about %v, want the site's own row", row.Fields["hostname"])
			}
			return true
		},
		Shopper: surfaceSpy(&calls),
	}
	for _, tc := range []struct {
		host    string
		sandbox bool
		store   string
	}{{own, false, "live"}, {domain, false, "live"}, {sandbox, true, "test"}} {
		for target, method := range map[string]string{"/_memql/forms/app/form": http.MethodPost, "/_memql/reads/app/read?x=1": http.MethodGet} {
			calls = nil
			req := httptest.NewRequest(method, "https://"+tc.host+target, nil)
			req = req.WithContext(context.WithValue(req.Context(), arrivedKey{}, "as it arrived"))
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusSeeOther || len(calls) != 1 {
				t.Fatalf("%s %s%s = %d after %d surface calls, want it handed to the surface once", method, tc.host, target, rr.Code, len(calls))
			}
			got := calls[0]
			if got.r != req || got.r.Context().Value(arrivedKey{}) != "as it arrived" {
				t.Fatalf("%s%s: the surface was handed another request than the one that arrived", tc.host, target)
			}
			if account, stated := auth.CallAccountFromContext(got.r.Context()); stated {
				t.Fatalf("%s%s: the sites node stated the call account %q", tc.host, target, account)
			}
			if account, marked := auth.UnattendedAccountFromContext(got.r.Context()); marked {
				t.Fatalf("%s%s: the sites node marked unattended work for %q", tc.host, target, account)
			}
			binding, _ := got.row.Fields["binding"].(map[string]any)
			if got.row.ID != site.ID || got.row.Fields["hostname"] != tc.host || got.sandbox != tc.sandbox || binding["storeId"] != tc.store {
				t.Fatalf("%s%s: the surface got site %s at %v (sandbox %t) with store %v, want %s at %s (sandbox %t) with store %s",
					tc.host, target, got.row.ID, got.row.Fields["hostname"], got.sandbox, binding["storeId"], site.ID, tc.host, tc.sandbox, tc.store)
			}
			for _, field := range []string{"ownerUserId", "accountId", "shopperForms"} {
				if got.row.Fields[field] != site.Fields[field] {
					t.Fatalf("%s%s: the surface got %s %v, want the site's %v", tc.host, target, field, got.row.Fields[field], site.Fields[field])
				}
			}
		}
	}
	if gated != 2 {
		t.Fatalf("the gate was asked %d times, want once for each sandbox request", gated)
	}
	if site.Fields["hostname"] != own {
		t.Fatalf("the stored row changed: %v", site.Fields["hostname"])
	}
}

// A sandbox visitor the gate turns away never reaches the surface: the gate's
// own answer stands.
func TestTheGateComesBeforeTheSurface(t *testing.T) {
	site := surfaceSite()
	site.Fields["status"] = "draft"
	var calls []surfaceCall
	h := Handler{
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
			return site, host == "demo.example.test", nil
		},
		AuthorizeSandbox: func(w http.ResponseWriter, _ *http.Request, _ app.Row) bool {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		},
		Shopper: surfaceSpy(&calls),
	}
	for _, target := range []string{"/_memql/forms/app/form", "/_memql/reads/app/read"} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(method, "https://test--demo.example.test"+target, nil))
			if rr.Code != http.StatusUnauthorized || len(calls) != 0 {
				t.Fatalf("%s %s = %d after %d surface calls, want the gate's 401 and no call", method, target, rr.Code, len(calls))
			}
		}
	}
}

// Where no site is served, a form or read path answers exactly as it did
// before the surface was wired, which is how every other system path answers:
// a plain 404 that no cache keeps, with no refusal header. A prober learns
// nothing from a host that is no site, a deleted site, a draft or an archived
// site outside its sandbox, a host its site no longer holds, or a sandbox host
// that cannot be one.
func TestASurfacePathWhereNoSiteIsServedAnswersAsToday(t *testing.T) {
	const own = "demo.example.test"
	site := func(field string, value any) app.Row {
		row := surfaceSite()
		row.Fields[field] = value
		return row
	}
	for _, tc := range []struct {
		name, host string
		row        app.Row
		found      bool
		gate       bool
	}{
		{"a host that is no site", "unknown.example.test", app.Row{}, false, true},
		{"a custom domain nothing serves", "www.example.com", app.Row{}, false, true},
		{"the sandbox of a host that is no site", "test--unknown.example.test", app.Row{}, false, true},
		{"a deleted site", own, site("deleted", true), true, true},
		{"a deleted site's sandbox", "test--" + own, site("deleted", true), true, true},
		{"a draft outside its sandbox", own, site("status", "draft"), true, true},
		{"an archived site", own, site("status", "archived"), true, true},
		{"an archived site's sandbox", "test--" + own, site("status", "archived"), true, true},
		{"a status the node does not know", own, site("status", "paused"), true, true},
		{"a host its site no longer holds", own, site("hostname", "moved.example.test"), true, true},
		{"a sandbox host that cannot be one", "test--test--" + own, surfaceSite(), true, true},
		{"a sandbox with no gate", "test--" + own, surfaceSite(), true, false},
		{"a hostname that is not one", "-demo.example.test", surfaceSite(), true, true},
	} {
		var calls []surfaceCall
		gated := 0
		h := Handler{
			Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
				return tc.row, tc.found && host == own, nil
			},
			Alias: func(context.Context, string) (app.Row, bool, error) { return app.Row{}, false, nil },
		}
		if tc.gate {
			h.AuthorizeSandbox = func(http.ResponseWriter, *http.Request, app.Row) bool { gated++; return true }
		}
		for _, target := range []string{"/_memql/forms/app/form", "/_memql/reads/app/read"} {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
				answer := func(surface func(http.ResponseWriter, *http.Request, app.Row, bool)) *httptest.ResponseRecorder {
					h.Shopper = surface
					rr := httptest.NewRecorder()
					h.ServeHTTP(rr, httptest.NewRequest(method, "https://"+tc.host+target, nil))
					return rr
				}
				before, after := answer(nil), answer(surfaceSpy(&calls))
				if after.Code != before.Code || after.Body.String() != before.Body.String() || !reflect.DeepEqual(after.Header(), before.Header()) {
					t.Fatalf("%s: %s %s with the surface wired = %d %v %q, want what it answered before: %d %v %q",
						tc.name, method, target, after.Code, after.Header(), after.Body, before.Code, before.Header(), before.Body)
				}
				if after.Code != http.StatusNotFound || after.Header().Get("X-Memql-Shopper-Refusal") != "" {
					t.Fatalf("%s: %s %s = %d with refusal %q, want a plain 404", tc.name, method, target, after.Code, after.Header().Get("X-Memql-Shopper-Refusal"))
				}
			}
		}
		if len(calls) != 0 || gated != 0 {
			t.Fatalf("%s: the surface was called %d times and the gate %d times, want neither", tc.name, len(calls), gated)
		}
	}
	// The answer every other system path gives, so "as before" is that answer.
	h := Handler{
		Lookup:           func(context.Context, string) (app.Row, bool, error) { return surfaceSite(), true, nil },
		AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
	}
	for _, host := range []string{own, "test--" + own} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "https://"+host+"/_memql/forms/app/form", nil))
		if rr.Code != http.StatusNotFound || rr.Header().Get("Cache-Control") != "no-store" || rr.Body.String() != "404 page not found\n" {
			t.Fatalf("%s: a system path with no surface wired = %d %q %q", host, rr.Code, rr.Header().Get("Cache-Control"), rr.Body)
		}
	}
}

// A paused site, or one the node cannot look up, answers a form or read path
// as it answers every other path of the site: 503, and the surface is never
// asked.
func TestAPausedOrUnreadableSiteAnswersItsSurfaceAsAnyPath(t *testing.T) {
	paused := surfaceSite()
	paused.Fields["status"] = "disabled"
	for name, lookup := range map[string]func(context.Context, string) (app.Row, bool, error){
		"a paused site":            func(context.Context, string) (app.Row, bool, error) { return paused, true, nil },
		"a site lookup that fails": func(context.Context, string) (app.Row, bool, error) { return app.Row{}, false, errors.New("down") },
	} {
		var calls []surfaceCall
		h := Handler{
			Lookup:           lookup,
			AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
			Shopper:          surfaceSpy(&calls),
		}
		for _, host := range []string{"demo.example.test", "test--demo.example.test"} {
			for _, target := range []string{"/", "/_memql/forms/app/form", "/_memql/reads/app/read"} {
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "https://"+host+target, nil))
				if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Cache-Control") != "private, no-store" || rr.Header().Get("X-Error-ID") == "" {
					t.Fatalf("%s: GET %s%s = %d %q, want the 503 notice every path of the site answers", name, host, target, rr.Code, rr.Header().Get("Cache-Control"))
				}
			}
		}
		if len(calls) != 0 {
			t.Fatalf("%s: the surface was called %d times", name, len(calls))
		}
	}
}
