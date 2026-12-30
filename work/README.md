# Work

Work holds the record of what was done for a person through an assistant: who
it was for, which assistant, in which account, and how it ended. It runs
nothing. Whatever carries out an action calls the recorder before and after it,
from Go. A person reads their own record, by themselves or through their
assistant. There are no screens for it here yet.

## The three records

| Concept | What it holds |
| --- | --- |
| `workGoal` | What the person asked for, as the agent provider passed it on (at most 2,000 characters), the agent provider's label, and whether it was asked in a conversation (`chat`) or on a `page`. |
| `workRun` | One run at a goal: what chose the steps, where they ran and when the last one ended. |
| `workStep` | One action: its app and task, the record it was about, and whether it is `running`, `done`, `failed` (with an error reference) or `refused` (with a refusal code). |

No argument and no result of an action is stored. Only the app's own Go writes
a row, and each row carries its person (`ownerUserId`) and account
(`accountId`). A row is its person's. The instance's owner also reads the rows
of the primary account, where they are the account's owner, and none of a client
account's. No one else reads one by a query, whatever their role. The account
says where the work was done and grants nothing. For everything else there are
the three operations below, which check who is asking and then read as the
instance. Where places decide a row is its person's alone, and the Owner reads
none of somebody else's by a query either.

## Reading it

| Operation | What it answers | For whom |
| --- | --- | --- |
| `workMine` | The person's own goals, newest first | The person, and their assistant |
| `workOne` | One of those goals, with its runs and every step in order | The person, and their assistant |
| `workAccount` | Everybody's goals, newest first, each with its `person` | The account's owner, and no assistant |

`workAccount` keeps an assistant out in its handler, which asks
`discovery.Caller` who is calling, because an assistant holds its person's
grants and the grant of the read cannot tell the two apart.

Where places decide, `workAccount` is for the Owner and the Manager. It then has
no `statement`. Each record has its `actions` instead, in order: `app`, `task`,
`status`, `refusal`, `errorRef`, `startedAt` and `finishedAt`. What somebody asked
for is theirs alone, and so is which record it was about. An `app` or a `task`
that no app of this program registered is empty: what an assistant asked for by
that name was its own text. A change that a page offers has the one name of the
page's changes, such as `deployableChange.apply`. Somebody who gave no name is `No name given yet`.

Each answers for the account the caller's session is in, and only while they
are in it. Every role is granted `read` on `app:work`. A client account's own
people read the record there once the account's list of apps names `app:work`.
It is written there either way.

The two lists answer `records`, 20 to a page: `id`, `statement`, `client`,
`surface`, `state`, `startedAt`, `lastActivityAt` and `steps`, which is how many
there were. `next` is what to send as `after` for the page that follows, and is
absent on the last page. `person` is a name, also when the person has been
switched off since, or an id for somebody the instance has no name for.

`workOne` takes a goal's `id`. Each of its `runs` has its `id`, `state`,
`startedAt`, `lastActivityAt` and `steps`; each step its `seq`, `app`, `task`,
`recordId`, `status`, `refusal`, `errorRef`, `startedAt` and `finishedAt`, where
what does not apply is empty. A step that `failed` may have made its change all
the same. A goal that is somebody else's, or was done in another account,
answers exactly as one that does not exist. That holds for the account's owner
too: `workAccount` shows them what was asked for, and opens none of it.

A run is `active` while it is running and not idle, and `ended` otherwise. A
goal is `active` while one of its runs is. A step can still say `running` in a
run that has ended, when what ran it stopped before closing it.

Nothing here is answered from a node's cache, where a step that ended on another
node would still be running. A read that failed is an error, and never an empty
list or a goal that is not there.

## The recorder

`work.From(wiring)` gives the node's recorder.

- `Begin(ctx, origin, step)` writes the step as `running` and returns a ticket.
  An error means nothing may run. A step's record is a record's id: at most 200
  characters, with no spaces.
- `End(ctx, ticket, status, refusal, errorRef)` closes the step. Ending it the
  same way again does not write the step, and finishes whatever of the run and
  the goal a failure left undone; ending it another way is refused, and so is a
  ticket whose step, run and goal do not belong together. Of two calls at the
  same moment the first to write the step stands, and the other is judged by
  what it wrote. The action has happened by then, so the context must outlive
  the request.

The recorder reads and writes as the instance (`system:app:work`). An action
goes on record whatever its person may change in the account: a Viewer's steps
are kept, and so are those of somebody who left while the action ran. The
instance sees everybody's rows, so the recorder checks in Go whose a row is. A
row keeps its person when a leaver's rows are moved to somebody else.

A conversation carries on with its goal and run by sending their ids back with
the same request, whatever its spacing; other words are another request and open
a goal of their own. It carries on only while both are that person's, in that
account, from that assistant, and the run was opened, or had a step end, within
the last 30 minutes (`IdleAfter`). Otherwise `Begin` opens new ones, and the
ticket says which. Nothing closes a conversation's run: an idle one counts as
ended. Each press on a page is a goal and run of its own, closed with its step.

Steps of one run are numbered under a write gate on the database, so they stay
apart when two nodes write at once. When steps of a run end at once, the run
keeps the time of the last of them. `End` writes a step, and a run's time, only
over the version it has read, and reads again when another write came between.
It takes no write gate for that, so a gate that is busy keeps no step open.

## Tests

`go test ./work/` covers the recorder and the reads against a stand-in store,
and checks what the loaded DSL declares. The reads run on the engine's own
rules, with a few people and accounts for it to judge. `TestWorkLive` runs the
recorders of two API nodes on one database, and people of every role read
through one of them:

```bash
LIVE_RUN='^TestWorkLive$' make test-live
```
