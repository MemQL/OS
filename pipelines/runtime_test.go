package pipelines

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/automations"
	"github.com/MemQL/Engine/component/memql"
)

// Only the schedule polls. Everybody else is refused before a source is looked
// at, the owner with internal origin and a system actor from outside too.
func TestPollRequiresTrustedOriginBeforeLookingAtSources(t *testing.T) {
	t.Setenv("MEMQL_HOSTED_PIPELINE_DELIVERY", "")
	owner := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "u1", Role: auth.RoleOwner})
	system := auth.ContextWithSystemActor(context.Background(), "source-poll")
	for who, tc := range map[string]struct {
		ctx  context.Context
		want error
	}{
		"nobody":                         {context.Background(), memql.ErrCapabilityNotHeld},
		"the owner":                      {owner, memql.ErrCapabilityNotHeld},
		"the owner with internal origin": {auth.ContextWithInternalOrigin(owner), memql.ErrCapabilityNotHeld},
		"a system actor from outside":    {system, memql.ErrCapabilityNotHeld},
		"the schedule":                   {auth.ContextWithInternalOrigin(system), nil},
	} {
		engine := &oneSource{}
		_, err := (&Sources{engine: engine, logger: slog.New(slog.DiscardHandler)}).poll(tc.ctx, nil, 0)
		if !errors.Is(err, tc.want) || (engine.asked == 0) != (tc.want != nil) {
			t.Errorf("%s: %v, after %d reads, want %v", who, err, engine.asked, tc.want)
		}
	}
}

func TestCredentialCreationRequiresActorAndSupportedHost(t *testing.T) {
	s := &Sources{}
	for _, tc := range []struct {
		ctx  context.Context
		host string
	}{{context.Background(), "github.com"}, {auth.ContextWithUserActor(context.Background(), "sample"), "example.test"}} {
		if _, err := s.createCredential(tc.ctx, map[string]any{"host": tc.host, "label": "sample", "token": "fixture"}, 0); err == nil {
			t.Fatalf("accepted %q", tc.host)
		}
	}
}
func TestDirectCredentialRegistrationRefused(t *testing.T) {
	if err := guardCredential(context.Background(), &memql.GuardedWrite{}); err == nil {
		t.Fatal("a direct write registered its own sealed credential")
	}
}

func TestLatestApprovalCannotFallBackPastMissingReport(t *testing.T) {
	old := map[string]any{"status": "succeeded", "report": map[string]any{"ok": true, "name": "old"}}
	newer := map[string]any{"status": "succeeded"}
	if got := latestApproval([]map[string]any{newer, old}, nil); got != nil {
		t.Fatal("trusted an older approval")
	}
	if got := latestApproval([]map[string]any{{"status": "failed"}, old}, nil); got == nil || got.Name != "old" {
		t.Fatal("lost most recent completed approval")
	}
}

func TestWorkbenchHasTheLeasedRepositorySchedule(t *testing.T) {
	defs, err := automations.NewLoader(automations.LoaderOptions{Logger: slog.New(slog.DiscardHandler)}).LoadFromUnifiedTree()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range defs {
		if a.Name != "pollPackageUpstreams" {
			continue
		}
		if a.Schedule != "0 */10 * * * *" || a.ScheduleNode != "workbench" || a.ScheduleLease != "package-poll" || len(a.Steps) != 1 {
			t.Fatalf("invalid source poll registration: %v %s %s %d", a.Schedule, a.ScheduleNode, a.ScheduleLease, len(a.Steps))
		}
		return
	}
	t.Fatal("source poll missing from engine schedule")
}

func TestPartialDeploymentIsNotAnApprovalToPublishEveryTarget(t *testing.T) {
	row := map[string]any{"status": "succeeded", "report": map[string]any{"ok": true, "deployables": []any{map[string]any{"name": "first"}, map[string]any{"name": "second"}}}, "deployables": []any{map[string]any{"name": "first"}, map[string]any{"name": "second", "refusal": map[string]any{"code": "skipped"}}}}
	if latestApproval([]map[string]any{row}, nil) != nil {
		t.Fatal("a skipped target inherited permission to publish")
	}
}

func TestDeploymentDenialUsesTheTypedPublicRefusal(t *testing.T) {
	s := &Sources{capable: func(context.Context, string, string, string) bool { return false }}
	err := s.deployAccess(context.Background(), map[string]any{"accountId": "self"})
	if !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("missing typed permission denial: %v", err)
	}
}

func TestFailedRunRetainsAlreadyStagedSites(t *testing.T) {
	staged := []map[string]any{{"name": "first", "candidateRef": "ref-first"}}
	args := failedRun("example", staged, "publish")
	if args["error"].(map[string]any)["scope"] != "publish" {
		t.Fatal("missing failed phase")
	}
	if !reflect.DeepEqual(args["deployables"], staged) {
		t.Fatal("lost a committed site outcome")
	}
}
