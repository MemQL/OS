//go:build live

package live

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/interface/suggest"
)

// The record the field explanation case saves. Neither its id nor its name
// may reach the model.
const fieldRecord, fieldName = "lantern7", "Lantern Seven"

func TestFleetMachineLive(t *testing.T) {
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("instance auth sent to runtime")
		}
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprintf(w, `{"models":[{"name":"%s","digest":"%s","size":3320000000,"details":{"format":"gguf"}}]}`, machine.Recommended, strings.Repeat("a", 64))
		case "/api/ps":
			fmt.Fprint(w, `{"models":[]}`)
		case "/api/chat":
			var req struct{ Messages []struct{ Content string } }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				w.WriteHeader(400)
				return
			}
			data := `{"ready":"yes"}`
			if len(req.Messages) == 2 && strings.Contains(req.Messages[0].Content, "documented menu") {
				prompt := req.Messages[1].Content
				if !strings.Contains(prompt, "model assignments and limits") || !strings.Contains(prompt, "machines visible") || strings.Contains(prompt, "update model") || strings.Contains(prompt, "fleetSettings") {
					t.Error("missing or excessive documentation")
				}
				data = `{"heading":"topics","explanation":"detail","grouping":"activity","component":"facts"}`
			}
			if len(req.Messages) == 2 && strings.Contains(req.Messages[0].Content, "starting group") {
				if strings.Contains(req.Messages[1].Content, "ownership") || strings.Contains(req.Messages[1].Content, "primaryEmail") || strings.Contains(req.Messages[1].Content, "evergreen") {
					t.Error("private model input")
				}
				// The settings, which Fleet's screen lists after its machines.
				data = `{"edit":"g0"}`
			}
			if len(req.Messages) == 2 && strings.Contains(req.Messages[0].Content, "documentation for each permitted field") {
				if strings.Contains(req.Messages[1].Content, fieldRecord) || strings.Contains(req.Messages[1].Content, fieldName) {
					t.Error("record value in model input")
				}
				data = `{"explanation":"detail","values":"each","component":"notes"}`
			}
			if len(req.Messages) == 2 && strings.Contains(req.Messages[1].Content, "Classic") {
				data = `{"edit":"preset-classic"}`
			}
			_ = json.NewEncoder(w).Encode(fm{"model": machine.Recommended, "done": true, "done_reason": "stop", "message": fm{"content": data}, "eval_count": 8, "prompt_eval_count": 16})
		default:
			w.WriteHeader(404)
		}
	}))
	defer runtime.Close()
	runMachine(t, runtime.URL, false, true, func() (host.Info, error) {
		return host.Info{Chip: "Apple M2", System: "macOS 14.1", MemoryGB: 16, FreeBytes: 11 << 30, DiskBytes: 20 << 30}, nil
	})
}

// This opt-in test issues a real ephemeral device key in the test instance.
// Never select it in the default suite.
func TestLocalMacInference(t *testing.T) {
	if os.Getenv("LIVE_FLEET_LOCAL_MAC") != "approved" {
		t.Skip("explicit local Mac approval required")
	}
	runMachine(t, "http://127.0.0.1:21434", os.Getenv("LIVE_FLEET_TEST_BATTERY") == "allow", false, host.Inspect)
}

func runMachine(t *testing.T, runtime string, battery, simulateDelay bool, inspect func() (host.Info, error)) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "Fleet client"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_FLEET_PREVIEW", "on")
	if simulateDelay {
		t.Setenv("MEMQL_FLEET_GUIDE", "on")
	}
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	checkWorkflows(t, ctx, owner, fm{"app": "interface"}, "interface.preview")
	op := func(name string, args fm) (fm, bool) {
		result, err := owner.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil || len(result.Rows()) != 1 {
			return nil, false
		}
		return result.Rows()[0], true
	}
	must := func(name string, args fm) fm {
		t.Helper()
		row, ok := op(name, args)
		if !ok {
			t.Fatal("operation failed", name)
		}
		return row
	}
	until := func(action string, d time.Duration, fn func() bool) {
		t.Helper()
		limit := time.Now().Add(d)
		for !fn() {
			if time.Now().After(limit) || ctx.Err() != nil {
				t.Fatal("timeout", action)
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	until("startup grants", 15*time.Second, func() bool { _, ok := op("fleetSettings", nil); return ok })
	must("fleetSettings", fm{"models": fm{"small": []any{machine.Recommended}}})
	self := fm{"accountId": "self"}
	must("interfaceLookSet", fm{"accountId": "self", "look": "tidy", "kit": "evergreen", "density": "roomy"})
	preview := func(action, ticket string) fm {
		revision, _ := must("interfaceLookRead", self)["previewRevision"].(string)
		if len(revision) != 64 {
			t.Fatal("preview not offered")
		}
		args := fm{"accountId": "self", "action": action, "revision": revision, "look": "tidy", "kit": "evergreen", "density": "roomy"}
		if action == "ask" {
			args["instruction"] = base64.RawURLEncoding.EncodeToString([]byte("Apply the MemQL Classic preset."))
		} else {
			args["ticket"] = ticket
		}
		return must("interfaceLookPreview", args)
	}
	if preview("ask", "")["state"] != "unavailable" {
		t.Fatal("missing offline fallback")
	}
	if simulateDelay {
		a := must("interfaceAppForMe", fm{"app": "fleet"})
		guide, ok := a["guide"].(map[string]any)
		if !ok {
			t.Fatal("no guide offer")
		}
		if shared := must("appForMe", fm{"app": "fleet"}); shared["guide"] != nil || shared["views"] != nil {
			t.Fatal("the shared read carried the interface's offers")
		}
		guideArgs := fm{"app": "fleet", "action": "ask", "goal": "explore", "revision": guide["revision"]}
		if must("interfaceGuide", guideArgs)["state"] != "unavailable" {
			t.Fatal("offline guide")
		}
		if _, ok := op("interfaceGuide", fm{"app": "fleet", "action": "ask", "goal": "explore", "revision": guide["revision"], "instruction": "extra"}); ok {
			t.Fatal("extra prompt input")
		}
	}
	appearanceBrowser(t, ctx, sites, apiHTTP, owner.token, "offline")
	target, _ := url.Parse("http://" + sites)
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = "os.test"
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}, Transport: &http.Transport{DisableKeepAlives: true}}
	tls := httptest.NewTLSServer(proxy)
	defer tls.Close()
	c, err := machine.New(tls.URL, runtime, tls.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, inspect)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Every pairing code issued here, which no node may log.
	var codes []string
	s, key, err := c.Setup(ctx, "test worker", []string{machine.Recommended}, battery, func() (string, error) {
		code, _ := must("fleetPairCode", nil)["code"].(string)
		codes = append(codes, code)
		return code, nil
	})
	if err != nil {
		t.Fatal("setup", err)
	}
	revoked := false
	defer func() {
		if !revoked {
			must("fleetRevoke", fm{"id": s.ID})
		}
	}()
	t.Log("local self-test and single-use pairing passed")
	input := suggest.Input{Current: suggest.Appearance{Look: "tidy", Kit: "evergreen", Density: "roomy"}, Looks: strings.Fields("quiet tidy square grouped paper tonal soft glass bold playful raised swiss terminal editorial blueprint sketch classic"), Kits: strings.Fields("evergreen chartreuse lagoon ultramarine amethyst orchid onyx graphite"), Request: "Apply the MemQL Classic preset."}
	densities := []string{"roomy", "normal", "compact"}
	prompt, body, schema := suggest.Question(input, densities)
	ask := fm{"request": fm{"purpose": "ui.edit", "reference": "demo", "machines": "any", "size": "small", "messages": []any{fm{"role": "system", "text": prompt}, fm{"role": "user", "text": string(body)}}, "schema": schema}}
	for round := 1; round <= 2; round++ {
		func() {
			run, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- c.Run(run, s, key, nil) }()
			defer func() {
				stop()
				if err := <-done; err != nil {
					t.Error("client stopped", err)
				}
			}()
			var ticket string
			until("offer", 12*time.Second, func() bool {
				result := must("fleetAsk", ask)
				ticket, _ = result["ticket"].(string)
				if ticket == "" && result["refused"] != "no_machine" {
					t.Fatal("request refused")
				}
				return ticket != ""
			})
			until("collect", 125*time.Second, func() bool {
				result := must("fleetAnswer", fm{"ticket": ticket})
				if result["state"] == "waiting" {
					return false
				}
				data, _ := json.Marshal(result["json"])
				var edit struct{ Edit string }
				if result["state"] != "done" || json.Unmarshal(data, &edit) != nil || suggest.Choices(input, densities)[edit.Edit] != (suggest.Appearance{Look: "classic", Kit: "graphite", Density: "compact"}) {
					t.Fatal("invalid appearance result")
				}
				return true
			})
			if must("fleetAnswer", fm{"ticket": ticket})["refused"] != "not_allowed" {
				t.Fatal("double collection")
			}
			if round == 1 && simulateDelay {
				request := func(action, ticket string) fm {
					result := must("interfaceAppForMe", fm{"app": "fleet"})
					guide, ok := result["guide"].(map[string]any)
					if !ok {
						t.Fatal("guide missing")
					}
					args := fm{"app": "fleet", "action": action, "goal": "explore", "revision": guide["revision"]}
					if ticket != "" {
						args["ticket"] = ticket
					}
					return must("interfaceGuide", args)
				}
				ticket, _ := request("ask", "")["ticket"].(string)
				if ticket == "" {
					t.Fatal("guide not queued")
				}
				until("group order", 32*time.Second, func() bool {
					r := request("poll", ticket)
					if r["state"] == "waiting" {
						return false
					}
					if r["state"] != "suggested" || r["subject"] != "fleet settings" {
						t.Fatal("invalid suggestion", r["state"])
					}
					return true
				})
				if request("poll", ticket)["state"] != "unavailable" {
					t.Fatal("replay")
				}
				// Changing the saved look in another tab invalidates a pending comparison.
				original := must("interfaceAppForMe", fm{"app": "fleet"})["guide"].(map[string]any)
				stale, _ := request("ask", "")["ticket"].(string)
				if stale == "" {
					t.Fatal("stale test was not queued")
				}
				setDensity := func(density string) {
					must("interfaceLookSet", fm{"accountId": "self", "look": "tidy", "kit": "evergreen", "density": density})
				}
				setDensity("compact")
				stalePoll := fm{"app": "fleet", "action": "poll", "goal": "explore", "revision": original["revision"], "ticket": stale}
				if must("interfaceGuide", stalePoll)["state"] != "unavailable" || must("interfaceLookRead", self)["density"] != "compact" {
					t.Fatal("stale guide crossed personal revision")
				}
				setDensity("roomy")
				fieldExplanations(t, ctx, owner, must, until)
				if os.Getenv("BROWSER") != "" {
					for _, mode := range []string{"phone", "desktop"} {
						exerciseBrowser(t, ctx, sites, apiHTTP, owner.token, mode, "test/guide.live.ts", func() {}, false)
					}
				}
				if must("interfaceLookRead", self)["density"] != "roomy" {
					t.Fatal("automatic preference edit")
				}
			}
			if round == 1 {
				handle, _ := preview("ask", "")["ticket"].(string)
				if handle == "" {
					t.Fatal("preview not queued")
				}
				until("preview", 32*time.Second, func() bool {
					row := preview("poll", handle)
					if row["state"] == "waiting" {
						return false
					}
					if row["state"] != "suggested" || !strings.Contains(fmt.Sprint(row["choice"]), "classic") {
						t.Fatal("preview unavailable")
					}
					return true
				})
				if preview("poll", handle)["state"] != "unavailable" || must("interfaceLookRead", self)["look"] != "tidy" {
					t.Fatal("preview consumed twice or auto-saved")
				}
			} else {
				if simulateDelay {
					appearanceBrowser(t, ctx, sites, apiHTTP, owner.token, "slow")
				}
				appearanceBrowser(t, ctx, sites, apiHTTP, owner.token, "online")
				if os.Getenv("LIVE_FLEET_UI") == "on" {
					row := must("interfaceLookRead", self)
					if row["look"] != "classic" || row["kit"] != "graphite" || row["density"] != "compact" {
						t.Fatal("wrong saved appearance")
					}
				}
			}
			t.Logf("round %d returned Classic / Graphite / compact exactly once", round)
		}()
		if must("fleetAsk", ask)["refused"] != "no_machine" {
			t.Fatal("machine stayed online after stop")
		}
	}
	// Through the page where a browser is available: a one-use code, pause
	// and resume, then at the desk width the revocation the checks below
	// prove on the worker's own key.
	if os.Getenv("BROWSER") != "" {
		var replies []byte
		for _, mode := range []string{"phone", "desktop"} {
			replies = append(replies, exerciseBrowser(t, ctx, sites, apiHTTP, owner.token, mode, "test/machines.live.ts", func() {}, false)...)
		}
		drawn := regexp.MustCompile(`"code":\s*"([A-Z2-7]{8})"`).FindAllSubmatch(replies, -1)
		if len(drawn) != 2 {
			t.Fatalf("the page was given %d pairing codes, not one at each width", len(drawn))
		}
		for _, m := range drawn {
			codes = append(codes, string(m[1]))
		}
	} else {
		must("fleetRevoke", fm{"id": s.ID})
	}
	revoked = true
	if !errors.Is(c.Bye(ctx, key), machine.ErrRefused) {
		t.Fatal("key still valid")
	}
	if preview("ask", "")["state"] != "unavailable" {
		t.Fatal("revoked machine still available")
	}
	for _, path := range nodeLogPaths(t) {
		logs, e := os.ReadFile(path)
		if e != nil {
			t.Fatal("cannot inspect node test log")
		}
		for _, pattern := range append([]string{key, input.Request, base64.RawURLEncoding.EncodeToString([]byte(input.Request))}, codes...) {
			if strings.Contains(string(logs), pattern) {
				t.Fatal("sensitive preview material reached node log")
			}
		}
	}
	t.Log("offline, restart and key revocation passed")
}

// Explain one permitted record and its edit form. A poll that names another
// record, or that follows a change to the record, gets nothing.
func fieldExplanations(t *testing.T, ctx context.Context, owner *livePerson, must func(string, fm) fm, until func(string, time.Duration, func() bool)) {
	t.Helper()
	save := func(version, name string) {
		must("campaignSaveAudience", fm{"accountId": "self", "audienceId": fieldRecord, "name": name, "confirmation": "required", "status": "active", "expectedVersion": version})
	}
	save("new", fieldName)
	record := fm{"app": "campaigns", "recordId": fieldRecord, "recordType": "audience"}
	view := func(selection fm, task string) fm {
		t.Helper()
		list, _ := must("interfaceAppForMe", selection)["views"].([]any)
		for _, v := range list {
			if m, ok := v.(map[string]any); ok && m["task"] == task {
				return m
			}
		}
		t.Fatal("no field view", task)
		return nil
	}
	guide := func(v fm, action, ticket, recordID string) fm {
		args := fm{"app": "campaigns", "action": action, "goal": "fields", "task": v["task"], "revision": v["revision"], "recordId": recordID, "recordType": "audience"}
		if ticket != "" {
			args["ticket"] = ticket
		}
		return must("interfaceGuide", args)
	}
	if view(fm{"app": "campaigns"}, "audiences.list")["kind"] != "table" {
		t.Fatal("no table view")
	}
	if _, menu := must("interfaceAppForMe", record)["guide"]; menu {
		t.Fatal("menu guide on a record answer")
	}
	// Discovery documents exactly these fields from the installed declarations.
	for _, c := range []struct{ task, kind, fields string }{
		{"audienceById.read", "record", "name description status confirmation"},
		{"campaignSaveAudience.edit", "form", "name description confirmation status"},
	} {
		v := view(record, c.task)
		if v["kind"] != c.kind {
			t.Fatal("view kind", c.task, v["kind"])
		}
		ticket, _ := guide(v, "ask", "", fieldRecord)["ticket"].(string)
		if ticket == "" {
			t.Fatal("field explanation not queued", c.task)
		}
		if guide(v, "poll", ticket, "elsewhere")["state"] != "unavailable" {
			t.Fatal("explanation crossed records", c.task)
		}
		until("field explanation", 32*time.Second, func() bool {
			r := guide(v, "poll", ticket, fieldRecord)
			if r["state"] == "waiting" {
				return false
			}
			p, _ := r["fields"].(map[string]any)
			list, _ := p["fields"].([]any)
			var names []string
			for _, f := range list {
				if m, ok := f.(map[string]any); ok {
					names = append(names, fmt.Sprint(m["field"]))
				}
			}
			if r["state"] != "suggested" || p["kind"] != c.kind || p["component"] != "notes" || strings.Join(names, " ") != c.fields {
				t.Fatal("invalid field explanation", c.task, r["state"], names)
			}
			return true
		})
		if guide(v, "poll", ticket, fieldRecord)["state"] != "unavailable" {
			t.Fatal("field explanation replayed", c.task)
		}
	}
	v := view(record, "audienceById.read")
	stale, _ := guide(v, "ask", "", fieldRecord)["ticket"].(string)
	save(formVersion(t, ctx, owner, record, "campaignSaveAudience.edit"), fieldName+" Two")
	if stale == "" || guide(v, "poll", stale, fieldRecord)["state"] != "unavailable" {
		t.Fatal("explanation outlived a change to its record")
	}
	t.Log("record and form field explanations passed")
}
