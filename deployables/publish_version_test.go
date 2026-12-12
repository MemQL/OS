package deployables

import (
	"context"
	"errors"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"testing"
	"time"
)

func TestPublishVersionFencesEachAuthorizedMutationAndRefusesChangedPointers(t *testing.T) {
	args := map[string]any{"packageId": "one", "deployable": "docs", "siteId": "docs", "candidateRef": "blob://sites/docs/va/", "action": "promote"}
	stamp := time.Now().UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	row := map[string]any{"id": "v1:deployables:site:docs", "packageId": "v1:deployables:package:one", "packageDeployableName": "docs", "status": "draft", "createdAt": stamp, "accountId": "self", "candidateRef": args["candidateRef"]}
	for _, phase := range []string{"promote", "activate"} {
		args["action"] = phase
		mutation := "promoteSiteCandidate"
		if phase == "activate" {
			row["bundleRef"] = row["candidateRef"]
			row["candidateRef"] = ""
			mutation = "updateSiteStatus"
		}
		attempted := false
		err := publishVersion(t.Context(), args, row, true, func(ctx context.Context, op string, fields map[string]any) error {
			attempted = true
			if !memql.HasRowVersionFence(ctx, "v1:deployables:site", "docs") || auth.OriginFromContext(ctx).IsInternal() || op != mutation {
				t.Fatal("missing caller-scoped version fence")
			}
			return memql.ErrRowVersionChanged
		})
		if !attempted || !errors.Is(err, memql.ErrRowVersionChanged) {
			t.Fatal("ignored an overlapping site change", err)
		}
	}
	for _, field := range []string{"packageId", "packageDeployableName", "bundleRef", "id"} {
		old := row[field]
		row[field] = "changed"
		if err := publishVersion(t.Context(), args, row, true, nil); err == nil {
			t.Fatalf("changed %s was accepted", field)
		}
		row[field] = old
	}
	if err := publishVersion(t.Context(), args, row, false, nil); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatal("lost publish access was ignored")
	}
}
