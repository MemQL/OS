package campaigns

import (
	"strings"
	"testing"
)

// TestTemplateContentHoldsItsRules: the content of a save is the email's four
// parts as text, and each rule a part breaks is said in its own sentence.
func TestTemplateContentHoldsItsRules(t *testing.T) {
	const (
		subjectRule   = "email subject must be a nonempty single line under 999 bytes"
		preheaderRule = "the preheader must be one line of at most 200 characters"
		textRule      = "email needs a plain-text body"
	)
	valid := func(more map[string]any) map[string]any {
		content := map[string]any{"subject": "Hello", "textBody": "Plain."}
		for k, v := range more {
			if v == nil {
				delete(content, k)
				continue
			}
			content[k] = v
		}
		return content
	}
	longKey := strings.Repeat("k", 70)
	for _, tc := range []struct {
		name    string
		content map[string]any
		want    string
	}{
		{"a field the content does not have", valid(map[string]any{"footer": "Sent with care."}), `unknown field "footer"`},
		{"the first unknown field, in order", valid(map[string]any{"zeta": 1, "alpha": 2}), `unknown field "alpha"`},
		{"a long unknown field, clipped", valid(map[string]any{longKey: true}), `unknown field "` + strings.Repeat("k", 60) + `..."`},
		{"a subject that is not text", valid(map[string]any{"subject": 5}), "subject must be text"},
		{"a preheader that is not text", valid(map[string]any{"preheader": true}), "preheader must be text"},
		{"a text body that is not text", valid(map[string]any{"textBody": []any{"x"}}), "textBody must be text"},
		{"an HTML body that is not text", valid(map[string]any{"htmlBody": map[string]any{"p": "x"}}), "htmlBody must be text"},
		{"the subject before the rest", valid(map[string]any{"subject": 1, "htmlBody": 2}), "subject must be text"},
		{"no content at all", nil, subjectRule},
		{"no subject", valid(map[string]any{"subject": nil}), subjectRule},
		{"a subject of spaces", valid(map[string]any{"subject": "   "}), subjectRule},
		{"a subject of two lines", valid(map[string]any{"subject": "Two\nlines"}), subjectRule},
		{"a control character in the subject", valid(map[string]any{"subject": "Hi\u0000there"}), subjectRule},
		{"a subject of 999 bytes", valid(map[string]any{"subject": strings.Repeat("a", 999)}), subjectRule},
		{"a subject of 1000 bytes in 500 letters", valid(map[string]any{"subject": strings.Repeat("é", 500)}), subjectRule},
		{"a preheader of 201 characters", valid(map[string]any{"preheader": strings.Repeat("é", 201)}), preheaderRule},
		{"a preheader of two lines", valid(map[string]any{"preheader": "Two\nlines"}), preheaderRule},
		{"no text body", valid(map[string]any{"textBody": nil}), textRule},
		{"a text body of blank lines", valid(map[string]any{"textBody": "  \n\t"}), textRule},
		{"an empty text body beside an HTML body", valid(map[string]any{"textBody": "", "htmlBody": "<p>Only HTML.</p>"}), textRule},
		{"a null text body", map[string]any{"subject": "Hello", "textBody": nil}, textRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseContent(tc.content); err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	for name, content := range map[string]map[string]any{
		"a subject of 998 bytes":                valid(map[string]any{"subject": strings.Repeat("a", 998)}),
		"a subject of 998 bytes in 499 letters": valid(map[string]any{"subject": strings.Repeat("é", 499)}),
		"a preheader of 200 characters":         valid(map[string]any{"preheader": strings.Repeat("é", 200)}),
		"an HTML body larger than a send takes": valid(map[string]any{"htmlBody": strings.Repeat("a", 2<<20+1)}),
	} {
		if _, err := parseContent(content); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}

	// The parts are kept as they were written, and a part sent as null is no
	// text at all.
	got, err := parseContent(map[string]any{"subject": " Hello ", "preheader": nil, "textBody": "Plain.\n", "htmlBody": "<p>Plain.</p>\n"})
	if err != nil {
		t.Fatal(err)
	}
	if want := (templateContent{Subject: " Hello ", TextBody: "Plain.\n", HTMLBody: "<p>Plain.</p>\n"}); got != want {
		t.Errorf("parseContent = %+v, want %+v", got, want)
	}
}
