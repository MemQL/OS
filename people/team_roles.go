package people

// team_roles.go -- the roles of the team, where places decide: which there are, who has them, what
// they give in the words of the apps, and how the Owner and the Managers change and give them.
//
// The Engine keeps the roles, judges each change by what is stored at that moment, and says before
// a change what it comes to. This app asks it as whoever calls, and passes on what it answers, also
// why it refuses something: {ok: false, code, message, about}. An id is called id here, as in the
// other lists of this app, and an app has its name beside it.

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// asked is a call of this app that is one of the Engine's.
type asked struct {
	run   string
	takes map[string]string // the Engine's names of the inputs, by this app's
}

// teamAsks are these calls by their method. A check says what the change would come to, and has the
// revision that goes with it.
var teamAsks = map[string]asked{
	"teamRoleCheck": {"roleCheck", map[string]string{"change": "change", "id": "roleId", "name": "name", "permissions": "permissions", "drop": "drop", "replacement": "replacementRoleId"}},
	"teamRoleSave":  {"roleSave", map[string]string{"id": "roleId", "name": "name", "permissions": "permissions", "drop": "drop", "revision": "revision"}},
	"teamRoleReset": {"roleReset", map[string]string{"id": "roleId", "revision": "revision"}},
	"teamRoleDelete": {"roleDelete",
		map[string]string{"id": "roleId", "replacement": "replacementRoleId", "revision": "revision"}},
	"teamPersonRolesCheck":       {"personRolesCheck", map[string]string{"id": "userId", "roles": "roleIds"}},
	"teamPersonRolesSet":         {"personRolesSet", map[string]string{"id": "userId", "roles": "roleIds", "revision": "revision"}},
	"teamPersonPermissionsCheck": {"personPermissionsCheck", map[string]string{"id": "userId", "permissions": "permissions"}},
	"teamPersonPermissionsSet":   {"personPermissionsSet", map[string]string{"id": "userId", "permissions": "permissions", "revision": "revision"}},
	"teamRemoveCheck":            {"personRemoveCheck", map[string]string{"id": "userId"}},
	"teamRemove":                 {"personRemove", map[string]string{"id": "userId", "revision": "revision"}},
	"teamKeep":                   {"peopleKeep", map[string]string{"people": "userIds"}},
	"teamBringBack":              {"personBringBack", map[string]string{"id": "userId", "roles": "roleIds", "revision": "revision"}},
	"teamErasingGoOn":            {"erasingGoOn", map[string]string{"since": "since"}},
}

// teamReads are the reads of the roles, by their method.
var teamReads = map[string]func(*provider, context.Context, *directory, map[string]any) (any, error){
	"teamRoles": (*provider).teamRoles, "teamPerson": (*provider).teamPerson,
	"teamPermissions": (*provider).teamPermissions, "teamSuspended": (*provider).teamSuspended,
	"teamRemoved": (*provider).teamRemoved,
}

// onTeam is the company of the session for somebody who sees to the team: the Owner or a Manager,
// where places decide. Elsewhere the Engine says that there are no roles.
func (p *provider) onTeam(ctx context.Context, who caller) (*directory, error) {
	d, err := p.look(ctx, who, auth.VerbExecute, manageResource)
	switch {
	case err != nil:
		return nil, err
	case discovery.NeedsDataRight():
		return nil, memql.ErrNoPermissionsHere
	case !d.admits || !d.primary:
		return nil, memql.ErrCapabilityNotHeld
	}
	return d, nil
}

// askTheTeam has the Engine do or check what one of teamAsks is about.
//
// Somebody in their own session is answered why a change is refused. For an agent provider an answer
// means that it was made, so there it is an error (discovery.OfferedAction).
func (p *provider) askTheTeam(ctx context.Context, who caller, method string, args map[string]any) (any, error) {
	d, err := p.onTeam(ctx, who)
	if err != nil {
		return nil, err
	}
	of := teamAsks[method]
	ask := map[string]any{}
	for name, value := range args {
		its, takes := of.takes[name]
		if !takes {
			return nil, invalid("an input that this does not take")
		}
		if value != nil {
			ask[its] = value
		}
	}
	answer, err := p.answered(ctx, of.run, ask)
	if err == nil && teamWords[method] != nil && !d.signedIn {
		err = refusedChange(answer)
	}
	for name, empty := range whenRefused[method] {
		if _, has := answer[name]; !has && err == nil {
			answer[name] = empty
		}
	}
	delete(answer, "approval") // which stands in the words of the change
	return answer, err
}

// whenRefused is what a check answers beside the reason when the change would be refused, so that
// its answer always has the same fields.
var whenRefused = map[string]map[string]any{
	"teamRoleCheck":              {"revision": "", "role": nil, "people": []any{}, "onlyThisRole": []any{}, "needsReplacement": false, "invitations": 0, "sameAs": []any{}, "stayed": []any{}},
	"teamPersonRolesCheck":       {"rolesRevision": "", "gains": []any{}, "loses": []any{}, "ends": []any{}},
	"teamPersonPermissionsCheck": {"rolesRevision": "", "gains": []any{}, "loses": []any{}},
	"teamRemoveCheck": {"revision": "", "name": "", "place": "", "roles": []any{}, "permissions": []any{}, "signInKeys": 0, "sessions": 0, "connections": 0, "invitations": 0,
		"goesOn": []any{}, "broughtIn": []any{}, "namedIn": []any{}, "daysToBringBack": 0},
}

// answered is what one of the Engine's calls answers, in the words of this app.
func (p *provider) answered(ctx context.Context, run string, ask map[string]any) (map[string]any, error) {
	rows, err := p.call(ctx, "builtin "+run, ask)
	if unread := engineUnread(err); unread != nil {
		return nil, discovery.NotRead(unread)
	}
	if err != nil {
		return nil, err
	}
	// Beside the answer a row has an id of its own, which is nobody's.
	if len(rows) == 1 {
		if answer, ok := rows[0]["payload"].(map[string]any); ok {
			return inOurWords(answer).(map[string]any), nil
		}
	}
	return nil, errors.New("people: the Engine did not answer " + run)
}

// inOurWords is an answer of the Engine's with this app's names for the ids, and the name of each
// app beside it.
func inOurWords(answer any) any {
	switch answer := answer.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, value := range answer {
			switch name {
			case "roleId", "userId":
				name = "id"
			case "settings": // which have an address of theirs in them
				name = "namedIn"
			}
			out[name] = inOurWords(value)
		}
		if app, isApp := answer["app"].(string); isApp {
			out["appName"] = appCalled(app)
		}
		return out
	case []any:
		out := make([]any, len(answer))
		for i, value := range answer {
			out[i] = inOurWords(value)
		}
		return out
	}
	return answer
}

// appsWithoutScreens are what has permissions and no entry of its own in the catalogue.
var appsWithoutScreens = map[string]string{"settings": "Settings", "accounts": "Accounts", "reviews": "Reviews", "interface": "Interface"}

// AppName is what people call the app of a permission, and whether it has a name of its own here.
func AppName(app string) (name string, known bool) {
	if name, _, known = discovery.Registered(app); !known {
		name, known = appsWithoutScreens[app]
	}
	return cmp.Or(name, app), known
}

func appCalled(app string) string {
	name, _ := AppName(app)
	return name
}

type (
	// named is a role or a person in a list of them.
	named struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	// allowance is a permission in the words of its app. One that no app here has any more has no
	// words, and gives nothing.
	allowance struct {
		Permission string `json:"permission"`
		App        string `json:"app"`
		AppName    string `json:"appName"`
		Says       string `json:"says"`
		Gives      bool   `json:"gives"`
	}
	hasRole struct {
		named
		Suspended bool `json:"suspended"`
	}
)

func namesOf(roles []memql.TeamRole) []named {
	out := []named{}
	for _, role := range roles {
		out = append(out, named{role.ID, role.Name})
	}
	return out
}

func peopleOf(people []memql.TickedPerson) []hasRole {
	out := []hasRole{}
	for _, person := range people {
		out = append(out, hasRole{named{person.ID, person.Name}, person.Suspended})
	}
	return out
}

// theTeamsRoles are the roles that there are, and who is a member without one. The Engine leaves
// it to an app whom it tells: onTeam and look say so here.
func (p *provider) theTeamsRoles(ctx context.Context) ([]memql.RoleInUse, []memql.TickedPerson, error) {
	roles, without, err := p.engine.TeamRoles(ctx)
	if unread := engineUnread(err); unread != nil {
		err = discovery.NotRead(unread)
	}
	return roles, without, err
}

// teamRoles is every role with what it gives and who has it, and the members who have none.
func (p *provider) teamRoles(ctx context.Context, d *directory, args map[string]any) (any, error) {
	after, err := pageAfter(args)
	if err != nil {
		return nil, err
	}
	roles, without, err := p.theTeamsRoles(ctx)
	if err != nil {
		return nil, err
	}
	rows := []row{}
	for _, role := range roles {
		says := map[string]string{}
		for _, one := range memql.PermissionsInWords(role.Permissions) {
			says[one["permission"].(string)], _ = one["says"].(string)
		}
		permissions := []allowance{}
		for _, permission := range role.Permissions {
			app, _, _ := strings.Cut(permission, "/")
			permissions = append(permissions, allowance{permission, app, appCalled(app), says[permission], auth.GivenByARole(permission)})
		}
		rows = append(rows, row{placeIn("", role.Name, role.ID), func() any {
			return struct {
				named
				Shipped     bool        `json:"shipped"`
				Edited      bool        `json:"edited"`
				Permissions []allowance `json:"permissions"`
				People      []hasRole   `json:"people"`
				SameAs      []named     `json:"sameAs"`
			}{named{role.ID, role.Name}, role.Shipped, role.Edited, permissions, peopleOf(role.People), namesOf(role.Same)}
		}})
	}
	out, err := page("roles", rows, after)
	if err == nil {
		out["withoutRole"], out["mayChange"], out["needsApproval"] = peopleOf(without), true, !d.signedIn
	}
	return out, err
}

// teamPerson is somebody with who brought them in, their roles, what is ticked for them alone, and what they add up to:
// a permission is held when they can use it, and from names the roles that give it.
func (p *provider) teamPerson(ctx context.Context, d *directory, args map[string]any) (any, error) {
	in, err := inputs(args, "id")
	if err != nil {
		return nil, err
	}
	is, err := p.answered(ctx, "personPermissions", map[string]any{"userId": in[0]})
	if err != nil {
		return nil, err
	}
	// Whoever is not here is as one who is not theirs to see.
	if is["ok"] != true {
		return nil, memql.ErrCapabilityNotHeld
	}
	roles, _, err := p.theTeamsRoles(ctx)
	if err != nil {
		return nil, err
	}
	person, from := memql.BareShortId(in[0]), map[string][]string{}
	for _, role := range roles {
		if !slices.ContainsFunc(role.People, func(has memql.TickedPerson) bool { return has.ID == person }) {
			continue
		}
		for _, permission := range role.Permissions {
			if auth.GivenByARole(permission) {
				from[permission] = append(from[permission], role.Name)
			}
		}
	}
	for one := range permissionsOf(is) {
		name, _ := one["permission"].(string)
		one["from"] = append([]string{}, from[name]...)
	}
	m, here := d.member(person)
	if !here {
		away, err := p.suspended(ctx, person)
		if err != nil {
			return nil, err
		}
		if len(away) == 1 {
			m = away[0].member
		}
	}
	is["name"], is["email"] = m.Name, m.Email
	return is, nil
}

// teamPermissions is every permission that there is in the words of its app: what it needs, whether
// it is money, whether a role can have it, and whether whoever asks may give it.
func (p *provider) teamPermissions(ctx context.Context, _ *directory, args map[string]any) (any, error) {
	if len(args) > 0 {
		return nil, invalid("an input that this does not take")
	}
	is, err := p.answered(ctx, "permissionsOffered", nil)
	if err != nil {
		return nil, err
	}
	for one := range permissionsOf(is) {
		name, _ := one["permission"].(string)
		one["byRole"] = auth.GivenByARole(name)
	}
	return is, nil
}

// permissionsOf are the permissions of all apps in an answer of the Engine's.
func permissionsOf(is map[string]any) iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		apps, _ := is["apps"].([]any)
		for _, app := range apps {
			app, _ := app.(map[string]any)
			permissions, _ := app["permissions"].([]any)
			for _, one := range permissions {
				if one, ok := one.(map[string]any); ok && !yield(one) {
					return
				}
			}
		}
	}
}

// away is somebody who has a place on the team and is suspended.
type away struct {
	member
	place auth.Place
	roles []memql.TeamRole
}

// suspended are those of these people who are suspended and on the team, and all who are where nobody
// is named. The roster has none of them. Whoever was removed is not on the team any more, and
// is among those the Engine answers: 500 at a time, which ask follows to the end or fails.
func (p *provider) suspended(ctx context.Context, people ...string) ([]away, error) {
	ask := map[string]any{"state": "deactivated"}
	if len(people) > 0 {
		ids := []string{}
		for _, id := range people {
			ids = append(ids, "v1:identity:user:"+id)
		}
		ask["memberIds"] = ids
	}
	rows, err := p.call(ctx, "query searchUsers", ask)
	if errors.Is(err, memql.ErrCapabilityNotHeld) {
		return nil, err
	}
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	out := []away{}
	for _, row := range rows {
		if since, _ := row["suspendedAt"].(string); since == "" {
			continue
		}
		id, _ := row["id"].(string)
		stands, err := p.engine.PersonsTicks(ctx, memql.BareShortId(id))
		if err != nil {
			return nil, discovery.NotRead(err)
		}
		if !stands.Suspended || stands.Place == auth.PlaceNone {
			continue
		}
		email, _ := row["primaryEmail"].(string)
		one := away{member{ID: stands.ID, Name: stands.Name, Email: email}, stands.Place, stands.Roles}
		if discovery.Shown(one.Name) == "" {
			one.Name = email
		}
		out = append(out, one)
	}
	return out, nil
}

// teamSuspended is everybody who is suspended, with the place and the roles that they have again
// when that ends.
func (p *provider) teamSuspended(ctx context.Context, _ *directory, args map[string]any) (any, error) {
	after, err := pageAfter(args)
	if err != nil {
		return nil, err
	}
	people, err := p.suspended(ctx)
	if err != nil {
		return nil, err
	}
	rows := []row{}
	for _, one := range people {
		rows = append(rows, row{placeIn("", one.Name, one.ID), func() any {
			return struct {
				named
				Email string     `json:"email"`
				Place auth.Place `json:"place"`
				Roles []named    `json:"roles"`
			}{named{one.ID, one.Name}, one.Email, one.place, namesOf(one.roles)}
		}})
	}
	return page("people", rows, after)
}

// theSales is the permission that lets somebody see the sales, by its app.
var theSales = [2]string{"commerce", "sales"}

// seesSales says of everybody here whether they see the sales, for whoever sees to the team. It is
// given to somebody alone and never with a role, so no role tells it.
func (p *provider) seesSales(ctx context.Context, d *directory) (map[string]bool, error) {
	stands := map[string]auth.Standing{}
	for _, role := range d.teamRoles {
		for _, person := range role.People {
			stands[person.ID] = person.Standing
		}
	}
	for _, person := range d.withoutRole {
		stands[person.ID] = person.Standing
	}
	out := map[string]bool{}
	for _, m := range d.people {
		is, known := stands[m.ID]
		if !known { // the Owner or a Manager
			person, err := p.engine.PersonsTicks(ctx, m.ID)
			if err != nil {
				return nil, discovery.NotRead(err)
			}
			is = person.Standing
		}
		out[m.ID] = is.HoldsPermission(theSales[0], theSales[1])
	}
	return out, nil
}

// ownAccount is the instance's own, whose people are the team.
const ownAccount = "self"

// themselves puts a member into a directory that shows them nobody: with their address, their roles
// and whether they see the sales.
func (p *provider) themselves(ctx context.Context, d *directory) error {
	is, err := p.engine.PersonsTicks(ctx, d.me)
	if err != nil {
		return discovery.NotRead(err)
	}
	if is.Standing.Place != auth.PlaceMember {
		return nil
	}
	d.own, d.sales = namesOf(is.Roles), map[string]bool{d.me: is.Standing.HoldsPermission(theSales[0], theSales[1])}
	if slices.ContainsFunc(d.people, func(m member) bool { return m.ID == d.me }) {
		return nil
	}
	rows, err := p.call(ctx, "query currentUser", nil)
	if unread := engineUnread(err); unread != nil {
		err = discovery.NotRead(unread)
	}
	if err != nil || len(rows) != 1 {
		return err
	}
	me := member{ID: d.me, Role: auth.AccountMember}
	me.Name, _ = rows[0]["displayName"].(string)
	me.Email, _ = rows[0]["primaryEmail"].(string)
	if discovery.Shown(me.Name) == "" {
		me.Name = me.Email
	}
	d.people = append(d.people, me)
	return nil
}

// lookOver is look, and for whoever sees to the team also the roles that there are and who has them.
func (p *provider) lookOver(ctx context.Context, who caller, verb, grant string) (*directory, error) {
	d, err := p.look(ctx, who, verb, grant)
	if err != nil || !d.admits || !d.primary {
		return d, err
	}
	d.teamRoles, d.withoutRole, err = p.theTeamsRoles(ctx)
	return d, err
}

// rolesOf are somebody's roles, and nil for whoever is told of none.
func (d *directory) rolesOf(person string) *[]named {
	return d.rolesWhere(func(role memql.RoleInUse) bool {
		return slices.ContainsFunc(role.People, func(has memql.TickedPerson) bool { return has.ID == person })
	})
}

// brings are the roles that an invitation gives, of those that there still are, and nil for whoever
// is told of none.
func (d *directory) brings(i invitation) *[]named {
	return d.rolesWhere(func(role memql.RoleInUse) bool { return slices.Contains(i.RoleIDs, role.ID) })
}

func (d *directory) rolesWhere(so func(memql.RoleInUse) bool) *[]named {
	if d.teamRoles == nil {
		return nil
	}
	out := []named{}
	for _, role := range d.teamRoles {
		if so(role) {
			out = append(out, named{role.ID, role.Name})
		}
	}
	return &out
}

// lapsed says that nobody can come in by an invitation any more, because it brings no role: it is
// from before there were any, or its roles were deleted. Its address can be invited again.
func (d *directory) lapsed(i invitation) bool {
	brings := d.brings(i)
	return brings != nil && len(*brings) == 0
}

// replaced says that an address was invited again since an invitation lapsed.
func (d *directory) replaced(i invitation) bool {
	return d.lapsed(i) && slices.ContainsFunc(d.invitations, func(o invitation) bool { return strings.EqualFold(o.Email, i.Email) && !d.lapsed(o) })
}
