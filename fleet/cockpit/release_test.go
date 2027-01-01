package cockpit

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/fleet/machine/contract"
)

func TestReleaseRequiresTheCompleteStampedBundle(t *testing.T) {
	in := packed("program").(fstest.MapFS)
	if release(in) != "" || !complete(in) {
		t.Fatal("an older bundle remains usable without claiming a release")
	}
	var manifest strings.Builder
	fmt.Fprintln(&manifest, contract.CockpitVersion)
	for _, build := range builds {
		fmt.Fprintf(&manifest, "%x  %s.gz\n", sha256.Sum256(in[file(build)].Data), build)
	}
	set := func(data string) { in["program/release"] = &fstest.MapFile{Data: []byte(data)} }
	stamp := manifest.String()
	set(stamp)
	if got := release(in); got != contract.CockpitVersion {
		t.Fatalf("release %q", got)
	}
	for _, build := range builds {
		path := file(build)
		saved := in[path]
		delete(in, path)
		if release(in) != "" {
			t.Errorf("accepted missing %s", path)
		}
		in[path] = &fstest.MapFile{Data: []byte("different")}
		if release(in) != "" {
			t.Errorf("accepted changed %s", path)
		}
		in[path] = saved
	}
	for _, bad := range []string{"", stamp + "extra\n", strings.TrimSuffix(stamp, "\n"),
		strings.Replace(stamp, contract.CockpitVersion, "99.0.0", 1),
		strings.Replace(stamp, contract.CockpitVersion, "02.0.0", 1),
		strings.Replace(stamp, "linux-arm64", "linux-amd64", 1)} {
		set(bad)
		if release(in) != "" {
			t.Error("accepted an incorrect manifest")
		}
	}
}

// A source checkout may have no programs, or programs from before the stamp.
// A stamped build of this release must agree with the bytes Go embedded.
func TestEmbeddedCockpitRelease(t *testing.T) {
	var want string
	if stamp, err := built.ReadFile("program/release"); err == nil && strings.HasPrefix(string(stamp), contract.CockpitVersion+"\n") {
		want = contract.CockpitVersion
	}
	if got := Release(); got != want {
		t.Errorf("embedded release %q, want %q", got, want)
	}
}
