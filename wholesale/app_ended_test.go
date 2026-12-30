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

// Without the app no applicant is written to, and with it again each is, once.
func TestNoApplicantIsWrittenToWithoutTheApp(t *testing.T) {
	d := newDesk(t)
	license := licensetest.Names(t, "commerce")
	d.applies(theStore, "app-1")
	d.mailPass(1)
	d.applies(theStore, "app-2")
	license.Change()
	d.mailPass(0)
	d.wentAre("without the app", "app-2")
	license.Change("commerce")
	d.mailPass(1)
	d.mailPass(0)
	d.wentAre("with it again", "app-1", "terms1")
	d.wentAre("with it again", "app-2", "terms1")
}

// Without the app the store is not changed, and what the worker did before is recorded.
func TestTheStoreIsNotChangedWithoutTheApp(t *testing.T) {
	s := newStorefront(t)
	license := licensetest.Names(t, "commerce")
	s.applicant("app-1", "ada@example.test", true)
	s.applicant("app-2", "ben@example.test", true)
	s.decides("app-1", "approve")
	s.synced("with the app")
	if _, err := s.worker.Pass(t.Context(), s.shopify); err != nil {
		t.Fatal(err)
	}
	license.Change()
	s.decides("app-2", "approve")
	s.goes("without the app", "ada@example.test")
	s.logIs("without the app", "app-1", "approve", "grantVerified")
	s.logIs("without the app", "app-2", "approve")
	license.Change("commerce")
	s.goes("with it again", "ada@example.test", "ben@example.test")
}

// Whoever chooses the emails hears that the app is not there, and not that they may not.
func TestChoosingTheEmailsSaysThatTheAppIsNotThere(t *testing.T) {
	d := newDesk(t)
	licensetest.Names(t)
	d.conf = nil
	args := map[string]any{"accountId": "self", "siteId": theSite, "storeId": theStore, "senderId": theSender, "termsTemplateId": "t-terms"}
	if _, err := d.p.setEmails(aMember(), args, 0); !errors.Is(err, memql.ErrNotLicensed) || d.conf != nil {
		t.Errorf("%v, and the row is %v", err, d.conf)
	}
}
