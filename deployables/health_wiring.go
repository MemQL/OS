package deployables

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/internal/nodedb"
)

// Enable separately on the sites and API nodes only after installing schema.sql.
func wireHealth(w *app.Wiring, p *publisher, h *sites.Handler) error {
	if os.Getenv("MEMQL_PUBLIC_REQUEST_HEALTH") != "on" {
		if p != nil {
			p.health = func(context.Context, string, string, string, string) (map[string]any, error) {
				return map[string]any{"coverage": "Public request reporting is disabled."}, nil
			}
		}
		return nil
	}
	db := nodedb.Of(w.PluginContext().BunDB)
	if db == nil {
		return errors.New("request health requires the instance database")
	}
	store := health.Store{DB: db, Writer: id.NewShortId()}
	if p != nil {
		if os.Getenv("MEMQL_CONSENTED_AUDIENCE") == "on" {
			p.overview = store.ReadOverview
		}
		p.health = func(ctx context.Context, account, site, metric, after string) (map[string]any, error) {
			if archived, ok := strings.CutPrefix(metric, "history-"); ok {
				if after != "" {
					return nil, errors.New("unexpected history continuation")
				}
				return store.ReadHistory(ctx, account, site, archived)
			}
			if health.AudienceMetric(metric) {
				if os.Getenv("MEMQL_CONSENTED_AUDIENCE") != "on" {
					return map[string]any{"coverage": "Visitor analytics are off. Request health is available."}, nil
				}
				return store.ReadAudiencePage(ctx, account, site, metric, after)
			}
			if after != "" {
				return nil, errors.New("unexpected page continuation")
			}
			return store.Read(ctx, account, site, metric)
		}
		return nil
	}
	dir := os.Getenv("MEMQL_FILE_STORAGE_DIR")
	collector, err := health.Durable(filepath.Join(dir, "request-health"), store.Writer, func(ctx context.Context, writer string, k health.Key, h health.Hour) error {
		s := store
		s.Writer = writer
		return s.Save(ctx, k, h)
	})
	if err != nil {
		return err
	}
	if os.Getenv("MEMQL_CONSENTED_AUDIENCE") == "on" {
		if err := store.TrustCountryProxies(os.Getenv("MEMQL_AUDIENCE_COUNTRY_PROXIES")); err != nil {
			return err
		}
		h.Audience = store.CollectAudience
	}
	h.Observe = collector.ObserveClassified
	return w.AddComponent(collector)
}
