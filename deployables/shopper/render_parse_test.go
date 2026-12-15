package shopper

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
)

// render_parse_test.go -- what the handler runs, read back by the Engine's own
// runtime parser.
//
// A recording executor parses nothing, so a statement it records could fail to
// parse on every instance, or say more than it was given, and the handler's
// other tests would stay green. At v1.0.0-alpha.6 the Engine parses a statement
// it executes with parser.ParseExpression (component/memql,
// parseViaLangparser). Its render.go names the gate for a caller of RenderCall:
// a test of the caller's own that drives the real methods against a recording
// executor and resolves what they produced through a real engine. Resolving
// needs the constructs an app declares, and none is declared here, so these
// take the parse: of the function the handler builds every statement with,
// for each kind, and of what the handler itself ran.

// hostileValues are values a visitor may send, each aimed at the literal it
// rides in or at the statement around it.
var hostileValues = map[string]string{
	"a quote":              `a@b.co", storeId: "forged`,
	"an escaped quote":     `a@b.co\", storeId: \"forged`,
	"a newline":            "first\n) mutation deleteEverything(id: \"x\"",
	"a NUL":                "before\x00after",
	"U+2028":               "line\u2028separator\u2029paragraph",
	"a run of backslashes": strings.Repeat(`\`, 9) + `"`,
	"comment markers":      `// the rest /* of it */ is a comment /* never closed`,
}

// parsedCall is stmt as the runtime parser reads it, failing unless it is one
// call of kind to construct. It answers the call's arguments.
func parsedCall(t *testing.T, stmt, kind, construct string) map[string]any {
	t.Helper()
	node, err := parser.ParseExpression(stmt)
	if err != nil {
		t.Fatalf("the runtime parser refused %q: %v", stmt, err)
	}
	call, ok := node.(*parser.FunctionCallExpr)
	if !ok || call.Kind != kind || call.Name != construct {
		t.Fatalf("%q parses as %#v, want one %s call to %s", stmt, node, kind, construct)
	}
	return call.Args
}

// Whatever a value says, the statement is one call of the declared kind to
// the declared construct, carrying exactly the arguments it was given.
func TestEveryStatementParsesAsOneCallCarryingEachValue(t *testing.T) {
	for _, kind := range []string{KindMutation, KindBuiltin, KindQuery} {
		for name, value := range hostileValues {
			t.Run(kind+"/"+name, func(t *testing.T) {
				args := map[string]any{"note": value, "storeId": "store-live",
					"siteId": "v1:deployables:site:site1", "submissionId": "s1"}
				stmt, err := statement(kind, "submitNote", args)
				if err != nil {
					t.Fatal(err)
				}
				if got := parsedCall(t, stmt, kind, "submitNote"); !reflect.DeepEqual(got, args) {
					t.Fatalf("%q carries %#v, want exactly %#v", stmt, got, args)
				}
			})
		}
	}
}

// The handler's own statements, a form of each kind and a read, carry a posted
// value as it was posted and the stamps beside it, and nothing else. A NUL
// never gets this far: the handler refuses it.
func TestWhatTheHandlerRunsParsesAsTheDeclaredCall(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	fields := []Field{{Name: "note", Required: true}}
	RegisterForm(Form{App: "notes", Name: "note", Construct: "submitNote", Kind: KindMutation,
		Fields: fields, RedirectOK: "/ok", RedirectError: "/problem"})
	RegisterForm(Form{App: "notes", Name: "noteInGo", Construct: "submitNoteInGo", Kind: KindBuiltin,
		Fields: fields, RedirectOK: "/ok", RedirectError: "/problem"})
	RegisterRead(Read{App: "notes", Name: "found", Construct: "notesFound", Kind: KindQuery, Fields: fields})
	exec := &recordingExecutor{}
	h := newHandler(exec)

	var sent []string
	for name, value := range hostileValues {
		if !strings.Contains(value, "\x00") {
			sent = append(sent, name)
		}
	}
	for _, name := range sent {
		value := url.Values{"note": {hostileValues[name]}}.Encode()
		assertRedirect(t, post(h, readySite(), "/_memql/forms/notes/note", value), "/ok", "")
		assertRedirect(t, post(h, readySite(), "/_memql/forms/notes/noteInGo", value), "/ok", "")
		get(h, readySite(), "/_memql/reads/notes/found?"+value)
	}
	if len(exec.calls) != 3*len(sent) {
		t.Fatalf("ran %d statements, want 3 for each of %d values", len(exec.calls), len(sent))
	}
	for i, name := range sent {
		for j, want := range []struct {
			kind, construct string
			stamps          []string
		}{
			{KindMutation, "submitNote", []string{"storeId", "siteId", "submissionId"}},
			{KindBuiltin, "submitNoteInGo", []string{"storeId", "siteId", "submissionId"}},
			{KindQuery, "notesFound", []string{"storeId", "siteId"}},
		} {
			args := parsedCall(t, exec.calls[3*i+j], want.kind, want.construct)
			if args["note"] != hostileValues[name] || args["storeId"] != "store-live" || args["siteId"] != "site1" ||
				len(args) != 1+len(want.stamps) {
				t.Errorf("%s: %q carries %#v, want the note as posted and the stamps %v", name, exec.calls[3*i+j], args, want.stamps)
			}
			for _, stamp := range want.stamps {
				if _, ok := args[stamp]; !ok {
					t.Errorf("%s: %q carries no %s", name, exec.calls[3*i+j], stamp)
				}
			}
		}
	}
}
