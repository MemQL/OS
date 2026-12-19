package fleet

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/queue"
)

// StandIn is the plug-in factory for an explicitly assembled local test.
// It is never registered by init or linked from the production node. The
// authenticated identity resolver and membership lookup belong to the host.
func StandIn(q *queue.Queue, actor func(context.Context) queue.Actor) memql.PluginFactory {
	return func(memql.PluginContext) (memql.IntegrationProvider, error) {
		if q == nil || actor == nil {
			return nil, errors.New("missing stand-in queue or caller resolver")
		}
		return New(q, actor), nil
	}
}
func (*Service) IntegrationName() string                     { return "fleet" }
func (*Service) Capabilities() []memql.IntegrationCapability { return nil }
