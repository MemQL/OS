# Site access codes

In MemQL Interface, open a website and select **Access codes**. A site with no configured gates stays public. A pass grants access only to the named server operations. The private sandbox still requires its own sign-in.

## Enabling a reviewed site

1. Review the installed domain's queries and mutations, including the rows and fields they return. Each gated construct must bind its own domain's concept, require the stamped `siteId` and `accessCodeId`, and enforce their meaning in its body. Declare both `@serverOnly` and `@accessGate(deployable="desk", gate="reports")` under this Engine version. Queries require `@cache(0)`. See the synthetic domain in declaration_test.go. Keep these constructs out of public form registrations. A visitor is nobody, so a construct runs as the site's own work, in the site's organization while that is active: `actor` names no person, and its body alone keeps it to what the visitor may see and change. If it takes an `accountId`, it gets the site's own, as with `siteId`, and never what a visitor sends. A kind that shows its rows to their owner alone shows none here. Let it admit the instance (`clusterOwner`), or leave its rows to its own queries that state who may call (`gatedQueries`).
2. Install schema.sql in a private database schema accessible only to the serving nodes. Configure the same operator-reviewed `MEMQL_SITE_ACCESS` JSON array on the API and sites nodes. Each entry names one exact `Account`, `Site` and `Package` (canonical row IDs), `Deployable` (package app name) and `Domain` (installed DSL domain). Never derive this mapping from a browser, website setting or package manifest.
3. Mount runtime files read-only at boot. A runtime domain also requires `Manifest`, the lowercase SHA-256 hex digest of the following UTF-8 lines in order, each ending in a newline. Use the lowercase SHA-256 hex of each file's raw bytes and omit absent files.

       queries.memql=<digest>
       mutations.memql=<digest>

4. The Instance Owner holds the rights for this. Grant other reviewed people execute on `app:deployables/access`, read on Deployables and data, and update on data for edits. Enable generated changes separately. No other role, and no credential or grant, is installed automatically. A developer or an admin of the instance makes no pass, whatever they hold. Whoever came in by the link of an invitation makes and changes no pass until they have signed in once by email or through the directory, because a pass opens the site to anybody who has it. Revoke unwanted passes before removing or changing a binding. A previously configured scope retains its state.

## Visitor flow

POST JSON to the site's own `/_memql/access` with a single `code`, or POST an empty JSON object to its `/guest` suffix for the single active guest pass. GET on the base path returns current status. POST to `/call` with a declared `call` and scalar `args`. The server supplies the pass, organization, site and guest context. POST an empty JSON object to `/leave` to sign out. Use HTTPS and same-origin requests. Keep request bodies and cookie headers out of logs.

The browser creates a code after confirmation and sends only its digest to the management API. Copy the displayed code once. After an interrupted save, reopen the list and check the result before deciding whether to replace the pass. Replacement, removal and changing expiry end existing sessions. Sessions stop at the earlier of the current expiry and 24 hours.
