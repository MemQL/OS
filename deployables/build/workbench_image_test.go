//go:build releaseimages

package build

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"testing"
)

// Exercise the real build runner against the published workbench toolchain.
// The deployment fixture contains only source, so no prebuilt output can pass.
func TestPublishedWorkbenchBuildsSource(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("D8_OS_PINS"))
	if err != nil {
		t.Fatal(err)
	}
	var pins map[string]string
	if err := json.Unmarshal(data, &pins); err != nil {
		t.Fatal(err)
	}
	image := pins["workbench"]
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$`).MatchString(image) {
		t.Fatal("expected the published workbench digest in D8_OS_PINS")
	}
	if out, err := exec.CommandContext(t.Context(), "docker", "pull", image).CombinedOutput(); err != nil {
		t.Fatalf("pull workbench: %v: %s", err, out)
	}

	t.Setenv("MEMQL_DEPLOYABLES_BUILD_IMAGE", image)
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_NETWORK", "none")
	source, plan := fixture(t, false)
	source["web/build.sh"].Mode = 0644
	source["web/build.sh"].Data = []byte(`set -eu
. /etc/os-release
test "$ID:$VERSION_ID" = debian:12
test "$(id -u)" = 10001
test -x /node || { echo "workbench user cannot execute /node" >&2; exit 1; }
test -z "${MEMQL_DATABASE_DSN:-}"
test ! -S /var/run/docker.sock
docker --version >/dev/null
git init -q
test "$(git rev-parse --is-inside-work-tree)" = true
mkdir -p dist
node -e 'if (process.versions.node !== "` + workbenchNodeVersion(t) + `") process.exit(1); require("fs").writeFileSync("dist/index.html", "built from source")'
`)
	files, err := newWorker().localBuild(t.Context(), "workbench-image", source, plan)
	if err != nil {
		t.Fatal(err)
	}
	if string(files["index.html"]) != "built from source" {
		t.Fatal("the built bundle did not contain the generated page")
	}
}
