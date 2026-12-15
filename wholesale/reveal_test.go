package wholesale

// reveal_test.go -- the reveal of one sealed field: read as the caller, the
// sealed read only after it, one field at a time, recorded by who asked and
// never by the value.

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
)

// sealedRow is an engine holding application app-1, readable by the caller,
// whose sealed fields are sealed.
func sealedRow(t *testing.T, sealed map[string]any) *fakeEngine {
	t.Helper()
	f := newEngine()
	f.answer(t, "applicationById", applicationArgs("app-1"), map[string]any{"id": "v1:wholesale:application:app-1",
		"storeId": theStore, "companyName": "Example Co", "sealedFingerprints": map[string]any{"taxId": "...6789"}})
	row := map[string]any{"id": "v1:wholesale:application:app-1"}
	if sealed != nil {
		row["sealedDetails"] = sealed
	}
	f.answer(t, "applicationSealedById", applicationArgs("app-1"), row)
	return f
}

// sealedAs is value sealed under the test's master key.
func sealedAs(t *testing.T, value string) string {
	t.Helper()
	cipher, _, err := secret.Encrypt(value)
	if err != nil {
		t.Fatal(err)
	}
	return cipher
}

// logged is the provider on f with its lines captured, without the time.
func logged(f *fakeEngine) (*Provider, *bytes.Buffer) {
	var log bytes.Buffer
	p := providerOn(f)
	p.logger = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: withoutTime}))
	return p, &log
}

// withoutTime drops the time slog stamps on a line. A leak check reads every
// byte of the line, and the clock's fractional digits can spell any four
// digits, a sealed value's among them.
func withoutTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

// TestARevealDecryptsOneFieldAndRecordsWhoAskedNeverTheValue: the reveal
// answers the one field asked for, opened, and leaves one line naming the
// application, the field and who asked, and not the value.
func TestARevealDecryptsOneFieldAndRecordsWhoAskedNeverTheValue(t *testing.T) {
	withMasterKey(t)
	f := sealedRow(t, map[string]any{"taxId": sealedAs(t, sealedValue), "permit": sealedAs(t, "P-0042-77")})
	p, log := logged(f)
	kind, answer := receiptOf(t)(p.revealApplicationField(asTheOwner(),
		map[string]any{"applicationId": "v1:wholesale:application:app-1", "field": "taxId"}, 0))
	if kind != "wholesale:field:revealed" ||
		!reflect.DeepEqual(answer, map[string]any{"applicationId": "app-1", "field": "taxId", "value": sealedValue}) {
		t.Fatalf("the reveal answered %s %v", kind, answer)
	}
	if strings.Contains(log.String(), sealedTail) || strings.Contains(log.String(), "0042") {
		t.Fatal("the reveal's line carries a sealed value")
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("the reveal left %d lines, want one", len(lines))
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"level": "INFO", "msg": RevealedLine, "component": "wholesale",
		"applicationId": "app-1", "field": "taxId", "by": theOwner} {
		if line[k] != want {
			t.Errorf("the line's %s is %v, want %v", k, line[k], want)
		}
	}
	f.noWrite(t, "a reveal")
}

// TestARevealOfAFieldTheApplicationDoesNotSealIsRefused: a field the row
// does not seal, a row that seals nothing and a sealed value that does not
// open are refused, and none leaves the line a reveal leaves.
func TestARevealOfAFieldTheApplicationDoesNotSealIsRefused(t *testing.T) {
	withMasterKey(t)
	for _, c := range []struct {
		name, field string
		sealed      map[string]any
		says        string
	}{
		{"a field the row does not seal", "permit", map[string]any{"taxId": "unused"}, "wholesale: application app-1 seals no field permit"},
		{"a plain field", "companyName", map[string]any{"taxId": "unused"}, "wholesale: application app-1 seals no field companyName"},
		{"a row that seals nothing", "taxId", nil, "wholesale: application app-1 seals no field taxId"},
		{"a value that does not open", "taxId", map[string]any{"taxId": "bm90IGEgc2VhbGVkIHZhbHVlIGF0IGFsbCwgbm90IGV2ZW4gY2xvc2U="}, "wholesale: application app-1 field taxId cannot be unsealed"},
	} {
		p, log := logged(sealedRow(t, c.sealed))
		_, err := p.revealApplicationField(asTheOwner(), map[string]any{"applicationId": "app-1", "field": c.field}, 0)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: refused with %v, want %q", c.name, err, c.says)
		}
		if strings.Contains(log.String(), RevealedLine) {
			t.Errorf("%s: left the line of a reveal", c.name)
		}
	}
}

// TestARevealReadsAsTheCaller: the application is read as the caller, fresh;
// when the caller cannot read it the reveal is refused and the sealed read
// never runs. The sealed read runs as the caller too, at internal origin.
func TestARevealReadsAsTheCaller(t *testing.T) {
	withMasterKey(t)
	f := newEngine()
	f.answer(t, "applicationSealedById", applicationArgs("app-1"),
		map[string]any{"id": "v1:wholesale:application:app-1", "sealedDetails": map[string]any{"taxId": sealedAs(t, sealedValue)}})
	_, err := providerOn(f).revealApplicationField(asTheOwner(), map[string]any{"applicationId": "app-1", "field": "taxId"}, 0)
	if err == nil || err.Error() != "wholesale: no application app-1 this caller can read" {
		t.Fatalf("an application the caller cannot read: refused with %v", err)
	}
	if got := f.queried(); !reflect.DeepEqual(got, []string{"applicationById"}) {
		t.Fatalf("read %v, want the caller's read alone", got)
	}

	f = sealedRow(t, map[string]any{"taxId": sealedAs(t, sealedValue)})
	if _, err := providerOn(f).revealApplicationField(asTheOwner(), map[string]any{"applicationId": "app-1", "field": "taxId"}, 0); err != nil {
		t.Fatal(err)
	}
	if got := f.queried(); !reflect.DeepEqual(got, []string{"applicationById", "applicationSealedById"}) {
		t.Fatalf("read %v, want the caller's read, then the sealed one", got)
	}
	caller, sealed := f.reads("applicationById")[0], f.reads("applicationSealedById")[0]
	if actorOf(caller.ctx) != theOwner || !memql.FreshReadFromContext(caller.ctx) || auth.OriginFromContext(caller.ctx).IsInternal() {
		t.Error("the application was not read fresh, as the caller, at the caller's own origin")
	}
	if actorOf(sealed.ctx) != theOwner || !auth.OriginFromContext(sealed.ctx).IsInternal() {
		t.Error("the sealed read did not run as the caller at internal origin")
	}

	for name, args := range map[string]map[string]any{
		"no application": {"field": "taxId"},
		"no field":       {"applicationId": "app-1"},
		"a blank field":  {"applicationId": "app-1", "field": "  "},
	} {
		f := sealedRow(t, map[string]any{"taxId": sealedAs(t, sealedValue)})
		if _, err := providerOn(f).revealApplicationField(asTheOwner(), args, 0); err == nil || len(f.calls) != 0 {
			t.Errorf("%s: refused with %v after %d reads, want a refusal before any", name, err, len(f.calls))
		}
	}
	f = sealedRow(t, map[string]any{"taxId": sealedAs(t, sealedValue)})
	if _, err := providerOn(f).revealApplicationField(context.Background(), map[string]any{"applicationId": "app-1", "field": "taxId"}, 0); err == nil || len(f.calls) != 0 {
		t.Errorf("a call with no actor: refused with %v after %d reads, want a refusal before any", err, len(f.calls))
	}
}
