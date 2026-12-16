package measure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/modelcall"
)

// standIn plays the runtime: the client that answers and the housekeeping
// that unloads a model. It keeps what happened, in order.
type standIn struct {
	events []string
	answer func(req modelcall.ChatRequest) (string, modelcall.Result, error)
	block  bool // a call waits for its context to end
}

func (s *standIn) Chat(ctx context.Context, req modelcall.ChatRequest, emit modelcall.Emit) (modelcall.Result, error) {
	last := req.Messages[len(req.Messages)-1].Content
	s.events = append(s.events, "call "+last)
	if s.block {
		<-ctx.Done()
		return modelcall.Result{}, ctx.Err()
	}
	text, res, err := s.answer(req)
	if text != "" {
		if emitErr := emit(text); emitErr != nil {
			return res, emitErr
		}
	}
	return res, err
}

func (s *standIn) Unload(_ context.Context, model string) error {
	s.events = append(s.events, "unload "+model)
	return nil
}

func (s *standIn) Loaded(context.Context, string) (Loaded, bool, error) {
	return Loaded{Bytes: 3 << 30, ContextTokens: 8192, Runner: "stand-in"}, true, nil
}

// good is a runtime's result for a finished call that wrote out tokens in
// seconds seconds.
func good(in, out int64, seconds float64) modelcall.Result {
	return modelcall.Result{
		RuntimeCompleted: true,
		FinishReason:     modelcall.FinishStop,
		Usage:            modelcall.Usage{InputTokens: in, OutputTokens: out, Known: true, Model: "small-model"},
		Times:            modelcall.Times{Output: time.Duration(seconds * float64(time.Second))},
	}
}

// letter is a case whose user message is one letter, so the order of calls
// reads as letters.
func letter(id, kind string) Case {
	return Case{
		Format: 1, ID: id, Kind: kind, Says: "case " + id,
		Request: Request{
			Purpose: "test", Reference: id, Size: "small", Machines: "own", AnswerWithin: 5,
			Messages: []Message{{Role: "system", Text: "order things"}, {Role: "user", Text: id}},
			Schema:   json.RawMessage(orderSchema),
		},
		Judge: JudgeRef{Name: "order"},
	}
}

// judges holds one judge, order: the answer must name a, b and c, and a good
// one begins with c.
var judges = map[string]Judge{
	"order": func(_ json.RawMessage, answer []byte) Verdict {
		var got struct{ Order []string }
		if err := json.Unmarshal(answer, &got); err != nil {
			return Verdict{Problems: []Problem{{Check: "reach", Says: err.Error()}}}
		}
		v := Verdict{Asked: true, Did: len(got.Order) > 0 && got.Order[0] == "c"}
		for _, id := range []string{"a", "b", "c"} {
			if !slices.Contains(got.Order, id) {
				v.Problems = append(v.Problems, Problem{Check: "reach", Says: id + " is not in the order"})
			}
		}
		return v
	},
}

func run(t *testing.T, s *standIn, cases []Case, o Options) Report {
	t.Helper()
	if o.Model == "" {
		o.Model = "small-model"
	}
	r := Runner{Client: s, Runtime: s, Judges: judges}
	report, err := r.Run(context.Background(), cases, o)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return report
}

func always(text string) func(modelcall.ChatRequest) (string, modelcall.Result, error) {
	return func(modelcall.ChatRequest) (string, modelcall.Result, error) { return text, good(100, 20, 0.5), nil }
}

// Cold is the model not loaded: it is unloaded before each cold call, and one
// case of each kind is called that way. Then the warm passes go round every
// case, so that two calls in a row are never the same question.
func TestRun_ColdCallsUnloadFirstAndWarmPassesGoRoundTheCases(t *testing.T) {
	s := &standIn{answer: always(`{"order":["c","a","b"]}`)}
	cases := []Case{letter("p", "small"), letter("q", "small"), letter("r", "ring")}
	report := run(t, s, cases, Options{Cold: 1, Warm: 2})

	want := []string{
		"unload small-model", "call p",
		"unload small-model", "call r",
		"call p", "call q", "call r",
		"call p", "call q", "call r",
	}
	if !slices.Equal(s.events, want) {
		t.Fatalf("events = %q\n  want   %q", s.events, want)
	}
	if len(report.Calls) != 8 {
		t.Fatalf("%d calls in the report, want 8", len(report.Calls))
	}
	if c := report.Calls[0]; !c.Cold || c.Case != "p" || c.Pass != 0 {
		t.Errorf("first call = %+v, want the cold call of p", c)
	}
	if c := report.Calls[7]; c.Cold || c.Case != "r" || c.Pass != 2 {
		t.Errorf("last call = %+v, want the second warm call of r", c)
	}
}

// Two cold calls of a kind take two of its cases, so the report's cold time is
// not one question's.
func TestRun_MoreColdCallsTakeMoreCasesOfTheKind(t *testing.T) {
	s := &standIn{answer: always(`{"order":["c","a","b"]}`)}
	run(t, s, []Case{letter("p", "small"), letter("q", "small")}, Options{Cold: 3, Warm: 0})
	want := []string{"unload small-model", "call p", "unload small-model", "call q", "unload small-model", "call p"}
	if !slices.Equal(s.events, want) {
		t.Fatalf("events = %q\n  want   %q", s.events, want)
	}
}

// What the model is sent: the case's messages and schema as they are,
// temperature 0 said outright, and the window and the longest answer of the
// run.
func TestRun_SendsTheCaseAsItIsWithTemperatureZero(t *testing.T) {
	var sent modelcall.ChatRequest
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		sent = req
		return `{"order":["c","a","b"]}`, good(1, 1, 1), nil
	}}
	run(t, s, []Case{letter("p", "small")}, Options{Warm: 1, ContextTokens: 8192, MaxOutputTokens: 512, Seed: 7})

	if sent.Model != "small-model" || string(sent.Schema) != orderSchema {
		t.Errorf("model %q, schema %s", sent.Model, sent.Schema)
	}
	if len(sent.Messages) != 2 || sent.Messages[0] != (modelcall.Message{Role: "system", Content: "order things"}) {
		t.Errorf("messages = %+v", sent.Messages)
	}
	p := sent.Params
	if !p.TemperatureSet || p.Temperature != 0 || !p.SeedSet || p.Seed != 7 || p.ContextTokens != 8192 || p.MaxOutputTokens != 512 {
		t.Errorf("params = %+v", p)
	}
}

// An answer counts only when the call succeeded, the answer fits the schema
// by this program's own check, and the caller's checks pass. The three are
// told apart in the report.
func TestRun_AnAnswerIsCheckedAgainstTheSchemaAndThenJudged(t *testing.T) {
	answers := map[string]string{
		"good":     `{"order":["c","a","b"]}`,
		"dull":     `{"order":["a","b","c"]}`,
		"short":    `{"order":["c","a"]}`,
		"unfit":    `{"order":["c","a","zebra"]}`,
		"not-json": `the order is c, a, b`,
	}
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		return answers[req.Messages[1].Content], good(100, 20, 0.5), nil
	}}
	var cases []Case
	for _, id := range []string{"good", "dull", "short", "unfit", "not-json"} {
		cases = append(cases, letter(id, "small"))
	}
	report := run(t, s, cases, Options{Warm: 1})

	type outcome struct {
		fits, passed, did bool
		problems          int
	}
	want := map[string]outcome{
		"good":     {fits: true, passed: true, did: true},
		"dull":     {fits: true, passed: true, did: false},
		"short":    {fits: true, passed: false, did: true, problems: 1},
		"unfit":    {},
		"not-json": {},
	}
	for _, c := range report.Calls {
		got := outcome{c.FitsSchema, c.Passed, c.Did, len(c.Problems)}
		if got != want[c.Case] {
			t.Errorf("%s: %+v, want %+v (call %+v)", c.Case, got, want[c.Case], c)
		}
		if c.Error != "" {
			t.Errorf("%s: error %q for a call that did not fail", c.Case, c.Error)
		}
		if c.Answer != answers[c.Case] {
			t.Errorf("%s: answer %q is not what the model wrote", c.Case, c.Answer)
		}
	}
	if c := report.Calls[3]; c.SchemaProblem == "" {
		t.Error("an answer outside the schema carries no word of why")
	}
}

// A call that fails is a result, not the end of the run: the next case is
// still measured.
func TestRun_AFailedCallIsCountedAndTheRunGoesOn(t *testing.T) {
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		if req.Messages[1].Content == "p" {
			return "", modelcall.Result{SchemaInPrompt: true}, errors.New("ollama: the model's answer does not match the requested schema")
		}
		return `{"order":["c","a","b"]}`, good(100, 20, 0.5), nil
	}}
	report := run(t, s, []Case{letter("p", "small"), letter("q", "small")}, Options{Warm: 1})
	if len(report.Calls) != 2 {
		t.Fatalf("%d calls, want 2", len(report.Calls))
	}
	failed, ok := report.Calls[0], report.Calls[1]
	if failed.Passed || failed.Refused != "model_failed" || !strings.Contains(failed.Error, "does not match") || !failed.SchemaInPrompt {
		t.Errorf("failed call = %+v", failed)
	}
	if !ok.Passed || ok.Refused != "" {
		t.Errorf("the call after it = %+v", ok)
	}
}

// A call has the time its case gives it, and no more. One that runs out is
// reported with the word the instance would answer.
func TestRun_ACallOverItsTimeExpires(t *testing.T) {
	s := &standIn{block: true}
	c := letter("p", "small")
	c.Request.AnswerWithin = 1
	started := time.Now()
	report := run(t, s, []Case{c}, Options{Warm: 1})
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("the run took %s; the call was not ended at its limit", took)
	}
	if got := report.Calls[0]; got.Refused != "expired" || got.Passed {
		t.Errorf("call = %+v, want it expired", got)
	}
}

// Tokens a second is the runtime's count over the runtime's own time for
// writing. Without that time there is no figure: one from the clock would
// count the wait for the model to load.
func TestRun_TokensASecondIsTheRuntimesCountOverItsOwnTime(t *testing.T) {
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		if req.Messages[1].Content == "p" {
			return `{"order":["c","a","b"]}`, good(100, 60, 1.5), nil
		}
		res := good(100, 60, 0)
		return `{"order":["c","a","b"]}`, res, nil
	}}
	report := run(t, s, []Case{letter("p", "small"), letter("q", "small")}, Options{Warm: 1})
	if got := report.Calls[0].TokensPerSecond; got != 40 {
		t.Errorf("tokens a second = %v, want 60 tokens over 1.5 s", got)
	}
	if got := report.Calls[1].TokensPerSecond; got != 0 {
		t.Errorf("tokens a second = %v with no time from the runtime, want none", got)
	}
	if c := report.Calls[0]; c.TokensIn != 100 || c.TokensOut != 60 || c.OutputSeconds != 1.5 {
		t.Errorf("counts = %+v", c)
	}
}

// A judge a case names and the run does not have is found before the model
// is called, not after an hour of answers.
func TestRun_RefusesACaseWhoseJudgeItDoesNotHave(t *testing.T) {
	c := letter("p", "small")
	c.Judge.Name = "nobody"
	s := &standIn{answer: always(`{}`)}
	_, err := Runner{Client: s, Runtime: s, Judges: judges}.Run(context.Background(), []Case{c}, Options{Model: "m", Warm: 1})
	if err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Fatalf("error = %v, want one naming the judge", err)
	}
	if len(s.events) != 0 {
		t.Errorf("the model was called: %q", s.events)
	}
}

// The summary of a kind: how many of its cases passed every time, how many
// did what a good answer does, and the middle of the times.
func TestRun_SumsUpEachKind(t *testing.T) {
	seconds := map[string]float64{"p": 1, "q": 2, "r": 9}
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		id := req.Messages[1].Content
		text := `{"order":["c","a","b"]}`
		if id == "q" {
			text = `{"order":["a","b"]}`
		}
		return text, good(100, int64(10*seconds[id]), seconds[id]), nil
	}}
	cases := []Case{letter("p", "small"), letter("q", "small"), letter("r", "ring")}
	report := run(t, s, cases, Options{Cold: 1, Warm: 3})

	if len(report.Kinds) != 2 || report.Kinds[0].Kind != "small" || report.Kinds[1].Kind != "ring" {
		t.Fatalf("kinds = %+v, want small then ring", report.Kinds)
	}
	small, ring := report.Kinds[0], report.Kinds[1]
	if small.Cases != 2 || small.CasesPassed != 1 || small.Asked != 2 || small.Did != 1 {
		t.Errorf("small = %+v, want 1 of 2 passed and 1 of 2 doing what was asked", small)
	}
	if ring.Cases != 1 || ring.CasesPassed != 1 {
		t.Errorf("ring = %+v, want its one case passed", ring)
	}
	if small.Cold.Calls != 1 || small.Warm.Calls != 6 || ring.Cold.Calls != 1 || ring.Warm.Calls != 3 {
		t.Errorf("calls: small cold %d warm %d, ring cold %d warm %d", small.Cold.Calls, small.Warm.Calls, ring.Cold.Calls, ring.Warm.Calls)
	}
	if small.Warm.TokensOut != 15 || ring.Warm.TokensOut != 90 || ring.Warm.TokensPerSecond != 10 {
		t.Errorf("warm: small %+v, ring %+v", small.Warm, ring.Warm)
	}
	if report.Model.Loaded.Bytes != 3<<30 || report.Model.Loaded.Runner != "stand-in" {
		t.Errorf("loaded = %+v, want what the runtime said after the first call", report.Model.Loaded)
	}
}

// A run tells each call as it ends, for whoever is watching a long one.
func TestRun_TellsEachCallAsItEnds(t *testing.T) {
	var told []string
	s := &standIn{answer: always(`{"order":["c","a","b"]}`)}
	run(t, s, []Case{letter("p", "small")}, Options{Warm: 2, Progress: func(c Call) {
		told = append(told, fmt.Sprintf("%s/%d", c.Case, c.Pass))
	}})
	if !slices.Equal(told, []string{"p/1", "p/2"}) {
		t.Errorf("told = %q", told)
	}
}

func TestMiddle(t *testing.T) {
	for _, tc := range []struct {
		in   []float64
		want float64
	}{
		{nil, 0}, {[]float64{4}, 4}, {[]float64{9, 1, 5}, 5}, {[]float64{4, 1, 3, 2}, 2.5},
	} {
		if got := middle(tc.in); got != tc.want {
			t.Errorf("middle(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
