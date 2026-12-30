package campaigns

// error_class_test.go -- what a log line says of an error: its class, never
// its text.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// TestErrorClassNamesTheKindOfFailure -- each failure a page or a send can
// meet has one class, met bare or wrapped as the store wraps an Engine error,
// and no class carries anything of the error's text: an Engine error naming a
// person's row is "failed", and no more.
func TestErrorClassNamesTheKindOfFailure(t *testing.T) {
	asTheStoreWraps := func(err error) error {
		return fmt.Errorf("campaigns: %s: %w", "mutation setRecipientSubscription", err)
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"a busy gate", fmt.Errorf("%w: campaign-journey:recipient:r1 is held", memql.ErrWriteGateBusy), "busy"},
		{"a busy gate past a deadline", fmt.Errorf("%w: %w", memql.ErrWriteGateBusy, context.DeadlineExceeded), "busy"},
		{"a lost gate", memql.ErrWriteGateLost, "lost"},
		{"no link key", errNoLinkKey, "no_link_key"},
		{"a capability not held", memql.ErrCapabilityNotHeld, "refused"},
		{"an app that the instance does not have", memql.ErrNotLicensed, "refused"},
		{"the guard's denial", denied, "refused"},
		{"the guard's refusal of a move", invalid("campaigns rows cannot move between organizations"), "refused"},
		{"an argument the Engine refused", fmt.Errorf("%w: recipientId %q", memql.ErrInvalidArgument, "r1"), "refused"},
		{"a request that ended", context.Canceled, "ended"},
		{"a deadline", context.DeadlineExceeded, "ended"},
		{"an Engine error naming a row", fmt.Errorf("update(): no existing row for concept %q id %q (use insert() to create)", "recipient", "r1"), "failed"},
		{"a read that failed", fmt.Errorf("read latest row for concept %q id %q: %w", "suppression", "29a35cb1", errors.New("storage unavailable")), "failed"},
		{"a gate with no pool", memql.ErrWriteGatePoolMissing, "failed"},
		{"a link read that failed", linkReadFailure{errors.New("the vault did not answer")}, "failed"},
	}
	for _, c := range cases {
		if got := errorClass(c.err); got != c.want {
			t.Errorf("%s: errorClass = %q, want %q", c.name, got, c.want)
		}
		if got := errorClass(asTheStoreWraps(c.err)); got != c.want {
			t.Errorf("%s, as the store wraps it: errorClass = %q, want %q", c.name, got, c.want)
		}
	}
	if got := errorClass(nil); got != "" {
		t.Errorf("errorClass(nil) = %q, want empty", got)
	}
}

// TestNoCampaignsLogLinePrintsAnErrorsText -- every log line of the package, a
// logger's method (With and LogAttrs too, whose attributes reach a line) or a
// helper that passes its arguments on to one (warnSignup, logSend, logPage),
// logs an error by its class alone: none of its arguments names an error
// (err, or a name ending in Err or err), calls an Error method, or formats
// with fmt.Sprintf or fmt.Errorf, unless errorClass wraps it. Attributes
// passed on as a slice (args...) are checked where the slice is built: a
// helper's own, at the helper's callers; any other is a slice this test cannot
// follow, and fails it. http.Error answers a request, and logs nothing.
func TestNoCampaignsLogLinePrintsAnErrorsText(t *testing.T) {
	logs := map[string]bool{"Debug": true, "Info": true, "Warn": true, "Error": true, "Log": true, "LogAttrs": true, "With": true,
		"DebugContext": true, "InfoContext": true, "WarnContext": true, "ErrorContext": true}
	helpers := map[string]bool{"warnSignup": true, "logSend": true, "logPage": true}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	lines := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			ast.Inspect(decl, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				callee := ""
				switch f := call.Fun.(type) {
				case *ast.SelectorExpr:
					if pkg, ok := f.X.(*ast.Ident); ok && pkg.Name == "http" {
						return true
					}
					callee = f.Sel.Name
				case *ast.Ident:
					callee = f.Name
				}
				if !logs[callee] && !helpers[callee] {
					return true
				}
				lines++
				at := fset.Position(call.Pos())
				for i, arg := range call.Args {
					if call.Ellipsis.IsValid() && i == len(call.Args)-1 {
						if slice, ok := arg.(*ast.Ident); !ok || fn == nil || !helpers[fn.Name.Name] || slice.Name != variadicParam(fn) {
							t.Errorf("%s:%d: %s passes on %s, built where this test cannot check it", at.Filename, at.Line, types.ExprString(call.Fun), types.ExprString(arg))
						}
						continue
					}
					if printed := errorText(arg); printed != nil {
						t.Errorf("%s:%d: %s logs %s; log errorClass of it", at.Filename, at.Line, types.ExprString(call.Fun), types.ExprString(printed))
					}
				}
				return true
			})
		}
	}
	if lines == 0 {
		t.Fatal("precondition: no log line was found")
	}
}

// errorText is the first part of expr that would print an error's text: a
// name an error goes by (err, or one ending in Err or err), a call of an
// Error method, or a string fmt.Sprintf or fmt.Errorf formats; nil when there
// is none. What errorClass is given is logged as its class, and is passed
// over.
func errorText(expr ast.Expr) ast.Expr {
	errorName := func(name string) bool { return strings.HasSuffix(name, "err") || strings.HasSuffix(name, "Err") }
	var found ast.Expr
	ast.Inspect(expr, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.CallExpr:
			if f, ok := n.Fun.(*ast.Ident); ok && f.Name == "errorClass" {
				return false
			}
			if f, ok := n.Fun.(*ast.SelectorExpr); ok {
				pkg, _ := f.X.(*ast.Ident)
				if f.Sel.Name == "Error" && len(n.Args) == 0 || pkg != nil && pkg.Name == "fmt" && (f.Sel.Name == "Sprintf" || f.Sel.Name == "Errorf") {
					found = n
				}
			}
		case *ast.SelectorExpr:
			if errorName(n.Sel.Name) {
				found = n
			}
		case *ast.Ident:
			if errorName(n.Name) {
				found = n
			}
		}
		return found == nil
	})
	return found
}

// variadicParam is the name of fn's variadic parameter, "" when it has none.
func variadicParam(fn *ast.FuncDecl) string {
	params := fn.Type.Params.List
	if len(params) == 0 {
		return ""
	}
	last := params[len(params)-1]
	if _, ok := last.Type.(*ast.Ellipsis); !ok || len(last.Names) == 0 {
		return ""
	}
	return last.Names[len(last.Names)-1].Name
}

// TestAnEngineErrorNamingARowReachesNoLog -- on each path to a campaigns log
// line that a failed statement reaches, the statement fails as the Engine
// fails a write, naming a person's row, and the store wraps that as it wraps
// every Engine error. Nothing of its text reaches the node's log, the Engine's
// own lines included, and every error a line logs is one of errorClass's
// classes. (The lines a failed statement cannot reach, the gate's, the
// provider's record's, the view link's and an undecidable mailbox's, are
// TestNoCampaignsLogLinePrintsAnErrorsText's.)
func TestAnEngineErrorNamingARowReachesNoLog(t *testing.T) {
	const r1 = "v1:campaigns:recipient:r1"
	classes := []string{"busy", "lost", "no_link_key", "refused", "ended", "failed"}
	// inDoubt is a send world whose step's answer was lost and whose provider
	// has recorded it accepted since, with fail applied to its engine: the
	// step's next send settles it (reconcileAttempt).
	inDoubt := func(t *testing.T, logger *slog.Logger, fail func(*sendEngine)) {
		sw := newSendWorld(t)
		sw.w.logger = logger
		sw.m.answer(postLost)
		sw.step(stepRequest, singleSend{})
		sw.m.settle(singleSendIntent(stepReceiptID(stepRequest)), email.OutcomeAccepted, signupNow)
		fail(sw.e)
		sw.step(stepRequest, singleSend{})
	}
	// receiptWrite accepts the write of a send's receipt in status.
	receiptWrite := func(status string) func(sendStatement) bool {
		return func(s sendStatement) bool { return s.name == "recordCampaignSingleSend" && s.args["status"] == status }
	}
	cases := []struct {
		name, line, statement string
		run                   func(t *testing.T, logger *slog.Logger, err error)
	}{
		{"a sent step whose automation's error stays", "campaigns: an automation's last error could not be cleared after a send", "mutation recordJourneyDrain",
			func(t *testing.T, logger *slog.Logger, err error) {
				st := newStepWorld(t)
				st.w.logger = logger
				st.e.change("journey", "j1", func(row map[string]any) { row["lastError"] = "an earlier send was held" })
				st.e.failOnce("mutation recordJourneyDrain", err)
				st.stepped()
			}},
		{"an automation whose retirement fails", "campaigns: an automation's pass failed", "mutation advanceJourneyEnrollment",
			func(t *testing.T, logger *slog.Logger, err error) {
				st := newDrainWorld(t)
				st.w.logger = logger
				st.setStatus("archived")
				st.e.failOnce("mutation advanceJourneyEnrollment", err)
				st.passed()
			}},
		{"a run whose step fails", "campaigns: a run's step failed; it waits for the next pass", "mutation advanceJourneyEnrollment",
			func(t *testing.T, logger *slog.Logger, err error) {
				st := newDrainWorld(t)
				st.w.logger = logger
				st.e.failOnce("mutation advanceJourneyEnrollment", err)
				st.passed()
			}},
		{"a send whose organization's name cannot be read", "campaigns.sendToRecipient: the organization's name could not be read", "query clientAccountById",
			func(t *testing.T, logger *slog.Logger, err error) {
				sw := newSendWorld(t)
				sw.w.logger = logger
				// The first read of the organization asks whether it is active.
				asked := 0
				sw.e.failWhen(func(s sendStatement) bool {
					if s.name == "clientAccountById" {
						asked++
					}
					return s.name == "clientAccountById" && asked == 2
				}, err)
				sw.step(stepRequest, singleSend{})
			}},
		{"a refused send that cannot be recorded as refused", "campaigns.sendToRecipient: a refused send could not be recorded as refused; the provider's record decides it", "mutation recordCampaignSingleSend",
			func(t *testing.T, logger *slog.Logger, err error) {
				sw := newSendWorld(t)
				sw.w.logger = logger
				sw.m.answer(postRefused(400))
				sw.e.failWhen(receiptWrite(receiptFailed), err)
				sw.step(stepRequest, singleSend{})
			}},
		{"a send whose delivery cannot be ledgered", "campaigns.sendToRecipient: could not record the delivery outcome", "mutation recordCampaignDelivery",
			func(t *testing.T, logger *slog.Logger, err error) {
				sw := newSendWorld(t)
				sw.w.logger = logger
				sw.e.failOnce("mutation recordCampaignDelivery", err)
				sw.step(stepRequest, singleSend{})
			}},
		{"an accepted send whose receipt cannot be completed", "campaigns: an accepted send's receipt could not be completed", "mutation recordCampaignSingleSend",
			func(t *testing.T, logger *slog.Logger, err error) {
				sw := newSendWorld(t)
				sw.w.logger = logger
				sw.e.failWhen(receiptWrite(receiptComplete), err)
				sw.step(stepRequest, singleSend{})
			}},
		{"a send in doubt, accepted, whose receipt cannot be completed", "campaigns: an accepted send could not be recorded as complete", "mutation recordCampaignSingleSend",
			func(t *testing.T, logger *slog.Logger, err error) {
				inDoubt(t, logger, func(e *sendEngine) { e.failWhen(receiptWrite(receiptComplete), err) })
			}},
		{"a send in doubt, accepted, whose delivery cannot be read", "campaigns: an accepted send's delivery row could not be read; it keeps what it says", "query providerDeliveryById",
			func(t *testing.T, logger *slog.Logger, err error) {
				inDoubt(t, logger, func(e *sendEngine) { e.failOnce("query providerDeliveryById", err) })
			}},
		{"a send in doubt, accepted, whose delivery cannot be settled", "campaigns: an accepted send's delivery row could not be settled; it keeps what it says", "mutation settleDeferredSingleSend",
			func(t *testing.T, logger *slog.Logger, err error) {
				inDoubt(t, logger, func(e *sendEngine) { e.failOnce("mutation settleDeferredSingleSend", err) })
			}},
		{"a one-click whose person cannot be written", "campaigns: could not complete an email page request", "mutation setRecipientSubscription",
			func(t *testing.T, logger *slog.Logger, err error) {
				w, e, _, _ := pageWorker(t)
				w.logger = logger
				e.failOnce("mutation setRecipientSubscription", err)
				oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
			}},
		{"a one-click whose withdraw cannot be recorded", "campaigns: recorded an unsubscribe but not its consent event", "mutation recordConsentWithdraw",
			func(t *testing.T, logger *slog.Logger, err error) {
				w, e, _, _ := pageWorker(t)
				w.logger = logger
				e.failOnce("mutation recordConsentWithdraw", err)
				oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			err := fmt.Errorf("%s: row %s: refused", c.statement, r1)
			c.run(t, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), err)
			text := logs.String()
			for _, said := range []string{r1, err.Error()} {
				if strings.Contains(text, said) {
					t.Errorf("the log holds %q:\n%s", said, text)
				}
			}
			logged := false
			for _, record := range logRecords(t, &logs) {
				said, has := record["error"]
				if class, _ := said.(string); has && !slices.Contains(classes, class) {
					t.Errorf("%q logs the error %v, not its class", record["msg"], said)
				}
				logged = logged || record["msg"] == c.line && has
			}
			if !logged {
				t.Errorf("nothing logged %q with an error:\n%s", c.line, text)
			}
		})
	}
}
