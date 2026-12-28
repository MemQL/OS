# memql-owner

The owner's command-line tool for one MemQL instance. It signs in with a passkey
of the owner's, one that a browser holds or one in a file on this machine, and
works through the instance's API. It needs no screen but the page on which the
owner touches the passkey.

Build it with `make owner-cli`, in a checkout of the OS version the instance
runs. That puts `os-deploy`, which `deploy` runs, beside it in `bin/`.

Every command needs the instance's sign-in address. There is no default, so a
command never reaches an instance you did not name:

```bash
bin/memql-owner deploy -identity https://identity.DOMAIN list
```

The tool reaches the API where browsers do, at `https://api.DOMAIN`, over a web
socket. The sign-in node must register the client `memql-operator` with the
redirect address `http://127.0.0.1:7421/callback`, as an instance made from the
project template does.

| Command | What it does |
| --- | --- |
| `check` | Signs in and says so. |
| `deploy OS-DEPLOY-COMMAND ...` | Runs `os-deploy` as the person who signs in, owner or not, and says who that is first. `bin/os-deploy --help` lists its commands. |
| `ticket -site ID -host HOST -challenge HEX` | Prints a ticket that lets one browser into a site's sandbox. |
| `signout` | Ends every session of the owner, on every device. Browsers let in with a ticket are locked out too. |
| `recovery-key` | Replaces the owner's recovery key and prints the new one, once. Put it straight into your password manager. |
| `passkey-link [-open]` | Prints a link that adds a passkey for the owner in a browser. It works once, for 15 minutes, for anyone who has it. With `-open` it opens in the default browser and is not printed. |

`deploy` works for anybody with a sign-in on the instance, which decides what
each person may do. The other commands are for an owner alone.

Each command signs in anew, and ends its session when it is done, when it fails
and when you stop it. Only `ticket` leaves its session open, because the ticket
and the pass a browser gets for it work only while it stands. `signout` ends
that one too.

A session that nobody ends stands for 30 days, or for as many seconds as the
sign-in node's setting `MEMQL_IDENTITY_REFRESH_TOKEN_TTL_SECONDS` says. The tool
tells you of one in three cases: after `ticket`, when it could not end its
session, and when the answer to its sign-in was lost. A tool that is killed can
leave its session too, and says nothing.

`recovery-key` turns off every older key of the owner. After two runs at the
same moment, or one that ends with an error, two keys can be valid. Run it once
more then, and only the key that it prints is.

The key is for an owner who has lost their passkeys. It adds a new one at
`https://identity.DOMAIN/recover`, once, and
[can take a day](../../interface/identity/FIRST_OWNER.md#when-a-new-owner-cannot-sign-in).
Run the command again after a key was used.

## Signing in

An owner whose passkeys are in browsers signs in with a touch. The tool opens
the instance's sign-in page in the default browser, and prints the page's
address in case none opens. Press "Sign in with your passkey" there and touch
the passkey. The browser then says `You can close this window.`, and the tool
goes on.

After the touch Safari can ask `This is a non-secure form.` Press "Send" there
within a minute. The form goes to this computer only. If it says
`This Connection Is Not Secure` instead, its setting "Warn before connecting to
a website over HTTP" is on, and "Continue" does not finish the sign-in: turn the
setting off for it, or open the printed address in another browser.

A browser can hold the passkeys of several people, and an instance can have
several owners. After the touch the tool says whom it signed in, by name and
email address, and goes on. Each command acts for that person: `signout` ends
their sessions, and `passkey-link` adds a passkey of theirs.

The tool waits for five minutes, at port 7421 of this computer. So the browser
has to be on the same computer, and one command waits at a time. When the
instance's sign-in node has no page for the tool yet, the tool says so and opens
nothing.

The passkey can also be in a file on this machine,
`~/Library/Application Support/memql-owner/identity.DOMAIN.json`. The file holds
the passkey's private key, and only you can read it. The tool does not make one,
and nothing else here does. With one saved for the instance the tool signs in
without a browser, unless you say `-touch`:

```bash
bin/memql-owner check -identity https://identity.DOMAIN -touch
```

## Secrets

Some `os-deploy` commands need a secret, such as a repository token. The tool
asks for it at a prompt that hides what you type, and hands it to `os-deploy` in
its environment, never as an argument. If the output would show the secret or
the access token, all of it is withheld.

`deploy email-connection` first tries the key with one character changed, which
must not be accepted. The real key is sent only after that, and only if the
answer came within 10 seconds. A later one may mean that the email resource did
not answer: run the command again.

## A ticket

Someone who opens a private sandbox signs in on the instance's page and needs no
ticket. `ticket` is for a browser without that sign-in, such as an automated one:

1. Request `https://HOST/` from a script. The answer is a 401 with `siteId`,
   `hostname` and `challenge`, and a cookie that ties them to this browser.
2. Give them to `ticket` as `-site`, `-host` and `-challenge`.
3. Within two minutes, POST `{"ticket":"TICKET"}` from the same browser to
   `https://HOST/_memql/sandbox/enter`, as `application/json` with the header
   `Origin: https://HOST`. The pass it sets lasts at most 15 minutes, and ends
   with `signout`.
