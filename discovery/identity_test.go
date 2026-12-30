package discovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/adminops"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/integrations/groups"
	identityplugin "github.com/MemQL/Engine/integrations/identity"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// theirOwn are the entries about what is a person's own, in whatever account
// they are. The rest is the instance's, and only its own account shows that.
var theirOwn = strings.Fields("sessions passkeys badges personalTokens activity avatar privacy accounts")

const person, guest, other = "v1:identity:user:" + discoverytest.Person, "v1:identity:user:guest", "v1:identity:user:other"

// who is somebody the catalogue is asked for: the role they have, and what is
// otherwise in their instance than in records.
type who struct {
	name string
	role auth.Role
	rows []discoverytest.Row
}

// An entry of Identity is shown to exactly the people who may do all it names.
// Each operation is called as the person calls it, and what the Engine answers
// is what the catalogue is held against, so there is no list of rights here to
// keep. For a role that every instance starts with, the entry's own check says
// the same.
func TestAnEntryIsForExactlyTheRolesThatMayDoAllItNames(t *testing.T) {
	discoverytest.RolesDecide(t)
	var people []who
	for _, role := range auth.ValidRoles() {
		if role != auth.RoleOwner {
			people = append(people, who{string(role), role, nil})
		}
	}
	manages := func(in string) discoverytest.Row { return place(in, person, "admin", "active") }
	apart := []discoverytest.Row{account("self", other, true), place("self", person, "", "removed"), user("other", "writer")}
	people = append(people,
		who{"the owner", auth.RoleOwner, []discoverytest.Row{account("self", person, false), user("other", "writer")}},
		who{"an owner without a place in the instance's account", auth.RoleOwner, apart},
		who{"such an owner who manages the client's account", auth.RoleOwner, append(slices.Clone(apart), manages(discoverytest.Client))},
		who{"a developer without a place in the instance's account", auth.RoleDeveloper, apart},
		who{"a writer who manages the client's account", auth.RoleWriter, []discoverytest.Row{manages(discoverytest.Client)}},
		who{"a writer whom a grant keeps from changing anything", auth.RoleWriter, []discoverytest.Row{grant("deny", "create", "data")}},
		who{"a reader whom a grant lets change something", auth.RoleReader, []discoverytest.Row{grant("allow", "create", "data")}},
		who{"such a writer whom a grant lets admit people", auth.RoleWriter, []discoverytest.Row{manages(discoverytest.Client), grant("allow", "create", "admission")}},
		who{"such a writer whom a grant lets create people", auth.RoleWriter, []discoverytest.Row{manages(discoverytest.Client), grant("allow", "create", "principal")}},
		who{"a writer whom a grant lets change people", auth.RoleWriter, []discoverytest.Row{grant("allow", "update", "principal")}},
		ownRole("may-create-people-by-a-grant-alone", 250, allBut("create principal"), grant("allow", "create", "principal")),
		ownRole("manages-the-client's", 250, rights, manages(discoverytest.Client)),
		ownRole("manages-the-client's-without-admission", 250, allBut("create admission"), manages(discoverytest.Client)),
		ownRole("manages-the-instance's", 250, rights, account("self", other, true), manages("self")),
		ownRole("manages-the-instance's-without-admission", 250, allBut("create admission"), account("self", other, true), manages("self")),
		ownRole("manages-the-instance's-with-admission-alone", 150, []string{"create admission"}, manages("self")),
		ownRole("manages-the-instance's-with-a-viewer's-rank", 50, rights, manages("self")),
		ownRole("manages-the-client's-with-a-viewer's-rank", 50, rights, manages(discoverytest.Client)))
	// For each right, one role above an administrator has every other one, and one
	// below has that right alone. So no right passes for another here.
	for _, right := range rights {
		name := strings.ReplaceAll(right, " ", "-")
		people = append(people, ownRole("all-but-"+name, 250, allBut(right)), ownRole("only-"+name, 150, []string{right}))
	}
	for _, p := range people {
		e := discoverytest.Instance(t, p.role, false, `{"Revision":"r1"}`, append(slices.Clone(records), p.rows...)...)
		if err := e.RegisterIntegration(identityplugin.NewIdentityIntegrationWithEngine(e, nil, e.Logger)); err != nil {
			t.Fatal(err)
		}
		for _, in := range []string{"self", discoverytest.Client} {
			ctx := discoverytest.CallIn(p.role, in, nil)
			session, err := e.DiscoverySession(ctx)
			if err != nil {
				t.Fatal(p.name, in, err)
			}
			r := Request{Engine: e, Session: session}
			r.Facts = apps["identity"].Inspect(ctx, r)
			answer, err := Read(ctx, e, "appForMe", identityApp)
			if err != nil {
				t.Fatal(p.name, in, err)
			}
			shown := answer.App.Workflows
			for _, entry := range apps["identity"].Protected {
				refused := sent(t, ctx, e, entry)
				for _, operation := range strings.Fields(entry.Operations) {
					if identityCeremonies[operation] == entry.ID {
						continue
					}
					if err := call(t, ctx, e, entry.ID, operation); err != nil {
						refused = append(refused, operation+": "+err.Error())
					}
				}
				may := len(refused) == 0 && (in == "self" || slices.Contains(theirOwn, entry.ID))
				if sees := slices.Contains(shown, Workflow{"identity." + entry.ID, entry.Title}); sees != may {
					t.Errorf("%s, in the account %s: %s is shown: %t, and refused is %q", p.name, in, entry.ID, sees, refused)
				}
				if checked := entry.Check(ctx, r); slices.Contains(auth.ValidRoles(), p.role) && checked != may {
					t.Errorf("%s, in the account %s: the check of %s says %t, and refused is %q", p.name, in, entry.ID, checked, refused)
				}
			}
		}
	}
}

// A badge at a shared terminal and a program that runs for a person change nothing
// about who may do what. The entries name such steps, so the catalogue answers a
// session of the person's own and neither of the two.
func TestTheCatalogueAnswersNoBadgeAndNoProgram(t *testing.T) {
	discoverytest.BothWays(t, testTheCatalogueAnswersNoBadgeAndNoProgram)
}

func testTheCatalogueAnswersNoBadgeAndNoProgram(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, `{"Revision":"r1"}`)
	for class, want := range map[string]error{"user": nil, "badge": memql.ErrCapabilityNotHeld, "app_session": memql.ErrCapabilityNotHeld} {
		ctx := discoverytest.CallIn(auth.RoleOwner, "self", map[string]any{"class": class})
		if _, err := Read(ctx, e, "appForMe", identityApp); !errors.Is(err, want) {
			t.Errorf("a call of the class %s: %v, want %v", class, err, want)
		}
	}
}

// An address signs one person in, whatever its letters look like. So whoever may
// add people adds nobody for the address of somebody who has an account, or who is
// suspended and can come back.
func TestNobodyIsAddedForTheAddressOfAnother(t *testing.T) {
	discoverytest.BothWays(t, testNobodyIsAddedForTheAddressOfAnother)
}

func testNobodyIsAddedForTheAddressOfAnother(t *testing.T) {
	people := []discoverytest.Row{user("other", "writer"), user("suspended", "writer"), user("deleted", "writer")}
	people[1].Fields["active"], people[1].Fields["suspendedAt"] = false, "2026-01-01T00:00:00Z"
	people[2].Fields["active"] = false
	e := discoverytest.Instance(t, auth.RoleAdmin, false, "", append(people, aRole)...)
	for address, code := range map[string]string{
		"new@example.test":       "",
		"another@example.test":   "",
		"Other@Example.test":     memql.CodeAddressInUse,
		"Suspended@Example.test": memql.CodeAccountSuspended,
		"Deleted@Example.test":   "",
	} {
		text, err := parser.RenderCall("mutation createUser", map[string]any{"userId": "new", "displayName": "Somebody", "primaryEmail": address, "roleIds": []any{aRole.ID}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Execute(discoverytest.CallIn(auth.RoleAdmin, "self", nil), text)
		refusal := &memql.BuiltinRefusal{}
		if errors.As(err, &refusal); code == "" && auth.PlacesDecide() && err != nil && strings.Contains(err.Error(), notKept) {
			continue
		}
		if refusal.Code != code || code == "" && err != nil {
			t.Errorf("%s: %v, want %q", address, err, code)
		}
	}
}

// Where places decide, nobody is added without a role that there is. Who may add somebody else is asked
// above, and gives a role as well.
func TestSomebodyIsAddedWithARole(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleAdmin, false, "", aRole)
	for what, c := range map[string]struct {
		roles any
		code  string
	}{"none": {nil, "role_missing"}, "an empty list": {[]any{}, "role_missing"}, "one that is not there": {[]any{"nobodys"}, "role_unknown"}} {
		args := map[string]any{"userId": "new", "displayName": "Somebody", "primaryEmail": "new@example.test"}
		if c.roles != nil {
			args["roleIds"] = c.roles
		}
		text, err := parser.RenderCall("mutation createUser", args)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Execute(discoverytest.CallIn(auth.RoleAdmin, "self", nil), text)
		refusal := &memql.BuiltinRefusal{}
		if errors.As(err, &refusal); refusal.Code != c.code {
			t.Errorf("%s: %v, want %q", what, err, c.code)
		}
	}
}

// notKept is how the Engine ends a save of its own where places decide: it reads back what it has
// written, and the database of these tests keeps nothing. Whoever comes so far is let in.
const notKept = "what is stored is not what was to be saved"

// aRole is one of the team's, for somebody new where places decide.
var aRole = discoverytest.Row{Kind: "v1:rbac:permissionSet", ID: "helper", Fields: map[string]any{"name": "Helper", "permissions": []string{"settings/automations"}, "active": true}}

// rights are those that an entry can turn on.
var rights = []string{"read principal", "create principal", "update principal", "create admission", "create group", "create data"}

func allBut(right string) []string {
	return slices.DeleteFunc(slices.Clone(rights), func(r string) bool { return r == right })
}

// ownRole is somebody with a role that their instance made for itself.
func ownRole(slug string, rank int, held []string, more ...discoverytest.Row) who {
	rows := append(more, discoverytest.Row{Kind: "v1:rbac:role", ID: slug, Fields: map[string]any{"slug": slug, "name": slug, "rank": rank, "active": true}})
	for _, right := range append(slices.Clone(held), "read data", "read app:interface") {
		verb, resource, _ := strings.Cut(right, " ")
		rows = append(rows, discoverytest.Row{Kind: "v1:rbac:capability", ID: slug + "-" + verb + "-" + resource,
			Fields: map[string]any{"roleSlug": slug, "verb": verb, "resourceType": resource, "effect": "allow", "active": true}})
	}
	return who{slug, auth.Role(slug), rows}
}

func user(id, role string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": role, "active": true,
		"displayName": "Somebody", "primaryEmail": id + "@example.test", "deletionScheduledAt": "2099-01-01T00:00:00Z"}}
}

func account(id, owner string, separate bool) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:accounts:account", ID: id, Fields: map[string]any{"name": id, "status": "active",
		"ownerUserId": owner, "separateOwnership": separate, "allowedApps": []string{"app:interface"}}}
}

func place(in, user, role, status string) discoverytest.Row {
	fields := map[string]any{"groupId": "v1:identity:group:acct-" + in, "accountId": in, "userId": user, "status": status, "origin": "invitation", "clientApprovedBy": other}
	if role != "" {
		fields["organizationRole"] = role
	}
	return discoverytest.Row{Kind: "v1:identity:groupMembership", ID: "acct-" + in + "-" + memql.BareShortId(user), Fields: fields}
}

// grant is what the person themselves is allowed or denied, whatever their role.
func grant(effect, verb, resource string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:rbac:grant", ID: effect + "-" + verb + "-" + resource, Fields: map[string]any{"subjectKind": "user", "subjectId": discoverytest.Person,
		"verb": verb, "resourceType": resource, "effect": effect, "grantedBy": "other", "active": true}}
}

func credential(id, user, kind string, fields map[string]any) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:identity:identity", ID: id, Fields: map[string]any{"userId": user, "identityType": kind, "label": "One", "active": true, "credentials": fields}}
}

// records are what the entries are about. Somebody else owns the instance and
// its client's account, in which the person may only look. A guest, whom
// everybody outranks, has a session, a token and a badge.
var records = []discoverytest.Row{
	account("self", other, false), account(discoverytest.Client, other, false), place(discoverytest.Client, person, "viewer", "active"), place("self", guest, "", "active"),
	user("other", "owner"), user("guest", "guest"),
	{Kind: "v1:rbac:role", ID: "guest", Fields: map[string]any{"slug": "guest", "name": "guest", "rank": 1, "active": true}},
	credential("token", person, "api_key", map[string]any{"keyHash": hash}), credential("guest-token", guest, "api_key", map[string]any{"keyHash": hash}),
	credential("guest-badge", guest, "badge", map[string]any{"keyHash": hash, "registeredBy": other}),
	credential("machine", other, "node_token", map[string]any{"keyHash": hash, "nodeId": "one", "nodeType": "worker", "mintedBy": other}),
	{Kind: "v1:identity:authSession", ID: "one", Fields: map[string]any{"subject": guest, "source": "oidc_cookie", "tokenHash": hash, "expiresAt": "2099-01-01T00:00:00Z"}},
	{Kind: "v1:identity:account", ID: "one", Fields: map[string]any{"ownerUserId": person, "name": "A Customer", "status": "active"}},
	{Kind: "v1:identity:accessRequest", ID: "one", Fields: map[string]any{"email": "new@example.test", "status": "pending"}},
	{Kind: "v1:identity:enrolmentToken", ID: "one", Fields: map[string]any{"userId": guest, "issuedBy": other, "tokenHash": hash, "expiresAt": "2099-01-01T00:00:00Z"}},
	{Kind: "v1:identity:invitation", ID: "one", Fields: map[string]any{"inviterId": other, "kind": "user", "status": "pending", "active": true}},
	{Kind: "v1:identity:oauthClient", ID: "one", Fields: map[string]any{"clientId": "one", "redirectURIsJSON": "[]"}},
	{Kind: "v1:identity:authActivity", ID: "one", Fields: map[string]any{"occurredAt": "2026-01-01T00:00:00Z", "actorUserId": person, "action": "session_refreshed", "outcome": "success"}},
	{Kind: "v1:identity:auditEvent", ID: "one", Fields: map[string]any{"occurredAt": "2026-01-01T00:00:00Z", "category": "auth", "action": "signed_in", "actorUserId": guest, "targetId": guest}},
	{Kind: "v1:identity:clusterSettings", ID: "cluster", Fields: map[string]any{"registrationMode": "invite_only"}},
	aRole,
}

var hash = strings.Repeat("0", 64)

// given are the arguments of the calls by their names, with the entry or the
// operation in front where that one means something else by it.
var given = map[string]any{
	"identityId": "token", "sessionId": "one", "requestId": "one", "invitationId": "one", "accountId": "one", "groupId": "acct-self",
	"userId": "guest", "subject": "guest", "targetId": guest, "personalTokens/userId": discoverytest.Person, "groups/accountId": "self",
	"createPATIdentity/identityId": "new", "createUser/userId": "new", "createUser/roleIds": []any{aRole.ID}, "createAccount/accountId": "new",
	"personInvite/email": "new@example.test", "personInvite/role": "viewer", "personInviteCheck/email": "new@example.test", "personInviteCheck/role": "viewer",
	"ownerUserId": "other", "fromUserId": "guest", "toUserId": "other",
	"name": "A Customer", "displayName": "Somebody", "primaryEmail": "new@example.test", "label": "Laptop", "keyHash": hash,
	"avatar": "data:image/png;base64,iVBORw0KGgo=", "enabled": false,
}

// call runs an operation as the person's stream does, and says why they cannot
// have it: the stream or the Engine refuses it, or finds nothing for them. The
// one owner of an instance is told to hand it over before they leave, which is
// no refusal of the step.
func call(t *testing.T, ctx context.Context, e *memql.MemQLEngine, entry, operation string) error {
	t.Helper()
	f, ok := e.Functions().Lookup(operation)
	if !ok {
		t.Fatal(operation, "is no operation")
	}
	var fields []*memql.FunctionArgsField
	if f.IsBuiltin() {
		fields = f.BuiltinArgs.Fields
	} else if f.ArgsSchema != nil {
		fields = f.ArgsSchema.Fields
	}
	args := map[string]any{}
	for _, field := range fields {
		if _, asked := given[operation+"/"+field.Name]; field.Optional && !asked {
			continue
		}
		for _, name := range []string{field.Name, entry + "/" + field.Name, operation + "/" + field.Name} {
			if value, ok := given[name]; ok {
				args[field.Name] = value
			}
		}
		if args[field.Name] == nil {
			t.Fatalf("%s wants %s, and none is given here", operation, field.Name)
		}
	}
	text, err := parser.RenderCall(f.FunctionKind+" "+operation, args)
	if err != nil {
		t.Fatal(err)
	}
	// Whoever may read asks for their own deletion and calls it off. What else
	// writes is for somebody who may create data.
	ownDeletion := []string{memql.MutationScheduleMyAccountDeletion, memql.MutationCancelMyScheduledDeletion}
	writes := e.DataVerbFor(ctx, text) != auth.VerbRead && !slices.Contains(ownDeletion, e.LoneMutation(ctx, text))
	if !e.GlobalDataCapable(ctx, auth.VerbRead) || writes && !e.WriteAdmitted(ctx, text) {
		return errors.New("the stream refuses it")
	}
	result, err := e.Execute(ctx, text)
	var refusal *memql.BuiltinRefusal
	if errors.As(err, &refusal) && refusal.Code == memql.CodeLastOwner || err != nil && strings.Contains(err.Error(), notKept) {
		return nil
	}
	if err == nil && f.FunctionKind == "query" && len(result.Bundle.GetNodes()) == 0 && result.Meta.Count < 1 {
		return errors.New("it finds nothing")
	}
	return err
}

// sent takes the steps of an entry that are a message of the person's stream and
// no operation, and says which of them are refused. They go with the list of
// what they act on. An invitation names an account, and so does an approval,
// which sends one: such a step is theirs when there is an account that they may
// name.
func sent(t *testing.T, ctx context.Context, e *memql.MemQLEngine, entry Protected) (refused []string) {
	t.Helper()
	service, err := adminops.New(&adminops.Service{Engine: e, AccessRequests: oneRequest{}, Audit: &identity.SlogAuditLogger{},
		IdentityBaseURL: func(context.Context) string { return "https://identity.example.test" }})
	if err != nil {
		t.Fatal(err)
	}
	take := func(step string, do func(account string) adminops.Result) {
		why := map[string]string{}
		for _, account := range []string{"self", discoverytest.Client} {
			result := do(account)
			if result.OK || strings.Contains(result.ErrorMessage, notKept) {
				return
			}
			why[account] = result.ErrorMessage
		}
		refused = append(refused, fmt.Sprint(step, ": ", why))
	}
	for _, operation := range strings.Fields(entry.Operations) {
		switch operation {
		case "pendingAccessRequests":
			take("turn a request down", func(string) adminops.Result {
				return service.ReviewAccessRequest(ctx, adminops.AccessRequestReview{RequestID: "one", Decision: "reject", Note: "Not now"})
			})
			take("approve a request", func(account string) adminops.Result {
				return service.ReviewAccessRequest(ctx, adminops.AccessRequestReview{RequestID: "one", Decision: "approve", Role: "viewer", AccountId: account, RoleIds: []string{aRole.ID}})
			})
		case "pendingUserInvitations":
			take("invite somebody", func(account string) adminops.Result {
				return service.IssueUserInvitation(ctx, adminops.UserInvitation{Email: "new@example.test", Role: "viewer", AccountId: account, RoleIds: []string{aRole.ID}})
			})
			take("revoke an invitation", func(string) adminops.Result { return service.RevokeUserInvitation(ctx, "one") })
		case "pendingEnrolmentLinks":
			take("issue a link", func(string) adminops.Result {
				return service.IssueEnrolmentLink(ctx, adminops.EnrolmentLink{UserId: "guest"})
			})
			take("revoke a link", func(string) adminops.Result { return service.RevokeEnrolmentLink(ctx, "one") })
		case "registeredOAuthClients":
			take("set the origins of one", func(string) adminops.Result {
				return service.SetOAuthClientCORSOrigins(ctx, "one", []string{"https://assistant.example"})
			})
		}
	}
	return refused
}

type oneRequest struct{}

func (oneRequest) WithAccessRequestGate(ctx context.Context, _ string, run func(context.Context) error) error {
	return run(ctx)
}
func (oneRequest) ReadAccessRequest(_ context.Context, id string) (*identity.AccessRequestRow, error) {
	return &identity.AccessRequestRow{ID: id, Email: "new@example.test", Status: "pending"}, nil
}

// Whether somebody manages an account is for the account to say. When it cannot
// be read, the question about the app fails. An entry that is left out would say
// that they do not.
func TestAnAccountThatCannotBeReadIsNoAnswerAboutIt(t *testing.T) {
	discoverytest.RolesDecide(t)
	unreadable := discoverytest.Row{Kind: "v1:identity:invitation", ID: "unreadable", Fields: map[string]any{"status": make(chan int)}}
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", unreadable)
	if answer, err := Read(discoverytest.AssistantIn(auth.RoleOwner, "self"), e, "appForMe", identityApp); err == nil {
		t.Errorf("it is answered with %v", answer.App.Workflows)
	}
}

// Two entries go by what the person's accounts say, and the first that needs it
// asks for both.
func TestAnAnswerAsksTheAccountsOnce(t *testing.T) {
	discoverytest.RolesDecide(t)
	read := 0
	pending := discoverytest.Row{Kind: "v1:identity:invitation", ID: "one", Fields: map[string]any{"status": discoverytest.WhenRead(func() { read++ })}}
	e := discoverytest.Instance(t, auth.RoleAdmin, false, "", pending)
	ctx := discoverytest.CallIn(auth.RoleAdmin, "self", nil)
	session, err := e.DiscoverySession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Engine: e, Session: session}
	r.Facts = apps["identity"].Inspect(ctx, r)
	var asked []bool
	for _, entry := range apps["identity"].Protected {
		if entry.ID != "admission" && entry.ID != "invitations" {
			continue
		}
		if read = 0; !entry.Check(ctx, r) {
			t.Errorf("%s is not for an administrator", entry.ID)
		}
		asked = append(asked, read > 0)
	}
	if !slices.Equal(asked, []bool{true, false}) {
		t.Errorf("the entries asked the accounts: %v, want the first alone", asked)
	}
}

// What runs behind a ceremony is the server's alone and stands in the entry of
// that ceremony. An operation that a person can call is none, and the Engine is
// asked who may.
func TestACeremonyRunsOnlyWhatIsTheServersAlone(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	for operation, id := range identityCeremonies {
		if f, ok := e.Functions().Lookup(operation); !ok || !f.ServerOnly {
			t.Errorf("%s is no operation of the server's alone", operation)
		}
		if !slices.ContainsFunc(apps["identity"].Protected, func(p Protected) bool {
			return p.ID == id && slices.Contains(strings.Fields(p.Operations), operation)
		}) {
			t.Errorf("the entry %q does not name %s", id, operation)
		}
	}
}

// In a client's account a person finds what is their own, and nothing of the
// instance.
func TestAClientsAccountShowsOnlyWhatIsThePersonsOwn(t *testing.T) {
	discoverytest.RolesDecide(t)
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	answer, err := Read(discoverytest.CallIn(auth.RoleOwner, discoverytest.Client, nil), e, "appForMe", identityApp)
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, w := range answer.App.Workflows {
		shown = append(shown, strings.TrimPrefix(w.ID, "identity."))
	}
	if !slices.Equal(shown, theirOwn) {
		t.Errorf("shown %v, want %v", shown, theirOwn)
	}
}

// A builtin that is the server's alone says so as it runs and in nothing that it
// declares. So the owner calls every builtin of Identity, and the review has as
// the server's exactly those that ask for its origin.
func TestTheReviewHasAsTheServersWhatNobodyElseMayCall(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", records...)
	for _, integration := range []memql.IntegrationProvider{identityplugin.NewIdentityIntegrationWithEngine(e, nil, e.Logger), groups.New(asGroupsAsk{e}, nil)} {
		if err := e.RegisterIntegration(integration); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range e.Functions().Snapshot() {
		if !f.IsBuiltin() || !strings.HasPrefix(f.Origin, "unified:identity/") {
			continue
		}
		err := call(t, discoverytest.CallIn(auth.RoleOwner, "self", nil), e, "", f.Name)
		servers := err != nil && strings.Contains(err.Error(), "requires internal origin")
		if review := gap("identity", f.Name, "no declared app capability"); (review.Reason == "backing operation") != servers {
			t.Errorf("%s is reviewed as for %q, a %s, and the owner is answered with %v", f.Name, review.Audience, review.Reason, err)
		}
	}
}

// asGroupsAsk is the engine in the form that the handlers of the groups want.
type asGroupsAsk struct{ e *memql.MemQLEngine }

func (a asGroupsAsk) Execute(ctx context.Context, text string) (any, error) {
	return a.e.Execute(ctx, text)
}

// Each line about Identity is for an operation that the Engine has.
func TestTheReviewOfIdentityNamesOnlyWhatThereIs(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	for key := range routes {
		domain, operation, _ := strings.Cut(key, "/")
		if domain != "identity" {
			continue
		}
		if f, ok := e.Functions().Lookup(operation); !ok || !strings.HasPrefix(f.Origin, "unified:identity/") {
			t.Errorf("%s: Identity has no such operation", operation)
		}
	}
}
