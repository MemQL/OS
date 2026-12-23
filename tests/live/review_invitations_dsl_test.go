package live

import (
	"slices"
	"strings"
	"testing"
)

// The pass runs on the workbench alone, one at a time across the instance. It
// carries no @sdk, and its handler refuses any caller but the schedule.
func TestReviewInvitationsRunOnTheSchedule(t *testing.T) {
	annotations, body := appDecl(t, "deployables", "automations", "automation inviteReviews")
	if want := []string{`@trigger(schedule="0 */15 15-17 * * *", node="workbench", lease="review-invitations")`, "@mode(single)"}; !slices.Equal(annotations, want) ||
		strings.Join(body, " ") != "pass := builtin reviewsSendInvitations()" {
		t.Errorf("the schedule is %v %q", annotations, body)
	}
	annotations, args := appDecl(t, "deployables", "builtins", "builtin reviewsSendInvitations")
	if !slices.Equal(annotations, []string{`@executor("integration.packages.sendInvitations")`}) || len(args) != 0 {
		t.Errorf("the pass is %v, taking %v", annotations, args)
	}
}
