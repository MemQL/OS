package discoverytest

// ways.go -- whether places decide in a test. They do unless the test says otherwise.

import (
	"context"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// RolesDecide runs a test the way of an instance where MEMQL_PLACES is "off", and so does every
// node that it starts: roles, groups and accounts decide. A test that is about one of these says
// so with it.
func RolesDecide(t *testing.T) {
	t.Helper()
	t.Setenv(auth.PlacesEnv, "off")
	t.Cleanup(auth.SetPlacesDecide(false))
}

// BothWays runs a test where places decide and where roles do. It is for one that says the same
// of both. A Developer and an Admin of the test are Managers where places decide. Without an
// instance of its own its people stand where the role of their call puts them.
func BothWays(t *testing.T, test func(*testing.T)) {
	t.Helper()
	t.Run("where places decide", func(t *testing.T) {
		t.Setenv(auth.PlacesEnv, "on")
		t.Cleanup(auth.SetPlacesDecide(true))
		ByTheirCalls(t)
		test(t)
	})
	t.Run("where roles decide", func(t *testing.T) {
		RolesDecide(t)
		test(t)
	})
}

// Accounts are those that somebody can work in: the instance's own and a client's, and where places
// decide the one organization.
func Accounts() []string {
	if auth.PlacesDecide() {
		return []string{"self"}
	}
	return []string{"self", Client}
}

// AnAccount is the last of Accounts: a client's, and where places decide the one organization.
func AnAccount() string { return Accounts()[len(Accounts())-1] }

// ByTheirCalls lets everybody stand where the role of their call puts them: the Owner, a
// Manager, or a member with nothing ticked.
func ByTheirCalls(t *testing.T) {
	t.Helper()
	before := auth.InstalledStandingSource()
	auth.SetStandingSource(byTheirCalls{})
	t.Cleanup(func() { auth.SetStandingSource(before) })
}

type byTheirCalls struct{}

func (byTheirCalls) StandingOf(ctx context.Context, id string) (auth.Standing, error) {
	return auth.KeepStanding(ctx, id, func(person string) (auth.Standing, error) {
		access, ok := auth.AccessFromContext(ctx)
		if !ok || access == nil || strings.TrimPrefix(access.UserId, "v1:identity:user:") != person {
			return auth.Standing{}, nil
		}
		switch access.Role {
		case auth.RoleOwner:
			return auth.Standing{Place: auth.PlaceOwner}, nil
		case auth.RoleManager, auth.RoleDeveloper, auth.RoleAdmin:
			return auth.Standing{Place: auth.PlaceManager}, nil
		}
		return auth.Standing{Place: auth.PlaceMember}, nil
	})
}
