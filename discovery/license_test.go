package discovery

import (
	"errors"
	"strings"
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
	if err := NotPermitted("parcels/see"); err != memql.ErrNotLicensed || NotThere("parcels") != err {
		t.Error("without the app", err)
	}
	license.Change("post")
	if err := NotPermitted("parcels/see"); !errors.Is(err, memql.ErrCapabilityNotHeld) || NotThere("parcels") != nil {
		t.Error("with it", err)
	}
	// It says that nothing was deleted where there was something.
	license.Change()
	if err := NotPermitted("parcels/see"); !errors.Is(err, memql.ErrNotLicensed) || !strings.Contains(err.Error(), "nothing was deleted") || NotThere("parcels") != err {
		t.Error("after it has ended", err)
	}
}
