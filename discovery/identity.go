package discovery

import (
	"context"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

func init() {
	Register(App{Protected: []Protected{
		{ID: "sessions", Title: "Manage my signed-in sessions", Operations: "revokeAuthSession", Check: personal},
		{ID: "passkeys", Title: "Manage my passkeys", Operations: "createPasskeyIdentity renamePasskeyIdentity revokePasskeyIdentity", Check: personal},
		{ID: "badges", Title: "Manage my badges", Operations: "createBadgeIdentity revokeBadgeIdentity", Check: personal},
		{ID: "personalTokens", Title: "Manage my personal access tokens", Operations: "createPATIdentity revokePATIdentity", Check: personal},
		{ID: "activity", Title: "Review my sign-in activity", Operations: "authActivityForSelf", Check: personal},
		{ID: "avatar", Title: "Upload my profile photo", Operations: "setMyAvatar", Check: personal},
		{ID: "privacy", Title: "Manage my data and account deletion", Operations: "bumpUserDataExport scheduleAccountDeletion cancelScheduledDeletion", Check: personal},
		{ID: "admission", Title: "Review access requests", Operations: "accessRequestById pendingAccessRequests", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "invitations", Title: "Manage invitations", Operations: "invitationById pendingUserInvitations", Check: instanceGate(auth.CanAdmitPeople)},
		{ID: "directory", Title: "Manage people", Operations: "createUser searchUsers setUserDisplayName userById userCount userDisplayById", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "audit", Title: "Review security activity", Operations: "auditEventsBrowse auditEventsByActor auditEventsByTarget recentAuditEvents recentAuthActivity sessionsForSubjectAdmin", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "revocation", Title: "Review sessions and token revocation", Operations: "bumpUserRevocationEpoch patIdentitiesForUser patIdentityById", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "groups", Title: "Review group membership", Operations: "groupsAll groupsBrowse groupById groupsForUser groupsForAccount membersOfGroup", Check: instanceGate(auth.CanManageGroup)},
		{ID: "accounts", Title: "Manage accounts", Operations: "accountById accounts archiveAccount createAccount updateAccount", Check: instanceGate(auth.AtLeastAdmin)},
		{ID: "configuration", Title: "Review instance configuration", Operations: "clusterSettingsCurrent updateClusterSettings createOAuthClient setAuthoredAutomationsEnabled", Check: instanceGate(auth.IsOwner)},
		{ID: "machines", Title: "Review machine credentials", Operations: "nodeTokenIdentitiesAdmin createNodeTokenIdentity revokeNodeTokenIdentity", Check: instanceGate(auth.AtLeastAdmin)},
	},
		ID: "identity", Domain: "identity", Name: "Identity", Purpose: "Manage personal settings and ownership.", Resource: "app:interface", Pages: identityPages,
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

func bindOwnership(e *memql.MemQLEngine, d *Description, plan memql.OwnershipPlan) bool {
	required, ok := e.OwnershipConcepts()
	if !ok {
		return false
	}
	d.OwnerRevision = plan.Revision
	d.OwnerRoles = []OwnerRole{instanceRole, organizationRole}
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
	t := Task{
		ID: "ownership." + subject + "." + o.Action, Subject: subject, Intent: o.Action,
		Channel: "identity", Operation: "ownership", Adapter: "ownerSettings", Shape: "one",
		Inputs: []Input{}, Outputs: []string{instanceRole.Subject, organizationRole.Subject}, Affects: []string{"ownership"},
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
		t.Effect += " Confirm with your passkey to send the invitation. It expires in 24 hours."
		t.Confirm = true
		if !o.Bound {
			t.Inputs = []Input{{Name: "email", Type: "email", Source: Person, Required: true, MaxLength: 254, Description: "Use the recipient’s own address. They’ll verify it before accepting."}}
		}
	case "cancel":
		t.Label, t.Effect, t.Confirm = "Cancel invitation", "The invitation link will stop working. The current assignments will stay in place.", true
	case "snooze":
		t.Label, t.Effect = "Remind me in 30 days", "Keep both roles and show the reminder in 30 days."
	case "disable":
		t.Label, t.Effect, t.Confirm = "Turn off reminders", "You can turn reminders back on in Settings · Ownership. Other security notifications will continue.", true
	case "enable":
		t.Label, t.Effect = "Turn on reminders", "Resume the 30-day reminder while you hold both roles."
	}
	return t
}

// ownershipOffers are the offers the engine's ownership plan makes: the
// actions on the organization's ownership, and those that name the role
// they send or cancel.
var ownershipOffers = []memql.OwnershipOffer{
	{Action: "claim"}, {Action: "defer"},
	{Action: "assign", Scope: "organization"}, {Action: "assign", Scope: "instance"},
	{Action: "transfer", Scope: "organization"}, {Action: "transfer", Scope: "instance"},
	{Action: "cancel", Scope: "organization"}, {Action: "cancel", Scope: "instance"},
	{Action: "snooze"}, {Action: "disable"}, {Action: "enable"},
}

// identityExtraTaskIDs are the tasks Identity's answer may carry beyond its
// bindings: the session's account tasks and one for each ownership offer.
func identityExtraTaskIDs() []string {
	return append([]string{"accounts.list", "accounts.switch"}, ownershipTaskIDs()...)
}

func ownershipTaskIDs() []string {
	var ids []string
	for _, o := range ownershipOffers {
		ids = append(ids, ownershipTask(o).ID)
	}
	return ids
}

// Every task and workflow of Identity is on one of its pages: the person's
// own first, then the ones that manage the account or the instance.
var identityPages = []Page{
	{ID: "profile", Name: "Profile", Tasks: []string{"currentUser.read", "updateMyName.edit", "clearMyAvatar.remove"}, Workflows: []string{"identity.avatar"}},
	{ID: "sessions", Name: "Sessions", Tasks: []string{"authSessionsForSelf.read", "authSessionsForSelfIncludingRevoked.read"}, Workflows: []string{"identity.sessions"}},
	{ID: "activity", Name: "Sign-in activity", Workflows: []string{"identity.activity"}},
	{ID: "passkeys", Name: "Passkeys", Tasks: []string{"passkeysForSelf.read"}, Workflows: []string{"identity.passkeys"}},
	{ID: "badges", Name: "Badges", Tasks: []string{"badgesForSelf.read"}, Workflows: []string{"identity.badges"}},
	{ID: "personalTokens", Name: "Personal tokens", Tasks: []string{"patIdentitiesForSelf.read"}, Workflows: []string{"identity.personalTokens"}},
	{ID: "signInMethods", Name: "Sign-in methods", Tasks: []string{"signInIdentitiesForSelf.read"}},
	{ID: "preferences", Name: "Preferences", Tasks: []string{"updateMyPreferences.edit"}},
	{ID: "privacy", Name: "Data and account deletion", Workflows: []string{"identity.privacy"}},
	{ID: "myAccounts", Name: "Your accounts", Tasks: []string{"accounts.list", "accounts.switch"}},
	{ID: "ownership", Name: "Ownership", Tasks: ownershipTaskIDs()},
	{ID: "admission", Name: "Access requests", Workflows: []string{"identity.admission"}},
	{ID: "invitations", Name: "Invitations", Workflows: []string{"identity.invitations"}},
	{ID: "directory", Name: "People", Workflows: []string{"identity.directory"}},
	{ID: "audit", Name: "Security activity", Workflows: []string{"identity.audit"}},
	{ID: "revocation", Name: "Sessions and token revocation", Workflows: []string{"identity.revocation"}},
	{ID: "groups", Name: "Group membership", Workflows: []string{"identity.groups"}},
	{ID: "accounts", Name: "Accounts", Workflows: []string{"identity.accounts"}},
	{ID: "configuration", Name: "Instance configuration", Workflows: []string{"identity.configuration"}},
	{ID: "machines", Name: "Machine credentials", Workflows: []string{"identity.machines"}},
}

// Identity's carried tasks and the ownership plan are reached through these
// variables, so that a test can see who reaches them.
var (
	identityCarried = identityExtras
	ownershipPlan   = func(ctx context.Context, e *memql.MemQLEngine) (memql.OwnershipPlan, error) {
		return e.OwnershipPlan(ctx)
	}
)

// identityExtras adds to Identity's answer the session's account tasks and,
// in the primary account, the ownership offers.
func identityExtras(ctx context.Context, e *memql.MemQLEngine, r Request, d *Description) error {
	accountTasks, err := sessionTasks(ctx, r)
	if err != nil {
		return err
	}
	d.Tasks = append(d.Tasks, accountTasks...)
	if !r.Session.Account.Primary {
		return nil
	}
	plan, err := ownershipPlan(ctx, e)
	if err != nil {
		return err
	}
	if plan.Revision != "" && !bindOwnership(e, d, plan) {
		return memql.ErrCapabilityNotHeld
	}
	return nil
}

// These two session builtins deliberately have no app grant. They operate
// exclusively on the verified person's own list and session. Never take an
// arbitrary account ID from a discovery request.
func sessionTasks(ctx context.Context, r Request) ([]Task, error) {
	members, err := r.Engine.PersonAccounts(ctx, r.Session.Person)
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
	return out, nil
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
		{"authSessionsForSelf", "sessions", "Show your active sessions.", "many", []string{"source", "clientLabel", "firstAuthenticatedAt", "lastActivityAt", "expiresAt"}},
		{"authSessionsForSelfIncludingRevoked", "session history", "Review your past and revoked sessions.", "many", []string{"source", "clientLabel", "lastActivityAt", "expiresAt", "revokedAt"}},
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
func personal(ctx context.Context, r Request) bool {
	person, err := auth.RequirePersonSession(ctx)
	return err == nil && memql.BareShortId(person) == r.Session.Person
}
func instanceGate(permits func(auth.UserContext) bool) Check {
	return func(ctx context.Context, r Request) bool {
		return personal(ctx, r) && r.Session.Account.Primary && permits(auth.UserContext{ID: r.Session.Person, Role: r.Session.Role})
	}
}

// These exact mutations are dependencies of personal ceremonies, not
// callable tasks. A newly registered credential operation cannot inherit
// that route from its name or from membership in the same workflow.
var identityCeremonies = map[string]string{
	"revokeAuthSession":     "sessions",
	"createPasskeyIdentity": "passkeys", "renamePasskeyIdentity": "passkeys", "revokePasskeyIdentity": "passkeys",
	"createBadgeIdentity": "badges", "revokeBadgeIdentity": "badges",
	"createPATIdentity": "personalTokens", "revokePATIdentity": "personalTokens",
}
