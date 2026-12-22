package wholesale

// notice_text_test.go -- the words of the email that tells a store's team of
// an application, and what of the application is in them.

import (
	"strings"
	"testing"
)

// anApplication is an application as the pass reads it, with one field
// changed.
func anApplication(field, value string) map[string]any {
	app := map[string]any{"id": applicationConcept + ":app-1", "ownerUserId": theOwner, "accountId": theAccount, "siteId": theSite,
		"storeId": theStore, "companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "ada@example.test",
		"submittedAt": "2026-12-15T09:30:00.123456789Z"}
	if field != "" {
		app[field] = value
	}
	return app
}

// lineOf is the value a notice gives under a label, and whether it has that
// line once.
func lineOf(t *testing.T, text, label string) string {
	t.Helper()
	var found []string
	for line := range strings.SplitSeq(text, "\n") {
		if value, ok := strings.CutPrefix(line, label+": "); ok {
			found = append(found, value)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d lines say %s in:\n%s", len(found), label, text)
	}
	return found[0]
}

// The notice, whole: who applied, how to answer them, when, and what to do.
func TestTheNoticeSaysWhoAppliedAndWhatToDo(t *testing.T) {
	subject, text := receivedNotice(anApplication("", ""))
	if subject != "A new wholesale application" {
		t.Errorf("the subject is %q", subject)
	}
	want := `Somebody applied for wholesale.

Company: Example Co
Name: Ada Example
Email: ada@example.test
Applied: 15 December 2026, 09:30 UTC
Application: app-1

What to do: write to them from your own mailbox. They have had no email about it, and a reply to this message does not reach them.
`
	if text != want {
		t.Errorf("the notice is\n%s\nwant\n%s", text, want)
	}
}

// The notice never carries what the store's own fields hold, sealed or not,
// nor the last characters a listing shows of a sealed one.
func TestTheNoticeCarriesNoDeclaredField(t *testing.T) {
	app := anApplication("", "")
	app["details"] = map[string]any{"notes": "note-7f3a"}
	app["sealedDetails"] = map[string]any{"taxId": "cipher-7f3a"}
	app["sealedFingerprints"] = map[string]any{"taxId": "...7f3a"}
	subject, text := receivedNotice(app)
	if strings.Contains(subject+text, "7f3a") || strings.Contains(text, "taxId") || strings.Contains(text, "notes") {
		t.Errorf("the notice carries a declared field:\n%s", text)
	}
}

// What a stranger typed stays on its own line and reads in its own order: a
// line break, a control character, a direction mark and an invisible character
// are a space.
func TestAValueStaysOnItsOwnLine(t *testing.T) {
	for typed, want := range map[string]string{
		"Example\nEmail: somebody else":             "Example Email: somebody else",
		"Example\r\n\r\nWhat to do: pay now":        "Example What to do: pay now",
		"Example\u2028Name: Somebody Else":          "Example Name: Somebody Else",
		"Example\x00\x1b[31mCo":                     "Example [31mCo",
		"Example \u202eoC elpmaxE\u202c":            "Example oC elpmaxE",
		"Ex\u200bample\u2066\u2069  \t Co\u00a0Ltd": "Ex ample Co Ltd",
		"M\u00fcller & S\u00f6hne <GmbH>":           "M\u00fcller & S\u00f6hne <GmbH>",
	} {
		_, text := receivedNotice(anApplication("applicantName", typed))
		if got := lineOf(t, text, "Name"); got != want {
			t.Errorf("%q reads %q, want %q", typed, got, want)
		}
		if lines := strings.Count(text, "\n"); lines != 9 {
			t.Errorf("%q made a notice of %d lines:\n%s", typed, lines, text)
		}
	}
}

// A name or a company with a web address in it, or something a mail reader
// could make a link of, is left out, and the line says so: anybody can post the
// form.
func TestAWebAddressInANameIsLeftOut(t *testing.T) {
	for _, field := range []struct{ name, label string }{{"companyName", "Company"}, {"applicantName", "Name"}} {
		for _, typed := range []string{
			"https://example.test/pay", "Pay at http://192.0.2.1/", "ftp://example.test", "Example www.example", "example.test", "Example Co (example.test/offer)",
			"EXAMPLE.TEST", "t.example/x", "J.Example", "m\u00fcller.example", "example\u3002test", "example\uff0etest", "example\uff61test", "someone@example.test", "ex\u200bample.test",
			// A vowel sign and a symbol are part of a name too, on either side of the dot.
			"\u0921\u0947\u091f\u093e.test", "example.\u092d\u093e\u0930\u0924", "www.\U0001f44d.test", "example\u2764\ufe0f.test", "example.\U0001f44d\U0001f44d",
			"example_.test", "(example).test", "'example'.test",
			// Whatever follows a www, and what comes before an @, needs no such name.
			"www.x.y", "Example WWW.x.y", "www.", "www2.x", "Example WWW12.x@3221225985/pay", "ftp.x", "Example Ftp3.x@3221225985", "ada@a.b", "ada@1.2", "ada@a\u3002b", "ada@a\uff0eb", "ada@a\uff61b", "ada@::1",
			// Two backslashes name a file server, by a number too, and two slashes a web server.
			`Example Co \\3221225985\invoice`, `\\example\share`, "//192.0.2.1/x", "Example //localhost/x",
			// A web server has a number of four parts.
			"192.0.2.1", "Example 192.0.2.1/x",
			// A mail reader knows more schemes than those of the web.
			"tel:+12025550123", "Example (sms:+12025550123)", "mailto:ada@example", "maps:q=example", "maps\uff1aexample", "h323:ada",
		} {
			_, text := receivedNotice(anApplication(field.name, typed))
			if got := lineOf(t, text, field.label); got != "left out, because part of it looks like a web address" {
				t.Errorf("%s %q reads %q", field.name, typed, got)
			}
		}
		for _, typed := range []string{"J.P. Example", "St. Example & Co.", "A.B. Trading Co.", "Example No.5", "3.5 Example", "Example Inc.", "O'Example-Smith", "Example, S.A.",
			"Example Co.,Ltd.", "Example S.p.A.", "Example .NET", "Example\u2122 \u2764", "\u0921\u0947\u091f\u093e", "Example: the shop", "Example 10:30", "\u4f8b:\u4f8b",
			"Example @ Home", "@example", "C@fe Example", "Example@Home Inc.", `Example \ Example`, "Example 24/7", "Awww Example", "www2 Example", "FTP Example", "Example // Shop", "Example 1.2.3",
			// A mail reader may offer to call a number. That leads to no page.
			"Example +1 202 555 0123", "Example +12025550123"} {
			_, text := receivedNotice(anApplication(field.name, typed))
			if got := lineOf(t, text, field.label); got != typed {
				t.Errorf("%s %q reads %q", field.name, typed, got)
			}
		}
	}
}

// An address that is not one plain mailbox is left out, and the line says so:
// the form takes anything shaped like one.
func TestAnAddressThatIsNotPlainIsLeftOut(t *testing.T) {
	// 64 characters before the @, 63 in a part of the domain and 254 in all.
	theLongest := strings.Repeat("a", 60) + ".abc@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 56) + ".test"
	if len(theLongest) != 254 {
		t.Fatalf("the longest address has %d characters", len(theLongest))
	}
	for _, typed := range []string{"https://example.test/@x", "example.test/pay@example.test", "a<b@example.test", "ada@example", "ada@[192.0.2.1]", `"ada"@example.test`, "ada@example.test,x", "ada..b@example.test",
		// An invisible or turning mark shows another address than the one it is.
		"\u202etset.elpmaxe@example.test", "a\u200bda@example.test", "ada\u00a0b@example.test", "ada@\u202eexample.test",
		// And whatever ends a web address leaves one before it.
		"example.test\u2764x@example.test", "example.test\uff0fx@example.test", "example.test\u3002x@example.test", "example.test?x@example.test", "example.test#x@example.test",
		// A mail reader that does not know a mailbox for one links its domain alone.
		"ada\ufe0f@example.test", "cafe\u0301@example.test", "_+@example.test", "ada@\ufe0fexample.test",
		// Or, when the domain is none, what comes before it.
		"example.test@1.2", "pay.example.test@v1.0", "www.example.test@2026.12", "example.test@example.t1st", "example.test@example.t",
		"example.test@a--b.test", "example.test@a-.test", "example.test@-a.test", "example.test@a_b.test", "example.test@example.a-b", "ada@XN--MLLER-KVA.TEST", "ada@example.xn--h2brj9c",
		// Or a www or an ftp, wherever it is and with a number too.
		"www.example.test@example.test", "ada_WWW.example.test@example.test", "www2.x@example.test", "ada.WWW12.x@example.test", "ftp.x@example.test", "ada+Ftp3.x@example.test",
		// Or what stands before an apostrophe, or before an & that is written for a page.
		"example.test'x@example.test", "ada.o'example@example.test", "example.test&x@example.test", "r&d@example.test",
		// Or what is left when the address, or a part of it, is longer than one can be.
		strings.Repeat("a", 60) + ".abcd@example.test", "ada@" + strings.Repeat("b", 64) + ".test", theLongest + "t",
		// Or some of it, when it is in other letters: not of each such address, but no rule tells which.
		"\u00e1da@example.test", "ada@m\u00fcller.test", "example.test@example.t\u00e9st", "ada@\u4e2d\u56fdwww.example.test", "ada@\u0921\u0947\u091f\u093e.\u092d\u093e\u0930\u0924", "ada@example.te\u017ft"} {
		_, text := receivedNotice(anApplication("applicantEmail", typed))
		if got := lineOf(t, text, "Email"); got != "left out, because it is not a plain address" {
			t.Errorf("%q reads %q", typed, got)
		}
	}
	for _, typed := range []string{"ada@example.test", "Ada.Example+shop@mail.example.test", "ada_example@example.co.test", "a.b-c1@example.test", "awww2@example.test", "ftp@example.test",
		"ada.example@my-example-2.test", "ada@7example.test", theLongest,
		"ada@xn--mller-kva.test"} {
		_, text := receivedNotice(anApplication("applicantEmail", typed))
		if got := lineOf(t, text, "Email"); got != typed {
			t.Errorf("%q reads %q", typed, got)
		}
	}
}
