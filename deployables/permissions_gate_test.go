package deployables

import (
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// A program with Deployables and what it is built from starts: every right that is asked
// for or given there has a permission, and the other way round. Wholesale is not
// linked here, or this would say nothing of a program without it.
func TestAProgramWithDeployablesAloneStarts(t *testing.T) {
	if err := discoverytest.Instance(t, auth.RoleOwner, false, "").CheckAppPermissions(); err != nil {
		t.Errorf("it would not start:\n%v", err)
	}
	for _, app := range auth.Permissions() {
		if app.App == "wholesale" {
			t.Errorf("%s is linked into this test", app.App)
		}
	}
}
