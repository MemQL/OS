package discovery

import "github.com/MemQL/Engine/component/memql"

func init() {
	Register(App{ID: "identity", Domain: "identity", Name: "Identity", Purpose: "Manage personal settings and ownership.", Resource: "app:interface",
		Tasks: []Binding{
			{
				Channel: "mutation", Operation: "updateMyPreferences",
				Subject: "preferences", Intent: "edit",
				Effect: "Update your language, notifications or time zone.", Shape: "one",
				Inputs:  map[string]string{"language": Person, "notifications": Person, "timezone": Person},
				Outputs: []string{"preferences"}}}})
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
