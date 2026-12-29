package people

import (
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery/discoverytest"
)

// Who came over is for the Owner alone, in their own session and where places decide. The live test
// of an instance from the version before asks who they are.
func TestOnlyTheOwnerIsToldWhoCameOver(t *testing.T) {
	refused := func(t *testing.T, who string, err error) {
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", who, err)
		}
	}
	for _, role := range []auth.Role{auth.RoleDeveloper, auth.RoleMember} {
		s := inCompany(role)
		p, _ := company(t, s)
		_, err := p.run(discoverytest.CallIn(s.role, "self", nil), firstLook, nil)
		refused(t, s.name, err)
	}
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s)
	_, err := p.run(s.assistant(), firstLook, nil)
	refused(t, "the Owner's assistant", err)
	_, err = p.run(discoverytest.CallIn(s.role, "self", map[string]any{"class": "badge"}), firstLook, nil)
	refused(t, "the Owner's badge", err)
	own := discoverytest.CallIn(s.role, "self", nil)
	if _, err = p.run(own, firstLook, map[string]any{"id": "mo"}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("with an input: %v", err)
	}
	// Without an answer of the database the Owner is told to try again, and not that there is nobody.
	if _, err = p.run(own, firstLook, nil); !errors.As(err, new(*verifier.StandingUnavailableError)) {
		t.Errorf("without a database: %v", err)
	}
	discoverytest.RolesDecide(t)
	_, err = p.run(own, firstLook, nil)
	refused(t, "the Owner where roles decide", err)
}
