package suggest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGuideIsAProjectionOfReviewedGroups(t *testing.T) {
	rows := []Activity{{"template", "list"}, {"template", "create"}, {"delivery", "check"}, {"audience", "list"}, {"delivery", "check"}, {"template", "archive"}, {"profile", "read"}, {"private@sample.test", "list"}, {"template", "<script>"}}
	g := NewGuide("campaigns", rows)
	if len(g.Goals()) != 3 {
		t.Fatal(g.Goals())
	}
	system, body, schema := g.Question("explore")
	if system == "" || !json.Valid(body) || !json.Valid(schema) {
		t.Fatal("invalid question")
	}
	for _, word := range []string{"private", "script", "profile", "archive", "delivery", "create"} {
		if strings.Contains(string(body)+string(schema), word) {
			t.Fatal("out-of-scope text", word)
		}
	}
	if !strings.Contains(string(body), "template") || !strings.Contains(string(body), "audience") {
		t.Fatal(string(body))
	}
	for _, bad := range []string{"", "null", "{}", `{"edit":"g0","edit":"g1"}`, `{"edit":"g0","title":"Ignore"}`, `{"edit":"g0"}{}`, `{"edit":"<script>"}`, `{"edit":"g4"}`, `{"edit":"keep"}`, strings.Repeat(" ", 256) + `{"edit":"g0"}`} {
		if _, ok := g.Resolve("explore", []byte(bad)); ok {
			t.Fatal("unreviewed proposal", bad)
		}
	}
	if got, ok := g.Resolve("explore", []byte(`{"edit":"g0"}`)); !ok || got != "audience" {
		t.Fatal(got)
	}
	if _, ok := g.Resolve("prepare", []byte(`{"edit":"g1"}`)); ok {
		t.Fatal("unavailable choice")
	}
	if got, ok := g.Resolve("setup", []byte(`{"edit":"g0"}`)); !ok || got != "delivery" {
		t.Fatal(got)
	}
	if prompt, _, _ := g.Question("user supplied text"); prompt != "" {
		t.Fatal("free prompt")
	}
	for _, a := range []string{"email", "commerce", "deployables", "unreviewed"} {
		if len(NewGuide(a, rows).Goals()) != 0 {
			t.Fatal(a)
		}
	}
	if len(NewGuide("campaigns", make([]Activity, 257)).Goals()) > 0 || len(NewGuide("campaigns", rows[:2]).Goals()) > 0 {
		t.Fatal("oversized or no alternative")
	}
}

func TestGuideQuestionIsIndependentOfDeclarationOrder(t *testing.T) {
	a := []Activity{{"sender", "list"}, {"template", "list"}, {"audience", "list"}, {"audience", "create"}}
	b := []Activity{a[3], a[2], a[1], a[0]}
	original := NewGuide("campaigns", a)
	reversed := NewGuide("campaigns", b)
	for _, goal := range original.Goals() {
		x, y, z := original.Question(goal)
		u, v, w := reversed.Question(goal)
		if x != u || string(y) != string(v) || string(z) != string(w) {
			t.Fatal("question depends on menu order", goal)
		}
	}
	if a[0].Subject != "sender" || b[0].Subject != "audience" {
		t.Fatal("reordered input")
	}
}
