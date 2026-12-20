package suggest

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// The installed Campaigns declarations at the time of review.
const (
	audienceName    = "Choose a short name, such as Product updates."
	audienceAbout   = "Describe who belongs here and how they join."
	audienceStatus  = "Only active audiences are available for new journeys. Archiving keeps their history."
	audienceConfirm = "Choose Required to keep new members pending until they confirm by email."
)

func audienceFields() []Field {
	return []Field{
		{Name: "name", Documentation: audienceName},
		{Name: "status", Documentation: audienceStatus, Choices: []string{"active", "archived"}},
		{Name: "confirmation", Documentation: audienceConfirm, Choices: []string{"none", "required"}},
	}
}

func labels(v *View) []string {
	var out []string
	for _, f := range v.Fields {
		out = append(out, f.Field)
	}
	return out
}

func TestFieldViewsUseOnlyReviewedPermittedFields(t *testing.T) {
	v := NewView("campaigns", "table", "audience", audienceFields())
	if v == nil || !slices.Equal(labels(v), []string{"name", "status", "confirmation"}) {
		t.Fatalf("missing reviewed fields %+v", v)
	}
	system, user, schema := v.Question()
	if system == "" || !json.Valid(user) || !json.Valid(schema) {
		t.Fatal("incomplete question")
	}
	for _, want := range []string{`"view":"table"`, "Status", "Confirmation", `"active"`, `"required"`, "new journeys"} {
		if !strings.Contains(string(user), want) {
			t.Error("missing reviewed evidence", want)
		}
	}
	// Reviewed evidence replaces the installed prose. A permitted field that
	// is not in this view, such as the description, is never mentioned.
	for _, bad := range []string{audienceName, audienceStatus, audienceConfirm, "Product updates", "Description", "who belongs"} {
		if strings.Contains(string(user), bad) || strings.Contains(system, bad) {
			t.Error("unreviewed or unpermitted text", bad)
		}
	}
	reversed := audienceFields()
	slices.Reverse(reversed)
	if got := NewView("campaigns", "table", "audience", reversed); got == nil || !slices.Equal(labels(got), []string{"confirmation", "status", "name"}) {
		t.Error("the view's own order must be kept")
	}

	alt := audienceFields()
	alt[1].Documentation = audienceStatus + " Deleted after a day."
	if got := NewView("campaigns", "table", "audience", alt); got == nil || !slices.Equal(labels(got), []string{"name", "confirmation"}) {
		t.Error("changed documentation must withdraw that field")
	}
	for _, choices := range [][]string{{"required", "none"}, {"none", "required", "double"}, nil} {
		alt = audienceFields()
		alt[2].Choices = choices
		if got := NewView("campaigns", "table", "audience", alt); got == nil || !slices.Equal(labels(got), []string{"name", "status"}) {
			t.Error("changed choices must withdraw that field", choices)
		}
	}
	alt = audienceFields()
	alt[0].Choices = []string{"a", "b"}
	if got := NewView("campaigns", "table", "audience", alt); got == nil || len(got.Fields) != 2 {
		t.Error("a free-text field cannot gain choices")
	}

	owner := Field{Name: "ownerUserId", Documentation: "v1:identity:user.id of the person who created the audience. Kept across edits."}
	for name, fields := range map[string][]Field{
		"single field":     audienceFields()[:1],
		"unreviewed field": {audienceFields()[0], owner},
		"duplicate field":  append(audienceFields(), audienceFields()[0]),
		"no fields":        nil,
		"too many fields":  slices.Repeat(audienceFields(), 30),
	} {
		if NewView("campaigns", "table", "audience", fields) != nil {
			t.Error("accepted", name)
		}
	}
	for _, scope := range [][3]string{{"fleet", "table", "audience"}, {"campaigns", "table", "journey"}, {"campaigns", "chart", "audience"}, {"campaigns", "", "audience"}} {
		if NewView(scope[0], scope[1], scope[2], audienceFields()) != nil {
			t.Error("inferred from names alone", scope)
		}
	}

	// A reviewed form shows its length bound in the same description.
	form := append(audienceFields(), Field{Name: "description", Documentation: audienceAbout})
	form[0].Documentation = audienceName + " (100 characters max)"
	if got := NewView("campaigns", "form", "audience", form); got == nil || len(got.Fields) != 4 {
		t.Error("form length note")
	}
	form[0].Documentation = audienceName + " (100 characters max) and more"
	if got := NewView("campaigns", "form", "audience", form); got == nil || len(got.Fields) != 3 {
		t.Error("unreviewed suffix")
	}
	form[0].Documentation = strings.Repeat("x", 8192) + audienceName
	if got := NewView("campaigns", "form", "audience", form); got == nil || len(got.Fields) != 3 {
		t.Error("unbounded")
	}
}

func TestFieldVocabularyCoversEachReviewedView(t *testing.T) {
	sender := []Field{
		{Name: "address", Documentation: "The From address, stored lowercase. It becomes a header, so it is checked to be one bare mailbox before it is stored."},
		{Name: "fromName", Documentation: "The display name on the From header, e.g. 'Example News'. At most 100 characters."},
		{Name: "replyTo", Documentation: "The Reply-To of mail sent as this identity. Empty means replies go to the sending address itself."},
		{Name: "status", Documentation: "Whether this identity may be used. 'disabled' retires a mailbox without deleting the row past deliveries name. A send naming a disabled identity is refused, never sent from another mailbox.", Choices: []string{"active", "disabled"}},
	}
	template := []Field{
		{Name: "name", Documentation: "Name for the template, e.g. 'August product update'. Distinct from the subject line, which is what the recipient sees."},
		{Name: "status", Documentation: "'draft' is being written; 'ready' may be sent; 'archived' stays readable for what names it and is offered to nothing.", Choices: []string{"draft", "ready", "archived"}},
		{Name: "purpose", Documentation: "'transactional' is a message about one person's own request: it carries no unsubscribe and is sent only to that person, never to a list, so a journey step refuses it. 'marketing' is everything else, and absent reads as marketing.", Choices: []string{"marketing", "transactional"}},
	}
	for _, tc := range []struct {
		kind, subject string
		fields        []Field
		want          int
	}{
		{"record", "sender", sender, 4}, {"table", "sender", sender[1:2:2], 0}, {"table", "sender", []Field{sender[1], sender[3]}, 2},
		{"record", "template", template, 3}, {"table", "template", template, 3},
		{"record", "audience", append(audienceFields(), Field{Name: "description", Documentation: audienceAbout}), 4},
		{"form", "template", template, 0},
	} {
		got := NewView("campaigns", tc.kind, tc.subject, tc.fields)
		if tc.want == 0 && got != nil || tc.want > 0 && (got == nil || len(got.Fields) != tc.want) {
			t.Errorf("%s %s: %+v", tc.kind, tc.subject, got)
		}
	}
}

func TestFieldResolutionIsClosed(t *testing.T) {
	v := NewView("campaigns", "record", "audience", audienceFields())
	const good = `{"explanation":"detail","values":"each","component":"notes"}`
	p := v.Resolve([]byte(good))
	if p == nil || p.Kind != "record" || p.Component != "notes" || len(p.Fields) != 3 {
		t.Fatalf("bad presentation %+v", p)
	}
	status := p.Fields[1]
	if status.Field != "status" || status.Label != "Status" || len(status.Values) != 2 || status.Values[0].Value != "active" || status.Values[1].Value != "archived" || status.Values[0].Meaning == "" {
		t.Fatalf("bad values %+v", status)
	}
	if len(p.Fields[0].Values) != 0 {
		t.Error("a free-text field has no values to explain")
	}
	brief := v.Resolve([]byte(`{"component":"facts","values":"none","explanation":"brief"}`))
	if brief == nil || brief.Component != "facts" || brief.Fields[1].Values != nil || brief.Fields[1].Explanation == status.Explanation || len(brief.Fields[1].Explanation) >= len(status.Explanation) {
		t.Fatalf("bad brief presentation %+v", brief)
	}
	for _, bad := range []string{
		good + good, good + " x", `{}`, `null`, `[]`, `"each"`,
		`{"explanation":"detail","values":"each"}`,
		`{"explanation":"detail","explanation":"brief","values":"each","component":"notes"}`,
		`{"Explanation":"detail","values":"each","component":"notes"}`,
		strings.Replace(good, "notes", "chart", 1), strings.Replace(good, "each", "all", 1), strings.Replace(good, "detail", "<b>", 1),
		strings.Replace(good, `"notes"}`, `"notes","field":"name"}`, 1),
		`{"explanation":"detail","values":"each","component":"notes"` + strings.Repeat(" ", 256) + `}`,
	} {
		if v.Resolve([]byte(bad)) != nil {
			t.Error("accepted", bad)
		}
	}
	var none *View
	if none.Resolve([]byte(good)) != nil {
		t.Error("no view, no presentation")
	}
	if s, u, _ := none.Question(); s != "" || u != nil {
		t.Error("no view, no question")
	}
}

// The browser accepts only these shapes, in interface/web/app/src/flow/guide.ts.
// Reviewed text outside them would withdraw every proposal for its view
// without a sign, so every resolution of every reviewed view must fit.
func TestFieldTextFitsTheBrowserGrammar(t *testing.T) {
	sentence := regexp.MustCompile(`^[A-Z][A-Za-z0-9 ,.;:'’()-]*$`)
	name := regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,63}$`)
	code := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	fits := func(s string, limit int) bool { return len(utf16.Encode([]rune(s))) <= limit && sentence.MatchString(s) }
	views := map[[3]string][]Field{}
	for _, c := range fieldClauses {
		for _, kind := range c.kinds {
			key := [3]string{c.app, kind, c.subject}
			views[key] = append(views[key], Field{Name: c.field, Documentation: c.documentation, Choices: c.values})
		}
	}
	for key, fields := range views {
		v := NewView(key[0], key[1], key[2], fields)
		if v == nil || len(v.Fields) != len(fields) {
			t.Fatal("a reviewed view lost a field", key)
		}
		for _, explanation := range fieldEdits["explanation"] {
			for _, values := range fieldEdits["values"] {
				for _, component := range fieldEdits["component"] {
					raw, _ := json.Marshal(map[string]string{"explanation": explanation, "values": values, "component": component})
					p := v.Resolve(raw)
					if p == nil || p.Kind != key[1] || len(p.Fields) == 0 || len(p.Fields) > 32 {
						t.Fatal("unresolved", key, string(raw))
					}
					for _, f := range p.Fields {
						if !name.MatchString(f.Field) || !fits(f.Label, 40) || !fits(f.Explanation, 240) || len(f.Values) > 8 {
							t.Errorf("%v %s does not fit the browser: %q %q", key, f.Field, f.Label, f.Explanation)
						}
						for _, m := range f.Values {
							if !code.MatchString(m.Value) || !fits(m.Meaning, 120) {
								t.Errorf("%v %s value does not fit the browser: %q %q", key, f.Field, m.Value, m.Meaning)
							}
						}
					}
				}
			}
		}
	}
}
