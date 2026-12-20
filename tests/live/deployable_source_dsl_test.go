package live

import (
	"slices"
	"testing"
)

// The generated workflow accepts a saved connection name only. It must
// not turn into a second credential intake or a direct deployment surface.
func TestGeneratedSourceContract(t *testing.T) {
	annotations, fields := appDecl(t, "deployables", "builtins", "builtin deployableSource")
	for _, required := range []string{`@executor("integration.packages.source")`, `@requiresCapability("read", "app:deployables")`, `@args(profile="object")`} {
		if !slices.Contains(annotations, required) {
			t.Fatalf("missing %s", required)
		}
	}
	slices.Sort(fields)
	if !slices.Equal(fields, []string{"accountId string!", "connection string", "packageId string", "repoRef string", "repoUrl string", "revision string"}) {
		t.Fatal("unexpected registration input contract")
	}
	flags, _ := appDecl(t, "pipelines", "queries", "query sourceCredential sourceRegistrationConnections")
	for _, flag := range []string{"@actor", "@cache(0)", "@serverOnly"} {
		if !slices.Contains(flags, flag) {
			t.Fatalf("saved connection read must use %s", flag)
		}
	}
}
