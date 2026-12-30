package deploycmd

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The roles of the team, by command, on an instance where what somebody may do goes by them. The
// instance judges each change and says why it refuses one, and that is passed on.

// Why a command that is for an instance with the older roles does nothing here.
var (
	errManagerByPasskey = errors.New("only the Owner removes a Manager, with their passkey, and nothing was changed. They do it on the page /identity/manager of this instance")
	errNobodyReturns    = errors.New("nobody is brought back on this instance, and nothing was changed. person-role gives a role to somebody who is outside the organization")
	errLookFirst        = errors.New("nothing was changed. Run person-remove with --check first: it says what this comes to, and prints a revision. Then run it again with --revision and that one")
	errNoLook           = errors.New("--check and --revision are for an instance where the team has roles of its own, and nothing was changed")
	errNoAppGroups      = errors.New("no group opens an app on this instance, and nothing was changed. person-roles without a flag lists the roles that there are, and person-role gives them")
	errOwnerHasAll      = errors.New("the Owner of this instance may do everything, so there is nothing to open or close, and nothing was changed")

	errNotTheirTeam = errors.New("only the Owner and the Managers of this instance see who is on the team and give roles, and nothing was changed")
	errOneTeam      = errors.New("the team and its roles are those of the instance's main organization, so leave --account out. Nothing was changed")
)

// onlyTeam refuses another organization than the one that the team is of.
func onlyTeam(account string) error {
	if bareOf(orDefault(account, primaryAccount)) != primaryAccount {
		return errOneTeam
	}
	return nil
}

// goesByTeam says of a roster, or of why it is not shown, that the team has roles of its own.
func goesByTeam(r *roster, err error) bool {
	return err == nil && r.byPermissions() || errors.Is(err, errNotTheirTeam) || errors.Is(err, errOneTeam)
}

type teamRole struct {
	ID          string `json:"roleId"`
	Name        string `json:"name"`
	Permissions []struct {
		Permission string `json:"permission"`
		Says       string `json:"says"`
		Gives      bool   `json:"gives"`
	} `json:"permissions"`
	People []struct {
		ID   string `json:"userId"`
		Name string `json:"name"`
	} `json:"people"`
}

type teamRoles struct {
	Roles       []teamRole `json:"roles"`
	WithoutRole []struct {
		ID   string `json:"userId"`
		Name string `json:"name"`
	} `json:"withoutRole"`
}

func readTeamRoles(ctx context.Context, c Call) (*teamRoles, error) {
	row, err := single(ctx, c, "builtin rolesList", nil)
	if err != nil {
		return nil, err
	}
	out := &teamRoles{}
	if err := decodeStored(row, out); err != nil {
		return nil, errors.New("the instance's list of roles cannot be read")
	}
	return out, nil
}

// of are the names of somebody's roles.
func (r *teamRoles) of(person string) []string {
	names := []string{}
	for _, role := range r.Roles {
		for _, has := range role.People {
			if bareOf(has.ID) == person {
				names = append(names, role.Name)
			}
		}
	}
	return names
}

// give says whether one of these roles gives a permission.
func (r *teamRoles) give(ids []string, permission string) bool {
	for _, role := range r.Roles {
		for _, one := range role.Permissions {
			if one.Permission == permission && one.Gives && slices.Contains(ids, role.ID) {
				return true
			}
		}
	}
	return false
}

// named are the ids of the roles in a text: names or ids with commas between them. A name may have
// a comma of its own when it is the only one.
func (r *teamRoles) named(text string) ([]string, error) {
	find := func(name string) string {
		for _, role := range r.Roles {
			if name = strings.TrimSpace(name); role.ID == name || strings.EqualFold(role.Name, name) {
				return role.ID
			}
		}
		return ""
	}
	if id := find(text); id != "" {
		return []string{id}, nil
	}
	ids := []string{}
	for _, name := range strings.Split(text, ",") {
		id := find(name)
		if id == "" {
			names := []string{}
			for _, role := range r.Roles {
				names = append(names, role.Name)
			}
			return nil, fmt.Errorf("there is no role %q. The roles are %s; --role takes one, or several with commas between them", strings.TrimSpace(name), strings.Join(names, ", "))
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// saved reads the answer to a change on the team, which says why it is refused.
func saved(row map[string]any, err error) (map[string]any, error) {
	if err == nil && row["ok"] != true {
		return nil, fmt.Errorf("nothing was changed: %s", orDefault(col(row, "message"), col(row, "code")))
	}
	return row, err
}

// inWords are permissions as people read them.
func inWords(permissions any) []string {
	says := []string{}
	for _, one := range records(permissions) {
		says = append(says, orDefault(col(one, "says"), col(one, "permission")))
	}
	return says
}

// teamPeople lists everybody with their place, and the members with their roles. Beside them stand
// those who were removed and can be brought back, and those who go because their Manager is gone.
func teamPeople(ctx context.Context, c Call, r *roster) (map[string]any, error) {
	roles, err := readTeamRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	people := []map[string]any{}
	for _, p := range r.People {
		is := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "place": place(p.Role)}
		if is["place"] == "member" {
			is["roles"] = roles.of(p.ID)
		}
		people = append(people, is)
	}
	off, err := saved(single(ctx, c, "builtin peopleRemoved", nil))
	if err != nil {
		return nil, err
	}
	removed, leaving := []map[string]any{}, []map[string]any{}
	for _, one := range records(off["people"]) {
		removed = append(removed, map[string]any{"id": bareOf(col(one, "userId")), "name": col(one, "name"), "email": col(one, "address"), "removedAt": col(one, "removedAt"), "erasedAt": col(one, "erasedAt")})
	}
	for _, one := range records(off["leaving"]) {
		leaving = append(leaving, map[string]any{"id": bareOf(col(one, "userId")), "name": col(one, "name"), "leavesAt": col(one, "leavesAt")})
	}
	return map[string]any{"accountId": r.AccountID, "organization": r.AccountName, "yourPlace": place(r.ActorRole), "people": people, "removed": removed, "leaving": leaving}, nil
}

// teamPersonRole gives somebody these roles in place of the ones that they had. The save carries
// the revision of what the instance said that it comes to. Money that was given to them alone and
// would end does not come back with other roles, so it ends only when moneyEnds says so.
func teamPersonRole(ctx context.Context, c Call, r *roster, who, role string, moneyEnds bool) (map[string]any, error) {
	p := r.find(strings.TrimSpace(who))
	if p == nil {
		return nil, fmt.Errorf("%s is not among the people you see here; people lists them, and person-invite adds somebody new", who)
	}
	roles, err := readTeamRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	ids, err := roles.named(role)
	if err != nil {
		return nil, err
	}
	args := map[string]any{"userId": p.ID, "roleIds": ids}
	checked, err := saved(single(ctx, c, "builtin personRolesCheck", args))
	if err != nil {
		return nil, err
	}
	if ends := inWords(checked["ends"]); len(ends) > 0 && !moneyEnds {
		return nil, fmt.Errorf("nothing was changed. With these roles this ends for %s, and no role brings it back: %s. If that is meant, run the command again with --let-money-end", p.called(), strings.Join(ends, "; "))
	}
	args["revision"] = checked["rolesRevision"]
	done, err := saved(single(ctx, c, "builtin personRolesSet", args))
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, one := range records(done["roles"]) {
		names = append(names, col(one, "name"))
	}
	return map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "was": roles.of(p.ID), "roles": names, "gains": inWords(done["gains"]), "loses": inWords(done["loses"]), "ends": inWords(done["ends"])}, nil
}

// teamInvite adds somebody new with their roles, and prints a link for their first passkey.
func teamInvite(ctx context.Context, c Call, r *roster, email, name, role string) (map[string]any, error) {
	if p := r.find(email); p != nil {
		return nil, fmt.Errorf("%s is here already, so nobody was added. person-role gives them other roles, and person-link a link for a passkey", p.called())
	}
	roles, err := readTeamRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	ids, err := roles.named(role)
	if err != nil {
		return nil, err
	}
	p := &rosterPerson{ID: "user-" + strings.ToLower(rand.Text()), Name: orDefault(strings.TrimSpace(name), email), Email: email}
	if _, err := c(ctx, "mutation createUser", map[string]any{"userId": p.ID, "displayName": p.Name, "primaryEmail": email, "role": "viewer", "roleIds": ids}); err != nil {
		return nil, fmt.Errorf("%s was not added. The Owner or a Manager adds somebody, signed in as themselves, to roles that give nothing they do not have, and with an address that nobody here has (%w)", email, err)
	}
	link, err := issueLink(ctx, c, p, inviteSeconds)
	if err != nil {
		return nil, fmt.Errorf("%s was added, but got no link: %w", email, err)
	}
	names := []string{}
	for _, one := range roles.Roles {
		if slices.Contains(ids, one.ID) {
			names = append(names, one.Name)
		}
	}
	return map[string]any{"id": p.ID, "name": p.Name, "email": email, "roles": names, "added": true, "link": link, "linkWorks": "once, within 24 hours"}, nil
}

// teamRolesList lists the roles that there are, what each gives and who has it.
func teamRolesList(ctx context.Context, c Call) (map[string]any, error) {
	is, err := readTeamRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	roles, without := []map[string]any{}, []string{}
	for _, role := range is.Roles {
		gives, people := []string{}, []string{}
		for _, one := range role.Permissions {
			if one.Gives {
				gives = append(gives, orDefault(one.Says, one.Permission))
			}
		}
		for _, one := range role.People {
			people = append(people, orDefault(one.Name, one.ID))
		}
		roles = append(roles, map[string]any{"id": role.ID, "name": role.Name, "gives": gives, "people": people})
	}
	for _, one := range is.WithoutRole {
		without = append(without, orDefault(one.Name, one.ID))
	}
	return map[string]any{"roles": roles, "withoutRole": without}, nil
}

// teamRemove takes a member off the team. The revision comes from a look, and nobody is removed when
// something moved since. looks says that it only looks.
func teamRemove(ctx context.Context, c Call, r *roster, who, revision string, looks bool) (map[string]any, error) {
	p := r.find(strings.TrimSpace(who))
	if p == nil {
		return nil, notSeen(who)
	}
	if place(p.Role) == "manager" {
		return nil, errManagerByPasskey
	}
	if !looks && revision == "" {
		return nil, errLookFirst
	}
	args := map[string]any{"userId": p.ID}
	is, err := saved(single(ctx, c, "builtin personRemoveCheck", args))
	if err != nil {
		return nil, err
	}
	names, goesOn, namedIn := []string{}, []string{}, []string{}
	for _, one := range records(is["roles"]) {
		names = append(names, col(one, "name"))
	}
	for _, one := range records(is["goesOn"]) {
		goesOn = append(goesOn, col(one, "name")+": "+col(one, "says"))
	}
	for _, one := range records(is["namedIn"]) {
		namedIn = append(namedIn, settingCalled(col(one, "kind"), col(one, "id")))
	}
	out := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "was": names, "loses": inWords(is["permissions"]), "goesOn": goesOn, "removed": !looks,
		"namedIn": namedIn, "signIns": is["sessions"], "connections": is["connections"], "invitations": is["invitations"], "daysToBringBack": is["daysToBringBack"]}
	if looks {
		out["revision"] = is["revision"]
		return out, nil
	}
	args["revision"] = revision
	if _, err := saved(single(ctx, c, "builtin personRemove", args)); err != nil {
		return nil, err
	}
	return out, nil
}

// settingCalled is a setting that has somebody's address, as people know it. One of an app has the
// app as its kind.
func settingCalled(kind, id string) string {
	switch {
	case kind == "v1:accounts:account":
		return "the organization's own address"
	case kind == "v1:identity:clusterSettings":
		return "how people sign in"
	case !strings.Contains(kind, ":"):
		return id + " (" + kind + ")"
	}
	return bareOf(id)
}

// PersonReturn brings somebody back who was taken off the team, as a member with these roles.
func PersonReturn(ctx context.Context, c Call, who, role string) (map[string]any, error) {
	if err := givesRoles(ctx, c); err == nil {
		return nil, errNobodyReturns
	} else if !errors.Is(err, errPermissions) {
		return nil, err
	}
	row, err := saved(single(ctx, c, "builtin peopleRemoved", nil))
	if err != nil {
		return nil, err
	}
	who = strings.TrimSpace(who)
	var found map[string]any
	for _, one := range records(row["people"]) {
		if bareOf(col(one, "userId")) != bareOf(who) && !strings.EqualFold(col(one, "address"), who) {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("two people who were taken off the team had the address %s, and nothing was changed. people lists the id of each", who)
		}
		found = one
	}
	if found == nil {
		return nil, fmt.Errorf("%s is not among those who were taken off the team and can be brought back, and nothing was changed. people lists them", who)
	}
	roles, err := readTeamRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	ids, err := roles.named(role)
	if err != nil {
		return nil, err
	}
	done, err := saved(single(ctx, c, "builtin personBringBack", map[string]any{"userId": bareOf(col(found, "userId")), "roleIds": ids, "revision": found["revision"]}))
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, one := range records(done["roles"]) {
		names = append(names, col(one, "name"))
	}
	out := map[string]any{"id": bareOf(col(found, "userId")), "name": col(found, "name"), "email": col(found, "address"), "roles": names, "returned": true}
	if roles.give(ids, "pipelines/connect") {
		out["note"] = "Automatic builds of repositories that are read with their GitHub connection go on again."
	}
	return out, nil
}
