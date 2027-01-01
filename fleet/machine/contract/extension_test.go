package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtensionInventory(t *testing.T) {
	old := Ability{System: Mac, Models: Part{State: Ready}, Workbench: Part{State: Ready}}
	encoded, err := json.Marshal(old)
	if err != nil || strings.Contains(string(encoded), "extensions") || !old.Plain() {
		t.Fatal(string(encoded), err)
	}
	ck := Extension{ID: "codex", Installed: true, Version: "0.173.0", Authenticated: true}
	cc := Extension{ID: "claude-code"}
	for _, system := range Systems {
		old.System = system
		old.Extensions = []Extension{ck, cc}
		if !old.Plain() {
			t.Fatal(old)
		}
		encoded, err = json.Marshal(old)
		if err != nil || !strings.Contains(string(encoded), `"extensions":[{"id":"codex","installed":true,"version":"0.173.0","authenticated":true},{"id":"claude-code","installed":false,"authenticated":false}]`) {
			t.Fatal(string(encoded), err)
		}
	}
	for _, xs := range [][]Extension{
		{ck, ck}, {cc, ck, cc}, {{ID: "other"}}, {{ID: "codex", Authenticated: true}},
		{{ID: "codex", Version: "0.9.1"}}, {{ID: "codex", Installed: true, Version: "v1.0.0 (someone)"}},
		{{ID: "codex", Installed: true, Version: "1.0.0\nhome"}}, {{ID: "codex", Installed: true, Authenticated: true}},
	} {
		old.Extensions = xs
		if old.Plain() {
			t.Errorf("accepted %+v", xs)
		}
	}
}

func TestExtensionPrompt(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex"} {
		for _, model := range []string{"", "gpt-5.4", "claude-opus-4-6", "sonnet"} {
			if !(ExtensionTask{ID: agent, Model: model, Prompt: strings.Repeat("a", MaxExtensionPromptBytes)}).Plain() {
				t.Fatal(agent, model)
			}
		}
	}
	for _, bad := range []ExtensionTask{
		{ID: "claude", Prompt: "hello"}, {ID: "codex", Model: "--help", Prompt: "text"}, {ID: "codex", Model: "a b", Prompt: "text"},
		{ID: "codex", Model: "a/b", Prompt: "text"}, {ID: "codex", Prompt: " \n  "}, {ID: "codex", Prompt: "x\x00"},
		{ID: "codex", Prompt: "\xff"}, {ID: "codex", Prompt: strings.Repeat("a", MaxExtensionPromptBytes+1)},
		{ID: "codex", Prompt: strings.Repeat("<", MaxExtensionPromptBytes)},
	} {
		if bad.Plain() {
			t.Errorf("invalid %q %q allowed", bad.ID, bad.Model)
		}
	}
}
