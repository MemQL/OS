package deployables

import (
	"errors"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

// The sandbox is for the people of the instance. Without the app it is closed to all of them, the
// Owner as well, and with it open again.
func TestTheSandboxClosesWithTheApp(t *testing.T) {
	discoverytest.BothWays(t, testTheSandboxClosesWithTheApp)
}

func testTheSandboxClosesWithTheApp(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "",
		discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: map[string]any{"active": true, "role": auth.RoleOwner}},
		discoverytest.Row{Kind: "v1:identity:authSession", ID: "s1", Fields: map[string]any{"userId": theOwner, "expiresAt": time.Now().Add(time.Hour)}})
	p := &sitePreview{engine: engine, identity: &identity.Store{Engine: engine, Logger: engine.Logger}}
	site, _ := sandboxTargetFor(sandboxRow())
	ask := func() error {
		p.kept = nil // an answer is kept for a moment
		return p.check(t.Context(), verifier.SessionCredential{UserId: theOwner, SessionId: "s1"}, site)
	}
	license := licensetest.Names(t, "deployables")
	if err := ask(); err != nil {
		t.Fatal("with the app", err)
	}
	license.Change("commerce")
	if err := ask(); !errors.Is(err, sandboxDenied) {
		t.Error("without the app", err)
	}
	license.Change("deployables")
	if err := ask(); err != nil {
		t.Error("with the app again", err)
	}
}
