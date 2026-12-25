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
once the Organization Owner made them a Member. A developer keeps what they
had, also as Organization Owner. `make test-live` runs it.

## The Instance Owner in somebody else's organization

Sites, branding, sales, email and machines open to the Instance Owner by their
role in the organization. Without one they are closed, and the screens say so
before an invitation goes out. No screen gives that role yet. The Organization
Owner gives it through the API, signed in as themselves:

```
builtin accountAccess(accountId: "self")
builtin accountAccessUpdate(accountId: "self", operation: "members", role: "member", userIds: ["ID"], revision: "REVISION")
```

The first answer holds the `revision`, and the Instance Owner's `id` among
its `people` or `candidates`. A Member has all of these apps.

## When an invitation does not get through

Accepting takes a passkey. A person who is new to the instance makes one on
the page. A person who has an account and no passkey needs a link that adds
one first: the Instance Owner asks the API for it, with `IssueEnrolmentLink`
and the person's id. That is a message of the API's stream, not a call like
the two in the section above, and so are `SetUserSuspended`,
`SetSignInPolicy` and `ResetSignInPolicy` below.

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
adds another passkey.

Nobody else can do either for the Instance Owner. So they prepare while they
have their passkey: they add a second one on another device, or turn the
emails on, best both. The second passkey takes a link of their own, which they
open on the other device. They ask for it within five minutes of signing in
with a passkey or by email. The command `memql-owner passkey-link` signs in
with a passkey itself and prints the link: see `cmd/memql-owner/README.md`.

With one passkey and the emails off, losing it locks them out. Nobody else on
the instance can let them in, and the recovery key is refused as long as the
account has a passkey, the lost one included.

No screen issues the link or changes the policy yet.
