package fleet

// pages.go -- the list of machines, a page at a time. A page is a part of the whole
// list, which is read for each of them. It is for whoever reads: the door for assistants
// cuts off a longer one.

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/queue"
)

// bytesOfAPage is how long the rows of a page are together at most, unless one alone is
// longer. The door gives on 100,000 bytes, and writes a machine no longer than it is here.
const bytesOfAPage = 95_000

// The two parts of a person's list, by names that sort as the parts stand: their own
// machines, and then all others.
const ownPart, otherPart = "mine", "other"

// place is where a machine stands in the list: its part and its id. Neither ever
// changes, so whatever is added, removed or renamed between two pages moves no other.
// The place of a page's last machine is the marker of the next page, which is what
// stands behind it, also when that machine is gone by then.
func place(m queue.MachineInfo) string {
	if m.Mine {
		return ownPart + "." + m.Agent.ID
	}
	return otherPart + "." + m.Agent.ID
}

// placeAfter is the place that a page begins behind, or "" for the first one.
func placeAfter(args map[string]any) (string, error) {
	marker, given := args["after"]
	if !given {
		return "", nil
	}
	after, _ := marker.(string)
	part, id, _ := strings.Cut(after, ".")
	if part != ownPart && part != otherPart || !recordID.MatchString(id) {
		return "", memql.ErrInvalidArgument
	}
	return after, nil
}

// page is the machines behind a place, as many as one page has, and the marker of the
// next page when there is one. row is what is answered of a machine, which is asked for
// only on its own page.
func page(list []queue.MachineInfo, after string, row func(queue.MachineInfo) (machineRow, error)) (any, error) {
	slices.SortFunc(list, func(m, n queue.MachineInfo) int { return strings.Compare(place(m), place(n)) })
	rows, size := []json.RawMessage{}, 0
	answer := map[string]any{}
	for _, m := range list {
		if place(m) <= after {
			continue
		}
		shown, err := row(m)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(shown)
		if err != nil {
			return nil, err
		}
		if size += len(data) + 1; size > bytesOfAPage && len(rows) > 0 {
			answer["next"] = after
			break
		}
		rows, after = append(rows, data), place(m)
	}
	answer["machines"] = rows
	return answer, nil
}
