package campaigns

import (
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// Campaigns is licensed, and each of its rights has one permission, in plain
// words. None is money, and each but the first needs the first.
func TestCampaignsSaysItsPermissions(t *testing.T) {
	for _, want := range []struct {
		id, says       string
		who            auth.PermissionFor
		needs          string
		verb, resource string
	}{
		{"see", "See newsletters and results", auth.ForTeam, "", "read", "app:campaigns"},
		{"people", "See who gets them", auth.ForTeam, "see", "read", "app:campaigns/people"},
		{"write", "Write and edit", auth.ForTeam, "see", "execute", "app:campaigns/write"},
		{"send", "Send, and switch series on or off", auth.ForTeam, "see", "execute", "app:campaigns/send"},
		{"set-up", "Set up sending", auth.ForTeam, "see", "execute", "app:campaigns/set-up"},
		{"link-key", "The key for links in emails", auth.ForOwnerAndManager, "see", "execute", "app:campaigns/link-key"},
	} {
		app, p, ok := auth.PermissionThatOpens(want.verb, want.resource)
		if !ok || app != "campaigns" || p.ID != want.id || p.Says != want.says || p.For != want.who || p.Money != auth.NotMoney || p.Needs != want.needs || len(p.Opens) != 1 {
			t.Errorf("%s %s is opened by %s %+v, want %+v", want.verb, want.resource, app, p, want)
		}
	}
	for _, app := range auth.Permissions() {
		if app.App == "campaigns" && (app.Offer != auth.Licensed || len(app.Permissions) != 6) {
			t.Errorf("campaigns declares %+v, want six permissions of a licensed app", app)
		}
	}
	if app, _, ok := auth.PermissionThatOpens("execute", "app:campaigns/manage"); ok {
		t.Errorf("%s opens the right there is no more", app)
	}
}
