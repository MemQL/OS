package campaigns

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/automations/workflowhost"
	"github.com/MemQL/Engine/component/memql"
)

// workflow_test.go -- a journey's step chooses what to do through the app's
// @template workflow campaignJourneyStepWorkflow, run by the Engine's
// workflowhost with the step's six operations bound for one run. Every
// automation of the process loads at once, the Engine's own templates beside
// the app's, so the app's tree must load cleanly for both to run.

// stepOperationNames are the six operations a step binds, by name.
var stepOperationNames = []string{
	"campaignJourneyExit", "campaignJourneyComplete", "campaignJourneyAdvance",
	"campaignJourneyWait", "campaignJourneyAwaitConfirmation", "campaignJourneySend",
}

func TestAppTemplateWorkflowRuns(t *testing.T) {
	a, err := workflowhost.Load("campaignJourneyStepWorkflow")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Template || !a.IsEnabled() || a.IsScheduled() || a.IsEventTriggered() {
		t.Errorf("campaignJourneyStepWorkflow is template %v, enabled %v, scheduled %v, event-triggered %v; want an enabled template that nothing starts",
			a.Template, a.IsEnabled(), a.IsScheduled(), a.IsEventTriggered())
	}
	// One tree that failed to load would stop the Engine's own template runs
	// too, such as the one an organization's creation runs.
	if _, err := workflowhost.Load("accountGroupPresentation"); err != nil {
		t.Errorf("the Engine's own template no longer loads beside the app's: %v", err)
	}

	sent := func(advance, skipped bool) map[string]any {
		return map[string]any{"advance": advance, "skipped": skipped}
	}
	for _, tc := range []struct {
		name                     string
		kind, exit, subscription string
		finished, waiting        bool
		send                     map[string]any // what Send answers
		want                     []string
	}{
		{name: "a person who left", kind: "send", exit: "unsubscribed", subscription: "unsubscribed",
			want: []string{"campaignJourneyExit unsubscribed"}},
		{name: "a run past its last step", finished: true, subscription: "subscribed",
			want: []string{"campaignJourneyComplete"}},
		{name: "a wait", kind: "wait", subscription: "subscribed",
			want: []string{"campaignJourneyWait"}},
		{name: "a confirmation of a person who confirmed", kind: "confirm", subscription: "subscribed",
			want: []string{"campaignJourneyAdvance"}},
		{name: "a confirmation still waited for", kind: "confirm", subscription: "pending", waiting: true,
			want: []string{"campaignJourneyExit not confirmed"}},
		{name: "an email to a person who never confirmed", kind: "send", subscription: "pending",
			want: []string{"campaignJourneyExit not confirmed"}},
		{name: "an email that went", kind: "send", subscription: "subscribed", send: sent(true, false),
			want: []string{"campaignJourneySend", "campaignJourneyAdvance"}},
		{name: "an email skipped", kind: "send", subscription: "subscribed", send: sent(false, true),
			want: []string{"campaignJourneySend", "campaignJourneyExit suppressed"}},
		{name: "an email that did not go", kind: "send", subscription: "subscribed", send: sent(false, false),
			want: []string{"campaignJourneySend"}},
		{name: "a confirmation that went", kind: "confirm", subscription: "pending", send: sent(true, false),
			want: []string{"campaignJourneySend", "campaignJourneyAwaitConfirmation"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ran []string
			ops := map[string]workflowhost.Operation{}
			for _, name := range stepOperationNames {
				ops[name] = func(_ context.Context, args map[string]any) (any, error) {
					switch name {
					case "campaignJourneyExit":
						ran = append(ran, fmt.Sprintf("%s %v", name, args["reason"]))
					case "campaignJourneySend":
						ran = append(ran, name)
						if tc.send == nil {
							t.Errorf("Send ran, and this case sends nothing")
						}
						return tc.send, nil
					default:
						ran = append(ran, name)
					}
					return nil, nil
				}
			}
			_, err := workflowhost.Run(context.Background(), "campaignJourneyStepWorkflow", map[string]any{
				"kind": tc.kind, "finished": tc.finished, "exitReason": tc.exit, "subscription": tc.subscription, "waiting": tc.waiting,
			}, workflowhost.Options{Operations: ops})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ran, tc.want) {
				t.Errorf("the workflow ran %v, want %v", ran, tc.want)
			}
		})
	}

	// A pass of the drain retires first and then runs the automations that are
	// on, through the template campaignJourneyDrainWorkflow, and one operation
	// that fails stops no other: the archived r2 is retired after r1 failed,
	// and the active a2 is run after a1 failed.
	drain, err := workflowhost.Load("campaignJourneyDrainWorkflow")
	if err != nil {
		t.Fatal(err)
	}
	if !drain.Template || !drain.IsEnabled() || drain.IsScheduled() || drain.IsEventTriggered() {
		t.Errorf("campaignJourneyDrainWorkflow is template %v, enabled %v, scheduled %v, event-triggered %v; want an enabled template that nothing starts",
			drain.Template, drain.IsEnabled(), drain.IsScheduled(), drain.IsEventTriggered())
	}
	var drained []string
	operation := func(name string, answer any, failing string) workflowhost.Operation {
		return func(_ context.Context, args map[string]any) (any, error) {
			id, _ := args["id"].(string)
			drained = append(drained, strings.TrimSpace(name+" "+id))
			if id != "" && id == failing {
				return nil, fmt.Errorf("%s failed", id)
			}
			return answer, nil
		}
	}
	_, err = workflowhost.Run(context.Background(), "campaignJourneyDrainWorkflow", nil, workflowhost.Options{Operations: map[string]workflowhost.Operation{
		"campaignJourneysToRetire": operation("ToRetire", []string{"r1", "r2"}, ""),
		"campaignRetireJourney":    operation("RetireJourney", nil, "r1"),
		"campaignActiveJourneys":   operation("ActiveJourneys", []string{"a1", "a2"}, ""),
		"campaignRunJourney":       operation("RunJourney", nil, "a1"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ToRetire", "RetireJourney r1", "RetireJourney r2", "ActiveJourneys", "RunJourney a1", "RunJourney a2"}; !slices.Equal(drained, want) {
		t.Errorf("the drain ran %v, want %v", drained, want)
	}
	// The schedule that runs a pass: every 30 seconds, on the workbench, under
	// the lease email-journeys, one pass at a time on its node.
	sweep, err := workflowhost.Load("sweepEmailJourneys")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("*/%d * * * * *", journeySweepEvery/time.Second); sweep.Schedule != want {
		t.Errorf("sweepEmailJourneys is scheduled %q, and journeySweepEvery says %q", sweep.Schedule, want)
	}
	if sweep.Schedule != "*/30 * * * * *" || sweep.ScheduleNode != "workbench" || sweep.ScheduleLease != "email-journeys" || sweep.Mode == nil || sweep.Mode.Kind != "single" {
		t.Errorf("sweepEmailJourneys is scheduled %q on %q under the lease %q in the mode %+v; want */30 * * * * * on workbench under email-journeys, single",
			sweep.Schedule, sweep.ScheduleNode, sweep.ScheduleLease, sweep.Mode)
	}

	// The engine sees each operation, and a direct call of one is refused: only
	// a step's run, or a pass of the drain, binds it.
	capabilities := (&Worker{}).Capabilities()
	for _, name := range append(slices.Clone(stepOperationNames), drainOperationNames...) {
		i := slices.IndexFunc(capabilities, func(c memql.IntegrationCapability) bool { return c.Name == name })
		if i < 0 {
			t.Errorf("the worker declares no %s", name)
			continue
		}
		_, err := capabilities[i].Handler(context.Background(), map[string]any{"reason": "unsubscribed"}, 0)
		if want := name + " requires its authorized workflow scope"; err == nil || err.Error() != want {
			t.Errorf("a direct call of %s answered %v, want %q", name, err, want)
		}
	}
}

// drainOperationNames are the four operations a pass of the drain binds, by
// name.
var drainOperationNames = []string{"campaignJourneysToRetire", "campaignActiveJourneys", "campaignRetireJourney", "campaignRunJourney"}
