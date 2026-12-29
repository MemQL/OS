package branding

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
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
	discoverytest.BothWays(t, testKitScopeRequiresActiveMembershipAndTheRightRole)
}

func testKitScopeRequiresActiveMembershipAndTheRightRole(t *testing.T) {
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
	discoverytest.BothWays(t, testBrandingRequiresBothTheStorageRoleAndAccountRole)
}

func testBrandingRequiresBothTheStorageRoleAndAccountRole(t *testing.T) {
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
// them, with the cluster role each has beside. That role decides here, as it
// does for everybody else; what a person's role in the organization opens is
// for the capability checks that follow.
func TestBrandingKnowsTheTwoOwnersApart(t *testing.T) {
	discoverytest.BothWays(t, testBrandingKnowsTheTwoOwnersApart)
}

func testBrandingKnowsTheTwoOwnersApart(t *testing.T) {
	for _, tc := range []struct {
		session auth.Role
		primary string
		cluster auth.Role
		target  string
		write   bool
		want    bool
	}{
		{"owner", "instance-owner", "owner", "self", true, true},
		{"owner", "instance-owner", "owner", "self", false, true},
		{"owner", "instance-owner", "owner", "other", true, true},
		{"developer", "instance-owner", "owner", "self", false, false},
		{"developer", "organization-owner", "developer", "self", false, true},
		{"developer", "organization-owner", "developer", "self", true, false},
		{"developer", "organization-owner", "developer", "other", false, true},
		{"admin", "organization-owner", "admin", "self", false, false},
		{"viewer", "organization-owner", "viewer", "self", false, false},
		{"owner", "organization-owner", "viewer", "self", false, false},
		{"owner", "organization-owner", "viewer", "other", false, false},
	} {
		accounts := []memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.primary, ClusterRole: tc.cluster}, {AccountID: "other", Role: "owner"}}
		_, err := memberAccount(accounts, "v1:accounts:account:"+tc.target, tc.session, tc.write)
		if (err == nil) != tc.want || !tc.want && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
