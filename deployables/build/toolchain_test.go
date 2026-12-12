package build

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The same container plan is exercised by local builds, live tests and the
// release image. The release check uses this version without a separate pin.
func workbenchNodeVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../deploy/workbench-image/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^FROM node:([0-9]+[.][0-9]+[.][0-9]+)-bookworm@sha256:[0-9a-f]{64}$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("expected a digest and exact Node version in the workbench image")
	}
	return string(m[1])
}

func TestBuildImagesTrackWorkbench(t *testing.T) {
	version := workbenchNodeVersion(t)
	want := regexp.MustCompile(`^node:` + regexp.QuoteMeta(version) + `-bookworm-slim@sha256:[0-9a-f]{64}$`)
	if !want.MatchString(defaultBuildImage) {
		t.Fatalf("local worker must pin the workbench version %s by digest", version)
	}
	raw, err := os.ReadFile("../../scripts/workbench-live.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "MEMQL_DEPLOYABLES_BUILD_IMAGE:-"+defaultBuildImage+"}") {
		t.Fatal("live worker does not pull the local worker's default image")
	}
}
