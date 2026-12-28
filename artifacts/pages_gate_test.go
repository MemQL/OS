package artifacts

// pages_gate_test.go -- what holds for every page in this folder. It needs no browser:
// it reads the files. That a page asks only for tasks that the apps offer is held in
// node/pages_gate_test.go, where every app is.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Whoever publishes a page says what the connector and the assistant are called. So a
// name of the samples that is left anywhere is one that a person would read there.
func TestPagesSayNoNameOfTheirOwn(t *testing.T) {
	pages, err := Pages(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		into := t.TempDir()
		files, err := page.PutTogether(Instance{Connector: "A", Assistant: "B"}, into)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			text, err := os.ReadFile(filepath.Join(into, file))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{page.Sample.Connector, page.Sample.Assistant} {
				if strings.Contains(string(text), name) {
					t.Errorf("%s: %s says %q, whoever publishes it", page, file, name)
				}
			}
		}
	}
}
