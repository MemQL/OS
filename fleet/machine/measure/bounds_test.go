package measure

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/fleet/machine/modelcall"
)

func TestRejectAmbiguousValues(t *testing.T) {
	raw := oneCase("x", `"id": "x" => "id": "y", "id": "x"`)
	if _, err := LoadCases(fstest.MapFS{"x.json": {Data: []byte(raw)}}, "."); err == nil {
		t.Error("duplicate case key accepted")
	}
	if err := CheckSchema([]byte(strings.Replace(orderSchema, `"maxItems":3`, `"maxItems":1,"maxItems":3`, 1))); err == nil {
		t.Error("duplicate schema key accepted")
	}
	s := &standIn{answer: always(`{"order":["d"],"order":["c","a","b"]}`)}
	if got := run(t, s, []Case{letter("x", "small")}, Options{Warm: 1}); got.Calls[0].FitsSchema {
		t.Error("duplicate answer key accepted")
	}
}
func TestReportsOverlongOrTruncatedAnswerAsFailure(t *testing.T) {
	for _, s := range []*standIn{
		{answer: always(strings.Repeat(" ", 16385) + `{"order":["a","b","c"]}`)},
		{answer: func(modelcall.ChatRequest) (string, modelcall.Result, error) {
			r := good(2, 3, 1)
			r.FinishReason = modelcall.FinishLength
			return `{"order":["a","b","c"]}`, r, nil
		}},
	} {
		got := run(t, s, []Case{letter("x", "small")}, Options{Warm: 1})
		if got.Calls[0].Refused != "model_failed" || got.Calls[0].Passed {
			t.Error("accepted a partial or oversized answer")
		}
	}
}
