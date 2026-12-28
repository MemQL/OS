package reads

import (
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// A program with the discovery reads and no interface starts: every right that is asked
// for or given there has a permission, and the other way round. Deployables is not
// linked here, or this would say nothing of a program without it.
func TestAProgramWithTheReadsAloneStarts(t *testing.T) {
	if err := discoverytest.Instance(t, auth.RoleOwner, false, "").CheckAppPermissions(); err != nil {
		t.Errorf("it would not start:\n%v", err)
	}
	for _, app := range auth.Permissions() {
		if app.App == "deployables" {
			t.Errorf("%s is linked into this test", app.App)
		}
	}
}
