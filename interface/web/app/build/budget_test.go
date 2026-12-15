package build_test

import (
	"bytes"
	"compress/gzip"
	"testing"

	"github.com/MemQL/OS/interface/web/app/build"
)

// budget is the most the page's first load may weigh after gzip: app.js and
// app.css together.
const budget = 51200

func gzipped(t *testing.T, b []byte) int {
	t.Helper()
	var out bytes.Buffer
	w, err := gzip.NewWriterLevel(&out, gzip.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Len()
}

func TestThePageFitsItsBudget(t *testing.T) {
	out, err := build.Bundle("src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	js, css := gzipped(t, out.JS), gzipped(t, out.CSS)
	t.Logf("app.js %d bytes gzipped (%d raw), app.css %d bytes gzipped (%d raw), %d of %d", js, len(out.JS), css, len(out.CSS), js+css, budget)
	if js+css > budget {
		t.Fatalf("app.js is %d bytes and app.css %d bytes after gzip: %d, over the budget of %d", js, css, js+css, budget)
	}
}

// No skin is in the first load: a skin is its own stylesheet.
func TestTheFirstLoadHoldsNoSkin(t *testing.T) {
	out, err := build.Bundle("src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.CSS, []byte("data-look")) || bytes.Contains(out.JS, []byte("@scope")) {
		t.Fatal("the first bundle holds a skin")
	}
}
