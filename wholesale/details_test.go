package wholesale

// details_test.go -- the fields a store declares beyond the application's
// own: the form's resolver, the builtin's check of the details a post
// carries, and the sealing of the fields the store seals.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/fields"
)

// The sealed value the tests post, and the part of it a leak would show.
const (
	sealedValue = "12-3456789"
	sealedTail  = "3456789"
)

// withMasterKey gives the test an instance master key.
func withMasterKey(t *testing.T) {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ab", 32))
}

// asStored is a declaration as a settings row read back holds it: decoded
// JSON, numbers as float64.
func asStored(t *testing.T, decl ...map[string]any) []any {
	t.Helper()
	data, err := json.Marshal(decl)
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// declared is a store's declaration of four fields: an enum, a number from 1
// to 9999, text of at most 10 bytes and a sealed field.
func declared(t *testing.T) []any {
	return asStored(t,
		map[string]any{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		map[string]any{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
		map[string]any{"name": "notes", "maxLength": 10},
		map[string]any{"name": "taxId", "maxLength": 20, "sealed": true},
	)
}

// declaring is an engine on which the store takes applications through its
// site, and its settings row declares decl.
func declaring(t *testing.T, decl []any) *fakeEngine {
	t.Helper()
	f := newEngine()
	settings := openSettings()
	settings["applicationFields"] = decl
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), settings)
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	return f
}

// withDetails is a post carrying details, as the surface hands them on.
func withDetails(submission string, details map[string]any) map[string]any {
	args := posted(submission)
	args["details"] = details
	return args
}

// failingReads is an engine whose every read fails.
type failingReads struct{ err error }

func (f failingReads) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, f.err
}

// aVisitor is the context the form's resolver is called with: nobody's.
func aVisitor() context.Context { return auth.ContextWithAnonymousActor(context.Background()) }

// TestTheResolverAnswersTheStoresDeclaration: the form's resolver reads the
// settings row of the store the post arrived for, at its bare id, fresh, as the
// app itself, since a visitor is nobody, and answers its fields in order, a
// number bounded by its two bounds.
func TestTheResolverAnswersTheStoresDeclaration(t *testing.T) {
	site := shopper.Site{ID: theSite, OwnerUserID: theOwner, AccountID: theAccount, StoreID: "v1:deployables:store:" + theStore, Enabled: true}
	f := declaring(t, declared(t))
	got, err := extraFields(aVisitor(), f, site)
	if err != nil {
		t.Fatal(err)
	}
	want := []shopper.Field{
		{Name: "segment", Required: true, Enum: []string{"A", "B"}},
		{Name: "branches", Numeric: true, Bounded: true, Minimum: 1, Maximum: 9999},
		{Name: "notes", MaxLength: 10},
		{Name: "taxId", MaxLength: 20},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the resolver answered\n%+v\nwant\n%+v", got, want)
	}
	reads := f.reads("wholesaleSettingsById")
	if len(reads) != 1 || reads[0].stmt != rendered(t, "query wholesaleSettingsById", settingsOf(theStore)) ||
		actorOf(reads[0].ctx) != "system:wholesale:checks" || !memql.FreshReadFromContext(reads[0].ctx) {
		t.Fatalf("the resolver read %+v, want one fresh read of %s's settings as the app itself", reads, theStore)
	}
	if len(f.calls) != 1 {
		t.Fatalf("the resolver ran %d statements, want the one read", len(f.calls))
	}

	settled := func(change func(settings map[string]any)) *fakeEngine {
		f, settings := newEngine(), openSettings()
		change(settings)
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), settings)
		return f
	}
	for name, f := range map[string]*fakeEngine{
		"no settings row":             newEngine(),
		"a row that declares nothing": settled(func(map[string]any) {}),
		"a row of another organization than the site's": settled(func(settings map[string]any) {
			settings["accountId"], settings["applicationFields"] = "v1:accounts:account:client-b", declared(t)
		}),
		"a row of no organization": settled(func(settings map[string]any) {
			settings["accountId"], settings["applicationFields"] = "", declared(t)
		}),
	} {
		if got, err := extraFields(aVisitor(), f, site); got != nil || err != nil {
			t.Errorf("%s: answered %v, %v, want no field", name, got, err)
		}
	}

	broken := declaring(t, asStored(t, map[string]any{"name": "storeId"}))
	if got, err := extraFields(aVisitor(), broken, site); err == nil || !strings.Contains(err.Error(), `"storeId"`) {
		t.Fatalf("a declaration that breaks a rule: answered %v, %v, want an error naming the field", got, err)
	}

	lost := errors.New("the connection was reset")
	if got, err := extraFields(aVisitor(), failingReads{lost}, site); !errors.Is(err, lost) {
		t.Fatalf("an engine error: answered %v, %v, want that error", got, err)
	}
}

// TestSealingKeepsOnlyCiphertextAndAFingerprint: a sealed field's value is
// kept as ciphertext that opens to it and does not hold it, listed by its
// last four characters, and is in no other map; a short one lists as "...".
func TestSealingKeepsOnlyCiphertextAndAFingerprint(t *testing.T) {
	withMasterKey(t)
	decl, err := fields.Parse(declared(t))
	if err != nil {
		t.Fatal(err)
	}
	plain, sealed, fingerprints, err := sealDetails(decl, map[string]any{"segment": "A", "branches": int64(12), "taxId": sealedValue})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain, map[string]any{"segment": "A", "branches": int64(12)}) {
		t.Fatalf("the plain details are %v", plain)
	}
	cipher, _ := sealed["taxId"].(string)
	if len(sealed) != 1 || cipher == "" || strings.Contains(cipher, sealedTail) {
		t.Fatalf("taxId is sealed as %d values, want one ciphertext that does not hold the value", len(sealed))
	}
	if opened, err := secret.Decrypt(cipher); err != nil || opened != sealedValue {
		t.Fatalf("the ciphertext does not open to the posted value: %v", err)
	}
	if !reflect.DeepEqual(fingerprints, map[string]any{"taxId": "...6789"}) {
		t.Fatalf("the fingerprints are %v, want taxId ...6789", fingerprints)
	}

	_, _, short, err := sealDetails(decl, map[string]any{"taxId": "123456"})
	if err != nil || !reflect.DeepEqual(short, map[string]any{"taxId": "..."}) {
		t.Fatalf("a sealed value of 6 characters lists as %v (%v), want ...", short, err)
	}
	for value, want := range map[string]string{"1234567": "...", "12345678": "...5678", "ab-cdéfgh": "...éfgh", "": "..."} {
		if got := listedFingerprint(value); got != want {
			t.Errorf("listedFingerprint(%q) = %q, want %q", value, got, want)
		}
	}
}

// TestAnUndeclaredDetailIsRefusedAndNothingIsWritten: the builtin holds the
// details a post carries to the store's declaration again. A key the store
// does not declare, a number out of its bounds and text that is not text are
// refused as failed, not by a code the form declares, and nothing is written.
func TestAnUndeclaredDetailIsRefusedAndNothingIsWritten(t *testing.T) {
	withMasterKey(t)
	for _, c := range []struct {
		name    string
		details map[string]any
		says    string
	}{
		{"an undeclared key", map[string]any{"segment": "A", "rogue": "x"}, `declares no field "rogue"`},
		{"a number out of its bounds", map[string]any{"segment": "A", "branches": int64(10000)}, "branches is a whole number from 1 to 9999"},
		{"a number below its bounds", map[string]any{"segment": "A", "branches": int64(0)}, "branches is a whole number from 1 to 9999"},
		{"a number that is not whole", map[string]any{"segment": "A", "branches": 1.5}, "branches is a whole number from 1 to 9999"},
		{"a number given as text", map[string]any{"segment": "A", "branches": "12"}, "branches is a whole number from 1 to 9999"},
		{"text given as a number", map[string]any{"segment": int64(7)}, "segment is text"},
	} {
		f := declaring(t, declared(t))
		_, err := providerOn(f).submitApplication(asTheOwner(), withDetails("sub-1", c.details), 0)
		failed(t, c.name, err, c.says)
		f.noWrite(t, c.name)
	}

	f := declaring(t, declared(t))
	args := posted("sub-1")
	args["details"] = "segment=A"
	_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
	failed(t, "details that are not an object", err, "details is an object")
	f.noWrite(t, "details that are not an object")

	undeclared := open(t)
	_, err = providerOn(undeclared).submitApplication(asTheOwner(), withDetails("sub-1", map[string]any{"segment": "A"}), 0)
	failed(t, "details for a store that declares nothing", err, `declares no field "segment"`)
	undeclared.noWrite(t, "details for a store that declares nothing")
}

// TestDetailsAreWrittenOnTheApplicationRow: the one write holds the plain
// details, the sealed ones and their fingerprints beside the pack's fields;
// a post with no details writes none of the three.
func TestDetailsAreWrittenOnTheApplicationRow(t *testing.T) {
	withMasterKey(t)
	f := declaring(t, declared(t))
	details := map[string]any{"segment": "A", "branches": int64(12), "notes": "by post", "taxId": sealedValue}
	if _, err := providerOn(f).submitApplication(asTheOwner(), withDetails("sub-1", details), 0); err != nil {
		t.Fatal(err)
	}
	w := f.only(t, "createApplicationRow").args
	for k, v := range map[string]any{"applicationId": "sub-1", "companyName": "Example Co", "applicantName": "Ada Example",
		"applicantEmail": "ada@example.test", "storeId": theStore, "source": SourceStorefront} {
		if w[k] != v {
			t.Errorf("wrote %s = %v, want %v", k, w[k], v)
		}
	}
	if !reflect.DeepEqual(w["details"], map[string]any{"segment": "A", "branches": int64(12), "notes": "by post"}) {
		t.Errorf("wrote details %v", w["details"])
	}
	if !reflect.DeepEqual(w["sealedFingerprints"], map[string]any{"taxId": "...6789"}) {
		t.Errorf("wrote sealedFingerprints %v", w["sealedFingerprints"])
	}
	sealed, _ := w["sealedDetails"].(map[string]any)
	cipher, _ := sealed["taxId"].(string)
	if opened, err := secret.Decrypt(cipher); len(sealed) != 1 || err != nil || opened != sealedValue {
		t.Errorf("wrote %d sealed values; taxId opens: %v", len(sealed), err)
	}

	none := declaring(t, declared(t))
	if _, err := providerOn(none).submitApplication(asTheOwner(), posted("sub-2"), 0); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"details", "sealedDetails", "sealedFingerprints"} {
		if v, ok := none.only(t, "createApplicationRow").args[k]; ok {
			t.Errorf("a post with no details wrote %s = %v", k, v)
		}
	}
}

// TestASealedValueIsInNoListingLogOrError: a value the store seals reaches
// the row as ciphertext alone. It is in no log line, no receipt, no argument
// of the write but sealedDetails, and no error, whether the master key is
// missing, a key is undeclared or a number is out of its bounds.
func TestASealedValueIsInNoListingLogOrError(t *testing.T) {
	withMasterKey(t)
	leaks := func(text string) bool {
		return strings.Contains(text, sealedValue) || strings.Contains(text, sealedTail)
	}
	details := func(extra map[string]any) map[string]any {
		d := map[string]any{"segment": "A", "taxId": sealedValue}
		for k, v := range extra {
			d[k] = v
		}
		return d
	}

	var log bytes.Buffer
	f := declaring(t, declared(t))
	p := providerOn(f)
	p.logger = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: withoutTime}))
	// testNow's nanoseconds end in the sealed value's tail; a clock on the
	// second keeps submittedAt from reading as a leak.
	p.now = func() time.Time { return testNow.Truncate(time.Second) }
	nodes, err := p.submitApplication(asTheOwner(), withDetails("sub-1", details(nil)), 0)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, _ := json.Marshal(nodes); leaks(string(receipt)) {
		t.Error("the receipt carries the sealed value")
	}
	w := f.only(t, "createApplicationRow")
	for k, v := range w.args {
		if text, _ := json.Marshal(v); k != "sealedDetails" && leaks(string(text)) {
			t.Errorf("the write's %s carries the sealed value", k)
		}
	}

	// A second post from the same address is not written, and leaves its
	// line for the store's people.
	f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"),
		map[string]any{"id": "v1:wholesale:application:sub-1", "storeId": theStore, "applicantEmail": "ada@example.test"})
	if _, err := p.submitApplication(asTheOwner(), withDetails("sub-2", details(nil)), 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), OpenApplicationNotWrittenLine) {
		t.Fatalf("the post that was not written left no line")
	}
	if leaks(log.String()) {
		t.Error("the log carries the sealed value")
	}

	refusals := map[string]error{}
	for name, extra := range map[string]map[string]any{"an undeclared key": {"rogue": "x"}, "a number out of its bounds": {"branches": int64(10000)}} {
		_, refusals[name] = providerOn(declaring(t, declared(t))).submitApplication(asTheOwner(), withDetails("sub-3", details(extra)), 0)
	}
	t.Setenv(secret.EnvMasterKey, "")
	unkeyed := declaring(t, declared(t))
	_, refusals["no master key"] = providerOn(unkeyed).submitApplication(asTheOwner(), withDetails("sub-4", details(nil)), 0)
	unkeyed.noWrite(t, "no master key")
	for name, err := range refusals {
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if leaks(err.Error()) {
			t.Errorf("%s: the refusal carries the sealed value", name)
		}
	}
}

// The resolver keeps nothing between posts: each call reads the store's row
// again, so a declaration changed between two posts is the one the second
// post meets.
func TestTheResolverReadsTheDeclarationOnEveryPost(t *testing.T) {
	site := shopper.Site{ID: theSite, OwnerUserID: theOwner, AccountID: theAccount, StoreID: theStore}
	f := newEngine()
	first, second := openSettings(), openSettings()
	first["applicationFields"] = asStored(t, map[string]any{"name": "segment"})
	second["applicationFields"] = asStored(t, map[string]any{"name": "notes"})
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), first)
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), second)
	for _, want := range []string{"segment", "notes"} {
		got, err := extraFields(aVisitor(), f, site)
		if err != nil || len(got) != 1 || got[0].Name != want {
			t.Fatalf("answered %v, %v, want %s", got, err, want)
		}
	}
}
