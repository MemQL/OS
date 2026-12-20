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

## Mac worker

Build on Apple Silicon with the system development tools using `make fleet-client`.
The worker requires macOS 13 or later and at least 16 GiB of memory. Keep
the executable in a stable location if using login startup. Install Ollama
separately. Use its loopback listener on port 11434, disable its cloud
features and protect its logs. The worker never starts the runtime.

1. Run `bin/memql-fleet setup https://os.example.org` to inspect local capacity and eligible models. This lists models without pairing. An empty selection allows nothing.
2. Select exact installed GGUF tags with `--models`. For example, use `bin/memql-fleet setup --models qwen3.5:4b-q4_K_M https://os.example.org`. An optional `--download` offers the recommended model only, through the local runtime, with confirmation and a free-space check. No queued job can trigger a download.
3. Setup asks each choice a structured question. After the checks pass, request an invitation with the signed-in `fleetPairCode` operation, check the displayed instance and enter the code at the hidden terminal prompt. Never put it in shell history. The machine name defaults to “Local worker”. Choose a label with `--name` to distinguish several machines.
4. By default the worker starts in the foreground. Stop with Control-C and start later with `bin/memql-fleet run`. To start at each user login, include `--login` during setup. This creates a per-user LaunchAgent. Startup requires login and access to the local login Keychain.
5. Run `bin/memql-fleet status` to check the local state. Use `pause` to stop work across restarts and `resume` to enable the loop. Pause or shutdown cancels the in-flight runtime request and attempts to mark the machine offline. A stopped foreground worker needs `run` after resume.
6. Use `bin/memql-fleet remove` to stop the loop, remove the login job, attempt an offline notification and forget local pairing data. The empty lock file and downloaded models can remain. **Revoke the device on the instance** with `fleetRevoke` or `fleetManageRevoke` for server-side invalidation. Revoke an orphaned pairing if setup loses its reply or cannot save the key. Removing a local key while offline cannot notify the instance.

The default directory is `~/Library/Application Support/MemQL/Fleet`. Each command accepts
`--dir` for a dedicated private directory. Keep it out of shared storage. The
settings record the HTTPS origin, device ID, local options, selected model
tags and their tested digests. The default credential store is the login
Keychain. The explicit development option `--file-key` stores a private
0600 file. There is no automatic fallback. Keep these files private and
use setup again after retiring a pairing to change the model set.

Local power and memory checks apply before a poll and again on assignment.
Use `--allow-battery` at setup only if desired. A changed digest, absent
runtime or low memory prevents new work. The loop retries unreachability
with a delay up to one minute. A refusal or required upgrade waits five
minutes. Check machine pause, revocation and the owner's grants before
pairing again. The worker uses a direct HTTPS origin, refuses redirects
and has no inbound listener. Only content-free status strings are written
by the loop. Protect the instance, runtime and proxy independently.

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

Use `make test`, `make test-fleet FLEET_TEST_FLAGS=-race` and `make test-live`. For the PostgreSQL and machine integration tests use `make test-live LIVE_RUN='^TestFleet'`. The live harness must use a disposable database. Keep external database overrides unset. These tests use simulated machines and local test identities. They do not pair a physical computer or require a model download.

For a separately authorized development proof, start an isolated, cloud-disabled
local runtime on loopback port 21434 with the recommended tag already present.
Use `make test-live LIVE_RUN='^TestLocalMacInference$' LIVE_FLEET_LOCAL_MAC=approved`
only with permission to pair this machine for the test. The test defaults to
external power. A one-run `LIVE_FLEET_TEST_BATTERY=allow` can opt into battery
use. It uses a temporary owner, a fresh database, a loopback TLS listener and
an in-memory device key. It asks for the Classic preset twice across a worker
restart, checks one-time collection, revokes the key and checks refusal.
It never installs the login job or writes a Keychain item. With the same
approval, `make interface-trial LIVE_TRIAL_MODEL=local LIVE_FLEET_LOCAL_MAC=approved`
pairs the usability trial's machine with the same runtime. Stop the temporary
runtime after testing.

## Optional appearance suggestions

Leave the interface switch unset by default. To test suggestions on an
isolated instance with Fleet already configured, set
`MEMQL_FLEET_PREVIEW=on` on the API node. The caller needs interface
access and the active account's inference grant. Only the caller's own
machines are eligible. Unset the preview switch to disable the entry point
without changing saved looks. Drain or cancel outstanding calls before
disabling the Fleet service.

Open **Your look → Pick from examples → Edit look**. On narrow screens
**Layout options** reveals the screen and layout selectors. Enter a short
change and use **Suggest**. Opening the screen never starts inference.
The application sends the selected appearance, available IDs and the
explicit request to the worker. Keep requests free of private information.
The instruction is encoded for transport through the query grammar. It can
be read by the instance. Disable logging of requests and replies.

The interface calls `interfaceLookPreview` to ask, poll and cancel. It
checks the active account, catalogue and saved revision. Fleet checks the
caller, ticket, purpose and reference. An accepted result is one edit from
the catalogue. No model-generated markup or operation is executed. A
manual change cancels a pending request. With no answer after 30 seconds,
the editor stays usable. **Use suggestion** changes the draft. **Save
changes** is a separate action and refuses a stale assisted draft.

For a browser proof with a simulated model, set `BROWSER` to a headless
Chromium executable and run
`make test-live LIVE_FLEET_UI=on LIVE_RUN='^TestFleetMachineLive$'`.
This uses disposable local services and checks offline, delayed and
successful suggestions. The test proxy supplies a disposable signed-in
session to the API. The browser receives no real credentials. Add
`LIVE_FLEET_UI=on` to the separately authorized local Mac test for the
same offline and successful paths with the selected local model.
