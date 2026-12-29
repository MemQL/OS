package repo

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// notByItself are the live tests that `make test-live` leaves out, and why.
var notByItself = map[string]string{
	"TestLocalMacInference":                  "it runs a model on this very Mac, and only when somebody allows that",
	"TestAnInstanceFromTheVersionBeforeLive": "it needs the programs of the version before, which `make test-before` builds",
}

var (
	livePattern = regexp.MustCompile(`LIVE_RUN:-\^\(([^)]*)\)\$`)
	liveFolder  = regexp.MustCompile(`-run "\$pattern" \./(\S+)`)
	liveTest    = regexp.MustCompile(`(?m)^func (Test\w+)\(`)
)

// scripts/live.sh names each live test it runs. One that is missing there runs
// nowhere, and nothing fails. The list is one long line, so two branches that
// both add to it conflict, and a name is easily lost.
func TestEveryLiveTestIsRun(t *testing.T) {
	script, err := os.ReadFile("../../scripts/live.sh")
	if err != nil {
		t.Fatal(err)
	}
	pattern, folders := livePattern.FindSubmatch(script), liveFolder.FindAllSubmatch(script, -1)
	if pattern == nil || len(folders) == 0 {
		t.Fatal("scripts/live.sh has no list of live tests, or runs it nowhere")
	}
	listed := strings.Split(string(pattern[1]), "|")
	var there []string
	for _, folder := range folders {
		files, err := filepath.Glob("../../" + string(folder[1]) + "/*_test.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("no tests in %s: %v", folder[1], err)
		}
		for _, file := range files {
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(source), "//go:build live\n") {
				continue
			}
			for _, test := range liveTest.FindAllSubmatch(source, -1) {
				name := string(test[1])
				there = append(there, name)
				if _, left := notByItself[name]; name != "TestMain" && left == slices.Contains(listed, name) {
					t.Errorf("%s in %s: listed in scripts/live.sh %v, left out on purpose %v", name, file, !left, left)
				}
			}
		}
	}
	for i, name := range listed {
		if !slices.Contains(there, name) {
			t.Errorf("scripts/live.sh names %s, which is no live test", name)
		}
		if slices.Contains(listed[:i], name) {
			t.Errorf("scripts/live.sh names %s twice", name)
		}
	}
}
