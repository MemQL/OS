# App discovery

Linked providers register semantic task bindings at startup. The package
[`reads`](reads/) serves three reads through the existing signed-in API, with
or without an interface. This requires an Engine with DSL field metadata,
scoped discovery and ownership offers.

| Builtin | Selection | Result |
| --- | --- | --- |
| `myApps` | None | Available registered apps in the active account, sorted by ID, each with the names of the kinds of object and of the pages it offers: part of what the app's own answer offers, never more. A page that only Identity's account tasks or ownership offers decide is named by `appForMe` alone, so `myApps` never reads the ownership plan. A failed read while an app's names are decided names nothing of that app and leaves the list and the other apps' names as they are. |
| `appForMe` | `app`, optionally a bare `recordId` with the supported `recordType`, `placement`, `section` and `selection` | Current tasks, safe field names and input contracts, the kinds of object those tasks act on and the pages that hold the rest. A record type identifies the selector for more tasks. A dedicated area needs its protected handler. |
| `appDiscoveryGaps` | None | Bound operation names plus exclusions, intended audiences and related workflows for primary-account developers or owners with construct creation authority and Interface execution access |

The server derives the subject and account from the verified session. A
version names the wire format. A revision identifies a scoped answer.
Refresh after changes to session, account, grants, selected record or task
state. Never use a revision to authorize execution. The provider must always
recheck the real call. Discovery reads no business payload into the response.

## Adding a task

Register the provider, domain, visibility gate and any runtime check in the
app package. Declare the subject, intent, effect, channel, safe outputs and
the source of each input. Use the Engine contract for required fields,
descriptions, choices and constraints. Check the selected record with the
same read policy as the handler, without running a write or prefetching a
result. Separate alternatives that use one operation. Leave unreviewed
operations out of the binding list. Record known exclusions with their reason.

Identity supplies ownership choices through a separate policy projection.
The Identity channel needs its existing handler. Setup links, recipient
addresses, proofs and passkeys are never part of a task description.
Credential fields, nested inputs and redacted arguments require review
outside the generic form path.

## Adding a kind

A kind is one sort of object an app holds, such as an audience or a website.
Declare it in the app package, beside the tasks, in `App.Kinds`. It names its
list, its read and its creates by task ID: the operation and the intent,
joined by a dot. It names the output that titles one object and, in order,
the outputs that hold its state, each with a plain meaning for each value
that names it, in the order the declaration allows them. It names the record
tasks that change that state, the ones among them that cannot be undone, the
unit of each number whose unit the app states, and the reads that each give
one fact about the selected object.

The first state whose field holds one of its values names an object's
state, and `Kind.StateOf` finds it. The last state declares every value its
field allows, so that every object has exactly one state. An earlier state
declares only the values that come before the rest: a machine is revoked
whatever its pause flag holds, so its revoked flag comes before that flag.
Add an earlier state only where a listed object can hold such a value.

Write a meaning from what the app's documentation or code says of the value,
never from the field's name. A state that comes from a concept takes its
values from it: a choice's values in their order, or false then true for a
boolean. A query's concept is its own. A builtin that copies a concept's field
names that concept in `State.Concept`. A builtin's own state is a boolean
unless one of the kind's changes declares its choices. A field holds one
state at most. A kind with no read names, in `Rows`, the list output whose
entries each answer for one object; its title and states are then fields of
those entries.

A fact is a query, or a builtin through which the review inventory reaches
authorized projections, and never a write. A page fetches a fact only to
fill itself, so a read that moves a reminder or cleans up state is no fact.

A kind adds no task and removes none. `appForMe` sends a kind only when the
answer offers one of its tasks: its list, its read, a create, a fact, a
change, or a task that needs a record of its type, which the kind need not
name. The kind then names only tasks the same answer offers. `myApps` names
each app's kinds by the same rule, at no selected record, so that
navigation needs no second read. Tasks that belong to no kind, such as
settings, reports and protected workflows, are the app's own pages.

`CheckKinds` holds every registered kind to the installed declarations. A test
of the embedded declarations and the live discovery test both run it. An
intent that only a variant sets is checked by the app's own test, which shows
its variants setting it. The app's tests also show the fields of a builtin's
entries and the values a builtin copies.

## Adding a page

A page holds what an app offers outside every kind: its settings, a report
or a protected workflow. Declare it in the app package, beside the kinds, in
`App.Pages`. It has an identifier, a name and the tasks and protected
workflows it holds. A task is named by its ID, as a kind names it; a workflow
by the app's ID and its own, joined by a dot. Identity's pages also hold the
account and ownership tasks its answer carries beyond its bindings.

Name a page by what it shows, in the app's own words: the subject or effect
of its tasks, or the object of a workflow's title, such as `Storefront
credentials` for `Configure storefront credentials`. Keep a workflow's whole
title where its object alone would name one object, such as `Pair a machine
with a one-use code`. Never take a name from an operation or a field.

Every binding, every task the answer carries beyond its bindings and every
workflow has exactly one home. A binding's home is the kind whose list,
read, create or fact it is, or the kind of the record it needs; otherwise
one page. A workflow's home is one page. A page's identifier is not a kind's,
and no two pages share a name.

A page adds no task or workflow and removes none. `appForMe` sends a page
only when the answer offers one of its tasks or workflows, and the page then
holds only those. `myApps` names each app's pages by the same rule, at no
selected record. It asks only what decides them: a page's tasks first, then
its workflows, and only until one is offered. It never asks for the tasks an
answer carries beyond its bindings: Identity's account tasks, and its
ownership offers, whose plan is read under a lock across the instance. A
page that only those decide is named by `appForMe` alone.

`myApps` decides each app's names under a holder of their own for failed
authorization reads. A read that fails names nothing of that app, and fails
neither `myApps` nor another app's names. Names grant nothing: every task is
checked again when it runs.

`CheckPages` holds every registered app's pages to its bindings and
workflows. A test of the embedded declarations and the live discovery test
both run it. The live test also holds each answer the people of its tests
receive to one home for every task and workflow, and to every kind being
the home of one of them, through `CheckHomes`. It holds each app's names in
`myApps` to the kinds and pages of its answer, less the pages that only
carried tasks decide.

## Generating reviewed forms

Campaigns audience creation and editing and Fleet machine renaming opt in
through `Binding.Form`. Both use the same compiler for the signed-in offer
and the coverage report. The binding pins the executor, the exact execute
capability and a closed object signature. Existing authorization, record
ownership, fixed versions and save handlers still apply.

For a concept-backed operation, bind the canonical concept in the same
domain as the task. The compiler resolves only the same-named fields already
bound as person inputs. It takes field order from the operation. An argument
description takes precedence over concept documentation. A required field
on either side stays required, and the smaller length bound wins. Choice
values and order must agree. A private, missing or unsupported field removes
the offer and records a gap. Adding a property never grants an edit.

Fleet has no machine concept. Its single rename intent opts into the
operation description for the review. Its name argument uses an attached
`///` comment for the field hint. Use `//` for developer-only notes.
Campaigns keeps separate effects for creating and editing because those
intents share a builtin.

Install the changed declarations and read the offer again. Embedded domains
need a node rebuild and restart. The current browser knows the reviewed
call signatures, field labels, defaults, receipts and return routes.
It draws hints for text inputs, selects and compact radio groups.
Check each new operation against its
provider before extending the set of executable tasks.

## Record-specific actions

Send a record selector only for a task that supports it. A selection belongs
to a section of the selected record. Providers inspect the current authorized
record before offering actions. A single operation can yield distinct actions
such as pause and resume. A fixed input comes from that reviewed alternative.
A previous input comes from an authorized earlier result such as the list of
accounts. Neither source is a free-text field. Discard the previous selection,
choices, revisions and pending requests when switching accounts.

## Structured actions and protected workflows

Use the `adapter` channel only with the registered provider method. An object
marked `adapter` must come from that dedicated editor. Never offer a JSON
input or construct a generic call from it. A client without the adapter
must leave the task unavailable. Fixed action, selection and revision values
come from the current offer. A required operand may vary by action.

Campaigns lists templates in the current account. Create and save share a
handler. Publish checks the stored draft, archive and restore depend on its
state, and classify offers the other purpose. Fleet separates reading settings
from editing models or limits. A single settings change accepts just its own
object. Re-read the selection after every change and discard revoked offers.

A `workflows` entry contains only an ID and title for a protected handler.
Resolve it against the client's known handlers. Never turn it into an
operation name. Check credentials, subjects, ownership, record state and
confirmation again in the handler. Context-specific requests such as
installation, subscriber links and device confirmation stay outside the
signed-in catalogue. Section changes use the server's current plan. Discovery
never performs a DNS check, reveals a protected field or submits a decision.

## Reviewing coverage

The developer report counts distinct registered operations in linked domains.
`reviewed` lists bindings that compile against the installed DSL. It does not
assert that the current user can execute them. Session and ownership offers
are separate projections. In `gaps`, audience and workflow describe the
intended route, never a permission grant or proof of a working screen.
The `through` field identifies a compiled projection and `boundary` identifies
a protected workflow or the separate context required for an operation.
For example, a sales report still requires independent business authorization.

When adding an operation, test allowed and denied paths against the handler.
If a generic task is unsuitable, record the exact domain and operation in
`review.go` with its audience, workflow and reason. Preserve dedicated flows
for secrets and identity ceremonies. An unknown operation stays hidden and
fails the live inventory check until reviewed.

## Testing

Run `make test` with the matching Engine. The live discovery, account switch, Commerce, Fleet, Campaigns,
Wholesale intake and Interface store cases use disposable databases and require the live test environment.
They check registration coverage, the kinds and pages each app offers, membership, changes to ownership, enabled
providers, selected records, store placement and revocation. The local
development pair uses an explicit Go workspace until the Engine pin advances.

## Shared navigation

`myApps` and `appForMe` return an opaque `scope` alongside each answer's
`revision`. Compare scopes across pages to discard old navigation when a
session, account, role or grant changes. A matching value grants no rights.
Read the destination and its current choices again on every traversal.

The signed-in Interface adds the directory to Home when drawing it. Saved
Home versions keep their existing identities. App pages group the offered
tasks by subject. A selected record adds only its own choices. Changes with
consequences and protected workflows get separate destinations. The shared
pages show effects and titles. Only a reviewed form or a dedicated handler can
submit a change. Each provider authorizes its own operation.

An unfamiliar app can use the same hierarchy without a new screen. To enable
a record picker, review the provider, operation, channel, current-account
arguments, output fields, identifier and cursor in
`interface/web/app/src/flow/actions.ts`. No operation is executed on the
strength of a task description. The browser history entry contains only a
random visit key and a position. Return state stays in memory and is discarded
on exit or scope change.

## Reviewed forms

The on-demand actions module builds the menu and opens a shared editor for
matched tasks. The first contracts are audience creation and editing in
Campaigns and machine renaming in Fleet. Other actions retain their existing
detail or dedicated flow. A discovery response cannot supply executable code.

The task, channel, shape, source of each argument, kind of record, choices and
receipt are checked in `interface/web/app/src/flow/contracts.ts`. Add a reviewed
projection, initial values and receipt check there for another ordinary edit.
Use a dedicated handler for secrets, credentials, acceptance or structured
inputs. The shared `editor.ts` owns field validation, review, confirmation,
recovery, comparison and return behavior. The selected record and active
account supply their own IDs. Only approved editable fields are captured.

Back keeps the draft while this signed-in directory is active. Cancel discards
it. Leaving the directory, signing out, restoring a cached document or
changing scope clears the draft. Reviewed writes use one explicit submission.
A lost response can be checked with a read. A conflict offers a fresh copy
or a new review of the person's changed fields over the current values.
On success the directory visits the affected record and announces the result.

The new forms always include `expectedVersion`. The providers compare it under
the same lock as the write. `new` is create-only. An edit uses a fingerprint of
the selected audience or machine label. The argument stays optional for
existing callers. A matching fingerprint never grants permission. The
audience save still uses the existing sequence of domain mutations, so a
failure after one mutation can require a fresh comparison.

## Observing a list

The signed-in directory creates one in-memory data manager per visit.
Only the seven reviewed record pickers in `flow/actions.ts` can reuse data.
They retain only the projected choices and next cursor. The key includes the
verified scope, app, current offer revision, operation, channel, projection
version and ordered request arguments. A local filter and local page use
the same projection. Server filters and cursors are part of the read key.
A query sends its cursor in the top-level HTTP envelope and reads it from
`result.meta.cursor`. Deployables inventory uses the reviewed `after`
argument and `next` field. Other builtin operations have no generic cursor.
Identical reads share pending work. Keep at most 16 pages and reuse a
completed read for at most 15 seconds. Recheck access around every read.
Back, Refresh, reconnect and foregrounding force a new read.

The `interfaceChanges` builtin accepts the current scope, one reviewed
list operation, an optional current page cursor and an optional previous
revision. It derives the account from the caller. On the observed page
of audiences, templates, journeys and
sender identities, it compares only the visible projection and returns a
scoped revision. With a matching revision it waits up to ten seconds. An
Engine change wakes observers to recheck the caller and compare again.
A hidden change alone cannot complete the wait. The deadline reconciles
missed changes. Never use a revision to authorize a call.

A visible directory list has one observer. Branding, Deployables, Fleet
and filters spanning provider pages refresh every 30 seconds while
visible. Hidden tabs release pending work.
Resume by checking access and reading again. A temporary network failure
marks the current list stale and retries reads with increasing delays
up to 30 seconds. An authorization refusal removes the list, including
a rejected session when renewal cannot be reached. Offline changes are never
queued. An attempted submission invalidates that app's projections even
if the response is lost. Dedicated workflows keep their own authorization,
sensitive data and refresh behavior.

## Traversing large lists

The browser shows up to eight items at once. Row numbers continue across
server batches. At a boundary, look ahead to the next matching batch before
offering Next. This avoids a blank page after a full final batch. Previous
returns to the last slice of the preceding batch. A changed filter starts
at the beginning. Filtered lookups may read multiple batches. Stop on
a repeated or invalid continuation and never keep a cursor in history.

Run `make test`, `make test-web` and `make test-live` with the paired
Engine and a Chromium executable in `BROWSER`. The live test
`TestInterfaceAcceptanceLive` runs the signed-in renderer in 390 by 844
and 1160 by 844 CSS pixel frames. It creates a disposable instance per
width, exercises 150 audience rows plus an additional write, drops
connections, revokes a grant and removes membership during a read.
The six other pickers use 103-row response fixtures per width.

## Generated websites and store reports

The signed-in directory can open the installed website interface. Commerce
and Wholesale use the same website picker. The initial bundle projects launch routes
and the field and section rules the HTTP request validator needs. The app
module reads the full model after launch and requires all three to match.
A route identifies a screen. It grants no authority.

For a dedicated builtin, `Endpoint` pins its method, verb, resource and
closed argument profile. Single-purpose reads use the installed description.
The provider narrows the available choices and supplies the current effect
for each change. Keep the installed model, section planner and discovery
tests together when adding a workflow.

* Registration uses the account handler. Saved connections and new source
  values stay out of discovery. Review and apply require fresh checks.
* Review search stays private. Merchant stages belong to the application
  list only. Decisions reference the selected row and current position.
  The merchant program requires its current revision. The confirmed
  provider form owns the exact redacted version, document and evidence
  fields. Unknown, required, secret or unredacted replacements remove
  the discovery binding. Review links remain storefront-only. Review
  follow-up, moderation and display changes retain distinct checks.
* Tracking advertises only operations the signed-in source owner can review.
  Queue, notification and repository state stay with the provider. A
  confirmation rechecks the section revision and underlying authorization.
* The store report entry point, discovery and the API resolve the same
  account, site, placement and authorized store. A person needs membership,
  account content, Deployables read, sales execute, the separate business
  reader authorization and access to the bound store. A development pin
  further limits eligible placements. Only the API opens a snapshot.
  Product keys come from the selected ranking.

The generated browser matrix exercises the installed sections against
independent offers. Local live tests exercise the real planners, API and
selected browser journeys. Keep separate evidence for the two levels.

## App directory and existing tools

A direct binding means discovery can describe a reviewed task. Some tasks
open an existing screen, others describe a protected tool. A registered
operation alone is never a reason to draw a form. When adding an app,
check the handler, capability, argument profile and exact browser projection.
Keep personal and selected-record changes separate.

* Identity uses the current person for profile changes and shows a fresh
  membership list for account switching. Drop the old view, history and
  drafts when switching. Use Identity for ownership and credential flows.
* Branding resolves the selected kit against the active account. Recheck
  the default and revision before changing it. Asset bytes stay outside
  list and detail views.
* Interface links to Your look and Screens. Pipelines lists the platform
  repositories. Website registration and queue controls must still go
  through their section checks. Email setup uses its protected operator
  tool. Never collect a delivery credential in a general form.
* Wholesale requires the currently visible account, site and bound store
  even if older settings are retained. An intake change must also satisfy
  the configuration and ownership checks. Keep decision and disclosure
  controls in their dedicated handlers.

Run `make test` and `make test-web`. With `BROWSER` set to the local Chromium
executable and disposable services available, run the focused integration cases with

```sh
LIVE_RUN='^Test(AppDiscovery|Directory|DiscoverySwitch|DiscoveryActions|WholesaleIntake|Commerce)Live$' make test-live
```

The discovery test checks the inventory against installed operations.
The directory test uses two viewport sizes and a real local session.
Review provider tests separately for the workflows that leave the directory.

## Personal display choices

The signed-in workspace applies the active view's brand, mode, density and
safe layout options to generated steps. Each step keeps its own regions.
A narrow sign-in layout can widen for lists and records. Setup before
sign-in retains its trusted defaults.

Identity owns the saved language, time zone and notification choice.
The browser uses supported locale and zone values for numbers and typed
timestamps. It preserves source units, comparison eligibility, bucket
labels and precision. A display change cannot move the reporting window.
Keep the original values for charts, actions and refresh. Only the last
valid period per screen is remembered in tab storage under the current
opaque navigation scope. Blocked storage falls back to the current visit.

## Optional usage measurement

Open **Home → Usage measurement** after the scope check succeeds. The
default is off. **Turn on for this visit** enables in-memory counts for
up to 30 minutes. **Clear counts** keeps the current opt-in. **Turn off
and erase**, page exit, reload, sign-out and a detected change of access
scope clear counts and end the opt-in. Notification choices never imply
consent.

Version 1 covers audience creation and editing, machine rename, default
brand kit and archive, personal preferences, website settings and public
release review. The closed list lives in `flow/measurement.ts`. A new DSL
operation cannot enroll itself. Keep private setup, ownership, credentials,
site access, sales and unreviewed tasks out of this pilot.

A summary counts starts, verified completions, cancellations, missing and
invalid submissions, recovery after a problem and repeated Back within a
task. Completion times are grouped under 10 seconds, from 10 to under 60,
or a minute and above. No event log, profile values, task arguments, record
identifiers, URLs or exact durations go into the totals. No measurement
is persisted, exported, used for authorization or used to rearrange work.
Review this boundary separately before any sharing or model integration.

## Optional layout comparisons

A signed-in person can open **Compare layouts** on an eligible app, choose
a goal and compare its current group order with a proposal. For a starting group,
**Use for this visit** moves one existing group to the first eligible position. **Keep
current layout**, Back and **Restore original order** keep the original
paths available. Only the current visit remembers an accepted choice. The
browser rechecks the offer when returning. Existing filters, task handlers,
confirmation steps, role checks and appearance settings retain their owners.

The API node needs `MEMQL_FLEET=on`, `MEMQL_FLEET_PREVIEW=on` and
`MEMQL_FLEET_GUIDE=on`. These are off by default. The active person needs
the app's discovery access, Interface read and execute, and Fleet inference.
The Interface reads `appForMe` through its own `interfaceAppForMe`, which
adds its offers: an app-level answer can carry a small optional guide, and
any answer can offer field explanations. Neither the initial page nor a
record read requests model work.

* Interface derives the eligible groups from the authorized tasks. The
  initial vocabulary covers Campaigns, Fleet, Branding, Identity and
  Interface. Unreviewed groups, owner settings and protected workflows
  stay pinned. No suggestion adds a task or supplies executable arguments.
* A single match uses a local rule and a fresh access check. Multiple
  matches allow an explicit `interfaceGuide` request to the person's own
  Fleet machine. For group order, only a fixed goal, candidate codes, approved group names
  and verb categories reach the model. Neither task prose, field values,
  records, identities nor measurement totals enter the question.
* For group order the model chooses one code from a closed schema. A stable sort separates
  prompt order from visible order. An opaque revision covers the session,
  account, available work, personal appearance revision and candidate sets.
  Each poll rechecks access. Unavailable, stale or invalid responses leave
  the current order intact. Back cancels the request. The deadline is 30
  seconds. The normal Fleet queue and receipt rules still apply.

### Explain and group actions

When at least two eligible subjects have recognized documentation, choose
**Explain and group actions**. The comparison shows the current heading
and order, the suggested heading, groups, explanations and display choice.
**Use for this visit** replaces any previous preview for this app. **Restore
original layout** removes it. The original links, action labels, counts,
effects, order within a group, and paths to protected work remain intact.
Inline notes extend item descriptions. A reference list uses the existing
facts component. Both respect the active display and accessibility settings.
This is limited to the app menu. It never rewrites a form or warning.

Discovery carries the Engine's effective description from an attached
`///` block or `@description` in a server-only field. Interface matches the
reviewed app, operation, subject, intent and clause in `suggest/reading.go`.
For example, either ordering of an audience list and the absence of a
declared order yield different hints. The read variant of Fleet settings
contributes only information about model assignments and limits. The
model sees normalized evidence and reviewed choices. Unrecognized
subjects remain in place. Changing a clause outside this vocabulary can
withdraw the comparison until the new meaning has been reviewed.

Fleet chooses four codes for a heading, amount of detail, grouping and
component. The server constructs the presentation. The browser attaches
it to existing eligible links. No model prose, markup, routes, action
arguments, raw declarations, user values or appearance settings cross
the inference boundary. The approved evidence is part of the offer
revision. A changed offer invalidates the suggestion. Each comparison
needs an explicit request and a current access check.

Run `make test` and `make test-web`. With a disposable database and a
Chromium executable in `BROWSER`, the following covers the signed-in
comparison with a simulated worker on phone and desktop.

```sh
LIVE_RUN='^Test(FleetMachine|Fleet|AppDiscovery|DiscoverySwitch|DiscoveryActions)Live$' make test-live
```

For an optional synthetic model comparison, first run a cloud-disabled
local runtime on loopback port 21434 with the recommended model installed.
The test uses an in-memory queue, never a physical device pairing. It
reports group positions, token counts and local inference times for two
passes. The task targets are fixed before inference. Menu position alone
cannot establish that a person completes a task faster.

```sh
MEMQL_GUIDE_MEASURE=local make test-fleet FLEET_TEST_FLAGS='-v -run ^TestLocalGuideComparison'
MEMQL_GUIDE_MEASURE=local make test-fleet FLEET_TEST_FLAGS='-v -run ^TestDocumentedMenus'
```


`TestDocumentedMenus` loads installed descriptions with sample grants for
five menus. It checks documentation drift without inference by default.
The opt-in run prints the original subjects and the validated presentation
for each pass. The live browser test checks actual authorization with
a simulated model. Neither test measures human comprehension.

### Explain fields

A permitted table, record or form offers **Explain fields** when at least
two of its fields have reviewed documentation. The table is a reviewed
record list, the record its read view and the form a reviewed create or
edit form. **Ask Fleet** requests a proposal to compare. **Use for this
visit** applies it and **Keep current page** leaves the page as it was.
**Hide explanations** restores the original. Labels, values, options,
order, validation, confirmation, drafts and saved settings stay the same.
Nothing outlasts the visit. Offers need the same switches and grants as
Compare layouts.

Discovery reads each permitted output's description and choices from the
operation's own concept, never from another concept and never for a
secret, internal, server-set or personal field. Tables and record views
use only the task's outputs, and forms use only person inputs.
`interface/suggest/fields.go` matches the whole installed description and its
choices against reviewed clauses for Campaigns audiences, templates and
sender identities. Journeys have no field documentation yet. A changed
declaration withdraws the field until its meaning is reviewed.

The model sees the view kind and the reviewed labels and evidence, never
a value. It chooses brief or detailed explanations, whether to explain
each value, and inline notes or a reference list. The server writes every
word. The browser rejects a proposal that names a field the task does not
permit or a value outside a form input's choices. It keeps only fields the
page draws: a table's row status, a record's projected facts and a form's
inputs. In a table the meaning follows the row's status in its note. On a
record an inline note is drawn after the value, never inside it, and on a
form it follows the declared hint. A reference list follows the page's
facts. A record's explanation can name a documented field the page leaves
out because its value is empty. The offer revision covers the access
scope, the answer, personal appearance, the task, the view kind and the
evidence. Polls recheck the offer, and the browser rechecks it before
showing a proposal and whenever it draws the page, a refresh included.

`TestDocumentedViews` checks the reviewed vocabulary against the installed
descriptions without inference, and `TestFieldTextFitsTheBrowserGrammar`
keeps every reviewed sentence within what the browser accepts.
`TestFleetMachineLive` reads an audience's record view and edit form
through discovery with a simulated worker. It checks their documented
fields, a poll that names another record and a record saved between
request and poll. The browser tests whose names start with `MI6 fields`
cover the three kinds, malformed proposals, stale offers and cancellation.
No test measures human comprehension.
