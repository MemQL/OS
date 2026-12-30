package people

// directory.go -- the people, groups and invitations of one company, as the Engine
// answers them to whoever asks, and what they may do with each.
//
// The Engine decides, and is asked for every change again. What stands here says
// beforehand what it will decide, so that a page offers nothing that is refused.
// Its rules are the Engine's own functions, and reads_test.go and changes_test.go
// hold every answer to what the Engine does.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// caller is the person who asks and the account their session is in.
type caller struct{ person, account string }

// member is somebody of the company.
type member struct {
	ID    string           `json:"id"`
	Name  string           `json:"name"`
	Email string           `json:"email"`
	Role  auth.AccountRole `json:"role"`
	// staff says that they have their role from the instance itself.
	staff bool
	// Roles are their roles on the team, for whoever sees to it where places decide, and nil
	// for anybody else.
	Roles *[]named `json:"roles,omitempty"`
	// SeesSales says whether they see the sales, for the same.
	SeesSales *bool `json:"seesSales,omitempty"`
	// notShown says that they came in by the link of an invitation, and nobody has shown
	// yet that the address is theirs. Without it nothing is known of that. The words of an
	// approval say it, and no list does.
	notShown bool
}

// team is a group of the company. The company's own has the kind "account".
type team struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	UserIDs []string `json:"userIds"`
	// What its grants give whoever is in it, and what they take away of what a role
	// gives, by name, and how many more there are of each. The Engine says it to who
	// manages the people alone. When it says nothing, these are nil.
	Gives      []string `json:"gives"`
	Denies     []string `json:"denies"`
	GivesMore  *int     `json:"givesMore"`
	DeniesMore *int     `json:"deniesMore"`
	// Its own list of apps, which can be empty, and whether it has one.
	Apps      []string `json:"apps"`
	ListsApps *bool    `json:"listsApps"`
}

// told says whether the Engine has said what the group's grants do.
func (g team) told() bool {
	return g.Gives != nil && g.Denies != nil && g.GivesMore != nil && g.DeniesMore != nil
}

// lists says that a group has a list of apps which decides something, and whether that
// is known. In a client's account whoever is on a list opens only what a list of theirs
// names, so it holds back all the others. In the instance's own company it decides
// nothing.
func (d *directory) lists(g team) (yes, known bool) {
	if d.primary {
		return false, true
	}
	return len(g.Apps) > 0 || g.ListsApps != nil && *g.ListsApps, len(g.Apps) > 0 || g.ListsApps != nil
}

// known says whether the Engine has said all that a group does to whoever is in it.
func (d *directory) known(g team) bool {
	_, known := d.lists(g)
	return known && g.told()
}

// invitation is one that is open. The Engine keeps the hash of its link beside
// these, and nothing here reads that.
type invitation struct {
	ID       string           `json:"id"`
	Email    string           `json:"email"`
	Role     auth.AccountRole `json:"accountRole"`
	GroupIDs []string         `json:"groupIds"`
	RoleIDs  []string         `json:"roleIds"` // of the team, where places decide
	Expires  string           `json:"expiresAt"`
	// State is what the Engine knows of who has its link.
	State string `json:"deliveryState"`
}

// delivery says who has the link of an invitation, or nil when that is not known: it was
// sent to whom it is for ("email"), left on the page where somebody approved the
// invitation ("page"), or could not be sent ("failed").
func (i invitation) delivery() *string {
	if where, known := map[string]string{"sent": "email", "page": "page", "failed": "failed"}[i.State]; known {
		return &where
	}
	return nil
}

// directory is a company as one person sees it. Whoever may not see its people has
// one that is empty.
type directory struct {
	me      string
	account string
	name    string
	primary bool             // the instance's own company
	role    auth.AccountRole // of whoever asks
	manages bool
	// admits says that they are the Owner or a Manager where places decide. They change no role
	// and no group there, and call off an invitation.
	admits   bool
	revision string
	// invites are the roles that whoever asks may invite somebody to, from the highest on,
	// as the Engine names them. It names none where nobody could accept.
	invites []auth.AccountRole
	// signedIn says that the person asks by themselves, and no assistant for them.
	signedIn bool
	// notShown is that of member, for whoever asks. They manage nobody until they have shown
	// the address (judged), and no row says that they may do what would be refused. invites
	// are then those of invitesLater.
	notShown bool

	people      []member
	groups      []team
	invitations []invitation
	// teamRoles are the roles of the team, for whoever sees to it, once they were looked over, and
	// withoutRole the members who have none. sales says who sees the sales, once it was asked.
	teamRoles   []memql.RoleInUse
	withoutRole []memql.TickedPerson
	sales       map[string]bool
	// own are the roles of whoever asks, where the Engine shows them nobody besides (themselves).
	own []named

	// byInstance says that a place in the company is the person's role on the whole
	// instance: in the instance's own company, unless the two owner roles are separate.
	// held are those roles then, by person.
	byInstance bool
	held       map[string]string
	// fleet says that a client's account has the app Fleet.
	fleet bool
}

// look answers the company of the session as the Engine shows it to whoever asks,
// while they hold the grant there. Where something could not be read they are told to
// try again: it is neither a refusal nor an empty company, and nothing was changed yet.
func (p *provider) look(ctx context.Context, who caller, verb, grant string) (*directory, error) {
	ctx, failures := p.engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	may := who.account != "" && p.engine.MayAccessAccountContent(ctx, who.account) && p.engine.OrganizationCapable(ctx, who.account, verb, grant)
	if err := discovery.Unread(ctx, failures); err != nil {
		return nil, discovery.NotRead(err)
	}
	if !may {
		return nil, memql.ErrCapabilityNotHeld
	}
	d, err := p.directory(ctx, who)
	if unread := cmp.Or(discovery.Unread(ctx, failures), engineUnread(err)); unread != nil {
		err = discovery.NotRead(unread)
	}
	return d, err
}

func (p *provider) directory(ctx context.Context, who caller) (*directory, error) {
	_, notSignedIn := auth.RequirePersonSession(ctx)
	d := &directory{me: who.person, account: who.account, signedIn: notSignedIn == nil}
	rows, err := p.call(ctx, "builtin accountAccess", map[string]any{"accountId": who.account})
	if err != nil {
		if code := refusalCode(err); code == "account_access_refused" || code == "account_unavailable" {
			return d, nil
		}
		return nil, err
	}
	var roster struct {
		AccountName      string             `json:"accountName"`
		Primary          bool               `json:"primary"`
		ActorRole        auth.AccountRole   `json:"actorRole"`
		CanManageMembers bool               `json:"canManageMembers"`
		OwnerUserID      string             `json:"ownerUserId"`
		Separate         *bool              `json:"ownershipSeparate"`
		Revision         string             `json:"revision"`
		Apps             []string           `json:"apps"`
		Invites          []auth.AccountRole `json:"invites"`
		People           []struct {
			member
			Staff    bool `json:"primaryStaff"`
			NotShown bool `json:"addressNotShown"`
		} `json:"people"`
		Groups      []team       `json:"groups"`
		Invitations []invitation `json:"invitations"`
	}
	if len(rows) != 1 {
		return nil, errors.New("people: the Engine did not answer who is in the account")
	}
	if err := reread(rows[0], &roster); err != nil {
		return nil, err
	}
	// To one who does not manage a client's people, and may see them all the same,
	// the Engine shows them. They can change nothing then.
	d.name, d.primary, d.role, d.revision = roster.AccountName, roster.Primary, roster.ActorRole, roster.Revision
	// As long as the Engine does not know who owns the company it refuses every change.
	d.manages = roster.CanManageMembers && roster.OwnerUserID != ""
	d.admits = !discovery.NeedsDataRight() && auth.AccountRoleRank(d.role) >= auth.AccountRoleRank(auth.AccountAdmin)
	if d.manages {
		// Nobody becomes the owner of a company by an invitation from here.
		d.invites = slices.DeleteFunc(roster.Invites, func(role auth.AccountRole) bool { return !slices.Contains(givable, role) })
	}
	d.fleet = slices.Contains(roster.Apps, "app:fleet") || slices.Contains(roster.Apps, "app:fleet/machines")
	d.groups, d.invitations = roster.Groups, roster.Invitations
	for _, m := range roster.People {
		m.staff, m.notShown = m.Staff, m.NotShown
		if discovery.Shown(m.Name) == "" {
			m.Name = m.Email
		}
		d.people = append(d.people, m.member)
		d.notShown = d.notShown || m.ID == d.me && m.notShown
	}
	if d.notShown {
		ac, _ := auth.AccessFromContext(ctx)
		d.invites = d.invitesLater(ac != nil && auth.CanAdmitPeople(auth.UserContext{ID: d.me, Role: ac.Role}))
	}
	for i := range d.invitations {
		d.invitations[i].Role = cmp.Or(d.invitations[i].Role, auth.AccountViewer)
	}
	// Who manages the people is told whose roles count and what each group does. What
	// is missing was not said, and to go on would be to say that it is nothing.
	if d.manages && (roster.Separate == nil || slices.ContainsFunc(d.groups, func(g team) bool { return !g.told() })) {
		return nil, errors.New("people: the Engine did not say what the groups of the account give, or whether the two owner roles are separate")
	}
	if !d.primary {
		return d, nil
	}
	if d.manages && !*roster.Separate {
		if err := p.heldOnInstance(ctx, d); err != nil {
			return nil, err
		}
	}
	return d, p.invitedToInstance(ctx, d, who.account)
}

// heldOnInstance reads what the roster of the instance's own company leaves out: the
// roles that its people have on the instance, where those decide. There a role can
// be one that the instance made for itself, which the roster shows as a viewer's.
func (p *provider) heldOnInstance(ctx context.Context, d *directory) error {
	d.byInstance, d.held = true, map[string]string{}
	for some := range slices.Chunk(d.people, askedAtOnce) {
		// Whoever asks is in each part: what they may do hangs on their own role.
		ids := []string{"v1:identity:user:" + d.me}
		for _, m := range some {
			ids = append(ids, "v1:identity:user:"+m.ID)
		}
		rows, err := p.call(ctx, "query searchUsers", map[string]any{"memberIds": ids})
		if errors.Is(err, memql.ErrCapabilityNotHeld) {
			return nil
		}
		if err != nil {
			return discovery.NotRead(err)
		}
		for _, row := range rows {
			id, _ := row["id"].(string)
			d.held[memql.BareShortId(id)], _ = row["role"].(string)
		}
	}
	// Somebody whose role is not known could be changed by nobody here, and no answer
	// would say why.
	if slices.ContainsFunc(d.people, func(m member) bool { _, known := d.held[m.ID]; return !known }) {
		return errors.New("people: the Engine did not answer the role of everybody in the account")
	}
	return nil
}

// askedAtOnce is how many people the Engine is asked for in one question. It answers
// 500 rows at most.
const askedAtOnce = 200

// invitedToInstance adds the open invitations that the roster of the instance's own
// company leaves out: it lists those of viewers into its groups alone. The Engine
// answers the others to whoever may invite, who may call them off as well.
func (p *provider) invitedToInstance(ctx context.Context, d *directory, account string) error {
	rows, err := p.call(ctx, "query pendingUserInvitations", map[string]any{"unexpired": true})
	if err != nil {
		if errors.Is(err, memql.ErrCapabilityNotHeld) {
			return nil
		}
		return discovery.NotRead(err)
	}
	for _, row := range rows {
		var i struct {
			ID, AccountID, InviteeEmail, InviteeRole, ExpiresAt, DeliveryState string
			AccountRole                                                        auth.AccountRole
			GroupIDs, RoleIDs                                                  []string
		}
		if err := reread(row, &i); err != nil {
			return err
		}
		i.ID = memql.BareShortId(i.ID)
		if memql.BareShortId(i.AccountID) != account || slices.ContainsFunc(d.invitations, func(o invitation) bool { return o.ID == i.ID }) {
			continue
		}
		role, _ := accountRole(i.InviteeRole)
		d.invitations = append(d.invitations, invitation{ID: i.ID, Email: i.InviteeEmail, Role: cmp.Or(i.AccountRole, role), GroupIDs: i.GroupIDs, RoleIDs: i.RoleIDs, Expires: i.ExpiresAt, State: i.DeliveryState})
	}
	return nil
}

// reread is a row of the Engine's as a type of this app.
func reread(row map[string]any, out any) error {
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// accountRole is the role in the instance's own company that a role on the instance
// is, and whether it is that one exactly. The Engine takes one that the instance
// made for itself for a viewer's.
func accountRole(onInstance string) (role auth.AccountRole, exactly bool) {
	switch onInstance {
	case "owner", "developer", "admin", "viewer":
		return auth.AccountRole(onInstance), true
	case "user", "writer", "member":
		return auth.AccountMember, true
	case "reader":
		return auth.AccountViewer, true
	}
	return auth.AccountViewer, false
}

// instanceRole is accountRole the other way round.
func instanceRole(role auth.AccountRole) string {
	if role == auth.AccountMember {
		return "user"
	}
	return string(role)
}

// shownAs is what a list calls somebody's role. Where places decide the Engine answers a Manager as
// an admin, and there are the Owner, Managers and members.
func shownAs(role auth.AccountRole) auth.AccountRole {
	switch {
	case discovery.NeedsDataRight() || role == auth.AccountOwner:
		return role
	case auth.AccountRoleRank(role) >= auth.AccountRoleRank(auth.AccountAdmin):
		return "manager"
	}
	return auth.AccountMember
}

// invitedAs is shownAs for an invitation. Where places decide it lets nobody in as more than a
// member.
func invitedAs(role auth.AccountRole) auth.AccountRole {
	if discovery.NeedsDataRight() {
		return role
	}
	return auth.AccountMember
}

func (d *directory) member(id string) (member, bool) {
	at := slices.IndexFunc(d.people, func(m member) bool { return m.ID == id })
	if id == "" || at < 0 {
		return member{}, false
	}
	return d.people[at], true
}

// team is a group that may be changed. The company's own is none.
func (d *directory) team(id string) (team, bool) {
	at := slices.IndexFunc(d.groups, func(g team) bool { return g.ID == id && g.Kind == "custom" })
	if !d.manages || id == "" || at < 0 {
		return team{}, false
	}
	return d.groups[at], true
}

// below says that somebody's place in the company is one that whoever asks may
// change: it is not their own, and it ranks below theirs.
func (d *directory) below(m member) bool {
	if !d.manages || m.ID == d.me || !auth.MayManageAccountMember(d.role, m.Role, m.Role) {
		return false
	}
	if !d.byInstance {
		return true
	}
	mine, known := d.held[d.me]
	theirs, theirsKnown := d.held[m.ID]
	return known && theirsKnown && auth.GovernPrincipal(auth.PrincipalOf(d.me, mine), auth.PrincipalOf(m.ID, theirs), auth.GovernUpdate)
}

// givable are the roles that somebody can be given here, from the highest on.
var givable = []auth.AccountRole{auth.AccountDeveloper, auth.AccountAdmin, auth.AccountMember, auth.AccountViewer}

// invitesLater are the roles that whoever asks may invite somebody to once they have shown
// their address. Until then the Engine names none. They are offered these all the same,
// because the refusal says what to do, and nobody is invited by it. An invitation to the
// instance's own company lets somebody into the instance, so there it is for whoever admits
// people to that by their role on it.
func (d *directory) invitesLater(admits bool) (out []auth.AccountRole) {
	if !d.manages || d.primary && !admits {
		return nil
	}
	for _, role := range givable {
		if auth.MayManageAccountMember(d.role, "", role) && auth.LinkMayGive(d.primary, role) {
			out = append(out, role)
		}
	}
	return out
}

// roles are the ones that whoever asks may give somebody, from the highest on. It is
// asked of nobody in particular with an empty member.
func (d *directory) roles(m member) []auth.AccountRole {
	if m.ID != "" && !d.below(m) {
		return nil
	}
	var out []auth.AccountRole
	for _, role := range givable {
		if !d.manages || !auth.MayManageAccountMember(d.role, m.Role, role) {
			continue
		}
		if d.byInstance {
			me := auth.UserContext{ID: d.me, Role: auth.Role(d.held[d.me])}
			if auth.MayAssignRole(me, auth.AssignOnReRole, m.ID, d.held[m.ID], instanceRole(role), nil) != auth.AssignAllowed {
				continue
			}
		}
		if !d.has(m, role) {
			out = append(out, role)
		}
	}
	return out
}

// has says that somebody has exactly this role already.
func (d *directory) has(m member, role auth.AccountRole) bool {
	if d.byInstance && m.ID != "" {
		if _, exactly := accountRole(d.held[m.ID]); !exactly {
			return false
		}
	}
	return m.Role == role
}

// mayChange are the changes that a person's row says are open for them: another
// role, a group that they are not in yet, and one that they can be taken out of.
func (d *directory) mayChange(m member) []string {
	may := []string{}
	if d.notShown && m.ID != d.me {
		return may
	}
	if len(d.roles(m)) > 0 {
		may = append(may, "setRole")
	}
	if !d.mayLeave(m) {
		return may
	}
	in, out := false, false
	for _, g := range d.groups {
		if g.Kind == "custom" {
			isIn := slices.Contains(g.UserIDs, m.ID)
			in, out = in || isIn && !d.keeps(g) && !d.hides(g), out || !isIn && !d.hides(g)
		}
	}
	if out && d.below(m) {
		may = append(may, "add")
	}
	if in {
		may = append(may, "takeOut")
	}
	return may
}

// mayLeave says that somebody can be taken out of a group by whoever asks. Besides
// those whose place they may change, that is they themselves.
func (d *directory) mayLeave(m member) bool { return d.manages && m.ID == d.me || d.below(m) }

// keeps says that a group holds something back from the people in it, so that an
// assistant takes nobody out of it. They could have it then, and nobody approves that
// they get it. The Engine takes it from the person's own session, for which no screen has
// it yet.
func (d *directory) keeps(g team) bool { return !d.signedIn && d.holdsBack(g, "") != "" }

// hides says that it is not known what a group does, so that no assistant puts anybody
// into it, takes them out or archives it.
func (d *directory) hides(g team) bool { return !d.signedIn && !d.known(g) }

// mayDo is mayChange for a group.
func (d *directory) mayDo(g team) []string {
	may := []string{}
	if _, ok := d.team(g.ID); !ok {
		return may
	}
	if d.notShown {
		if slices.Contains(g.UserIDs, d.me) && !d.keeps(g) && !d.hides(g) {
			may = append(may, "takeOut")
		}
		return may
	}
	if d.hides(g) {
		return append(may, "rename")
	}
	if slices.ContainsFunc(d.people, func(m member) bool { return d.below(m) && !slices.Contains(g.UserIDs, m.ID) }) {
		may = append(may, "add")
	}
	if !d.keeps(g) && slices.ContainsFunc(d.people, func(m member) bool { return d.mayLeave(m) && slices.Contains(g.UserIDs, m.ID) }) {
		may = append(may, "takeOut")
	}
	return append(may, "rename", "archive")
}

// mayCall is mayDo for an invitation. Who becomes the owner is no business of this app.
func (d *directory) mayCall(i invitation) []string {
	if (d.manages || d.admits) && i.Role != auth.AccountOwner {
		return []string{"callOff"}
	}
	return []string{}
}

// onlyLooks says that whoever asks sees who is on the team, where places decide, and sees to nobody.
func (d *directory) onlyLooks() bool { return !discovery.NeedsDataRight() && !d.admits }

// list is one of the app's lists: what it is called in the answer, and its rows. One
// that can grow is answered in pages.
type list struct {
	name  string
	pages bool
	rows  func(*directory) []row
}

var reads = map[string]list{
	"list": {"people", true, func(d *directory) (rows []row) {
		for _, m := range d.people {
			rows = append(rows, row{placeIn("", m.Name, m.ID), func() any {
				may := d.mayChange(m)
				if d.onlyLooks() && m.ID != d.me {
					// No address, also where it stands for the name.
					if m.Name == m.Email {
						m.Name = "Somebody without a name"
					}
					m.Email = ""
				}
				m.Role, m.Roles = shownAs(m.Role), d.rolesOf(m.ID)
				if d.own != nil && m.ID == d.me {
					m.Roles = &d.own
				}
				if sees, asked := d.sales[m.ID]; asked {
					m.SeesSales = &sees
				}
				return struct {
					member
					Me  bool     `json:"me"`
					May []string `json:"may"`
				}{m, m.ID == d.me, may}
			}})
		}
		return rows
	}},
	"groups": {"groups", true, func(d *directory) (rows []row) {
		for _, g := range d.groups {
			kind := "custom"
			if g.Kind != kind {
				kind = "company"
			}
			// The company's own comes last.
			rows = append(rows, row{placeIn(map[bool]string{true: "own"}[kind == "company"], g.Name, g.ID), func() any {
				in := []string{}
				// Somebody who was suspended stays in their groups and is on no list.
				for _, m := range d.people {
					if slices.Contains(g.UserIDs, m.ID) {
						in = append(in, m.ID)
					}
				}
				var back *string // nil when the Engine has not said it
				if d.known(g) {
					back = new(strings.TrimSuffix(d.holdsBack(g, ""), "."))
				}
				return struct {
					ID        string   `json:"id"`
					Name      string   `json:"name"`
					Kind      string   `json:"kind"`
					People    []string `json:"people"`
					HoldsBack *string  `json:"holdsBack"`
					May       []string `json:"may"`
				}{g.ID, g.Name, kind, in, back, d.mayDo(g)}
			}})
		}
		return rows
	}},
	"invitations": {"invitations", true, func(d *directory) (rows []row) {
		for _, i := range d.invitations {
			if d.replaced(i) {
				continue
			}
			rows = append(rows, row{placeIn("", i.Email, i.ID), func() any {
				brings, may := d.brings(i), d.mayCall(i)
				var over *bool // nil where no invitation needs a role
				if brings != nil {
					over = new(d.lapsed(i))
					if *over && d.invitesToTeam() {
						may = append(may, "invite")
					}
				}
				// A group that was archived since is on no list.
				groups := []string{}
				for _, id := range i.GroupIDs {
					if id = memql.BareShortId(id); slices.ContainsFunc(d.groups, func(g team) bool { return g.ID == id }) {
						groups = append(groups, id)
					}
				}
				return struct {
					ID      string           `json:"id"`
					Email   string           `json:"email"`
					Role    auth.AccountRole `json:"role"`
					Groups  []string         `json:"groups"`
					Roles   *[]named         `json:"roles,omitempty"`
					Lapsed  *bool            `json:"lapsed,omitempty"`
					Expires string           `json:"expires"`
					// It says where the link is, and never what it is.
					Delivery *string  `json:"delivery"`
					May      []string `json:"may"`
				}{i.ID, i.Email, invitedAs(i.Role), groups, brings, over, i.Expires, i.delivery(), may}
			}})
		}
		return rows
	}},
	// From the highest on, and at most four.
	"roles": {"roles", false, func(d *directory) (rows []row) {
		if d.notShown {
			return nil
		}
		for i, role := range d.roles(member{}) {
			rows = append(rows, row{place{strconv.Itoa(i)}, func() any {
				return struct {
					Name auth.AccountRole `json:"name"`
					Says string           `json:"says"`
				}{role, allows[role]}
			}})
		}
		return rows
	}},
}
