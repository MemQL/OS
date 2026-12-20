package store

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/branding"
	_ "github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/machine"
)

// Use the Engine's installed descriptions, including /// blocks and
// @description, with fixed sample grants. Never execute a domain operation.
func TestDocumentedMenus(t *testing.T) {
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, skips, err := memql.LoadUnifiedConceptsWithSkips(logger)
	if err != nil || len(skips) > 0 {
		t.Fatal("embedded DSL", err, len(skips))
	}
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = logger
	if err := e.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	docs := map[string]string{}
	for _, fn := range e.Functions().Snapshot() {
		if fn.Enabled && !fn.ServerOnly {
			docs[fn.Name] = fn.Description
		}
	}
	menus := []struct {
		app   string
		tasks []string
	}{
		{"campaigns", []string{"templatesForAccount:list:template", "audiences:list:audience", "campaignSendingReadiness:check:delivery", "journeys:list:journey", "senderIdentitiesForAccount:list:sender"}},
		{"fleet", []string{"fleetSettings:read:fleet settings", "fleetMachines:list:machine"}},
		{"branding", []string{"brandOutputList:list:brand outputs", "brandKitList:list:brand kit"}},
		{"interface", []string{"interfaceLookRead:read:preferences", "interfaceAppearanceRead:read:account appearance", "interfaceVersionList:list:screen"}},
		{"identity", []string{"currentUser:read:profile", "updateMyPreferences:edit:preferences"}},
	}
	var local *guideMachine
	rounds := 1
	if os.Getenv("MEMQL_GUIDE_MEASURE") == "local" {
		local = localMachine(t)
		rounds = 2
	}
	for round := 1; round <= rounds; round++ {
		for _, menu := range menus {
			app := &discovery.Description{Summary: discovery.Summary{ID: menu.app}}
			var before []string
			for _, s := range menu.tasks {
				parts := strings.Split(s, ":")
				op, intent, sub := parts[0], parts[1], parts[2]
				if docs[op] == "" {
					t.Fatalf("missing public declaration %s", op)
				}
				app.Tasks = append(app.Tasks, discovery.Task{Operation: op, Subject: sub, Intent: intent, Documentation: docs[op]})
				before = append(before, sub)
			}
			answer := discovery.Answer{App: app, Scope: "fixture", Revision: "fixture"}
			offer := makeOffer(answer, "test")
			if offer == nil || !offer.Documented || len(offer.reading) != len(menu.tasks) {
				t.Fatalf("%s documentation drifted", menu.app)
			}
			app.Tasks[0].Documentation = "Unreviewed statement"
			if other := makeOffer(answer, "test"); other != nil && other.Revision == offer.Revision {
				t.Fatal("stale documentation stamp")
			}
			if local == nil {
				continue
			}
			ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
			start := time.Now()
			got, model := local.compare(t, ctx, menu.app, "explain", offer)
			elapsed := time.Since(start)
			stop()
			if got.State != "suggested" || got.Presentation == nil || len(got.Presentation.Groups) != len(before) {
				t.Fatal("no valid presentation", menu.app)
			}
			line, _ := json.Marshal(map[string]any{"app": menu.app, "round": round, "before": before, "suggestion": got.Presentation, "ms": elapsed.Milliseconds(), "tokensIn": model.Usage.InputTokens, "tokensOut": model.Usage.OutputTokens, "model": machine.Recommended})
			t.Logf("DOCUMENT_RESULT %s", line)
		}
	}
}
