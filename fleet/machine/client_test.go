package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
)

const testModel = "example:4b"
const exampleSchema = `{"type":"object","properties":{"ready":{"type":"string","enum":["yes"]}},"required":["ready"],"additionalProperties":false}`

var testDigest = strings.Repeat("a", 64)
var testKey = "flm_" + strings.Repeat("A", 43)

func goodHost() (host.Info, error) {
	return host.Info{Chip: "Apple M2", System: "macOS 14.1", MemoryGB: 16, FreeBytes: 10 << 30, DiskBytes: 16 << 30}, nil
}

type rig struct {
	c                                         *Client
	pair, work, bye, chat, beat, answer, pull atomic.Int32

	low, battery, drift, refuse, hold, stale, fault atomic.Bool
	wrong, cloud, redirect, retry, overflow         atomic.Bool
	unplug, continueWork, unexpected, expired       atomic.Bool
	large                                           atomic.Bool // there is a second model, too large for the memory that is free
	ours                                            atomic.Bool // the model is one that a machine gets by itself

	last     chan string
	progress chan struct{}
}

func (f *rig) model() string {
	if f.ours.Load() {
		return Recommended
	}
	return testModel
}

func standIns(t *testing.T) *rig {
	t.Helper()
	f := &rig{last: make(chan string, 8), progress: make(chan struct{}, 1)}
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("machine key reached runtime")
		}
		switch r.URL.Path {
		case "/api/tags":
			digest := testDigest
			if f.drift.Load() {
				digest = strings.Repeat("b", 64)
			}
			remote := ""
			if f.cloud.Load() {
				remote = "remote"
			}
			if f.large.Load() {
				fmt.Fprintf(w, `{"models":[{"name":"example:4b","digest":"%s","size":3500000000,"details":{"format":"gguf"}},{"name":"larger:12b","digest":"%s","size":9000000000,"details":{"format":"gguf"}}]}`, digest, strings.Repeat("c", 64))
				return
			}
			fmt.Fprintf(w, `{"models":[{"name":"%s","digest":"%s","size":3500000000,"details":{"format":"gguf"},"remote_host":"%s"},{"name":"other:cloud","details":{"format":"gguf"}}]}`, f.model(), digest, remote)
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/pull":
			f.pull.Add(1)
			io.WriteString(w, `{"status":"success"}`)
		case "/api/chat":
			f.chat.Add(1)
			if f.overflow.Load() {
				http.Error(w, `{"error":"the input length exceeds the context length"}`, 400)
				return
			}
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), f.model()) || strings.Contains(string(b), testKey) {
				t.Error("unexpected runtime input")
			}
			if f.continueWork.Load() {
				select {
				case <-f.progress:
				case <-r.Context().Done():
					return
				}
			}
			if f.hold.Load() {
				<-r.Context().Done()
				return
			}
			model := f.model()
			if f.wrong.Load() {
				model = "other:4b"
			}
			fmt.Fprintf(w, `{"model":"%s","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n", model)
		default:
			t.Error("unexpected runtime path")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(runtime.Close)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-MemQL-Cockpit-Version") != "" {
			t.Error("regular Fleet client identified itself as Cockpit")
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid request")
		}
		if r.URL.Path == "/fleet/v1/pair" {
			f.pair.Add(1)
			if r.Header.Get("Authorization") != "" || !strings.Contains(string(b), "ABCDEFG2") {
				t.Error("unexpected pair")
			}
			if f.redirect.Load() {
				http.Redirect(w, r, runtime.URL+"/api/chat", 307)
				return
			}
			fmt.Fprintf(w, `{"id":"abcdefghijklmnopqrstuvwx","key":"%s"}`, testKey)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		if f.refuse.Load() {
			w.WriteHeader(401)
			return
		}
		if f.fault.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/fleet/v1/work":
			f.work.Add(1)
			if !strings.Contains(string(b), `"tested":true`) {
				t.Error("untested offer")
			}
			if f.unplug.Load() {
				f.battery.Store(true)
			}
			model := testModel
			if f.unexpected.Load() {
				model = "other:cloud"
			}
			expiry := time.Now().Add(time.Minute)
			if f.expired.Load() {
				expiry = time.Now().Add(-time.Minute)
			}
			ticket := "12"
			if f.stale.Load() {
				ticket = "../other"
			}
			fmt.Fprintf(w, `{"ticket":"%s","attempt":1,"model":"%s","messages":[{"role":"user","text":"private fixture"}],"schema":%s,"deadline":"%s","maxAnswerBytes":16384,"heartbeat":1}`, ticket, model, exampleSchema, expiry.UTC().Format(time.RFC3339))
		case "/fleet/v1/calls/12/alive":
			f.beat.Add(1)
			if f.continueWork.Load() {
				if !strings.Contains(string(b), `"attempt":1`) || !strings.Contains(string(b), `"progress":`) {
					t.Error("invalid heartbeat")
				}
				select {
				case f.progress <- struct{}{}:
				default:
				}
				io.WriteString(w, `{"continue":true}`)
				return
			}
			w.WriteHeader(409)
		case "/fleet/v1/calls/12/answer":
			f.last <- string(b)
			if f.answer.Add(1) == 1 && f.retry.Load() {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"accepted":true}`)
		case "/fleet/v1/bye":
			f.bye.Add(1)
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error("unexpected instance path")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, runtime.URL, server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) {
		h, _ := goodHost()
		h.OnBattery = f.battery.Load()
		if f.low.Load() {
			h.FreeBytes = 1
		}
		return h, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.c = c
	return f
}
func (f *rig) setup(t *testing.T) Settings {
	t.Helper()
	s, key, err := f.c.Setup(t.Context(), "demo", []string{testModel}, false, func() (string, error) { return "ABCDEFG2", nil })
	if err != nil || key != testKey || len(s.Models) != 1 || s.Models[0].Digest != testDigest {
		t.Fatal("setup failed", err)
	}
	return s
}
func TestPairPollAnswer(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	f.retry.Store(true)
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), testKey) || strings.Contains(string(b), "ABCDEFG2") {
		t.Fatal("secret in settings")
	}
	if err := f.c.once(t.Context(), &s, testKey, nil); err != nil {
		t.Fatal(err)
	}
	a := <-f.last
	if a != <-f.last || !strings.Contains(a, `"tokensIn":11`) || !strings.Contains(a, `"json":{"ready":"yes"}`) || strings.Contains(a, "private fixture") {
		t.Fatal("answer or retry")
	}
	if f.chat.Load() != 2 || f.work.Load() != 1 || f.pull.Load() != 0 {
		t.Fatal("extra requests")
	}
	if err := f.c.Bye(t.Context(), testKey); err != nil || f.bye.Load() != 1 {
		t.Fatal("offline")
	}
}
func TestRefuseBeforePair(t *testing.T) {
	f := standIns(t)
	attempt := func(names ...string) {
		t.Helper()
		_, _, err := f.c.Setup(t.Context(), "demo", names, false, func() (string, error) { t.Fatal("asked for a code"); return "", nil })
		if err == nil || f.pair.Load() != 0 {
			t.Fatal("setup should have stopped")
		}
	}
	attempt()
	attempt("missing:1")
	attempt("other:cloud")
	attempt(testModel, testModel)
	f.low.Store(true)
	attempt(testModel)
	f.low.Store(false)
	f.cloud.Store(true)
	attempt(testModel)
	f.cloud.Store(false)
	f.wrong.Store(true)
	attempt(testModel)
	if f.pull.Load() != 0 {
		t.Fatal("unexpected download")
	}
}
func TestGateAndRecover(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	for _, gate := range []*atomic.Bool{&f.low, &f.battery, &f.drift, &f.cloud} {
		gate.Store(true)
		if f.c.once(t.Context(), &s, testKey, nil) == nil || f.work.Load() != 0 {
			t.Fatal("polled despite gate")
		}
		gate.Store(false)
	}
	f.refuse.Store(true)
	if !errors.Is(f.c.once(t.Context(), &s, testKey, nil), ErrRefused) {
		t.Fatal("refused")
	}
	f.refuse.Store(false)
	f.fault.Store(true)
	if !errors.Is(f.c.once(t.Context(), &s, testKey, nil), ErrOffline) {
		t.Fatal("offline")
	}
	f.fault.Store(false)
	f.stale.Store(true)
	if f.c.once(t.Context(), &s, testKey, nil) == nil || f.chat.Load() != 1 {
		t.Fatal("bad ticket")
	}
	f.stale.Store(false)
	f.wrong.Store(true)
	if err := f.c.once(t.Context(), &s, testKey, nil); err != nil {
		t.Fatal(err)
	}
	if a := <-f.last; !strings.Contains(a, "model_failed") || strings.Contains(a, "ready") {
		t.Fatal("wrong model accepted")
	}
}
func TestLostLeaseCancelsRuntime(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	f.hold.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if !errors.Is(f.c.once(ctx, &s, testKey, nil), errStale) || f.beat.Load() != 1 || f.answer.Load() != 0 || ctx.Err() != nil {
		t.Fatal("missed cancellation")
	}
}
func TestNoRedirectionOrProxy(t *testing.T) {
	for _, url := range []string{"http://example.org", "https://u@example.org", "https://example.org/?x", "https://example.org/other", "https://example.org#fragment"} {
		if _, err := New(url, "http://127.0.0.1:11434", nil, goodHost); err == nil {
			t.Fatal("unsafe instance")
		}
	}
	for _, url := range []string{"http://localhost:11434", "http://127.0.0.1.example.org:11434", "http://192.0.2.10:11434", "http://127.0.0.1:1234/path"} {
		if _, err := New("https://example.org", url, nil, goodHost); err == nil {
			t.Fatal("unsafe runtime")
		}
	}
	f := standIns(t)
	f.redirect.Store(true)
	_, _, err := f.c.Setup(t.Context(), "demo", []string{testModel}, false, func() (string, error) { return "ABCDEFG2", nil })
	if err == nil || f.chat.Load() != 1 {
		t.Fatal("followed redirect")
	}
}

func TestRuntimeLimitsAndUntrustedInput(t *testing.T) {
	f := standIns(t)
	base := job{Ticket: "1", Attempt: 1, Model: testModel, Schema: json.RawMessage(exampleSchema), MaxAnswerBytes: 16384}
	if json.Unmarshal([]byte(`{"messages":[{"role":"user","text":"test"}]}`), &base) != nil {
		t.Fatal("fixture")
	}
	for _, bad := range []string{`{"messages":[{"role":"tool","text":"example"}]}`, `{"schema":{"$ref":"https://example.org"}}`, `{"messages":[]}`} {
		j := base
		j.Schema = append(json.RawMessage{}, base.Schema...)
		j.Messages = nil
		if err := json.Unmarshal([]byte(bad), &j); err != nil {
			t.Fatal(err)
		}
		if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure == "" || f.chat.Load() != 0 {
			t.Fatal("unsafe job")
		}
	}
	j := base
	j.MaxAnswerBytes = 3
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "too_large" || len(a.JSON) != 0 {
		t.Fatal("answer limit")
	}
	f.overflow.Store(true)
	if a := f.c.infer(t.Context(), base, &atomic.Int64{}); a.Failure != "too_large" || len(a.JSON) != 0 {
		t.Fatal("prompt limit")
	}
}

func TestRunRecoversAndStops(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	f.fault.Store(true)
	sawOffline := false
	err := f.c.Run(ctx, s, testKey, func(state string) {
		if state == ErrOffline.Error() {
			sawOffline = true
			f.fault.Store(false)
		}
		if state == "working" {
			cancel()
		}
	})
	if err != nil || !sawOffline || f.work.Load() != 1 || f.answer.Load() != 0 || f.bye.Load() != 1 {
		t.Fatal("retry and stop")
	}
}

func TestExplicitPullOnly(t *testing.T) {
	f := standIns(t)
	f.c.inspect = func() (host.Info, error) { h, _ := goodHost(); h.DiskBytes = 1 << 30; return h, nil }
	if f.c.DownloadRecommended(t.Context(), false) == nil || f.pull.Load() != 0 {
		t.Fatal("disk gate")
	}
	f.c.inspect = goodHost
	if err := f.c.DownloadRecommended(t.Context(), false); err != nil || f.pull.Load() != 1 {
		t.Fatal("confirmed download", err)
	}
}
func TestRefusedKeySleeps(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	f.refuse.Store(true)
	ctx, stop := context.WithTimeout(t.Context(), 1300*time.Millisecond)
	defer stop()
	var refused, tries int
	err := f.c.Run(ctx, s, testKey, func(state string) {
		if state == ErrRefused.Error() {
			refused++
		}
		if state == "waiting for work" {
			tries++
		}
	})
	if err != nil || refused != 1 || tries != 1 {
		t.Fatal("retry loop on refusal")
	}
}

func TestGateAfterHeldPoll(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	for _, v := range []*atomic.Bool{&f.unexpected, &f.expired, &f.unplug} {
		v.Store(true)
		if f.c.once(t.Context(), &s, testKey, nil) == nil || f.chat.Load() != 1 || f.answer.Load() != 0 {
			t.Fatal("accepted unsafe assignment")
		}
		v.Store(false)
	}
	if f.work.Load() != 3 {
		t.Fatal("expected three held polls")
	}
}
func TestHeartbeatKeepsLease(t *testing.T) {
	f := standIns(t)
	s := f.setup(t)
	f.continueWork.Store(true)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if err := f.c.once(ctx, &s, testKey, nil); err != nil || f.beat.Load() < 1 || f.answer.Load() != 1 || f.work.Load() != 1 {
		t.Fatal("heartbeat did not preserve lease", err)
	}
}
