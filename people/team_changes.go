package people

// team_changes.go -- what the Owner or a Manager reads before they approve a change of the team that
// their agent provider asks for. The Engine says what each comes to, under the revision that goes with
// it. Here that becomes words. The words are asked for again as the approval is used, and the revision
// is among what was approved, so what moved meanwhile is asked for anew.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/adminops"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/goeson"
)

// Why a change of the team is not made. The Engine has a sentence of its own for each case, which the
// checks and somebody's own session answer. An agent provider is told one of these.
var (
	lookAgain = discovery.OfferedRefusal{Code: "people_look_again", As: discovery.WrongInput,
		Says: "Something about this has changed since you looked, so look again and ask with the new revision."}
	ownerAlone = discovery.OfferedRefusal{Code: "people_owner_alone", As: discovery.NotPossible,
		Says: "Only the Owner can do this."}
	moneyIsTheOwners = discovery.OfferedRefusal{Code: "people_money_owner_alone", As: discovery.NotPossible,
		Says: "Only the Owner gives somebody a permission for money or takes it away."}
	notYourself = discovery.OfferedRefusal{Code: "people_own_access", As: discovery.NotPossible,
		Says: "Nobody changes their own roles, permissions or place."}
	managerElsewhere = discovery.OfferedRefusal{Code: "people_manager_not_here", As: discovery.NotPossible,
		Says: "A Manager is removed by the Owner alone, and not from here."}
	needsReplacement = discovery.OfferedRefusal{Code: "people_role_needs_replacement", As: discovery.WrongInput,
		Says: "Somebody would be left without a role, so choose the role that they get instead."}
	needsRole = discovery.OfferedRefusal{Code: "people_role_needed", As: discovery.WrongInput,
		Says: "Somebody on the team needs at least one role."}
	changesTooMuch = discovery.OfferedRefusal{Code: "people_change_too_long", As: discovery.WrongInput,
		Says: "This changes more than one approval can show, so make it in smaller steps."}
	notAsAsked = discovery.OfferedRefusal{Code: "people_change_refused", As: discovery.NotPossible,
		Says: "This change is not possible as it was asked for; its check says why."}
)

// teamRefusals are all of them, and refusedByEngine is which one a code of the Engine's comes to.
// Any other comes to notAsAsked.
var (
	teamRefusals = []discovery.OfferedRefusal{lookAgain, ownerAlone, moneyIsTheOwners, notYourself, managerElsewhere, needsReplacement, needsRole, roleGone, changesTooMuch, notAsAsked, ownAddress}

	refusedByEngine = map[string]discovery.OfferedRefusal{
		"roles_look_again": lookAgain, "permission_owner_only": moneyIsTheOwners, "role_moves_money": moneyIsTheOwners,
		"permissions_own": notYourself, "roles_own": notYourself, "removal_own": notYourself,
		"removal_by_passkey": managerElsewhere, "removal_manager": ownerAlone, "return_owner_alone": ownerAlone, "keep_not_yours": ownerAlone,
		"role_replacement_needed": needsReplacement, "roles_last": needsRole, "role_missing": needsRole,
	}
)

// refusedChange is the error that an answer of the Engine's is when it refuses.
func refusedChange(answer map[string]any) error {
	if answer["ok"] == true {
		return nil
	}
	code, _ := answer["code"].(string)
	if own, known := refusedByEngine[code]; known {
		return refusal(own)
	}
	return refusal(notAsAsked)
}

// teamWords are the words of the changes that a person approves, by the method of the change.
var teamWords = map[string]func(*provider, context.Context, *directory, map[string]any) (says string, details []string, err error){
	"teamRoleSave":             roleWords("save"),
	"teamRoleReset":            roleWords("reset"),
	"teamRoleDelete":           roleWords("delete"),
	"teamPersonRolesSet":       (*provider).personRolesWords,
	"teamPersonPermissionsSet": (*provider).personPermissionsWords,
	"teamRemove":               (*provider).removeWords,
	"teamKeep":                 (*provider).keepWords,
	"teamBringBack":            (*provider).bringBackWords,
}

// wordsOfTeam says what one of these changes comes to, and refuses what the change is refused for.
func (p *provider) wordsOfTeam(ctx context.Context, who caller, method string, args map[string]any) (any, error) {
	d, err := p.onTeam(ctx, who)
	if err != nil {
		return nil, err
	}
	if d.notShown {
		return nil, refusal(ownAddress)
	}
	for name := range args {
		if _, takes := teamAsks[method].takes[name]; !takes {
			return nil, invalid("an input that this does not take")
		}
	}
	says, details, err := teamWords[method](p, ctx, d, args)
	if err != nil {
		return nil, err
	}
	if details = discovery.Lines(details); len(details) > identity.MostApprovalLines {
		return nil, refusal(changesTooMuch)
	}
	return map[string]any{"says": says, "details": details}, nil
}

// looksAt has the Engine check a change, for the revision that the change is asked for with.
func (p *provider) looksAt(ctx context.Context, check string, args map[string]any, revision string, out any) error {
	ask := map[string]any{}
	for name, its := range teamAsks[check].takes {
		if value := args[name]; value != nil {
			ask[its] = value
		}
	}
	answer, err := p.answered(ctx, teamAsks[check].run, ask)
	if err == nil {
		err = refusedChange(answer)
	}
	if err != nil {
		return err
	}
	if now, _ := answer[revision].(string); now == "" || now != args["revision"] {
		return refusal(lookAgain)
	}
	return reread(answer, out)
}

// permissionSaid is a permission in an answer of the Engine's.
type permissionSaid struct {
	Permission, App, Says string
	Here                  bool   // whether the instance has its app now
	waits                 string // that it waits for its app, where that is said
	who                   string // whom it is about, where that is said
}

func (g permissionSaid) words() string {
	return g.Says + " (" + appCalled(g.App) + g.waits + ")" + g.who
}

// whenGiven are permissions that somebody gets or has then. One whose app the instance does not have now
// says that it waits for it. What is taken away does not come back with its app, so it says nothing.
func whenGiven(permissions []permissionSaid) []permissionSaid {
	out := slices.Clone(permissions)
	for i, one := range out {
		if !one.Here {
			out[i].waits = ", counts once this instance has it"
		}
	}
	return out
}

// isMoney says of a permission by its name whether it is money.
func isMoney(permission string) bool {
	app, id, _ := strings.Cut(permission, "/")
	for _, of := range auth.Permissions() {
		if of.App == app {
			return slices.ContainsFunc(of.Permissions, func(p auth.Permission) bool { return p.ID == id && p.Money == auth.IsMoney })
		}
	}
	return false
}

// told are the lines that name all of these, one after the other, or none when there is nothing. What
// stands before them is said again in each line, or once in lines of its own where it is a long sentence.
func told(before string, some []string) []string {
	if len(some) == 0 {
		return nil
	}
	names := discovery.Shown(strings.Join(some, "; ") + ".")
	if utf8.RuneCountInString(before) > discovery.LongestLine/2 {
		return append(discovery.InLines("", "", before+":"), discovery.InLines("These: ", "These, too: ", names)...)
	}
	return discovery.InLines(before+": ", before+", too: ", names)
}

// permissionLines name permissions, and those that are money in lines of their own. The reader is to
// find them.
func permissionLines(before string, permissions []permissionSaid) []string {
	var some, money []string
	for _, one := range permissions {
		if isMoney(one.Permission) {
			money = append(money, one.words())
		} else {
			some = append(some, one.words())
		}
	}
	return append(told(before+", money", money), told(before, some)...)
}

// quotedNames are names that people chose, each in quotation marks.
func quotedNames(some []named) (names []string) {
	for _, one := range some {
		names = append(names, discovery.Quoted(one.Name, discovery.LongestGroup))
	}
	return names
}

// whoIs is somebody on the team as the words name them, also while they are suspended.
func (p *provider) whoIs(ctx context.Context, d *directory, id, name string) (string, error) {
	person := memql.BareShortId(id)
	if m, here := d.member(person); here {
		return called(m), nil
	}
	away, err := p.suspended(ctx, person)
	if err != nil {
		return "", err
	}
	if len(away) == 1 {
		return called(away[0].member), nil
	}
	return called(member{ID: person, Name: name}), nil
}

// notShownLine says of somebody that nobody has shown yet that the address is theirs, or nothing.
func (d *directory) notShownLine(id string) []string {
	if m, here := d.member(memql.BareShortId(id)); here && m.notShown {
		return []string{discovery.AddressNotShown}
	}
	return nil
}

// Approval is what the Engine looks for in what the person approved, letter for letter, before it
// lets the change through a connection.
type effect struct {
	ID, Name           string
	Approval           []string
	Gains, Loses, Ends []permissionSaid
}

func (p *provider) personRolesWords(ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
	var is struct {
		effect
		Roles []named
		Kept  []string
	}
	if err := p.looksAt(ctx, "teamPersonRolesCheck", args, "rolesRevision", &is); err != nil {
		return "", nil, err
	}
	who, err := p.whoIs(ctx, d, is.ID, is.Name)
	if err != nil {
		return "", nil, err
	}
	details := slices.Concat(is.Approval, d.notShownLine(is.ID), told("Their roles then", quotedNames(is.Roles)), told("Stays, and gives nothing here", is.Kept),
		permissionLines("Gains", whenGiven(is.Gains)), permissionLines("Loses", is.Loses), permissionLines("Ends for good, and does not come back with a role", is.Ends))
	if len(is.Gains)+len(is.Loses) == 0 {
		details = append(details, "What they can do stays the same.")
	}
	return "Change the roles of " + who + " on the team of " + d.company() + ".", details, nil
}

func (p *provider) personPermissionsWords(ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
	var is effect
	if err := p.looksAt(ctx, "teamPersonPermissionsCheck", args, "rolesRevision", &is); err != nil {
		return "", nil, err
	}
	who, err := p.whoIs(ctx, d, is.ID, is.Name)
	if err != nil {
		return "", nil, err
	}
	names, _ := args["permissions"].([]any)
	then := []permissionSaid{}
	for _, one := range names {
		name, _ := one.(string)
		then = append(then, inItsWords(name))
	}
	details := slices.Concat(is.Approval, d.notShownLine(is.ID), permissionLines("Gains", whenGiven(is.Gains)), permissionLines("Loses", is.Loses))
	if len(is.Gains)+len(is.Loses) == 0 {
		details = append(details, "What they can do stays the same.")
	}
	if len(then) == 0 {
		details = append(details, "Then they have nothing beside their roles.")
	}
	return "Change what " + who + " may do on the team of " + d.company() + " beside their roles.", append(details, permissionLines("Beside their roles then", whenGiven(then))...), nil
}

// inItsWords is a permission by its name.
func inItsWords(name string) permissionSaid {
	app, id, _ := strings.Cut(name, "/")
	for _, of := range auth.Permissions() {
		for _, one := range of.Permissions {
			if of.App == app && one.ID == id {
				return permissionSaid{Permission: name, App: app, Says: one.Says, Here: auth.InstanceHas(app)}
			}
		}
	}
	return permissionSaid{Permission: name, App: app, Says: name}
}

// roleWords words a change of a role, which counts for everybody who has it.
func roleWords(change string) func(*provider, context.Context, *directory, map[string]any) (string, []string, error) {
	return func(p *provider, ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
		ask := map[string]any{"change": change}
		for name, value := range args {
			ask[name] = value
		}
		roles, _, err := p.theTeamsRoles(ctx)
		if err != nil {
			return "", nil, err
		}
		calls := func(id any) string {
			bare, _ := id.(string)
			for _, role := range roles {
				if role.ID == memql.BareShortId(bare) {
					return discovery.Quoted(role.Name, discovery.LongestGroup)
				}
			}
			return ""
		}
		id, _ := args["id"].(string)
		id = memql.BareShortId(id)
		now, isNew := calls(id), id == "" // as the Engine reads it
		if !isNew && now == "" {
			return "", nil, refusal(roleGone)
		}
		if isNew && ask["revision"] == nil {
			ask["revision"] = "" // a new one goes without
		}
		var is struct {
			Role struct {
				Name        string
				Permissions []struct {
					permissionSaid
					Gives bool
				}
			}
			Approval         []string
			People           []effect
			OnlyThisRole     []named
			Stayed           []string
			Invitations      int
			NeedsReplacement bool
		}
		if isNew {
			answer, err := p.answered(ctx, "roleCheck", map[string]any{"change": change, "name": args["name"], "permissions": args["permissions"], "drop": args["drop"]})
			if err == nil {
				err = refusedChange(answer)
			}
			if err == nil {
				err = reread(answer, &is)
			}
			if err != nil {
				return "", nil, err
			}
		} else if err := p.looksAt(ctx, "teamRoleCheck", ask, "revision", &is); err != nil {
			return "", nil, err
		}
		if is.NeedsReplacement {
			return "", nil, refusal(needsReplacement)
		}
		var gives []permissionSaid
		for _, one := range is.Role.Permissions {
			if one.Gives {
				gives = append(gives, one.permissionSaid)
			}
		}
		name := discovery.Quoted(is.Role.Name, discovery.LongestGroup)
		of := " on the team of " + d.company() + "."
		says, details := "", permissionLines("It gives then", whenGiven(gives))
		switch {
		case isNew:
			return "Make the role " + name + of, append(slices.Concat(is.Approval, details), "Nobody has it yet."), nil
		case change == "delete":
			says, details = "Delete the role "+now+of+" It does not come back.", nil
			if len(is.OnlyThisRole) > 0 || is.Invitations > 0 {
				if instead := calls(args["replacement"]); instead != "" {
					details = told("Whoever has no other role gets", []string{instead})
				}
			}
			details = append(details, listed("They have no other role: ", quotedNames(is.OnlyThisRole), len(is.OnlyThisRole)))
		case change == "reset":
			says = "Put the role " + now + " on the team of " + d.company() + " back to what it was in the program."
		default:
			says = "Change the role " + now + of
		}
		if name != now && change != "delete" {
			details = append(details, "Its name then: "+name+".")
		}
		details = append(details, told("Stays in it, and no app here has it", is.Stayed)...)
		var has []named
		for _, role := range roles {
			if role.ID == id {
				for _, person := range role.People {
					has = append(has, named{person.ID, person.Name})
				}
			}
		}
		if len(has) == 0 {
			details = append(details, "Nobody has it now.")
		} else {
			details = append(details, listed(peopleIn(len(has))+" it now: ", quotedNames(has), len(has)))
		}
		if is.Invitations > 0 {
			details = append(details, "Open invitations that bring it: "+strconv.Itoa(is.Invitations)+".")
		}
		details = append(details, whoChanges(is.People, identity.MostApprovalLines-len(discovery.Lines(details))-3)...) // the Engine's line, and what may follow
		if len(is.People) == 0 && len(has) > 0 {
			details = append(details, "What they can do stays the same.")
		}
		return says, slices.Concat(is.Approval, lines(details...)), nil
	}
}

// whoChanges says what people gain and lose by one change, and names them. Without room for that in so
// many lines it says how many they are instead, first of those who gain.
func whoChanges(people []effect, room int) []string {
	kinds := []struct {
		before string
		of     func(effect) []permissionSaid
	}{
		{"Gained", func(e effect) []permissionSaid { return whenGiven(e.Gains) }},
		{"Lost", func(e effect) []permissionSaid { return e.Loses }},
		{"Ends for good, and does not come back with a role", func(e effect) []permissionSaid { return e.Ends }},
	}
	var details []string
	for counted := range len(kinds) + 1 {
		details = nil
		if counted > 0 {
			details = []string{"There is no room for all the names, so some lines say only how many people it is."}
		}
		for i, kind := range kinds {
			if i < counted {
				details = append(details, forHowMany(kind.before, people, kind.of)...)
			} else {
				details = append(details, byWhom(kind.before, people, kind.of)...)
			}
		}
		if len(discovery.Lines(details)) <= room {
			break
		}
	}
	return details
}

func peopleIn(count int) string {
	if count == 1 {
		return "1 person has"
	}
	return strconv.Itoa(count) + " people have"
}

// byWhom names what people lose by one change, each in a line with the names of whoever does, as far
// as they have room. What it is about stands first, so that a line never begins with a name, which
// can be written from right to left.
func byWhom(before string, people []effect, of func(effect) []permissionSaid) (lines []string) {
	who, all := map[string][]string{}, []permissionSaid{}
	for _, person := range people {
		for _, one := range of(person) {
			if who[one.Permission] == nil {
				all = append(all, one)
			}
			who[one.Permission] = append(who[one.Permission], discovery.Quoted(person.Name, discovery.LongestGroup))
		}
	}
	slices.SortFunc(all, func(a, b permissionSaid) int {
		if money := isMoney(a.Permission); money != isMoney(b.Permission) {
			return map[bool]int{true: -1, false: 1}[money]
		}
		return strings.Compare(a.Permission, b.Permission)
	})
	for _, one := range all {
		label := before
		if isMoney(one.Permission) {
			label += ", money"
		}
		names := who[one.Permission]
		line := listed(label+": "+one.words()+". Who: ", names, len(names))
		if !strings.Contains(line, `"`) || utf8.RuneCountInString(line) > discovery.LongestLine { // no room for one name
			one.who = ", " + peopleCounted(len(names))
			lines = append(lines, permissionLines(before, []permissionSaid{one})...)
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func peopleCounted(count int) string {
	if count == 1 {
		return "1 person"
	}
	return strconv.Itoa(count) + " people"
}

// forHowMany names what people gain or lose by one change, each with how many of them do.
func forHowMany(before string, people []effect, of func(effect) []permissionSaid) []string {
	count, all := map[string]int{}, []permissionSaid{}
	for _, person := range people {
		for _, one := range of(person) {
			if count[one.Permission]++; count[one.Permission] == 1 {
				all = append(all, one)
			}
		}
	}
	slices.SortFunc(all, func(a, b permissionSaid) int { return strings.Compare(a.Permission, b.Permission) })
	for i, one := range all {
		all[i].who = ", " + peopleCounted(count[one.Permission])
	}
	return permissionLines(before, all)
}

// settingCalled is what people call a setting that has an address in it. One of an app is named by
// the app, which is its kind then.
func settingCalled(kind, id string) string {
	switch {
	case kind == "v1:accounts:account":
		return "the organization's own"
	case kind == "v1:identity:clusterSettings":
		return "how people sign in"
	case !strings.Contains(kind, ":"):
		return discovery.Quoted(id, 40) + " (" + appCalled(kind) + ")"
	}
	return discovery.Quoted(id, 40)
}

type goesOn struct{ App, Kind, ID, Name, Says string }

func (p *provider) removeWords(ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
	var is struct {
		ID, Name, Place string
		Approval        []string
		Roles           []named
		Permissions     []permissionSaid
		GoesOn          []goesOn
		NamedIn         []struct{ Kind, ID string }
		DaysToBringBack int
	}
	if err := p.looksAt(ctx, "teamRemoveCheck", args, "revision", &is); err != nil {
		return "", nil, err
	}
	who, err := p.whoIs(ctx, d, is.ID, is.Name)
	if err != nil {
		return "", nil, err
	}
	// How many of each there are changes by itself, so it is not said.
	details := append(is.Approval, "Their sign-ins, passkeys, connections, tokens, badges and open invitations end now and don't come back.")
	details = append(details, told("They lose the roles", quotedNames(is.Roles))...)
	details = append(details, permissionLines("They lose beside the roles", is.Permissions)...)
	by, order, off := map[string][]string{}, []string{}, []string{}
	for _, one := range is.GoesOn {
		if one.Kind == goeson.Off { // its name is the app's
			off = append(off, one.Name)
			continue
		}
		if by[one.Says] == nil {
			order = append(order, one.Says)
		}
		by[one.Says] = append(by[one.Says], discovery.Quoted(one.Name, 40)+" ("+appCalled(one.App)+")")
	}
	for _, says := range order {
		details = append(details, told(strings.TrimSuffix(says, "."), by[says])...)
	}
	details = append(details, told("Nothing is deleted now in these apps, which are off here", off)...)
	var settings []string
	for _, one := range is.NamedIn {
		settings = append(settings, settingCalled(one.Kind, one.ID))
	}
	details = append(details, told("Settings with an address of theirs, which stay as they are", settings)...)
	details = append(details, fmt.Sprintf("They can be brought back for %d days. Then their data is erased for good, and their name stays.", is.DaysToBringBack))
	return "Remove " + who + " from the team of " + d.company() + ".", details, nil
}

// offTeam is what the Engine answers of who was removed, of who is about to go, and of whether
// erasing waits.
type (
	offTeam struct {
		People  []removed
		Leaving []leaver
		Erasing json.RawMessage
	}
	removed struct {
		ID, Name, Address, Place, RemovedAt, RemovedBy, ErasedAt, Overdue, Revision string
		Left, OwnerBringsBack, BeingErased                                          bool
		Roles                                                                       []named
		Permissions                                                                 []permissionSaid
		Approval                                                                    []string
	}
	leaver struct {
		ID, Name, LeavesAt, BroughtInBy string
		Approval                        []string
	}
)

func (p *provider) offTheTeam(ctx context.Context) (is offTeam, err error) {
	answer, err := p.answered(ctx, "peopleRemoved", nil)
	if err == nil && answer["ok"] != true {
		return is, memql.ErrCapabilityNotHeld
	}
	if err != nil {
		return is, err
	}
	return is, reread(answer, &is)
}

func (p *provider) keepWords(ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
	people, _ := args["people"].([]any)
	if len(people) == 0 {
		return "", nil, invalid("nobody is named")
	}
	if d.role != auth.AccountOwner {
		return "", nil, refusal(ownerAlone)
	}
	is, err := p.offTheTeam(ctx)
	if err != nil {
		return "", nil, err
	}
	details, seen := []string{}, map[string]bool{}
	for _, one := range people {
		id, _ := one.(string)
		at := slices.IndexFunc(is.Leaving, func(l leaver) bool { return l.ID == memql.BareShortId(id) })
		if at < 0 {
			return "", nil, refusal(lookAgain)
		}
		leaves := is.Leaving[at]
		if seen[leaves.ID] {
			continue
		}
		seen[leaves.ID] = true
		who, err := p.whoIs(ctx, d, leaves.ID, leaves.Name)
		if err != nil {
			return "", nil, err
		}
		details = append(append(details, leaves.Approval...), told("Stays", []string{who})...)
		details = append(details, "Would go on "+dayOf(leaves.LeavesAt)+" otherwise.")
	}
	return "Keep " + peopleCounted(len(seen)) + " on the team of " + d.company() + " whose Manager is gone.",
		append(details, "They keep their roles and permissions, and count as brought in by the Owner."), nil
}

// dayOf is a time of the Engine's as a day.
func dayOf(at string) string {
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "a day that is not known"
	}
	return when.UTC().Format("2 January 2006")
}

func (p *provider) bringBackWords(ctx context.Context, d *directory, args map[string]any) (string, []string, error) {
	id, _ := args["id"].(string)
	is, err := p.offTheTeam(ctx)
	if err != nil {
		return "", nil, err
	}
	at := slices.IndexFunc(is.People, func(one removed) bool { return one.ID == memql.BareShortId(id) })
	if at < 0 {
		return "", nil, refusal(lookAgain)
	}
	person := is.People[at]
	switch {
	case person.OwnerBringsBack && d.role != auth.AccountOwner:
		return "", nil, refusal(ownerAlone)
	case person.BeingErased:
		return "", nil, refusal(notAsAsked)
	case person.Revision == "" || person.Revision != args["revision"]:
		return "", nil, refusal(lookAgain)
	}
	there, _, err := p.theTeamsRoles(ctx)
	if err != nil {
		return "", nil, err
	}
	var roles []memql.TeamRole
	asked, _ := args["roles"].([]any)
	for _, one := range asked {
		id, _ := one.(string)
		at := slices.IndexFunc(there, func(role memql.RoleInUse) bool { return role.ID == memql.BareShortId(id) })
		if at < 0 {
			return "", nil, refusal(roleGone)
		}
		if !slices.ContainsFunc(roles, func(role memql.TeamRole) bool { return role.ID == there[at].ID }) {
			roles = append(roles, there[at].TeamRole)
		}
	}
	if len(roles) == 0 {
		return "", nil, refusal(needsRole)
	}
	details := append(slices.Concat(person.Approval, adminops.RolesForApproval(roles)), followsRoles, "They sign in with a letter to this address. Nothing that let them in before works again.")
	if connects(roles) {
		details = append(details, "Automatic builds of repositories that are read with their GitHub connection go on again.")
	}
	details = append(details, permissionLines("They had this beside their roles, and don't get it back", person.Permissions)...)
	return "Bring " + called(member{ID: person.ID, Name: person.Name, Email: person.Address}) + " back to the team of " + d.company() + ".", details, nil
}

// connects says whether one of these roles lets somebody connect repositories. What was read with a
// connection of theirs is read with it again then.
func connects(roles []memql.TeamRole) bool {
	return slices.ContainsFunc(roles, func(role memql.TeamRole) bool { return slices.Contains(role.Permissions, "pipelines/connect") })
}

// teamRemoved is who was removed and can be brought back, the last one first, and who is about to go
// because their Manager is gone. erasing says whether erasing waits, and since when and why.
func (p *provider) teamRemoved(ctx context.Context, d *directory, args map[string]any) (any, error) {
	after, err := pageAfter(args)
	if err != nil {
		return nil, err
	}
	is, err := p.offTheTeam(ctx)
	if err != nil {
		return nil, err
	}
	rows, leaving := []row{}, []map[string]any{}
	for _, one := range is.People {
		permissions := []map[string]any{}
		for _, had := range one.Permissions {
			permissions = append(permissions, map[string]any{"permission": had.Permission, "app": had.App, "appName": appCalled(had.App), "says": had.Says, "money": isMoney(had.Permission)})
		}
		rows = append(rows, row{placeIn(lastFirst(one.RemovedAt), one.Name, one.ID), func() any {
			return map[string]any{"id": one.ID, "name": one.Name, "email": one.Address, "place": one.Place, "left": one.Left,
				"removedAt": one.RemovedAt, "removedBy": one.RemovedBy, "erasedAt": one.ErasedAt, "beingErased": one.BeingErased, "overdue": one.Overdue,
				"roles": append([]named{}, one.Roles...), "permissions": permissions, "revision": one.Revision,
				"mayBringBack": !one.BeingErased && (!one.OwnerBringsBack || d.role == auth.AccountOwner)}
		}})
	}
	for _, one := range is.Leaving {
		m, _ := d.member(one.ID)
		leaving = append(leaving, map[string]any{"id": one.ID, "name": one.Name, "email": m.Email, "leavesAt": one.LeavesAt, "broughtInBy": one.BroughtInBy, "mayKeep": d.role == auth.AccountOwner})
	}
	out, err := page("people", rows, after)
	if err == nil {
		out["leaving"], out["erasing"] = leaving, is.Erasing
	}
	return out, err
}

// lastFirst is a time as a word that stands before those of all earlier ones, and behind them for
// no time.
func lastFirst(at string) string {
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "z"
	}
	return fmt.Sprintf("%020d", int64(1)<<60-when.Unix())
}
