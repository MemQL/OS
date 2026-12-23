package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// TestReviewCommandsParse: a decision names the review, the revision it was
// read at and one of the decisions, with a reason only where one is needed.
// Erasing is a command of its own, never a decision among the others.
func TestReviewCommandsParse(t *testing.T) {
	decide := func(more ...string) []string {
		return append([]string{"review-decide", "--site", "s", "--id", "r", "--revision", testRevision}, more...)
	}
	for _, args := range [][]string{
		{"reviews"}, {"reviews", "--site", "s", "--state", "lost"}, {"review", "--site", "s"}, {"review", "--id", "r"},
		decide(), decide("--decision", "like"), decide("--decision", "erase"),
		{"review-decide", "--site", "s", "--id", "r", "--decision", "publish"},
		{"review-erase", "--site", "s", "--id", "r"}, {"review-export", "--site", "s"},
		{"review-settings"}, {"review-settings", "--site", "s", "--display", "maybe"},
		{"review-settings", "--site", "s", "--display", "on", "--approver", "me"},
		{"review-settings", "--site", "s", "--invite", "21"}, {"review-settings", "--site", "s", "--template", "t", "--sender", "n"},
		{"review-settings", "--site", "s", "--invite", "off", "--display", "on"},
		{"review-log", "--site", "s", "--entry", "7", "--search", "soap"}, {"review-log", "--site", "s", "--entry", "7", "--after", "c"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{
		{"reviews", "--site", "s"}, {"reviews", "--site", "s", "--state", "published", "--search", "soap", "--after", "c"},
		{"review", "--site", "s", "--id", "r"}, decide("--decision", "publish"), decide("--decision", "decline", "--reason", "unrelated"),
		{"review-erase", "--site", "s", "--id", "r", "--revision", testRevision}, {"review-log", "--site", "s", "--entry", "7"},
		{"review-export", "--site", "s", "--file", "reviews.json"}, {"review-settings", "--site", "s"},
		{"review-settings", "--site", "s", "--display", "off"}, {"review-settings", "--site", "s", "--approver", "me"},
		{"review-settings", "--site", "s", "--invite", "21", "--template", "t", "--sender", "n"}, {"review-settings", "--site", "s", "--invite", "off"},
	} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// reviewCall answers a site whose review record can be exported.
func reviewCall(document string, asked *[]string) func(context.Context, string, map[string]any) ([]map[string]any, error) {
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		*asked = append(*asked, op)
		switch op {
		case "query siteById":
			return []map[string]any{{"id": "v1:deployables:site:s", "accountId": "v1:accounts:account:shop"}}, nil
		case "builtin deployableSection":
			return []map[string]any{{"id": "s", "revision": testRevision, "records": []any{map[string]any{"id": "exportReviews"}, map[string]any{"id": "eraseReviewer"}}}}, nil
		case "builtin deployableChange":
			return []map[string]any{{"id": "s", "applied": args["operation"], "document": document}}, nil
		}
		return nil, errors.New("unexpected " + op)
	}
}

// The export names people, so it goes to a new file its owner alone can read,
// never to the screen, and an existing file is never written over.
func TestReviewExportWritesAPrivateNewFile(t *testing.T) {
	const document = `{"format":"memql.reviews.export/v1","reviews":[{"author":"Reader"}],"decisions":[]}`
	path := filepath.Join(t.TempDir(), "reviews.json")
	c, err := parseCommand([]string{"review-export", "--site", "s", "--file", path})
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	out, err := c.perform(t.Context(), reviewCall(document, &asked), "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v, %v", info, err)
	}
	if held, err := os.ReadFile(path); err != nil || string(held) != document {
		t.Fatalf("the file holds %q, %v", held, err)
	}
	if out["file"] != path || out["reviews"] != 1 || out["document"] != nil {
		t.Fatalf("answered %v", out)
	}
	asked = nil
	if _, err := c.perform(t.Context(), reviewCall(`{"format":"memql.reviews.export/v1"}`, &asked), ""); err == nil || len(asked) != 0 {
		t.Fatalf("an existing file: err %v, asked %v", err, asked)
	}
	if held, _ := os.ReadFile(path); string(held) != document {
		t.Fatal("an existing file was written over")
	}
}

func TestReviewEraseErases(t *testing.T) {
	c, err := parseCommand([]string{"review-erase", "--site", "s", "--id", "r", "--revision", testRevision})
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	out, err := c.perform(t.Context(), reviewCall("", &asked), "")
	if err != nil || out["applied"] != "erase" || !strings.Contains(strings.Join(asked, ","), "deployableChange") {
		t.Fatalf("answered %v, %v after %v", out, err, asked)
	}
}
