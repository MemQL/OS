package fleet

import (
	"context"
	"encoding/json"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

func init() {
	discovery.Register(discovery.App{
		Protected: []discovery.Protected{
			{ID: "pair", Title: "Pair a machine with a one-use code", Operations: "fleetPairCode", Check: fleetArea(queue.Machines)},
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
			{Channel: "builtin", Operation: "fleetRename", Subject: "machine", Intent: "rename", Effect: "Give this machine another name. Access and sharing stay the same.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"id": discovery.Record, "name": discovery.Person}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: ownsMachine,
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{}}},
			{Channel: "builtin", Operation: "fleetLend", Subject: "machine", Intent: "share", Effect: "Let one person or group of fleetRecipients use inference on this machine. The others keep theirs. " + noAppYet, Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs:  map[string]string{"id": discovery.Record, "capability": discovery.Person, "kind": discovery.Person, "who": discovery.Person},
				Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: func(ctx context.Context, r discovery.Request) bool {
					m, _ := r.Facts.(machineChoices)
					return m.own && m.lend
				}, Variants: withoutGroups(discovery.Variant{Effect: "Let one person of fleetRecipients use inference on this machine. The others keep theirs. " + noAppYet,
					Choices: map[string][]any{"kind": {string(queue.Person)}}}),
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "fleetLendSays", Refusals: []discovery.OfferedRefusal{ownAddress}}}},
			{Channel: "builtin", Operation: "fleetUnlend", Subject: "machine", Intent: "unshare", Effect: "Stop sharing at once with one person, one group or everyone. Whoever has it through a group too keeps it.", Shape: "one", RequiresRecord: true,
				Inputs:  map[string]string{"id": discovery.Record, "capability": discovery.Person, "kind": discovery.Person, "who": discovery.Person},
				Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: ownsMachine,
				Variants: withoutGroups(discovery.Variant{Effect: "Stop sharing at once with one person, one group or everyone."}),
				Offered:  &discovery.Offered{Action: &discovery.OfferedAction{}}},
			{Channel: "builtin", Operation: "fleetRemove", Subject: "machine", Intent: "remove", Effect: "Remove this machine for good. To use it again, its owner disconnects it on the machine too and adds it again.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: mayRemove,
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "fleetRemoveSays"}}},
			{
				Channel: "builtin", Operation: "fleetMachines",
				Subject: "machine", Intent: "list",
				Effect: "List machines visible in the current account.", Shape: "many",
				Inputs: map[string]string{"after": discovery.Cursor}, Outputs: []string{"machines", "next"},
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "machines", Key: "agent.ID", Next: "next", After: "after", SaysCut: true,
					Fields: []discovery.OfferedField{
						{Name: "name", Says: "Its name, which its owner can change; two machines can have the same one."},
						{Name: "state", Says: "What it does: ready, working, needs_model (no tested model of it is chosen), paused or offline."},
						{Name: "online", Says: "Whether it was in touch in the last minutes; always false while paused is true."},
						{Name: "available", Says: "Whether it can get work, busy or not; false when online is false, or when it has no tested model that is chosen for a size of work."},
						{Name: "paused", Says: "Whether its owner paused it here: it gets no work until they resume it; a pause made on the machine itself shows as online false."},
						{Name: "seen", Says: "When it was last in touch, in UTC; null soon after online turns false, and for a machine that is only shared with the person."},
						{Name: "mine", Says: "Whether it is the person's own."},
						{Name: "owner", Says: "Its owner's name; null when they are gone."},
						{Name: "chip", Says: "Its chip; null, like memory, system, version and models, when only shared with the person."},
						{Name: "memory", Says: "Its memory in GiB."},
						{Name: "system", Says: "Its operating system when it was added."},
						{Name: "version", Says: "Its program's version when it was added."},
						{Name: "models", Says: "Its tested models, each with the sizes of work it is chosen for: small, medium or large."},
						{Name: "capabilities", Says: "What it can do; exists: Fleet has it, shareable: it can be shared, shares: with whom, null when only shared with the person, note: say this with it."},
					}}},
			},
			{Channel: "builtin", Operation: "fleetRecipients", Subject: "recipient", Intent: "list", Effect: "List the people and groups a machine can be shared with.", Shape: "many", Outputs: []string{"recipients"}, Check: fleetArea(queue.Lend),
				Variants: withoutGroups(discovery.Variant{Effect: "List the people a machine can be shared with."}),
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "recipients", Key: "id", ReadAgainSeconds: 300, ByPlace: map[string]string{
					"kind":   "person; the record is this, a dot and the id that fleetLend takes as who.",
					"detail": "A person's email address, or their place on the team.",
				}, Fields: []discovery.OfferedField{
					{Name: "kind", Says: "person or group; the record is this, a dot and the id that fleetLend takes as who."},
					{Name: "name", Says: "The name; two can have the same one."},
					{Name: "detail", Says: "A person's email address, or how many are in the group."},
				}}}},
			{Channel: "builtin", Operation: "fleetModels", Subject: "model", Intent: "list", Effect: "List which models do which size of work in the whole account.", Shape: "many", Outputs: []string{"sizes"}, Check: fleetArea(queue.Manage),
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "sizes", Key: "size", Fields: []discovery.OfferedField{
					{Name: "size", Says: "The size of work: small, medium or large."},
					{Name: "models", Says: "The models chosen for it, the preferred one first."},
					{Name: "offered", Says: "The account's other tested models, also those chosen for another size."},
				}}}},
			modelTask("use", "Use a model for a size of work in the whole account. It leaves the size it had."),
			modelTask("stop", "Stop using a model for a size of work in the whole account."),
			{Channel: "builtin", Operation: "fleetChanges", Subject: "machine", Intent: "wait", Effect: "Wait until the list of machines changes, for up to 25 seconds.", Shape: "one",
				Inputs: map[string]string{"after": discovery.Person}, Outputs: []string{"mark"},
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "changes", Key: "id", ReadAgainSeconds: 1, Fields: []discovery.OfferedField{
					{Name: "mark", Says: "The list now, without seen; pass it as after to wait for a change; the same one at once: too many wait, so read the list now and then."},
				}}}},
			{Channel: "builtin", Operation: "fleetWorkstations", Subject: "workstation", Intent: "list", Shape: "one",
				Effect: "List workstation platforms, profiles and your reservations.", Check: fleetArea(queue.Machines),
				Outputs: []string{"ok", "version", "platforms", "profiles", "workstations"},
			},
			{Channel: "builtin", Operation: "fleetWorkstationProfile", Subject: "workstation", Intent: "save", Shape: "one",
				Effect: "Save a non-secret workstation profile at its current revision.", Check: fleetArea(queue.Manage), Inputs: map[string]string{"profile": discovery.Adapter, "revision": discovery.Person}, Adapter: "workstationProfile", Confirm: true,
				Outputs: []string{"ok", "code", "profile"}, Affects: []string{"fleetWorkstations"}},
			{Channel: "builtin", Operation: "fleetWorkstationReserve", Subject: "workstation", Intent: "create", Shape: "one",
				Effect: "Reserve a unique workstation name once for this request.", Check: fleetArea(queue.Machines), Inputs: map[string]string{"requestId": discovery.Person, "platform": discovery.Person, "arch": discovery.Person, "profileId": discovery.Person, "revision": discovery.Person},
				Outputs: []string{"ok", "code", "workstation"}, Affects: []string{"fleetWorkstations"}},
			{Channel: "builtin", Operation: "fleetWorkstationDownload", Subject: "workstation", Intent: "prepare", Shape: "one",
				Effect: "Prepare a temporary download for your pending workstation.", Check: fleetArea(queue.Machines), Inputs: map[string]string{"id": discovery.Person, "generation": discovery.Person},
				Outputs: []string{"ok", "code", "workstation", "download"}, Affects: []string{"fleetWorkstations"}},
			{Channel: "builtin", Operation: "fleetWorkstationCancel", Subject: "workstation", Intent: "cancel", Shape: "one",
				Effect: "Cancel pending media without removing the enrolled machine.", Check: fleetArea(queue.Machines), Inputs: map[string]string{"id": discovery.Person, "generation": discovery.Person},
				Outputs: []string{"ok", "code", "workstation"}, Affects: []string{"fleetWorkstations"}},
			{Channel: "builtin", Operation: "fleetWorkstationRebuild", Subject: "workstation", Intent: "prepare", Shape: "one",
				Effect: "Prepare replacement media after a verified final backup, or reopen enrollment only for an installed replacement. This cannot erase a machine.", Check: fleetArea(queue.Machines), Inputs: map[string]string{"id": discovery.Person, "generation": discovery.Person, "requestId": discovery.Person, "resumeEnrollment": discovery.Person},
				Outputs: []string{"ok", "code", "workstation"}, Affects: []string{"fleetWorkstations"}},
			{Channel: "builtin", Operation: "fleetExpect", Subject: "machine", Intent: "add", Effect: "Let one machine join your fleet here in the next 30 minutes. It joins once you approve it with your passkey.", Shape: "one",
				Inputs: map[string]string{"name": discovery.Person}, Outputs: []string{"ok"}, Affects: []string{"fleetExpected"}, Check: fleetArea(queue.Machines),
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Refusals: []discovery.OfferedRefusal{ownAddress}}}},
			{Channel: "builtin", Operation: "fleetExpected", Subject: "machine", Intent: "status", Effect: "See whether a machine can be added now, and how.", Shape: "one",
				Outputs: []string{"open", "until", "name", "command", "why", "needs"}, Check: fleetArea(queue.Machines),
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{ReadAgainSeconds: 5, Fields: []discovery.OfferedField{
					{Name: "open", Says: "Whether a machine can join now: the person pressed add here in the last 30 minutes, and none joined since."},
					{Name: "until", Says: "When that ends, in UTC; null while open is false."},
					{Name: "name", Says: "The name chosen for the machine; null when it names itself, or open is false."},
					{Name: "command", Says: "What the person types in Terminal on the Mac they add; null when none can be added here."},
					{Name: "why", Says: "Why there is no command, as a sentence for the person; null when there is one."},
					{Name: "needs", Says: "What a machine needs to join, as a list of short phrases."},
				}}}},
		}})
}

// withoutGroups is how a task is offered where a group borrows nothing. Elsewhere it is as it is.
func withoutGroups(v discovery.Variant) func(context.Context, discovery.Request) []discovery.Variant {
	return func(context.Context, discovery.Request) []discovery.Variant {
		if groupsBorrow() {
			return []discovery.Variant{{}}
		}
		return []discovery.Variant{v}
	}
}

// modelTask is one of the two things to do with a model. The operation is one,
// so that both keep to one rule.
func modelTask(intent, effect string) discovery.Binding {
	return discovery.Binding{Channel: "builtin", Operation: "fleetModelUse", Subject: "model", Intent: intent, Effect: effect, Shape: "one",
		Inputs:  map[string]string{"size": discovery.Person, "model": discovery.Person, "chosen": discovery.Fixed},
		Outputs: []string{"ok"}, Affects: []string{"fleetModels", "fleetMachines"},
		Variants: func(ctx context.Context, r discovery.Request) []discovery.Variant {
			if !fleetArea(queue.Manage)(ctx, r) {
				return nil
			}
			return []discovery.Variant{{Fixed: map[string]any{"chosen": intent == "use"}}}
		},
		Offered: &discovery.Offered{Action: &discovery.OfferedAction{}}}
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
	// Everything that is done with one machine needs this right.
	if err != nil || !access.Allows(queue.Machines) {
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
	m := machineChoices{own: machine.Owner == a, lend: access.Allows(queue.Lend), manage: access.Allows(queue.Manage), paused: machine.Paused}
	if m.own && m.paused {
		m.rebuilding, err = workstationLocked(ctx, p.db, machine.Agent, p.now())
		discovery.NoteReadFailure(ctx, err)
		if err != nil {
			return nil
		}
	}
	return m
}

type machineChoices struct{ own, lend, manage, paused, rebuilding bool }

func ownsMachine(_ context.Context, r discovery.Request) bool {
	m, _ := r.Facts.(machineChoices)
	return m.own
}

// mayRemove is for its owner, and for whoever manages the fleet.
func mayRemove(_ context.Context, r discovery.Request) bool {
	m, _ := r.Facts.(machineChoices)
	return m.own || m.manage
}

// resume is the form fleetPause takes for a machine that is paused.
var resume = discovery.OfferedIntent{Intent: "resume", Effect: "Allow work again. It may take five minutes. Resuming ends the option to finish an interrupted rebuild."}

func pauseChoice(_ context.Context, r discovery.Request) []discovery.Variant {
	m, _ := r.Facts.(machineChoices)
	if !m.own || m.rebuilding {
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
