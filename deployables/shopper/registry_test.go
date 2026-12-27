package shopper

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func validForm() Form {
	return Form{
		App: "reviews", Name: "review", Construct: "submitReview",
		Fields:        []Field{{Name: "body", Required: true, MaxLength: 4000}},
		RedirectOK:    "/reviews/thanks",
		RedirectError: "/reviews/error",
	}
}

func validRead() Read {
	return Read{App: "reviews", Name: "published", Construct: "reviewsPublished",
		Kind: KindBuiltin, Fields: []Field{{Name: "productHandle", Required: true}}}
}

func expectPanic(t *testing.T, containing string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected a panic containing %q, got none", containing)
		}
		if msg, ok := r.(string); ok && !strings.Contains(msg, containing) {
			t.Fatalf("panic = %q, want it to contain %q", msg, containing)
		}
	}()
	fn()
}

// A form that could declare storeId could aim a row at a store the visitor is
// not on, which is the preview and live confusion storeId exists to prevent.
func TestAFormMayNotDeclareAServerStampedField(t *testing.T) {
	for _, name := range []string{"storeId", "siteId", "ownerUserId", "createdBy", "id", "actor"} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.Fields = []Field{{Name: name}}
			expectPanic(t, "stamped server-side", func() { RegisterForm(f) })
		})
	}
}

func TestRegisterFormRefusesAReservedFieldName(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = []Field{{Name: "storeId"}}
	expectPanic(t, "storeId", func() { RegisterForm(f) })
	if !IsReserved("storeId") || IsReserved("body") {
		t.Fatal("IsReserved must name the stamped fields and only them")
	}
}

func TestADuplicateRouteIsRefusedRatherThanLastWins(t *testing.T) {
	t.Cleanup(ResetForTest)
	RegisterForm(validForm())
	expectPanic(t, "already declared", func() { RegisterForm(validForm()) })
	RegisterRead(validRead())
	expectPanic(t, "already declared", func() { RegisterRead(validRead()) })
}

func TestAFormAndAReadMayNotShareARouteName(t *testing.T) {
	t.Cleanup(ResetForTest)
	RegisterForm(validForm())
	expectPanic(t, "already declared as a FORM", func() {
		RegisterRead(Read{App: "reviews", Name: "review", Construct: "x",
			Kind: KindBuiltin, Fields: []Field{{Name: "q"}}})
	})
}

func TestFormsAndReadsNeverShareARoute(t *testing.T) {
	t.Run("a read where a form is", func(t *testing.T) {
		t.Cleanup(ResetForTest)
		RegisterForm(validForm())
		r := validRead()
		r.Name = "review"
		expectPanic(t, "already declared as a FORM", func() { RegisterRead(r) })
	})
	t.Run("a form where a read is", func(t *testing.T) {
		t.Cleanup(ResetForTest)
		RegisterRead(validRead())
		f := validForm()
		f.Name = "published"
		expectPanic(t, "already declared as a READ", func() { RegisterForm(f) })
	})
}

// The 303 is on the request's critical path, so a target that is not
// site-relative is an open redirect on a site's own origin. A browser reads a
// backslash as a slash and drops a tab, so `/\host` and `/<tab>/host` reach
// another host; a fragment would carry the reason where the page's query
// never sees it. The target is judged exactly as written, which is what the
// handler writes into Location: a control byte a trim would have hidden is
// refused too.
func TestARedirectMustBeSiteRelative(t *testing.T) {
	for _, bad := range []string{
		"https://elsewhere.example/thanks",
		"//elsewhere.example/thanks",
		"/reviews/../../admin",
		"reviews/thanks",
		"",
		"/thanks\r\nSet-Cookie: x=1",
		`/\evil.example/x`,
		"/\t/evil.example/x",
		"/thanks#done",
		"/thanks\x00",
		"/thanks\x7f",
		"/thanks\n",
		" /thanks",
	} {
		t.Run(bad, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.RedirectOK = bad
			expectPanic(t, "RedirectOK", func() { RegisterForm(f) })
		})
	}
}

func TestARouteNameMustBeASinglePathSegment(t *testing.T) {
	for _, bad := range []string{"has/slash", "Has-Hyphen", "has.dot", "", "9leading", strings.Repeat("a", 41)} {
		t.Run("name="+bad, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.Name = bad
			expectPanic(t, "path segment", func() { RegisterForm(f) })
		})
		t.Run("app="+bad, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.App = bad
			expectPanic(t, "path segment", func() { RegisterForm(f) })
		})
	}
}

// A field's name is written into the construct's call as an argument name,
// verbatim, and the reserved-name check must see the name that is written: it
// is a plain identifier exactly as declared, with nothing trimmed. A word the
// Engine's lexer reads as a keyword is no identifier, and no call names an
// argument with one.
func TestAFieldNameIsAnIdentifierExactlyAsWritten(t *testing.T) {
	for _, bad := range []string{" email", "email ", "e mail", "e.mail", "e-mail", "1email", "", "in", "where", "nil"} {
		t.Run(bad, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.Fields = []Field{{Name: bad}}
			expectPanic(t, "not an identifier", func() { RegisterForm(f) })
			r := validRead()
			r.Fields = []Field{{Name: bad}}
			expectPanic(t, "not an identifier", func() { RegisterRead(r) })
		})
	}
	t.Cleanup(ResetForTest)
	ResetForTest()
	f := validForm()
	f.Fields = []Field{{Name: "email"}, {Name: "e_mail"}, {Name: "_draft"}, {Name: "termsSha256"}}
	if msg := registerPanics(func() { RegisterForm(f) }); msg != "" {
		t.Fatalf("plain identifiers were refused: %s", msg)
	}
}

// A registration keeps its own copy of what it validated: changing the
// caller's slices afterwards cannot put a stamped name, an unchecked member or
// a surface code into the registry.
func TestEditingADeclarationAfterRegisteringChangesNothing(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	f := validForm()
	f.Fields = []Field{{Name: "body", Enum: []string{"short", "long"}}}
	f.Refusals = []string{"link_used"}
	RegisterForm(f)
	f.Fields[0].Name, f.Fields[0].Enum[0], f.Refusals[0] = "storeId", "anything", "invalid"
	form, _ := FormFor("reviews", "review")
	if form.Fields[0].Name != "body" || form.Fields[0].Enum[0] != "short" || form.Refusals[0] != "link_used" {
		t.Fatalf("the registered form changed with the caller's slices: %+v", form)
	}

	r := validRead()
	r.Fields = []Field{{Name: "productHandle", Enum: []string{"boot"}}}
	r.Refusals = []string{"link_used"}
	RegisterRead(r)
	r.Fields[0].Name, r.Fields[0].Enum[0], r.Refusals[0] = "storeId", "anything", "invalid"
	read, _ := ReadFor("reviews", "published")
	if read.Fields[0].Name != "productHandle" || read.Fields[0].Enum[0] != "boot" || read.Refusals[0] != "link_used" {
		t.Fatalf("the registered read changed with the caller's slices: %+v", read)
	}
}

// A route with no fields accepts nothing, so it is unusable rather than open,
// but it is still a declaration nobody meant to make.
func TestARouteWithNoFieldsIsRefused(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = nil
	expectPanic(t, "declares no fields", func() { RegisterForm(f) })
}

func TestARouteWithNoConstructIsRefused(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Construct = ""
	expectPanic(t, "declares no Construct", func() { RegisterForm(f) })
}

func TestAFieldMayNotBeBothNumericAndEnum(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = []Field{{Name: "rating", Numeric: true, Enum: []string{"1", "2"}}}
	expectPanic(t, "Numeric and an Enum", func() { RegisterForm(f) })
}

func TestADuplicateFieldNameIsRefused(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = []Field{{Name: "body"}, {Name: "body"}}
	expectPanic(t, "twice", func() { RegisterForm(f) })
}

func TestAReadMustNameAKnownKind(t *testing.T) {
	t.Cleanup(ResetForTest)
	expectPanic(t, "is neither", func() {
		RegisterRead(Read{App: "reviews", Name: "published", Construct: "x",
			Kind: "automation", Fields: []Field{{Name: "q"}}})
	})
}

// A visitor is nobody, whom the Engine refuses every mutation. So a form names a
// builtin, and one that names a mutation is refused when it is declared, not
// when the first visitor posts it.
func TestAFormNamesABuiltin(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	for _, kind := range []string{KindQuery, "mutation"} {
		f.Kind = kind
		expectPanic(t, "is not \"builtin\"", func() { RegisterForm(f) })
	}
	f.Kind = ""
	RegisterForm(f)
	got, _ := FormFor("reviews", "review")
	if got.Kind != KindBuiltin {
		t.Fatalf("a form with no Kind is a %q, want %q", got.Kind, KindBuiltin)
	}
}

func TestLookupIsByAppAndName(t *testing.T) {
	t.Cleanup(ResetForTest)
	RegisterForm(validForm())
	if _, ok := FormFor("reviews", "review"); !ok {
		t.Fatal("the registered form must resolve")
	}
	if _, ok := FormFor("reviews", "nope"); ok {
		t.Fatal("an unregistered name must not resolve")
	}
	if _, ok := FormFor("wholesale", "review"); ok {
		t.Fatal("a name registered under another app must not resolve")
	}
	if _, ok := ReadFor("reviews", "review"); ok {
		t.Fatal("a form must not resolve as a read")
	}
}

// An undeclared app reaches nothing. This is the property the package exists
// for, and it is asserted rather than assumed.
func TestAnEmptyRegistryReachesNothing(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	if _, ok := FormFor("anything", "atall"); ok {
		t.Fatal("nothing resolves against an empty registry")
	}
	if _, ok := ReadFor("anything", "atall"); ok {
		t.Fatal("nothing resolves against an empty registry")
	}
}

func TestAFieldWithNoBoundStillHasOne(t *testing.T) {
	f := Field{Name: "body"}
	if f.EffectiveMaxLength() != DefaultMaxLength || DefaultMaxLength != 4096 {
		t.Fatalf("an unbounded field must fall back to the default, got %d", f.EffectiveMaxLength())
	}
	if (Field{Name: "body", MaxLength: 10}).EffectiveMaxLength() != 10 {
		t.Fatal("a declared bound must be honoured")
	}
}

// accountId is stamped from the site's account, never posted. A form that
// could declare it could tie a row to an account the site is not in.
func TestAccountIdIsAReservedName(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = []Field{{Name: "accountId"}}
	expectPanic(t, "stamped server-side", func() { RegisterForm(f) })
	if !IsReserved("accountId") {
		t.Fatal("accountId is not among the reserved names")
	}
}

// sandbox is stamped from the host the request arrived on, never posted. A
// form that could declare it could let a visitor on the live host say they
// were testing, or a test pass for a visitor.
func TestSandboxIsAReservedName(t *testing.T) {
	t.Cleanup(ResetForTest)
	f := validForm()
	f.Fields = []Field{{Name: "sandbox"}}
	expectPanic(t, "stamped server-side: stamped from the host the request arrived on", func() { RegisterForm(f) })
	r := validRead()
	r.Fields = []Field{{Name: "sandbox"}}
	expectPanic(t, "stamped server-side", func() { RegisterRead(r) })
	if !IsReserved("sandbox") {
		t.Fatal("sandbox is not among the reserved names")
	}
}

// The evidence a form records is stamped, never posted: a form that could
// declare clientAddress or userAgent would let a visitor write their own.
func TestClientAddressAndUserAgentAreReservedNames(t *testing.T) {
	for _, name := range []string{"clientAddress", "userAgent"} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.Fields = []Field{{Name: name}}
			expectPanic(t, "stamped server-side", func() { RegisterForm(f) })
			r := Read{App: "reviews", Name: "draft", Construct: "x", Kind: KindBuiltin,
				Fields: []Field{{Name: name}}}
			expectPanic(t, "stamped server-side", func() { RegisterRead(r) })
			if !IsReserved(name) {
				t.Fatalf("%s is not among the reserved names", name)
			}
		})
	}
}

func TestCallPrefixWritesEveryCallWithItsKeyword(t *testing.T) {
	for kind, want := range map[string]string{
		KindBuiltin: "builtin ", KindQuery: "query ",
	} {
		if got := CallPrefix(kind); got != want {
			t.Errorf("CallPrefix(%q) = %q, want %q", kind, got, want)
		}
	}
}

// The email format accepts one address: after trimming, exactly one @ with
// something on each side, no whitespace, at most 320 bytes, and nothing more.
func TestTheEmailFormatAcceptsOneAddress(t *testing.T) {
	f := Field{Name: "applicantEmail", Format: FormatEmail}
	for value, want := range map[string]bool{
		"a@b.co":                     true,
		"first.last+tag@example.com": true,
		"  a@b.co ":                  true,
		strings.Repeat("a", 308) + "@example.com": true,
		strings.Repeat("a", 309) + "@example.com": false,
		"":                false,
		"not an address":  false,
		"example.com":     false,
		"a@b@example.com": false,
		"a b@example.com": false,
		"a@exam\tple.com": false,
		"a@exam\nple.com": false,
		"@example.com":    false,
		"a@":              false,
		"@":               false,
	} {
		if got := f.MatchesFormat(value); got != want {
			t.Errorf("MatchesFormat(%q) = %v, want %v", value, got, want)
		}
		if got := IsEmailAddress(value); got != want {
			t.Errorf("IsEmailAddress(%q) = %v, want %v", value, got, want)
		}
	}
	t.Cleanup(ResetForTest)
	form := validForm()
	form.Fields = []Field{{Name: "email", Required: true, MaxLength: 320, Format: FormatEmail}}
	RegisterForm(form)
}

// A field's format is a named rule: sha256 accepts exactly 64 hexadecimal
// characters of either case, an unknown format is refused at registration, and
// a format does not combine with Numeric or Enum.
func TestAFieldFormatIsANamedRule(t *testing.T) {
	f := Field{Name: "termsSha256", Format: FormatSHA256}
	for value, want := range map[string]bool{
		strings.Repeat("a", 64): true, strings.Repeat("A", 64): true, strings.Repeat("0", 64): true,
		strings.Repeat("a", 63): false, strings.Repeat("a", 65): false, strings.Repeat("g", 64): false, "": false,
	} {
		if got := f.MatchesFormat(value); got != want {
			t.Errorf("MatchesFormat(%q) = %v, want %v", value, got, want)
		}
	}
	if !(Field{Name: "free"}).MatchesFormat("anything") {
		t.Error("a field with no format refuses a value")
	}
	for name, field := range map[string]Field{
		"unknown": {Name: "x", Format: "uuid"},
		"numeric": {Name: "x", Format: FormatSHA256, Numeric: true},
		"enum":    {Name: "x", Format: FormatSHA256, Enum: []string{"a"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			form := validForm()
			form.Fields = []Field{field}
			expectPanic(t, "format", func() { RegisterForm(form) })
		})
	}
}

// A form or read may name its own refusals, and only those.

func TestARefusalSurvivesWrapping(t *testing.T) {
	err := fmt.Errorf("reviews: submit: %w", NewRefusal("link_expired", "the link expired on 2026-11-01"))
	code, ok := RefusalCode(err, []string{"link_expired", "link_used"})
	if !ok || code != "link_expired" {
		t.Fatalf("RefusalCode = %q, %v; want link_expired through a %%w wrap", code, ok)
	}
	if !strings.Contains(err.Error(), "the link expired") {
		t.Fatalf("Error() = %q, want the message kept for the log", err.Error())
	}
}

func TestAnUndeclaredRefusalIsNotForwarded(t *testing.T) {
	if code, ok := RefusalCode(NewRefusal("link_bogus", "x"), []string{"link_expired"}); ok {
		t.Fatalf("an undeclared code %q was forwarded; only a declared code reaches a visitor", code)
	}
	if _, ok := RefusalCode(errors.New("plain"), []string{"link_expired"}); ok {
		t.Fatal("a plain error was read as a refusal")
	}
}

func registerPanics(register func()) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	register()
	return ""
}

func TestADeclaredRefusalMustBeACodeOfItsOwn(t *testing.T) {
	t.Cleanup(ResetForTest)
	for _, bad := range []string{"failed", "invalid", "too_large", "unavailable", "Link-Expired", "", "link expired"} {
		ResetForTest()
		f := validForm()
		f.Refusals = []string{bad}
		if registerPanics(func() { RegisterForm(f) }) == "" {
			t.Errorf("refusal %q was accepted; a declared code must be a lower_snake code the surface does not already answer", bad)
		}
	}
	ResetForTest()
	r := Read{App: "reviews", Name: "draft", Construct: "reviewsDraftForLink", Kind: KindBuiltin,
		Fields:   []Field{{Name: "requestToken", Required: true}},
		Refusals: []string{"link_expired", "link_used", "link_invalid"}}
	if msg := registerPanics(func() { RegisterRead(r) }); msg != "" {
		t.Fatalf("a read declaring three refusals was refused: %s", msg)
	}
	got, _ := ReadFor("reviews", "draft")
	if len(got.Refusals) != 3 {
		t.Fatalf("Refusals = %v, want the three declared", got.Refusals)
	}
	ResetForTest()
	f := validForm()
	f.Refusals = []string{"link_used", "link_used"}
	if registerPanics(func() { RegisterForm(f) }) == "" {
		t.Error("a refusal declared twice was accepted")
	}
}
