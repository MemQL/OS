package measure

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/OS/fleet/machine/modelcall"
)

// The text of a report is what a person reads at the end of a run: the model,
// one row a kind, and each case that did not pass with the first reason.
func TestWriteText_OneRowAKindAndEveryFailureWithItsReason(t *testing.T) {
	s := &standIn{answer: func(req modelcall.ChatRequest) (string, modelcall.Result, error) {
		if req.Messages[1].Content == "q" {
			return `{"order":["a","b"]}`, good(100, 20, 0.5), nil
		}
		return `{"order":["c","a","b"]}`, good(100, 20, 0.5), nil
	}}
	report := run(t, s, []Case{letter("p", "small"), letter("q", "small"), letter("r", "ring")}, Options{Cold: 1, Warm: 2})
	report.Model.Name, report.Model.Parameters, report.Model.Quantization = "small-model:4b", "4.2B", "Q4_K_M"

	var out bytes.Buffer
	if err := WriteText(&out, report); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"small-model:4b", "4.2B", "Q4_K_M",
		"small", "1 of 2", "ring", "1 of 1",
		"q", "c is not in the order",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text has no %q:\n%s", want, text)
		}
	}
}

// The whole report is kept as JSON, and reads back the same: the notes are
// written from it, and another run can be set beside it.
func TestReport_ReadsBackFromItsJSON(t *testing.T) {
	s := &standIn{answer: always(`{"order":["c","a","b"]}`)}
	report := run(t, s, []Case{letter("p", "small")}, Options{Cold: 1, Warm: 1})
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var back Report
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	again, _ := json.Marshal(back)
	if !bytes.Equal(data, again) {
		t.Errorf("the report changed on the way through JSON:\n%s\n%s", data, again)
	}
	if !strings.Contains(string(data), `"tokensPerSecond"`) || !strings.Contains(string(data), `"cold":true`) {
		t.Errorf("the JSON does not name its fields as the notes read them: %s", data)
	}
}
