package discovery

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

func init() {
	Register(App{Protected: []Protected{
		{ID: "sessions", Title: "Manage my signed-in sessions", Operations: "revokeAuthSession", Check: personal},
		{ID: "passkeys", Title: "See my passkeys and add one", Operations: "createPasskeyIdentity", Check: personal},
		{ID: "badges", Title: "Manage my badges", Operations: "createBadgeIdentity revokeBadgeIdentity", Check: personal},
		{ID: "personalTokens", Title: "Manage my personal access tokens", Operations: "createPATIdentity revokePATIdentity", Check: personalChange("createPATIdentity")},
		{ID: "activity", Title: "Review my sign-in activity", Operations: "authActivityForSelf", Check: personal},
		{ID: "avatar", Title: "Upload my profile photo", Operations: "setMyAvatar", Check: personalChange("setMyAvatar")},
		{ID: "privacy", Title: "Schedule my account deletion or call it off", Operations: "scheduleMyAccountDeletion cancelMyScheduledDeletion", Check: personal},
		// The lists ask for a rank. The decision on a request, a message to the
		// server, asks for the right to create people, and an approval sends an
		// invitation.
		{ID: "admission", Title: "Review access requests", Operations: "accessRequestById pendingAccessRequests", Check: bringsIn(auth.AtLeastAdmin)},
		// A grant opens the lists of these two as well. It opens none of the
		// messages that issue an invitation or a link and call it off.
		{ID: "invitations", Title: "Manage invitations to my accounts", Operations: "invitationById pendingUserInvitations", Check: bringsIn(auth.CanAdmitPeople)},
		{ID: "enrolmentLinks", Title: "Manage enrolment links", Operations: "pendingEnrolmentLinks", Check: instanceGate(auth.CanAdmitPeople)},
		// The write that makes a person goes by the role alone. A grant opens the
		// call and not the write.
		{ID: "directory", Title: "Manage people", Operations: "createUser searchUsers setUserDisplayName userById userCount userDisplayById", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "audit", Title: "Review security activity", Operations: "auditEventsBrowse auditEventsByActor auditEventsByTarget recentAuditEvents", Check: instanceGate(auth.IsOwner)},
		{ID: "signIns", Title: "Review everybody's sign-ins", Operations: "recentAuthActivity", Check: runsTheInstance("recentAuthActivity")},
		// All of these ask for the right to change people, so one stands for them.
		{ID: "revocation", Title: "Review sessions, tokens and badges, or call off an account deletion", Operations: "badgeIdentitiesForUser cancelUserDeletion patIdentitiesForUser patIdentityById revokeUserSession sessionsForSubjectAdmin", Check: instanceCall("revokeUserSession")},
		{ID: "groups", Title: "Review group membership", Operations: "groupsAll groupsBrowse groupById groupsForUser groupsForAccount membersOfGroup", Check: groupsShown},
		{ID: "accounts", Title: "Manage my customer accounts", Operations: "accountById accounts archiveAccount createAccount updateAccount", Check: ownAccounts},
		{ID: "configuration", Title: "Review instance configuration", Operations: "clusterSettingsCurrent", Check: instanceCall("clusterSettingsCurrent")},
		{ID: "authoredAutomations", Title: "Halt or resume authored automations", Operations: "setAuthoredAutomationsEnabled", Check: runsTheInstance("setAuthoredAutomationsEnabled")},
		{ID: "machines", Title: "Review machine credentials", Operations: "nodeTokenIdentitiesAdmin", Check: instanceCall("nodeTokenIdentitiesAdmin")},
		// A grant opens the list as well. The message that sets the origins of a
		// client goes by the role alone.
		{ID: "signInClients", Title: "Review registered sign-in clients", Operations: "registeredOAuthClients", Check: instanceGate(auth.AtLeastAdmin)},
	},
		ID: "identity", Domain: "identity", Name: "Identity", Purpose: "Manage personal settings and ownership.", Resource: "app:interface", Inspect: invitesSomewhere,
		Tasks: append(personalTasks(), Binding{
			Channel: "mutation", Operation: "updateMyPreferences",
			Subject: "preferences", Intent: "edit",
			Effect: "Update your language, notifications or time zone.", Shape: "one",
			Inputs:  map[string]string{"language": Person, "notifications": Person, "timezone": Person},
			Outputs: []string{"preferences"}})})
}

// The running schema must still support both assignment sources
// (user.role and account.ownerUserId) and a required user.primaryEmail.
// Project their reviewed meanings, never the private schema text.
var instanceRole = OwnerRole{"instance", "Instance Owner"}
var organizationRole = OwnerRole{"organization", "Organization Owner"}

// ownerRoles are the two owner roles, and where places decide the one Owner.
func ownerRoles() []OwnerRole {
	roles := []OwnerRole{instanceRole, organizationRole}
	ByPlace(func() bool { return true }, func() bool { roles = []OwnerRole{{instanceRole.Subject, "Owner"}}; return true })
	return roles
}

func bindOwnership(e *memql.MemQLEngine, d *Description, plan memql.OwnershipPlan) bool {
	required, ok := e.OwnershipConcepts()
	if !ok {
		return false
	}
	d.OwnerRevision = plan.Revision
	d.OwnerRoles = ownerRoles()
	for _, o := range plan.Offers {
		t := ownershipTask(o)
		if t.Label == "" {
			return false
		}
		if len(t.Inputs) > 0 {
			t.Inputs[0].Required = required
		}
		d.Tasks = append(d.Tasks, t)
	}
	return true
}

// These are the reviewed semantics of the Identity HTTP ceremony.
// No screen names, layout, recipient values or credentials enter discovery.
func ownershipTask(o memql.OwnershipOffer) Task {
	subject := o.Scope
	if subject == "" {
		subject = "ownership"
	}
	roles := ownerRoles()
	outputs := []string{}
	for _, r := range roles {
		outputs = append(outputs, r.Subject)
	}
	t := Task{
		ID: "ownership." + subject + "." + o.Action, Subject: subject, Intent: o.Action,
		Channel: "identity", Operation: "ownership", Adapter: "ownerSettings", Shape: "one",
		Inputs: []Input{}, Outputs: outputs, Affects: []string{"ownership"},
	}
	switch o.Action {
	case "claim":
		t.Label, t.Effect, t.Confirm = "I own this organization too", "You’ll keep the Instance Owner role and take responsibility for the organization’s business access.", true
	case "defer":
		t.Label, t.Effect = "Decide later", "Leave the organization role unassigned. You can return to Ownership in Settings."
	case "assign", "transfer":
		role := organizationRole.Label
		if o.Scope == "instance" {
			role = instanceRole.Label
		}
		if o.Action == "assign" {
			t.Label, t.Effect = "Invite the "+role, "You’ll stay the Instance Owner. The recipient becomes the Organization Owner after accepting."
		} else {
			t.Label, t.Effect = "Transfer the "+role+" role", "You keep this role until the recipient accepts."
		}
		if len(roles) == 1 {
			t.Label, t.Effect = "Hand over the instance", "You stay the Owner until the recipient accepts. Then all of it is theirs at once, and you become a member with nothing ticked."
		}
		t.Effect += " Confirm with your passkey to send the invitation. It expires in 24 hours."
		t.Confirm = true
		if !o.Bound {
			t.Inputs = []Input{{Name: "email", Type: "email", Source: Person, Required: true, MaxLength: 254, Description: "Use the recipient’s own address. They’ll verify it before accepting."}}
		}
	case "cancel":
		t.Label, t.Effect, t.Confirm = "Cancel invitation", "The invitation link will stop working. Nothing else changes.", true
	case "snooze":
		t.Label, t.Effect = "Remind me in 30 days", "Keep both roles and show the reminder in 30 days."
	case "disable":
		t.Label, t.Effect, t.Confirm = "Turn off reminders", "You can turn reminders back on in Settings · Ownership. Other security notifications will continue.", true
	case "enable":
		t.Label, t.Effect = "Turn on reminders", "Resume the 30-day reminder while you hold both roles."
	}
	return t
}

// These two session builtins deliberately have no app grant. They operate
// exclusively on the verified person's own list and session. Never take an
// arbitrary account ID from a discovery request.
func sessionTasks(ctx context.Context, r Request) ([]Task, error) {
	members, err := r.Engine.PersonAccounts(ctx, r.Session.Person)
	NoteReadFailure(ctx, err)
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, name := range []string{"myAccounts", "accountSwitch"} {
		f, ok := r.Engine.Functions().Lookup(name)
		if !ok || !f.Enabled || f.ServerOnly || !f.IsBuiltin() || f.Origin != "unified:accounts/builtins.memql:"+name {
			continue
		}
		t := Task{ID: "accounts.list", Subject: "account", Intent: "list", Operation: name, Channel: "session", Effect: "List your accounts and the current selection.", Shape: "one", Inputs: []Input{}, Outputs: []string{"accounts", "sessionAccountId"}}
		if name == "accountSwitch" {
			if len(members) < 2 {
				continue
			}
			t.ID = "accounts.switch"
			t.Intent = "switch"
			t.Effect = "Switch this session to another account and reload access."
			t.Inputs = []Input{{Name: "accountId", Source: Previous, Type: "string", Required: true}}
			t.Outputs = []string{"accountId", "setBy"}
			t.Affects = []string{"myAccounts", "myApps", "appForMe"}
		}
		out = append(out, t)
	}
	if t, ok := organizationName(ctx, r); ok {
		out = append(out, t)
	}
	return out, nil
}

// organizationName offers the name of the one organization to whoever may change it where places
// decide, the Owner or a Manager in their own session. A Manager changes nothing else of its record.
func organizationName(ctx context.Context, r Request) (Task, bool) {
	const operation = "updateClientAccount"
	f, ok := r.Engine.DiscoverableFunction(ctx, operation)
	_, others := auth.RequirePersonSession(ctx)
	if !ok || others != nil || NeedsDataRight() || !r.Session.Account.Primary || f.Origin != "unified:accounts/mutations.memql" || f.ArgsSchema == nil {
		return Task{}, false
	}
	t := Task{ID: "accounts.rename", Subject: "organization", Intent: "rename", Operation: operation, Channel: "mutation",
		Effect: "Change the name of your organization.", Shape: "one", Outputs: []string{"name"}, Affects: []string{"myAccounts"}}
	for _, field := range f.ArgsSchema.Fields {
		switch field.Name {
		case "accountId":
			in := InputOf(field, Fixed)
			in.Value = r.Session.Account.AccountID
			t.Inputs = append(t.Inputs, in)
		case "name":
			in := InputOf(field, Person)
			in.Required = true
			t.Inputs = append(t.Inputs, in)
		}
	}
	return t, len(t.Inputs) == 2
}

func personalTasks() []Binding {
	// Prefer the self-scoped, summary queries. No subject or credential
	// identifier can be supplied by the caller.
	var tasks []Binding
	for _, read := range []struct {
		op, subject, effect, shape string
		fields                     []string
	}{
		{"currentUser", "profile", "Read your own profile.", "one", []string{"displayName", "firstName", "lastName", "primaryEmail", "avatar"}},
		{"authSessionsForSelf", "sessions", "Show your active sessions.", "many", []string{"source", "clientLabel", "assistant", "firstAuthenticatedAt", "lastActivityAt", "expiresAt"}},
		{"authSessionsForSelfIncludingRevoked", "session history", "Review your past and revoked sessions.", "many", []string{"source", "clientLabel", "assistant", "lastActivityAt", "expiresAt", "revokedAt"}},
		{"badgesForSelf", "badges", "List your badge labels and status.", "many", []string{"label", "active"}},
		{"passkeysForSelf", "passkeys", "List your passkeys without credential material.", "many", []string{"label", "active", "createdAt"}},
		{"signInIdentitiesForSelf", "sign-in methods", "Review your active sign-in methods.", "many", []string{"identityType", "label", "active"}},
		{"patIdentitiesForSelf", "personal tokens", "Review token labels, usage and status.", "many", []string{"label", "active", "lastUsedAt", "createdAt"}},
	} {
		tasks = append(tasks, Binding{Channel: "query", Operation: read.op, Subject: read.subject, Intent: "read", Effect: read.effect, Shape: read.shape, Outputs: read.fields})
	}
	return append(tasks,
		Binding{Channel: "mutation", Operation: "updateMyName", Subject: "profile", Intent: "edit", Effect: "Change your own name and display name.", Shape: "one",
			Inputs: map[string]string{"firstName": Person, "lastName": Person, "displayName": Person}, Outputs: []string{"firstName", "lastName", "displayName"}, Affects: []string{"currentUser"}},
		Binding{Channel: "mutation", Operation: "clearMyAvatar", Subject: "profile photo", Intent: "remove", Effect: "Remove your profile photo.", Shape: "one", Confirm: true, Outputs: []string{"avatar"}, Affects: []string{"currentUser"}})
}

// Only opens the handler. No identity mutation or credential material is
// part of the catalogue. Subject and last-method checks remain mandatory.
// It decides what the catalogue says and nothing that runs: a person's
// assistant is told what the person has, by title, to say what is theirs to
// do.
func personal(ctx context.Context, r Request) bool {
	person, _, err := Caller(ctx)
	return err == nil && memql.BareShortId(person) == r.Session.Person
}

// personalChange is personal for what changes something. The server takes a
// change only from somebody who may create data, by their role or by a grant to
// them or a group of theirs, also one to something of their own. The deletion of
// their account is personal: everybody asks for their own and calls it off.
//
// Where places decide, the server takes it from whoever it lets make this change
// of what is their own, and that is asked.
func personalChange(operation string) Check {
	return func(ctx context.Context, r Request) bool {
		return personal(ctx, r) && ByPlace(func() bool { return r.Engine.GlobalDataCapable(ctx, auth.VerbCreate) }, func() bool {
			_, may := r.Engine.DiscoverableFunction(ctx, operation)
			return may
		})
	}
}

// ownAccounts is for whoever keeps accounts of customers. Where places decide there is one
// organization, and nobody has any.
func ownAccounts(ctx context.Context, r Request) bool {
	return personal(ctx, r) && ByPlace(func() bool { return r.Engine.GlobalDataCapable(ctx, auth.VerbCreate) }, func() bool { return false })
}

// groupsShown is for whoever the lists of groups are for. Where places decide there are no groups.
func groupsShown(ctx context.Context, r Request) bool {
	return NeedsDataRight() && instanceCall("groupsForUser")(ctx, r)
}

// instanceGate is personal for what belongs to the instance and is for some
// roles. The instance's own account has it, and no client's.
func instanceGate(permits func(auth.UserContext) bool) Check {
	return func(ctx context.Context, r Request) bool {
		return r.Session.Account.Primary && personal(ctx, r) && permits(auth.UserContext{ID: r.Session.Person, Role: r.Session.Role})
	}
}

// bringsIn is instanceGate for what brings somebody into an account: an
// invitation, and the approval of an access request, which sends one. The lists
// of both are for some roles, and into which account the person may bring
// somebody is for each account to say.
//
// Where somebody else owns the organization, an owner of the instance may
// manage no account. They see neither entry then, although the Engine takes an
// invitation or an approval of theirs that gives a client's account a new
// owner.
//
// Where places decide both are for whoever may manage people. They invite into the
// one organization, which no account has a say in.
func bringsIn(permits func(auth.UserContext) bool) Check {
	return func(ctx context.Context, r Request) bool {
		return ByPlace(func() bool {
			invites, ok := r.Facts.(func() bool)
			return ok && instanceGate(permits)(ctx, r) && invites()
		}, func() bool {
			return r.Session.Account.Primary && personal(ctx, r) && Permitted(ctx, r.Engine, r.Session.Account.AccountID, "people/manage")
		})
	}
}

// invitesSomewhere is whether one of the person's accounts lets them invite. In
// the instance's own, a role that the instance made for itself can count as a
// viewer's, whatever its rank and its rights are. One answer asks the accounts
// once for both entries, and not at all when neither is for the person's role:
// the question waits for whoever is changing somebody's rights.
func invitesSomewhere(ctx context.Context, r Request) any {
	who := auth.UserContext{ID: r.Session.Person, Role: r.Session.Role}
	return sync.OnceValue(func() bool {
		accounts, err := r.Engine.PersonAccounts(ctx, r.Session.Person)
		if err != nil {
			NoteReadFailure(ctx, err)
			return false
		}
		return slices.ContainsFunc(accounts, func(account memql.PersonAccount) bool {
			// A client's account lets its managers invite, whatever their role in
			// the instance is. The instance's own also asks for the right to admit
			// people and for a role that ranks above a viewer's, the least it gives.
			if account.Primary && (!auth.CanAdmitPeople(who) || auth.MayAssignRole(who, auth.AssignOnInvitation, "", "", "viewer", nil) != auth.AssignAllowed) {
				return false
			}
			role, err := roleIn(ctx, r.Engine, account.AccountID)
			if err != nil {
				NoteReadFailure(ctx, err)
			}
			return auth.MayManageAccountMember(role, "", auth.AccountViewer)
		})
	})
}

// roleIn is the role that an account gives the person who asks, by the question
// that the Engine is asked before each invitation into it. An account answers
// who manages it, and somebody who does not has no role to invite with.
func roleIn(ctx context.Context, e *memql.MemQLEngine, account string) (auth.AccountRole, error) {
	result, err := e.Execute(ctx, "builtin accountAccess(accountId: "+parser.QuoteString(account)+")")
	if err != nil {
		if why := err.Error(); strings.HasPrefix(why, "account_access_refused:") || strings.HasPrefix(why, "account_unavailable:") {
			return "", nil
		}
		return "", err
	}
	rows := memql.MaterializeRows(result)
	if len(rows) != 1 {
		return "", errors.New("the account said nothing about the person")
	}
	role, _ := rows[0]["actorRole"].(string)
	return auth.AccountRole(role), nil
}

// instanceCall is instanceGate for whoever the Engine lets call an operation.
func instanceCall(operation string) Check {
	return func(ctx context.Context, r Request) bool {
		_, ok := r.Engine.DiscoverableFunction(ctx, operation)
		return ok && r.Session.Account.Primary && personal(ctx, r)
	}
}

// runsTheInstance is for whoever looks after how the instance runs: its owner, and where places
// decide whoever the Engine lets call the operation, who is the Owner or a Manager.
func runsTheInstance(operation string) Check {
	return func(ctx context.Context, r Request) bool {
		return ByPlace(func() bool { return instanceGate(auth.IsOwner)(ctx, r) }, func() bool { return instanceCall(operation)(ctx, r) })
	}
}

// These exact mutations are dependencies of personal ceremonies, not
// callable tasks. The server alone runs them: for a message of the person's
// stream that ends a session or registers or ends a badge, and for the identity
// service's page that adds a passkey. A newly registered credential operation
// cannot inherit that route from its name or from membership in the same
// workflow.
var identityCeremonies = map[string]string{
	"revokeAuthSession":     "sessions",
	"createPasskeyIdentity": "passkeys",
	"createBadgeIdentity":   "badges", "revokeBadgeIdentity": "badges",
}
