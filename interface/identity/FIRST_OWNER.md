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
