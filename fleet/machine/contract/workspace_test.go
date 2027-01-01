package contract

import (
	"strings"
	"testing"
)

func TestSuppliedWorkspace(t *testing.T) {
	w := &WorkspaceTask{Files: map[string]string{"one.go": "package one", "note.txt": "a"}, Output: "one.go"}
	a := ExtensionTask{ID: Codex, Prompt: "Correct one.go", Workspace: w}
	if !a.Plain() {
		t.Fatal("source rejected")
	}
	for _, name := range []string{"../../one.go", "/one.go", "AGENTS.md", "Claude.md", "one.env", "bad..js", "ONE.go", "x/.env", "a\u0000.go", "settings.json", "mcp.json"} {
		w.Files[name] = "data"
		if a.Plain() {
			t.Errorf("accepted %q", name)
		}
		delete(w.Files, name)
	}
	w.Output = "other.go"
	if a.Plain() {
		t.Fatal("must edit an existing file")
	}
	w.Output = "one.go"
	w.Files["one.go"] = strings.Repeat("x", MaxWorkspaceSourceBytes)
	if a.Plain() {
		t.Fatal("total input")
	}
	r := WorkspaceResult{Output: "one.go", Content: "package two", Tools: 1}
	if !r.Plain() {
		t.Fatal("valid")
	}
	r.Tools = 0
	if r.Plain() {
		t.Fatal("no tools")
	}
	r.Tools = 1
	r.Content = strings.Repeat("<", 2000)
	if r.Plain() {
		t.Fatal("wire size")
	}
}
