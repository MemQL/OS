package people

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/adminops"
	"github.com/MemQL/Engine/component/memql"
	identityplugin "github.com/MemQL/Engine/integrations/identity"

	"github.com/MemQL/OS/discovery/discoverytest"
)

const (
	me     = discoverytest.Person
	client = discoverytest.Client
)

// setting is a company with somebody in it who calls: their role on the
// instance, the account they work in and the role that a client's account gave
// them there.
type setting struct {
	name    string
	role    auth.Role
	account string
	place   string
	// separate is the instance's own company while somebody else owns it than the
	// instance. Its people then have their roles by their places in it.
	separate bool
}

func inCompany(role auth.Role) setting {
	return setting{name: string(role), role: role, account: "self"}
}

func inClient(place string) setting {
	return setting{name: "a client's " + place, role: discoverytest.Viewer, account: client, place: place}
}

func apart(place string) setting {
	return setting{name: place + " of a company apart", role: auth.RoleWriter, account: "self", place: place, separate: true}
}

func ref(kind, id string) string { return "v1:" + kind + ":" + id }

// somebody is a person of the instance.
func somebody(id, name, role string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": role, "active": true, "displayName": name, "primaryEmail": id + "@example.test"}}
}

// placed is the place that somebody has in a group.
func placed(in, group, id, role string) discoverytest.Row {
	fields := map[string]any{"groupId": ref("identity:group", group), "accountId": ref("accounts:account", in), "userId": ref("identity:user", id),
		"status": "active", "origin": "added", "clientApprovedBy": ref("identity:user", "olive")}
	if role != "" {
		fields["organizationRole"] = role
	}
	return discoverytest.Row{Kind: "v1:identity:groupMembership", ID: group + "-" + id, Fields: fields}
}

func group(in, id, name string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:identity:group", ID: id, Fields: map[string]any{"name": name, "kind": "custom", "accountId": ref("accounts:account", in), "status": "active"}}
}

// groupIn is a group of everybody once more, for a test that gives it something.
func groupIn(in, id string) discoverytest.Row {
	return group(in, id, strings.ToUpper(id[:1])+id[1:])
}

func account(id, name, owner string, separate bool) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:accounts:account", ID: id, Fields: map[string]any{"name": name, "status": "active", "domainStatus": "unverified",
		"ownerUserId": ref("identity:user", owner), "separateOwnership": separate, "allowedApps": []string{"app:interface", "app:people"}, "accessRevision": "r1"}}
}

// invited is an open invitation as the Engine keeps it, with what nobody is told.
func invited(in, id, role, onInstance string, groups ...string) discoverytest.Row {
	fields := map[string]any{"kind": "user", "active": true, "status": "pending", "inviterId": ref("identity:user", "olive"), "inviteeEmail": id + "@example.test",
		"inviteeRole": onInstance, "accountRole": role, "accountId": ref("identity:account", in), "expiresAt": "2099-01-01T00:00:00Z",
		"tokenHash": secret, "previousTokenHash": secret, "bindingHash": secret, "deliveryError": secret}
	joins := []string{}
	for _, id := range groups {
		joins = append(joins, ref("identity:group", id))
	}
	fields["groupIds"] = joins
	return discoverytest.Row{Kind: "v1:identity:invitation", ID: id, Fields: fields}
}

// secret is what stands where the hash of a link is kept.
const secret = "hash-of-a-link"

// granted is a grant of a group: with allow it gives whoever is in the group
// something, and with deny it takes away what their role gives.
func granted(group, verb, resource, effect string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:rbac:grant", ID: auth.GrantRowID("group", group, verb, resource), Fields: map[string]any{"subjectKind": "group", "subjectId": group,
		"verb": verb, "resourceType": resource, "effect": effect, "grantedBy": ref("identity:user", "olive"), "active": true}}
}

// ownRole is a role that the instance made for itself.
func ownRole(slug string, rank int) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:rbac:role", ID: slug, Fields: map[string]any{"slug": slug, "name": slug, "rank": rank, "active": true}}
}

// permitted is what somebody with a role may do.
func permitted(role, verb, resource string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:rbac:capability", ID: role + "-" + verb + "-" + strings.ReplaceAll(resource, ":", "-"),
		Fields: map[string]any{"roleSlug": role, "verb": verb, "resourceType": resource}}
}

// everybody is the company with a person of each role, and a client's beside it.
// The owner of both is Olive. Lee and Tim have roles that the instance made for
// itself, one above an administrator and one below, and Una's role is not known.
func everybody(s setting) []discoverytest.Row {
	rows := []discoverytest.Row{
		account("self", "Example", "olive", s.separate), account(client, "Client", "carla", false), ownRole("lead", 250), ownRole("temp", 75),
		somebody("olive", "Olive", "owner"), somebody("dora", "Dora", "developer"), somebody("ada", "Ada", "admin"), somebody("mo", "Mo", "user"), somebody("vi", "Vi", "viewer"),
		somebody("lee", "Lee", "lead"), somebody("tim", "Tim", "temp"), somebody("una", "Una", "forgotten"), somebody("sam", "Sam", "user"),
		somebody("carla", "Carla", "viewer"), somebody("cleo", "Cleo", "viewer"), somebody("cato", "Cato", "viewer"), somebody("cem", "Cem", "viewer"), somebody("cid", "Cid", "viewer"),
		group("self", "design", "Design"), group("self", "empty", "Empty"), group("self", "old", "Old"), group(client, "crew", "Crew"),
		placed("self", "design", "mo", ""), placed("self", "design", "ada", ""), placed("self", "design", "sam", ""), placed(client, "crew", "cem", ""),
		placed("self", "acct-self", me, s.place),
	}
	for id, role := range map[string]string{"dora": "developer", "ada": "admin", "mo": "member", "vi": "viewer", "lee": "member", "tim": "viewer", "una": "viewer", "sam": "member"} {
		rows = append(rows, placed("self", "acct-self", id, role))
	}
	for id, role := range map[string]string{"cleo": "developer", "cato": "admin", "cem": "member", "cid": "viewer", "carla": "owner"} {
		rows = append(rows, placed(client, "acct-"+client, id, role))
	}
	if s.account == client {
		rows = append(rows, placed(client, "acct-"+client, me, s.place))
	}
	for _, row := range rows {
		switch row.ID {
		case "sam":
			row.Fields["active"], row.Fields["suspendedAt"] = false, "2026-01-01T00:00:00Z"
		case "vi":
			row.Fields["broughtInBy"] = "mo"
		case "old":
			row.Fields["status"] = "archived"
		}
	}
	seeds, _ := tree.ReadFile("seeds.memql")
	for _, seed := range regexp.MustCompile(`seed capability (\S+) \{ roleSlug: "(\w+)" verb: "(\w+)" resourceType: "([^"]+)"`).FindAllStringSubmatch(string(seeds), -1) {
		rows = append(rows, discoverytest.Row{Kind: "v1:rbac:capability", ID: seed[1], Fields: map[string]any{"roleSlug": seed[2], "verb": seed[3], "resourceType": seed[4]}})
	}
	return rows
}

// company is the app over the real Engine in that setting. What the Engine writes
// is not kept, so each question is about the same company. asked are the
// statements that the app had it run.
func company(t *testing.T, s setting, more ...discoverytest.Row) (p *provider, asked *[]string) {
	t.Helper()
	return companyWith(t, s, &approvals{}, more...)
}

// companyWith is company with what the Engine keeps of an approval.
func companyWith(t *testing.T, s setting, kept *approvals, more ...discoverytest.Row) (p *provider, asked *[]string) {
	t.Helper()
	e := discoverytest.Instance(t, s.role, false, "", append(everybody(s), more...)...)
	// What a node does as it starts: the Engine's own service invites and calls off.
	logger := slog.New(slog.NewTextHandler(&kept.logged, nil))
	e.SetInvitationPage(!kept.closed)
	node := &adminops.Service{Engine: e, InvitationPage: !kept.closed, Approvals: kept, Holders: &identity.Store{Engine: e, Logger: logger}, Audit: kept, Logger: logger,
		IdentityBaseURL: func(context.Context) string { return "https://identity.example.test" }}
	if len(kept.domains) > 0 {
		node.RegistrationPolicy = func(context.Context) (string, []string, error) {
			return string(identity.RegistrationModeDomainRestricted), kept.domains, nil
		}
	}
	if kept.mail {
		node.SendInvitationEmail = kept.send
	}
	service, err := adminops.New(node)
	if err != nil {
		t.Fatal(err)
	}
	identities := identityplugin.NewIdentityIntegrationWithEngine(e, nil, e.Logger)
	identities.UseAdminService(service)
	if err := e.RegisterIntegration(identities); err != nil {
		t.Fatal(err)
	}
	kept.account, kept.says = s.account, `Invite "ana@example.test" as a developer, an admin, a member or a viewer.`
	p, asked = newProvider(e), new([]string)
	ask := p.ask
	p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
		*asked = append(*asked, statement)
		return ask(ctx, statement)
	}
	if err := e.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	return p, asked
}

// approvals stands for the Engine's store of what people approved, for its email and for
// its audit trail. Every call is one that the person approved in these words.
type approvals struct {
	says    string
	account string
	mail    bool     // the instance sends email
	away    bool     // and cannot just now
	lost    bool     // the link cannot be left on the page of the approval
	closed  bool     // the instance has no page to accept an invitation on
	keyless bool     // no link can be left on any page
	domains []string // the only ones whose addresses the instance lets in, or none
	left    []identity.ApprovalLink
	sent    []adminops.InvitationEmail
	trail   []identity.AuditEvent
	logged  bytes.Buffer
}

func (a *approvals) LookupApprovalRequestById(_ context.Context, id string) (*identity.ApprovalRequestRow, error) {
	return &identity.ApprovalRequestRow{ID: id, Says: a.says, UserId: me, SessionId: "s1", Account: a.account, State: identity.ApprovalTaken,
		ReaderHash: "of their browser", ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (a *approvals) UseApprovalRequest(context.Context, *identity.ApprovalRequestRow, time.Time) error {
	return nil
}
func (a *approvals) CanLeaveApprovalLink() error {
	if a.keyless {
		return errors.New("this node has no master key")
	}
	return nil
}
func (a *approvals) LeaveApprovalLink(_ context.Context, _ *identity.ApprovalRequestRow, link identity.ApprovalLink) error {
	a.left = append(a.left, link)
	if a.lost {
		return errors.New("the storage is away")
	}
	return nil
}
func (a *approvals) Log(_ context.Context, event identity.AuditEvent) {
	a.trail = append(a.trail, event)
}

func (s setting) assistant() context.Context {
	ctx := discoverytest.AssistantIn(s.role, s.account)
	caller, _ := auth.AssistantSession(ctx)
	caller.Approval = "approval"
	return auth.ContextWithAssistantSession(ctx, caller)
}

// answer is what the app answers the assistant of whoever calls, as it leaves.
func answer(t *testing.T, ctx context.Context, p *provider, method string, args map[string]any, out any) error {
	t.Helper()
	nodes, err := p.run(ctx, method, args)
	if err != nil {
		return err
	}
	if len(nodes) != 1 {
		t.Fatalf("%s answers %d rows", method, len(nodes))
	}
	if strings.Contains(string(nodes[0].Payload), secret) {
		t.Errorf("%s answers what is kept of a link: %s", method, nodes[0].Payload)
	}
	if err := json.Unmarshal(nodes[0].Payload, out); err != nil {
		t.Fatal(err)
	}
	return nil
}

type (
	person struct {
		ID, Name, Email, Role string
		Me                    bool
		May                   []string
	}
	aGroup struct {
		ID, Name, Kind string
		People         []string
		HoldsBack      *string
		May            []string
	}
	invitationRow struct {
		ID, Email, Role, Expires string
		Groups                   []string
		Delivery                 *string
		May                      []string
	}
	roleRow struct{ Name, Says string }
	lists   struct {
		People      []person
		Groups      []aGroup
		Invitations []invitationRow
		Roles       []roleRow
	}
	words struct {
		Says    string
		Details []string
	}
)

// read is one of the app's lists.
func read(t *testing.T, s setting, p *provider, method string) (list lists) {
	t.Helper()
	if err := answer(t, s.assistant(), p, method, nil, &list); err != nil {
		t.Fatal(s.name, method, err)
	}
	return list
}

func (l lists) person(id string) person {
	return l.People[slices.IndexFunc(l.People, func(p person) bool { return p.ID == id })]
}

// changesAsked are the statements among these that change something.
func changesAsked(asked []string) []string {
	return slices.DeleteFunc(slices.Clone(asked), func(s string) bool {
		return !strings.Contains(s, "accountAccessUpdate") && !strings.Contains(s, "personInvit") || strings.Contains(s, "personInviteCheck(")
	})
}

func refusedAs(err error) string {
	refusal := &memql.BuiltinRefusal{}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, memql.ErrCapabilityNotHeld):
		return "not allowed"
	case errors.Is(err, memql.ErrInvalidArgument):
		return "invalid"
	case errors.As(err, &refusal):
		return refusal.Code
	}
	return "failed: " + err.Error()
}
