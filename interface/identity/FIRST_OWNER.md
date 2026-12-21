# First-owner screen

The Sites shell enables this page only with
`MEMQL_IDENTITY_FIRST_OWNER=invitation`. Pair it with the matching
invitation-capable Identity service. An installation that already has its
owner runs `owner-roles separate` on Identity before either gets the setting.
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
The report history check accepts business ownership. Sandbox access checks
technical responsibility. Commerce also requires independent authorization.
Branding opens to the Instance Owner by their role in the organization, and
not to the Organization Owner.

`tests/live/owner_roles_live_test.go` names what each owner may do in every
app: one person with both roles, each owner alone, and the Instance Owner
once the Organization Owner made them a Member. A developer keeps what they
had. `make test-live` runs it.
