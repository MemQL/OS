package pipelines

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/automations"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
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
	discoverytest.BothWays(t, testCredentialCreationRequiresActorAndSupportedHost)
}

func testCredentialCreationRequiresActorAndSupportedHost(t *testing.T) {
	s := &Sources{}
	person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "sample", Role: auth.RoleDeveloper})
	for _, tc := range []struct {
		ctx        context.Context
		host, want string
	}{{context.Background(), "github.com", "requires a signed-in user"}, {person, "example.test", "source_host_unsupported"}} {
		_, err := s.createCredential(tc.ctx, map[string]any{"host": tc.host, "label": "sample", "token": "fixture"}, 0)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("a token for %q: %v, want %q", tc.host, err, tc.want)
		}
	}
}
func TestDirectCredentialRegistrationRefused(t *testing.T) {
	if err := guardCredential(context.Background(), &memql.GuardedWrite{}); err == nil {
		t.Fatal("a direct write registered its own sealed credential")
	}
}

// A stored credential lasts longer than a badge at a shared terminal or a program that
// runs for a person. So neither stores one or takes one back, the person's own included.
// Both are told that the person does it signed in as themselves, before anything is
// written. The person in their own session does both, and so does a command with their
// token.
func TestABadgeAndAProgramNeitherStoreNorTakeBackACredential(t *testing.T) {
	discoverytest.BothWays(t, testABadgeAndAProgramNeitherStoreNorTakeBackACredential)
}

func testABadgeAndAProgramNeitherStoreNorTakeBackACredential(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	for who, claims := range map[string]map[string]any{
		"the person":                        {},
		"a command with the person's token": {"pat_id": "p1"},
		"a badge":                           {"class": "badge", "role_ceiling": "developer"},
		"a program":                         {"class": "app_session"},
	} {
		claims["sub"], claims["role"] = "v1:identity:user:u1", "developer"
		ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), claims), auth.FallbackFromClaims(claims))
		engine := &oneSource{}
		s := &Sources{engine: engine}
		for call, args := range map[string]map[string]any{
			"sourceCredentialCreate": {"host": "github.com", "label": "sample", "token": "fixture"},
			"sourceCredentialRevoke": {"credentialId": "sample"},
		} {
			engine.asked = 0
			i := slices.IndexFunc(s.Capabilities(), func(c memql.IntegrationCapability) bool { return c.Name == call })
			rows, err := s.Capabilities()[i].Handler(ctx, args, 0)
			if claims["class"] != nil {
				if !auth.IsPersonSessionRequired(err) || rows != nil || engine.asked != 0 {
					t.Errorf("%s by %s: %d rows, %v, after %d writes; want its refusal and no write", call, who, len(rows), err, engine.asked)
				}
			} else if err != nil || len(rows) != 1 || engine.asked != 1 {
				t.Errorf("%s by %s: %d rows, %v, after %d writes; want one of each", call, who, len(rows), err, engine.asked)
			}
		}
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
	args := failedRun("example", deploymentFailed, "publish", staged)
	if args["error"].(map[string]any)["scope"] != "publish" {
		t.Fatal("missing failed phase")
	}
	if !reflect.DeepEqual(args["deployables"], staged) {
		t.Fatal("lost a committed site outcome")
	}
}
