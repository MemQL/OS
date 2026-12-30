package deploycmd

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
)

// The people of an organization, by command. The instance decides every change
// again by its own rules, and its refusals carry a reference and no reason, so
// what can be known beforehand is refused here, in words anybody understands.

// primaryAccount is the instance's main organization, the only one whose
// people can hold a role that opens one app.
const primaryAccount = "self"

// An appRole opens one app and nothing else. Its people are viewers of the
// organization who are also in the role's group, and the group holds the
// grants. The engine reads groups and grants on every request, so a role given
// or taken away counts at the next one, also for somebody already signed in.
type appRole struct {
	name, group string
	grants      []string
	merchant    bool // the app refuses it to whoever helps run the instance, and not to its owner
}

var appRoles = []appRole{
	{"wholesale", "Wholesale only", []string{"read app:wholesale", "execute app:deployables/wholesale", "create data"}, true},
	{"reviews", "Reviews only", []string{"execute app:deployables/reviews", "update data"}, true},
	{"email", "Email only", []string{"read app:campaigns", "execute app:campaigns/write", "execute app:campaigns/send", "execute app:campaigns/set-up", "create data", "update data"}, false},
}

// endedToo is what a role gave before, which may still be stored for somebody:
// closing the apps to them ends it with the rest.
var endedToo = []string{"execute app:campaigns/manage"}

const roleNames = "the roles are admin, developer, member and viewer, or one or more of wholesale, reviews and email with commas between them"

// How long a link that adds a passkey works: a day for somebody new, and the
// engine's own quarter of an hour for somebody known, whom it could sign in as.
const inviteSeconds, linkSeconds = 24 * 60 * 60, 15 * 60

// Where one person holds both owner roles, a role above viewer is also one of
// the instance, which a connection keeps until the engine checks it again.
const lingers = "where one person owns both the instance and the organization, a connection this person has open now can keep the old role for up to 5 minutes; then they sign in again"

type rosterPerson struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Email        string `json:"email"`
	Role         string `json:"role"`
	PrimaryStaff bool   `json:"primaryStaff"` // runs the instance itself
	off          bool   // they are suspended: their sign-in is switched off, so nothing here would open for them
}

type rosterGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	UserIDs []string `json:"userIds"`
}

type roster struct {
	AccountID        string         `json:"accountId"`
	AccountName      string         `json:"accountName"`
	OwnerUserID      string         `json:"ownerUserId"`
	ActorRole        string         `json:"actorRole"`
	CanManageMembers bool           `json:"canManageMembers"`
	SeesPeople       bool           `json:"seesPeople"`
	Revision         string         `json:"revision"`
	People           []rosterPerson `json:"people"`
	Candidates       []rosterPerson `json:"candidates"`
	Groups           []rosterGroup  `json:"groups"`
	me               string
}

// errPermissions refuses what goes by the older roles on an instance where the team has roles of its own.
var errPermissions = errors.New("the older roles give nobody anything on this instance, and nothing was changed")

// Who sees and changes the people of an organization, and who gives somebody a link: where roles
// decide, and where the instance did not say how it decides.
const (
	refused       = "only somebody who manages this organization sees and changes its people: its Owner or an Admin, or the Instance Owner"
	refusedEither = "only somebody who manages this organization sees and changes its people: the Owner or a Manager, and where roles decide its Owner or an Admin, or the Instance Owner"
	linksTeam     = "The Owner or a Manager runs"
	linksRoles    = "The Instance Owner runs"
	linksEither   = "The Owner or a Manager runs, and where roles decide the Instance Owner"
)

// decides is how an instance says who may do what, as far as it told.
type decides int

const (
	unknown decides = iota
	byTeam
	byRoles
)

// asksHow asks the instance what the person may do. It answers that by their roles on the team
// only where it goes by them, and refuses by a code elsewhere. Whoever has no place is refused
// where it goes by them.
func asksHow(ctx context.Context, c Call) decides {
	_, err := single(ctx, c, "builtin myPermissions", nil)
	var no Refused
	switch {
	case err == nil, errors.As(err, &no) && (no.Code == "no_place" || no.Code == "access_unavailable"):
		return byTeam
	case no.Code == "permissions_not_used":
		return byRoles
	}
	return unknown
}

// byPermissions says that the instance goes by the permissions of each person. It shows its people
// to the Owner and the Managers then, and lets nobody change them this way.
func (r *roster) byPermissions() bool {
	return r.SeesPeople && !r.CanManageMembers && auth.AccountRoleRank(auth.AccountRole(r.ActorRole)) >= auth.AccountRoleRank(auth.AccountAdmin)
}

// managedRoster reads the organization's people for somebody who changes them.
func managedRoster(ctx context.Context, c Call, account string) (*roster, error) {
	r, err := shownRoster(ctx, c, account)
	if err == nil && r.byPermissions() {
		return nil, errPermissions
	}
	return r, err
}

// givesRoles refuses where no role is given. What cannot be read here is no reason to refuse: the
// instance decides about each change itself.
func givesRoles(ctx context.Context, c Call) error {
	if _, err := managedRoster(ctx, c, primaryAccount); errors.Is(err, errPermissions) {
		return err
	}
	return nil
}

// shownRoster reads the organization's people for somebody who manages them.
func shownRoster(ctx context.Context, c Call, account string) (*roster, error) {
	me, err := single(ctx, c, "query currentUser", nil)
	if err != nil {
		return nil, err
	}
	row, err := single(ctx, c, "builtin accountAccess", map[string]any{"accountId": orDefault(account, primaryAccount)})
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", notShown(ctx, c, account), err)
	}
	r := &roster{me: bareOf(col(me, "id"))}
	if err := decodeStored(row, r); err != nil {
		return nil, errors.New("the instance's list of people cannot be read")
	}
	if !r.CanManageMembers && !r.byPermissions() {
		return nil, notShown(ctx, c, account)
	}
	return r, nil
}

// notShown says who sees the people of an organization, to somebody who does not.
func notShown(ctx context.Context, c Call, account string) error {
	switch asksHow(ctx, c) {
	case byRoles:
		return errors.New(refused)
	case unknown:
		return errors.New(refusedEither)
	}
	if err := onlyTeam(account); err != nil {
		return err
	}
	return errNotTheirTeam
}

// update makes one change, and keeps the list as it is after it: each change
// names the revision the one before it left.
func (r *roster) update(ctx context.Context, c Call, args map[string]any) error {
	args["accountId"], args["revision"] = r.AccountID, r.Revision
	row, err := single(ctx, c, "builtin accountAccessUpdate", args)
	if err != nil {
		return fmt.Errorf("the instance did not confirm the change; somebody else may have changed the list just now, so look at it with people and run the command again (%w)", err)
	}
	next := &roster{me: r.me}
	if err := decodeStored(row, next); err != nil {
		return errors.New("the change was made, but the list read back cannot be read; look at it with people")
	}
	*r = *next
	return nil
}

// find is the person with an id or an email address, in the organization or
// among those who have a sign-in and are not in it.
func (r *roster) find(who string) *rosterPerson {
	for _, list := range [][]rosterPerson{r.People, r.Candidates} {
		for i := range list {
			if list[i].ID == bareOf(who) || strings.EqualFold(list[i].Email, who) {
				return &list[i]
			}
		}
	}
	return nil
}

// group is the group of a role that opens one app, nil when it is not made
// yet. A group is known by its name, so two of one name are refused.
func (r *roster) group(role appRole) (*rosterGroup, error) {
	var found *rosterGroup
	for i := range r.Groups {
		if g := &r.Groups[i]; g.Kind == "custom" && g.Name == role.group {
			if found != nil {
				return nil, fmt.Errorf("the organization has two groups named %q, so it is unclear which one gives the role; one has to be renamed or closed first", role.group)
			}
			found = g
		}
	}
	return found, nil
}

// roleOf is what a person holds, in the form person-role takes: a role of the
// organization, or the apps a viewer's groups open.
func (r *roster) roleOf(p *rosterPerson) string {
	var held []string
	for _, role := range appRoles {
		if g, err := r.group(role); err == nil && g != nil && slices.Contains(g.UserIDs, p.ID) {
			held = append(held, role.name)
		}
	}
	if p.Role != "" && (len(held) == 0 || p.Role != string(auth.AccountViewer)) {
		held = append([]string{p.Role}, held...)
	}
	return strings.Join(held, ",")
}

// others names the groups a person is in that give none of these roles. No
// command here changes who is in them.
func (r *roster) others(id string) (names []string) {
	for _, g := range r.Groups {
		if g.Kind == "custom" && slices.Contains(g.UserIDs, id) && !slices.ContainsFunc(appRoles, func(a appRole) bool { return a.group == g.Name }) {
			names = append(names, g.Name)
		}
	}
	return names
}

// check refuses, before anything is changed, what the instance would refuse:
// next is the role of the organization the person would hold, "" for none.
func (r *roster) check(p *rosterPerson, next auth.AccountRole) error {
	switch {
	case p.ID == r.me:
		return errors.New("you cannot change your own role; another person who manages the organization has to")
	case p.ID == r.OwnerUserID:
		return fmt.Errorf("%s owns the organization. That changes only by handing the organization over, not with a role", p.called())
	case !auth.MayManageAccountMember(auth.AccountRole(r.ActorRole), auth.AccountRole(p.Role), next):
		return fmt.Errorf("you are its %s, so you can manage only people and roles below that", r.ActorRole)
	}
	return nil
}

// option names the organization in a command somebody runs next.
func (r *roster) option() string {
	if r.AccountID == primaryAccount {
		return ""
	}
	return " --account " + r.AccountID
}

func notSeen(who string) error {
	return fmt.Errorf("%s is not among the people you see here; people lists them. Only the organization's Owner or the Instance Owner gives the first role to somebody who has a sign-in, and person-invite adds somebody who has none", who)
}

func (p *rosterPerson) switchedOff() error {
	return fmt.Errorf("%s has a sign-in that is switched off, so a role or a link would open nothing for them; the instance has to switch it on again first", p.called())
}

func (p *rosterPerson) called() string { return orDefault(p.Name, orDefault(p.Email, p.ID)) }

// wanted is a role as it was asked for: one of the organization's, or the apps
// it opens, for a viewer.
type wanted struct {
	role auth.AccountRole
	apps []string
}

// String is the role as roleOf names it.
func (w wanted) String() string {
	names := []string{}
	for _, role := range appRoles {
		if slices.Contains(w.apps, role.name) {
			names = append(names, role.name)
		}
	}
	return orDefault(strings.Join(names, ","), string(w.role))
}

func readRole(account, text string) (wanted, error) {
	names := strings.Split(strings.ToLower(text), ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	if role := auth.AccountRole(names[0]); len(names) == 1 && auth.ValidAccountRole(role) && role != auth.AccountOwner {
		return wanted{role: role}, nil
	}
	for _, name := range names {
		if !slices.ContainsFunc(appRoles, func(r appRole) bool { return r.name == name }) {
			return wanted{}, errors.New(roleNames)
		}
	}
	if orDefault(account, primaryAccount) != primaryAccount {
		return wanted{}, errors.New("wholesale, reviews and email are roles of the instance's main organization; a client's organization has admin, developer, member and viewer")
	}
	return wanted{role: auth.AccountViewer, apps: names}, nil
}

// ready refuses a wanted role the person cannot get, before anything is changed.
func (r *roster) ready(p *rosterPerson, w wanted) error {
	if err := r.check(p, w.role); err != nil {
		return err
	}
	for _, role := range appRoles {
		g, err := r.group(role)
		if err != nil {
			return err
		}
		if g == nil && slices.Contains(w.apps, role.name) {
			return fmt.Errorf("the role %s is not set up on this instance yet; person-roles sets it up", role.name)
		}
	}
	if len(w.apps) > 0 && p.PrimaryStaff {
		return fmt.Errorf("%s helps run the instance itself, so a role that opens one app would not limit them. Make them a viewer first with --role viewer; if that does not change it, the Instance Owner has to", p.called())
	}
	return nil
}

// give puts the wanted role in place of the one the person holds. What goes is
// taken away first, so a change that stops halfway leaves less open, not more.
// Groups that give none of these roles stay as they are.
func (r *roster) give(ctx context.Context, c Call, id string, w wanted) error {
	move := func(add bool) error {
		for _, role := range appRoles {
			g, err := r.group(role)
			if err != nil {
				return err
			}
			if g == nil || slices.Contains(w.apps, role.name) != add || slices.Contains(g.UserIDs, id) == add {
				continue
			}
			args := map[string]any{"operation": "groupMembers", "groupId": g.ID, "userIds": []string{id}}
			if !add {
				args["remove"] = true
			}
			if err := r.update(ctx, c, args); err != nil {
				return err
			}
		}
		return nil
	}
	if err := move(false); err != nil {
		return err
	}
	if p := r.find(id); p == nil || p.Role != string(w.role) {
		if err := r.update(ctx, c, map[string]any{"operation": "members", "role": string(w.role), "userIds": []string{id}}); err != nil {
			return err
		}
	}
	return move(true)
}

// place is what somebody is on an instance that goes by permissions, from the role the list has
// for it.
func place(role string) string {
	switch auth.AccountRole(role) {
	case auth.AccountOwner:
		return "owner"
	case auth.AccountAdmin:
		return "manager"
	}
	return "member"
}

// People lists the organization's people with the role of each, and who has a
// sign-in on the instance and is not in it. On an instance that goes by permissions
// it lists everybody with their place and their roles.
func People(ctx context.Context, c Call, account string) (map[string]any, error) {
	r, err := shownRoster(ctx, c, account)
	if err != nil {
		return nil, err
	}
	if r.byPermissions() {
		return teamPeople(ctx, c, r)
	}
	people, outside := []map[string]any{}, []map[string]any{}
	for i := range r.People {
		p := &r.People[i]
		shown := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "role": r.roleOf(p)}
		if others := r.others(p.ID); others != nil {
			shown["otherGroups"] = others
		}
		people = append(people, shown)
	}
	for _, p := range r.Candidates {
		outside = append(outside, map[string]any{"id": p.ID, "name": p.Name, "email": p.Email})
	}
	return map[string]any{"accountId": r.AccountID, "organization": r.AccountName, "yourRole": r.ActorRole, "people": people, "outside": outside}, nil
}

// PersonRole gives a person a role in place of the one they held, and names the
// other groups they are still in: what those open stays open. Where the team has roles of its own,
// moneyEnds says that money given to them alone may end for good.
func PersonRole(ctx context.Context, c Call, account, who, role string, moneyEnds bool) (map[string]any, error) {
	w, noRole := readRole(account, role)
	r, err := shownRoster(ctx, c, account)
	if goesByTeam(r, err) {
		if err = cmp.Or(err, onlyTeam(account)); err != nil {
			return nil, err
		}
		return teamPersonRole(ctx, c, r, who, role, moneyEnds)
	}
	if err = cmp.Or(noRole, err); err != nil {
		return nil, err
	}
	who = strings.TrimSpace(who)
	p := r.find(who)
	if p == nil {
		return nil, notSeen(who)
	}
	if err := r.ready(p, w); err != nil {
		return nil, err
	}
	out := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "was": r.roleOf(p)}
	if p.Role != "" && p.Role != string(auth.AccountViewer) && p.Role != string(w.role) {
		out["note"] = lingers
	}
	if err := r.give(ctx, c, p.ID, w); err != nil {
		return nil, err
	}
	if p = r.find(col(out, "id")); p == nil {
		return nil, errors.New("the change was made, but the person is not in the list read back; look at it with people")
	}
	out["role"] = r.roleOf(p)
	if others := r.others(p.ID); others != nil {
		out["otherGroups"] = others
	}
	return out, nil
}

// suspended finds somebody the organization has suspended. The instance leaves
// them off its lists and keeps them in the organization's own group, by their id
// alone. Whoever runs the instance can look up whose it is, and an address too.
func (r *roster) suspended(ctx context.Context, c Call, who string) (*rosterPerson, error) {
	inside := func(id string) bool {
		return slices.ContainsFunc(r.Groups, func(g rosterGroup) bool { return g.Kind == "account" && slices.Contains(g.UserIDs, id) })
	}
	p, err := signIns(ctx, c, who)
	switch {
	case p != nil && p.off && !inside(p.ID):
		return nil, fmt.Errorf("%s is suspended and is not in this organization", p.called())
	case p != nil && p.off:
		return p, nil
	case p == nil && inside(bareOf(who)):
		return &rosterPerson{ID: bareOf(who), off: true}, nil
	case err != nil:
		return nil, fmt.Errorf("%w. If they are suspended, no list names them, and the Instance Owner runs: person-remove --person %s%s (%w)", notSeen(who), who, r.option(), err)
	}
	return nil, notSeen(who)
}

// PersonRemove takes a person out of the organization, and out of its groups,
// also somebody who is suspended where roles decide.
func PersonRemove(ctx context.Context, c Call, account, who, revision string, looks bool) (map[string]any, error) {
	r, err := shownRoster(ctx, c, account)
	if goesByTeam(r, err) {
		if err = cmp.Or(err, onlyTeam(account)); err != nil {
			return nil, err
		}
		return teamRemove(ctx, c, r, who, strings.TrimSpace(revision), looks)
	}
	if err != nil {
		return nil, err
	}
	if looks || revision != "" {
		return nil, errNoLook
	}
	who = strings.TrimSpace(who)
	p := r.find(who)
	if p == nil {
		if p, err = r.suspended(ctx, c, who); err != nil {
			return nil, err
		}
	}
	if p.Role == "" && !p.off {
		return nil, fmt.Errorf("%s is not in this organization", p.called())
	}
	if err := r.check(p, ""); err != nil {
		return nil, err
	}
	out := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "was": r.roleOf(p), "role": ""}
	switch {
	case p.off:
		out["suspended"] = true
		out["note"] = "they were suspended, and stay suspended. The instance does not show the role of somebody suspended, so was is there only for the apps their groups opened"
		if out["was"] == "" {
			delete(out, "was")
		}
	case p.Role != string(auth.AccountViewer):
		out["note"] = lingers
	}
	if err := r.update(ctx, c, map[string]any{"operation": "members", "userIds": []string{p.ID}, "remove": true}); err != nil {
		if p.off {
			err = fmt.Errorf("%s is suspended, and the instance does not show their role, which may be one you cannot take away: %w", p.called(), err)
		}
		return nil, err
	}
	return out, nil
}

// signIns finds a person by id or address among everybody with a sign-in on the
// instance, which is a list for those who run it: they may be in no
// organization. Somebody whose sign-in is off is in it. Nil is nobody, and an
// error says nothing of whether they have one.
func signIns(ctx context.Context, c Call, who string) (*rosterPerson, error) {
	args := map[string]any{"search": who}
	if !strings.Contains(who, "@") {
		args = map[string]any{"memberIds": []string{"v1:identity:user:" + bareOf(who)}}
	}
	rows, err := c(ctx, "query searchUsers", args)
	if err != nil {
		return nil, fmt.Errorf("%s could not be looked up, so nothing was done. Only somebody who runs the instance can look up its sign-ins; if you do, run the command again (%w)", who, err)
	}
	for _, row := range rows {
		if p := (rosterPerson{ID: bareOf(col(row, "id")), Name: col(row, "displayName"), Email: col(row, "primaryEmail"), off: row["active"] == false}); p.ID == bareOf(who) || strings.EqualFold(p.Email, who) {
			return &p, nil
		}
	}
	return nil, nil
}

// PersonInvite adds somebody new: a sign-in, the role, and a link that gives
// them their first passkey. Somebody who holds another role keeps it. Adding a
// sign-in and giving links is for those who run the instance, giving a role for
// those who manage the organization. The Instance Owner does both. Where they
// are two people, each does their half and the answer says what is left.
func PersonInvite(ctx context.Context, c Call, account, email, name, role string) (map[string]any, error) {
	w, noRole := readRole(account, role)
	asked, email := role, strings.ToLower(strings.TrimSpace(email))
	role = strings.ReplaceAll(role, " ", "") // as the next command takes it
	var noAddress error
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		noAddress = errors.New("--email takes one email address, like name@example.com")
	}
	if noRole == nil && noAddress != nil {
		return nil, noAddress
	}
	// r is nil for somebody who does not manage the organization.
	r, managing := shownRoster(ctx, c, account)
	if goesByTeam(r, managing) {
		if err := cmp.Or(managing, onlyTeam(account), noAddress); err != nil {
			return nil, err
		}
		return teamInvite(ctx, c, r, email, name, asked)
	}
	if noRole != nil {
		return nil, noRole
	}
	var err error
	var p *rosterPerson
	if managing == nil {
		p = r.find(email)
	}
	if p == nil {
		if p, err = signIns(ctx, c, email); err != nil {
			return nil, fmt.Errorf("%w. The Instance Owner runs: person-invite --email %s --role %s", err, email, role)
		}
	}
	if p != nil && p.off {
		return nil, p.switchedOff()
	}
	added := p == nil
	if added {
		p = &rosterPerson{ID: "user-" + strings.ToLower(rand.Text()), Name: orDefault(strings.TrimSpace(name), email), Email: email}
	}
	if managing == nil {
		if err := r.ready(p, w); err != nil {
			return nil, err
		}
		if held := r.roleOf(p); p.Role != "" && held != w.String() {
			return nil, fmt.Errorf("%s has the role %s already, and an invitation does not change it, so nothing was done. This does: person-role --person %s --role %s%s", p.called(), held, email, role, r.option())
		}
	}
	out := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "role": "", "added": added}
	if added {
		// A viewer of the instance opens nothing by themselves.
		if _, err := c(ctx, "mutation createUser", map[string]any{"userId": p.ID, "displayName": p.Name, "primaryEmail": email, "role": "viewer"}); err != nil {
			return nil, fmt.Errorf("the sign-in for %s was not made; only somebody who runs the instance can add one (%w)", email, err)
		}
	}
	if managing != nil {
		out["next"] = fmt.Sprintf("somebody who manages the organization runs: person-role --person %s --role %s", email, role)
	} else {
		if r, err = managedRoster(ctx, c, account); err == nil {
			err = r.give(ctx, c, p.ID, w)
		}
		if err != nil {
			return nil, fmt.Errorf("%s has a sign-in, but not the role yet. The organization's Owner runs person-role --person %s --role %s; then person-link --person %s gives the link (%w)", email, email, role, email, err)
		}
		if now := r.find(p.ID); now != nil {
			out["role"] = r.roleOf(now)
		}
	}
	if !added {
		out["note"] = "this person had a sign-in already, so no link was made; person-link gives one to somebody who has no passkey"
		return out, nil
	}
	link, err := issueLink(ctx, c, p, inviteSeconds)
	if err != nil {
		return nil, fmt.Errorf("%s was added, but got no link: %w", email, err)
	}
	out["link"], out["linkWorks"] = link, "once, within 24 hours"
	return out, nil
}

// PersonLink gives somebody who has no passkey, or lost it, a link that adds a
// new one. Whoever opens it first signs in as that person from then on.
func PersonLink(ctx context.Context, c Call, account, who string) (map[string]any, error) {
	who = strings.TrimSpace(who)
	var p *rosterPerson
	r, managing := managedRoster(ctx, c, account)
	if managing == nil {
		p = r.find(who)
	}
	if p == nil {
		var err error
		if p, err = signIns(ctx, c, who); err != nil {
			return nil, fmt.Errorf("%w. %s", err, givesLinks(ctx, c, who))
		}
	}
	if p == nil {
		return nil, fmt.Errorf("%s has no sign-in here; person-invite adds them", who)
	}
	if p.off {
		return nil, p.switchedOff()
	}
	link, err := issueLink(ctx, c, p, linkSeconds)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "link": link, "linkWorks": "once, within 15 minutes"}, nil
}

func issueLink(ctx context.Context, c Call, p *rosterPerson, seconds int) (string, error) {
	row, err := single(ctx, c, "identity issueEnrolmentLink", map[string]any{"userId": p.ID, "ttlSeconds": seconds})
	if err != nil {
		return "", noLink(ctx, c, orDefault(p.Email, p.ID), err)
	}
	return col(row, "link"), nil
}

// givesLinks says who runs person-link when somebody cannot.
func givesLinks(ctx context.Context, c Call, who string) string {
	runs := map[decides]string{byTeam: linksTeam, byRoles: linksRoles, unknown: linksEither}[asksHow(ctx, c)]
	return runs + ": person-link --person " + who
}

func noLink(ctx context.Context, c Call, who string, err error) error {
	return fmt.Errorf("the instance gives a passkey link only to somebody who runs it, for a person below them. %s (%w)", givesLinks(ctx, c, who), err)
}

// PersonRoles sets up the roles that open one app: their groups, which somebody
// who manages the organization makes, and what the groups open, which the
// Instance Owner grants. The Instance Owner does both. Run by an Organization Owner
// who is not that person, it makes the groups and prints what the Instance Owner
// runs then. Running it again changes nothing.
//
// A group that is there already, by its name or by the id in named, can have
// people in it, who get what the role opens. Where that is more than the group
// opens now, nothing is changed: the answer shows them, with the value that
// confirms exactly that. Given that value the roles are set up.
func PersonRoles(ctx context.Context, c Call, named map[string]string, confirm string) (map[string]any, error) {
	r, err := managedRoster(ctx, c, primaryAccount)
	switch {
	case errors.Is(err, errPermissions) && len(named) > 0:
		return nil, errNoAppGroups
	case errors.Is(err, errPermissions):
		return teamRolesList(ctx, c)
	case err != nil:
		return nil, err
	}
	groups, people := map[string]string{}, map[string][]map[string]any{}
	for _, role := range appRoles {
		var g *rosterGroup
		if len(named) == 0 {
			g, err = r.group(role)
		} else if id := named[role.name]; id != "" {
			g, err = r.groupNamed(id, role)
		}
		if err != nil {
			return nil, err
		}
		if g == nil {
			continue
		}
		groups[role.name] = g.ID
		for _, id := range slices.Sorted(slices.Values(g.UserIDs)) {
			people[role.name] = append(people[role.name], r.shown(ctx, c, id))
		}
	}
	gets, err := opensMore(ctx, c, groups, people)
	if err != nil {
		return nil, err
	}
	if len(gets) > 0 {
		shown, err := json.Marshal([]any{groups, gets})
		if err != nil {
			return nil, err
		}
		value := fmt.Sprintf("%x", sha256.Sum256(shown))[:16]
		if confirm == "" {
			return map[string]any{"groups": groups, "people": gets, "ready": false, "confirm": value,
				"next": "nothing was changed. These people are in groups that are there already, and would get what the role opens. If they should, run the same command with --confirm " + value}, nil
		}
		if strings.TrimSpace(confirm) != value {
			return nil, errors.New("nothing was changed: --confirm is not for the people who are in these groups now. Run the command without it to see them")
		}
	}
	for _, role := range appRoles {
		if len(named) > 0 || groups[role.name] != "" {
			continue
		}
		if err := r.update(ctx, c, map[string]any{"operation": "createGroup", "name": role.group, "description": "Opens " + role.name + " and nothing else. Made by person-roles."}); err != nil {
			return nil, err
		}
		g, err := r.group(role)
		if err != nil {
			return nil, err
		}
		if g == nil {
			return nil, fmt.Errorf("the group %q was made, but is not in the list read back; run person-roles again", role.group)
		}
		groups[role.name] = g.ID
	}
	out := map[string]any{"groups": groups, "people": people, "ready": true}
	next := "the Instance Owner runs: person-roles"
	for _, role := range appRoles {
		id := groups[role.name]
		if id == "" {
			continue
		}
		next += " --" + role.name + " " + id
		for _, pair := range role.grants {
			err := allow(ctx, c, "group", id, pair)
			if errors.Is(err, errNotGranter) && len(named) == 0 {
				out["ready"] = false
				break
			}
			if err != nil {
				return nil, err
			}
		}
	}
	if out["ready"] == false {
		out["next"] = next
	}
	return out, nil
}

// groupNamed is the group of the organization with an id, which is to give a role.
func (r *roster) groupNamed(id string, role appRole) (*rosterGroup, error) {
	i := slices.IndexFunc(r.Groups, func(g rosterGroup) bool { return g.ID == bareOf(id) })
	if i < 0 {
		return nil, fmt.Errorf("%s is not a group of the organization, so nothing here shows who is in it", id)
	}
	// The engine's own group of an organization holds everybody in it.
	if r.Groups[i].Kind != "custom" {
		return nil, fmt.Errorf("%s is the group of everybody in the organization, so it cannot open %s to some of them", id, role.name)
	}
	return &r.Groups[i], nil
}

// shown is somebody in a group as an answer names them. No list names somebody
// who is suspended: whoever runs the instance can look them up, and anybody else
// sees their id alone.
func (r *roster) shown(ctx context.Context, c Call, id string) map[string]any {
	p := r.find(id)
	if p == nil {
		if p, _ = signIns(ctx, c, id); p == nil {
			return map[string]any{"id": id}
		}
	}
	shown := map[string]any{"id": p.ID, "name": p.Name, "email": p.Email}
	if p.off {
		shown["suspended"] = true
	}
	return shown
}

// opensMore is, of the people in the groups of these roles, those whose group does
// not open the whole role yet. It is nobody for whoever may grant nothing, since
// they open nothing to anybody.
func opensMore(ctx context.Context, c Call, groups map[string]string, people map[string][]map[string]any) (map[string][]map[string]any, error) {
	if len(people) == 0 {
		return nil, nil
	}
	me, err := single(ctx, c, "builtin effectiveCapabilitiesForActor", nil)
	if err != nil {
		return nil, err
	}
	// The right that the instance asks of whoever grants anything.
	if !slices.ContainsFunc(records(me["entries"]), func(e map[string]any) bool {
		return col(e, "verb") == auth.VerbUpdate && col(e, "resource") == auth.ResourcePrincipal && col(e, "effect") == "allow"
	}) {
		return nil, nil
	}
	gets := map[string][]map[string]any{}
	for _, role := range appRoles {
		if people[role.name] == nil {
			continue
		}
		held, err := c(ctx, "query grantsForSubject", map[string]any{"subjectKind": "group", "subjectId": groups[role.name]})
		if err != nil {
			return nil, err
		}
		for _, pair := range role.grants {
			if !slices.ContainsFunc(held, func(g map[string]any) bool {
				return col(g, "effect") == "allow" && col(g, "verb")+" "+col(g, "resourceType") == pair
			}) {
				gets[role.name] = people[role.name]
			}
		}
	}
	return gets, nil
}

var errNotGranter = errors.New("only the Instance Owner can say what somebody may open")

// allow grants one pair, "verb resource", to a group or a person.
func allow(ctx context.Context, c Call, kind, id, pair string) error {
	verb, resource, _ := strings.Cut(pair, " ")
	return granted(single(ctx, c, "builtin grantSet", map[string]any{"subjectKind": kind, "subjectId": id, "verb": verb, "resourceType": resource, "effect": "allow"}))
}

// granted reads the answer to a change of a grant, which says why it is refused.
func granted(row map[string]any, err error) error {
	switch {
	case err != nil:
		return err
	case row["ok"] == true:
		return nil
	case col(row, "code") == "grant_caller_not_permitted":
		return errNotGranter
	}
	return fmt.Errorf("the instance refused the change: %s", col(row, "message"))
}

// OwnerAccess opens wholesale, reviews and email to the Organization Owner by
// name, whom nobody can give a role, or closes them again: the Instance Owner
// runs it. It grants the apps alone, never the right to write data: an owner has
// that inside their organization already. The grants are the person's, not the
// organization's, so they outlast the ownership. Closing therefore works for
// anybody, also for somebody who owns nothing any more.
func OwnerAccess(ctx context.Context, c Call, who string, open bool) (map[string]any, error) {
	if givesRoles(ctx, c) != nil {
		return nil, errOwnerHasAll
	}
	who = strings.TrimSpace(who)
	p, err := signIns(ctx, c, who)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNotGranter, err)
	}
	if p == nil {
		return nil, fmt.Errorf("%s has no sign-in here", who)
	}
	if open {
		if p.off {
			return nil, p.switchedOff()
		}
		row, err := single(ctx, c, "query clientAccountById", map[string]any{"accountId": "v1:accounts:account:" + primaryAccount})
		if err != nil {
			return nil, fmt.Errorf("who owns the organization could not be read, so nothing was opened (%w)", err)
		}
		if bareOf(col(row, "ownerUserId")) != p.ID {
			return nil, fmt.Errorf("%s does not own the organization, so nothing was opened. Give anybody else a role with person-role", p.called())
		}
	}
	var pairs []string
	for _, role := range appRoles {
		for _, pair := range role.grants {
			if strings.Contains(pair, " app:") {
				pairs = append(pairs, pair)
			}
		}
	}
	if open {
		for _, pair := range pairs {
			if err := allow(ctx, c, "user", p.ID, pair); err != nil {
				return nil, err
			}
		}
	} else {
		held, err := c(ctx, "query grantsForSubject", map[string]any{"subjectKind": "user", "subjectId": p.ID})
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, endedToo...)
		for _, g := range held {
			if col(g, "effect") != "allow" || !slices.Contains(pairs, col(g, "verb")+" "+col(g, "resourceType")) {
				continue
			}
			if err := granted(single(ctx, c, "builtin grantRevoke", map[string]any{"grantId": bareOf(col(g, "id"))})); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"id": p.ID, "name": p.Name, "email": p.Email, "open": open}, nil
}

// MyAccess says what the person who runs it may do: their role in each
// organization, and whether each app a role can open is open to them in the
// instance's main one. The server decides that by what they may do in that
// organization, not on the instance, so only its own entries count here, unless
// it goes by the permissions of each person.
func MyAccess(ctx context.Context, c Call) (map[string]any, error) {
	me, err := single(ctx, c, "query currentUser", nil)
	if err != nil {
		return nil, err
	}
	accounts, err := single(ctx, c, "builtin myAccounts", nil)
	if err != nil {
		return nil, err
	}
	held, err := single(ctx, c, "builtin effectiveCapabilitiesForActor", nil)
	if err != nil {
		return nil, err
	}
	organizations := []map[string]any{}
	for _, a := range records(accounts["accounts"]) {
		organizations = append(organizations, map[string]any{"id": col(a, "accountId"), "name": col(a, "name"), "role": col(a, "role")})
	}
	opens, on := map[string]bool{}, auth.Role(col(held, "role"))
	helpsRun := on != auth.RoleOwner && auth.IsClusterOperator(on)
	entries := records(held["organizationEntries"])
	// Where the instance goes by the permissions of each person, the answer names their place,
	// and what they may do there is all of it. The Owner's is named the same either way, and the
	// answer of an owner of the organization has entries of it where roles decide.
	places := on == auth.Role(auth.PlaceManager) || on == auth.Role(auth.PlaceMember) || on == auth.RoleOwner && len(entries) == 0 &&
		slices.ContainsFunc(organizations, func(o map[string]any) bool {
			return o["id"] == primaryAccount && o["role"] == string(auth.AccountOwner)
		})
	if places {
		entries, helpsRun = records(held["entries"]), false
	}
	allowed := map[string]bool{}
	for _, e := range entries {
		if col(e, "effect") == "allow" && (places || col(e, "accountId") == primaryAccount) {
			allowed[col(e, "verb")+" "+col(e, "resource")] = true
		}
	}
	for _, role := range appRoles {
		opens[role.name] = !(role.merchant && helpsRun) &&
			!slices.ContainsFunc(role.grants, func(pair string) bool {
				return !allowed[pair] && !(places && strings.HasSuffix(pair, " "+auth.ResourceData))
			})
	}
	if places {
		// A title says nothing here, so the answer has their place and the names of their roles.
		is, err := single(ctx, c, "builtin myPermissions", nil)
		if err != nil {
			return nil, err
		}
		roles, _ := is["roles"].([]any)
		return map[string]any{"email": col(me, "primaryEmail"), "place": string(on), "roles": append([]any{}, roles...), "may": inWords(is["permissions"]), "opens": opens}, nil
	}
	return map[string]any{"email": col(me, "primaryEmail"), "organizations": organizations, "opens": opens}, nil
}
