package fleet

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

// machineRow is a machine as fleetMachines answers it. What the caller may not
// see, or nobody knows, is null.
type machineRow struct {
	Agent        queue.Agent     `json:"agent"`
	Name         string          `json:"name"`
	State        string          `json:"state"`
	Online       bool            `json:"online"`
	Available    bool            `json:"available"`
	Paused       bool            `json:"paused"`
	Seen         time.Time       `json:"seen"`
	Mine         bool            `json:"mine"`
	Owner        *string         `json:"owner"`
	Chip         *string         `json:"chip"`
	Memory       *int            `json:"memory"`
	System       *string         `json:"system"`
	Version      *string         `json:"version"`
	Uses         *usesRow        `json:"uses"`
	Models       []modelRow      `json:"models"`
	Capabilities []capabilityRow `json:"capabilities"`
}
type modelRow struct {
	Name  string   `json:"name"`
	Sizes []string `json:"sizes"`
}
type capabilityRow struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Exists    bool       `json:"exists"`
	Shareable bool       `json:"shareable"`
	Shares    []shareRow `json:"shares"`
	Note      *string    `json:"note"`
}
type shareRow struct {
	Kind queue.Kind `json:"kind"`
	ID   string     `json:"id"`
	Name *string    `json:"name"`
	Note string     `json:"note,omitempty"`
}

// givesNothing is said of a share with a group where a group borrows nothing.
const givesNothing = "It gives nobody the machine, and can be taken back."

// orNull is a value, or null when there is none.
func orNull[T comparable](v T) *T {
	var none T
	if v == none {
		return nil
	}
	return &v
}

// machine is one machine as a sees it, or none.
func (s *session) machine(a queue.Actor, id queue.Agent) (queue.MachineInfo, bool) {
	list := s.q.Machines(a)
	at := slices.IndexFunc(list, func(m queue.MachineInfo) bool { return m.Agent == id })
	if at < 0 {
		return queue.MachineInfo{}, false
	}
	return list[at], true
}

// paired is what is kept of each machine of the account from when it was added.
func (s *session) paired(ctx context.Context) (map[string]device, error) {
	rows, err := s.tx.QueryContext(ctx, "SELECT id,hardware FROM fleet_device WHERE account=$1", s.account)
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()
	all := map[string]device{}
	for rows.Next() {
		var id, said string
		var d device
		if rows.Scan(&id, &said) != nil || json.Unmarshal([]byte(said), &d) != nil {
			return nil, unavailable
		}
		all[id] = d
	}
	if rows.Err() != nil {
		return nil, unavailable
	}
	return all, nil
}

// known is what the words of a touch say of a machine besides its name. Its
// owner can give it another name without a touch, but none of this.
func (d device) known() string {
	var has []string
	if kind := cmp.Or(d.Chip, d.System); kind != "" {
		has = append(has, discovery.Quoted(kind, longestName))
	}
	// Its own program said it, and a number that nobody has would fill the line.
	if d.Memory > 0 && d.Memory < 10000 {
		has = append(has, strconv.Itoa(d.Memory)+" GiB")
	}
	said := strings.Join(has, " and ")
	switch added := d.Added.UTC().Format("2 January 2006"); {
	case d.Added.IsZero() && said == "":
		return "Only its name tells it from another machine."
	case d.Added.IsZero():
		return "It has " + said + "."
	case said == "":
		return "It was added on " + added + "."
	default:
		return "It was added on " + added + ", and has " + said + "."
	}
}

// about are the lines on a machine in the words of a touch: what is known of
// it, and a warning when a sees another one that the person could take for it.
// None of it changes by itself, since the change is refused once the words do.
func (s *session) about(ctx context.Context, a queue.Actor, machine queue.MachineInfo) ([]string, error) {
	paired, err := s.paired(ctx)
	if err != nil {
		return nil, err
	}
	lines := []string{paired[machine.Agent.ID].known()}
	var name, rest, both bool
	for _, m := range s.q.Machines(a) {
		if m.Agent == machine.Agent {
			continue
		}
		// Of a machine that is only shared with them, a learns the name alone.
		named, same := discovery.Quoted(m.Name, longestName) == discovery.Quoted(machine.Name, longestName), m.Whole && paired[m.Agent.ID].known() == lines[0]
		name, rest, both = name || named, rest || same, both || named && same
	}
	switch {
	case both:
		lines = append(lines, "Another machine has the same name, and nothing here tells the two apart.")
	case name:
		lines = append(lines, "Another machine has the same name.")
	case rest:
		lines = append(lines, "Another machine differs from it in its name alone.")
	}
	return lines, nil
}

func (p *provider) machines(ctx context.Context, a queue.Actor, args map[string]any) (any, error) {
	after, err := placeAfter(args)
	if err != nil {
		return nil, err
	}
	var list []queue.MachineInfo
	var able map[string]reportedAbility
	var paired map[string]device
	if err := p.list(ctx, a, func(s *session) (err error) {
		list = s.q.Machines(a)
		if paired, err = s.paired(ctx); err != nil {
			return err
		}
		able, err = s.abilities(ctx)
		return err
	}); err != nil {
		return nil, err
	}
	// Each name is asked for once, and after the transaction.
	names := p.naming(ctx)
	named := func(kind queue.Kind, id string) (*string, error) {
		name, err := names(kind, id)
		return orNull(name), err
	}
	return page(list, after, func(m queue.MachineInfo) (machineRow, error) {
		report, said := able[m.Agent.ID]
		row := machineRow{Agent: m.Agent, Name: m.Name, State: stands(m, report.Ability, said), Online: m.Online, Available: m.Available, Paused: m.Paused, Seen: m.Seen, Mine: m.Mine, Capabilities: []capabilityRow{}}
		var err error
		if row.Owner, err = named(queue.Person, m.Owner.Person); err != nil {
			return row, err
		}
		if !m.Whole {
			// They are told of what they may use, and not who else may.
			if m.Usable {
				c := capabilities[0]
				row.Capabilities = append(row.Capabilities, capabilityRow{c.ID, c.Name, c.Exists, c.Shareable, nil, orNull(c.Note)})
			}
			return row, nil
		}
		h := paired[m.Agent.ID]
		row.Chip, row.Memory, row.System, row.Version = orNull(h.Chip), orNull(h.Memory), orNull(h.System), orNull(h.Version)
		if said {
			row.Uses = uses(report.Ability, m.State == "offline")
			row.Uses.Cockpit = report.Cockpit
		}
		row.Models = []modelRow{}
		for _, model := range m.Models {
			sized := modelRow{model.Name, []string{}}
			for _, size := range model.Sizes {
				sized.Sizes = append(sized.Sizes, sizeNames[size-queue.Small])
			}
			row.Models = append(row.Models, sized)
		}
		// What is kept of a machine's sharing is the sharing of its inference.
		shares := []shareRow{}
		if m.Share.Everyone {
			shares = append(shares, shareRow{Kind: queue.Everyone, ID: string(queue.Everyone), Name: orNull("Everyone")})
		}
		for _, kept := range []struct {
			kind queue.Kind
			ids  []string
		}{{queue.Person, m.Share.People}, {queue.Group, m.Share.Groups}} {
			for _, id := range kept.ids {
				name, err := named(kept.kind, id)
				if err != nil {
					return row, err
				}
				share := shareRow{Kind: kept.kind, ID: id, Name: name}
				if kept.kind == queue.Group && !groupsBorrow() {
					share.Note = givesNothing
				}
				shares = append(shares, share)
			}
		}
		for _, c := range capabilities {
			listed := capabilityRow{c.ID, c.Name, c.Exists, c.Shareable, []shareRow{}, orNull(c.Note)}
			if c.ID == inference {
				listed.Shares = shares
			}
			row.Capabilities = append(row.Capabilities, listed)
		}
		return row, nil
	})
}
