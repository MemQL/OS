# Fleet

Fleet is the optional MemQL Headless App for structured inference. It routes text and a closed schema to one eligible machine. It has no model runtime, browser, shell or file access for jobs. OS links the service into the instance through the existing Engine plug-in contract. Deploying the service, pairing a machine and enabling an interface caller are separate decisions.

## Isolated instance

The service starts disabled. Set `MEMQL_FLEET=on` on the API and sites nodes of an isolated instance with the same PostgreSQL database. Leave `MEMQL_FLEET_PREVIEW` unset. The API serves the signed-in operations. Only the sites node mounts the machine routes under the interface host. Keep the database private to the instance. Allow the migration role to create the Fleet tables and indexes in the instance schema. On startup, nodes serialize installation with a transaction-scoped database lock and reject unknown storage revisions.

On upgrade, wait for node readiness **and** the new grants. Use an owner's signed-in `fleetSettings` call with no arguments as the read-only probe. The Engine may still be loading new grants immediately after readiness. Retry the probe briefly. If it remains denied, check membership, the installed seeds, role overrides and the enabled flag. Never replay a write to test readiness.

Without model assignments, a machine cannot receive work. Set the `models` object through `fleetSettings` using ordered lists under `small`, `medium` and `large`. Updating the model map replaces it. An exact model name must be configured and currently offered with a passed self-test. Machine-supplied sizes do not override the assignments. Defaults for `limits` are in [queue/settings.go](queue/settings.go). Intervals are seconds. Wire size ceilings are in [the schema contract](machine/contract/schema.go). A worker must check the actual token budget locally and return `too_large` when necessary.

## Signed-in operations

The server derives the account and person from the call. Every account operation also checks the Engine's current capability decision. An override can change the role defaults. The queue checks current membership and sharing again on assignment, heartbeat, reply and collection. A system call uses only machines shared with everyone in the primary account.

| Area | Default roles | Operations |
| --- | --- | --- |
| app:fleet, read | owner, developer, admin, user | fleetMachines |
| app:fleet/machines, execute | owner, developer, admin, user | fleetPairCode, fleetRename, fleetPause, fleetPrivate, fleetRevoke |
| app:fleet/lend, execute | owner, developer | fleetShare |
| app:fleet/manage, execute | owner | fleetSettings, fleetManageRevoke |
| app:fleet/inference, execute | owner, developer, admin, user, viewer | fleetAsk, fleetAnswer, fleetCancel |

The sharing object takes `people` and `groups` as lists of bare IDs and `everyone` as a boolean. Only the machine's owner changes its sharing. Machine owners can see the text sent to them. Use private machines for personal suggestions. Do not send customer records, credentials or unapproved material.

An application passes `fleetAsk` a `request` with `purpose`, `reference`, `messages`, `schema`, `size`, `machines` (own or any), optional `exact` and optional `answerWithin`. The result contains a ticket or a refusal. Use the same account and caller to retrieve a ticket through `fleetAnswer`. A waiting result can be polled. A finished result can be read once. Use `fleetCancel` to cancel outstanding work. The Go provider also implements deadline-bound Complete. Page rendering should never wait for inference.

## Machine protocol, version 1

Use TLS on the interface host. Send POST requests with JSON bodies under `/fleet/v1/`. Route the original host through the proxy with a timeout above 33 seconds and a 64 KiB body ceiling. Disable logging of authorization, bodies and replies. Only pair accepts an invitation. All other routes require the scoped machine credential in a bearer header. A machine key never opens the ordinary API. Storage retains only credential digests. Never place a code or credential in a URL.

| Path | Request | Response |
| --- | --- | --- |
| pair | code, name, chip, memory, system, version | id and key, shown once |
| work | version, state set to ready, models with name, tested, context and speed, optional wait in seconds | nothing, or a ticket, attempt, model, messages, schema, deadline and limits |
| calls/{ticket}/alive | attempt and progress | continue, or a refusal |
| calls/{ticket}/answer | attempt, model, json or failure, tokensIn, tokensOut, seconds | accepted, or a refusal |
| bye | empty object | immediate disconnect |

An invitation expires after ten minutes. A new invitation replaces the person's prior one. Five incorrect suffixes block a matching invitation bucket. The service limits attempts by transport peer, including attempts with unknown prefixes. Account for a shared proxy at release review. A lost pairing response requires revocation and fresh authorization. A resumed worker must advertise again. A rejected heartbeat means stop. Keep the model allowlist local, treat every message as data and discard work on cancellation.

## Durability and rollback

The account row serializes transitions across nodes. A held poll releases its transaction before waiting. A content-free PostgreSQL notification wakes workers. Periodic rechecks cover missed notifications, ownership preference and timeouts. Each machine has at most one active call. The default heartbeat is 20 seconds. Lost work is retried once after 90 seconds when time remains. Earlier attempts cannot replace the accepted answer.

Fleet uses private unversioned PostgreSQL tables with no generic DSL reader. A completed call drops the prompt and schema. The result and private reference are cleared on collection or after an hour. Content-free receipts expire after 30 days. Maintenance runs on the sites node. Logical deletion is separate from PostgreSQL vacuum, WAL and backup retention. Review those policies and proxy logging before any release. Account transactions reload current work and a bounded time window of receipts. Benchmark realistic concurrency and queue depth before production.

For rollback, disable new callers first. Drain or cancel work and allow cleanup to run before stopping the final enabled sites node. Revoke machine keys as appropriate. Disable Fleet on API and sites, or restore the previous verified images. Retain database records for recovery. A disabled service cannot sweep while it is offline. Verify sign-in, existing operations, absence of machine routes and unchanged settings on re-enable.

## Checks

Use `make test`, `make test-fleet FLEET_TEST_FLAGS=-race` and `make test-live`. For just the two PostgreSQL and machine integration tests use `make test-live LIVE_RUN='^TestFleet'`. The live harness must use a disposable database. Keep external database overrides unset. These tests use simulated machines and local test identities. They do not pair a physical computer or require a model download.
