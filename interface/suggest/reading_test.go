package suggest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadingUsesOnlyRecognizedDocumentation(t *testing.T) {
	docs := []Document{
		{"audience", "list", "audiences", "An organization's audiences, or every audience the caller may read, newest first. DO NOT COPY."},
		{"template", "list", "templatesForAccount", "List the selected organization's template summaries without message bodies."},
		{"sender", "list", "senderIdentitiesForAccount", "The sending identities of one organization, newest first."},
		{"delivery", "check", "campaignSendingReadiness", "private unfamiliar instructions"},
		{"template", "create", "campaignSaveTemplate", "template summaries without message bodies"},
		{"machine", "list", "fleetMachines", "List the machines visible in the current account."},
	}
	r := NewReading("campaigns", docs)
	system, user, schema := r.Question()
	if len(r) != 3 || system == "" || !json.Valid(schema) || !strings.Contains(string(user), "without message bodies") || !strings.Contains(string(user), "newest first") {
		t.Fatalf("missing DSL semantics %s", user)
	}
	for _, bad := range []string{"DO NOT COPY", "private", "instructions", "machine", "delivery", "templatesForAccount", "create"} {
		if strings.Contains(string(user), bad) {
			t.Error("leak", bad)
		}
	}
	alt := append([]Document(nil), docs...)
	alt[0].Documentation = "Unknown text"
	if len(NewReading("campaigns", alt)) != 2 || NewReading("campaigns", alt[:2]) != nil || NewReading("commerce", docs) != nil {
		t.Error("inferred from names alone")
	}
	alt[0].Documentation = strings.Repeat("x", 8192) + docs[0].Documentation
	if len(NewReading("campaigns", alt)) != 2 {
		t.Error("unbounded")
	}
	alt[0] = docs[0]
	alt[0].Operation = "other"
	if len(NewReading("campaigns", alt)) != 2 {
		t.Error("unreviewed operation")
	}
}

func TestReadingResolvesClosedEditsOnly(t *testing.T) {
	r := NewReading("fleet", []Document{
		{"machine", "list", "fleetMachines", "List the machines visible in the current account."},
		{"fleet settings", "read", "fleetSettings", "Read or update model assignments and limits."},
	})
	const good = `{"heading":"topics","explanation":"detail","grouping":"activity","component":"facts"}`
	v := r.Resolve([]byte(good))
	if v == nil || v.Component != "facts" || len(v.Groups) != 2 || !strings.Contains(v.Heading, "Machines") {
		t.Fatalf("bad rendering %+v", v)
	}
	for _, bad := range []string{good + good, good[:len(good)-1] + `,"component":"notes"}`, strings.Replace(good, "facts", "password", 1), strings.Replace(good, "detail", "<html>", 1), strings.Replace(good, "activity", "sales", 1), strings.Replace(good, "topics", "execute", 1), good[:len(good)-1] + `,"task":"create"}`, `{}`, `{"edit":"g0"}`, `null`} {
		if r.Resolve([]byte(bad)) != nil {
			t.Error("accepted", bad)
		}
	}
}

func TestReadingDerivesOrderingFromCurrentDocumentation(t *testing.T) {
	docs := []Document{
		{"audience", "list", "audiences", "List the audiences this person can read, newest first."},
		{"template", "list", "templatesForAccount", "List the selected organization's template summaries without message bodies."},
	}
	for _, order := range []string{"newest first", "oldest first", ""} {
		suffix := ""
		if order != "" {
			suffix = ", " + order
		}
		docs[0].Documentation = "List the audiences this person can read" + suffix + "."
		r := NewReading("campaigns", docs)
		if len(r) != 2 {
			t.Fatalf("missed %q", order)
		}
		_, body, _ := r.Question()
		for _, mode := range []string{"brief", "detail"} {
			p := r.Resolve([]byte(`{"heading":"topics","explanation":"` + mode + `","grouping":"topic","component":"notes"}`))
			if p == nil {
				t.Fatal("invalid")
			}
			for _, possible := range []string{"newest first", "oldest first"} {
				if strings.Contains(string(body), possible) != (possible == order) || strings.Contains(p.Groups[1].Explanation, possible) != (possible == order) {
					t.Fatalf("stale %q in %s", order, mode)
				}
			}
		}
	}
	docs[0].Documentation = "List the audiences this person can read, include private rows."
	if NewReading("campaigns", docs) != nil {
		t.Fatal("ignored unknown qualifier")
	}
}
