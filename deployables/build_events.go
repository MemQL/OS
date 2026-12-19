package deployables

import (
	"fmt"
	"strings"

	"github.com/MemQL/OS/deployables/packages"
)

// Build tools can echo credentials, environment values and source code.
// Derive a bounded timeline from known event types, never from raw text.
func (v *operationPage) buildEvents(tail string) {
	type event struct {
		line int
		note string
	}
	events := make([]event, 0, 16)
	for i, line := range strings.Split(strings.TrimRight(tail, "\n"), "\n") {
		note := packages.BuildEvent(line)
		if note == "" {
			note = packages.BuildEvent(packages.Diagnostic(line))
		}
		if note == "" {
			continue
		}
		if len(events) == cap(events) {
			copy(events, events[1:])
			events = events[:len(events)-1]
		}
		events = append(events, event{i + 1, note})
	}
	for _, e := range events {
		v.fact(fmt.Sprintf("Line %d of saved output", e.line), e.note)
	}
}

// Show only the requested app's build plan. A multi-app run needs a separate
// placement review before it can be confirmed, even if this app looks safe.
func (v *operationPage) buildReport(site, run map[string]any) bool {
	report, _ := run["report"].(map[string]any)
	plans, _ := report["deployables"].([]any)
	var plan map[string]any
	for _, item := range plans {
		d, _ := item.(map[string]any)
		if siteText(d, "name") != "" && d["name"] == site["packageDeployableName"] && d["kind"] == site["kind"] {
			if plan != nil {
				v.fact("Build settings", "Ambiguous deployment plan")
				return false
			}
			plan = d
		}
	}
	if plan == nil {
		v.fact("Build settings", "No matching plan in this analysis")
		return false
	}
	v.fact("Build plan", map[bool]string{true: "Use prebuilt files", false: "Run package build"}[plan["prebuilt"] == true])
	switch output := siteText(plan, "output"); output {
	case "dist", "out", "public", "build":
		v.fact("Output", output)
	case ".":
		v.fact("Output", "App root")
	case "":
	default:
		v.fact("Output", "Custom directory")
	}
	v.fact("Routes", map[string]string{"fallback": "Application fallback", "not_found": "Return 404"}[siteText(plan, "resolutionTail")])
	v.fact("Analysis", map[bool]string{true: "Ready", false: "Needs attention"}[report["ok"] == true])
	if len(plans) > 1 {
		v.fact("Placement", "Review all apps in the package before staging.")
	}
	return len(plans) == 1 && report["ok"] == true
}
