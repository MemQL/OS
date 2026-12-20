package pipelines

import (
	"errors"
	"time"
)

var ErrNoAnalysis = errors.New("package attempt has no saved manifest")

// Declaration describes a saved plan only. It conveys no run status or
// assertion that an operator can execute it. Numbers are one-based.
type Declaration struct {
	Revision string
	Steps    int
	Stages   []DeclaredStage
}

type DeclaredStage struct {
	Requires []int
	Timeouts []time.Duration // One per step. Zero means no explicit timeout.
}

// InspectDeclaration reads only structural metadata. Never load a command,
// image, log or private operator record to construct the tracking view.
func InspectDeclaration(run map[string]any) (Declaration, error) {
	report, _ := run["report"].(map[string]any)
	manifest, _ := report["manifest"].(map[string]any)
	if manifest == nil {
		return Declaration{}, ErrNoAnalysis
	}
	version := value(run, "sourceVersion")
	if version != value(report, "sourceVersion") || version != "" && !commitSHA.MatchString(version) {
		return Declaration{}, invalidPipeline
	}
	if _, ok := manifest["pipeline"]; !ok {
		return Declaration{}, ErrNoPipeline
	}
	spec, _ := manifest["pipeline"].(map[string]any)
	stages, _ := spec["stages"].([]any)
	// Standalone jobs have at most 64 steps. Cap both axes and the
	// dependency lists independently before iterating untrusted input.
	const limit = 64
	if len(stages) == 0 || len(stages) > limit {
		return Declaration{}, invalidPipeline
	}
	out := Declaration{Revision: version}
	earlier := map[string]int{}
	for _, item := range stages {
		stage, _ := item.(map[string]any)
		name := value(stage, "name")
		steps, _ := stage["steps"].([]any)
		if len(name) > 40 || !pipelineName.MatchString(name) || earlier[name] != 0 || len(steps) == 0 || len(steps) > limit-out.Steps {
			return Declaration{}, invalidPipeline
		}
		var part DeclaredStage
		if raw, present := stage["needs"]; present {
			needs, ok := raw.([]any)
			if !ok || len(needs) > len(earlier) {
				return Declaration{}, invalidPipeline
			}
			seen := map[int]bool{}
			for _, entry := range needs {
				key, _ := entry.(string)
				if len(key) > 40 {
					return Declaration{}, invalidPipeline
				}
				n := earlier[key]
				if n == 0 || seen[n] {
					return Declaration{}, invalidPipeline
				}
				seen[n] = true
				part.Requires = append(part.Requires, n)
			}
		}
		for _, raw := range steps {
			step, _ := raw.(map[string]any)
			if step == nil {
				return Declaration{}, invalidPipeline
			}
			var timeout time.Duration
			if input, present := step["timeout"]; present {
				text, _ := input.(string)
				if len(text) > 32 {
					return Declaration{}, invalidPipeline
				}
				d, err := time.ParseDuration(text)
				if err != nil || d < time.Minute || d > 6*time.Hour || d%time.Second != 0 {
					return Declaration{}, invalidPipeline
				}
				timeout = d
			}
			part.Timeouts = append(part.Timeouts, timeout)
		}
		out.Steps += len(steps)
		out.Stages = append(out.Stages, part)
		earlier[name] = len(out.Stages)
	}
	return out, nil
}
