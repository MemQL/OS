# First-owner screen

The Sites shell enables this page only with
`MEMQL_IDENTITY_FIRST_OWNER=invitation`. Pair it with the matching
invitation-capable Identity service. An installation that already has its
owner runs `owner-roles separate` on Identity before either gets the setting.
Identity gets it first, and Sites once Identity is ready. The way back goes in
the other order. The Engine's `component/identity/FIRST_OWNER.md` has each step.
Keep private installer access and the setup sender on Identity.

The screen comes from `first_owner.json`. The shell checks its contents
and uses the Interface generator, the Quiet look and MemQL's neutral
palette. The pre-login view is separate from saved member preferences.
It requires no product to be installed.

Visiting the instance without an invitation shows a waiting page. The
browser removes invitation and verification fragments before reading the
settings. It waits for a deliberate action before submitting either value
to Identity. An inbox link must be opened in the browser profile that
redeemed the invitation. The browser can then register a passkey, resume
an interrupted registration, and explicitly sign in. Identity enforces
each transition even if the UI is bypassed.

Run `make test` for screen generation, settings and route checks. Run
`make test-web` with Chromium for the browser flow, including cancellation
and unsupported devices.

## One Owner

An instance has one Owner, who has everything in it. They hand it on under
**Settings · Ownership**, all of it at once: until the recipient accepts nothing
changes. The Owner can say who is their own team, for the case that they become
the Manager. Whoever accepts says what becomes of the former Owner (the Manager,
a member with roles, or not on the team any more) and of the Manager, and who of
the people that a Manager brought in stays. No answer is chosen beforehand, and
the last page shows everything that the passkey signs. The former Owner's
recovery keys end. If `MEMQL_IDENTITY_ORGANIZATION_OWNER_EMAIL` names
somebody, their address is filled in and can be changed. `one_owner.json` has the
steps that say this, in place of those of the same name in `ownership.json` and
`accept_owner.json`. The Engine's `component/identity/FIRST_OWNER.md` has what
follows from a handover, under the same title.

These pages have addresses of their own and come from `team.js`, which the
browser loads when somebody opens one: `/identity/ownership` for handing on, and
`/identity/manager` for the one Manager. There the Owner chooses somebody of the
team or enters an address, reads in five lines what a Manager can and can't do,
and confirms with a passkey. Whoever is invited reads the same five lines at
`/identity/setup#manager=KEY`, the link of the letter. The Owner takes an open
invitation back on that page, and ends it there: the Manager becomes a member
with roles or leaves the team, and the Owner says who of the people that they
brought in stays. `manager.json` and `accept_manager.json` have the screens.

At `/identity/leave` anybody but the Owner leaves the team by themselves. The
page says what ends, what goes on in the apps through them, who can bring them
back and when their data is erased, and a passkey confirms exactly that. Whoever
has none reads whom to ask. `leave.json` has the screen.

At `/identity/way-back` the Manager starts a link for an Owner who can't sign
in, or asks for the instance when the Owner is gone. The page says on which day
what happens and what stops it, and that nothing goes on while a letter that is
due has not gone out. The Owner reads the same there, and either of the two ends
it. Once the days have counted the Manager takes the instance with a passkey.
The link itself goes to the Owner alone and opens `/identity/enroll`.
`way_back.json` has the screen.

The next two parts are how it is with `MEMQL_PLACES=off`, where one person can
own the instance and another one its organization. In the parts after them the
Instance Owner is the Owner where there is one.

## Ownership after sign-in

Identity is the source of both assignments. In a fresh hosted installation
the first passkey belongs to the Instance Owner. A self-managed operator
can choose both roles, invite an Organization Owner or defer. A managed
installation uses the client address already bound by Identity.

Home offers **Settings · Ownership** to the current owners. When one
person holds both roles, show a recommendation on the first visit and
again after 30 days. Remind later, show now and turn off affect only the
recommendation. Settings remain available if the recommendation is off.
A pending handoff pauses it. A new pair of assignments starts a new schedule.

The `ownership.json` and `accept_owner.json` screen definitions use the
Interface generator. The browser loads `ownership.js` on demand and keeps
the invitation fragment in memory only. A read of the link does not change
ownership. Sending or accepting a transfer requires a passkey prompt. The
invitation goes out through the sender of the sign-in emails when the
instance has one (`email/signin.go`), and through the setup sender otherwise.
The business-only account role is `organization-owner` and the technical
one is `instance-owner`. Combined and existing owners keep `owner`.
What a person's instance role opens stays open beside either one. A Developer
who becomes Organization Owner still sees Branding, changes screens and opens
sandboxes. An Organization Owner who is a Viewer of the instance does not.
The report history check accepts business ownership. Sandbox access checks
technical responsibility. Commerce also requires independent authorization.

`tests/live/owner_roles_live_test.go` names what each owner may do in every
app: one person with both roles, each owner alone, and the Instance Owner
once the Organization Owner made them a Viewer. A developer keeps what they
had, also as Organization Owner. `make test-live` runs it.

## The Instance Owner in somebody else's organization

The Instance Owner can see and change everything in the organization, also when
somebody else owns it. The screens say so before an invitation goes out and
where it is accepted. It takes no role in the organization, and a role that the
Organization Owner gives them takes nothing away. Handing the instance on ends
that role too, unless they own the organization. Its owner can give them one
again.

A developer or an admin of the instance has only what a role in the organization
gives them. [People and roles](../../deployables/management.md#people-and-roles)
has the commands for people.

## What goes on without its person

The forms of a website, a protected part of it, automations, newsletters and
automatic builds are work of the organization or of the instance, in nobody's
name. They go on when whoever set them up hands a role on, gets another one or
leaves. The record still says who that was.

A repository's GitHub connection stays its person's, and counts while they have
a technical role. After that somebody else connects the repository with one of
their own: [When a connection ends](../../deployables/management.md#when-a-connection-ends).

## When an invitation does not get through

Accepting takes a passkey. A person who is new to the instance makes one on
the page. A person who has an account and no passkey needs a link that adds
one first: the Instance Owner gets it with `os-deploy person-link --person
ADDRESS`. The command sends `IssueEnrolmentLink` with the person's id, a message
of the API's stream. `SetUserSuspended`, `SetSignInPolicy` and
`ResetSignInPolicy` below are such messages too, and have no command yet.

The link opens the web app's page that adds the passkey,
`https://os.DOMAIN/identity/enroll#code=CODE`. It works once, within 15
minutes, for whoever has it; `ttl_seconds` in the message gives it up to 24
hours. So it goes to that person alone, as it is, and they open it soon.

The invitation itself stays open for 24 hours. If its email cannot be sent,
the form says so and nothing has changed. The Identity node logs
`a letter with a private link was not sent` with the cause.

When the page of an invitation says that nothing was changed, the handover could
not be stored, or Identity gave no answer before the passkey was used. The
invitation is still good, so they try again. The Identity node logs
`ownership_not_changed` with the cause, if the question reached it.

When the page says that it is not certain, the handover may have been stored:
Identity could not find out, or its answer did not arrive. They sign in and look
who holds the role before anybody tries again. The Identity node logs
`ownership_uncertain` with the cause when it could not find out itself.

An address can belong to an account that an invitation does not reach. The form
says which of three cases it is, and so does the page that a letter from before
opens:

- The account is suspended. An administrator lifts that with `SetUserSuspended`.
  Then the invitation can be sent, or its letter opened again.
- The account has the address in other letters, such as capitals. Invite the
  person at another address. For the account they have, `IssueEnrolmentLink`
  gives a link that adds a passkey.
- The person came in by the link of an invitation, and nobody has shown yet
  that the address is theirs. They sign in once by email and add a passkey.
  Then the invitation can be sent, or its letter opened again. A link that adds
  a passkey does not help here.

## When a new owner cannot sign in

A person who accepted with a new account signs in with their passkey only. The
sign-in page offers them an email all the same, says "Check your email", and
nothing arrives. Signed in, they can turn the emails on with
`SetSignInPolicy` and the policy `any`.

If the device with their only passkey is lost, the Instance Owner helps, also
when the organization is somebody else's: `ResetSignInPolicy` with the
person's id turns the emails on, and `IssueEnrolmentLink` gives a link that
adds another passkey, which `os-deploy person-link` prints. The Instance Owner
also removes the lost passkey, on the page `/passkeys` of the sign-in address.
The person can do that too, once they have another one.

Nobody else can do any of this for the Instance Owner. So they prepare while
they have their passkey:

- They add a second passkey on another device, or turn the emails on, best
  both. The second passkey takes a link of their own, which they open on the
  other device. They ask for it within five minutes of signing in with a passkey
  or by email. The command `memql-owner passkey-link` signs in with a passkey
  itself and prints the link: see `cmd/memql-owner/README.md`.
- They get their recovery key with `memql-owner recovery-key`, and keep it where
  it is not lost with the device. Home says so for as long as they have none.

With the recovery key they come back in on the page `/recover` of the sign-in
address. It adds a new passkey, and ends every passkey, sign-in and connection
that they had. The key opens at once when they have no other way in. The
instance cannot know that a passkey is lost, so with one on record the key
opens nothing for a day. The day begins when the letter about it has gone out,
and Home says so while it has not. If no letter goes out at all, whoever runs
the instance repairs what sends them. The same holds while sign-in emails reach
them. Both
owners hear of it by email and at Home. After the day they open the page again
with the same key. A key works once, so whoever used theirs gets another one.

A sign-in of the person stops a key that waits. If somebody else has their key,
they sign in before the day is over, and then get a new key: that ends the old
one, which could start another day otherwise.

Without a key, losing the only passkey with the emails off locks the Instance
Owner out. Nobody else on the instance can let them in.

Whoever has a passkey of the Instance Owner can do all that the Instance Owner
can, until it is removed. They can also remove the other passkeys, get a new
recovery key and hand the instance on. So when one is lost, the Instance Owner
signs in with another one or by email, and removes it at once on the page
`/passkeys` of the sign-in address. Then they get a new recovery key, and look
with `os-deploy people` at who can sign in here.

No screen issues the link or changes the policy yet.
