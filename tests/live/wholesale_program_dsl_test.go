package live

import (
	"slices"
	"testing"

	"github.com/MemQL/Engine/core/logger"
)

func TestWholesaleProgramContract(t *testing.T) {
	annotations, _ := appDecl(t, "wholesale", "concepts", "concept wholesaleProgramEvent")
	if !slices.Contains(annotations, "@serverWritten") || !slices.Contains(annotations, "@belongsTo(account, stated)") {
		t.Fatal("missing wholesale ownership")
	}
	for file, name := range map[string]string{"queries": "query wholesaleProgramEvent wholesaleProgramEvents", "mutations": "mutation wholesaleProgramEvent appendWholesaleProgramEvent"} {
		a, _ := appDecl(t, "wholesale", file, name)
		if !slices.Contains(a, "@serverOnly") || !slices.Contains(a, "@actor") {
			t.Fatal("program rows must remain server-only")
		}
	}
	flags, fields := appDecl(t, "wholesale", "builtins", "builtin wholesaleUpdateProgram")
	if !slices.Contains(flags, `@requiresCapability("execute", "app:deployables/wholesale")`) {
		t.Fatal("wrong grant")
	}
	_, changes := appDecl(t, "deployables", "builtins", "builtin deployableChange")
	for _, arg := range []string{"versionKey", "documentKey", "evidenceKey"} {
		if !logger.ShouldRedact(arg) || !slices.Contains(fields, arg+" string") || !slices.Contains(changes, arg+" string") {
			t.Fatal("redaction required", arg)
		}
	}
}
