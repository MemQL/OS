package deployables

import (
	"context"
	"errors"
	"os"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/deployables/sites"
)

// Enable separately on the sites and API nodes only after installing schema.sql.
func wireHealth(w *app.Wiring, p *publisher, h *sites.Handler) error {
	if os.Getenv("MEMQL_PUBLIC_REQUEST_HEALTH") != "on" {
		if p != nil {
			p.health = func(context.Context, string, string, string) (map[string]any, error) {
				return map[string]any{"coverage": "Public request reporting is disabled."}, nil
			}
		}
		return nil
	}
	open := w.PluginContext().BunDB
	if open == nil || open() == nil {
		return errors.New("request health requires the instance database")
	}
	store := health.Store{DB: open().DB, Writer: id.NewShortId()}
	if p != nil {
		p.health = store.Read
		return nil
	}
	collector := health.New(store.Save)
	h.Observe = collector.Observe
	return w.AddComponent(collector)
}
