# App discovery

Linked providers register semantic task bindings at startup. The Interface
store exposes three reads through the existing signed-in API. This requires
an Engine with DSL field metadata, scoped discovery and ownership offers.

| Builtin | Selection | Result |
| --- | --- | --- |
| `myApps` | None | Available registered apps in the active account, sorted by ID |
| `appForMe` | `app`, optionally a bare `recordId` and a supported `placement` | Current tasks, safe field names and input contracts. A record type identifies the selector for more tasks. A dedicated area needs its protected handler. |
| `appDiscoveryGaps` | None | Excluded operations and reasons for primary-account developers or owners with construct creation authority and Interface execution access |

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

## Testing

Run `make test` with the matching Engine. The live discovery, Commerce and
Fleet cases use disposable databases and require the live test environment.
They check registration coverage, membership, changes to ownership, enabled
providers, selected records, store placement and revocation. The local
development pair uses an explicit Go workspace until the Engine pin advances.
