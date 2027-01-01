# Fleet

Fleet is the optional MemQL Headless App for structured inference. It routes text and a closed schema to one eligible machine. It has no model runtime, browser, shell or file access for jobs. OS links the service into the instance through the existing Engine plug-in contract. Deploying the service, pairing a machine and enabling an interface caller are separate decisions.

## Without the app

While the instance does not have Fleet, its machines stay paired. They get no work, ask again, and go on by themselves once Fleet is back. No machine can be added. An instance that has just started may not know yet which apps it has. Until it does, the machines go on as before, and that costs no job one of its attempts.

## Isolated instance

The service starts disabled. Set `MEMQL_FLEET=on` on the API and sites nodes of an isolated instance with the same PostgreSQL database. Leave `MEMQL_FLEET_PREVIEW` unset. The API serves the signed-in operations. Only the sites node mounts the machine routes under the interface host. Keep the database private to the instance. Allow the migration role to create the Fleet tables and indexes in the instance schema. On startup, nodes serialize installation with a transaction-scoped database lock and reject unknown storage revisions.

On upgrade, wait for node readiness. The rights that Fleet ships count from then on. Use an owner's signed-in `fleetSettings` call with no arguments as the read-only probe. If it is denied, check membership, role overrides and the enabled flag. A call that fails without being denied met a database that did not answer in time. Try it again. Never replay a write to test readiness.

Without model assignments, a machine cannot receive work. Set the `models` object through `fleetSettings` using ordered lists under `small`, `medium` and `large`. Updating the model map replaces it. An exact model name must be configured and currently offered with a passed self-test. Machine-supplied sizes do not override the assignments. Defaults for `limits` are in [queue/settings.go](queue/settings.go). Intervals are seconds. Wire size ceilings are in [the schema contract](machine/contract/schema.go). A worker must check the actual token budget locally and return `too_large` when necessary.

## Signed-in operations

The server derives the account and person from the call. Every account operation also checks the Engine's current capability decision. An override can change the role defaults. The queue checks current membership and sharing again on assignment, heartbeat, reply and collection. A system call uses only machines shared with everyone in the primary account.

| Area | Default roles | Operations |
| --- | --- | --- |
| app:fleet, read | owner, developer, admin, user | fleetMachines, fleetChanges |
| app:fleet/machines, execute | owner, developer, admin, user | fleetExpect, fleetExpected, fleetPairCode, fleetRename, fleetPause, fleetUnlend, fleetRemove, fleetRemoveSays, fleetPrivate, fleetRevoke |
| app:fleet/lend, execute | owner, developer | fleetRecipients, fleetLend, fleetLendSays, fleetShare |
| app:fleet/manage, execute | owner | fleetSettings, fleetModels, fleetModelUse, fleetManageRevoke |
| app:fleet/inference, execute | owner, developer, admin, user, viewer | fleetAsk, fleetAnswer, fleetCancel |

These are roles on the instance. Where its two owner roles are separate, a Viewer of the instance's own organization holds no more of theirs than a viewer's role does, but for reading. They see their machine in the list, no operation changes it for them, and it gets no work. They disconnect it on the machine itself. A right that was given to them or to their group by name still counts.

An assistant that a person connected may call `fleetMachines`, `fleetChanges`, `fleetRecipients`, `fleetModels`, `fleetPause`, `fleetRename`, `fleetUnlend`, `fleetModelUse`, `fleetExpect` and `fleetExpected` for them. `fleetLend` and `fleetRemove` need the person's passkey as well. What they read before they touch it comes from `fleetLendSays` and `fleetRemoveSays`, which refuse what the change would refuse and change nothing. They name each input as it was sent. A machine gets another name without a passkey, so besides its name they say its chip, its memory and the day it was added, whose it is when it is somebody else's, and whether another machine has the same name or the same hardware. The day is missing for a machine from before Fleet kept it. The connector asks for the words again before it makes the change, so they hold nothing that changes by itself. How many people are in a group is in them, because a person has to know: when somebody joins before the passkey is used, nothing is lent. Every other operation refuses an assistant.

What some operations give goes on after the session of whoever asked for it. `fleetPairCode` gives a code that a machine gets a key with, and the key has no end. `fleetExpect` lets a machine join for half an hour, whichever session pressed. What `fleetLend` and `fleetShare` give stays until it is taken back. These are `lasting` in [provider.go](provider.go), and so is `fleetLendSays`, which refuses what `fleetLend` would. The Engine asks about their caller before Fleet does anything, and refuses:

- `address_not_shown`: somebody who came in by the link of an invitation and has not signed in by email or through the directory since. Somebody else may have had that link. A machine of theirs would stay, and get what the person sends once they are in. One sign-in by email is enough. A page and an assistant say so in a sentence.
- `session_revoked`: a stream that such a person's first letter has ended. They sign in again.
- `person_session_required`: a badge at a shared terminal, a program that runs for a person, and work carried on without a grant. The person signs in as themselves, on their own device. Fleet's other operations refuse a badge and a program too, as `capability_not_held`.

### Whose a machine is, and what it shares

A machine belongs to the person who added it. No operation gives it to anybody else. Of what a machine can do, only `inference` and `workbench` can ever be shared. `commands`, `computer_use` and `apps` never are, whoever asks. The provider refuses them itself, besides what the operations declare. Fleet has no workbench yet, so sharing it is refused as `capability_not_available`. What Fleet stores as a machine's sharing is the sharing of its inference.

`fleetLend` adds one person or group and leaves the others, and `fleetUnlend` takes one away, or `everyone`. Only the owner of the machine does either. Two changes at the same time are both kept. Taking back counts at once: a job the machine is working on is taken from it, and what waits can only go to another machine. A person who also has the machine through a group, or through everyone, keeps it that way. `fleetRecipients` lists whom a machine can be lent to, which is everybody in the account whom the Engine shows to the caller. That is nobody for a role below admin. Fleet keeps the IDs alone, and asks the Engine for names as the caller each time. A person or group that is gone stays in the list of shares without a name, so that it can be taken back. A person who only left the account, and not the instance, stays there with their name. They cannot use the machine, but can again, without another passkey, once they are back in the account.

Where places decide, a machine is lent to people and to everybody. A group is not among the recipients, is refused, and gives nobody a machine that was lent to it before. The owner of the machine still sees such a share, with a `note` that it gives nothing, and `fleetUnlend` takes it off. Whoever manages people finds the others by name and address. Everybody else with the permission finds them by name and place, as the Engine's `teamPeople` tells them. Somebody who never gave a name is listed as `No name given yet`. The words of the touch say the place, and warn of a namesake.

No app uses shared machines yet. Sharing gives the right, and a direct `fleetAsk` uses it, but every app here asks only for its own person's machines. Whoever shares reads that in the words of the touch, an assistant in the description of `fleetLend`, and a page in the `note` of the capability. All three are `noAppYet` in [lending.go](lending.go).

Whoever has the link of an invitation is let in, so the person behind an address can be somebody else. As long as the Engine marks them so, with `addressNotShown`, the words of lending to that one person say it. Those of lending to a group do not: it is lent to as a whole, whoever is in it. Where the mark is missing nothing is known, and nothing is said.

`fleetMachines` tells everybody who sees a machine the name of its owner, so that a person knows on whose machine their requests run. Its hardware, its models and whom else it is lent to are for its owner and whoever manages the fleet. For others they are null. A machine that was removed is not listed.

The list comes in pages. A page ends before it is longer than the door for assistants gives on, which is after a little more than a hundred machines. `next` is the marker of the page after it, which the same operation takes as `after`, and the last page has none. The person's own machines come first, and each of the two parts goes by the machines' IDs. Neither ever changes, so a machine that is added, removed or renamed between two pages moves no other. Whoever reads only the first page through that door has their own machines, and is told with `cut` that there are more. Each page reads the whole list, so it costs as much as all of it.

`fleetRemove` is for the owner of a machine, and for whoever manages the fleet and may use machines of their own. It does what `fleetRevoke` and `fleetManageRevoke` do, which stay for direct calls, as do `fleetShare` and `fleetPrivate`. A removed machine cannot come back. It is added again as a new one, once it was disconnected on the machine as well (`disconnect` of MemQL Cockpit, `remove` of `memql-fleet`).

`fleetChanges` answers with a mark of the caller's list, once that differs from the mark in `after`, and after 25 seconds at the latest. When a machine was last in touch is not in the mark, and neither are the names of people and groups. While it waits it holds no lock, transaction or connection. It asks the database every two seconds whether anything of the account was written. A right that somebody lost shows when the time is up. A person can wait five times at once on a node. One more gets the mark it sent, at once and before anything is read. A page that gets the mark it had, and gets it early, reads the list now and then instead.

Everybody who waits hears of a change in the same two seconds, and then reads the list. So a node reads the lists of one account one after the other, and those of two accounts at once, for `fleetChanges` and for `fleetMachines`. A read keeps a connection while it waits for the account, and whoever has the account needs a second one to read the person's rights. An account whose lock is taken holds up its own lists, and one of the two places. Fleet's other transactions do not take turns. As many of them at once as the node has connections can still hold each other up.

### Requests

The object of `fleetShare` replaces all of a machine's sharing. It takes `people` and `groups` as lists of bare IDs and `everyone` as a boolean. Machine owners can see the text sent to them. Use private machines for personal suggestions. Do not send customer records, credentials or unapproved material.

An application passes `fleetAsk` a `request` with `purpose`, `reference`, `messages`, `schema`, `size`, `machines` (own or any), optional `exact` and optional `answerWithin`. The result contains a ticket or a refusal. Use the same account and caller to retrieve a ticket through `fleetAnswer`. A waiting result can be polled. A finished result can be read once. Use `fleetCancel` to cancel outstanding work. The Go provider also implements deadline-bound Complete. Page rendering should never wait for inference.

## Adding a machine with MemQL Cockpit

Cockpit is the per-user Fleet worker in [cmd/memql-cockpit](../cmd/memql-cockpit).
The [machine client](machine) initiates HTTPS connections to a single instance
per pairing. [Sites](cockpit) serves the installers and binaries. An installation
can serve several instances with separate keys and one set of local downloads.

1. Call `fleetExpect` in the intended account. For 30 minutes the person can
   approve one new machine. An optional name follows the rules of `fleetRename`.
2. Read `fleetExpected.systems`. Use the command for this machine's system in
   Terminal, a Linux shell or Windows PowerShell. Check that the HTTPS host
   belongs to the intended instance. The command includes no enrollment secret.
   Existing callers can still read the Mac `command` and `needs` fields.
3. Check the hardware report and proposed downloads before agreeing. On the
   sign-in host, verify the machine details, type the six digits shown on the
   machine and approve with a passkey. The pairing key goes only to the worker
   holding the corresponding request secret.
4. Check `status` locally and `fleetMachines` on the instance. Select tested
   models in the account settings. Installing a model gives it no work until
   the account allows it.

An assistant may request enrollment on a person's behalf. The request alone
grants no access. The code confirms physical access to the machine. The
passkey identifies the person, and Fleet checks the role at approval. A
later request can change the account or machine name before approval.
Enroll machines one at a time. The Sites log records the machine, account
and person so an unintended enrollment can be revoked.

The sign-in, API and Sites nodes need `MEMQL_ASSISTANT_DOOR_URL` and the
sign-in node needs an entry in `MEMQL_ASSISTANT_CLIENTS`. API and Sites check
for approval support at most once a minute. When enrollment is unavailable,
`systems` is empty, `command` is null and `why` explains the problem. A
missing approval service leaves pairing by code available.

### Local resources and permissions

The installer selects amd64 or arm64 on macOS, Linux and Windows. The local
checks for inference and for a workbench are separate. For example, macOS
inference requires Apple Silicon and 16 GB of memory. An existing Ollama
can work on macOS 13. Installing a new copy requires macOS 14 or later.
See [the requirements by system](expect.go) and [hardware checks](machine/host).

Cockpit can reuse Ollama or download its own copy and suitable models.
Setup can also install Docker and prepare a container image. Review disk use,
installer permissions and license prompts on the machine. This Fleet server
schedules inference only. A ready workbench in `uses` reports local readiness.
It grants no right to run commands. For inference alone use `--no-workbench`.
On macOS and Linux pass it to the installer by replacing the final `sh`
with `sh -s -- --no-workbench`. On Windows use the script block form shown
by the system's removal command, replacing `remove` with `--no-workbench`.

Local agent access is off by default, including for existing connections
without an explicit choice. On an instance that supports agent jobs,
`connect --allow-agents` permits probing supported command-line agents,
reporting installation, version and sign-in status, and offering scoped
tasks under the local user's account. Only grant this to a trusted instance.
Repeat with `--allow-agents=false` to withdraw it. The setting is per
connection. This server discards agent inventory and issues no agent jobs.

### Operating and updating the worker

Use `~/.memql-cockpit/bin/memql-cockpit` on macOS and Linux, or
`& "$env:USERPROFILE\.memql-cockpit\bin\memql-cockpit.exe"` on Windows.

| Command | Effect |
| --- | --- |
| `status` | Show local setup and connections. |
| `pause` and `resume` | Stop and resume work across restarts. |
| `connect https://os.example.org` | Add or update a connection. Use `--name` to name a new machine and `--allow-battery` to permit unplugged work. |
| `disconnect https://os.example.org` | Leave one fleet and delete the local key. Also revoke the machine with `fleetRemove`. |
| `remove --keep-data` | Remove the program for repair while retaining downloads and connections. |
| `remove` | Leave all fleets and remove this Cockpit installation and its managed downloads. |

To update an existing Fleet installation, rerun its instance's installer.
On macOS approve the new program's Keychain access. The worker keeps the
older program if the key transfer fails. Confirm an authenticated work poll
from the new version. The machine owner and fleet managers can see setup in
`uses.inference` and `uses.workbench`. When both versions are known,
`uses.cockpit` gives `running`, `latest` and an `update` flag for a newer
release. Earlier workers may omit setup and release information.

Cockpit has its own folder, `~/.memql-cockpit`. Keep the standalone `memql`
CLI, its `~/.memql` configuration and existing services separate. The legacy
gRPC enrollment cannot be reused for Fleet. Avoid installing Cockpit in the
legacy CLI's binary directory. Pair independently, exercise the workloads
and verify rollback before retiring any previous installation.

### Building a release

Set the independent three-part release number in
[contract/cockpit_version.go](machine/contract/cockpit_version.go) for each
client release. On a Mac run `make cockpit` before building the nodes.
`make images` includes this step. Keep the six compressed binaries and
their generated SHA-256 stamp together in `fleet/cockpit/program`, outside
Git. Sites embeds the files. Deploy the same bundle on every Sites replica.
An incomplete set disables downloads and a missing or stale stamp suppresses
version notices. The wire protocol version remains independent of releases.

## Mac worker

Build on Apple Silicon with the system development tools using `make fleet-client`.
The worker requires macOS 13 or later and at least 16 GiB of memory. Keep
the executable in a stable location if using login startup. Install Ollama
separately. Use its loopback listener on port 11434, disable its cloud
features and protect its logs. The worker never starts the runtime.

1. Run `bin/memql-fleet setup https://os.example.org` to inspect local capacity and eligible models. This lists models without pairing. An empty selection allows nothing.
2. Select exact installed GGUF tags with `--models`. For example, use `bin/memql-fleet setup --models qwen3.5:4b-q4_K_M https://os.example.org`. An optional `--download` offers the recommended model only, through the local runtime, with confirmation and a free-space check. No queued job can trigger a download.
3. Setup asks each choice a structured question. After the checks pass, request an invitation with the signed-in `fleetPairCode` operation (refused as `address_not_shown`, sign in by email once first), check the displayed instance and enter the code at the hidden terminal prompt. Never put it in shell history. The machine name defaults to “Local worker”. Choose a label with `--name` to distinguish several machines.
4. By default the worker starts in the foreground. Stop with Control-C and start later with `bin/memql-fleet run`. To start at each user login, include `--login` during setup. This creates a per-user LaunchAgent. Startup requires login and access to the local login Keychain.
5. Run `bin/memql-fleet status` to check the local state. Use `pause` to stop work across restarts and `resume` to enable the loop. Pause or shutdown cancels the in-flight runtime request and attempts to mark the machine offline. A stopped foreground worker needs `run` after resume.
6. Use `bin/memql-fleet remove` to stop the loop, remove the login job, attempt an offline notification and forget local pairing data. The empty lock file and downloaded models can remain. **Revoke the device on the instance** with `fleetRemove` for server-side invalidation. Revoke an orphaned pairing if setup loses its reply or cannot save the key. Removing a local key while offline cannot notify the instance.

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

Use TLS on the interface host. Send POST requests with JSON bodies under `/fleet/v1/`. Route the original host through the proxy with a timeout above 33 seconds and a 64 KiB body ceiling. Disable logging of authorization, bodies and replies. Only pair accepts an invitation. The routes join and joined are for a machine that has no key yet. All other routes require the scoped machine credential in a bearer header. A machine key never opens the ordinary API. Storage retains only credential digests. Never place a code or credential in a URL.

| Path | Request | Response |
| --- | --- | --- |
| pair | code, name, chip, memory, system, version | id and key, shown once |
| join | name, chip, memory, system, version, and proof: the SHA-256 of a secret of the machine's own | request, url, number, asked (the instance's time) and expires |
| joined | the same facts, request, asked, and the secret | state: waiting, added, declined, ended, not_expected or not_allowed. With added also id and key, once, and name, company and owner |
| work | version, state set to ready, models with name, tested, context and speed, optional wait in seconds | nothing, or a ticket, attempt, model, messages, schema, deadline and limits |
| calls/{ticket}/alive | attempt and progress | continue, or a refusal |
| calls/{ticket}/answer | attempt, model, json or failure, tokensIn, tokensOut, seconds | accepted, or a refusal |
| bye | empty object | immediate disconnect |

An invitation expires after ten minutes. A new invitation replaces the person's prior one. Five incorrect suffixes block a matching invitation bucket. The service limits attempts to pair by transport peer, including attempts with unknown prefixes. Account for a shared proxy at release review. Requests to be added are counted by visitor instead: by the last address in `X-Forwarded-For`, which the ingress writes, and an IPv6 visitor by their /64. A visitor may send ten join requests and 240 joined requests in a minute and fetch the program 30 times, and gets 429 above that. If another proxy stands in front of the ingress, its visitors share an address. Nothing of a join request is kept in Fleet but that count: the approval holds a digest of the facts and the proof, and the machine sends both again. A lost pairing response requires revocation and fresh authorization. A resumed worker must advertise again. A rejected heartbeat means stop. Keep the model allowlist local, treat every message as data and discard work on cancellation.

## Durability and rollback

The account row serializes transitions across nodes. A held poll releases its transaction before waiting. A content-free PostgreSQL notification wakes workers. Periodic rechecks cover missed notifications, ownership preference and timeouts. Each machine has at most one active call. The default heartbeat is 20 seconds. Lost work is retried once after 90 seconds when time remains. Earlier attempts cannot replace the accepted answer. After a time in which the database did not answer, each node goes on by itself with the connections the Engine has opened since. The node repeats nothing that broke off. A run stays with its machine when that is heard of again within the 90 seconds.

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
It never installs the login job or writes a Keychain item. Stop the temporary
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
