package campaigns

import (
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without the app nobody is told that they lack one of its permissions.
func TestARefusalSaysThatTheAppIsNotThere(t *testing.T) {
	t.Setenv(auth.PlacesEnv, "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	license := licensetest.Names(t)
	for _, err := range []error{errNoPart(setUpPart), alsoSends(errNoSendAuthority)} {
		if err != memql.ErrNotLicensed {
			t.Error("without the app", err)
		}
	}
	license.Change("campaigns")
	license.Change()
	if err := alsoSends(errNoSendAuthority); !errors.Is(err, memql.ErrNotLicensed) || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Error("after it has ended", err)
	}
	license.Change("campaigns")
	for _, err := range []error{errNoPart(setUpPart), alsoSends(errNoSendAuthority)} {
		if _, lacks := err.(forbidden); !lacks {
			t.Error("with it", err)
		}
	}
}
