# People

People shows a person the people, the groups and the open invitations of the
company they work in, and lets those who manage them invite, and change roles and groups.
There are no screens for it here yet: an assistant uses it for its person, at the
[door for assistants](../assistantdoor/README.md).

It is a thin layer. The Engine keeps the people of every account, decides who may
see and change them, and records who changed what. People asks it as the person
who calls, in the account of their session, with `accountAccess` and
`accountAccessUpdate`, invites with `personInvite` and calls an invitation off with
`personInvitationCallOff`. It stores nothing and grants nothing.

Where places decide, roles and groups give nobody anything, and the Engine changes neither.
The lists are answered then as ever, and an agent provider is offered neither the groups nor what
one could give as a role. The Owner and the Managers call an invitation off, `may` is
empty for every other change of what stands here, and none is offered. `role` is `owner`, `manager`
or `member` there, and `member` for every invitation. What takes their place is
[the roles of the team](#the-roles-of-the-team).

## Reading

| Operation | What it answers |
| --- | --- |
| `peopleList` | `people`: `id`, `name`, `email`, `role`, `me` and `may`. Without a name, `name` is the address. |
| `peopleGroups` | `groups`: `id`, `name`, `kind`, `people`, `holdsBack` and `may`. The company's own group has the kind `company`, any other `custom`. `people` are ids of the list above. `holdsBack` names what the group takes away from whoever is in it; it is `null` when the Engine does not say it. |
| `peopleInvitations` | `invitations`: `id`, `email`, `role`, `groups`, `expires`, `delivery` and `may`. No link, token or hash of one: `delivery` says where the link is, `email` when it was sent, `page` when it was left on the page where the invitation was approved, `failed`, or `null` when that is not known. |
| `peopleRoles` | `roles`: `name` and `says`, for each role that whoever asks may give. |

`may` names the changes that are open for a row, so that a page offers nothing
that would be refused: `setRole`, `add` and `takeOut` for a person; `add`,
`takeOut`, `rename` and `archive` for a group; `callOff` for an invitation.

The first three come in pages of at most 200 rows, and fewer when the rows are long: a
group's row names everybody in it. `next` is the marker of the page after it, which the
same operation takes as `after`; the last page has none. A page starts behind the name
or address and the id that the one before it ended with. So whoever joins or leaves in
between moves nobody else, and only somebody whose name changes can be missed or come
twice. The Engine answers a company whole, so a page costs as much as all of it.

The Engine shows the people of a company to those who manage them, and those of a
client's account also to the owner of the instance, who may change nothing there.
Everybody else gets empty lists, and no name.

In an account without an owner that the Engine knows, it refuses every change. So
nothing is open there either.

Somebody who was suspended is not on these lists, and still in their groups. Where places decide
`teamSuspended` has them.

`ownerFirstLook` tells the Owner alone who came over from the time when
roles decided: `members` are on the team with nothing open, and `elsewhere` belong to other
accounts alone and have no place on the team. Each has an `id`, a `name` and an `email`. A member
is there until they are given a role, a permission is ticked for them, or they are removed or
suspended. Nothing can be given to somebody under `elsewhere`, who is there until they are removed
or suspended. Whoever was let in since is never there, and neither is a former Owner who handed the
instance on since. Where roles decide nobody is answered. `more` says that there are others besides
the 200 shown of each. `manager` says whether the team has a Manager. The Engine's `myAccounts` says
in `waysBack` whether a way back for the Owner stands, and whether the Manager asked to become the Owner.

A client's managers have People when the list of apps of their account has
`app:people`. Without it they are answered `not_allowed`, and no empty list.

## The roles of the team

Where places decide, a member has at least one role, and can do what their roles give and what is
ticked for them alone. The Owner and the Managers see to it, with these calls. Nobody else is
answered but for `teamMine`, and where roles decide the old way nobody at all is.

| Operation | What it does | Through an agent provider |
| --- | --- | --- |
| `teamRoles` | `roles`: `id`, `name`, `shipped`, `edited`, `permissions` in the words of the apps, `people` and `sameAs`. `withoutRole` are the members who have none. | Yes |
| `teamPerson` | Who brought somebody in (`broughtInBy`), their `roles`, and in `apps` each permission: `held`, `from` which roles, and whether it is `ticked` for them alone. | Yes |
| `teamSuspended` | Whoever is suspended, members and Managers: `id`, `name`, `email`, `place` and `roles`. | Yes |
| `teamPermissions` | Every permission by its app: `says`, `needs`, `money`, `byRole` when a role can have it, and `mayGive`. | Yes |
| `teamRoleCheck` | What a change of a role would come to: who gains and loses what, and the `revision` that goes with it. | Yes |
| `teamRoleSave`, `teamRoleReset`, `teamRoleDelete` | Make, copy or change a role, give one that comes with the program its original back, or delete one. | Yes, approved each time |
| `teamPersonRolesCheck`, `teamPersonPermissionsCheck` | The same for the roles of a person, and for what is ticked for them alone. | Yes |
| `teamPersonRolesSet`, `teamPersonPermissionsSet` | Set them. Only the Owner ticks what is about money. | Yes, approved each time |
| `teamRemoved` | `people` who were removed or left, with the day until which they can be brought back, and `leaving`: whom a Manager who is gone had brought in, with the day on which they go too. | Yes |
| `teamRemoveCheck` | What a removal would come to: what ends, what goes on, and the `revision`. | Yes |
| `teamRemove`, `teamBringBack` | Remove somebody, or bring them back with the roles named. A Manager is removed by the Owner alone, on the page for that. | Yes, approved each time |
| `teamKeep` | Keeps people who are `leaving`. The Owner alone. | Yes, approved each time |
| `teamErasingGoOn` | Lets erasing go on after it stopped to wait. The Owner alone. | |
| `teamMine` | For everybody on the team, about themselves: `place`, `roles` with their `permissions`, `permissions` beside them and the number of `passkeys`. The Owner also reads `offer`, the open invitation to be the Manager, and `recoveryKey`: as the Engine's `myAccounts` has it in their own session, and through a connection only whether one is `missing`. The Owner and the Manager read `waysBack`, and `waits`: every repository that can't be read with its connection any more, whose it was and why. | Yes |
| `teamLog` | What happened with the people, the newest first, in pages of 50 `entries`: `at`, `by` whom, `about` whom, `says` and `details` in words, with the `address`, and the name of a `role` that was made, changed or deleted. `from` is the network address, for the Owner in their own session alone. A Manager reads no address that is or was the Owner's, and nothing of recovery keys or of whom the Owner invites to be the next one. | Yes |
| `teamInvite` | Invites somebody new with their roles. | Yes, approved each time |

The Engine judges each change, and says why it refuses one: `ok` is false then, and `code` and
`message` say why. A role with the same permissions as another is saved, and `sameAs` names the
other one. A change is made with the revision of its check, and refused when something moved since.

Through an agent provider each change waits for the person's own approval. What they read then names
the person or the role, all that is gained and lost, money by itself, how many people a role reaches,
and what does not come back. It holds for that person or role, for those roles or permissions and for
that revision alone. The first line is the Engine's own, which looks for it before it lets the change
through. `needsApproval` says that whoever asks comes through an agent provider. `…Says`
has the words of each.

What the person approves before somebody is invited has the whole address and each role with all
that it gives, in the Engine's own lines. The Engine compares them once more as it invites, so a
role that was changed since is approved again. `teamInviteSays` has the words.

`peopleList` and `peopleInvitations` have the `roles` too, and `peopleList` says in `seesSales` who
sees the sales. Whoever may see the list and does not see to the team reads there no address but their
own, and beside their own row their roles and whether they see the sales. As long as the Engine shows
a member nobody else, that row is the whole list. An invitation that brings none has
`lapsed`: nobody can accept it any more. `may` has `invite` for it then, and its address can be
invited again, after which the list has the new one alone.

The roles that come with the program are in [shipped_roles.go](shipped_roles.go).

## Changing

| Operation | What it does | Approved each time |
| --- | --- | --- |
| `peopleSetRole` | Gives somebody another role. | Yes |
| `peopleGroupAdd` | Puts somebody into a group. | Yes |
| `peopleGroupRemove` | Takes somebody out of a group, or has whoever asks leave it. | |
| `peopleGroupCreate` | Makes a group. | |
| `peopleGroupRename` | Gives a group another name. | Yes |
| `peopleGroupArchive` | Archives a group. | Yes |
| `peopleInvite` | Invites somebody new by their email address, with a role and, if wanted, into a group. | Yes |
| `peopleCallOff` | Calls off an open invitation. | |

What is approved has an operation of its own for the words, named after it:
`peopleSetRoleSays`, `peopleGroupAddSays`, `peopleGroupRenameSays`,
`peopleGroupArchiveSays` and `peopleInviteSays`. One judgement in [changes.go](changes.go) decides whether
a change may be made, what the Engine is asked for and what the person reads. The words name people by name
and address as the Engine has them, never by what the caller sent, and a name can
neither end its quotes nor hide a part of the sentence (`discovery.Quoted`).

Whoever has the link of an invitation is let in, so an address can be somebody else's than
the one who came. As long as the Engine marks a person so, with `addressNotShown`, the words
of giving them a role and of putting them into a group say it. Where there is no mark nothing
is known, and nothing is said.

The door asks for the words again when the approval is used, and does nothing when
they read differently. So they hold only what the person has to know, in an order of
their own. Who is in a group stands in the words of archiving it alone: it ends
something for all of them. In those of adding somebody it would end every other
approval for the group as soon as the first is used.

The words of putting somebody into a group say what its grants give and what they
hold back from them, by the names that the Engine has for it, and those of archiving
it what everybody loses and gets back.

A group can have a list of apps of its own as well. In a client's account somebody who
is on a list opens only the apps that a list of theirs names: their own list, and those
of all their groups. So such a list takes away every app that is on none, and the words
say so. It binds nobody who manages the company, nor somebody who has their role from the
instance, and the words of putting one of them into the group say that. In the instance's
own company a list decides nothing, and is left out.

When the Engine does not say what a group does, nobody is asked to approve something
about it. An empty list that it does not speak of is not known either.

A group's name is what tells the person which group it is. So another name needs
their approval as well, and the words say which group it is when another one has the
same name.

A group can hold something back from the people in it: what its grants deny, and for a
client the apps that are not on its list. Whoever is taken out of such a group, or leaves
it, can get that back, and nobody approves it. So an assistant cannot do
it, and is told why. `may` leaves it out for that group, and the catalogue offers it all
the same, so that the reason is heard. The Engine takes the change from the person's own
session, by `accountAccessUpdate`. MemQL Interface has no screen for people and groups, so
no sentence here says that they can do it somewhere else.

Nobody changes themselves, but that they may leave a group, nor an owner or somebody
who does not rank below them. The company's own group stays as it is. Two groups of a company cannot have the same
name, because whoever approves a change of one reads its name.

Somebody who came in by a link themselves manages nobody until they have signed in once by
email or with their work account, which shows that the address is theirs. The Engine refuses it
with `address_not_shown`, and every change here answers that with one sentence of its own, which
says what to do. The Engine marks them among the people of the company, so it is said before
anybody approves something, and `may` leaves out what would be refused. The catalogue offers it
all the same, so that the reason is heard: also making a group, and inviting to the roles that
they could invite to afterwards. They can leave a group and call an invitation off.

The Engine takes a change only for the company as it was when it was judged. When
somebody else changed it meanwhile, it is judged again, three times at most. After
that nothing was changed, and it can be asked for again.

## Inviting

Whoever has the link of an invitation can come in. The Engine sends it by email, or
leaves it on the page where the person approved the invitation, for them to pass on.
People never has it. It answers the id of the invitation and in `delivery` where the link
went, and says in a sentence of its own why nobody was invited: the Engine's text goes no
further, because it was written with the link at hand.

The Engine invites nobody whose address is not whole in the words that were approved. So
an address has at most 100 characters here, which leaves room for the names of a group
and of the company, and is a plain one: in letters of another alphabet it could read as
somebody else's.

The Engine names the roles that somebody can be invited to, in `invites` of `accountAccess`,
and inviting is offered with these as its choices. Where it names none, nobody can be
invited, and it is not offered: the link opens a page of the instance's sign-in, and an
instance can be without that page. The one exception is whoever has to show their own address
first (see "Changing"). Calling off is there all the same.

Whoever accepts is in the company's own group at once, and gets what is shared with
everybody. The words say that, with another group and without.

In the instance's own company an invitation gives the role on the whole instance, also
when the two owner roles are separate, and the words say so. Whoever has the link is let
in. So nobody is invited there as a developer or an admin. They are invited as a member,
and get another role once they have joined.

An address that somebody in the company has, or that has an open invitation, is refused
before anybody approves it. What else the Engine would refuse, it is asked in the words of
the approval, with `personInviteCheck`: a domain that the instance does not let in, no way
to hand over a link, and in the instance's own company an address that somebody on the
instance has, active or suspended.

A client's managers are not told who else is on the instance. An address that somebody has
there reads like any other in the words. Once it was approved the Engine refuses it without
a reason, and this app says no more than that.

When the Engine cannot say whether an invitation was called off, whoever asked is told that
it is not certain, and tries again.

## Which role it is

An account gives its people the roles `owner`, `developer`, `admin`, `member` and
`viewer`, and these are the ones here. In the instance's own company they are the
roles on the instance, as long as the two owner roles are not separate: a `member`
is a `user` there, and what somebody is made counts for the whole instance. It gives
them no role in a client's company. The words of the change say both. They also say when machines that somebody connected or lent
may stop, there and in a client's account that has Fleet: whether somebody has any is
not known here. Once the two owner roles are separate, a role in the company leaves the one on the instance
as it is, and a `viewer` of the company only looks all the same. So their machines may stop as well, and the
words of making somebody one say it. A role that the instance made for itself is shown as
`viewer`, as the Engine does, and the words name it.

## What is not here

Inviting a client's new owner, and calling such an invitation off. It is listed with
nothing in `may`.

Taking somebody out of a group who was suspended. The Engine allows it, and does not
name them to the managers of the account: its roster has the people who are active.

Leaving the company, and whatever is about ownership, sign-ins, tokens and passkeys.
