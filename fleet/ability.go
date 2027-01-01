package fleet

import (
	"context"
	"encoding/json"

	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
)

// ability.go -- what a machine can be used for. The queue knows the models that a
// machine offers at this moment. Its program says besides whether it can run models
// and host a workbench locally, and how far it is with getting ready. It says
// so in fixed words, and the sentences that a person reads are made here.

// able keeps what a machine says that it can be used for. It says that with every
// request for work, and nothing is written while it stays the same.
func (s *session) able(ctx context.Context, id queue.Agent, can *contract.Ability, running string) error {
	if can == nil {
		// An older worker may have taken over this pairing. Its predecessor's
		// release and readiness are no longer current.
		if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_ability WHERE account=$1 AND id=$2", id.Account, id.ID); err != nil {
			return unavailable
		}
		return nil
	}
	// This queue does not schedule extensions. Do not keep their inventory.
	report := *can
	report.Extensions = nil
	said, _ := json.Marshal(report)
	if _, err := s.tx.ExecContext(ctx, `INSERT INTO fleet_ability(account,id,payload,cockpit_version) VALUES($1,$2,$3,$4)
 ON CONFLICT(account,id) DO UPDATE SET payload=excluded.payload, cockpit_version=excluded.cockpit_version
 WHERE fleet_ability.payload<>excluded.payload OR fleet_ability.cockpit_version<>excluded.cockpit_version`, id.Account, id.ID, string(said), running); err != nil {
		return unavailable
	}
	return nil
}

type reportedAbility struct {
	contract.Ability
	Cockpit *cockpitRow `json:"cockpit,omitempty"`
}

// abilities are what the machines of the account have said, by their ids. There is
// none for a machine whose program does not say it, or says it in the words of
// another version.
func (s *session) abilities(ctx context.Context) (map[string]reportedAbility, error) {
	rows, err := s.tx.QueryContext(ctx, `SELECT id,payload,cockpit_version,
 COALESCE((SELECT published FROM fleet_cockpit WHERE included),'')
 FROM fleet_ability WHERE account=$1`, s.account)
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()
	all := map[string]reportedAbility{}
	for rows.Next() {
		var id, said, running, latest string
		var can contract.Ability
		if rows.Scan(&id, &said, &running, &latest) != nil {
			return nil, unavailable
		}
		if json.Unmarshal([]byte(said), &can) == nil && can.Plain() {
			all[id] = reportedAbility{can, cockpitStatus(running, latest)}
		}
	}
	if rows.Err() != nil {
		return nil, unavailable
	}
	return all, nil
}

// usesRow is what a machine can be used for.
type usesRow struct {
	Cockpit   *cockpitRow `json:"cockpit,omitempty"`
	Inference useRow      `json:"inference"`
	Workbench useRow      `json:"workbench"`
}

// useRow is how one of the two stands: in one word, how far it is, why, as a
// sentence for the person, and the reference to what went wrong. What there is
// nothing to say of is left out, as there can be many machines in one answer. update: its
// program is too old for that, and the command of its system brings the newer one.
type useRow struct {
	State     string `json:"state"`
	Percent   int    `json:"percent,omitempty"`
	Says      string `json:"says,omitempty"`
	Reference string `json:"reference,omitempty"`
	Update    bool   `json:"update,omitempty"`  // its MemQL Cockpit is too old for it
	Command   bool   `json:"command,omitempty"` // running the command there again helps
}

func uses(can contract.Ability, offline bool) *usesRow {
	row := func(p contract.Part, models bool) useRow {
		// The last report survives a lost connection. Keep installation and
		// repair details, but never offer stale readiness or battery advice.
		if offline && (p.State == contract.Ready || p.Why == contract.WhyPower) {
			return useRow{State: contract.Waiting, Says: "This machine is offline."}
		}
		says := contract.Because(can.System, p.Why, models)
		if p.State == contract.Trouble {
			says = publicerror.Message
		}
		return useRow{p.State, p.Percent, says, p.Reference, p.Why == contract.WhyProgram, contract.CommandHelps(p.Why, models)}
	}
	return &usesRow{Inference: row(can.Models, true), Workbench: row(can.Workbench, false)}
}

// What a machine is doing besides the words of the queue.
const (
	isSettingUp = "setting_up"
	isWaiting   = "waiting"
	isTroubled  = "trouble"
	isUnable    = "unable"
)

// Only inference can receive work from this queue. Workbench readiness on
// the host does not make a machine available for inference.
func stands(m queue.MachineInfo, can contract.Ability, said bool) string {
	if !said || m.State != "needs_model" {
		return m.State
	}
	part := can.Models
	switch part.State {
	case contract.Getting:
		return isSettingUp
	case contract.Waiting:
		return isWaiting
	case contract.Trouble:
		return isTroubled
	case contract.Ready:
		return m.State
	}
	return isUnable
}
