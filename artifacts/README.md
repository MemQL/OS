# Artifacts

An artifact is a page that a person opens inside their AI assistant, next to the
conversation. It reads and changes things through the person's own connector to
MemQL, with that person's rights. It holds no data, no key and no address of an
instance, only what the connector and the assistant are called.

**What is published is made from these files, never edited beside them.** A page
made for one company alone belongs in that company's own repository.

## A page is for everybody

Whoever has a page passes it on to colleagues of every role. So each of them reads
something there, and nobody meets an empty page or a bare error:

- What somebody may not do is not offered to them.
- Whoever does not have the page's app reads, in place of the page, which app it is and
  whom to ask for it. `withoutApp` in `kit/connector.js` has the words. The page tells it
  the name of the app, because the connector describes an app only to whoever has it.
- Whoever is not connected reads how to connect, and whom to ask if they have never had
  access. `denial` in the same file has the words.
- The words are those of a person: which app and whom to ask, no name of a right or a role.

The tests hold every page to this, also one that is added later. They open it as an
Instance Owner, an Organization Owner, a developer, an admin, a member and a viewer, as
somebody without its app and as somebody who is not connected.

## Where things are

First comes whose artifacts they are, then the app, then one folder for each page.

| Folder | What is in it |
| --- | --- |
| `anthropic/` | Pages for Claude, by Anthropic. |
| `anthropic/fleet/control-panel/` | The control panel of a company's machines and people, for [Fleet](../fleet/) and [People](../people/). |
| `anthropic/<app>/<name>/` | Another page. A second one for the same app stands beside the first and replaces nothing. |
| `anthropic/kit/` | What several of those pages share: the connector, the brand, approvals, dragging. |
| `codex/` | Pages for Codex, by OpenAI, sorted in the same way. The folder comes with its first page. |

## Work on a page

`make artifact-preview APP=fleet NAME=control-panel` serves the page on this
machine, with a stand-in for the assistant and the instance, and prints the
addresses to open. The stand-in is in the page's `test/door.js`.

`make test-artifacts` puts every page together and runs its tests in headless
Chromium and in WebKit, the engine of Safari. `make test-web` does that too. The
tests leave pictures in `.cache/artifact-pictures`, which are not committed. It needs
Node, and brings what drives the browsers and, where it is missing, WebKit.

`make check-rules` holds the names of the tasks that a page asks for against what
the apps offer to assistants. So a task that is renamed fails there. Write each name
whole in one string: one that is put together from parts cannot be read, and fails too
where the check sees it.

## Add a page

Make the folder `<whose>/<app>/<name>/`. No target and no list needs a change,
whichever app the page is for.

- `index.html` is the page. All that lies beside it is published with it, except
  `test/` and names that begin with a dot.
- `instance.js` has the lines `export const CONNECTOR = '…';` and
  `export const ASSISTANT = '…';` with made-up names. Only these two differ between
  instances. Every sentence that names the assistant takes the name from there, in the
  page and in the kit. Where `index.html` says something before its scripts run, it has
  the made-up name, and gets the other one with the rest.
- `./kit/` is where the page finds the shared kit once it is put together. The
  page has no `kit/` of its own.
- `test/*.test.mjs` are its tests, for Node's own test runner. They get the page as
  it was put together in `PAGE`, what it calls the assistant in `ASSISTANT`, the
  engine in `ENGINE`, what drives it in `PLAYWRIGHT` and `BROWSER`, and a folder for
  pictures in `PICTURES`.
- `test/door.js` is the stand-in for the assistant and the instance. Its `door.as(role)`
  makes whoever looks a person of that role, for the tests that open the page as everybody.
- `test/serve.mjs` serves the folder in `PAGE` for the preview.

Names, addresses and times in tests are made up. None comes from an instance.

## Change the kit

A change to the kit is a change to every page that uses it. The tests of all pages
run with it. A published page keeps the kit that it was put together with, so
whoever has published one puts it together and publishes it anew.

## Put a page into an assistant

1. `make artifact APP=fleet NAME=control-panel CONNECTOR='MemQL - Example LLC' ASSISTANT='Claude'`
   writes the page to `bin/artifacts/anthropic/fleet/control-panel` and lists its
   files. `CONNECTOR` is the name of the instance's connector, exactly as the
   assistant shows it under Connectors. `ASSISTANT` is what people call the assistant.
   Where two pages have the same app and name, `BY=anthropic` says whose is meant.
   Keep the names in single quotes. Between double quotes your own shell changes a
   dollar sign or a backtick, and can run what follows it. An apostrophe in a name is
   then written `'\''`.
2. Compare the two names that it prints, and read what it wrote. That is what people
   will open.
3. In Claude, publish those files as an artifact, and let it use the connector of
   that name with the tools `describe_app`, `get_brand`, `read_data` and
   `run_action`. Whoever opens the page needs that connector too, under that name.
