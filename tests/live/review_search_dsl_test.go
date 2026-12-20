package live

import (
	"slices"
	"testing"

	"github.com/MemQL/Engine/core/logger"
)

func TestReviewSearchRedaction(t *testing.T) {
	annotations, args := appDecl(t, "deployables", "builtins", "builtin deployableSection")
	if !slices.Contains(annotations, `@requiresCapability("read", "app:deployables")`) || !slices.Contains(args, "searchKey string") || !logger.ShouldRedact("searchKey") {
		t.Fatal("search must remain a redacted optional argument on the ordinary authorized read")
	}
	_, changes := appDecl(t, "deployables", "builtins", "builtin deployableChange")
	if slices.Contains(changes, "searchKey string") {
		t.Fatal("search forwarded to a change")
	}
}
