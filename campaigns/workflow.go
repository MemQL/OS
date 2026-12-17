package campaigns

// workflow.go -- the operations the app's templates bind, by name: a journey's
// step binds six for campaignJourneyStepWorkflow (advanceEnrollment), and a
// pass of the drain four for campaignJourneyDrainWorkflow (drainJourneys).
// Only a step's run or a pass binds them, through the Engine's workflowhost;
// the worker declares each, so the Engine finds an executor for every builtin
// of builtins.memql, and a direct call of one is refused.

import (
	"github.com/MemQL/Engine/component/automations/workflowhost"
	"github.com/MemQL/Engine/component/memql"
)

// stepOperations are the operations a step binds: the six step builtins.
var stepOperations = []string{
	"campaignJourneyExit", "campaignJourneyComplete", "campaignJourneyAdvance",
	"campaignJourneyWait", "campaignJourneyAwaitConfirmation", "campaignJourneySend",
}

// drainOperations are the operations a pass of the drain binds: the four drain
// builtins.
var drainOperations = []string{"campaignJourneysToRetire", "campaignActiveJourneys", "campaignRetireJourney", "campaignRunJourney"}

// scopedCapabilities declares every scoped operation: the Engine sees it, and
// it answers a direct call with a refusal, since only a run that binds it can
// do what it does (workflowhost.ScopedCapabilities).
func scopedCapabilities() []memql.IntegrationCapability {
	operations := make(map[string]workflowhost.Operation, len(stepOperations)+len(drainOperations))
	for _, names := range [][]string{stepOperations, drainOperations} {
		for _, name := range names {
			operations[name] = nil
		}
	}
	return workflowhost.ScopedCapabilities(operations)
}
