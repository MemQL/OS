# The door for assistants

The one address of an instance that an outside assistant's program calls, in
the Model Context Protocol, for a person who approved it. An instance's own
address is, for example, `https://api.example.test/mcp`.

It is off unless the instance sets a door address
(`MEMQL_ASSISTANT_DOOR_URL` on the API node). The node program links this
package, and a node with no door mounts nothing.

The Engine checks the token and says who is calling before a request gets here,
and its `app/ASSISTANT_DOOR.md` says what a door may rely on. This package
answers. It has no power of its own: it runs calls as the person the assistant
works for. Beyond that it reads what Branding shows anyone of the kits a
company chose, writes in Work each action it is asked for, and asks the person
to approve with their passkey what an app marked so. Of its tools only
`run_action` changes anything.

## The note

The server's instructions (`note.go`) are what an assistant reads first: how to
find things, how to read, how to change something, what each refusal means, and
last how to build a page on these tools. Some clients keep only the first 2,048
characters, so the note is no longer than that, and what guards the person
stands before what helps with a page. A client gets it from `initialize` or
from `server/discover`. It names no assistant and no company.

Every time in an answer is in UTC, and the door does not know where the person
is. So the note has the assistant say times in the person's local time, or how
long ago something was, counted from the answer's `readAt`.

## The tools

| Tool | Takes | Answers |
|---|---|---|
| `list_apps` | nothing | The person's and the account's names, the assistant's label, and the person's apps, each with whether anything in it is open to assistants. |
| `describe_app` | `app`, and optionally `record` and `recordType` | The app's reads and actions that are open to assistants, with what each value of a read is, and by title alone what is not. |
| `read_data` | `app` and `task`, and optionally `inputs`, `record`, `recordType`, `after` and `revision` | The rows of one of the app's offered reads (see Reading). |
| `run_action` | `app`, `task`, `request` and `surface`, and optionally `inputs`, `record`, `recordType`, `goal`, `run`, `revision` and `approval` | That the change was made, where it is on record, and which reads to ask again (see Changing something), or what the person has to approve first (see What a person approves). |
| `get_brand` | nothing | The company's name, colours and marks, for pages an assistant builds. |

What the first two answer comes from the person's own catalogue (`myApps` and
`appForMe`), read at each call, and from what the apps marked. A task is open
when a mark names its operation and its intent. Each has a `revision`, which
changes when the task or its mark does. An action's `changes` names the offered
reads of its own app that it affects: a task's name alone says nothing of
another app. An action with `"touch": true` is one the person approves first.

A read's `fields` are the values it answers, each with a sentence of its app's:

```json
{"name": "paused", "says": "Whether its owner paused it here: it gets no work until they resume it; a pause made on the machine itself shows as online false."}
```

An assistant has nothing else from which to tell its person what a value means,
or why it is false or empty. `discovery/README.md` says what belongs in the
sentence. The sentences are part of the mark, so new words make a new
`revision`.

A task that needs a record is in the catalogue only once a record is named.
Without one it is told from its mark, with no inputs and no revision. With one,
the answer has the tasks the person may run now. `record` is at most 128 bytes,
and `recordType` is the app's own when none is given.

`describe_app` refuses an app, a record and a type of record as the table below
does. An answer holds what the apps declare and nothing anybody keeps in them,
so it stays at a few thousand bytes. No app's may reach 8,000.

The Engine writes the text of every call, from an operation's name and its
arguments. The door names the operations once, when the node starts: its own
reads of what a person has, and those the apps marked for assistants. Nothing
else can be called, whatever an assistant sends. A name the Engine would not
run for an assistant, such as one that is not loaded or is disabled, keeps the
node from starting, and the error says which it is.

`get_brand` reads the person's catalogue first, so that someone who is no
longer in the account is refused, and then asks Branding for the kits the
company chose: those of the account the connection works in, and never another
account's, the instance's primary account included. It answers the first:
`name`, `light`, `dark` and the marks `mark`, `markLight` and `markDark` that
it has, each as `mediaType` and `data` in base64. A mark is somebody's upload,
handed on as data: a page shows it in an `<img>` and never puts it in as
markup. A mark that would take the answer to 100,000 bytes is named in
`leftOut`.

The built-in kits are nobody's brand. When the account chose no kit, or the
instance has no Branding, the answer is the account's name alone. An answer of
Branding's without a list of kits, or a first kit without a name, is a failure.

## From a task's name to its call

`offer.go` turns a task's name, as `describe_app` gives it, into the one call
it stands for. `read_data` and `run_action` both go that way.

The task is looked up in the person's own catalogue as it is at that moment.
The first of these that is true decides:

| What is true | Answer |
|---|---|
| Nobody registered the app. | `not_offered` |
| The `record` or `recordType` is wrong whoever sends it, such as one that is too long, or a record for an app that has none. | `invalid_input`, with its name |
| The app is not the person's, whatever was asked for in it. | `not_allowed` |
| The app takes no such record or type. | `invalid_input`, with the name of each that was sent |
| The task is open, needs a record, and none was sent. | `invalid_input`, with `record` |
| The person has the task, and has to confirm it, and its app has them do that signed in. | `needs_confirmation` |
| The person has the task and approves it with a touch, and nobody can be asked for one here. | `not_allowed`, "This is not possible here just now." |
| The person has the task, and its app did not open it. | `not_offered` |
| The person does not have the task, and its app opened nothing of that operation, or there is no such operation. | `not_offered` |
| The person has the operation in another form, as when the machine has been paused since. | `stale_offer` |
| The person does not have the task, or not for that record. | `not_allowed` |
| A `revision` was sent, and the task has another one now. | `stale_offer` |
| It is an action, asked of `read_data`, or a read, asked of `run_action`. | `invalid_input`, with `task` |
| An `approval` was sent, and the action needs none. | `invalid_input`, with `approval` |

A task is an operation and its form, as `fleetPause.resume` is. A form that an
open operation never had is answered as one the person does not have.

So a refusal says nothing of what the person cannot see: a record that is
somebody else's is answered as one that is not there, and in an app that is not
theirs no task, record or revision is told from another.

Each input of the call is filled from the source its app declared: the account
from the connection, a fixed value from the catalogue, the record and the
marker of the next page from what was sent as `record` and `after`, and the
rest from what the assistant sent. A value sent for an input the door fills is
refused, even the same one.

What was sent has to be of the declared type and within the declared rules. It
is also refused when it would arrive as something else, such as a number with
more digits than a call can carry. A declaration the door cannot hold a value
to, such as a pattern that does not compile or a length for a number, is a
failure: nothing passes unchecked.

What the Engine says of a call becomes one of the answers below in one place,
`refusalOf`, for every tool:

| What the Engine says | Answer |
|---|---|
| 400: the call is wrong as it was given. | `invalid_input` |
| 403: the person may not do this, or is no longer in the account. | `not_allowed` |
| 403 `person_session_required`: only the person may, signed in. | `needs_confirmation` |
| 400 `not_licensed`: the instance does not have the app. | `not_allowed`, "This instance does not have this app. The Owner or a Manager can say more." If the instance has had it, that nothing was deleted as well. |
| 503: the call did not run. | `try_again` |
| Anything else, an operation it does not know, or a call it did not send. | a failure |

A 400 for one of the door's own reads is a failure as well, unless a record was
sent: the rest of its arguments are the door's.

An app can refuse a change, or to word it for a touch, by a code of its own. The
task's mark can say what that comes to, `needs_confirmation`, `try_again`,
`invalid_input` or `not_allowed`, and why (`OfferedAction.Refusals`).
`refusalOfAction` then answers that, with the app's sentence as the message. It asks
for a 400 or a 403 as well: with any other status the change may have been made.

## Reading

`read_data` (`read.go`) takes a task's name as `describe_app` gives it under
`reads`. The call is sent once, and its one row is the answer:

```json
{"rows": [{"id": "m1", "fields": {"name": "studio", "online": true}}],
 "next": "c2", "readAt": "2026-01-02T03:04:05Z", "readAgainSeconds": 30}
```

A provider answers an assistant as it answers the person, so the door alone
keeps the rest back: `fields` holds the values the task's mark names, and no
other. One that is an object or a list is shown whole. A time that was never
set, the first moment of the year one, is `null` wherever it stands; it is
known by its text alone, so a name written like it is `null` too.

For a list, each row's `id` is found where the mark says and read as the
generated screens read it, without the name of its kind, so that it can be
sent back as `record`. For one record, `id` is the record asked about.

`next` is there when another page is, and goes back as `after`. `readAt` is
when the door had the answer, and `readAgainSeconds` how soon it is worth
asking again.

An answer stays under 100,000 bytes. One that would not ends before the first
row that does not fit, says `"cut": true` and has no `next`. A single record
that is too large is no row at all.

A list can also say `"cut": true` beside the `next` of its first page
(`OfferedRead.SaysCut`). So whoever asks for no other page is told that there is
more, and whoever does goes by what the last page says.

An answer that is not what the mark says, such as one without the list, a row's
id or a marked field, is a failure, never a shorter list.

Each app with an offered read keeps what its provider answers in
`testdata/assistant/<operation>.json`, which its own tests hold to the
provider. The door's tests run every marked read over it, so a new mark needs
its file.

## Changing something

`run_action` (`act.go`) carries out one action, named as `describe_app` gives
it under `actions`:

```json
{"app": "fleet", "task": "fleetPause.pause", "record": "m1", "request": "Pause the studio machine.", "surface": "chat"}
```

`request` is what the person asked for, as the assistant passed it on, or what
the button of a page says, in at most 2,000 characters. `surface` is `chat` or `page`.
Whom the change is for, in which account and through which assistant is the
connection's to say, and no input can.

What cannot be right, whoever sends it, is `invalid_input` with its name before
anything is read or written: an `app` or a `task` that is no name, a `record`
or an `approval` that is too long or has a space or a control character in it,
a `request` that is blank, too long or has a NUL in it, and any other `surface`.
Then, in this order:

1. The task is looked up and its call filled in, as above.
2. A step is written in Work (`work/README.md`), as `running`. If it cannot be,
   nothing runs, and the log says why. What was refused is told as that, without
   `work`. Anything else is `try_again`, with a message that says that nothing
   was changed.
3. The call is made, once.
4. The step is closed with what became of it.

| What became of it | The step | The answer |
|---|---|---|
| It was done, also when the Engine then could not send the action's own answer, which was too large. | `done` | `done`, `work` with the ids of its goal, run and step, and in `changed` what `describe_app` gives as its `changes` |
| It was refused, by the door or by the Engine. Nothing was changed. | `refused`, with the code | The refusal, with `work` |
| It failed, or its time was up. Something may have been changed. | `failed`, with the reference | The failure, with the same reference |

A refusal in the lookup is on record as well, also when there is no such app or
task. A failure in it is not: nothing was refused, and nothing ran.

Work keeps the person, the account and the assistant of the connection, the
names of the app and the task, the record's id and the request. It is never
given the inputs, nor what the action answered.

Once the step is written, nothing depends on the caller. When somebody presses
a button and closes the page, the change goes through and its record says so.
If the record cannot be closed completely, the answer still says what became of
the action. The step may then stay `running`, and the log names it under a
reference.

After a failure the note has an assistant read again before it tries once more.
What that and a refusal ask of the handler of an offered action is in
`discovery/README.md`.

A conversation carries on with its goal and run by sending their ids back with
the same `request`; other words are another request and a goal of their own, and
so is each press on a page. A node with a door does not start without Work: it
would offer actions and keep no record of them.

## What a person approves

An app marks an action with a `Touch` when it gives somebody access or cannot
be undone (`discovery/README.md`). Such an action takes two calls of
`run_action`, and `approval.go` is what is between them.

The first call changes nothing. Its answer is what the person is asked:

```json
{"done": false, "approval": {"id": "…", "says": "Lend “studio” to Sam", "details": ["Sam can run work on it."],
 "url": "https://identity.example.test/approve?request=…", "expires": "2026-01-02T03:14:05Z"}}
```

`says` and `details` come from the app: the builtin that the mark names is run
as the person, with the arguments of the call itself. The assistant has no say
in them but by the inputs it sent. When that builtin refuses, the call is
refused so and nobody is asked. The person reads the same words at `url`, a page
of the sign-in node, and approves there with their passkey, or declines. The
Engine keeps the request to the person, the account and the connection that
asked (its `app/ASSISTANT_DOOR.md`).

The words may hold names that people chose. The assistant is told them as the
page shows them: as text on one line each, without control characters and the
marks that turn the direction of writing, and without empty lines. Words that
are longer than a person is given to read, 300 characters and four lines of 120,
are a failure. They are never cut, because what is cut could be what matters.

The second call has the same inputs, and the `id` as `approval`. It waits up to
20 seconds for the person, looking once a second:

| What became of the request | Answer |
|---|---|
| The person approved it. | That of any action |
| Nobody has answered yet. | `waiting` |
| The person declined it. | `declined` |
| It is over, was used, or was made for something else or by another connection. | `approval_ended` |
| It could not be read when the call looked last. | `try_again` |

While the Engine cannot read a request, or what the person may do, it gives no approval
out and uses none up. So the call goes on looking, and makes the change when a later look
finds the approval. When the last look fails too, the same call can be sent again. Why is
on the node's log.

What holds the two calls together is a digest of the call as it would run and
of what the person read: the person, the account, the app, the task and its
revision, the record, every argument, `says` and `details`. The second call is
put together from the inputs that came with it, and the app is asked for the
words again. Nothing is kept of the first call. So an approval for one record
or one input runs no other. Nor does it run the same call once that would do
something else, as when people have joined the group that was empty.

An approval gives no right. Once it is there the task is looked up again and
the app is asked for its words once more. At another revision the call is
`stale_offer`. In other words it is `approval_ended`, with a message that says
that what would happen has changed. Then it goes the way of any action: a step
in Work, the call, and the end of the step. An approval is used up when it is
found. When the lookup, the words, the step or the call then fails, the person
is asked again. So what is `try_again` elsewhere is `approval_ended` there: the
same call could only hear that its approval has ended.

The change, and nothing else, runs with the approval (`Approvals.With`): not the
lookup, not the words, and no action without a touch. Its handler lets no
assistant in without one (`discovery.Admit`). So a mistake in this package that
forgets to ask the person opens no such change.

The change goes on when the caller has gone, and the answer is lost then. The
same call sent again is `approval_ended`, so its message and the description of
`run_action` say to read before asking for the change again. It is that too
when the app refuses to word the change for its inputs: it took the same ones
when the person was asked, so what they ask for is most likely made already.

What has changed before the approval is found leaves it where it is. The
Engine says only that it is for no such call, so the answer is `approval_ended`
with the message of every other one.

Asking leaves nothing in Work, and nor does `waiting` or a request that could not be
read: nothing was done and nothing refused. `declined`, `approval_ended` and a refusal of the app's words
are on record as refused steps.

A node on which nobody can be asked starts all the same, with a line at WARN
when an app has such an action. `describe_app` then lists it under
`notOffered`, as "not possible here just now", and `run_action` answers
`not_allowed` in those words. It does not say that the person can do it signed in,
because an app need not have a screen for it.

## How it answers

The door keeps no session and streams nothing. Each request is a `POST`, read
whole and answered by itself, by a server built for that request and its
caller. A request is at most 1 MiB, and an answer may take up to four minutes.
A call of a tool has less (see Limits).

The door takes one message in each request: a JSON array is refused.

An error of the protocol keeps its HTTP status and JSON-RPC code, and says one
fixed sentence for it, never what was sent or why. A client that names a
protocol version newer than any the door knows is also told those it knows. The
door's own trouble, such as a body that did not arrive in time, has a
reference.

The log gets no more of what was sent than the answer does: the status, the
code and the kind of a mistake of the sender's, and for the door's own trouble
the reference and a cause in words made here.

Every tool is made by `newTool`, so that all it does, reading its inputs
included, happens where its answer is written.

A tool answers with one text block holding one JSON object with exactly one of
three keys:

```json
{"value": {}}
{"refused": {"code": "not_allowed", "message": "Your role or this record does not allow this."}}
{"error": {"message": "Something went wrong. Contact an administrator with this reference.", "error_id": "ERR-…"}}
```

The second and third mark the result as an error.

| Code | Message | Also |
|---|---|---|
| `not_offered` | This is not open to assistants. | |
| `not_allowed` | Your role or this record does not allow this. | |
| `invalid_input` | Some of what was sent is missing or wrong. | `inputs`: the names, never the values |
| `stale_offer` | This changed since it was last described. | |
| `needs_confirmation` | This needs you, signed in. | |
| `try_again` | This cannot be done just now. Try again shortly. | `retryAfterSeconds` |
| `waiting` | This waits for you to approve it with your passkey. Ask again to see whether you have. | `retryAfterSeconds`, when the call could not wait |
| `declined` | You declined this, and nothing was changed. | |
| `approval_ended` | This approval cannot be used, or not any longer. It may have been used already, or what would happen has changed: read again before you ask for the change again. | |

The message of `needs_confirmation`, `try_again`, `invalid_input` and `not_allowed` can
be a sentence of the app's own, which the task's mark holds (see From a task's name to its call).

A failure gives the fixed message and a reference, and nothing about what went
wrong. The reference is on the line of the node's log that records it.

## Limits

One person through one assistant may make 240 calls a minute, with 60 at once,
over all tools. `run_action` has its own limit besides: 30 a minute, with 10 at
once. Each replica of the API node counts for itself, in memory. A call over
the limit is answered `try_again` with `retryAfterSeconds`, and nothing of it
is read or run. The log gets one line at INFO when a stretch of refusals
begins.

The limit is asked for calls of tools. The handshake and `tools/list` are not
counted.

Three calls of one caller may be waiting for the person's approval at the same
time. One more looks once and answers `waiting`, with ten seconds as
`retryAfterSeconds`. The limit of 30 a minute counts each call as it comes in, so
a call that waits takes one like any other, however long it waits. It holds its
connection and asks the Engine once a second. It ends when the caller has gone,
and keeps 20 of its 45 seconds for the change.

A call of a tool lasts at most 45 seconds, on the context of the tool and of
the calls it runs. A tool that has its answer all the same gives it, however
late. One that only reads, and is refused or fails after that time, answers
`try_again`, and a line of the log says what it came to. An action that fails
after it is told as failed, because it may have been carried out, and its step
has ten seconds more to be closed in. One that was refused, however late,
changed nothing and is told as refused.

Both together stay below a minute. A web entry in front of an instance commonly
ends an answer of which no byte has come for that long, and the assistant would
get the entry's bare 504 in the place of the door's words. An entry that waits
for less than a minute has to be given more.

## Tests

`tests/live/assistant_door_live_test.go` connects an assistant on running nodes
and holds what every tool that reads answers to what its person has.
`tests/live/assistant_action_live_test.go` has a machine paused and resumed, and
holds Work to what was asked for and what became of it.
`tests/live/assistant_approval_live_test.go` has a person approve an action with
their passkey, decline one, and approve one that is then not what runs. Run them
with `make test-live LIVE_RUN='^TestAssistant(Door|Action|Approval)Live$'`.

`make test` runs the others with the rest of the repository. In this folder
`door_test.go` covers the protocol, `outgoing_test.go` what an error says,
`tool_test.go` a tool's inputs, `answer_test.go` the three answers,
`call_test.go` what can be called, `describe_test.go` the two tools that say
what there is, `identity_test.go` what they say of Identity, `offer_test.go`
the way from a task's name to its call, `read_test.go` reading, `act_test.go`
changing something and the record of it, `approval_test.go` what a person
approves first, `note_test.go` the note, `brand_test.go` the brand and
`limits_test.go` the limits and the deadline.
`tests/repo/assistantdoor_boundary_test.go` holds that no app and nothing under
`discovery/` is built from this package, and that it is built from no app but
Work.
