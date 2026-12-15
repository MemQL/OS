package build_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/MemQL/OS/interface/web/app/build"
)

// inputs bundles the entry, relative to the app's folder, and returns the
// files the bundle is made of, by their paths from that folder.
func inputs(t *testing.T, entry string) []string {
	t.Helper()
	result := api.Build(api.BuildOptions{
		EntryPoints:   []string{entry},
		Bundle:        true,
		Write:         false,
		Metafile:      true,
		Format:        api.FormatESModule,
		Target:        api.ES2022,
		Platform:      api.PlatformBrowser,
		AbsWorkingDir: build.Dir(),
		Outfile:       "out.js",
		LogLevel:      api.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		t.Fatalf("bundle %s: %s", entry, result.Errors[0].Text)
	}
	var meta struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(result.Metafile), &meta); err != nil {
		t.Fatal(err)
	}
	var files []string
	for f := range meta.Inputs {
		files = append(files, f)
	}
	return files
}

// The welcome is a bundle of its own, loaded only on a first visit: the
// page's first bundle holds none of it, so the welcome cannot make it grow.
func TestThePageBundleHoldsNothingOfTheWelcome(t *testing.T) {
	for _, f := range inputs(t, "src/main.ts") {
		if strings.HasPrefix(f, "src/welcome/") {
			t.Errorf("the page's bundle holds %s", f)
		}
	}
}

// The welcome's rules take nothing but types from the rest of the page, so
// their bundle is made of the welcome's own files only.
func TestTheWelcomeRulesBundleHoldsOnlyTheWelcome(t *testing.T) {
	files := inputs(t, "src/welcome/rules.ts")
	if len(files) == 0 {
		t.Fatal("the bundle has no input")
	}
	for _, f := range files {
		if !strings.HasPrefix(f, "src/welcome/") {
			t.Errorf("the welcome's bundle holds %s", f)
		}
	}
}
