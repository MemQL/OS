package campaigns

// unattended_test.go -- the app's own work for an organization, when nobody is
// signed in: what it is shown, what each part of it writes, and on whose record.

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// The app itself sees every organization's rows. Work for one is shown that
// one's alone, and work that names none is shown nothing.
func TestTheAppsOwnWorkIsShownOneOrganizationsRows(t *testing.T) {
	stored := []map[string]any{
		{"id": "v1:campaigns:recipient:r1", "accountId": "v1:accounts:account:self"},
		{"id": "v1:campaigns:recipient:r2", "accountId": "v1:accounts:account:client-b"},
		{"id": "v1:campaigns:recipient:r3", "accountId": ""},
		{"id": "v1:campaigns:recipient:r4"},
	}
	args := map[string]any{"recipientId": "r1"}
	s := NewStore(&fakeEngine{answers: map[string]fakeAnswer{rendered(t, "query recipientById", args): {rows: stored}}})
	reads := map[string]func(context.Context) ([]map[string]any, error){
		"a read":           func(ctx context.Context) ([]map[string]any, error) { return s.rows(ctx, "recipientById", args) },
		"the server's own": func(ctx context.Context) ([]map[string]any, error) { return s.serverRows(ctx, "recipientById", args) },
		"a page of a scan": func(ctx context.Context) ([]map[string]any, error) {
			rows, _, err := s.serverPage(ctx, "recipientById", args, "")
			return rows, err
		},
	}
	work := forOrganization(context.Background(), "links", stepOwner, "v1:accounts:account:self")
	instance, err := asInstance(work, "journeys")
	if err != nil {
		t.Fatal(err)
	}
	for name, read := range reads {
		for _, tc := range []struct {
			who  string
			ctx  context.Context
			want []string
		}{
			{"work for self", work, []string{"r1"}},
			{"work for no organization", forOrganization(context.Background(), "links", stepOwner, ""), nil},
			// The instance's own reads are no organization's, and a person is
			// shown what the engine shows them.
			{"the instance, within work for self", instance, []string{"r1", "r2", "r3", "r4"}},
			{"a person", calledBy(stepOwner, "self"), []string{"r1", "r2", "r3", "r4"}},
		} {
			rows, err := read(tc.ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range rows {
				got = append(got, bare(str(row, "id")))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: %s is shown %v, want %v", name, tc.who, got, tc.want)
			}
		}
	}
}

// Each part of the app's own work writes what it is there for, in the
// organization it is for, and nothing else. A row it makes stays on the record of
// the owner the work names, and a change leaves the owner alone.
func TestThePartsOfTheAppsOwnWorkWriteTheirOwnRowsAlone(t *testing.T) {
	makes := []string{"recordConsentGrant", "recordConsentWithdraw", "addRecipient", "recordNewsletterSignup", "enrollJourneyRecipient",
		"recordCampaignSingleSend", "recordCampaignDelivery", "moveRecipient", "moveJourneyEnrollment"}
	may := map[string][]string{
		"signups":  {"recordConsentGrant", "addRecipient", "recordNewsletterSignup", "restartRecipientMembership"},
		"journeys": {"enrollJourneyRecipient", "recordCampaignSingleSend", "recordCampaignDelivery"},
		"links":    {"recordConsentGrant", "recordConsentWithdraw", "setRecipientSubscription", "confirmRecipientSubscription", "restartRecipientMembership"},
		"moves": {"moveRecipient", "recordNewsletterSignup", "recordConsentGrant", "recordConsentWithdraw", "enrollJourneyRecipient",
			"moveJourneyEnrollment", "confirmRecipientSubscription", "setRecipientSubscription"},
		"invitations": {"recordCampaignSingleSend"},
		"another":     nil,
	}
	declared := declaredMutationArgs(t)
	for part, writes := range may {
		for mutation := range declared {
			listed := slices.Contains(writes, mutation)
			for _, account := range []string{"self", "client-b", ""} {
				for _, owner := range []string{stepOwner, ""} {
					e := &fakeEngine{}
					given := map[string]any{"note": "as given"}
					err := NewStore(e).write(forOrganization(context.Background(), part, owner, "self"), mutation, "x1", account, given)
					written := callsWithPrefix(e, "mutation ")
					if !listed || account != "self" {
						if err == nil || len(written) != 0 {
							t.Errorf("%s made %s in %q: %v", part, mutation, account, err)
						}
						continue
					}
					if err != nil || len(written) != 1 {
						t.Errorf("%s could not make %s: %v", part, mutation, err)
						continue
					}
					want := map[string]any{"note": "as given"}
					if owner != "" && slices.Contains(makes, mutation) {
						want["ownerUserId"] = owner
					}
					if statement := rendered(t, "mutation "+mutation, want); written[0].statement != statement {
						t.Errorf("%s wrote %q, want %q", part, written[0].statement, statement)
					}
					if !maps.Equal(given, map[string]any{"note": "as given"}) {
						t.Errorf("%s changed what it was given to %v", mutation, given)
					}
				}
			}
		}
	}
	for mutation, args := range declared {
		if _, takes := args["ownerUserId"]; takes != slices.Contains(makes, mutation) {
			t.Errorf("%s takes an owner: %v, want %v", mutation, takes, !takes)
		}
	}
	// Work for no organization writes nothing, not even where a row names none.
	e := &fakeEngine{}
	if err := NewStore(e).write(forOrganization(context.Background(), "links", stepOwner, ""), "recordConsentGrant", "x1", "", nil); err == nil || len(callsWithPrefix(e, "mutation ")) != 0 {
		t.Errorf("work for no organization wrote: %v", err)
	}
}

// Whatever ran before it, the app's own work is nobody's: neither a person nor the
// organization of the call it began in is left on it.
func TestTheAppsOwnWorkIsNobodys(t *testing.T) {
	began := auth.ContextWithToken(calledBy("v1:identity:user:someone", "client-b"), &auth.TokenInfo{Subject: "someone"})
	work := forOrganization(began, "signups", "owner-1", "v1:accounts:account:self")
	ac, _ := auth.AccessFromContext(work)
	if ac == nil || ac.UserId != "system:campaigns:signups" || !ac.Synthetic || strings.Contains(auth.ActorFromContext(work), "someone") {
		t.Errorf("it runs as %+v, on the engine's records as %q", ac, auth.ActorFromContext(work))
	}
	if account, _ := auth.CallAccountFromContext(work); account != "self" {
		t.Errorf("it is for %q, want self", account)
	}
	if owner := recordedOwner(work); owner != "owner-1" {
		t.Errorf("its rows are on the record of %q, want owner-1", owner)
	}
	if owner := recordedOwner(calledBy("v1:identity:user:someone", "self")); owner != "v1:identity:user:someone" {
		t.Errorf("a person's rows are on the record of %q, want theirs", owner)
	}
}

// A receipt is found by its owner and its request. One that is there but names
// another owner, or another organization, is not taken for none, or the email
// would go out again.
func TestAReceiptThatNamesAnotherIsNotTakenForNone(t *testing.T) {
	for field, value := range map[string]string{"ownerUserId": "v1:identity:user:owner-2", "accountId": "v1:accounts:account:client-b"} {
		t.Run(field, func(t *testing.T) {
			sw := newSendWorld(t)
			if _, err := sw.step(stepRequest, singleSend{}); err != nil {
				t.Fatal(err)
			}
			sw.e.change("singleSendReceipt", stepReceiptID(stepRequest), func(row map[string]any) { row[field] = value })
			if got, err := sendAs(t, sw.w, stepArgs(stepRequest)); err == nil || !strings.Contains(err.Error(), "names another owner or organization") {
				t.Errorf("the send answered %v, %v", got, err)
			}
			if n := sw.m.postCount(); n != 1 {
				t.Errorf("%d emails went, want the first alone", n)
			}
		})
	}
}
