package campaigns

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// referenceRows answers the guard's reference reads from the rows it holds,
// keyed by "<query> <bare argument>", and records each read it is asked for.
type referenceRows struct {
	rows  map[string]map[string]any
	asked []string
}

func (r *referenceRows) read(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
	if len(args) != 1 {
		return nil, errors.New("a reference read takes one argument")
	}
	var id string
	for _, v := range args {
		id, _ = v.(string)
	}
	key := op + " " + bare(id)
	r.asked = append(r.asked, key)
	if row, ok := r.rows[key]; ok {
		return []map[string]any{maps.Clone(row)}, nil
	}
	return nil, nil
}

// TestOnlyCampaignsWritesItsRows: a campaigns row is written only by
// campaigns' own code, with internal origin and a permit for that mutation, row
// and account; it stays in its account; an owner-made row asks for its
// part there; the suppression list is the instance's alone; and every row it
// names is read, in the same account, unless an optional one is left empty.
func TestOnlyCampaignsWritesItsRows(t *testing.T) {
	discoverytest.BothWays(t, testOnlyCampaignsWritesItsRows)
}

func testOnlyCampaignsWritesItsRows(t *testing.T) {
	const (
		self    = "v1:accounts:account:self"
		clientB = "v1:accounts:account:client-b"
	)
	in := func(account string, fields map[string]any) map[string]any {
		row := map[string]any{}
		maps.Copy(row, fields)
		row["accountId"] = account
		return row
	}
	stored := map[string]map[string]any{
		"audienceById a-1":         {"id": "v1:campaigns:audience:a-1", "accountId": self},
		"audienceById a-2":         {"id": "v1:campaigns:audience:a-2", "accountId": clientB},
		"audienceById a-3":         {"id": "v1:campaigns:audience:a-3", "accountId": self},
		"recipientById r-1":        {"id": "v1:campaigns:recipient:r-1", "accountId": self},
		"recipientById r-2":        {"id": "v1:campaigns:recipient:r-2", "accountId": clientB},
		"templateById t-1":         {"id": "v1:campaigns:template:t-1", "accountId": "self"},
		"templateById t-2":         {"id": "v1:campaigns:template:t-2", "accountId": "client-b"},
		"senderIdentityById s-1":   {"id": "v1:campaigns:senderIdentity:s-1", "accountId": self},
		"siteById site-1":          {"id": "v1:deployables:site:site-1", "accountId": self},
		"siteById site-2":          {"id": "v1:deployables:site:site-2", "accountId": clientB},
		"newsletterForSite site-1": {"id": "v1:campaigns:newsletterBinding:n-1", "accountId": self},
		"journeyById j-1":          {"id": "v1:campaigns:journey:j-1", "accountId": self},
	}
	holds := func(parts ...string) func(string, string) bool {
		return func(_, resource string) bool { return slices.Contains(parts, resource) }
	}
	audience := guarded{
		Concept: "v1:campaigns:audience", Mutation: "createAudience", ID: "v1:campaigns:audience:a-1",
		Row:       in(self, map[string]any{"name": "Readers"}),
		Permit:    permit{mutation: "createAudience", id: "a-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(writePart),
	}
	recipient := guarded{
		Concept: "v1:campaigns:recipient", Mutation: "addRecipient", ID: "r-1",
		Row:       in(self, map[string]any{"audienceId": "a-1", "email": "reader@example.test"}),
		Permit:    permit{mutation: "addRecipient", id: "r-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	suppression := guarded{
		Concept: "v1:campaigns:suppression", Mutation: "recordOrganizationSuppression", ID: "sup-1",
		Row:       in(self, map[string]any{"emailDigest": "d", "reason": "unsubscribed"}),
		Permit:    permit{mutation: "recordOrganizationSuppression", id: "sup-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	delivery := guarded{
		Concept: "v1:campaigns:delivery", Mutation: "recordCampaignDelivery", ID: "d-1",
		Row:       in(self, map[string]any{"recipientId": "r-1", "templateId": "", "senderIdentityId": ""}),
		Permit:    permit{mutation: "recordCampaignDelivery", id: "d-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	consent := guarded{
		Concept: "v1:campaigns:consentEvent", Mutation: "recordConsentGrant", ID: "c-1",
		Row:       in(self, map[string]any{"emailDigest": "d", "recipientId": ""}),
		Permit:    permit{mutation: "recordConsentGrant", id: "c-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	binding := guarded{
		Concept: "v1:campaigns:newsletterBinding", Mutation: "configureNewsletter", ID: "n-1",
		Row:       in(self, map[string]any{"siteId": "site-1", "audienceId": "a-1"}),
		Permit:    permit{mutation: "configureNewsletter", id: "n-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(setUpPart),
	}
	signup := guarded{
		Concept: "v1:campaigns:newsletterSignup", Mutation: "recordNewsletterSignup", ID: "su-1",
		Row:       in(self, map[string]any{"newsletterId": "n-1", "siteId": "site-1", "recipientId": "r-1", "audienceId": "a-1"}),
		Permit:    permit{mutation: "recordNewsletterSignup", id: "su-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	enrollment := guarded{
		Concept: "v1:campaigns:journeyEnrollment", Mutation: "enrollJourneyRecipient", ID: "e-1",
		Row:       in(self, map[string]any{"journeyId": "j-1", "recipientId": "r-1"}),
		Permit:    permit{mutation: "enrollJourneyRecipient", id: "e-1", account: "self"},
		Permitted: true, Internal: true, Holds: holds(),
	}
	links := guarded{
		Concept: "v1:campaigns:emailLinks", Mutation: "setEmailLinks", ID: "v1:campaigns:emailLinks:self",
		Row:       in(self, map[string]any{"siteId": "v1:deployables:site:site-1", "hostname": "shop.example.test"}),
		Permit:    permit{mutation: "setEmailLinks", id: "self", account: "self"},
		Permitted: true, Internal: true, Holds: holds(setUpPart),
	}
	journey := func(mutation, trigger, part string) guarded {
		return guarded{
			Concept: "v1:campaigns:journey", Mutation: mutation, ID: "j-1",
			Row:       in(self, map[string]any{"trigger": map[string]any{"kind": trigger}}),
			Permit:    permit{mutation: mutation, id: "j-1", account: "self"},
			Permitted: true, Internal: true, Holds: holds(part),
		}
	}
	with := func(g guarded, change func(*guarded)) guarded {
		g.Row = maps.Clone(g.Row)
		change(&g)
		return g
	}

	for _, tc := range []struct {
		name  string
		write guarded
		want  string   // "" passes, "denied" is denied, anything else an invalid argument naming it
		reads []string // the reference reads made, in order, when they matter
	}{
		{"no permit", with(audience, func(g *guarded) { g.Permitted, g.Permit = false, permit{} }), "denied", nil},
		{"a permit for another mutation", with(audience, func(g *guarded) { g.Permit.mutation = "archiveAudience" }), "denied", nil},
		{"a permit for another row", with(audience, func(g *guarded) { g.Permit.id = "a-2" }), "denied", nil},
		{"a permit for another account", with(audience, func(g *guarded) { g.Permit.account = "client-b" }), "denied", nil},
		{"no internal origin", with(audience, func(g *guarded) { g.Internal = false }), "denied", nil},
		{"an audience without the write part", with(audience, func(g *guarded) { g.Holds = holds(sendPart, setUpPart) }), "denied", nil},
		{"a row with no account", with(audience, func(g *guarded) { g.Row["accountId"] = "" }), "choose an organization", nil},
		{"a row moving from another account", with(audience, func(g *guarded) { g.Prior = in(clientB, nil) }), "campaigns rows cannot move between organizations", nil},
		{"a suppression not written as the instance", suppression, "denied", nil},
		{"an audience with the write part", audience, "", nil},
		{"a series with the write part", journey("updateJourney", "joined", writePart), "", nil},
		{"a series with the send part alone", journey("updateJourney", "joined", sendPart), "denied", nil},
		{"a series switched with the send part", journey("setJourneyStatus", "joined", sendPart), "", nil},
		{"a series switched with the write part alone", journey("setJourneyStatus", "joined", writePart), "denied", nil},
		{"a newsletter with the send part", journey("createJourney", newsletterKind, sendPart), "", nil},
		{"a newsletter with the write part alone", journey("createJourney", newsletterKind, writePart), "denied", nil},
		{"a newsletter form without the set-up part", with(binding, func(g *guarded) { g.Holds = holds(writePart, sendPart) }), "denied", nil},
		{"an owner-made row staying in its account", with(audience, func(g *guarded) { g.Prior = in("self", nil) }), "", nil},
		{"a visitor-made row needs no part", recipient, "", []string{"audienceById a-1"}},
		{"a suppression written as the instance", with(suppression, func(g *guarded) { g.Instance = true }), "", nil},
		{"a suppression for every account written as the instance", with(suppression, func(g *guarded) { g.Instance, g.Row["accountId"] = true, "" }), "", nil},
		{"a recipient of another account's audience", with(recipient, func(g *guarded) { g.Row["audienceId"] = "a-2" }), "audienceId must belong to the same organization", nil},
		{"a recipient of an audience that cannot be read", with(recipient, func(g *guarded) { g.Row["audienceId"] = "a-9" }), "audienceId is unavailable", nil},
		{"a recipient of no audience", with(recipient, func(g *guarded) { g.Row["audienceId"] = "" }), "audienceId is unavailable", nil},
		{"a signup whose site's binding is another one", with(signup, func(g *guarded) { g.Row["newsletterId"] = "n-2" }), "newsletterId is unavailable", nil},
		{"a signup on a site with no binding", with(signup, func(g *guarded) { g.Row["siteId"] = "site-2" }), "newsletterId is unavailable", nil},
		{"a signup", signup, "", []string{"newsletterForSite site-1", "recipientById r-1", "audienceById a-1"}},
		{"a binding on another account's site", with(binding, func(g *guarded) { g.Row["siteId"] = "site-2" }), "siteId must belong to the same organization", nil},
		{"a binding", binding, "", []string{"siteById site-1", "audienceById a-1"}},
		{"a binding with no testing list", with(binding, func(g *guarded) { g.Row["testingAudienceId"] = "" }), "", []string{"siteById site-1", "audienceById a-1"}},
		{"a binding with a testing list of its account", with(binding, func(g *guarded) { g.Row["testingAudienceId"] = "a-3" }), "",
			[]string{"siteById site-1", "audienceById a-1", "audienceById a-3"}},
		{"a binding with another account's audience as its testing list", with(binding, func(g *guarded) { g.Row["testingAudienceId"] = "a-2" }),
			"testingAudienceId must belong to the same organization", nil},
		{"a binding with a testing list that cannot be read", with(binding, func(g *guarded) { g.Row["testingAudienceId"] = "a-9" }), "testingAudienceId is unavailable", nil},
		{"an enrollment in another account's recipient", with(enrollment, func(g *guarded) { g.Row["recipientId"] = "r-2" }), "recipientId must belong to the same organization", nil},
		{"an enrollment", enrollment, "", []string{"journeyById j-1", "recipientById r-1"}},
		{"a delivery naming no template or sender", delivery, "", []string{"recipientById r-1"}},
		{"a delivery naming a template and a sender", with(delivery, func(g *guarded) { g.Row["templateId"], g.Row["senderIdentityId"] = "t-1", "s-1" }), "",
			[]string{"recipientById r-1", "templateById t-1", "senderIdentityById s-1"}},
		{"a delivery naming another account's template", with(delivery, func(g *guarded) { g.Row["templateId"] = "t-2" }), "templateId must belong to the same organization", nil},
		{"a delivery naming a sender that cannot be read", with(delivery, func(g *guarded) { g.Row["senderIdentityId"] = "s-9" }), "senderIdentityId is unavailable", nil},
		{"a consent event naming no recipient", consent, "", []string{}},
		{"a consent event naming a recipient", with(consent, func(g *guarded) { g.Row["recipientId"] = "r-1" }), "", []string{"recipientById r-1"}},
		{"a consent event naming another account's recipient", with(consent, func(g *guarded) { g.Row["recipientId"] = "r-2" }), "recipientId must belong to the same organization", nil},
		{"a consent event naming a recipient that cannot be read", with(consent, func(g *guarded) { g.Row["recipientId"] = "r-9" }), "recipientId is unavailable", nil},
		{"a link host without the set-up part", with(links, func(g *guarded) { g.Holds = holds(writePart, sendPart) }), "denied", nil},
		{"a link host on another account's site", with(links, func(g *guarded) { g.Row["siteId"] = "v1:deployables:site:site-2" }), "siteId must belong to the same organization", nil},
		{"a link host", links, "", []string{"siteById site-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := &referenceRows{rows: stored}
			tc.write.Read = reads.read
			err := checkWrite(context.Background(), tc.write)
			switch tc.want {
			case "":
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
			case "denied":
				if !errors.Is(err, memql.ErrCapabilityNotHeld) || !errors.Is(err, denied) && !(auth.PlacesDecide() && strings.Contains(err.Error(), "this takes the permission")) {
					t.Fatalf("answered %v, want it denied", err)
				}
			default:
				if !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("answered %v, want an invalid argument: %s", err, tc.want)
				}
			}
			if tc.reads != nil && !slices.Equal(reads.asked, tc.reads) {
				t.Errorf("read %v, want %v", reads.asked, tc.reads)
			}
		})
	}
}
