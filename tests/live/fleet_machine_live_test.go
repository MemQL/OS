//go:build live

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/interface/suggest"
)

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
			if len(req.Messages) == 2 && strings.Contains(req.Messages[1].Content, "Classic") {
				data = `{"edit":"preset-classic"}`
			}
			_ = json.NewEncoder(w).Encode(fm{"model": machine.Recommended, "done": true, "done_reason": "stop", "message": fm{"content": data}, "eval_count": 8, "prompt_eval_count": 16})
		default:
			w.WriteHeader(404)
		}
	}))
	defer runtime.Close()
	runMachine(t, runtime.URL, false, func() (host.Info, error) {
		return host.Info{Chip: "Apple M2", System: "macOS 14.1", MemoryGB: 16, FreeBytes: 11 << 30, DiskBytes: 20 << 30}, nil
	})
}

// This opt-in test issues a real ephemeral device key in the test instance.
// Never select it in the default suite.
func TestLocalMacInference(t *testing.T) {
	if os.Getenv("LIVE_FLEET_LOCAL_MAC") != "approved" {
		t.Skip("explicit local Mac approval required")
	}
	runMachine(t, "http://127.0.0.1:21434", os.Getenv("LIVE_FLEET_TEST_BATTERY") == "allow", host.Inspect)
}

func runMachine(t *testing.T, runtime string, battery bool, inspect func() (host.Info, error)) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "Fleet client"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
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
	s, key, err := c.Setup(ctx, "test worker", []string{machine.Recommended}, battery, func() (string, error) {
		code, _ := must("fleetPairCode", nil)["code"].(string)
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
			t.Logf("round %d returned Classic / Graphite / compact exactly once", round)
		}()
		if must("fleetAsk", ask)["refused"] != "no_machine" {
			t.Fatal("machine stayed online after stop")
		}
	}
	must("fleetRevoke", fm{"id": s.ID})
	revoked = true
	if !errors.Is(c.Bye(ctx, key), machine.ErrRefused) {
		t.Fatal("key still valid")
	}
	t.Log("offline, restart and key revocation passed")
}
