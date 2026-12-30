package wholesale

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without the app a store's team is told of nothing new. What became of the emails that are out is
// noted all the same. With the app the team is told of what waited, once.
func TestNoTeamIsToldWithoutTheApp(t *testing.T) {
	s := newShop(t)
	license := licensetest.Names(t, "commerce")
	s.applies(theStore, "app-1")
	s.pass()
	s.applies(theStore, "app-2")
	license.Change()
	kept := s.mail.kept("app-1")
	kept.report, kept.reportedAt = "delivered", s.now
	s.passes(time.Hour)
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1"}) || s.notices["app-2"] != nil {
		t.Errorf("without the app told of %v, and app-2 has %v", told, s.notices["app-2"])
	}
	s.stands("app-1", "delivered", "")
	license.Change("commerce")
	s.passes(time.Hour)
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-2"}) {
		t.Errorf("with it again told of %v", told)
	}
}

func TestATeamIsToldWhileNothingIsDecided(t *testing.T) {
	s := newShop(t)
	licensetest.Names(t).Undecided()
	s.applies(theStore, "app-1")
	s.pass()
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1"}) {
		t.Errorf("told of %v", told)
	}
}

// Without the app nobody is told that they lack a right to a store's settings.
func TestAStoresSettingsSayThatTheAppIsNotThere(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	licensetest.Names(t)
	for name, ctx := range map[string]context.Context{
		"a person":        signedIn(theOwner, auth.RoleOwner),
		"a person's work": auth.ContextWithInternalOrigin(auth.ContextWithUserActor(context.Background(), theDeveloper)),
	} {
		f := storeDeclaring(t, sealingDeclaration())
		p := providerOn(f)
		p.capable = func(context.Context, string, string, string) bool { return false }
		args := setUp(theStore, theSite, true)
		args["fields"] = []any{map[string]any{"name": "taxId", "maxLength": int64(20)}}
		if _, err := p.setSettings(ctx, args, 0); !errors.Is(err, memql.ErrNotLicensed) {
			t.Errorf("%s: %v", name, err)
		}
		f.noWrite(t, name)
	}
}
