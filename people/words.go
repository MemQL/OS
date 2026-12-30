package people

// words.go -- whom and what the words name that somebody reads before they approve a
// change. How a name is shown in them is the same for every app: discovery.Quoted.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"

	"github.com/MemQL/OS/discovery"
)

// The words have 300 characters. A person's name, their address, the name of a
// group and that of the company have their share of it, and the sentence the rest.
const (
	longestPerson  = 50
	longestAddress = 80
	longestCompany = 35
)

// called is somebody by their name and their address. A name can be anybody's.
func called(m member) string {
	address := discovery.Short(strings.ReplaceAll(discovery.Shown(m.Email), `"`, "'"), longestAddress)
	if address == "" {
		address = "no address, id " + discovery.Short(m.ID, 40)
	}
	if m.Name == m.Email {
		return address
	}
	return discovery.Quoted(m.Name, longestPerson) + " (" + address + ")"
}

func (d *directory) company() string { return discovery.Quoted(d.name, longestCompany) }

// lines are the details of a change, without those that have nothing to say.
func lines(some ...string) []string {
	return slices.DeleteFunc(some, func(line string) bool { return line == "" })
}

// which is the line that says which group it is, when another one reads the same in
// the words. This app gives no two groups one name, and others can.
func (d *directory) which(g team) string {
	if !slices.ContainsFunc(d.groups, func(o team) bool {
		return o.ID != g.ID && strings.EqualFold(discovery.Quoted(o.Name, discovery.LongestGroup), discovery.Quoted(g.Name, discovery.LongestGroup))
	}) {
		return ""
	}
	return "Another group has this name. This one has the id " + discovery.Quoted(g.ID, 40) + "."
}

// gives and denies are the lines of what a group's grants give whoever is in it, and
// of what they take away, whatever their role gives them.
func (g team) gives(before string) string { return listed(before, g.Gives, len(g.Gives)+*g.GivesMore) }

func (g team) denies(before string) string {
	return listed(before, g.Denies, len(g.Denies)+*g.DeniesMore)
}

// binds is the line of what a group's list of apps does to somebody who comes into the
// group. It binds nobody who manages the company, and nobody who has their role from the
// instance: those open what their role allows.
func (d *directory) binds(g team, m member) string {
	lists, _ := d.lists(g)
	names := appNames(g.Apps)
	switch {
	case !lists:
		return ""
	case !d.bound(m):
		return cmp.Or(listed("The group's list of apps does not bind them in their role: ", names, len(names)), "The group's list of apps does not bind them in their role.")
	}
	const only = "Its people open only apps on a list of theirs. This group's list"
	return cmp.Or(listed(only+": ", names, len(names)), only+" is empty.")
}

// bound says that a list of apps decides what somebody of a client's company opens.
func (d *directory) bound(m member) bool {
	return !m.staff && auth.AccountRoleRank(m.Role) < auth.AccountRoleRank(auth.AccountAdmin)
}

// holdsBack is the line of all that a group takes away from whoever is in it: what its
// grants deny, and the apps that are not on its list. It is "" for nothing, and when it
// is not known.
func (d *directory) holdsBack(g team, before string) string {
	if !d.known(g) {
		return ""
	}
	if lists, _ := d.lists(g); !lists {
		return g.denies(before)
	}
	if denied := within(discovery.LongestLine/2, before, g.Denies, len(g.Denies)+*g.DeniesMore); denied != "" {
		before = strings.TrimSuffix(denied, ".") + ", and "
	}
	before += "every app that is on no list (its own"
	names := appNames(g.Apps)
	return strings.TrimSuffix(cmp.Or(within(discovery.LongestLine-1, before+": ", names, len(names)), before+" is empty."), ".") + ")."
}

// appNames are what apps are called, each once: what their ids say, as the Engine calls
// a grant for one.
func appNames(apps []string) (names []string) {
	for _, app := range apps {
		name := []rune(strings.Join(strings.FieldsFunc(strings.TrimPrefix(app, "app:"), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " "))
		if len(name) == 0 {
			name = []rune("an app without a name")
		}
		name[0] = unicode.ToUpper(name[0])
		if !slices.Contains(names, string(name)) {
			names = append(names, string(name))
		}
	}
	return names
}

// inside is the line of who is in a group now, for a change that ends something for
// all of them. Any other change has no such line: whoever comes into the group would
// end its approval.
func (d *directory) inside(g team) string {
	if len(g.UserIDs) == 0 {
		return "Nobody is in the group now."
	}
	var names []string
	for _, m := range d.people {
		if slices.Contains(g.UserIDs, m.ID) {
			names = append(names, discovery.Quoted(m.Name, 30))
		}
	}
	return listed("In the group now: ", names, len(g.UserIDs))
}

// listed is a line of names, as many as fit, and how many more there are of all, or ""
// for none. They stand in an order of their own: the words are asked for again when the
// approval is used, and have to read the same.
func listed(before string, names []string, all int) string {
	return within(discovery.LongestLine, before, names, all)
}

// within is listed with a limit of its own.
func within(longest int, before string, names []string, all int) string {
	if all == 0 {
		return ""
	}
	names = slices.Sorted(slices.Values(names))
	line := func(n int) string {
		text := strings.Join(names[:n], ", ")
		switch more := all - n; {
		case n == 0:
			return fmt.Sprintf("%s%d.", before, all)
		case more > 0:
			return fmt.Sprintf("%s%s and %d more.", before, text, more)
		}
		return before + text + "."
	}
	n := len(names)
	for n > 0 && utf8.RuneCountInString(line(n)) > longest {
		n--
	}
	return line(n)
}
