package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

type imageDeadlines struct {
	*httptest.ResponseRecorder
	until time.Time
	err   error
}

func (d *imageDeadlines) SetWriteDeadline(t time.Time) error {
	d.until = t
	return d.err
}

func TestWorkstationStartupStorageDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var migration context.Context
		if err := startupStorage(func(ctx context.Context) error {
			migration = ctx
			time.Sleep(2 * time.Second)
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if migration.Err() != context.Canceled {
			t.Fatal("migration context still active")
		}

		// A publisher may have to read several gigabytes before it can
		// register the installed program with the other nodes.
		time.Sleep(35 * time.Second)
		err := startupStorage(func(ctx context.Context) error {
			until, ok := ctx.Deadline()
			if !ok || time.Until(until) != 15*time.Second || ctx.Err() != nil {
				t.Fatal("image verification used the publisher's database budget")
			}
			time.Sleep(16 * time.Second)
			return ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("storage timeout not preserved", err)
		}
	})
}

func TestWorkstationTransferDeadlineSupport(t *testing.T) {
	// A response copied into a file can expose SetWriteDeadline without
	// supporting network deadlines. Do not silently truncate that copy.
	for _, cause := range []error{http.ErrNotSupported, os.ErrNoDeadline, os.ErrClosed} {
		sink := &imageDeadlines{ResponseRecorder: httptest.NewRecorder(), err: cause}
		transfer := &workstationWriter{ResponseWriter: sink}
		transfer.WriteHeader(http.StatusOK)
		n, err := transfer.Write([]byte("image"))
		if cause == os.ErrClosed {
			if n != 0 || err != cause || sink.Body.Len() != 0 {
				t.Fatal("ignored a closed writer")
			}
		} else if err != nil || n != 5 || sink.Body.String() != "image" {
			t.Errorf("failed to write when deadlines unavailable: %v", err)
		}
	}
}

func TestWorkstationTransferLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		for _, status := range []int{200, 206, 304, 412, 416} {
			sink := &imageDeadlines{ResponseRecorder: httptest.NewRecorder()}
			transfer := &workstationWriter{ResponseWriter: sink}
			transfer.WriteHeader(status)
			if status != http.StatusNotModified {
				if _, err := transfer.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
			}
			if status != 200 && status != 206 {
				if !sink.until.IsZero() {
					t.Errorf("extended timeout on status %d", status)
				}
				continue
			}
			if sink.until != start.Add(time.Minute) {
				t.Errorf("initial deadline for status %d is %v", status, sink.until)
			}
		}

		sink := &imageDeadlines{ResponseRecorder: httptest.NewRecorder()}
		transfer := &workstationWriter{ResponseWriter: sink}
		transfer.WriteHeader(http.StatusOK)
		stalled := &workstationWriter{ResponseWriter: &imageDeadlines{ResponseRecorder: httptest.NewRecorder()}}
		stalled.WriteHeader(http.StatusPartialContent)
		if _, err := stalled.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}

		// An active transfer can continue past the ticket lifetime, up to
		// the hard limit. A stalled one cannot be revived.
		for n := 0; n < 120; n++ {
			if n == 2 {
				if count, err := stalled.Write([]byte{1}); count != 0 || err == nil {
					t.Fatal("stalled connection renewed")
				}
			}
			if _, err := transfer.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			if left := time.Until(sink.until); left < 30*time.Second || left > time.Minute || sink.until.After(start.Add(time.Hour)) {
				t.Fatalf("unexpected time left on chunk %d: %v", n, left)
			}
			time.Sleep(30 * time.Second)
		}
		if n, err := transfer.Write([]byte{1}); n != 0 || err == nil || sink.Body.Len() != 120 {
			t.Fatal("connection outlived the transfer limit")
		}
	})
}

func TestWorkstationNeedsVerifiedApprovalPage(t *testing.T) {
	now := time.Now()
	status := http.StatusServiceUnavailable
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer server.Close()
	page := approvalPage{signIn: server.URL, now: func() time.Time { return now }}
	for _, condition := range []int{503, 404, 200, 500, 200} {
		status = condition
		now = now.Add(2 * time.Minute)
		if page.verified(t.Context()) != (status == 200) {
			t.Fatal("availability", condition)
		}
	}
}

func TestWorkstationReleaseRequiresCompletedBuildAndIndependentKeys(t *testing.T) {
	data := bytes.Repeat([]byte{0x33}, 131072)
	copy(data[65536:], ws.Blank())
	image := filepath.Join(t.TempDir(), "candidate.iso")
	if err := os.WriteFile(image, data, 0600); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	verifier, _, _ := ed25519.GenerateKey(rand.Reader)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	key := base64.StdEncoding.EncodeToString(pub)
	t.Setenv("MEMQL_WORKSTATION_IMAGE", image)
	t.Setenv("MEMQL_WORKSTATION_VERSION", "ubuntu-1")
	t.Setenv("MEMQL_WORKSTATION_OFFSET", "65536")
	t.Setenv("MEMQL_WORKSTATION_SHA256", sum)
	t.Setenv("MEMQL_WORKSTATION_PUBLIC_KEY", key)
	t.Setenv("MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY", base64.StdEncoding.EncodeToString(verifier))
	load := func(ok bool) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		// The test owns both ends. Only the launcher closes an inherited descriptor.
		seed := priv.Seed()
		if _, err = w.Write(seed); err != nil {
			t.Fatal(err)
		}
		clear(seed)
		w.Close()
		t.Setenv("MEMQL_WORKSTATION_SIGNER_FD", strconv.Itoa(int(r.Fd())))
		cfg, e := configuredImage("https://fleet.example.test", r)
		r.Close()
		if (e == nil && cfg != nil) != ok {
			t.Fatal("configuration", ok, e)
		}
	}
	load(false)
	manifest := map[string]any{"version": "ubuntu-1", "sha256": sum, "platform": "linux", "arch": "x64", "publicKey": key, "slotSize": ws.SlotSize, "offset": 65536, "size": len(data), "files": map[string]any{"./memql/memql-wizard": strings.Repeat("a", 64)}, "wizard": false}
	write := func() {
		b, _ := json.Marshal(manifest)
		if e := os.WriteFile(strings.TrimSuffix(image, ".iso")+".json", b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write()
	load(false)
	manifest["wizard"] = true
	write()
	load(true)
	manifest["publicKey"] = "changed"
	write()
	load(false)
	manifest["publicKey"] = key
	write()
	t.Setenv("MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY", key)
	load(false)
}
