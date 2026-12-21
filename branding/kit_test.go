package branding

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

func TestAccountKitIdentifiers(t *testing.T) {
	const account = "v1:accounts:account:self"
	for _, s := range []string{"self", account} {
		if got, err := accountID(s); err != nil || got != account {
			t.Fatalf("normalize %q: %q %v", s, got, err)
		}
	}
	for _, bad := range []string{"", "  ", "self ", "v1:accounts:account:", "v1:deployables:site:self", account + ":other", "v1:accounts:account:" + account} {
		if _, err := accountID(bad); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("allowed account %q", bad)
		}
	}
	first := starterKit(account, "Example")
	next := starterKit(account, "Example")
	other := starterKit("v1:accounts:account:other", "Example")
	if first.AccountID != account || first.ID == other.ID || first.ID != next.ID || first.Revision == "" || first.Revision != next.Revision || first.Name != "Example" || first.Status != "active" {
		t.Fatal("starter must be stable, named, and private to its account")
	}
	if err := validateModes(first.Light, first.Dark); err != nil {
		t.Fatal(err)
	}
	if _, err := kitID("v1:deployables:site:wrong"); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatal("accepted foreign concept")
	}
}

func TestKitScopeRequiresActiveMembershipAndTheRightRole(t *testing.T) {
	memberships := []memql.PersonAccount{{AccountID: "self", Role: "developer", Name: "Primary"}, {AccountID: "other", Role: "owner", Name: "Other"}}
	for _, tc := range []struct {
		target    string
		write, ok bool
	}{
		{"self", false, true}, {"self", true, false}, {"other", true, true}, {"other", false, true}, {"third", false, false},
	} {
		_, err := memberAccount(memberships, "v1:accounts:account:"+tc.target, auth.RoleOwner, tc.write)
		if (err == nil) != tc.ok || !tc.ok && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%+v returned %v", tc, err)
		}
	}
}

func TestWriteRequiresTheAuthorizedOperation(t *testing.T) {
	for _, op := range []string{"", "saveBrandKit", "saveBrandDefault"} {
		err := guardWrite(context.Background(), &memql.GuardedWrite{Mutation: op})
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("ungoverned %q write allowed: %v", op, err)
		}
	}
}

func TestBrandingRequiresBothTheStorageRoleAndAccountRole(t *testing.T) {
	for _, tc := range []struct {
		cluster, account string
		write, want      bool
	}{
		{"viewer", "owner", false, false},
		{"admin", "owner", true, false},
		{"developer", "viewer", false, false},
		{"developer", "owner", false, true},
		{"developer", "owner", true, false},
		{"owner", "developer", true, false},
		{"owner", "developer", false, true},
		{"owner", "owner", true, true},
	} {
		accounts := []memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.cluster}, {AccountID: "other", Role: tc.account}}
		_, err := memberAccount(accounts, "v1:accounts:account:other", auth.Role(tc.cluster), tc.write)
		if (err == nil) != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

// With the two owner roles apart, the primary account names its owners by
// them. What the Instance Owner's own role in the organization opens is for
// the capability checks that follow.
func TestBrandingKnowsTheTwoOwnersApart(t *testing.T) {
	for _, tc := range []struct {
		cluster auth.Role
		primary string
		target  string
		write   bool
		want    bool
	}{
		{"owner", "instance-owner", "self", true, true},
		{"owner", "instance-owner", "self", false, true},
		{"owner", "instance-owner", "other", true, true},
		{"developer", "instance-owner", "self", false, false},
		{"user", "organization-owner", "self", false, false},
		{"owner", "organization-owner", "self", false, false},
		{"owner", "organization-owner", "other", false, false},
	} {
		accounts := []memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.primary}, {AccountID: "other", Role: "owner"}}
		_, err := memberAccount(accounts, "v1:accounts:account:"+tc.target, tc.cluster, tc.write)
		if (err == nil) != tc.want || !tc.want && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
