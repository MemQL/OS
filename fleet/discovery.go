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

		RecordType: "machine", Inspect: inspectMachine,
		ID: "fleet", Domain: "fleet", Provider: "fleet", Name: "Fleet",
		Purpose:  "Inspect machines and manage your own.",
		Resource: "app:fleet",
		Check:    fleetArea(queue.Read), Tasks: []discovery.Binding{
			settingsTask("read"), settingsTask("models"), settingsTask("limits"),
			{Channel: "builtin", Operation: "fleetPause", Subject: "machine", Intent: "pause", Effect: "Stop assigning work to this machine. The job it is working on is taken back and waits for a machine. It fails when none takes it in time, or at once if this was its last try.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"id": discovery.Record, "paused": discovery.Fixed}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Variants: pauseChoice,
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Intents: []discovery.OfferedIntent{resume}}}},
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
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "machines", Key: "agent.ID",
					Fields: []discovery.OfferedField{
						{Name: "name", Says: "The machine's name, which its owner can change; two machines can have the same one."},
						{Name: "online", Says: "Whether its program has been in touch in the last minutes; always false while paused or revoked is true, so false does not mean that it is switched off."},
						{Name: "available", Says: "Whether it can be given work, busy or not; false when online is false, or when it has no tested AI model that the account's Fleet settings name."},
						{Name: "paused", Says: "Whether its owner paused it here, so that it gets no work until they resume it; a pause made on the machine itself shows as online false."},
						{Name: "revoked", Says: "Whether its access was taken away for good; to get work again it has to be paired again, as a new machine."},
						{Name: "seen", Says: "When its program was last in touch, in UTC; null soon after online turns false, so also while paused, and for a machine that is only shared with the person."},
					}}},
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
	discovery.NoteReadFailure(ctx, err)
	if err != nil || !access.Allows(queue.Machines) && !access.Allows(queue.Manage) {
		return nil
	}
	var data []byte
	var machine queue.StoredMachine
	err = p.db.QueryRowContext(ctx, "SELECT payload FROM fleet_machine WHERE account=$1 AND id=$2", a.Account, r.Target.ID).Scan(&data)
	discovery.NoteReadFailure(ctx, err)
	if err != nil || json.Unmarshal(data, &machine) != nil {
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

// resume is the form fleetPause takes for a machine that is paused.
var resume = discovery.OfferedIntent{Intent: "resume", Effect: "Allow this machine to receive work again. It can take five minutes until the machine asks for work."}

func pauseChoice(_ context.Context, r discovery.Request) []discovery.Variant {
	m, _ := r.Facts.(machineChoices)
	if !m.own {
		return nil
	}
	v := discovery.Variant{Fixed: map[string]any{"paused": !m.paused}}
	if m.paused {
		v.Intent, v.Effect = resume.Intent, resume.Effect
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
		discovery.NoteReadFailure(ctx, err)
		return err == nil && access.Allows(area)
	}
}
