package campaigns

// workflow.go -- the operations a journey's step binds for its template,
// campaignJourneyStepWorkflow, by name. Only a step's run binds them, through
// the Engine's workflowhost (advanceEnrollment); the worker declares each, so
// the Engine finds an executor for every builtin of builtins.memql, and a
// direct call of one is refused.

import (
	"github.com/MemQL/Engine/component/automations/workflowhost"
	"github.com/MemQL/Engine/component/memql"
)

// stepOperations are the operations a step binds: the six step builtins.
var stepOperations = []string{
	"campaignJourneyExit", "campaignJourneyComplete", "campaignJourneyAdvance",
	"campaignJourneyWait", "campaignJourneyAwaitConfirmation", "campaignJourneySend",
}

// scopedCapabilities declares every scoped operation: the Engine sees it, and
// it answers a direct call with a refusal, since only a run that binds it can
// do what it does (workflowhost.ScopedCapabilities).
func scopedCapabilities() []memql.IntegrationCapability {
	operations := make(map[string]workflowhost.Operation, len(stepOperations))
	for _, name := range stepOperations {
		operations[name] = nil
	}
	return workflowhost.ScopedCapabilities(operations)
}
