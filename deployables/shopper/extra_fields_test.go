package shopper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// extra_fields_test.go -- the fields a form's site declares beyond the form's
// own: resolved per request as the site's owner, judged before anything runs,
// and handed to the construct as one argument.

const (
	applyForm    = "/_memql/forms/extra/apply"
	applyOK      = "/extra/thanks"
	applyProblem = "/extra/problem"
	// anEmail is the form's own field, posted as it passes.
	anEmail = "email=someone%40example.test"
)

// resolver stands in for an app's resolver: it answers the fields it holds, or
// its error, and records each time it is asked.
type resolver struct {
	fields []Field
	err    error
	asked  []resolution
}

// resolution is one time a resolver was asked: the context it ran under, and
// the engine and the site it was handed.
type resolution struct {
	ctx  context.Context
	exec Executor
	site Site
}

func (r *resolver) resolve(ctx context.Context, exec Executor, site Site) ([]Field, error) {
	r.asked = append(r.asked, resolution{ctx: ctx, exec: exec, site: site})
	return r.fields, r.err
}

// declared is what a site declares unless a test says otherwise: a choice it
// requires, and an optional bounded number and short note.
func declared() []Field {
	return []Field{
		{Name: "segment", Required: true, Enum: []string{"A", "B"}},
		{Name: "branches", Numeric: true, Bounded: true, Minimum: 1, Maximum: 9999},
		{Name: "notes", MaxLength: 10},
	}
}

// extraFixture declares extra/apply, a builtin form whose own field is email
// and whose site declares fields, and answers a handler over a recording
// executor, that executor, and the resolver.
func extraFixture(t *testing.T, fields []Field) (Handler, *recordingExecutor, *resolver) {
	t.Helper()
	t.Cleanup(ResetForTest)
	ResetForTest()
	res := &resolver{fields: fields}
	RegisterForm(Form{
		App: "extra", Name: "apply", Construct: "extraApply", Kind: KindBuiltin,
		Fields:      []Field{{Name: "email", Required: true}},
		ExtraFields: res.resolve,
		RedirectOK:  applyOK, RedirectError: applyProblem,
	})
	exec := &recordingExecutor{}
	return newHandler(exec), exec, res
}

// keepLogs points h's log at a buffer, as JSON lines, and answers the buffer.
func keepLogs(h *Handler) *bytes.Buffer {
	var logs bytes.Buffer
	h.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	return &logs
}

// onlyLogLine is the one line logs holds, failing unless it holds exactly one:
// the surface's, at level, about extra/apply on the site it was posted on.
func onlyLogLine(t *testing.T, logs *bytes.Buffer, level slog.Level) map[string]any {
	t.Helper()
	text := strings.TrimSpace(logs.String())
	if text == "" {
		t.Fatal("the log holds no line, want one")
	}
	lines := strings.Split(text, "\n")
	if len(lines) != 1 {
		t.Fatalf("the log holds %d lines, want one:\n%s", len(lines), text)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatalf("the log line is not JSON: %s", lines[0])
	}
	if line["level"] != level.String() || line["component"] != "shopper" || line["app"] != "extra" ||
		line["form"] != "apply" || line["site"] != "site1" {
		t.Fatalf("the log line is %s, want one %s line about extra/apply on site1", lines[0], level)
	}
	return line
}

// The extra values travel as one object argument, and the Engine's own
// runtime parser reads it back as the object it was: each value as given, and
// a number as a number.
func TestDetailsParseAsOneObjectArgument(t *testing.T) {
	for name, value := range hostileValues {
		t.Run(name, func(t *testing.T) {
			stmt, err := statement(KindBuiltin, "extraApply", map[string]any{
				"email":   "someone@example.test",
				"details": map[string]any{"segment": "A", "branches": 12, "notes": value},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := parsedCall(t, stmt, KindBuiltin, "extraApply")["details"]
			if want := map[string]any{"segment": "A", "branches": int64(12), "notes": value}; !reflect.DeepEqual(got, want) {
				t.Fatalf("%q carries details %#v, want %#v", stmt, got, want)
			}
		})
	}
}

// A field the site declares is judged by its own rule before anything runs.
// A required one missing, a value outside its choices, a number past its
// bounds or no number at all, and a value past its length are each the
// surface's own invalid, and nothing is written at all. A post that keeps
// every rule runs one call, whose details hold the three values, the number as
// a number.
func TestExtraFieldsAreJudgedBeforeTheConstructRuns(t *testing.T) {
	for name, body := range map[string]string{
		"a required field missing":    anEmail + "&branches=12&notes=short",
		"a value outside its choices": anEmail + "&segment=C",
		"a number under its minimum":  anEmail + "&segment=A&branches=0",
		"a number over its maximum":   anEmail + "&segment=A&branches=10000",
		"no number at all":            anEmail + "&segment=A&branches=x",
		"a value past its length":     anEmail + "&segment=A&notes=" + strings.Repeat("n", 11),
	} {
		t.Run(name, func(t *testing.T) {
			h, exec, _ := extraFixture(t, declared())
			assertRedirect(t, post(h, readySite(), applyForm, body), applyProblem, "invalid")
			exec.assertNothingRan(t)
		})
	}
	h, exec, _ := extraFixture(t, declared())
	notes := strings.Repeat("n", 10)
	assertRedirect(t, post(h, readySite(), applyForm, anEmail+"&segment=A&branches=12&notes="+notes), applyOK, "")
	details := parsedCall(t, exec.only(t), KindBuiltin, "extraApply")[ExtraArg]
	if want := map[string]any{"segment": "A", "branches": int64(12), "notes": notes}; !reflect.DeepEqual(details, want) {
		t.Fatalf("details = %#v, want %#v", details, want)
	}
}

// An optional field posted empty is left out of details, as a form's own is
// left out of its call; when every field the site declares is optional and
// none is filled in, the call has no details at all.
func TestAnEmptyOptionalExtraIsDroppedAndNoneLeavesNoDetails(t *testing.T) {
	h, exec, _ := extraFixture(t, declared())
	assertRedirect(t, post(h, readySite(), applyForm, anEmail+"&segment=A&branches=12&notes="), applyOK, "")
	details := parsedCall(t, exec.only(t), KindBuiltin, "extraApply")[ExtraArg]
	if want := map[string]any{"segment": "A", "branches": int64(12)}; !reflect.DeepEqual(details, want) {
		t.Fatalf("details = %#v, want %#v", details, want)
	}

	h, exec, _ = extraFixture(t, declared()[1:])
	assertRedirect(t, post(h, readySite(), applyForm, anEmail+"&branches=&notes=+"), applyOK, "")
	call := exec.only(t)
	if _, ok := parsedCall(t, call, KindBuiltin, "extraApply")[ExtraArg]; ok {
		t.Fatalf("a post with no extra value carries details: %q", call)
	}
}

// What reaches the construct is what the form and its site declare. An input
// neither declares is dropped, whatever its name, one named like the details
// argument or like a field inside it included, and a posted submissionId or
// storeId never replaces the surface's own. When the site declares nothing,
// the same post runs a call with no details.
func TestAnUndeclaredExtraInputNeverReachesTheConstruct(t *testing.T) {
	const body = anEmail + "&segment=A&taxId=12-3456789&details=x&details[taxId]=1&submissionId=mine&storeId=evil"
	for name, tc := range map[string]struct {
		fields  []Field
		details map[string]any
	}{
		"a site that declares fields": {declared(), map[string]any{"segment": "A"}},
		"a site that declares none":   {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec, _ := extraFixture(t, tc.fields)
			assertRedirect(t, post(h, readySite(), applyForm, body), applyOK, "")
			call := exec.only(t)
			args := parsedCall(t, call, KindBuiltin, "extraApply")
			want := []string{"email", "siteId", "storeId", "submissionId"}
			if tc.details != nil {
				want = append([]string{ExtraArg}, want...)
				if !reflect.DeepEqual(args[ExtraArg], tc.details) {
					t.Fatalf("details = %#v, want exactly %#v", args[ExtraArg], tc.details)
				}
			}
			if got := slices.Sorted(maps.Keys(args)); !slices.Equal(got, want) {
				t.Fatalf("the call carries %v, want %v: %q", got, want, call)
			}
			if strings.Contains(call, "taxId") || strings.Contains(call, "12-3456789") {
				t.Fatalf("an undeclared input reached the construct: %q", call)
			}
			if args["storeId"] != "store-live" || args["submissionId"] == "mine" || args["submissionId"] == "" {
				t.Fatalf("the call carries storeId %v and submissionId %v, want the surface's own",
					args["storeId"], args["submissionId"])
			}
		})
	}
}

// A declaration that breaks a rule is the site's mistake, not the visitor's:
// the post is answered failed, nothing runs, and the surface logs one error
// about the form: CheckExtraFields' own answer, which names the form and the
// rule. The rules are those every declared field meets, and three more: an
// extra field is not one of the form's own, does not take the name of the
// argument the extra values travel in, and is declared once. A declaration
// that keeps them, or declares nothing, passes.
func TestAnExtraDeclarationThatBreaksARuleAnswersFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		fields []Field
		rule   string
	}{
		"a stamped name, submissionId":           {append(declared(), Field{Name: "submissionId"}), "stamped server-side"},
		"a stamped name, storeId":                {append(declared(), Field{Name: "storeId"}), "stamped server-side"},
		"a field of the form's own":              {append(declared(), Field{Name: "email"}), "itself"},
		"the argument's own name":                {append(declared(), Field{Name: ExtraArg}), "travels in"},
		"a keyword":                              {append(declared(), Field{Name: "in"}), "not an identifier"},
		"a field declared twice":                 {append(declared(), Field{Name: "segment"}), "twice"},
		"Bounded without Numeric":                {[]Field{{Name: "notes", Bounded: true, Minimum: 1, Maximum: 9}}, "Bounded but not Numeric"},
		"a Minimum above its Maximum":            {[]Field{{Name: "branches", Numeric: true, Bounded: true, Minimum: 5, Maximum: 1}}, "above its Maximum"},
		"a negative MaxLength":                   {[]Field{{Name: "notes", MaxLength: -1}}, "negative MaxLength"},
		"an unbounded Minimum above its Maximum": {[]Field{{Name: "branches", Numeric: true, Minimum: 5, Maximum: 1}}, "without Bounded"},
		"a text field with bounds":               {[]Field{{Name: "notes", Minimum: 5, Maximum: 1}}, "without Bounded"},
		"a lone Minimum without Bounded":         {[]Field{{Name: "branches", Numeric: true, Minimum: 1}}, "without Bounded"},
		"an unknown format":                      {[]Field{{Name: "notes", Format: "phone"}}, `the format "phone"`},
		"Numeric with an Enum":                   {[]Field{{Name: "branches", Numeric: true, Enum: []string{"1", "2"}}}, "Numeric and an Enum"},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec, _ := extraFixture(t, tc.fields)
			logs := keepLogs(&h)
			assertRedirect(t, post(h, readySite(), applyForm, anEmail+"&segment=A&branches=12&notes=short"),
				applyProblem, "failed")
			exec.assertNothingRan(t)
			line := onlyLogLine(t, logs, slog.LevelError)
			form, _ := FormFor("extra", "apply")
			err := CheckExtraFields(form, tc.fields)
			if err == nil || line["err"] != err.Error() || !strings.Contains(err.Error(), "extra/apply") ||
				!strings.Contains(err.Error(), tc.rule) {
				t.Fatalf("the error line says %q and CheckExtraFields %v, want both to name extra/apply and %q",
					line["err"], err, tc.rule)
			}
		})
	}
	extraFixture(t, nil)
	form, _ := FormFor("extra", "apply")
	for _, fields := range [][]Field{declared(), nil} {
		if err := CheckExtraFields(form, fields); err != nil {
			t.Errorf("CheckExtraFields refused %+v: %v", fields, err)
		}
	}
}

// A resolver that fails is the surface failing, not the visitor: the post is
// answered failed, nothing runs, and the surface logs one warning with the
// resolver's error.
func TestAResolverErrorAnswersFailedAndRunsNothing(t *testing.T) {
	h, exec, res := extraFixture(t, declared())
	res.err = errors.New("the declaration could not be read")
	logs := keepLogs(&h)
	assertRedirect(t, post(h, readySite(), applyForm, anEmail+"&segment=A"), applyProblem, "failed")
	exec.assertNothingRan(t)
	if err, _ := onlyLogLine(t, logs, slog.LevelWarn)["err"].(string); !strings.Contains(err, "could not be read") {
		t.Fatalf("the warning says %q, want the resolver's error", err)
	}
}

// The resolver asks as the site's owner, on a client's call even when the
// request arrived internal, and is handed the site and the handler's engine.
// It is asked once for a post whose own fields pass, and never for one whose
// do not: a post missing the form's own field, or a body that is not a form.
func TestTheResolverAsksAsTheSiteOwnerOnlyForAValidPost(t *testing.T) {
	h, exec, res := extraFixture(t, declared())
	site := readySite()
	req := formRequest(applyForm, strings.NewReader(anEmail+"&segment=A"))
	assertRedirect(t, serve(h, site, req.WithContext(auth.ContextWithInternalOrigin(req.Context()))), applyOK, "")
	exec.only(t)
	if len(res.asked) != 1 {
		t.Fatalf("the resolver was asked %d times, want once", len(res.asked))
	}
	asked := res.asked[0]
	if ac, ok := auth.AccessFromContext(asked.ctx); !ok || ac.UserId != site.OwnerUserID {
		t.Errorf("the resolver asks as %+v (%v), want the site's owner", ac, ok)
	}
	if origin := auth.OriginFromContext(asked.ctx); origin != auth.OriginClient {
		t.Errorf("the resolver asks with origin %v, want a client's", origin)
	}
	if got, ok := auth.CallAccountFromContext(asked.ctx); !ok || got != site.AccountID {
		t.Errorf("the resolver's call account is %q (%v), want the site's %q", got, ok, site.AccountID)
	}
	if got, ok := auth.UnattendedAccountFromContext(asked.ctx); !ok || got != site.AccountID {
		t.Errorf("the resolver's unattended account is %q (%v), want the site's %q", got, ok, site.AccountID)
	}
	if asked.site != site || asked.exec != Executor(exec) {
		t.Errorf("the resolver was handed %+v and %v, want the site and the handler's engine", asked.site, asked.exec)
	}

	notAForm := formRequest(applyForm, strings.NewReader(anEmail+"&segment=A"))
	notAForm.Header.Set("Content-Type", "text/plain")
	for name, req := range map[string]*http.Request{
		"the form's own field missing": formRequest(applyForm, strings.NewReader("segment=A")),
		"a body that is not a form":    notAForm,
	} {
		t.Run(name, func(t *testing.T) {
			h, exec, res := extraFixture(t, declared())
			assertRedirect(t, serve(h, site, req), applyProblem, "invalid")
			exec.assertNothingRan(t)
			if len(res.asked) != 0 {
				t.Fatalf("the resolver was asked %d times, want never", len(res.asked))
			}
		})
	}
}

// A bounded number holds its bounds on a form's own field, as on one its site
// declares: its minimum and its maximum pass, and a value past either is the
// surface's invalid. Bounds on a field that is not a number, and a minimum
// above its maximum, are refused at registration.
func TestABoundedNumericFieldHoldsItsBounds(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{App: "extra", Name: "count", Construct: "extraCount", Kind: KindBuiltin,
		Fields:     []Field{{Name: "branches", Required: true, Numeric: true, Bounded: true, Minimum: 1, Maximum: 9999}},
		RedirectOK: applyOK, RedirectError: applyProblem})
	for value, passes := range map[string]bool{"1": true, "9999": true, "0": false, "10000": false, "-1": false} {
		t.Run(value, func(t *testing.T) {
			exec := &recordingExecutor{}
			rec := post(newHandler(exec), readySite(), "/_memql/forms/extra/count", "branches="+value)
			if !passes {
				assertRedirect(t, rec, applyProblem, "invalid")
				exec.assertNothingRan(t)
				return
			}
			assertRedirect(t, rec, applyOK, "")
			want, _ := strconv.ParseInt(value, 10, 64)
			if got := parsedCall(t, exec.only(t), KindBuiltin, "extraCount")["branches"]; got != want {
				t.Fatalf("branches = %#v, want %d", got, want)
			}
		})
	}
	for name, tc := range map[string]struct {
		field Field
		says  string
	}{
		"Bounded without Numeric":                {Field{Name: "branches", Bounded: true, Minimum: 1, Maximum: 9999}, "Bounded but not Numeric"},
		"a Minimum above its Maximum":            {Field{Name: "branches", Numeric: true, Bounded: true, Minimum: 5, Maximum: 1}, "above its Maximum"},
		"an unbounded Minimum above its Maximum": {Field{Name: "branches", Numeric: true, Minimum: 5, Maximum: 1}, "without Bounded"},
		"a text field with bounds":               {Field{Name: "notes", Minimum: 5, Maximum: 1}, "without Bounded"},
		"a lone Minimum without Bounded":         {Field{Name: "branches", Numeric: true, Minimum: 1}, "without Bounded"},
		"a Maximum without Bounded":              {Field{Name: "branches", Numeric: true, Maximum: 9999}, "without Bounded"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			f := validForm()
			f.Fields = []Field{tc.field}
			expectPanic(t, tc.says, func() { RegisterForm(f) })
		})
	}
}

// A form whose site declares fields cannot declare one named details itself:
// that is the argument the site's fields travel in. A form with no resolver
// still may.
func TestAResolverFormCannotDeclareDetails(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	form := Form{App: "extra", Name: "apply", Construct: "extraApply", Kind: KindBuiltin,
		Fields:      []Field{{Name: "email", Required: true}, {Name: ExtraArg}},
		ExtraFields: (&resolver{}).resolve,
		RedirectOK:  applyOK, RedirectError: applyProblem}
	expectPanic(t, "takes extra fields", func() { RegisterForm(form) })
	form.ExtraFields = nil
	if msg := registerPanics(func() { RegisterForm(form) }); msg != "" {
		t.Fatalf("a form with no resolver could not declare %s: %s", ExtraArg, msg)
	}
}

// A form with no resolver runs as it always has: whatever else is posted, its
// one construct runs with the form's own field and the stamps, and no details.
func TestAFormWithoutExtraFieldsRunsOneConstructAsBefore(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{App: "extra", Name: "plain", Construct: "extraPlain", Kind: KindBuiltin,
		Fields:     []Field{{Name: "email", Required: true}},
		RedirectOK: applyOK, RedirectError: applyProblem})
	exec := &recordingExecutor{}
	assertRedirect(t, post(newHandler(exec), readySite(), "/_memql/forms/extra/plain",
		anEmail+"&segment=A&branches=12&details=x&details[segment]=B"), applyOK, "")
	call := exec.only(t)
	args := parsedCall(t, call, KindBuiltin, "extraPlain")
	if got, want := slices.Sorted(maps.Keys(args)), []string{"email", "siteId", "storeId", "submissionId"}; !slices.Equal(got, want) {
		t.Fatalf("the call carries %v, want %v: %q", got, want, call)
	}
}
