package setup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func quick() fetcher {
	f := aFetcher()
	f.pause, f.tries = time.Millisecond, 3
	return f
}

// A download that breaks off again and again still arrives, whole.
func TestADownloadGoesOnWhereItStopped(t *testing.T) {
	want := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MB
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		// Each time only a part arrives.
		cut := &cutting{ResponseWriter: w, left: 200_000}
		http.ServeContent(cut, r, "file", time.Time{}, bytes.NewReader(want))
	}))
	defer server.Close()
	to := filepath.Join(t.TempDir(), "file")
	var most int64
	f := quick()
	if err := f.fetch(t.Context(), file{url: server.URL + "/file", sum: sum(want), size: int64(len(want))}, to, func(n int64) {
		if n < most {
			t.Error("it goes backwards")
		}
		most = n
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(to); !bytes.Equal(got, want) || asked < 5 || most != int64(len(want)) {
		t.Errorf("%d bytes after %d requests, told of %d", len(got), asked, most)
	}
	// What is there is not fetched again.
	before := asked
	if err := f.fetch(t.Context(), file{url: server.URL + "/file", sum: sum(want)}, to, func(int64) {}); err != nil || asked != before {
		t.Error(err, asked-before, "more requests")
	}
	if _, err := os.Stat(to + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Error("the part is still there")
	}
}

// cutting breaks the line after so many bytes.
type cutting struct {
	http.ResponseWriter
	left int
}

func (c *cutting) Write(b []byte) (int, error) {
	if len(b) > c.left {
		_, _ = c.ResponseWriter.Write(b[:c.left])
		panic(http.ErrAbortHandler)
	}
	c.left -= len(b)
	return c.ResponseWriter.Write(b)
}

func TestADownloadThatIsNotTheOne(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := map[string]int{"/gone": 404, "/busy": 503}[r.URL.Path]; code != 0 {
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write([]byte("another file"))
	}))
	to := filepath.Join(t.TempDir(), "file")
	nothing := func(int64) {}
	if err := quick().fetch(t.Context(), file{url: server.URL + "/file", sum: sum([]byte("the file"))}, to, nothing); !errors.Is(err, errOther) {
		t.Error(err)
	}
	if left, _ := filepath.Glob(to + "*"); len(left) != 0 {
		t.Error("it kept", left)
	}
	// The line is up, and somebody says no: that does not mend itself.
	if err := quick().fetch(t.Context(), file{url: server.URL + "/gone"}, to, nothing); !errors.Is(err, errOther) || errors.Is(err, ErrOffline) || !strings.Contains(err.Error(), "404") {
		t.Error(err)
	}
	if err := quick().fetch(t.Context(), file{url: server.URL + "/busy"}, to, nothing); !errors.Is(err, ErrOffline) || !strings.Contains(err.Error(), "503") {
		t.Error(err)
	}
	if !quick().answers(t.Context(), server.URL) {
		t.Error("the site is there")
	}
	server.Close()
	if err := quick().fetch(t.Context(), file{url: server.URL + "/file"}, to, nothing); !errors.Is(err, ErrOffline) {
		t.Error(err)
	}
	if quick().answers(t.Context(), server.URL) {
		t.Error("nobody is there")
	}
}

// packed is an archive of each kind with these files.
func packed(t *testing.T, kind string, files map[string]string, links map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	if kind == ".zip" {
		z := zip.NewWriter(&out)
		for name, text := range files {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(text))
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	var plain bytes.Buffer
	w := tar.NewWriter(&plain)
	for name, text := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0755, Size: int64(len(text))}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(text))
	}
	for name, to := range links {
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: to}); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	if kind == ".tar.zst" {
		z, err := zstd.NewWriter(&out)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = z.Write(plain.Bytes())
		z.Close()
	} else {
		z := gzip.NewWriter(&out)
		_, _ = z.Write(plain.Bytes())
		z.Close()
	}
	return out.Bytes()
}

func TestAnArchiveStaysInItsFolder(t *testing.T) {
	try := func(kind string, files, links map[string]string) (string, error) {
		dir := t.TempDir()
		archive := filepath.Join(dir, "archive"+kind)
		if err := os.WriteFile(archive, packed(t, kind, files, links), 0600); err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, "to")
		if err := os.Mkdir(to, 0700); err != nil {
			t.Fatal(err)
		}
		err := unpack(t.Context(), archive, archive, to)
		if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 2 {
			t.Error("something is outside of the folder", left)
		}
		return to, err
	}
	for _, kind := range []string{".tgz", ".tar.zst", ".zip"} {
		links := map[string]string{"lib/ollama/lib.so": "lib.so.1"}
		if kind == ".zip" || runtime.GOOS == "windows" { // what Windows gets has none
			links = nil
		}
		to, err := try(kind, map[string]string{"bin/ollama": "program", "./lib/ollama/lib.so.1": "library"}, links)
		if err != nil {
			t.Fatal(kind, err)
		}
		if b, err := os.ReadFile(filepath.Join(to, "bin", "ollama")); err != nil || string(b) != "program" {
			t.Error(kind, string(b), err)
		}
		if b, err := os.ReadFile(filepath.Join(to, "lib", "ollama", "lib.so")); links != nil && (err != nil || string(b) != "library") {
			t.Error(kind, string(b), err)
		}
		for _, name := range []string{"../out", "bin/../../out", "/out"} {
			if _, err := try(kind, map[string]string{name: "x"}, nil); err == nil && name != "/out" {
				t.Error(kind, "takes a file named", name)
			}
		}
	}
	for name, to := range map[string]string{"a": "../out", "b": "/etc/passwd", "lib/c": "../../out"} {
		if _, err := try(".tgz", nil, map[string]string{name: to}); err == nil {
			t.Error("takes a link to", to)
		}
	}
}
