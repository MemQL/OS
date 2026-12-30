package browser_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// teamCalls are the Engine's files that refuse a call about who has the instance and who is on
// its team, by their package.
var teamCalls = map[string][]string{
	"github.com/MemQL/Engine/component/identity/http": {"ownership.go", "manager.go", "leaving.go", "way_back.go"},
	"github.com/MemQL/Engine/component/memql":         {"handing_on.go", "manager.go", "person_removal.go", "way_back.go", "recovery_key_use.go"},
}

var refusedWith = regexp.MustCompile(`(?:roleRefused\(|\bCode:\s*|writeCodedError\(w, r, [\w.]+, )"([a-z_]+)"`)

// teamCodes are the codes in those files, in the Engine that go.mod names. It has none while that
// Engine has no such calls. With them it has every file, so that one that moved is noticed.
func teamCodes(t *testing.T) []string {
	t.Helper()
	source := map[string]string{} // by file
	calls := false
	for pkg, names := range teamCalls {
		out, err := exec.Command("go", "list", "-find", "-f", "{{.Dir}}", pkg).Output()
		if err != nil {
			t.Fatalf("find %s: %v", pkg, err)
		}
		files, err := filepath.Glob(filepath.Join(strings.TrimSpace(string(out)), "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s has no files here: %v", pkg, err)
		}
		for _, file := range files {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			calls = calls || strings.Contains(string(text), `/auth/way-back"`)
			if slices.Contains(names, filepath.Base(file)) {
				source[pkg+"/"+filepath.Base(file)] = string(text)
			}
		}
	}
	if !calls {
		t.Log("the Engine that go.mod names has no calls about the team yet, so their codes are not compared")
		return []string{}
	}
	var codes []string
	for pkg, names := range teamCalls {
		for _, name := range names {
			found := refusedWith.FindAllStringSubmatch(source[pkg+"/"+name], -1)
			if len(found) == 0 {
				t.Errorf("%s/%s refuses nothing that this test reads", pkg, name)
			}
			for _, one := range found {
				codes = append(codes, one[1])
			}
		}
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}
