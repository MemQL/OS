package fleet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

// recipient is a person or a group that a machine can be lent to. Detail tells
// two of one name apart.
type recipient struct {
	ID     string     `json:"id"`
	Kind   queue.Kind `json:"kind"`
	Name   string     `json:"name"`
	Detail string     `json:"detail"`
	who    string     // its bare id, as Fleet keeps it
	// notShown says that this person came in by the link of an invitation, and nobody has
	// shown yet that the address is theirs. Without it nothing is known of that. The words
	// of a touch say it, and the list does not.
	notShown bool
	// place is set where the Engine tells their name and place alone, as it does everybody
	// on the team. Detail says the same in words, and unnamed that they never gave a name.
	place   auth.Place
	unnamed bool
}

// directory is what the Engine tells a caller of people and groups. Fleet keeps
// only their ids, and asks as the caller each time, so that nobody learns a name
// here that the Engine would not show them. Ask it before or after a transaction
// of the account and never inside one, which would hold the account meanwhile.
type directory interface {
	// roster is everybody in the account now, or nobody when the caller may not
	// see them.
	roster(ctx context.Context, account string) ([]recipient, error)
	// name is what one of them is called, or "" when they are gone or the caller
	// may not know.
	name(ctx context.Context, kind queue.Kind, id string) (string, error)
}

// team is a directory that also says who is on the team, to everybody on it.
type team interface {
	onTheTeam(ctx context.Context) ([]recipient, error)
}

type engineDirectory struct{ engine *memql.MemQLEngine }

// ask runs one of the Engine's own operations as the caller.
func (d engineDirectory) ask(ctx context.Context, operation string, args map[string]any) ([]map[string]any, error) {
	call, err := parser.RenderCall(operation, args)
	if err != nil {
		return nil, err
	}
	ctx, failures := auth.ContextWithReadFailures(memql.ContextWithFreshRead(ctx))
	result, err := d.engine.Execute(ctx, call)
	// A refusal counts only when everything it goes by was read.
	if err = cmp.Or(discovery.Unread(ctx, failures), err); err != nil {
		return nil, err
	}
	rows := memql.MaterializeRows(result)
	for i, row := range rows {
		if payload, ok := row["payload"].(map[string]any); ok {
			rows[i] = payload
		}
	}
	return rows, nil
}

func (d engineDirectory) roster(ctx context.Context, account string) ([]recipient, error) {
	rows, err := d.ask(ctx, "builtin accountAccess", map[string]any{"accountId": account})
	// The Engine says this in words alone.
	if err != nil && strings.Contains(err.Error(), "account_access_refused:") {
		if discovery.NeedsDataRight() {
			return nil, nil
		}
		return d.onTheTeam(ctx)
	}
	if err == nil && len(rows) != 1 {
		err = errors.New("no answer")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: reading who is in the account: %w", unread, err)
	}
	known := recipientsIn(rows[0])
	if !groupsBorrow() {
		known = slices.DeleteFunc(known, func(r recipient) bool { return r.Kind == queue.Group })
	}
	return known, nil
}

// groupsBorrow is whether a machine that is lent to a group is lent to those in it. Where places
// decide a group gives nobody anything.
func groupsBorrow() bool { return discovery.NeedsDataRight() }

// placeNames are the places in the words of a list.
var placeNames = map[auth.Place]string{auth.PlaceOwner: "Owner", auth.PlaceManager: "Manager", auth.PlaceMember: "Team member"}

// onTheTeam are the people with a place, whom the Engine tells everybody on the team of by name
// and place, and nothing else.
func (d engineDirectory) onTheTeam(ctx context.Context) ([]recipient, error) {
	rows, err := d.ask(ctx, "builtin teamPeople", nil)
	if err == nil && len(rows) != 1 {
		err = errors.New("no answer")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: reading who is on the team: %w", unread, err)
	}
	var known []recipient
	people, _ := rows[0]["people"].([]any)
	for _, entry := range people {
		person, _ := entry.(map[string]any)
		place := auth.Place(text(person, "place"))
		one := recipient{Kind: queue.Person, who: text(person, "id"), Name: text(person, "name"), Detail: placeNames[place], place: place}
		if one.Name == "" {
			one.Name, one.unnamed = discovery.NoName, true
		}
		known = append(known, one)
	}
	return known, nil
}

// recipientsIn are the people and groups in the Engine's answer of who is in an account.
func recipientsIn(answer map[string]any) []recipient {
	list := func(field string) []map[string]any {
		var entries []map[string]any
		all, _ := answer[field].([]any)
		for _, entry := range all {
			if row, ok := entry.(map[string]any); ok {
				entries = append(entries, row)
			}
		}
		return entries
	}
	var known []recipient
	there := map[string]bool{}
	// "candidates" are people who are not in the account, and stay out.
	for _, person := range list("people") {
		r := recipient{Kind: queue.Person, who: text(person, "id"), Name: text(person, "name"), Detail: text(person, "email")}
		r.notShown, _ = person["addressNotShown"].(bool)
		if strings.TrimSpace(r.Name) == "" {
			r.Name = r.Detail
		}
		there[r.who] = true
		known = append(known, r)
	}
	for _, group := range list("groups") {
		members := 0
		ids, _ := group["userIds"].([]any)
		for _, id := range ids {
			if id, _ := id.(string); there[id] {
				members++
			}
		}
		detail := fmt.Sprintf("%d people", members)
		if members == 1 {
			detail = "1 person"
		}
		known = append(known, recipient{Kind: queue.Group, who: text(group, "id"), Name: text(group, "name"), Detail: detail})
	}
	return known
}

func (d engineDirectory) name(ctx context.Context, kind queue.Kind, id string) (string, error) {
	operation, args, field := "query userDisplayById", map[string]any{"userId": "v1:identity:user:" + id}, "displayName"
	if kind == queue.Group {
		operation, args, field = "query groupById", map[string]any{"groupId": "v1:identity:group:" + id}, "name"
	} else if kind != queue.Person {
		return "", nil
	}
	rows, err := d.ask(ctx, operation, args)
	if errors.Is(err, memql.ErrCapabilityNotHeld) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%w: reading a name: %w", unread, err)
	}
	if len(rows) != 1 || kind == queue.Group && rows[0]["status"] != "active" {
		return "", nil
	}
	name, _ := rows[0][field].(string)
	return name, nil
}

// naming answers what people and groups are called, each asked for once. Where places decide,
// everybody on the team is asked for first, once too: a name as it is stored can be an address, or
// the beginning of one. Whoever may read people's records, and so their addresses, is told it as it
// is, and of the team when there is none.
func (p *provider) naming(ctx context.Context) func(queue.Kind, string) (string, error) {
	type entry struct {
		kind queue.Kind
		id   string
	}
	known := map[entry]string{}
	people, isTeam := p.people.(team)
	var everybody map[string]string
	onTheTeam := func(id string) (string, error) {
		if everybody == nil {
			list, err := people.onTheTeam(ctx)
			if err != nil {
				return "", err
			}
			everybody = map[string]string{}
			for _, one := range list {
				everybody[one.who] = one.Name
			}
		}
		return everybody[id], nil
	}
	addresses := sync.OnceValues(func() (may bool, err error) {
		err = discovery.Reads(ctx, func(ctx context.Context) error {
			may = p.engine.OrganizationCapable(ctx, "", auth.VerbRead, auth.ResourcePrincipal)
			return nil
		})
		return may, err
	})
	find := func(kind queue.Kind, id string) (string, error) {
		if kind != queue.Person || !isTeam || discovery.NeedsDataRight() {
			return p.people.name(ctx, kind, id)
		}
		may, err := addresses()
		if err != nil {
			return "", fmt.Errorf("%w: reading whom a name is for: %w", unread, err)
		}
		if may {
			if name, err := p.people.name(ctx, kind, id); name != "" || err != nil {
				return name, err
			}
		}
		return onTheTeam(id)
	}
	return func(kind queue.Kind, id string) (string, error) {
		at := entry{kind, id}
		if name, ok := known[at]; ok {
			return name, nil
		}
		name, err := find(kind, id)
		if err != nil {
			return "", err
		}
		known[at] = name
		return name, nil
	}
}

// recordID is what an assistant can name a record by.
var recordID = regexp.MustCompile(`^[\w.-]{1,128}$`)

// lendingTo are those that a may lend a machine to: everybody in the account
// whom the Engine shows to a, but a.
func (p *provider) lendingTo(ctx context.Context, a queue.Actor) ([]recipient, error) {
	known, err := p.people.roster(ctx, a.Account)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", unread, err)
	}
	list := []recipient{}
	for _, r := range known {
		r.ID = string(r.Kind) + "." + r.who
		if r.who == "" || r.Kind == queue.Person && r.who == a.Person || !recordID.MatchString(r.ID) {
			continue
		}
		list = append(list, r)
	}
	return list, nil
}

func (p *provider) recipients(ctx context.Context, a queue.Actor, _ map[string]any) (any, error) {
	if err := p.open(ctx, a, queue.Lend, func(*session) error { return nil }); err != nil {
		return nil, err
	}
	list, err := p.lendingTo(ctx, a)
	return map[string]any{"recipients": list}, err
}

// words is what a person reads before they approve a change with their passkey.
// They read nothing else, so each name in it comes from what the change will act
// on, and is shown as text.
type words struct {
	Says    string   `json:"says"`
	Details []string `json:"details"`
}

// The words have 300 characters, and a line of their details 120. The names of a machine,
// of a person and of what a machine is have their share of it, and so has an address. The
// name of a group is shown whole: discovery.LongestGroup.
const (
	longestName    = 60
	longestAddress = 80
)
