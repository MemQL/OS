# First-owner screen

The Sites shell enables this page only with
`MEMQL_IDENTITY_FIRST_OWNER=invitation`. Pair it with the matching
invitation-capable Identity service on a fresh installation. Keep private
installer access and the setup sender on Identity.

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

## Signed-in settings

Home and the Identity directory open the same generated Ownership destination.
The Identity discovery adapter checks the installed user role, display name
and primary email and the primary account's assignment and split fields. It
binds those concepts to the active offers returned by Engine. The adapter
supplies approved role labels, effects, required inputs and confirmation
rules. Interface compiles them into the shared signed-in drawing, history,
validation, review and return behavior. Missing or unrecognized contracts
cannot authorize a generic write.

Assignment keeps the Instance Owner in place. Transfers name the occupied
role and wait for the recipient to accept. Managed assignments use the
installer's address, with no editable address field or self-claim. When both
roles belong to one person, the due reminder may be presented at Home. An
inspection alone never advances it. Disabling reminders leaves Settings
available. Cancellation is always a separate confirmation by the issuer.

Only the authenticated Identity channel supplies private facts. It checks
a standing session and the current primary account. The generated client
sends the offered intent and revision for every change and rechecks access
after the passkey prompt. Identity checks again under the authority lock.
A stale review or an uncertain delivery returns to a fresh inspection.
Draft addresses stay in memory and the browser never replays a write.

The older `ownership.json` view remains available to existing clients. The
new signed-in path does not request it. The private setup and recipient
flows continue to use `first_owner.json`, `accept_owner.json` and the
on-demand `ownership.js` module. The invitation fragment stays in memory.
Opening a link cannot accept ownership. Sending or accepting an invitation
requires a passkey.

The business-only account role is `organization-owner` and the technical
one is `instance-owner`. Combined and existing owners keep `owner`.
The report history check accepts business ownership. Sandbox access checks
technical responsibility. Commerce also requires independent authorization.
