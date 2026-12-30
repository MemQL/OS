# AGENTS.md

How to work in this repository. Read it before you change anything.

## What this is

This repository contains [MemQL Headless Apps](README.md) and MemQL Interface.
A MemQL Headless App defines its concepts, queries, mutations, rules and Go
implementation independently of screens. Use “MemQL Headless Apps” for the
collection and “MemQL Headless App” for one. Keep the existing domain names
and capability identifiers. The apps build on the engine,
`github.com/MemQL/Engine`, taken as a Go module at a pinned version, never as a
copy.

Pages that people open inside their AI assistant are in
[`artifacts/`](artifacts/README.md). What is published is made from these files,
never edited beside them. A page made for one company alone belongs in that
company's own repository.

## Commands

| Command | What it does |
|---|---|
| `make test` | Runs DSL lint, the generated client checks, the interface app's type check and the native Go suite. Needs Node for the type check. |
| `make fleet-client` | Builds the standalone Mac inference client at `bin/memql-fleet`. See the Fleet operating guide for setup and controls. |
| `make cockpit` | Builds MemQL Cockpit, the program people add their Macs with, into `fleet/cockpit/program`. Every node program built after it has it inside and hands it out, so build it again after a change to it. `make images` does this by itself. Needs a Mac. |
| `make fleet-measure` | Measure an installed local model. Set `MEASURE_FLAGS="-model name:4b"` for a run. Add `-wizard` or `-suggestion` to compare full settings with a single edit. Set `MEASURE_FLAGS="-write-cases"` to refresh the stand-in fixtures. |
| `make backup-verifier` | Builds the independent Linux x64 snapshot verifier. Read [recovery and release requirements](fleet/WORKSTATIONS.md) before use. |
| `make test-fleet` | Runs the tests of Fleet, of `memql-fleet` and of MemQL Cockpit against stand-in runtimes, and the checks of this repository's own rules. Calls no model. |
| `make test-client` | Generates the Deployables Go client with the linter's tooling pin and tests its public calls headlessly. |
| `make test-web` | Runs the interface app's type check, then the WebAssembly acceptance tests, the interface app's browser tests and the sandbox's ticket page in headless Chromium, and `make test-artifacts`. Needs Node. |
| `make test-artifacts` | Puts every page of `artifacts/` together and runs its tests in headless Chromium and in WebKit. Needs Node, and brings WebKit where it is missing. |
| `make artifact` | Puts a page of `artifacts/` together for an instance, in `bin/artifacts/`. `APP` and `NAME` say which page, `CONNECTOR` and `ASSISTANT` what the instance's connector and the assistant are called. `make artifact-preview` opens it on this machine with a stand-in for the instance. |
| `make test-looks` | Draws every screen in every look, brand kit, room, mode and width in headless Chromium and measures text contrast, fit, control shapes, glare, the brand's mark and the focus ring. `LOOKS` and `KITS` name the looks and kits to measure, comma-separated; all by default. |
| `make web-types` | Checks the interface app's TypeScript with the pinned compiler. Needs Node. |
| `make interface-preview` | Opens the gallery on this machine: the catalogue's screens and the example screens in every look, colour scheme, room, light and dark, at a phone's and a desk's width, and a live page against a stand-in for the sign-in node. `PREVIEW_FLAGS="-kit <file>"` adds a brand kit from a file. |
| `make lint` | Lints the apps' DSL with today's linter. |
| `make test-live` | Starts fresh PostgreSQL and exercises sign-in, the API, the owner's program, the build worker, public sites and the page people use headlessly. `LIVE_RUN` names the tests to run, as a pattern of `go test -run`; `LIVE_KEEP_LOGS=1` keeps the nodes' logs. |
| `make test-before` | Fills an instance with the programs of the last released version, starts this one on it, goes back to the released one and comes forward again. `scripts/before.sh` fetches and builds that version once, and names its commit: the next release goes there. |
| `make answers` | Asks the Owner, a Manager, a member for each permission and some others, on running instances, for every call and every kind of record, and writes what each of them gets into `tests/live/answers.txt`. `git diff` then shows for whom an answer has changed. `make test-live` fails when the file says something else, and `make check-rules` when a call, a kind, or something that a website's page does is not in it. A new use of a call, or a new page of the sign-in node, is asked when somebody adds it to the questions (`tests/live/answers_calls_live_test.go`, `answers_requests_live_test.go`). What a permission is enough for, where places decide, stands by hand in `tests/live/ticks_table_live_test.go`: add a new permission there with its calls, and a new use of a call to one of them or to what is left out, with the reason. |
| `make answers-by-role` | Asks the same of an instance where roles decide (`MEMQL_PLACES=off`), of some fifty people, and fails when `tests/live/answers_by_role.txt` says something else. With `ANSWERS_WRITE=1` it writes that file. `make test-live` leaves it out. |
| `make commerce-cli` | Build the read-only reporting tool described in the Commerce guide. |
| `make deploy-cli` | Builds the headless operator program in `bin/os-deploy`; its help lists commands and environment inputs. |
| `make owner-cli` | Builds the owner's program, `bin/memql-owner`, and beside it the `bin/os-deploy` it runs. Its [page](cmd/memql-owner/README.md) describes the commands. |
| `make test-e7` | Runs the headless deployment proof on a disposable E7 installation. |
| `make test-i1` | Publishes a site in each of two instances on one local cluster, checks database and owner isolation, and takes one instance down while the other serves. |
| `make images` | Runs `make test` on the current commit, then builds identity, API, sites and workbench images from it with the pinned Engine recipe. |
| `make publish-images` | Publishes the built images to IMAGE_REGISTRY and writes their registry digests to IMAGE_PINS. Public promotion also requires IMAGE_VERIFICATION from the cluster proof. |
| `make test-release-images` | Tests the workbench and a fresh cluster using D8_ENGINE_PINS and D8_OS_PINS. Set D8_VERIFICATION to an absolute receipt path to record the verified digests. |
| `make pipeline-cli` | Builds the standalone pipeline operator in `bin/os-pipeline`. Its help lists the required archive, isolated namespace, cluster, image digest and record directory. |
| `make test-p3` | Verifies pipeline Jobs, failure records and missing-pipeline refusal on a disposable local cluster. |
| `make check-rules` | Checks the rules of this repository in seconds, without a database. |
| `make nodes` | Checks the rules, then builds the sign-in, API and general-purpose OS node programs into `bin/`. |

`make lint` builds the linter once from the engine commit the Makefile records,
keeps it in `.cache/`, and fails on any error or warning. Before it builds, it
deletes from its own copy of the engine each declaration `scripts/moved.txt`
lists: what moved here, which the linter would otherwise refuse as a second
declaration of the same name. A changed list builds the linter again, and a
listed name the engine copy lacks, or that no app here declares, fails. A
line ending in `cut` names what today's engine keeps and no app here takes,
which cannot load once a capability row it requires has moved here: it is
deleted from the copy too, and an app here declaring it fails. Its note naming
the domains the linter's second tier left out is part of the result: those
domains were checked by the first tier only. It reads a copy of the apps' DSL
without `gatedQueries` beside `owner=`, a key the new engine has and today's has
not. A `.memql` file never carries `@displayCard`; a test fails on it.

`make check-rules` runs every test in `tests/repo` and every test in a file
named `*_gate_test.go`, in any package, with `scripts/check-rules.sh` of the
Engine `go.mod` pins. That script also takes `*_gates_test.go`, `gate_test.go`
and `gates_test.go`, whatever is tested there:
`deployables/storefront/gate_test.go` tests when a storefront is served.
`make nodes` and the live and cluster tests build no node program until each has
passed, and none at all when that Engine has no such script. They build it with
that Engine and with the flags of go the checks have: of `GOFLAGS`, only `-p`
counts. A new check of a rule is one of them by its place or its name. It uses
no database and no network, and one that did not run counts as failed.
`make images` runs the whole `make test` on the commit first, in a copy without
your uncommitted changes, and builds nothing when a test fails. Each image
carries the commit its tests passed at, in the label `io.memql.image.tested`,
and `make publish-images` refuses an image without it.

## Rules

1. **Tests first.** Bring or write the tests that define done, run them, and
   see them fail. Then add the smallest code that makes them pass. Never weaken,
   skip or delete a test to get a pass; a test that no longer applies is removed
   on purpose, and the commit message says why.
2. **A surgical move, not a copy.** Bring only what the task names, from a
   recorded source commit, with its tests. The commit message names the source
   repository, the commit and the paths.
3. **Nothing that does not belong.** No client, company or person named in
   code, comments, tests or documents. No file calls MemQL a database (the
   licence of TimescaleDB Community, which it runs on).
4. **One task, one branch, one worktree.** The branch is named
   `<task ID>-<short name>`. Touch only that task's files. Once the task has
   landed, remove the worktree and delete the branch here and on GitHub.
5. **Done means shown.** Run `make test` and show its output before you call a
   task done.
6. **History is public and permanent.** Commit with the account's GitHub
   no-reply address, never a private one. Never force-push: the rules of `main`
   refuse it.
7. **No workflows, no pull requests.** There are no GitHub workflows. Pull
   requests are off: a finished task is a branch, and only the owner's account
   lands it on `main`.
8. **Every command goes through make.** A command this file teaches is
   `make <target>`, and the Makefile has the target. A new command is a new
   target, added in the same change. `tests/repo/agents_md_make_test.go`
   fails otherwise.
9. **Tests sit by what they test.** A package's tests are in its folder. The
   live tests, which start nodes (build tag `live`, and `live e7` on an
   installation), are in `tests/live`, with the helpers they share and the
   checks on the apps' declarations that share those helpers; `tests/live`
   runs from the repository's root. The checks of this repository's own rules
   are in `tests/repo` or, beside what they check, in a file named
   `*_gate_test.go`. No Go file sits at the repository root: `tests/repo`
   fails otherwise.
