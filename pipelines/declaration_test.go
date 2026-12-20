package pipelines

import (
	"strings"
	"testing"
	"time"
)

func TestInspectDeclaration(t *testing.T) {
	version := strings.Repeat("b", 40)
	first := map[string]any{"name": "first", "steps": []any{map[string]any{}}}
	step := map[string]any{"timeout": "2m"}
	second := map[string]any{"name": "second", "needs": []any{"first"}, "steps": []any{step}}
	spec := map[string]any{"stages": []any{first, second}}
	manifest := map[string]any{"pipeline": spec}
	report := map[string]any{"manifest": manifest, "sourceVersion": version}
	run := map[string]any{"report": report, "sourceVersion": version}
	out, err := InspectDeclaration(run)
	if err != nil || out.Revision != version || len(out.Stages) != 2 || out.Steps != 2 || out.Stages[0].Timeouts[0] != 0 || out.Stages[1].Timeouts[0] != 2*time.Minute || out.Stages[1].Requires[0] != 1 {
		t.Fatal("wrong pipeline outline", err)
	}
	for _, m := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{report, "sourceVersion", strings.Repeat("c", 40)}, {run, "sourceVersion", "other"}, {spec, "stages", []any{}}, {spec, "stages", []any{"other"}},
		{second, "name", "first"}, {second, "needs", []any{"missing"}}, {second, "needs", []any{"first", "first"}}, {first, "needs", []any{"second"}},
		{second, "steps", []any{nil}}, {second, "steps", "bad"}, {second, "needs", make([]any, 65)}, {second, "name", strings.Repeat("a", 500)},
		{step, "timeout", "bad"}, {step, "timeout", "61.5s"}, {step, "timeout", "7h"}, {step, "timeout", "1s"}, {step, "timeout", 5},
	} {
		old, ok := m.row[m.key]
		m.row[m.key] = m.value
		if out, err := InspectDeclaration(run); err == nil || len(out.Stages) != 0 {
			t.Errorf("accepted invalid %s", m.key)
		}
		if ok {
			m.row[m.key] = old
		} else {
			delete(m.row, m.key)
		}
	}
	delete(manifest, "pipeline")
	if _, err := InspectDeclaration(run); err != ErrNoPipeline {
		t.Fatal("expected a missing declaration")
	}
	delete(report, "manifest")
	if _, err := InspectDeclaration(run); err != ErrNoAnalysis {
		t.Fatal("expected a missing manifest")
	}
}
