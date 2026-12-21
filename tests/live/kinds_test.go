package live

// kinds_test.go -- the kinds of object the apps declare beside their tasks
// hold to the declarations the engine installs from the apps' own DSL:
// each task a kind names is one its app binds, its title and state are
// outputs of its read, its state's values are the ones its declaration
// allows, in their order, and each fact is a read without side effects. The
// live discovery test holds the installed node to the same rules.

import (
	"io"
	"log/slog"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/branding"
	_ "github.com/MemQL/OS/campaigns"
	_ "github.com/MemQL/OS/commerceapp"
	_ "github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery"
	_ "github.com/MemQL/OS/email"
	_ "github.com/MemQL/OS/fleet"
	_ "github.com/MemQL/OS/interface/store"
	_ "github.com/MemQL/OS/pipelines"
	_ "github.com/MemQL/OS/wholesale"
)

func TestKindsHoldToTheEmbeddedDeclarations(t *testing.T) {
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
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
	for _, problem := range discovery.CheckKinds(e) {
		t.Error(problem)
	}
}
