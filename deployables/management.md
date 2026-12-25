# Generated website management

The app description in `interface/web/app/src/builtin/apps.json` controls the navigation and action groups. Each read resolves the signed-in person, session account, membership and current grants. Confirmation reads the page again, checks the supplied revision and accepts only an action offered by the server. Keep `MEMQL_GENERATED_CHANGES` off to disable changes. The release, source and settings operations keep their existing grants.

## Add a repository

Open **Deployables** in the destination account and choose **Repositories**. This works even before the first website exists. Registration requires account membership with content access, read access to Deployables, Pipelines and data, create access to data, and execute on `app:pipelines/repositories`. Generated changes must be enabled.

**Your recent sources** shows up to five of your active package IDs in this account, ordered by the most recent update. It includes sources with no websites. Reopen **Repositories** after registering to check the ID and automatic build setting. The list omits repository addresses and connection details.

1. Enter a **Package ID** of up to 64 letters, digits, underscores or hyphens. Use a stable ID for this source. Enter the **GitHub repository URL** in the form `https://github.com/owner/repository`. Leave out credentials, a trailing slash and the `.git` suffix.
2. Leave **Branch or tag** blank for the default branch or enter the desired ref. For **Connection**, use **Public repository** for anonymous access or choose one of your own active saved connections. Never paste a token into the form.
3. Choose **Review repository**. Check the package ID, repository, ref and connection. Review makes no provider request and reserves no ID. **Cancel** returns to the inventory.
4. Choose **Confirm change**. The server rechecks access and the reviewed values, then verifies the repository and project before registering it. If access or a connection changed, reopen the form and review again. Retrying the identical registration preserves the existing package. A different source needs a different available ID.

A new package starts with automatic builds off. Registration creates no website, starts no build and publishes nothing. Choose placement and deployment separately.

### Create private placements

Open **Repositories** and choose **Package placements**. This lists up to 100 of your active manual repositories in this account. Placement requires the registration permissions above, sandbox membership and both deploy and preview grants. Open a package and choose **Analyze package**. Confirm to read its latest revision and inspect its destinations.

Review the revision and hostnames for up to eight static sites, single-page apps or storefronts. A manifest slug selects the hostname under this instance. An app without a slug gets a generated hostname. Choose one missing destination or all missing destinations. Existing websites are skipped. A private draft does not serve the public, attach a store or activate a custom domain. Connect storefronts separately in **Store connections**. After a partial placement, analyze again for the remaining destinations. Check inventory after any failed build because a draft may already exist.

## Check or recover a repository connection

Open **Repository connection** as the package owner. You need account membership and content access, read access to Deployables, Pipelines and data, and the deploy and repositories grants. Switching connections also requires update access to data. Only your own active GitHub connections appear. An unavailable connection may have been revoked or may fall outside the first 50 saved choices.

1. Choose **Check current connection** to verify the tracked branch or tag and record the latest revision. Reading the page alone makes no provider request.
2. For a private repository, choose a saved connection. If a replacement is needed, use the existing private setup with `os-deploy credential --label NAME` as the same person on this instance. Supply secrets through the tool’s protected environment. Reopen the page and review the new choice. Never enter a token in a repository address or a label.
3. For a public repository, you may choose **Use public access without a saved connection**. The system checks anonymous access before removing the package reference. Protected platform repositories require a saved connection with current provider write access.
4. Confirm the change and reopen the page to check the current connection. A failed provider check leaves the prior connection in place. A changed choice or source requires a fresh review.

The new connection applies to every website from this package. Verification leaves deployments and settings in place. Automatic builds retain their existing policy and may resume on the next scheduled check. Reconnecting an archived source leaves tracking paused. Finish active builds and hosted jobs before switching. The owner may recover a connection while an intact manual analysis awaits their confirmation. Recovery leaves that analysis pending and keeps all saved credentials intact.

## Pipelines and repository tracking

Open **Pipelines and repository tracking** as the current repository owner with the Pipelines read grant and the repositories and deploy grants. The section identifies the existing repository and tracked ref. The latest package attempt supplies the saved manifest. A package failure shows its known phase and points to **Versions and builds**. A separate operator runner executes pipeline jobs.

**Manifest pipeline** lists stages in declaration order with step counts, prerequisites by stage number and explicit step timeouts. The view summarizes more than four prerequisites or timeouts per stage as counts. It omits names, commands, images, logs and credentials. The inspection covers up to 64 stages and 64 total steps. Missing analysis, a manifest without a pipeline and unavailable details have separate messages. A displayed plan does not establish whether a job ran or passed.

When enabled for the analyzed revision, **Hosted pipeline** shows the latest attempt and completed step count. Review the repository commands at that revision before choosing **Run pipeline**. **Rerun pipeline** queues every step again after a successful, failed or cancelled attempt. Both actions require confirmation and an operator to pick up the job. Neither action publishes or deploys the website. **Cancel pipeline** requests cancellation of the displayed queued or running attempt. A running job can continue until the operator acknowledges cancellation and finishes cleanup. Reopen tracking to check progress. Wait for a confirmed idle pipeline before archiving.

**Check upstream revision** uses the existing registration to verify the project and record the current upstream revision. It leaves automatic builds unchanged. **Archive source** stops scheduled checks and new deployments for every website from that package. Turn off automatic builds and finish pending attempts first. Published sites, candidates, source registration and history are retained. **Restore source** revalidates the original repository and resumes scheduled checks with automatic builds off. None of these actions registers a new repository or creates credentials.

## Review a staged release

In **Production and sandbox**, check the destination hostname, live custom domains, current production version and staged candidate. The release review shows whether visitors would see an immediate change. A draft or disabled site stays offline until a separate **Go live** action. When the latest package attempt is still open, finish it in **Versions and builds** and review the candidate again. If it failed, verify the candidate before proceeding. Store managers can check the production binding here. This check reads configuration only and makes no request to the provider.

Publishing clears the candidate. Choose **Restore sandbox from production** to reopen the sandbox with the current production bundle. In **Versions and builds**, **Stage this build in sandbox** can recover a successful build of this same app. Review any candidate being replaced. Both actions retain production, settings and store connections. Recovery requires sandbox membership and preview access, plus deploy access for a historical build and store access for a bound sandbox. Check recovery before confirming. When recent history includes a successful placement of the current production version, the review points to **Versions and builds** for a separate restore decision. The absence of a recent match does not establish that an older version is unavailable. After the first publication there is no prior production bundle to restore.

## Versions and build settings

Build settings shows the latest analysis for the matching app. Configure builds in the source manifest. An authorized deployer with the preview grant can stage a confirmed single-app plan. For a manual plan of two to eight existing websites in one account, Versions and builds shows every proposed destination together. A manager with deploy and preview grants can review and stage all private candidates after checking the revision. Any missing, ambiguous, archived or cross-account placement withholds the action. Recheck every candidate after a failed build because stages are written individually. Publishing is a separate action for each website. New sites and changes of account or hostname require separate placement review. Only deployers receive diagnostics. New runs keep up to sixteen event codes in the existing history field. The worker classifies a bounded prefix of each line. Old text is also filtered before display. No event is proof of a successful deployment. Use the recorded result.

If the manifest names a testing store, a generated build requires the store grant and an existing matching sandbox connection. Review any change in Store connections first. Staging checks the destinations again and leaves both bindings untouched.

## Check a partially staged package

Open the attempt in **Versions and builds** with the deploy and preview grants. For packages with two to eight existing websites in the account, **Candidate check** compares current sandbox and production bundle versions with the files built for that revision. The write result and current match are separate. Two attempts can produce identical files.

A failed write can be unconfirmed even if the sandbox now matches. Check the affected site in **Production and sandbox**. A later destination marked **Not attempted** received no write from that attempt. Older failures can lack recorded outcomes. Treat those destinations as unverified. If access changed, recheck the grants and placements first. A new analysis preserves prior history, but staging a whole package again can replace matching candidates or newer work. There is no automatic retry from this comparison.

## Recover a pending build

A package can wait for confirmation across scheduled checks. In **Source and automation**, find the waiting revision. Open that attempt in **Versions and builds**. If the package has a later observation of a different source revision, an operator with the deploy and repositories grants can review **Discard stale analysis**. Check both full revisions and the automatic build setting. A current analysis stays available for its ordinary placement review.

If you own the repository and started the pending analysis manually, you can use **Cancel my pending analysis** with the same grants as repository tracking. Automatic builds must be off. Use **Check upstream revision** in **Pipelines and repository tracking** after the analysis, then reopen it in **Versions and builds**. The cancellation option appears if the revisions match. It affects the selected package analysis only. Running builds and operator pipeline jobs continue independently.

Confirmation takes the same package lock as the build worker and checks the branch head again. A changed branch, package, website, or attempt invalidates the review. A successful discard marks only the selected attempt cancelled and keeps its report and snapshot. Existing candidates, production versions and store connections stay in place. With automatic builds on, the next scheduled check may stage a candidate according to the existing policy. With automation off, use **Retry analysis from latest source** to create a separate attempt and review it before staging.

## Store selection

**Store connections** checks the store record for each placement. **Configured locally** means the store has a recognized domain and the expected credential reference. This check never opens a credential, contacts the provider or verifies subscription status. **Private setup required** directs the owner to the separate setup flow. The page also flags missing versions. If the sandbox is empty, use **Production and sandbox** to restore the current production bundle or **Versions and builds** to stage an eligible build.

For a new private storefront, **Register sandbox store** is available to the signed-in Instance Owner who owns the source and staged its latest successful manual revision. In a client account they own that account too. The owner needs the registration, deploy, preview and store grants. While somebody else owns the organization, those come with a role in it. Automatic builds must be off. The sandbox must be unbound and the testing declaration must name an unregistered store. Review the exact domain before confirmation. This creates the local store record only. Neither binding changes. Verify the store type and finish private credential setup before selecting the store.

**Domains and verification** reads the current recorded state. Incomplete operations are retried by the domain worker. If a check has been waiting for more than two hours without a recorded update, ask the instance operator to check that worker. Refreshing the page never requests a certificate or rewrites DNS.

Under Store connections, review the current production and sandbox domains independently. A manager with the store grant and access to the account’s store rows can choose an existing destination by domain. A development store carries an explicit label. Review the destination and the affected placement before confirming. Only the selected placement changes. On a packaged site, automatic builds can reapply the manifest’s testing store. Check the manifest before changing the sandbox connection. Reopen the section to check both after applying.

The service reads up to 101 destinations without caching. A list over 100 or repeated store domains disables changes. Both current connections remain visible. A change to any option since review invalidates confirmation. The selector exposes a short key and a display label. It omits token references. Registration, credential updates and store-level settings are separate operations.

## Wholesale

The application queue requires both app reads in the same account. Only the store's bound applications appear. The detail view excludes sealed fields and values. A merchant needs create on data and execute on `app:deployables/wholesale` to record an approval, rejection or subsequent revocation of an approval. Cluster operators cannot decide. Decisions are append-only and do not create buyer accounts or grant store access. An email goes to the applicant only where the store has chosen one.

### Work without the screens

Everything below can be done with `os-deploy`, signed in as the person who does it. A step needs a person of the store's organization with the grant above and `MEMQL_GENERATED_CHANGES` on. An operator of the instance is offered no step, and is not shown the terms, the MAP policy, the price sheet, the rules, the acceptances or the terms checks: the page says so, and so do the export's file and answer (`notShown`). Each command reads the current page first and takes a step only when that page offers it.

- `os-deploy wholesale-application --id ID` shows one application: the `decision`, the buyer's `access`, the `emails` to the applicant, the `steps` open to you now and the `record` of what was decided, checked and accepted.
- `os-deploy wholesale-decide --id ID --decision approve|reject|revoke` records a decision and shows the application as it stands then.
- `os-deploy wholesale-record --id ID --what WHAT` records what you checked or did elsewhere. `terms-checked`, `terms-signed`, `contacted` and `contact-failed` need `--reference`, the short code of the evidence. `access-verified`, `access-failed` and `access-retry` are about the buyer's access in the store.
- `os-deploy wholesale-document --site ID --kind terms|map|price-sheet --version LABEL --file FILE` saves a new version of a document from a text file of at most 32,768 bytes. The page takes only 4,096.
- `os-deploy wholesale-program --site ID` shows the documents and the rules. `--terms optional|checked|signed` says what an approval needs first, and `--follow-up on|off` turns the record of contacts on or off.
- `os-deploy wholesale-work --site ID` lists what waits for you, one next step for each application.
- `os-deploy wholesale-emails --site ID` shows what applicants and buyers are written with, and changes it.
- `os-deploy wholesale-send --id ID` sends one applicant the email their application stands for now, or sends it again.
- `os-deploy wholesale-export --site ID --file FILE` writes every application with its decision, record, notice and emails, and the current documents, to a new file. Run it as a person of the store's organization to have the documents, acceptances and checks in it. A record holds the latest four of each kind of entry, acceptances among them, and every decision with the latest eight checks of access. It says when older ones are left out; all are kept in the instance. Keep the file safe: it names people.

### Tell the team of a new application

A store's team can be told of each new application by one email to one address. It gives the company, the applicant's name and email address and the time. It holds no value of the store's own fields, sealed or not.

1. Put the sender in the organization's email files and run `os-deploy email-apply`. Note the sender's id. Its address must differ from the team's.
2. Run `os-deploy wholesale-settings --site ID --store ID --applications open --team-email ADDRESS --team-sender ID`. Submissions that already wait for a decision are told of too, the oldest first.
3. To stop the emails, run it with `--team-email none` and with `--applications` as the store has it now, `open` or `closed`. Submissions are still saved. Name the address again and the team is told of those that came in between.

Only an owner or developer of the instance can name the address. While somebody else owns the organization, the Instance Owner needs a role in it first.

A check on the workbench runs every two minutes and sends one email at most, for all stores together. So a crowd of submissions at one store cannot use up what the email provider lets the instance send. The stores take turns, and a team hears of its submissions in their order. `os-deploy wholesale-applications` and `os-deploy wholesale-application` show the `notice` of each submission, or an empty one when it has not come to it yet.

| Status | What it means | What to do |
| --- | --- | --- |
| `held` | No email went, or the provider could not process it. It is tried again by the next check, then after longer waits of up to 15 minutes. When it is `busy` the provider asked for a wait. It is kept to, for an hour at most, and no store's email goes before it is over. The store's later submissions wait until the email goes or this submission is decided. Each that is `refused` or `unavailable` holds them up for a day at most. | See the reason. For `connection`, connect the email provider. For `sender`, name an active sender of the organization. For `refused`, check both addresses, the sender's domain and the provider's access key. `busy`, `unavailable` and `unprocessed` usually pass by themselves. |
| `unknown` | The provider's answer was lost, so the email may have gone. The provider is asked about it for a day. | Wait. |
| `sent` | The provider took the email. Its delivery report is awaited for two days. | Nothing. |
| `delivered` | The report says it arrived. | Nothing. |
| `undelivered` | The report says it did not arrive, and the reason is the provider's word. Or the provider could process neither of two emails: `unprocessed`. | Tell the team yourself and check the address. |
| `unreported` | No report came. | Check that `os-deploy email-feedback` is set up. It takes the reports of the one organization it names. |
| `unconfirmed` | Nobody can tell whether the email went. It is never sent again. | Tell the team yourself. |
| `notNeeded` | The submission was decided first. | Nothing. |

When a person has to act, or a held email has kept a submission waiting for a day, the workbench logs `wholesale: a store's team was not told of an application` with the store and the application's id. It does so once, and again when the reason changes.

An email address has one open application for each store. The same address again is thanked and nothing is saved or sent. After a rejection or a revocation it can apply again. A company or a name that could be read as a web address is left out of the email. So is an email address that has an apostrophe, an `&`, accents or other unusual characters, that has a part such as `www.`, or that is at no public domain. The email gives the application's id, so look it up there. The team's own address has to be a plain one too.

### Write to applicants and buyers

A store can write four emails. Their words are the organization's own templates, never the app's.

| Email | When it goes | Its link |
| --- | --- | --- |
| `terms` | After an application, while `wholesale-program --terms checked` holds and the terms and the MAP policy are saved. | `{{fields.termsUrl}}`: read both and accept them. It opens for 30 days, once. |
| `approved` | After an approval, once access was verified in the store and a price sheet is saved. | `{{fields.priceSheetUrl}}`: the current price sheet. It opens for as long as the buyer has access. |
| `rejected` | After a rejection. | |
| `revoked` | After a removal, once it was verified in the store. | |

1. Put a template for each email in the organization's email files with `"purpose": "transactional"` and `"status": "ready"`, and run `os-deploy email-apply`. Besides its link, a template may show `{{fields.companyName}}`, `{{fields.applicantName}}`, `{{fields.signInEmail}}`, `{{fields.storeName}}` (the organization's name) and, in `terms`, `{{fields.termsExpiresOn}}`. One that shows anything else, or leaves its link out of the text or the HTML part, is refused.
2. Save the documents with `wholesale-document`, and set `wholesale-program --terms checked`. A store that asks for a `signed` copy sends no terms: a click is no signature.
3. Run `os-deploy wholesale-emails --site ID --sender ID --terms-template ID` and so on. An owner or developer of the instance can, and so can a person of the store's organization with the decision grant. `--statement` words the sentence an applicant accepts. An option left out keeps what stands, `none` clears it, and `--sender none` writes to nobody.
4. Turn the site's forms and reads on with `shopper-forms`. The links open `/wholesale/terms?t=…` and `/wholesale/price-sheet?t=…` on the site, whose pages use the read `wholesale/terms`, the form `wholesale/acceptance` and the read `wholesale/priceSheet`.

An email goes by itself for what happens after it was chosen, within 30 days. For anything older, or to send one again, use `wholesale-send`: it goes with the next check, and the links in the ones before it stop working once it has gone. A check runs every two minutes, between those of the team's notices, and sends one email at most, for all stores together. The stores take turns in the order chance says. The same status words as below tell what became of each email, with three more: `suppressed`, because the address bounced, complained or was blocked, and `held` for `template` (it is no longer one that can be sent) or `site` (the site is not live). `asked` waits for its turn. An address that is refused for good ends the email as `undelivered` for `refused`: it is not tried again until somebody uses `wholesale-send`. A refusal of the store's own key or sender keeps the email `held`. An application that a person already recorded as contacted about the same step gets no email by itself.

An acceptance is one entry in the application's record: the name that was typed, the sentence, the digests of both documents, when, from which address and browser, and the digest over all of it. It stands as the check of the terms, so the application is ready to decide. A new version of either document needs a new acceptance until the application is decided. Nothing deletes an application, an acceptance or an earlier version.

The address in an application is whatever somebody typed. Only the link in the email shows that the applicant reads that mailbox, so an acceptance through it is the one proof the app has. A company or a name that could be read as a web address is left out of the emails. The links are secrets: the app keeps only their SHA-256, and no log or answer holds one.

### Review terms and track manual follow-up

The same merchant grant lets staff keep versioned terms, a minimum advertised price (MAP) policy and a price sheet in the wholesale section. Save each document as plain text with a short version label. A replacement needs both a new label and changed text. The current text and recent version digests appear in the merchant review. Saving a document leaves the storefront, prices and intake unchanged.

After saving terms and the MAP policy, choose **Require manual verification** to make a staff check a prerequisite for approval. Open a submission, compare the versions to evidence held separately, and choose **Record a manual terms check**. Enter only a non-sensitive case reference. The record preserves both document digests, the staff member and the time. It collects no shopper signature. An applicant who accepts through the emailed link needs no such check. Changing either document requires a fresh check for pending approvals. Price sheet changes and earlier decisions are independent. **Make verification optional** lifts the requirement and preserves the history.

**Track manual follow-up** enables staff to record a completed or failed contact attempt for a pending terms check or after a decision. Follow up outside the app, then record the outcome using a case reference. Leave names, contact information, links and secrets out of references. Recording it sends no message and cannot verify delivery. After a failure, retry separately and record the outcome. A later decision or access check can require another follow-up.

Changes are off when `MEMQL_GENERATED_CHANGES` is off. Keep this reader and the wholesale decision handler together on all nodes. An older handler would ignore the manual approval rule. Reopen a stale review to see the latest store binding, documents and actions before trying again.

### Work through merchant priorities

**Wholesale priorities** gives a merchant with the decision grant one next step per open application. It covers the latest 1,000 submissions for the active store. Removal checks come first, followed by setup checks, staff follow-up and application review. A failed check takes priority within its group. Each group starts with the oldest application. A missing terms check can return after a document changes. When the required evidence is complete, the next read advances the application to the next task or drops it from this list.

Use **Next** for the next 25 tasks and **First** to start over. Open a task to check the current evidence and confirm a permitted action. If the task has changed since the previous page, reopen the queue. The queue does not change store access or contact applicants.

### Find applications by stage

Open **Wholesale applications**. **All applications** keeps the original newest-first list and access to older pages. Merchants with the decision grant can choose a **Stage**. **Ready for review** lists undecided submissions oldest first with their wait at the last read. **Approved**, **Rejected** and **Revoked** show the latest submissions first. An approval and a verified grant of buyer access are separate facts.

Filtered lists show 25 matches per page and count each current decision once for this account, website and store. They cover the latest 1,000 submissions. When more exist, a notice directs you to **All applications** for older submissions. Back restores your filter and page. If the last application on the preceding page leaves the selected stage, reopen the list. Contact fields are available only when inspecting one authorized application.

### Check buyer access after the decision

In **Wholesale applications**, inspect one application and review the proposed decision. Approval opens a pending check. Revocation opens a removal check even if nobody recorded the initial setup. Existing approvals and revocations follow the same rule. Rejection is final.

1. Open **Pending buyer access checks**. Verify the business and buyer independently. The application email is unverified. In the bound production store, perform any authorized setup or removal and check the resulting access there.
2. On the application, choose **Record verified access** or **Record verified absence** as appropriate. Review the website, business and statement before confirming. Cancel leaves the log untouched.
3. If the external change failed, record the failed setup or removal. Check **Failed buyer access checks** for follow-up. Reopen the check to return it to pending, retry separately at the store, then record what you verified. If the store already shows the expected access, record that result directly. Treat a failed removal as potentially active access.
4. Inspect **Wholesale applications** again to see the decision, buyer access status and timestamps. These are staff reports. The app itself never contacts the store. A worker of its own does, where the operator has set one up (below). A verified result lets the email about it go, where the store has chosen one. It stores no additional buyer identifiers.

Both check lists require the same merchant access as decisions. They filter each page of up to 50 applications separately. A page with no matches can still have older applications. The application detail shows the decision history and most recent log entries. The complete append-only log keeps the acting person and server time. After a stale review, reopen the application and recheck the store.

The server accepts only the next valid transition for the bound account, site, store and application. New access outcomes require the expected log position. Concurrent changes compete for the same position. With `MEMQL_GENERATED_CHANGES` off, the lists remain readable by authorized merchants and new entries are disabled. Keep the updated reader when pausing changes so it understands recorded outcomes.

### Let a worker change the store

With a worker, an approval sets the tag `memql-wholesale` on the buyer's customer in Shopify and a revocation takes it away. The worker reads the result back, and the application shows `Access verified`, `Access setup failed` or `Absence verified`, `Done by the store's worker`. The tag gives no price by itself: key an automatic discount on it, conditioned on the customer, never a discount code.

1. In the Shopify organization that owns the store, make an app with `write_customers` and no other scope, and install it in the store. Shopify also asks for access to protected customer data, for the email address.
2. In a separate container beside the workbench, run the node image with the argument `wholesale-access`. Only this container mounts the app's `client_id` and `client_secret`, as one JSON object at `/etc/wholesale/credentials`. Give it no database configuration and no session. Never mount that file on the API or another node.
3. Give both containers one shared memory volume, the same non-root user id, `MEMQL_WHOLESALE_ACCESS_DIR` (a directory in the volume, which either makes) and `MEMQL_WHOLESALE_STORE` as `account/store/shop.myshopify.com`. Run one workbench: a second one's worker could act on a list up to five minutes old. One worker serves one store.
4. A live shop is refused until the worker's own container has `MEMQL_WHOLESALE_LIVE_SHOP=on`, which then refuses a development shop. Try it on a development store first.

Every two minutes the workbench writes down the checks that wait, and records what the worker verified. The worker looks every half a minute. An outage or a lost answer leaves the check waiting, and it is done again: a tag that is there is not added twice. When the store refuses, the check fails with a reason. Put it right and run `wholesale-record --what access-retry`. A check that the worker has not finished within an hour leaves one line in the workbench's log at every pass: look at the worker. At its start the worker also says in its own log when it cannot reach the store or may not write customers.

| Reason | What to do |
| --- | --- |
| `email_unverified` | The customer at that address never proved it is theirs. Ask the buyer to sign in once with a code from their email, or verify the customer in the store. |
| `customer_refused` | The store made no customer for the address. Make one in the store. |
| `tag_refused` | The store did not take the tag, or did not let it go. Look at the customer there. |
| `access_denied` | The store denies the app. Check that the app is approved for customers' data and still has `write_customers`. |

Anybody can type somebody else's address into the form. So the worker takes an approval only when the terms were accepted through the link in the email to that address, and tags a customer only when the store holds the address as verified. An application whose terms a person checked, or that needed no terms, stays a check for a person, as does the removal of access a person gave by hand. The removal of an application whose customer, or address, is approved by another application waits and leaves the tag: it is done once that one is removed too. A buyer with no customer yet gets one, which belongs to whoever then signs in with the address. This proves the mailbox and not the business: before approving, check that the address is one the business really uses.

An approval waits while an earlier removal of the same address is not over. To stop the worker, take its container away: the checks go back to people.

## Optional product reviews

Reviews default to off. Exercise the schema twice in a disposable database, then install `deployables/reviews.sql` on an approved instance. Enable `MEMQL_PRODUCT_REVIEWS=on` on the API alone for private management. Keep both review switches off on the sites node while checking the merchant queues. Empty queues are valid. No display policy is required for private use.

The sites node needs its own `MEMQL_PRODUCT_REVIEWS=on` for public reading. Receiving reviews also requires `MEMQL_REVIEW_LINKS=on`. Before enabling intake, arrange a trusted paid-order source, suppression checks, a delivery process and an approved retention and erasure process. Do not log query strings. There is no sender, paid-order reader, image handling or import job here. No public or administrative endpoint issues links.

**Review work** shows invitation totals for the selected account, website and bound store when the receipt table is installed. Only moderators can see this section. It exposes no buyer, order, link, receipt or delivery controls.

The internal `reviewdue` worker and preview share a three-day catch-up window after the configured delay (14 days by default). One paid product per order qualifies. A later subscription delivery can qualify only after a confirmed failed request expires. The worker requires internal origin, the review and link switches, `MEMQL_REVIEW_INVITATIONS=on`, current merchant authorization, a live binding, an approved sender and template, and a trusted paid-order and delivery adapter. No production adapter, schedule or public issuing endpoint is registered. Keep invitations disabled until operational and privacy review.

The adapter must resolve suppression and the same order recipient immediately before handover, provide opt-out, and deduplicate by the supplied key. The worker persists an encrypted retry envelope under the installation key before handover. A confirmed failure permits retry after 15 minutes with the original link and expiry. An uncertain handover allows only a receipt check. A confirmed send activates the buyer link for the remainder of its original 30 days. Completion and skipped delivery clear the envelope. Each authorized scan clears expired envelopes for its scope. A paused installation needs a separate expiry cleanup before retirement. The isolated buyer test uses synthetic orders and a captured transport.

The request record binds one opaque paid-line digest to its account, website, store, product and issue time. Store only the SHA-256 digest of a random 32-byte base64url token. A verified request accepts edits for 30 days from issue until publication or removal. Editing a declined review returns changed text to the waiting queue. A submitted request for the same product supplies verified buyer evidence. The draft read is private. Submitted contact addresses are discarded.

- **Review priorities** is for merchant moderators. It shows unresolved flags first, then correction requests, then reviews awaiting a decision. Each review appears once. Ordering within each group starts with the oldest task and ignores ratings. Open the current revision to record a decision or resolve a follow-up. A visibility change alone leaves flags open. Resolve a waiting review’s flag and it returns to the moderation group. If the previous page changed, restart from the first page.
- **Waiting for review** shows the oldest submissions first and their age at the last read. **Published reviews** and **All product reviews** use newest submission first. The totals cover all pages for the current account, website and store. Rows show a headline when available, the product, rating when supplied, and submission time. Open a review to see the full text.
- **Declined reviews** and **Removed reviews** list the newest submissions first. Purchase verification requires a submitted, verified request linked to that review in the current account, website and store.
- **Review follow-up** lists open flags and correction requests, oldest first. Changing visibility leaves the follow-up open. Check the decision history before choosing **Resolve follow-up**. Resolution records a decision and keeps visibility unchanged. An edit starts a new revision and leaves earlier flags in the decision log.
- **Review settings and readiness** shows the current display policy, website and shopper read readiness, queue totals and your moderation rights. A merchant moderator who is both the named removal approver and authorized to publish can confirm **Hide published reviews**. The change pauses public display for the current store and records the actor and time. The policy must be restored separately. No review text or decisions are deleted.
- **Review decision log** shows decisions newest first. Inspect an entry to compare its recorded revision with the review’s current revision and status. Choose **Open** on **Current review** to read it again with current permissions. Back returns to the decision. If the store binding changes, the earlier decision cannot open a different store’s review.
- Use **Search** in any review list to find a title or product. The decision log also searches the action and reason. Use up to 80 characters on one line. The match ignores case and treats `%` and `_` literally. Totals and pages use the same filter across the active store. Back restores your search and page. **Clear search** starts over. Search excludes review bodies, authors, moderators and contact fields.
- For actions that require a reason, check the current text against the reason description. Apply the same standard at every rating. A low rating or a poor experience alone does not justify withholding a review. The confirmation shows the revision, text and intended effect. Reopen the review after a conflicting edit.
- The queue requires read access to Deployables and data plus execute on `app:deployables/reviews`. Decisions require update on data and a merchant session. Cluster operators can inspect but cannot decide. Only the named removal approver may remove published text. Policy rows bind the canonical account ID, short site and store IDs and short approver ID. The absence of a policy denies removal and hides all public reviews.
- The decision log pages through every decision. A review detail includes the latest 50. An edit to the review text, author, product or rating returns the review to waiting. A correction request and a flag are recorded for follow-up. Neither sends mail.
- Public reading also requires shopper forms, the live binding, a matching store policy with display enabled and a published decision. The public projection excludes internal identifiers and moderation history. Never import a published state or an old approval for new text.
- To roll back, turn the optional feature off on both nodes and retain the tables. Recheck the public read, merchant grants and absence of controls in a restricted session. Never drop records as part of a rollout.

Keep search terms private. The generated interface holds them only in memory and sends them in the body of the authorized `deployableSection` list read. The optional argument is named `searchKey` because the Engine redacts values logged under argument names containing `key`. A secret annotation would also change discovery for the entire operation. Never log raw request bodies or SQL parameter values. Details and decisions use their own scoped identifiers and revisions. They receive no search argument.

Run the disposable tests with `make test`, `make test-web` and `make test-live`. The storefront fixture in `TestWholesaleIntakeLive` exercises both queues, a restricted session, revocation and public display.

### Prepare merchant work and verify its outcome

In **Wholesale intake**, publish the current documents and choose whether signed evidence is required. In the selected application, verify the external signed agreement first and enter its case reference. Keep names, contact details and signed files out of this field. Recheck after any document revision. An attestation records a staff check of existing evidence. The website does not collect a signature.

The generated actions prepare access changes and notices for staff. They stay held until a provider is connected. Withdraw a stale instruction or suppress the notice when appropriate. Verify access before preparing an approval notice and verify removal before preparing a revocation notice. A failure requires review before a retry. When a provider outcome is uncertain, reconcile the existing receipt before making another attempt.

### Protect review records

The named removal approver also needs current review and publication rights. The platform operator can leave both functions disabled. With `MEMQL_REVIEW_EXPORT=on`, **Review settings and readiness** offers a confirmed JSON download of the bound store's reviews, decisions, policies and request dates. Keep the file private. A snapshot over 4 MiB is refused. Delivery data and credential digests stay out of the file.

With `MEMQL_REVIEW_ERASE=on`, verify the writer's request first. Select the individual record in **All product reviews**, review the consequences and confirm only the intended record. Erasure withdraws it permanently, clears the name, title, text and rating, and closes its buyer link. The decision history and a duplicate-prevention record remain. Erasing a record does not change previously downloaded files or backups. Both switches default to off.
