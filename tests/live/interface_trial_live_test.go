//go:build live

package live

// interface_trial_live_test.go -- a disposable instance for people to try the
// owner's signed-in page. The sign-in, API and sites nodes start on a fresh
// database; the owner makes sample data through their own calls; a Fleet
// machine is paired and answers from a stand-in model, or from this Mac's
// model as trialModel says; the run says how long myApps, which Home reads,
// takes the owner; and the real page is served on a loopback address
// until the run is interrupted or LIVE_TRIAL_MINUTES (120 by default) pass. Nothing walks the page. It runs
// only with LIVE_TRIAL=on, which make interface-trial sets. While it serves,
// any program on this machine can act as the owner through that address; the
// instance holds only sample data.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/interface/web/app/build"
)

func TestInterfaceTrial(t *testing.T) {
	if os.Getenv("LIVE_TRIAL") != "on" {
		t.Skip("a trial for people: make interface-trial serves it")
	}
	// The owner's token outlives the trial by 15 minutes, and never a day.
	minutes, err := strconv.Atoi(cmp.Or(os.Getenv("LIVE_TRIAL_MINUTES"), "120"))
	if err != nil || minutes < 1 || minutes+15 > 24*60 {
		t.Fatal("LIVE_TRIAL_MINUTES is a whole number of minutes from 1 to 1425")
	}
	model, err := trialModel()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
	defer cancel()
	page, err := build.Bundle("test/trial.live.ts", false)
	if err != nil {
		t.Fatal(err)
	}

	// The instance's own domain is not example.test, so www.example.test can
	// be a website's custom domain; and the owner's token outlasts the trial.
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "interface trial"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "trial.test")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_FLEET_PREVIEW", "on")
	t.Setenv("MEMQL_FLEET_GUIDE", "on")
	t.Setenv("MEMQL_IDENTITY_ACCESS_TOKEN_TTL_SECONDS", strconv.Itoa((minutes+15)*60))
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	_, sitesHTTP, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	one := func(kind, op string, args fm) fm {
		t.Helper()
		rows := owner.mustRows(t, ctx, op, call(t, kind+" "+op, args))
		if len(rows) != 1 {
			t.Fatalf("%s answered %v", op, rows)
		}
		return rows[0]
	}

	// A second account wearing a brand kit of its own, as TestDirectoryLive
	// makes them.
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "second", "name": "Secondary"}))
	starter := one("builtin", "brandKitResolve", fm{"accountId": "second"})
	kit := one("builtin", "brandKitCreate", fm{"accountId": "second", "name": "Second look",
		"light": fm{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"},
		"dark":  fm{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}})
	one("builtin", "brandKitSelectDefault", fm{"accountId": "second", "kitId": kit["kitId"], "expectedDefaultId": starter["kitId"]})

	// Campaigns, saved as TestCampaignsLive saves them: a sender, an audience
	// that asks its people to confirm, two published templates, and a journey
	// left a draft that nothing keeps from being turned on.
	one("builtin", "campaignSaveSender", fm{"senderIdentityId": "news", "accountId": "self", "address": "news@example.test", "fromName": "Example News"})
	one("builtin", "campaignSaveAudience", fm{"audienceId": "members", "accountId": "self", "name": "Members", "confirmation": "required", "status": "active"})
	for _, template := range []fm{
		{"templateId": "confirm", "accountId": "self", "name": "Confirmation", "content": fm{"subject": "Please confirm",
			"textBody": "Confirm: {{confirmUrl}}\n\nUnsubscribe: {{unsubscribeUrl}}",
			"htmlBody": `<p><a href="{{confirmUrl}}">Confirm</a></p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}},
		{"templateId": "welcome", "accountId": "self", "name": "Welcome", "content": fm{"subject": "Welcome",
			"textBody": "Welcome.\n\nUnsubscribe: {{unsubscribeUrl}}",
			"htmlBody": `<p>Welcome.</p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`}},
	} {
		template["expectedRevision"] = fmt.Sprint(one("builtin", "campaignSaveTemplate", template)["revision"])
		template["action"] = "publish"
		if got := one("builtin", "campaignSaveTemplate", template); got["status"] != "ready" {
			t.Fatalf("publishing the template %v answered %v", template["templateId"], got)
		}
	}
	journey := one("builtin", "campaignSaveJourney", fm{"journeyId": "welcome-sequence", "accountId": "self", "name": "Welcome sequence",
		"trigger": fm{"kind": "joined", "audienceId": "members"},
		"steps": []any{
			fm{"id": "ask", "kind": "confirm", "templateId": "confirm", "senderIdentityId": "news"},
			fm{"id": "rest", "kind": "wait", "days": 3},
			fm{"id": "hello", "kind": "send", "templateId": "welcome", "senderIdentityId": "news"},
		}})
	if issues, _ := journey["issues"].([]any); journey["status"] != "draft" || len(issues) != 0 {
		t.Fatalf("the journey cannot be turned on: %v", journey)
	}

	// A website, published as TestCustomDomainLive publishes one, whose custom
	// domain waits for its DNS records.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := sites.UploadBundle(ctx, files, "website", map[string][]byte{"index.html": []byte("<!doctype html><title>Example</title><p>Example website</p>")})
	if err != nil {
		t.Fatal(err)
	}
	one("mutation", "createSite", fm{"siteId": "website", "hostname": "website.trial.test", "accountId": "self", "kind": "static", "bundleRef": bundle, "status": "live"})
	if added := one("builtin", "customDomainAdd", fm{"siteId": "website", "hostname": "www.example.test"}); added["status"] != "pending_dns" {
		t.Fatalf("customDomainAdd answered %v", added)
	}

	// Fleet's small model, and a machine named test worker, paired as
	// TestFleetMachineLive pairs one, online for the whole trial.
	for limit := time.Now().Add(15 * time.Second); ; time.Sleep(150 * time.Millisecond) {
		_, err := owner.queries.ExecuteNamed(ctx, "fleetSettings", call(t, "builtin fleetSettings", nil))
		if err == nil {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("Fleet is not ready:", err)
		}
	}
	one("builtin", "fleetSettings", fm{"models": fm{"small": []any{machine.Recommended}}})
	if model.runtime == "" {
		runtime := httptest.NewServer(http.HandlerFunc(standInModel))
		defer runtime.Close()
		model.runtime = runtime.URL
	}
	target, _ := url.Parse("http://" + sitesHTTP)
	instance := httptest.NewTLSServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = "os.test"
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}, Transport: &http.Transport{DisableKeepAlives: true}})
	defer instance.Close()
	c, err := machine.New(instance.URL, model.runtime, instance.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, model.inspect)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, key, err := c.Setup(ctx, "test worker", []string{machine.Recommended}, model.battery, func() (string, error) {
		code, _ := one("builtin", "fleetPairCode", nil)["code"].(string)
		return code, nil
	})
	if err != nil {
		t.Fatal("pairing the machine:", err)
	}
	worker := make(chan error, 1)
	go func() { worker <- c.Run(ctx, s, key, nil) }()

	// Home reads myApps on each visit: say how long it takes this owner, with
	// this instance's data, at the median and the longest of five calls.
	took := make([]time.Duration, 5)
	for i := range took {
		start := time.Now()
		discoveryRead(t, ctx, owner, "myApps", nil)
		took[i] = time.Since(start)
	}
	slices.Sort(took)
	t.Logf("myApps answered the owner in %v at the median of %d calls, and in %v at the longest.", took[len(took)/2].Round(time.Millisecond), len(took), took[len(took)-1].Round(time.Millisecond))

	server := servePage(t, page, sitesHTTP, apiHTTP, owner.token)
	t.Logf("The trial page is at %s/ and serves until interrupted (Ctrl-C) or for %d minutes.", server.URL, minutes)
	<-ctx.Done()
	<-worker
}

// servePage serves the trial's page on a loopback address of its own, as
// exerciseBrowser serves a proof's: the bundle, at / and at each workspace
// address, the page's calls to the API with the owner's token, and the rest
// from the sites node. A request must name that address, and a POST must
// come from the page.
func servePage(t *testing.T, page build.Output, sites, api, token string) *httptest.Server {
	t.Helper()
	siteURL, _ := url.Parse("http://" + sites)
	apiURL, _ := url.Parse("http://" + api)
	proxy := &httputil.ReverseProxy{Transport: &http.Transport{DisableKeepAlives: true}, Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.Header.Del("Authorization")
		if r.In.URL.Path == "/memql/query" {
			r.SetURL(apiURL)
			r.Out.Header.Del("Origin")
			r.Out.Header.Set("Authorization", "Bearer "+token)
		} else {
			r.SetURL(siteURL)
			r.Out.Host = "os.test"
			r.Out.Header.Set("X-Forwarded-Proto", "https")
		}
	}}
	mux := http.NewServeMux()
	document := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/trial.css"><div id="app"></div><script type="module" src="/trial.js"></script>`)
	}
	// The page answers at each screen's address too, as the page itself does.
	mux.HandleFunc("GET /{$}", document)
	mux.HandleFunc("GET /apps", document)
	mux.HandleFunc("GET /apps/", document)
	mux.HandleFunc("GET /trial.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(page.JS)
	})
	mux.HandleFunc("GET /trial.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Write(page.CSS)
	})
	mux.Handle("POST /memql/query", proxy)
	mux.Handle("GET /", proxy)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != r.Context().Value(http.LocalAddrContextKey).(net.Addr).String() || r.Method == "POST" && r.Header.Get("Origin") != "http://"+r.Host {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestTrialPageAtItsAddresses: the trial's page answers at every workspace
// address, as the page itself does, so that a reload or a new tab opens the
// screen there. Every other path still goes to the sites node.
func TestTrialPageAtItsAddresses(t *testing.T) {
	node := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(node.Close)
	sites := strings.TrimPrefix(node.URL, "http://")
	server := servePage(t, build.Output{JS: []byte("// trial"), CSS: []byte("/* trial */")}, sites, sites, "test-only-token")
	get := func(path string) (int, string, string) {
		res, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, res.Header.Get("Content-Type"), string(body)
	}
	status, kind, page := get("/")
	if status != http.StatusOK || kind != "text/html" || !strings.Contains(page, `src="/trial.js"`) {
		t.Fatalf("GET /: status %d, %s, %.80q", status, kind, page)
	}
	for _, path := range []string{"/apps", "/apps/", "/apps/campaigns?account=self", "/apps/campaigns/audience/row001?account=self", "/apps/campaigns/audience/row001/campaignSaveAudience.edit?account=self"} {
		if status, kind, body := get(path); status != http.StatusOK || kind != "text/html" || body != page {
			t.Errorf("GET %s: status %d, %s, %.80q", path, status, kind, body)
		}
	}
	for _, path := range []string{"/app", "/appsx", "/Apps/campaigns", "/x/apps/campaigns"} {
		if status, _, _ := get(path); status != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want the sites node's 404", path, status)
		}
	}
}

// standInModel answers as a local runtime holding Fleet's recommended model.
// The guide's starting group, its menu and its field explanations are answered
// as TestFleetMachineLive's stand-in answers them; an appearance request gets
// the Classic preset when it names it and no change otherwise.
func standInModel(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/tags":
		fmt.Fprintf(w, `{"models":[{"name":"%s","digest":"%s","size":3320000000,"details":{"format":"gguf"}}]}`, machine.Recommended, strings.Repeat("a", 64))
	case "/api/ps":
		fmt.Fprint(w, `{"models":[]}`)
	case "/api/chat":
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
			w.WriteHeader(400)
			return
		}
		first, last := req.Messages[0].Content, req.Messages[len(req.Messages)-1].Content
		data := `{"ready":"yes"}`
		switch {
		case strings.Contains(first, "documented menu"):
			data = `{"heading":"topics","explanation":"detail","grouping":"activity","component":"facts"}`
		case strings.Contains(first, "starting group"):
			data = `{"edit":"g0"}`
		case strings.Contains(first, "documentation for each permitted field"):
			data = `{"explanation":"detail","values":"each","component":"notes"}`
		case strings.Contains(first, "Choose exactly one edit") && strings.Contains(last, "Classic"):
			data = `{"edit":"preset-classic"}`
		case strings.Contains(first, "Choose exactly one edit"):
			data = `{"edit":"keep"}`
		}
		_ = json.NewEncoder(w).Encode(fm{"model": machine.Recommended, "done": true, "done_reason": "stop", "message": fm{"content": data}, "eval_count": 8, "prompt_eval_count": 16})
	default:
		w.WriteHeader(404)
	}
}
