# memql-owner

The owner's command-line tool for one MemQL instance. It signs in with a passkey
kept in a file on this machine and works through the instance's API, so it needs
no screens.

Build it with `make owner-cli`, in a checkout of the OS version the instance
runs. That puts `os-deploy`, which `deploy` runs, beside it in `bin/`.

Every command needs the instance's sign-in address. There is no default, so a
command never reaches an instance you did not name:

```bash
bin/memql-owner deploy -identity https://identity.DOMAIN list
```

The API must be at `https://grpc.DOMAIN`, and the sign-in node must register the
client `memql-operator` with the redirect address
`http://127.0.0.1:7421/callback`. An instance made from the project template has
both.

| Command | What it does |
| --- | --- |
| `check` | Signs in and says so. |
| `deploy OS-DEPLOY-COMMAND ...` | Runs `os-deploy` as the signed-in owner. `bin/os-deploy --help` lists its commands. |
| `ticket -site ID -host HOST -challenge HEX` | Prints a ticket that lets one browser into a site's sandbox. |
| `signout` | Ends every session of the owner, on every device. Browsers let in with a ticket are locked out too. |
| `recovery-key` | Replaces the owner's recovery key and prints the new one, once. Put it straight into your password manager. |
| `passkey-link [-open]` | Prints a link that adds a passkey for the owner in a browser. It works once, for 15 minutes, for anyone who has it. With `-open` it opens in the default browser and is not printed. |

Each command signs in anew, and its session stays open until it expires.
`signout` ends them all.

With the Engine version this repository pins, `recovery-key` always warns that
the old key may still work. The key it replaced is refused. But if two keys were
ever valid at once, as after two runs at the same moment, one of them can stay
valid.

## The passkey

The tool reads `~/Library/Application Support/memql-owner/identity.DOMAIN.json`.
The file holds the passkey's private key, and only you can read it. The tool
does not make one, and nothing else here does. An owner whose passkeys are all
in browsers cannot use the tool yet.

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
   `Origin: https://HOST`. The pass it sets lasts at most 15 minutes.
