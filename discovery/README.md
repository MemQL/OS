# App discovery

Linked providers register semantic task bindings at startup. The package
[`reads`](reads/) serves three reads through the existing signed-in API, with
or without an interface. This requires an Engine with DSL field metadata,
scoped discovery and ownership offers.

| Builtin | Selection | Result |
| --- | --- | --- |
| `myApps` | None | Available registered apps in the active account, sorted by ID |
| `appForMe` | `app`, optionally a bare `recordId` with the supported `recordType`, `placement`, `section` and `selection` | Current tasks, safe field names and input contracts. A record type identifies the selector for more tasks. A dedicated area needs its protected handler. |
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

## Offering a task to assistants

A person can connect an assistant that works for them in one account. No task
is open to it until its app says so with `Binding.Offered`. A read names the
fields an assistant may see, says what each of them is and which of them an
answer can lack, where its rows and their record IDs are, how the next page is
asked for and how soon the answer is worth reading again. An action names the
other intents its variants can take. A mark names no assistant and grants
nothing. Adding one is a review of what is safe to show or to change in the
person's name.

An assistant knows of a field only what its `Says` tells, and passes on to its
person what it makes of that. So the sentence is for somebody who has never
seen the app. It says when the value is true, of what it is the count, which
words it can be or what its parts are, and that a time is in UTC. Where another
field makes the value false, empty or old, it names that field: a paused
machine reads as offline, and nobody should hear that it is switched off.

A task that needs a record is also described before any record is named, from
the mark alone. Such a binding's `Effect` promises no more than the mark shows.

`Register` stops the program at start when an offer cannot be kept. It names
the app, the task and the reason:

* The task needs a confirmation, a reviewed form or a dedicated editor, holds
  private fields, or runs on a channel other than `builtin`.
* The offer is neither a read nor an action, or it is both.
* A read names no fields, says that an answer can lack one it does not name,
  has rows without a key, or has only one of the next page's marker and the
  input that takes it.
* A read names a field twice, or does not say what it is in one sentence of at
  most 160 characters.
* The input that takes the next page's marker does not come from the cursor.
* An input comes from anywhere but the account, the record, the cursor, a
  fixed value or the person.
* Another task of the same operation is not offered. A provider knows its
  method and not the task that was called.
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
that `Optional` names each field the handler can leave out. An assistant is
told `null` for one of those. Any other that is missing is a failure. Test also
that a field is what its sentence says. `offeredtest.Says` holds the sentence
to the words that tell what the test shows, and `offeredtest.Words` has every
word that a field of the DSL can be.

Nor can it see what an action's handler does. Test in the app that these hold:

* It refuses before it changes anything, or takes back what it did. An
  assistant is told that what was refused changed nothing, and the person's
  record of work says so.
* It refuses with an error. An answer without one counts as done.
* The change bears being made twice, or the handler notices the second time. An
  assistant may try again after a failure that changed something.

A provider admits an assistant only through `Admit`. The handler calls it
first, with its provider and method names, and gets the person the call is
for. A signed-in person passes as before. An assistant passes only when the
one app of that provider offers what runs the method. `Marks` is a list for
showing tasks, and never a reason to let a call in. The account of the
session, the person's role and the handler's own checks still follow.
`auth.RequirePersonSession` keeps a handler closed to every assistant, and to a
personal access token or a service account as well. Deploying and publishing
stay open to those, so their handlers ask `auth.AssistantSession` first and
refuse when it answers yes. A handler that asks none of the three cannot tell
an assistant from the person.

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

A step that no operation takes names the path of its page on the sign-in node
instead. The Engine is asked nothing then, and `Check` alone says whom the step
is for.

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

## Cluster

Cluster is about the instance itself, and says one thing: where replacing its
master key stands. The operation and the right to it are the Engine's, so the
app is an entry here, as Identity is, and has no package of its own.

It is for an owner, in the instance's own account. The Engine gives the right to
the owner's role alone, and its handler asks for that role as well: a role that
an instance made and gave the right is told nothing. The app's `Check` asks for
the role too, so nobody is shown an app that refuses them.
`discovery/cluster_test.go` compares the two for people of each role. An owner
who has no place in that account any more is answered and still not shown the
app. The page is there for them.

An owner's assistant is told how things stand, what to do next and the address of
the page. It is told by name what is in the way: tables, and nodes that do not
hold both keys. It is never told the mark of a key, nor which credentials and
records stood under the old one. The page tells the owner what they need of that.

The Engine's handler does not call `Admit`. It does not have to: the door runs
the offered read and no other operation of this app, and an assistant's token
opens nothing but the door.

Nothing here starts a replacement. An owner does, on the sign-in node's page
`/master-key`, with their passkey. The entry `cluster.replaceMasterKey` has no
operation. It is there so that a client, and an assistant by its title, can say
that this is the owner's to do.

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

`tests/live/master_key_live_test.go` compares what Cluster tells an owner's
assistant with what the page says. It gives an instance of four nodes a new
master key while its apps are used, and looks through everything that is stored
for what the old key still opens. When an app begins to seal something, use it in
`tests/live/sealing_apps_live_test.go` too. The test takes some minutes:
`make test-live LIVE_RUN='^TestMasterKeyLive$'`.

## Shared navigation

`myApps` and `appForMe` return an opaque `scope` alongside each answer's
`revision`. Compare scopes across pages to discard old navigation when a
session, account, role or grant changes. A matching value grants no rights.
Read the destination and its current choices again on every traversal.

## Reviewed forms

The reviewed forms always include `expectedVersion`. The providers compare it under
the same lock as the write. `new` is create-only. An edit uses a fingerprint of
the selected audience or machine label. The argument stays optional for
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
* Tracking advertises only operations the signed-in source owner can review.
  Queue, notification and repository state stay with the provider. A
  confirmation rechecks the section revision and underlying authorization.
* The store report entry point, discovery and the API resolve the same
  account, site, placement and authorized store. A person needs membership,
  account content, Deployables read, sales execute, the separate business
  reader authorization and access to the bound store. A development pin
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
