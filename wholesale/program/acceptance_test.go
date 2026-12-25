package program

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// anApplication is an application that waits for its terms, and the rows its
// program is read from, by stream.
func anApplication(t *testing.T) (Scope, map[string][]map[string]any, func() Review) {
	t.Helper()
	scope := Scope{Account: "v1:accounts:account:self", Site: "shop", Store: "store", Owner: "v1:identity:user:merchant"}
	rows := map[string][]map[string]any{}
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, step := range [][3]string{{"publishTerms", "1", "terms"}, {"publishMapPolicy", "1", "map"}, {"requireTerms", "", ""}} {
		v, err := Read(scope, "", "", "", func(s string) ([]map[string]any, error) { return rows[s], nil })
		if err != nil {
			t.Fatal(err)
		}
		row, err := v.Append(step[0], step[1], step[2], "", "v1:identity:user:merchant", at)
		if err != nil {
			t.Fatal(err)
		}
		keep(rows, row)
	}
	return scope, rows, func() Review {
		t.Helper()
		v, err := Read(scope, "app", "Submitted", "app-1", func(s string) ([]map[string]any, error) { return rows[s], nil })
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// keep adds an entry to its stream as a read answers it, the newest first.
func keep(rows map[string][]map[string]any, row map[string]any) {
	row["id"] = Concept + ":" + row["eventId"].(string)
	stream := row["streamId"].(string)
	rows[stream] = append([]map[string]any{row}, rows[stream]...)
}

func anAssent() Assent {
	return Assent{SignedName: "Ada Example", Statement: "I accept both.", LinkIssued: "2026-12-23T12:00:00.123456789Z", Address: "192.0.2.1", Agent: "Browser"}
}

// The applicant's own acceptance ends the wait for the documents it was given
// for, and for no later version of them.
func TestAnAcceptanceStandsForTheDocumentsItWasGivenFor(t *testing.T) {
	_, rows, read := anApplication(t)
	at := time.Date(2026, 12, 24, 9, 0, 0, 987654321, time.UTC)
	row, err := read().Accept(anAssent(), at)
	if err != nil || !read().Waiting() {
		t.Fatalf("before it is kept: %v", err)
	}
	// The database keeps a time to the microsecond, in a zone of its own.
	row["linkIssuedAt"], row["recordedAt"] = "2026-12-23T05:00:00.123456-07:00", "2026-12-24T02:00:00.987654-07:00"
	keep(rows, row)
	v := read()
	if v.Waiting() || !v.Checked() || v.Check.Action != "acceptTerms" || v.Check.By != Applicant || v.Check.SignedName != "Ada Example" ||
		v.Check.TermsHash != Digest("terms") || v.Check.MapHash != Digest("map") {
		t.Fatalf("the acceptance reads %+v", v.Check)
	}
	if _, err := v.Accept(anAssent(), at); err == nil {
		t.Fatal("accepted twice")
	}
	// A store that asks for a signed copy is not satisfied by a click.
	signed := v
	signed.Rule.Action = "requireSignedTerms"
	if !signed.Waiting() || !signed.Allows("recordSignedTerms") {
		t.Fatal("an online acceptance stood for a signed copy")
	}

	newer, err := func() (map[string]any, error) {
		m, err := Read(v.Scope, "", "", "", func(s string) ([]map[string]any, error) { return rows[s], nil })
		if err != nil {
			return nil, err
		}
		return m.Append("publishTerms", "2", "newer terms", "", "v1:identity:user:merchant", at)
	}()
	if err != nil {
		t.Fatal(err)
	}
	keep(rows, newer)
	if v := read(); !v.Waiting() || v.Checked() {
		t.Fatal("an acceptance of the earlier terms stood for the newer ones")
	} else if _, err := v.Accept(anAssent(), at); err != nil {
		t.Fatalf("the newer terms could not be accepted: %v", err)
	}
}

// Whatever an acceptance says is under its digest, and nothing but an
// acceptance is an applicant's.
func TestAnAlteredAcceptanceIsNotRead(t *testing.T) {
	scope, rows, read := anApplication(t)
	row, err := read().Accept(anAssent(), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	keep(rows, row)
	for field, value := range map[string]any{"signedName": "Somebody Else", "statement": "I accept nothing.", "linkIssuedAt": "2026-12-01T00:00:00Z",
		"clientAddress": "192.0.2.9", "userAgent": "", "recordedBy": "v1:identity:user:merchant", "operation": "recordTerms", "evidenceKey": "REF-1"} {
		held := row[field]
		row[field] = value
		if _, err := Read(scope, "app", "Submitted", "app-1", func(s string) ([]map[string]any, error) { return rows[s], nil }); err == nil {
			t.Errorf("an acceptance with another %s was read", field)
		}
		if row[field] = held; held == nil {
			delete(row, field)
		}
	}
	read()
}

func TestWhatCannotBeAccepted(t *testing.T) {
	_, _, read := anApplication(t)
	at := time.Now()
	for name, change := range map[string]func(*Review, *Assent){
		"no name":            func(_ *Review, a *Assent) { a.SignedName = " " },
		"a long name":        func(_ *Review, a *Assent) { a.SignedName = strings.Repeat("a", 121) },
		"a name on two rows": func(_ *Review, a *Assent) { a.SignedName = "Ada\nExample" },
		"a hidden mark":      func(_ *Review, a *Assent) { a.SignedName = "Ada\u202eExample" },
		"no statement":       func(_ *Review, a *Assent) { a.Statement = "" },
		"no link":            func(_ *Review, a *Assent) { a.LinkIssued = "" },
		"a decided one":      func(v *Review, _ *Assent) { v.Decision = "Rejected" },
		"no MAP policy":      func(v *Review, _ *Assent) { v.Map = Event{} },
		"no application":     func(v *Review, _ *Assent) { v.Application = "" },
	} {
		v, a := read(), anAssent()
		change(&v, &a)
		if _, err := v.Accept(a, at); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// It is no action of the merchant's.
	if _, err := read().Append("acceptTerms", "", "", "", "v1:identity:user:merchant", at); err == nil || ValidInput("acceptTerms", "", "", "") {
		t.Error("a merchant accepted for the applicant")
	}
}

// Only the latest four of a stream are read. A record that holds more says so.
func TestARecordThatIsCutSaysSo(t *testing.T) {
	scope, rows, _ := anApplication(t)
	read := func(app string) Review {
		decision, position := "", ""
		if app != "" {
			decision, position = "Submitted", "app-1"
		}
		v, err := Read(scope, app, decision, position, func(s string) ([]map[string]any, error) { return rows[s][:min(4, len(rows[s]))], nil })
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for i := range 6 {
		at = at.Add(time.Hour)
		row, err := read("app").Accept(anAssent(), at)
		if err != nil {
			t.Fatal(err)
		}
		keep(rows, row)
		if cut := read("app").Cut; cut != (i >= 4) {
			t.Errorf("after %d acceptances Cut is %v", i+1, cut)
		}
		// The store saves new terms, so the applicant is asked again.
		row, err = read("").Append("publishTerms", fmt.Sprintf("v%d", i+2), fmt.Sprintf("terms %d", i+2), "", "v1:identity:user:merchant", at)
		if err != nil {
			t.Fatal(err)
		}
		keep(rows, row)
	}
}
