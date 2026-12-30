# App discovery

Linked providers register semantic task bindings at startup. The package
[`reads`](reads/) serves four reads through the existing signed-in API, with
or without an interface. This requires an Engine with DSL field metadata,
scoped discovery and ownership offers.

| Builtin | Selection | Result |
| --- | --- | --- |
| `myApps` | None | Available registered apps in the active account, sorted by ID |
| `appForMe` | `app`, optionally a bare `recordId` with the supported `recordType`, `placement`, `section` and `selection` | Current tasks, safe field names and input contracts. A record type identifies the selector for more tasks. A dedicated area needs its protected handler. |
| `appDiscoveryGaps` | None | Bound operation names plus exclusions, intended audiences and related workflows for primary-account developers or owners with construct creation authority and Interface execution access |

The fourth, `instanceApps`, is for the Owner and Managers: which apps by
license the instance has, what changes next and on which day, and how the last
fetch of the license went. The catalogue has it as the app Settings.

The Owner also gets the records of an app by license as a file, from
`discovery/ownersfile`, with a passkey touched just now. What is in it each
app says in its `exporting.go`: a new kind, field, table or column needs a line
there, and a gate in `node/` names the one that has none. An object in a
record is written without what `exporting.Hidden` names, and `contents.json` says
what that was. The route takes the session from the `Authorization` header alone,
and the log says that a download began and how it ended.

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

## Offering a task to assistants

A person can connect an assistant that works for them in one account. No task
is open to it until its app says so with `Binding.Offered`. A read names the
fields an assistant may see and says what each of them is, where its rows and
their record IDs are, how the next page is asked for and how soon the answer is
worth reading again. The first page of a list can also say that it is cut
(`SaysCut`), for readers that ask for no other. An action names the other
intents its variants can take. A mark names no assistant and grants nothing.
Adding one is a review of what is safe to show or to change in the person's
name.

An assistant knows of a field only what its `Says` tells, and passes on to its
person what it makes of that. So the sentence is for somebody who has never
seen the app. It says when the value is true, of what it is the count, which
words it can be or what its parts are, and that a time is in UTC. Where another
field makes the value false, empty or old, it names that field: a paused
machine reads as offline, and nobody should hear that it is switched off.

A task that needs a record is also described before any record is named, from
the mark alone. Such a binding's `Effect` promises no more than the mark shows.

What gives somebody access, or cannot be undone, is offered with a touch: the
person approves each such change with their passkey, on a page of the
instance's own, before the door makes it. `OfferedAction.Touch` names the
builtin that says what they approve. The door runs it as the person, with the
arguments of the change itself, so its handler has these to keep:

* It takes every input of the task's operation, by the same name and of the same
  type, and needs no other.
* It asks what the change asks, and refuses what that would refuse. It changes
  nothing.
* It answers one record. `says` is one or two sentences of at most 300
  characters: who gets what, or what is gone afterwards. `details` is a list of
  at most 60 lines of at most 120 characters. The door cuts nothing, because
  what is cut could be what matters: it fails when they are longer. So the
  handler shortens a name that somebody chose, and puts it in quotation marks so
  that it reads as one. `Quoted` does both, by one rule for every app, and the
  name of a group is shown whole (`LongestGroup`).
* It says `AddressNotShown` where the change is for one person and the Engine
  marks them with `addressNotShown`: they came in by a link, and it could be
  somebody else. Where the mark is missing nothing is known, so the words never
  say that an address is confirmed. No read shows the mark, so an assistant
  learns of it here alone, when it asks for the change.
* It names each value that came from the person or their assistant, taken from
  the value itself, and says what one that was left out comes to, such as "for
  good" where no end was given. A value that it leaves out is approved by
  somebody who never read it, and the door cannot see that. So the app's own
  test sends other values and reads other words.
* The names in it are the ones that the change will act on. The person reads
  nothing else before they touch.
* It holds nothing that a read would not show the assistant. The assistant
  gets the same words, before the person has seen them.
* It holds nothing that changes by itself, such as "seen 2 minutes ago" or a
  list in no fixed order. The door asks for the words again before it makes the
  change, and when they read differently nothing is changed and the person has
  to be asked again.

`Admit` lets an assistant in for that builtin as it does for a task without a
touch. For the change itself it does so only when the call runs with an
approval, which the door gives it once the person has approved
(`auth.AssistantCaller.Approval`). A test that calls the change's handler as an
assistant sets one.

A test of the node program (`assistantdoor.CheckInputs`) holds the builtin to
taking those inputs, and to an executor of its own: with that of a task or of a
protected workflow's operation, it would make a change before anybody has
approved one.

`Register` stops the program at start when an offer cannot be kept. It names
the app, the task and the reason:

* The task needs a confirmation and is not offered as an action with a touch, or
  it needs a reviewed form or a dedicated editor, holds private fields, or runs
  on a channel other than `builtin`.
* A touch is worded by an operation that is a task itself. It runs before the
  person has approved anything.
* Two tasks of one operation have different touches, or only one of them has
  one. They take the same inputs, so the other would be the way round it.
* The offer is neither a read nor an action, or it is both.
* A read names no fields, has rows without a key, or has only one of the next
  page's marker and the input that takes it.
* A read names a field twice, or does not say what it is in one sentence of at
  most 160 characters.
* The input that takes the next page's marker does not come from the cursor.
* An input comes from anywhere but the account, the record, the cursor, a
  fixed value or the person.
* Another task of the same operation is not offered. A provider knows its
  method and not the task that was called.
* A refusal of the app's own has no code, or one that another has, comes to
  anything but `NeedsPerson`, `TryAgain`, `WrongInput` or `NotPossible`, or does not
  say why in one sentence of at most 160 characters. `NeedsPerson` is for what the
  person can do on a screen that is there.
* An intent of one operation is offered twice. An assistant names a task by the
  two, and would get the one that stands first.
* The app is in the identity domain.
* The task needs a record and has no `Effect`, or an action names another
  intent without one.

Registration cannot see a definition. A node where assistants can connect does
not start with a mark whose operation the Engine would not run for them, such
as one that is misspelled, server-only or disabled. The error names it.
`node/marks_test.go` asks the Engine the same about every app's marks. It also
asks the door about each input that a person or an assistant gives: whether the
door can hold a value to what the operation declares, its type and every rule.
If it cannot, the test names the task and the input. A node starts all the same,
and each call that gives that input fails.

Registration cannot see an answer. Test in the app that the rows, the key,
the fields and the next page a mark names are in what the handler returns, and
that a field is what its sentence says. `offeredtest.Says` holds the sentence
to the words that tell what the test shows, and `offeredtest.Words` has every
word that a field of the DSL can be.

Nor can it see what an action's handler does. Test in the app that these hold:

* It refuses before it changes anything, or takes back what it did. An
  assistant is told that what was refused changed nothing, and the person's
  record of work says so.
* It refuses with an error. An answer without one counts as done. When the reason
  is one that the person has to know, it refuses with a `memql.BuiltinRefusal`, and
  `OfferedAction.Refusals` has a sentence for its code: that they can do it
  themselves, signed in, that it can be asked for again shortly or with something
  else, or that it cannot be done here. The words of a touch refuse by the same codes,
  so that the person hears why before they touch anything.
* The change bears being made twice, or the handler notices the second time. An
  assistant may try again after a failure that changed something.

A provider admits an assistant only through `Admit`. The handler calls it
first, with its provider and method names, and gets the person the call is
for. A signed-in person passes as before. An assistant passes only when the
one app of that provider offers what runs the method, and for a change with a
touch only when the call runs with an approval. `Marks` is a list for
showing tasks, and never a reason to let a call in. The account of the
session, the person's role and the handler's own checks still follow.
`auth.RequirePersonSession` keeps a handler closed to every assistant, and to a
personal access token or a service account as well. Deploying and publishing
stay open to those, so their handlers ask `auth.AssistantSession` first and
refuse when it answers yes. A handler that asks none of the three cannot tell
an assistant from the person.

## Generating reviewed forms

Campaigns audience creation and editing opt in through `Binding.Form`. The
signed-in offer and the coverage report use the same compiler. The binding pins the executor, the exact execute
capability and a closed object signature. Existing authorization, record
ownership, fixed versions and save handlers still apply.

For a concept-backed operation, bind the canonical concept in the same
domain as the task. The compiler resolves only the same-named fields already
bound as person inputs. It takes field order from the operation. An argument
description takes precedence over concept documentation. A required field
on either side stays required, and the smaller length bound wins. Choice
values and order must agree. A private, missing or unsupported field removes
the offer and records a gap. Adding a property never grants an edit.

An operation without a concept and with a single intent can opt into its own
description for the review, with `UseDescription`. An attached `///` comment
of an argument is the field hint. Use `//` for developer-only notes.
Campaigns keeps separate effects for creating and editing because those
intents share a builtin.

Install the changed declarations and read the offer again. Embedded domains
need a node rebuild and restart. Check each new operation against its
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

An entry's `Check` says whom it is for, and the Engine is asked about every
operation it names. In Identity the two say the same for the roles that every
instance starts with. A role that an instance made for itself can hold one right
without another, and an entry is shown to it only where both agree. What is a
person's own is shown in every account they are in, and what is the instance's
only in its own account.

An invitation, and the approval of an access request, bring somebody into an
account. Whoever sends one has to be among the managers of that account. For an
invitation into a client's account that is enough, whatever their role in the
instance is. The instance's own account also asks for a role that may admit
people and ranks above a viewer's, the least it gives. There, a role that the
instance made for itself can count as a viewer's, whatever its rank is. So
`admission` and `invitations` ask each account of the person's the question that
the Engine asks before it sends an invitation. Both are shown only to somebody
whose role may read the lists that go with them.

`discovery/identity_test.go` calls each operation as such people do, sends the
messages that go with a list, and names the entry and the person where the
catalogue shows something else than what runs. If one step is for fewer people
than the rest, give it an entry of its own. A ceremony is shown to every
signed-in person, because the server runs its operation for a message or a page
of theirs.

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
for secrets and identity ceremonies. An unknown operation stays hidden, and
`make test` and the live inventory check fail until it is reviewed.

An operation that Branding, Identity, Wholesale, Pipelines or Email comes to
offer directly also goes into `directoryOps` in
`tests/live/discovery_live_test.go`, once its destination in the browser is
reviewed. Only the live check looks at that list.

## Testing

Run `make test` with the matching Engine. The live discovery, account switch,
Commerce, Fleet, Campaigns and Wholesale intake cases use disposable databases
and require the live test environment.
They check registration coverage, membership, changes to ownership, enabled
providers, selected records, store placement and revocation.

## Shared navigation

`myApps` and `appForMe` return an opaque `scope` alongside each answer's
`revision`. Compare scopes across pages to discard old navigation when a
session, account, role or grant changes. A matching value grants no rights.
Read the destination and its current choices again on every traversal.

## Reviewed forms

The reviewed forms always include `expectedVersion`. The providers compare it under
the same lock as the write. `new` is create-only. An edit uses a fingerprint of
the selected audience. The argument stays optional for
existing callers. A matching fingerprint never grants permission. The
audience save still uses the existing sequence of domain mutations, so a
failure after one mutation can require a fresh comparison.

## Websites and store reports

For a dedicated builtin, `Endpoint` pins its method, verb, resource and
closed argument profile. A read with one purpose uses the installed
description, unless its binding has an `Effect` of its own. The provider narrows the available choices and supplies the current effect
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
* Tracking advertises only operations the signed-in person can review.
  Queue, notification and repository state stay with the provider. A
  confirmation rechecks the section revision and underlying authorization.
* The store report entry point, discovery and the API resolve the same
  account, site, placement and authorized store. A person needs membership,
  account content, Deployables read, sales execute, the separate business
  reader authorization, which the Instance Owner has without a list, and
  access to the bound store. A development pin
  further limits eligible placements. Only the API opens a snapshot.
  Product keys come from the selected ranking.

## Existing tools

A direct binding means discovery can describe a reviewed task. A registered
operation alone is never a reason to draw a form. When adding an app,
check the handler, capability and argument profile.
Keep personal and selected-record changes separate.

* Identity uses the current person for profile changes and shows a fresh
  membership list for account switching. Use Identity for ownership and
  credential flows.
* Branding resolves the selected kit against the active account. Recheck
  the default and revision before changing it. Asset bytes stay outside
  list and detail views.
* Pipelines lists the platform repositories. Website registration and queue controls must still go
  through their section checks. Email setup uses its protected operator
  tool. Never collect a delivery credential in a general form.
* Wholesale requires the currently visible account, site and bound store
  even if older settings are retained. An intake change must also satisfy
  the configuration and ownership checks. Keep decision and disclosure
  controls in their dedicated handlers.

Run `make test`. With disposable services available, run the focused integration cases with

```sh
LIVE_RUN='^Test(AppDiscovery|IdentitySteps|DiscoverySwitch|DiscoveryActions|WholesaleIntake|Commerce)Live$' make test-live
```

The discovery test checks the inventory against installed operations. The
identity test takes every step of Identity's entries as a person of each role.

## Descriptions

Discovery carries the Engine's effective description from an attached
`///` block or `@description` in a server-only field.

Discovery reads each permitted output's description and choices from the
operation's own concept, never from another concept and never for a
secret, internal, server-set or personal field.
