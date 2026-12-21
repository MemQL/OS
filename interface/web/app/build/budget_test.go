package build_test

import (
	"bytes"
	"compress/gzip"
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/web/app/build"
)

// budget is the most the page's first load may weigh after gzip: app.js and
// app.css together.
const budget = 51200

// caps are the most each bundle may weigh after gzip, its script and its
// stylesheet together, by the bundle's name.
var caps = map[string]int{"app": budget, "welcome": 30720, "pieces": 46080, "ownership": 5120, "generated": 12288, "actions": 12288, "directory": 12288, "workspace": 12288, "guide": 6144, "statistics": 6144}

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

// Every bundle has a cap and keeps under it.
func TestEveryBundleFitsItsCap(t *testing.T) {
	for _, b := range build.Bundles() {
		limit, ok := caps[b.Name]
		if !ok {
			t.Errorf("the bundle %s has no cap", b.Name)
			continue
		}
		out, err := build.Bundle(b.Entry, true)
		if err != nil {
			t.Fatal(err)
		}
		js, css := gzipped(t, out.JS), gzipped(t, out.CSS)
		t.Logf("%s.js %d bytes gzipped (%d raw), %s.css %d bytes gzipped (%d raw), %d of %d", b.Name, js, len(out.JS), b.Name, css, len(out.CSS), js+css, limit)
		if js+css > limit {
			t.Errorf("%s.js and %s.css are %d bytes after gzip, over the cap of %d", b.Name, b.Name, js+css, limit)
		}
	}
}

// Keep the initial bundle first and the optional modules separate.
func TestThePageAndOnDemandBundles(t *testing.T) {
	want := []build.Named{
		{Name: "app", Entry: "src/main.ts"},
		{Name: "welcome", Entry: "src/welcome/main.ts"},
		{Name: "pieces", Entry: "src/pieces/main.ts"},
		{Name: "ownership", Entry: "src/flow/ownership.ts"},
		{Name: "generated", Entry: "src/flow/generated.ts"},
		{Name: "actions", Entry: "src/flow/actions.ts"},
		{Name: "directory", Entry: "src/flow/directory.ts"},
		{Name: "workspace", Entry: "src/flow/navigation.ts"},
		{Name: "guide", Entry: "src/flow/guide.ts"},
		{Name: "statistics", Entry: "src/flow/statistics.ts"},
	}
	if got := build.Bundles(); !slices.Equal(got, want) {
		t.Fatalf("the bundles are %+v, want %+v", got, want)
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

// A generated app receives shared flow and validation functions from the
// shell. Loading an app should never download another copy of those or load
// CSS. A sign-in or home visit should never carry the report implementation.
func TestGeneratedCodeIsOnlyInItsOwnBundle(t *testing.T) {
	const entry = "src/flow/generated.ts"
	script, err := build.Bundle(entry, true)
	if err != nil || len(script.JS) == 0 || len(script.CSS) != 0 {
		t.Fatalf("want a script only, got %d JS bytes and %d CSS bytes (%v)", len(script.JS), len(script.CSS), err)
	}
	initial := inputs(t, "src/main.ts")
	for _, f := range inputs(t, entry) {
		if slices.Contains(initial, f) {
			t.Errorf("both the page and generated apps carry %s", f)
		}
	}
}

func TestActionsAreLoadedSeparately(t *testing.T) {
	const entry = "src/flow/actions.ts"
	script, err := build.Bundle(entry, true)
	if err != nil || len(script.JS) == 0 || len(script.CSS) != 0 {
		t.Fatalf("actions script: %v", err)
	}
	initial := inputs(t, "src/main.ts")
	for _, f := range inputs(t, entry) {
		if slices.Contains(initial, f) {
			t.Errorf("duplicate in actions and page: %s", f)
		}
	}
}

// The guide to a screen's layouts and fields comes when a workspace screen
// first needs it: neither the page nor the workspace's own bundle carries it.
func TestTheGuideIsLoadedSeparately(t *testing.T) {
	const entry = "src/flow/guide.ts"
	script, err := build.Bundle(entry, true)
	if err != nil || len(script.JS) == 0 || len(script.CSS) != 0 {
		t.Fatalf("guide script: %v", err)
	}
	for _, other := range []string{"src/main.ts", "src/flow/navigation.ts"} {
		if slices.Contains(inputs(t, other), entry) {
			t.Errorf("%s carries the guide", other)
		}
	}
}

// The directory only needs routes. Including unbounded workflow metadata
// in the shell would make every signed-out visit pay for installed apps.
func TestOnlyGeneratedAppsCarryFullModels(t *testing.T) {
	const model = "src/builtin/apps.json"
	if slices.Contains(inputs(t, "src/main.ts"), model) || !slices.Contains(inputs(t, "src/flow/generated.ts"), model) {
		t.Fatal("expected the detailed catalogue only in the generated module")
	}
}

func TestDirectoryToolsAreOnlyInTheLateBundle(t *testing.T) {
	const entry = "src/flow/directory.ts"
	out, err := build.Bundle(entry, true)
	if err != nil || len(out.JS) == 0 || len(out.CSS) != 0 {
		t.Fatalf("want directory tools without a stylesheet, got %d, %d, %v", len(out.JS), len(out.CSS), err)
	}
	for _, initial := range []string{"src/main.ts", "src/flow/actions.ts", "src/flow/generated.ts"} {
		deps := inputs(t, initial)
		for _, file := range inputs(t, entry) {
			if slices.Contains(deps, file) {
				t.Errorf("%s also carries directory dependency %s", initial, file)
			}
		}
	}
}
