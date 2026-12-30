package deployables

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

// The sandbox is for the people of the instance. Without the app it is closed to all of them, the
// Owner as well, and with it open again. A license goes with places alone.
func TestTheSandboxClosesWithTheApp(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "",
		discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: map[string]any{"active": true, "role": auth.RoleOwner, "primaryEmail": "owner@example.test"}},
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
	// The person's browser asks for its ticket, and hears why it gets none.
	p.reader, p.names = foundSite(sandboxRow()), foundSite(sandboxRow())
	challenge := sandboxSecret()
	ticket := func() error {
		p.kept = nil
		_, err := p.authorize(signedIn(t, ownersCall(map[string]any{"sid": "s1"}), engine),
			map[string]any{"siteId": sandboxAlias(sandboxHost, challenge), "hostname": sandboxHost, "challenge": challenge}, 0)
		return err
	}
	if err := ticket(); err != nil {
		t.Error("a ticket with the app", err)
	}
	license.Change("commerce")
	if err := ask(); !errors.Is(err, sandboxDenied) {
		t.Error("without the app", err)
	}
	if err := ticket(); !errors.Is(err, memql.ErrNotLicensed) {
		t.Error("a ticket without the app", err)
	}
	outsider, standing := signedIn(t, ownersCall(map[string]any{"sid": "s1"}), engine), auth.InstalledStandingSource()
	auth.SetStandingSource(noPlace{})
	t.Cleanup(func() { auth.SetStandingSource(standing) })
	if _, err := p.authorize(outsider, map[string]any{"challenge": challenge}, 0); !errors.Is(err, memql.ErrNoPlace) {
		t.Error("whoever has no place, without the app", err)
	}
	auth.SetStandingSource(standing)
	license.Change("deployables")
	if err := ask(); err != nil {
		t.Error("with the app again", err)
	}
}

// noPlace is an instance in which nobody has a place.
type noPlace struct{}

func (noPlace) StandingOf(context.Context, string) (auth.Standing, error) {
	return auth.Standing{}, nil
}
