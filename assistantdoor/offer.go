package assistantdoor

// offer.go: from a task's name to the one call it stands for. An assistant
// names a task and sends values. The person's own catalogue, as it is now, says
// whether they have the task, and its app's mark whether an assistant may use
// it. Each input of the call is then filled from the source its app declared,
// so no input an assistant sends stands in for the account, the record or a
// fixed value.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/response"
)

// offeredTask is a task an assistant may use for the person it works for.
type offeredTask struct {
	App  string
	Task discovery.Task // as the person's own catalogue has it now
	Mark discovery.Mark
	// Record is the one the task was found for, or "". What is fixed in the
	// task, and its revision, hold for that record and for no other.
	Record string
	// Revision is the one describe_app gives the task now.
	Revision string
}

// find looks a task up by the id describe_app gave it, for the record that was
// sent, and answers the offer or the first refusal that is due. README.md lists
// them. Any other error is a failure whose cause is on the log by then, so
// nobody logs it again.
//
// Their order is what keeps a refusal from telling more than the person can
// see. What cannot be right comes first, whosever app it is: that goes by the
// program alone. Whose app it is comes next, so that one that is not theirs
// tells no task, record or revision from another. After that a refusal goes by
// the tasks in their own answer and by the marks, which are the same for
// everybody: a record that is not theirs leaves the same gap in the answer as
// one that is not there.
func (d *door) find(ctx context.Context, r *http.Request, app, task, record, recordType, rev string) (offeredTask, error) {
	var none offeredTask
	theirs, err := d.personsApp(ctx, r, describeInputs{App: app, Record: record, RecordType: recordType})
	if err != nil {
		return none, err
	}
	operation, intent, _ := strings.Cut(task, ".")
	m, opened := d.markNamed(app, operation, intent)
	if opened && m.RequiresRecord && record == "" {
		return none, refuse("invalid_input", "record")
	}
	named := func(t discovery.Task) bool { return t.ID == task }
	at := slices.IndexFunc(theirs.Tasks, named)
	if at < 0 {
		switch {
		case !opened:
			return none, refuse("not_offered")
		case slices.ContainsFunc(theirs.Tasks, func(t discovery.Task) bool { return t.Operation == operation }):
			return none, refuse("stale_offer")
		}
		return none, refuse("not_allowed")
	}
	t := theirs.Tasks[at]
	m, reviewed := d.mark(app, t)
	switch {
	case t.Confirm:
		return none, refuse("needs_confirmation")
	case !reviewed:
		return none, refuse("not_offered")
	case slices.ContainsFunc(theirs.Tasks[at+1:], named):
		// They would differ in what is fixed, and so in what they do.
		return none, refusalOf(ctx, fmt.Errorf("the catalogue of %s has two tasks named %s", app, t.ID))
	}
	o := offeredTask{App: app, Task: t, Mark: m, Record: record, Revision: revision(t, m)}
	if rev != "" && rev != o.Revision {
		return none, refuse("stale_offer")
	}
	return o, nil
}

// markNamed is the mark of a task the person's catalogue may not have: the one
// that names its intent, or else any of its operation.
func (d *door) markNamed(app, operation, intent string) (discovery.Mark, bool) {
	if m, ok := d.mark(app, discovery.Task{Operation: operation, Intent: intent}); ok {
		return m, true
	}
	for _, m := range d.marks {
		if m.App == app && m.Operation == operation {
			return m, true
		}
	}
	return discovery.Mark{}, false
}

// compose is the arguments of an offer's call. The account is the
// connection's, and the record the offer's own. after and inputs are what the
// assistant sent, with numbers as decode reads them.
//
// It refuses what was sent by name: a value the task does not take, one for an
// input the door fills, even if it is the same, one that is missing and one
// that breaks a rule of its input. Any other error is a mistake in what the app
// declared, or in this program, and holds nothing that was sent. It is on no
// log yet: refusalOf puts it there.
func compose(o offeredTask, account, after string, inputs map[string]any) (map[string]any, error) {
	args := map[string]any{}
	own := map[string]bool{} // the inputs that are the assistant's to give
	placed := after == ""    // whether after went into the call
	var wrong []string
	for _, in := range o.Task.Inputs {
		// What the assistant knows the input by, and what it sent for it.
		said, value, sent := in.Name, any(nil), false
		switch in.Source {
		case discovery.Account, discovery.Fixed:
			filled := in.Value
			if in.Source == discovery.Account {
				filled = account
			}
			if filled == nil || filled == "" {
				return nil, fmt.Errorf("%s: there is nothing to fill the input %q with", o.Task.ID, in.Name)
			}
			args[in.Name] = filled
			continue
		case discovery.Record:
			said, value, sent = "record", o.Record, o.Record != ""
		case discovery.Cursor:
			said = "after"
			// The mark says which input takes the marker of a next page.
			if read := o.Mark.Offered.Read; read != nil && read.After == in.Name {
				value, sent, placed = after, after != "", true
			}
		case discovery.Person:
			own[in.Name] = true
			value, sent = inputs[in.Name]
		default:
			return nil, fmt.Errorf("%s: the door cannot fill the input %q from %q", o.Task.ID, in.Name, in.Source)
		}
		if !sent {
			if in.Required {
				wrong = append(wrong, said)
			}
			continue
		}
		fit, err := ruleOf(in)
		if err != nil {
			return nil, fmt.Errorf("%s: the input %q: %w", o.Task.ID, in.Name, err)
		}
		fitted, fits := fit(value)
		if !fits {
			wrong = append(wrong, said)
			continue
		}
		args[in.Name] = fitted
	}
	// Nothing that gets here is left out in silence. Of two values sent under
	// one name, decode has kept the last.
	for name := range inputs {
		if !own[name] {
			wrong = append(wrong, name)
		}
	}
	if o.Record != "" && !o.Mark.RequiresRecord {
		wrong = append(wrong, "record")
	}
	if !placed {
		wrong = append(wrong, "after")
	}
	if len(wrong) > 0 {
		return nil, wrongInputs(wrong)
	}
	return args, nil
}

// ruleOf is how a value sent for an input is held to what the input declares:
// it has to be of the type and within every rule. The rule gives the value as
// the call carries it, and says whether it fits. An error is a declaration the
// door cannot hold a value to, whatever was sent: a type or a rule it does not
// know, or a rule no value of the type can be held to. None is passed over.
func ruleOf(in discovery.Input) (func(value any) (any, bool), error) {
	if each, list := strings.CutPrefix(in.Type, "[]"); list {
		in.Type = each
		fit, err := ruleOf(in)
		return func(value any) (any, bool) {
			sent, ok := value.([]any)
			fitted := make([]any, len(sent))
			for i := 0; ok && i < len(sent); i++ {
				fitted[i], ok = fit(sent[i])
			}
			return fitted, ok
		}, err
	}
	pattern, err := regexp.Compile(in.Pattern)
	if err != nil {
		return nil, err
	}
	// Whether it has a rule for texts, and one for numbers.
	ofText := in.Pattern != "" || in.MaxLength != 0 || in.Format != ""
	ofNumber := in.Minimum != nil || in.Maximum != nil
	var typed func(value any) (any, bool)
	var held bool // whether a value of the type can be held to all of them
	switch in.Type {
	case "string", "enum", "datetime":
		held = !ofNumber && (in.Format == "" || in.Format == "date-time")
		moment := in.Type == "datetime" || in.Format == "date-time"
		typed = func(value any) (any, bool) {
			text, ok := value.(string)
			return text, ok && pattern.MatchString(text) &&
				(in.MaxLength == 0 || utf8.RuneCountInString(text) <= in.MaxLength) &&
				(!moment || new(time.Time).UnmarshalText([]byte(text)) == nil) &&
				// Reading JSON puts U+FFFD in place of a broken character.
				!strings.ContainsRune(text, utf8.RuneError)
		}
	case "bool", "boolean":
		held = !ofText && !ofNumber
		typed = func(value any) (any, bool) {
			yes, ok := value.(bool)
			return yes, ok
		}
	case "int", "integer", "float", "number":
		held = !ofText
		typed = func(value any) (any, bool) {
			sent, _ := value.(json.Number)
			number, ok := exact(sent)
			_, whole := number.(int64)
			return number, ok && (whole || in.Type == "float" || in.Type == "number") &&
				(in.Minimum == nil || compare(number, *in.Minimum) >= 0) &&
				(in.Maximum == nil || compare(number, *in.Maximum) <= 0)
		}
	default:
		return nil, fmt.Errorf("the door does not know the type %q", in.Type)
	}
	if !held {
		return nil, fmt.Errorf("the door cannot hold the type %q to one of the rules declared for it", in.Type)
	}
	// The choices are held to the same, which makes them the values a call
	// carries.
	choices := make([]any, len(in.Choices))
	for i, choice := range in.Choices {
		// A number of the person's answer is a double.
		if number, ok := choice.(float64); ok {
			choice = json.Number(strconv.FormatFloat(number, 'g', -1, 64))
		}
		fitted, ok := typed(choice)
		if !ok {
			return nil, errors.New("one of its choices is no value it can have")
		}
		choices[i] = fitted
	}
	return func(value any) (any, bool) {
		fitted, ok := typed(value)
		return fitted, ok && (len(choices) == 0 || slices.Contains(choices, fitted))
	}, nil
}

// CheckInputs asks ruleOf about every input the person or their assistant gives
// for a task the apps offer, as the loaded operations declare them, and whether
// a record's id and the marker of a next page, which are sent as text, can be
// one there. Its error names each input the door cannot hold a value to, with
// its task. It is for a test of the program that has the apps: a node starts
// without it, and compose fails for each call that gives such an input.
func CheckInputs(engine *memql.MemQLEngine) error {
	var wrong []error
	for _, m := range discovery.Marks() {
		operation, err := engine.Functions().Get(m.Operation)
		if err == nil && operation.BuiltinArgs == nil {
			err = fmt.Errorf("%s.%s: the operation is no builtin", m.Operation, m.Intent)
		}
		if err != nil {
			wrong = append(wrong, err)
			continue
		}
		for _, field := range operation.BuiltinArgs.Fields {
			source := m.Inputs[field.Name]
			if source == discovery.Account || source == discovery.Fixed {
				continue // the door fills it
			}
			_, err := ruleOf(discovery.InputOf(field, source))
			if err == nil && (source == discovery.Record || source == discovery.Cursor) && field.Type != "string" {
				err = fmt.Errorf("the door sends text for it, and it is of the type %q", field.Type)
			}
			if err != nil {
				wrong = append(wrong, fmt.Errorf("%s.%s: the input %q: %w", m.Operation, m.Intent, field.Name, err))
			}
		}
	}
	return errors.Join(wrong...)
}

// exact is a number as a call carries it: a whole one of 64 bits as an int64,
// and any other as a double. It is false for a number that would arrive as
// another one, because it is out of range or has more digits than fit.
func exact(n json.Number) (any, bool) {
	near, err := n.Float64()
	// Nobody writes a number this long, and to read it exactly takes time.
	if err != nil || len(n) > 64 {
		return nil, false
	}
	if near == 0 {
		// Zero, or a number so close to it that a double cannot tell.
		digits, _, _ := strings.Cut(strings.ToLower(n.String()), "e")
		return int64(0), strings.Trim(digits, "-0.") == ""
	}
	sent, ok := new(big.Rat).SetString(n.String())
	if ok && sent.IsInt() && sent.Num().IsInt64() {
		return sent.Num().Int64(), true
	}
	arrives, _ := new(big.Rat).SetString(strconv.FormatFloat(near, 'g', -1, 64))
	return near, ok && arrives.Cmp(sent) == 0
}

// compare orders a number of a call and a declared one as cmp.Compare does. As
// doubles, two large whole numbers can be the same.
func compare(number any, declared float64) int {
	if whole, ok := number.(int64); ok {
		return new(big.Float).SetInt64(whole).Cmp(big.NewFloat(declared))
	}
	near, _ := number.(float64)
	return cmp.Compare(near, declared)
}

// unavailableSeconds is how long to wait before a call the Engine could not
// take is made again.
const unavailableSeconds = 5

// refusalOf is what an error that keeps a tool from its answer comes to, for
// every tool. A call the Engine refused is the door's own refusal, and nothing
// was changed: the status says that, and the code why. Anything else stays the
// failure it is: answer gives it the Engine's reference if there is one, and a
// cause that is on no line of the Engine's goes on the log here. A call it did
// not even send is such a failure, and its error shows no value.
//
// A call whose time was up stays a failure too. It may have made its change,
// and only the tool knows whether there was one to make.
func refusalOf(ctx context.Context, err error) error {
	var own *refusal
	if err == nil || errors.As(err, &own) {
		return err
	}
	var engine *app.QueryRefusal
	if !errors.As(err, &engine) {
		response.Logger(ctx).ErrorContext(ctx, "the door for assistants could not do what was asked", "cause", err)
		return err
	}
	switch engine.Status {
	case http.StatusForbidden:
		switch engine.Code {
		case memql.CodeCapabilityNotHeld, "PermissionDenied":
			return refuse("not_allowed")
		case auth.PersonSessionRequired:
			return refuse("needs_confirmation")
		}
	case http.StatusBadRequest:
		// The door named the operation, and the node knew it when it started.
		// One it does not know now is no mistake of the assistant's.
		if engine.Code != string(memql.ErrorCodeUnknownFunction) {
			return refuse("invalid_input")
		}
	case http.StatusServiceUnavailable:
		return tryAgain(unavailableSeconds)
	}
	return err
}
