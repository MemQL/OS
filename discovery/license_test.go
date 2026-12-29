package discovery

import (
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/licensetest"
)

// Of an app that the instance does not have nobody is told that they lack its permission.
func TestWhatIsNotThereIsNoQuestionOfPermission(t *testing.T) {
	auth.RegisterPermissions("parcels", auth.Licensed, auth.Permission{ID: "see", Says: "See parcels", For: auth.ForTeam, Money: auth.NotMoney,
		Opens: []auth.VerbResource{{Verb: "read", Resource: "app:parcels"}}})
	auth.RegisterBundle("post", "parcels")
	t.Cleanup(func() { auth.UnregisterPermissions("parcels"); auth.UnregisterBundle("post") })
	if err := NotPermitted("parcels/see"); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Error("without a licensor", err)
	}
	license := licensetest.Names(t)
	if err := NotPermitted("parcels/see"); err != memql.ErrNotLicensed {
		t.Error("without the app", err)
	}
	license.Change("post")
	if err := NotPermitted("parcels/see"); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Error("with it", err)
	}
}
