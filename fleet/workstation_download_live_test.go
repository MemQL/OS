//go:build live

package fleet

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/MemQL/OS/internal/licensetest"
)

func TestWorkstationImageLive(t *testing.T) {
	p, p2, clock := newWorkstationTest(t)
	a := queue.Actor{Account: "one", Person: "owner"}
	r := wsCall(t, p, a, "workstationReserve", newReservation(77)).Workstation
	args := map[string]any{"id": r.ID, "generation": 1}
	original := p.media.sha
	p.media.sha = fmt.Sprintf("%064d", 0)
	if stale := wsCall(t, p, a, "workstationDownload", args); stale.OK || stale.Code != "releaseChanged" {
		t.Errorf("different release %q", stale.Code)
	}
	p.media.sha = original
	d := wsCall(t, p, a, "workstationDownload", args).Download
	if d == nil || d.Size <= 0 || d.Filename != "lnx-x64-001.iso" {
		t.Fatal(d)
	}
	get := func(target, byterange string, want int) []byte {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if byterange != "" {
			req.Header.Set("Range", byterange)
		}
		w := httptest.NewRecorder()
		p2.serveWorkstation(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%d want %d", w.Code, want)
		}
		return w.Body.Bytes()
	}
	b := get(d.URL, "", 200)
	if int64(len(b)) != d.Size || fmt.Sprintf("%x", sha256.Sum256(b)) != d.SHA256 {
		t.Fatal("bad download")
	}
	if !bytes.Equal(get(d.URL, "bytes=65530-65542", 206), b[65530:65543]) {
		t.Fatal("range mismatch")
	}
	t.Run("a slow client receives the whole response", func(t *testing.T) {
		// Model a server with a short write timeout. The first network write
		// stalls long enough to outlast it, well within a healthy download.
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			p2.serveWorkstation(&slowImageWriter{ResponseWriter: w}, req)
		}))
		server.Config.WriteTimeout = 500 * time.Millisecond
		server.Start()
		defer server.Close()
		client := server.Client()
		client.Timeout = 8 * time.Second
		url := server.URL + strings.TrimPrefix(d.URL, testOrigin)
		for _, part := range []string{"", "bytes=65530-131065"} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
			if err != nil {
				t.Fatal("download request")
			}
			want, code := b, http.StatusOK
			if part != "" {
				req.Header.Set("Range", part)
				want, code = b[65530:131066], http.StatusPartialContent
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Errorf("interrupted download before status %d", code)
				continue
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != code || !bytes.Equal(body, want) {
				t.Errorf("interrupted download for status %d after %d of %d bytes", code, len(body), len(want))
			}
		}
	})
	v, err := ws.Verify(b[65536:65536+ws.SlotSize], p.media.signer.Public().(ed25519.PublicKey), *clock)
	if err != nil || !v.Matches(bytes.NewReader(b)) || v.ID != r.ID || v.Origin != testOrigin || v.Hostname != r.Hostname {
		t.Fatal("personalization", err)
	}
	// Withdrawing Fleet invalidates even a previously prepared address.
	license := licensetest.Names(t)
	get(d.URL, "", http.StatusNotFound)
	license.Change("fleet")
	get(d.URL, "", http.StatusOK)
	get(d.URL+"?fake=1", "", 404)
	get(d.URL+"0", "", 404)
	*clock = clock.Add(16 * time.Minute)
	get(d.URL, "", 404)
	d2 := wsCall(t, p, a, "workstationDownload", args).Download
	if d2 == nil || d.URL == d2.URL || d.SHA256 != d2.SHA256 {
		t.Fatal("new link changed media")
	}
	get(d2.URL, "", 200)
	wsCall(t, p, a, "workstationCancel", args)
	get(d2.URL, "", 404)
	if err := os.Truncate(p.media.path, 0); err != nil {
		t.Fatal(err)
	}
	r = wsCall(t, p, a, "workstationReserve", newReservation(88)).Workstation
	args["id"] = r.ID
	if v, e := p.workstation(t.Context(), a, "workstationDownload", args); e == nil && v.OK {
		t.Fatal("changed file")
	}
}

// The server's ResponseController must reach the connection through middleware.
type slowImageWriter struct {
	http.ResponseWriter
	waited bool
}

func (w *slowImageWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *slowImageWriter) Write(b []byte) (int, error) {
	if !w.waited {
		w.waited = true
		time.Sleep(750 * time.Millisecond)
	}
	return w.ResponseWriter.Write(b)
}
