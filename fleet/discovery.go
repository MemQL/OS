package fleet

import (
	"context"
	"encoding/json"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "pair", Title: "Pair a machine with a one-use code", Operations: "fleetPairCode", Check: fleetArea(queue.Machines)},
		{ID: "share", Title: "Choose who may use this machine", Operations: "fleetShare", Check: func(ctx context.Context, r discovery.Request) bool {
			return ownsMachine(ctx, r) && fleetArea(queue.Lend)(ctx, r)
		}},
	},

		RecordType: "machine", Inspect: inspectMachine, Kinds: objectKinds, Pages: ownPages,
		ID: "fleet", Domain: "fleet", Provider: "fleet", Name: "Fleet",
		Purpose:  "Inspect machines and manage your own.",
		Resource: "app:fleet",
		Check:    fleetArea(queue.Read), Tasks: []discovery.Binding{
			settingsTask("read"), settingsTask("models"), settingsTask("limits"),
			{Channel: "builtin", Operation: "fleetPause", Subject: "machine", Intent: "pause", Effect: "Stop assigning work to this machine.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"id": discovery.Record, "paused": discovery.Fixed}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Variants: pauseChoice},
			{Channel: "builtin", Operation: "fleetPrivate", Subject: "machine", Intent: "private", Effect: "End sharing for this machine.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: func(ctx context.Context, r discovery.Request) bool {
					m, _ := r.Facts.(machineChoices)
					return m.own && m.shared
				}},
			{Channel: "builtin", Operation: "fleetRevoke", Subject: "machine", Intent: "revoke", Effect: "Disconnect your machine and revoke its credentials.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: ownsMachine},
			{Channel: "builtin", Operation: "fleetManageRevoke", Subject: "machine", Intent: "revoke", Effect: "Revoke the selected account machine.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: func(ctx context.Context, r discovery.Request) bool {
					m, _ := r.Facts.(machineChoices)
					return !m.own && m.manage
				}},
			{
				Channel: "builtin", Operation: "fleetMachines",
				Subject: "machine", Intent: "list",
				Effect: "List machines visible in the current account.", Shape: "many",
				Outputs: []string{"machines"},
			},
			{
				Channel: "builtin", Operation: "fleetRename",
				Subject: "machine", Intent: "rename",
				Form:  &discovery.Form{Method: "rename", Resource: "app:fleet/machines", UseDescription: true},
				Shape: "one", RequiresRecord: true,
				Check: ownsMachine, Confirm: true,
				Variants: func(_ context.Context, r discovery.Request) []discovery.Variant {
					m, ok := r.Facts.(machineChoices)
					if !ok || !m.own {
						return nil
					}
					return []discovery.Variant{{Fixed: map[string]any{"expectedVersion": m.labelVersion}}}
				},
				Inputs:  map[string]string{"id": discovery.Record, "name": discovery.Person, "expectedVersion": discovery.Fixed},
				Outputs: []string{"ok"},
				Affects: []string{"fleetMachines"},
			},
		}})
}

// A machine has no read of its own: each entry of the machines list answers
// for one. A revoked machine is still listed to its owner and to managers,
// and keeps whatever paused held, so revoked names its state first. It is
// never online again, and nothing pauses, resumes, revokes or pairs it again.
var objectKinds = []discovery.Kind{{
	ID: "machine", Name: "machine", Plural: "machines", List: "fleetMachines.list", Rows: "machines",
	Title: "name", States: []discovery.State{
		{Field: "revoked", Values: []discovery.Value{
			{Value: true, Meaning: "Revoked: disconnected, with its credentials revoked"},
		}},
		{Field: "paused", Values: []discovery.Value{
			{Value: false, Meaning: "Not paused: work may be assigned to it while it is online"},
			{Value: true, Meaning: "Paused: no work is assigned to it until it is resumed"},
		}},
	},
	Changes: []string{"fleetPause.pause", "fleetPause.resume", "fleetRevoke.revoke", "fleetManageRevoke.revoke"},
	Final:   []string{"fleetRevoke.revoke", "fleetManageRevoke.revoke"},
}}

// The ordinary queue transaction also creates an account and sweeps old
// entries. Discovery only reads the selected machine and checks its owner.
func inspectMachine(ctx context.Context, r discovery.Request) any {
	p, ok := r.Engine.IntegrationByName("fleet").(*provider)
	if !ok || p.db == nil {
		return nil
	}
	a, err := p.actor(ctx)
	if err != nil || a.Account != r.Session.Account.AccountID || a.Person != r.Session.Person {
		return nil
	}
	access, err := p.resolve(ctx, a)
	if err != nil || !access.Allows(queue.Machines) && !access.Allows(queue.Manage) {
		return nil
	}
	var data []byte
	var machine queue.StoredMachine
	if p.db.QueryRowContext(ctx, "SELECT payload FROM fleet_machine WHERE account=$1 AND id=$2", a.Account, r.Target.ID).Scan(&data) != nil || json.Unmarshal(data, &machine) != nil {
		return nil
	}
	if machine.Agent != (queue.Agent{Account: a.Account, ID: r.Target.ID}) || machine.Revoked {
		return nil
	}
	return machineChoices{labelVersion: queue.LabelVersion(machine.Name), own: machine.Owner == a && access.Allows(queue.Machines), manage: access.Allows(queue.Manage), paused: machine.Paused, shared: machine.Share.Everyone || len(machine.Share.People)+len(machine.Share.Groups) > 0}
}

type machineChoices struct {
	labelVersion                string
	own, manage, paused, shared bool
}

func ownsMachine(_ context.Context, r discovery.Request) bool {
	m, _ := r.Facts.(machineChoices)
	return m.own
}
func pauseChoice(_ context.Context, r discovery.Request) []discovery.Variant {
	m, _ := r.Facts.(machineChoices)
	if !m.own {
		return nil
	}
	v := discovery.Variant{Fixed: map[string]any{"paused": !m.paused}}
	if m.paused {
		v.Intent = "resume"
		v.Effect = "Allow this machine to receive work again."
	}
	return []discovery.Variant{v}
}

// Checking authority must not open a queue session. That would initialize
// state and sweep jobs even when the caller only asked for the catalogue.
func settingsTask(intent string) discovery.Binding {
	effect := map[string]string{"read": "Review model assignments and limits.", "models": "Replace model assignments for all sizes. Keep the current limits.", "limits": "Change queue limits without changing model assignments."}[intent]
	return discovery.Binding{Channel: "builtin", Adapter: "settings", Operation: "fleetSettings", Subject: "fleet settings", Intent: intent, Effect: effect, Shape: "one",
		Inputs: map[string]string{"models": discovery.Adapter, "limits": discovery.Adapter}, Outputs: []string{"settings"}, Confirm: intent != "read",
		Variants: func(ctx context.Context, r discovery.Request) []discovery.Variant {
			if !fleetArea(queue.Manage)(ctx, r) {
				return nil
			}
			switch intent {
			case "read":
				return []discovery.Variant{{Omit: []string{"models", "limits"}}}
			case "models":
				return []discovery.Variant{{Omit: []string{"limits"}, Require: []string{"models"}}}
			case "limits":
				return []discovery.Variant{{Omit: []string{"models"}, Require: []string{"limits"}}}
			}
			return nil
		}}
}

func fleetArea(area queue.Area) discovery.Check {
	return func(ctx context.Context, r discovery.Request) bool {
		p, ok := r.Engine.IntegrationByName("fleet").(*provider)
		if !ok || p.db == nil {
			return false
		}
		a, err := p.actor(ctx)
		if err != nil || a.Account != r.Session.Account.AccountID || a.Person != r.Session.Person {
			return false
		}
		access, err := p.resolve(ctx, a)
		return err == nil && access.Allows(area)
	}
}

// The fleet's settings and the protected workflows are the app's own pages.
// Pairing keeps its whole title: its object alone would name a machine.
var ownPages = []discovery.Page{
	{ID: "settings", Name: "Fleet settings", Tasks: []string{"fleetSettings.read", "fleetSettings.models", "fleetSettings.limits"}},
	{ID: "pair", Name: "Pair a machine with a one-use code", Workflows: []string{"fleet.pair"}},
	{ID: "share", Name: "Who may use this machine", Workflows: []string{"fleet.share"}},
}
