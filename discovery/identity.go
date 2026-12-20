package discovery

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
)

func init() {
	Register(App{ID: "identity", Domain: "identity", Name: "Identity", Purpose: "Manage personal settings and ownership.", Resource: "app:interface",
		Tasks: append(personalTasks(), Binding{
			Channel: "mutation", Operation: "updateMyPreferences",
			Subject: "preferences", Intent: "edit",
			Effect: "Update your language, notifications or time zone.", Shape: "one",
			Inputs:  map[string]string{"language": Person, "notifications": Person, "timezone": Person},
			Outputs: []string{"preferences"}})})
}

func ownershipTask(o memql.OwnershipOffer) Task {
	effects := map[string]string{
		"assign":   "Invite the first Organization Owner. The Instance Owner stays in place.",
		"transfer": "Transfer this role only after the recipient accepts.",
		"claim":    "Hold both ownership roles.",
		"defer":    "Leave the organization role unassigned.",
		"cancel":   "Withdraw the pending invitation.",
		"snooze":   "Remind me again in 30 days.",
		"enable":   "Resume ownership reminders.",
		"disable":  "Stop ownership reminders.",
	}
	subject := o.Scope
	if subject == "" {
		subject = "ownership"
	}
	t := Task{
		ID:      "ownership." + subject + "." + o.Action,
		Subject: subject, Intent: o.Action,
		Effect:  effects[o.Action],
		Channel: "identity", Operation: "ownership", Shape: "one",
		Inputs:  []Input{},
		Outputs: []string{"instance", "organization"},
		Affects: []string{"ownership"},
	}
	if o.Action == "assign" || o.Action == "transfer" {
		t.Confirm = true
		if !o.Bound {
			t.Inputs = append(t.Inputs, Input{Name: "email", Type: "email", Source: Person, Required: true})
		}
	}
	return t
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
