# Generated website management

The app description in `interface/web/app/src/builtin/apps.json` controls the navigation and action groups. Each read resolves the signed-in person, session account, membership and current grants. Confirmation reads the page again, checks the supplied revision and accepts only an action offered by the server. Keep `MEMQL_GENERATED_CHANGES` off to disable changes. The release, source and settings operations keep their existing grants. Whoever came in by the link of an invitation confirms no change until they have signed in once by email or through the directory. A change can make an access code, which goes on without its person.

## The team and its roles

There is one organization, with one Owner. The Owner and the Managers may do everything but what is the Owner's alone. A member has at least one role, and may do what their roles give and what is ticked for them alone. The Owner and the Managers run these commands, signed in as themselves:

| Command | What it does |
| --- | --- |
| `people` | Lists everybody with their place: owner, manager or member. A member has their roles beside it. `removed` are those who can still be brought back, and `leaving` those who go because their Manager is gone. |
| `person-roles` | Lists the roles: what each gives, and who has it. |
| `person-role --person ADDRESS --role ROLES` | Gives a member these roles in place of the ones they had, and says what they gain and lose. When money that was given to them alone would end for good, it names that and changes nothing, unless `--let-money-end` is there. |
| `person-invite --email ADDRESS --role ROLES` | Adds somebody new with these roles, and prints a link for their first passkey. |
| `person-remove --person ADDRESS --check` | Changes nothing. It says what a member loses, what goes on without them, which settings keep their address, and how many sign-ins, connections and open invitations of theirs end. It prints the `revision` for the next command. |
| `person-remove --person ADDRESS --revision REVISION` | Takes the member off the team. All that lets them in ends at once and for good. When something has changed since the look, it removes nobody, so look again. |
| `person-return --person ADDRESS --role ROLES` | Brings somebody back within thirty days, with these roles. When a role lets them connect repositories, automatic builds that are read with their GitHub connection go on again. |
| `person-link --person ADDRESS` | Prints a link for another passkey, for [somebody who lost theirs](#when-somebody-loses-their-passkey). |
| `my-access` | Says who you are on the team, your roles and what you may do. Anybody runs it. |

`ROLES` is a role by its name or its id, or several with commas between them, as in `--role "Developer,Marketing"`. Nobody changes their own roles, and a Manager gives only what they have. The roles themselves are made and changed in People.

A Manager is removed by the Owner alone, with a passkey, on the page `/identity/manager` of the instance.

`owner-access`, and `person-roles` with a flag, change nothing on such an instance, and say so. They are for one where the older roles decide.

## People and roles

This part is for an instance where the older roles decide, with `MEMQL_PLACES=off`.

Every step works by command, for the person it belongs to. Anybody with a sign-in runs the commands with `memql-owner`, for example `bin/memql-owner deploy -identity https://identity.DOMAIN people`, and signs in with a touch: its [page](../cmd/memql-owner/README.md) has the rest. It says who signed in before the command runs, and the instance decides what that person may do. The commands work on the instance's main organization. `--account ID` names a client's.

| Command | What it does | Who runs it |
| --- | --- | --- |
| `people` | Lists the organization's people with their roles, and who has a sign-in and is outside it. | Either owner or an Admin |
| `person-role --person ADDRESS --role ROLE` | Gives a role in place of the one the person held. Their other groups stay, and the answer names them. | Either owner or an Admin |
| `person-remove --person ADDRESS` | Takes the person out of the organization. | Either owner or an Admin |
| `person-invite --email ADDRESS --role ROLE` | Adds a sign-in and the role, and prints a link for the first passkey. | Whoever runs the instance |
| `person-link --person ADDRESS` | Prints a link for another passkey. | Whoever runs the instance |
| `person-roles` | Sets up the roles below, once. | Instance Owner |
| `owner-access --person ADDRESS --state on` | Opens the three apps below to the Organization Owner. | Instance Owner |
| `my-access` | Says what is open to the person who runs it. | Anybody |

A manager gives and takes only roles below their own, and never their own. Only one of the two owners gives a first role to somebody who has a sign-in already. The Instance Owner can do everything in the organization, also where somebody else owns it.

What `admin`, `developer` and `member` open depends on who owns the instance. Where one person holds both owner roles, they are roles of the instance too. Where two people hold them, they open none of the three apps below and change no website, and an `admin` manages the organization's people. Give the roles below for the apps there.

### Roles that open one app

| Role | What it opens |
| --- | --- |
| `wholesale` | Reads a store's applications, and approves, rejects or revokes them. It does not reveal sealed fields or change the store's settings. |
| `reviews` | Reads the reviews, and publishes or declines them. Hiding all reviews, and exporting or erasing a writer's data, also need the right to publish the website. |
| `email` | Reads and changes the organization's senders, audiences, templates and journeys, its sign-up forms and its link host. |

Somebody can hold several, as in `--role wholesale,email`. Beside them the person is a viewer of the organization, and reads what any viewer does. Each role is a group of the organization with that name, such as "Wholesale only", and the group holds the grants. Leave the names as they are, because the commands know the groups by them. The Instance Owner needs none of them. Somebody who helps run the instance as its developer or admin cannot get one of these roles, and decides on no application or review, whatever they hold.

The Instance Owner sets them up once for each instance, with `person-roles`. An Organization Owner who is somebody else can run it first: then it makes the groups and prints the command the Instance Owner runs next, with the ids of the groups.

The Organization Owner opens none of the three by being the owner. Nobody can give an owner a role, so the Instance Owner runs `owner-access` for them. It belongs to the person and outlasts their ownership, and no command shows it. So turn it off with `--state off` before the organization gets another owner. Turning it off works for anybody, also afterwards.

### When access is taken away

| What is taken away | When it ends |
| --- | --- |
| `wholesale`, `reviews` or `email` | At the person's next request, also where they are signed in already. |
| Their place in the organization | At the next request, except as in the row below. Connections they have open are closed within seconds. |
| `admin`, `developer` or `member`, where one person holds both owner roles | At once for every new connection. One that is open can keep the role for up to 5 minutes. |

In the last case these are roles of the instance too, and the Engine checks an open connection every 5 minutes. A command makes a new connection each time.

Somebody who is removed keeps their sign-in on the instance. It opens nothing of the organization.

### When somebody loses their passkey

1. The Instance Owner runs `person-link --person ADDRESS` and gives the link to that person alone. Whoever opens it first signs in as them. It works once, for 15 minutes.
2. The person opens the link in their browser and makes a new passkey. Their roles are as they were.

The lost passkey still signs in until somebody removes it, on the page `/passkeys` of the sign-in address: the person themselves, with the new passkey, or the Instance Owner, who finds the person there by their address. If somebody else may have the lost one, remove it first. Only what the person opened with another passkey goes on: a lost device may be signed in by email as well. When the Instance Owner removes it, every sign-in of that person ends. Remove every other passkey there that the person does not know as well. Their personal tokens and badges stay: the Engine's `RevokeUserToken` and `RevokeBadge` end those that the person does not know. Nobody can give an Instance Owner such a link, so they [prepare for it](../interface/identity/FIRST_OWNER.md#when-a-new-owner-cannot-sign-in).

## Add a repository

Open **Deployables** in the destination account and choose **Repositories**. This works even before the first website exists. Registration requires account membership with content access, read access to Deployables, Pipelines and data, create access to data, and execute on `app:pipelines/repositories`. Generated changes must be enabled.

**Your recent sources** shows up to five of your active package IDs in this account, ordered by the most recent update. It includes sources with no websites. Reopen **Repositories** after registering to check the ID and automatic build setting. The list omits repository addresses and connection details.

1. Enter a **Package ID** of up to 64 letters, digits, underscores or hyphens. Use a stable ID for this source. Enter the **GitHub repository URL** in the form `https://github.com/owner/repository`. Leave out credentials, a trailing slash and the `.git` suffix.
2. Leave **Branch or tag** blank for the default branch or enter the desired ref. For **Connection**, use **Public repository** for anonymous access or choose one of your own active saved connections. Never paste a token into the form.
3. Choose **Review repository**. Check the package ID, repository, ref and connection. Review makes no provider request and reserves no ID. **Cancel** returns to the inventory.
4. Choose **Confirm change**. The server rechecks access and the reviewed values, then verifies the repository and project before registering it. If access or a connection changed, reopen the form and review again. Retrying the identical registration preserves the existing package. A different source needs a different available ID.

A new package starts with automatic builds off. Registration creates no website, starts no build and publishes nothing. Choose placement and deployment separately.

### Who looks after a repository

Whoever added a repository looks after it: they check, archive and restore it, place its websites, run its hosted pipeline and turn its automatic builds on and off. The Instance Owner does the same with every repository of the instance's own organization. The notices of its hosted pipeline go to whoever added it.

A repository is read with one person's GitHub connection, whoever asks for the check or the build. Nothing else is read with it. It is the connection of whoever added the repository, until somebody connects the repository with one of their own. It counts while its person has a technical role. Everything about a protected platform repository goes by that person's access at GitHub, and stays with them.

### Create private placements

Open **Repositories** and choose **Package placements**. This lists up to 100 active repositories in this account: those with automatic builds off that you [look after](#who-looks-after-a-repository) or whose connection you can change, and every one that you can [connect again](#when-a-connection-ends). Placement requires the registration permissions above, sandbox membership and both deploy and preview grants. Open a package and choose **Analyze package**. Confirm to read its latest revision and inspect its destinations.

Review the revision and hostnames for up to eight static sites, single-page apps or storefronts. A manifest slug selects the hostname under this instance. An app without a slug gets a generated hostname. Choose one missing destination or all missing destinations. Existing websites are skipped. A private draft does not serve the public, attach a store or activate a custom domain. Connect storefronts separately in **Store connections**. After a partial placement, analyze again for the remaining destinations. Check inventory after any failed build because a draft may already exist.

## Check or recover a repository connection

Open **Repository connection** for a repository that you added or that is read with your connection. The Instance Owner can open it for every repository of the instance's own organization, and everybody else with these grants once the connection [has ended](#when-a-connection-ends). You need account membership and content access, read access to Deployables, Pipelines and data, and the deploy and repositories grants. Switching connections also requires update access to data. Only your own active GitHub connections appear. An unavailable connection may have been revoked or may fall outside the first 50 saved choices.

1. Choose **Check current connection** to verify the tracked branch or tag and record the latest revision. It is offered to whoever connected the repository. Everybody else reads that the connection is somebody else's, and can choose one of their own. Reading the page alone makes no provider request.
2. For a private repository, choose a saved connection. If a replacement is needed, use the existing private setup with `os-deploy credential --label NAME` as the same person on this instance. Supply secrets through the tool’s protected environment. Reopen the page and review the new choice. Never enter a token in a repository address or a label.
3. For a public repository, you may choose **Use public access without a saved connection**. The system checks anonymous access before removing the package reference. Protected platform repositories require a saved connection with current provider write access.
4. Confirm the change and reopen the page to check the current connection. A failed provider check leaves the prior connection in place. A changed choice or source requires a fresh review.

The new connection applies to every website from this package. Verification leaves deployments and settings in place. Automatic builds retain their existing policy and may resume on the next scheduled check. Reconnecting an archived source leaves tracking paused. Finish active builds and hosted jobs before switching. You may recover a connection while an intact manual analysis awaits confirmation. Recovery leaves that analysis pending and keeps all saved credentials intact.

### When a connection ends

A connection ends when its person no longer has a technical role in the repository's organization, when they take it back, or when GitHub no longer accepts it or no longer shows the repository. The next scheduled check finds that out. The websites stay as they are. Changes to them are not built until somebody connects the repository again, and then automatic builds go on as they were set.

**Source and automation** and **Repository connection** say that it has ended, why and since when. **Package placements** lists every repository that you can connect again, also one that has no website. The Instance Owner and Developers each get one email about all the repositories that one check found that way and that they can connect. A Developer is not shown what another Developer added, so they are not told of it. That ends once the other one no longer has the Developer role, which suspending or deleting them does not take away. The Instance Owner is told of every repository. For an organization in which they have no technical role, the email says how many of its repositories need a connection. Somebody who has a technical role there connects them.

The workbench sends that email, from the address in `MEMQL_IDENTITY_BROWSER_FROM` when it is set there. Otherwise it takes the newest sender of the instance's own organization that is not turned off. While there is no sender or no email connection the email waits, and the workbench logs `pipelines: a source needs another GitHub connection, and not everybody was told of it`.

## Pipelines and repository tracking

Open **Pipelines and repository tracking** for a repository that you [look after](#who-looks-after-a-repository), with the Pipelines read grant and the repositories and deploy grants. The section identifies the existing repository and tracked ref. The latest package attempt supplies the saved manifest. A package failure shows its known phase and points to **Versions and builds**. A separate operator runner executes pipeline jobs.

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

## When automatic builds wait

An automatic build is the instance's own work, in nobody's name. It goes on when whoever added the repository gets another role or leaves. It stages versions in the sandboxes and publishes none.

No build starts by itself while the repository's connection [has ended](#when-a-connection-ends) or its organization is archived. Before each build of a protected platform repository, GitHub is also asked whether whoever connected it may write to it. Only that person can choose **Analyze latest source** for such a repository.

An instance builds one website at a time. A new revision that is found during another build waits for a later scheduled check, and loses no attempt.

A build that began by itself can also be interrupted: a permission was missing or could not be read at that moment, the source or one of its websites changed while it was built, or the build node was busy or restarted. While automatic builds are on, a later scheduled check begins it again and stages every website of the package again, up to three attempts in all for one revision. **Next attempt** says on that attempt in **Versions and builds** whether there is another. A revision that cannot be built is not begun again by itself. That includes a build command that failed for a reason elsewhere, such as a package registry that did not answer, and a website whose build takes longer than fifteen minutes. Correct it in the repository, or use **Retry analysis from latest source**.

## Recover a pending build

A package can wait for confirmation across scheduled checks. In **Source and automation**, find the waiting revision. Open that attempt in **Versions and builds**. If the package has a later observation of a different source revision, an operator with the deploy and repositories grants can review **Discard stale analysis**. Check both full revisions and the automatic build setting. A current analysis stays available for its ordinary placement review.

If you look after the repository, you can use **Cancel pending analysis** on an analysis that somebody started manually, with the same grants as repository tracking. Automatic builds must be off. Use **Check upstream revision** in **Pipelines and repository tracking** after the analysis, then reopen it in **Versions and builds**. The cancellation option appears if the revisions match. It affects the selected package analysis only. Running builds and operator pipeline jobs continue independently.

Confirmation takes the same package lock as the build worker and checks the branch head again. A changed branch, package, website, or attempt invalidates the review. A successful discard marks only the selected attempt cancelled and keeps its report and snapshot. Existing candidates, production versions and store connections stay in place. With automatic builds on, the next scheduled check may stage a candidate according to the existing policy. With automation off, use **Retry analysis from latest source** to create a separate attempt and review it before staging.

## Store selection

**Store connections** checks the store record for each placement. **Configured locally** means the store has a recognized domain and the expected credential reference. This check never opens a credential, contacts the provider or verifies subscription status. **Private setup required** directs the owner to the separate setup flow. The page also flags missing versions. If the sandbox is empty, use **Production and sandbox** to restore the current production bundle or **Versions and builds** to stage an eligible build.

For a new private storefront, **Register sandbox store** is available to the signed-in Instance Owner once the latest manual revision of the source is staged. In a client account they own that account too, and they added the source and staged that revision themselves. The owner needs the registration, deploy, preview and store grants. Automatic builds must be off. The sandbox must be unbound and the testing declaration must name an unregistered store. Review the exact domain before confirmation. This creates the local store record only. Neither binding changes. Verify the store type and finish private credential setup before selecting the store.

**Domains and verification** reads the current recorded state. Incomplete operations are retried by the domain worker. If a check has been waiting for more than two hours without a recorded update, ask the instance operator to check that worker. Refreshing the page never requests a certificate or rewrites DNS.

Under Store connections, review the current production and sandbox domains independently. A manager with the store grant and access to the account’s store rows can choose an existing destination by domain. A development store carries an explicit label. Review the destination and the affected placement before confirming. Only the selected placement changes. On a packaged site, automatic builds can reapply the manifest’s testing store. Check the manifest before changing the sandbox connection. Reopen the section to check both after applying.

The service reads up to 101 destinations without caching. A list over 100 or repeated store domains disables changes. Both current connections remain visible. A change to any option since review invalidates confirmation. The selector exposes a short key and a display label. It omits token references. Registration, credential updates and store-level settings are separate operations.

## Wholesale

The application queue requires both app reads in the same account. Only the store's bound applications appear. The detail view excludes sealed fields and values. A merchant needs create on data and execute on `app:deployables/wholesale` to record an approval, rejection or subsequent revocation of an approval. The role `wholesale` gives both ([People and roles](#people-and-roles)). Do not grant create or update on data to a person directly: that opens it on the whole instance, sign-ins included. The Instance Owner decides too. A developer or an admin of the instance cannot. Decisions are append-only and do not send email, create buyer accounts or grant store access.

### Tell the team of a new application

A store's team can be told of each new application by one email to one address. It gives the company, the applicant's name and email address and the time. It holds no value of the store's own fields, sealed or not. The applicant gets no email.

1. Put the sender in the organization's email files and run `os-deploy email-apply`. Note the sender's id. Its address must differ from the team's.
2. Run `os-deploy wholesale-settings --site ID --store ID --applications open --team-email ADDRESS --team-sender ID`. Submissions that already wait for a decision are told of too, the oldest first.
3. To stop the emails, run it with `--team-email none` and with `--applications` as the store has it now, `open` or `closed`. Submissions are still saved. Name the address again and the team is told of those that came in between.

Only an owner or developer of the instance can name the address. While somebody else owns the organization, a developer needs a role in it first.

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

### Review terms and track manual follow-up

The same merchant grant lets staff keep versioned terms, a minimum advertised price (MAP) policy and a price sheet in the wholesale section. Save each document as plain text with a short version label. A replacement needs both a new label and changed text. The current text and recent version digests appear in the merchant review. Saving a document leaves the storefront, prices and intake unchanged.

After saving terms and the MAP policy, choose **Require manual verification** to make a staff check a prerequisite for approval. Open a submission, compare the versions to evidence held separately, and choose **Record a manual terms check**. Enter only a non-sensitive case reference. The record preserves both document digests, the staff member and the time. It collects no shopper signature. Changing either document requires a fresh check for pending approvals. Price sheet changes and earlier decisions are independent. **Make verification optional** lifts the requirement and preserves the history.

**Track manual follow-up** enables staff to record a completed or failed contact attempt for a pending terms check or after a decision. Follow up outside the app, then record the outcome using a case reference. Leave names, contact information, links and secrets out of references. The app sends the applicant no message and cannot verify delivery. After a failure, retry separately and record the outcome. A later decision or access check can require another follow-up.

Changes are off when `MEMQL_GENERATED_CHANGES` is off. Keep this reader and the wholesale decision handler together on all nodes. An older handler would ignore the manual approval rule. Reopen a stale review to see the latest store binding, documents and actions before trying again.

### Work through merchant priorities

**Wholesale priorities** gives a merchant with the decision grant one next step per open application. It covers the latest 1,000 submissions for the active store. Removal checks come first, followed by setup checks, staff follow-up and application review. A failed check takes priority within its group. Each group starts with the oldest application. A missing terms check can return after a document changes. When the required evidence is complete, the next read advances the application to the next task or drops it from this list.

Use **Next** for the next 25 tasks and **First** to start over. Open a task to check the current evidence and confirm a permitted action. If the task has changed since the previous page, reopen the queue. The queue does not change store access or contact applicants.

### Find applications by stage

Open **Wholesale applications**. **All applications** keeps the original newest-first list and access to older pages. Merchants with the decision grant and the Instance Owner can choose a **Stage**. **Ready for review** lists undecided submissions oldest first with their wait at the last read. **Approved**, **Rejected** and **Revoked** show the latest submissions first. An approval and a verified grant of buyer access are separate facts.

Filtered lists show 25 matches per page and count each current decision once for this account, website and store. They cover the latest 1,000 submissions. When more exist, a notice directs you to **All applications** for older submissions. Back restores your filter and page. If the last application on the preceding page leaves the selected stage, reopen the list. Contact fields are available only when inspecting one authorized application.

### Check buyer access after the decision

In **Wholesale applications**, inspect one application and review the proposed decision. Approval opens a pending check. Revocation opens a removal check even if nobody recorded the initial setup. Existing approvals and revocations follow the same rule. Rejection is final.

1. Open **Pending buyer access checks**. Verify the business and buyer independently. The application email is unverified. In the bound production store, perform any authorized setup or removal and check the resulting access there.
2. On the application, choose **Record verified access** or **Record verified absence** as appropriate. Review the website, business and statement before confirming. Cancel leaves the log untouched.
3. If the external change failed, record the failed setup or removal. Check **Failed buyer access checks** for follow-up. Reopen the check to return it to pending, retry separately at the store, then record what you verified. If the store already shows the expected access, record that result directly. Treat a failed removal as potentially active access.
4. Inspect **Wholesale applications** again to see the decision, buyer access status and timestamps. These are staff reports. The app never provisions a buyer, contacts the store, runs a retry or emails the applicant. It stores no additional buyer identifiers.

Both check lists require the same access as decisions. They filter each page of up to 50 applications separately. A page with no matches can still have older applications. The application detail shows the decision history and most recent log entries. The complete append-only log keeps the acting person and server time. After a stale review, reopen the application and recheck the store.

The server accepts only the next valid transition for the bound account, site, store and application. New access outcomes require the expected log position. Concurrent changes compete for the same position. With `MEMQL_GENERATED_CHANGES` off, the lists remain readable by authorized merchants and new entries are disabled. Keep the updated reader when pausing changes so it understands recorded outcomes.

## What a website's forms answer

A website posts a form of an app to `/_memql/forms/`, such as `/_memql/forms/campaigns/subscribe`. The visitor is sent to a page of the website: a thank-you page, or its `problem` page with the reason in the address, such as `/newsletter/problem?reason=closed`. The website writes the words for each.

| Reason | What it means |
| --- | --- |
| `invalid` | A field is missing, or what it holds is not allowed. |
| `too_large` | More was sent than a form takes. |
| `closed` | The instance does not have the app that the form belongs to. Trying again does not help. The website stays as it is, so give this reason a sentence of its own. |
| `failed` | It did not work. The visitor can try again later. |

A form can have more reasons of its own. For a reason that the page does not know, show the words for `failed`.

## Send a newsletter

A newsletter is one published email, sent once to the people of one audience who confirmed their address. It is run by command, and there is no screen for it.

1. Put the email in the organization's email files with the status `ready`, and run `os-deploy email-apply`. Note the ids of the template, the audience and the sender. `os-deploy email-status --account ID` prints the audiences' ids again.
2. Run `os-deploy email-people --audience ID --count` to see how many people there are and where they stand. Only the `confirmed` get a newsletter.
3. Run `os-deploy email-test --template ID --sender ID --to ADDRESS` with your own address, and read what arrives.
4. Run `os-deploy newsletter-send --template ID --audience ID --sender ID`. It sends nothing. It prints how many people get it, who is left out, the revision of the email, who it goes out as, how long it takes and a `confirm` value. It refuses an email with a tag, such as `{{fields.city}}`, that somebody on the list has nothing for, and one with `{{confirmUrl}}`: who gets a newsletter has confirmed already.
5. Run the same command with `--confirm` and that value. If the list, the email or the sender changed in between, nothing is sent and you look at it again.
6. Run `os-deploy newsletter-status --id ID` with the `journeyId` it printed to follow it.

| To | Run |
| --- | --- |
| Stop it | `os-deploy email-journey --id ID --state paused` |
| Let it go on | `os-deploy email-journey --id ID --state on` |
| Cancel the rest for good | `os-deploy email-journey --id ID --state archived` |
| Send it again to those it failed for | `os-deploy email-retry --journey ID` |
| See what became of every email | `os-deploy email-report --account ID` |

When the instance does not have Campaigns any more, newsletters and automations stop. Nothing of them is deleted. Once Campaigns is back, somebody has to turn each on again. For a newsletter the command first says to how many people it still goes, and changes nothing. Run it again with `--goes-to` and that number. The waits of an automation go on where they were. Whoever joined its list in the meantime does not get it.

An email is a newsletter once. Running the command again, on any machine, prints how it stands and sends nothing more. To send the same words again, save them as a new template. Each person is judged again at the moment their email goes, so somebody who unsubscribed after the start is skipped. Somebody who confirms after the start does not get it. A newsletter goes to 5000 people at most.

The instance counts no further than 5000. When a report reaches that, it says `atLeast`, its numbers are the least there can be, and it leaves out `noReport`, which it cannot tell.

Writing emails, lists and automations needs `app:campaigns/write` (execute), sending and turning an automation on or off `app:campaigns/send`, and setting up senders, link hosts and newsletter forms `app:campaigns/set-up`. Changing a sender that an automation that is on sends from also needs `app:campaigns/send`. Each also needs the right to change data in the organization. Reading the list and the reports needs `app:campaigns` (read). A Viewer of the instance holds none of these, also when they own the organization, until the Instance Owner grants them.

The workbench sends 60 newsletter emails an hour, or as many as `MEMQL_CAMPAIGNS_NEWSLETTER_RATE_PER_HOUR` says there. Azure Communication Services lets a new resource send 100 an hour in all, and the rest is left for automated emails, which go first, and for sign-in codes. Raise it only after Azure raised its limit. When Azure asks for a wait, for any email the workbench sends, newsletters wait that long, or a minute when Azure does not say how long. A wait never counts as a failed try. When Azure refuses the access key, the newsletter waits and tries one email every 15 minutes, and `newsletter-status` says so. It goes on by itself once `email-connection` has a key that Azure takes. A person whose email Azure refuses for good is tried once.

To learn how many people open a newsletter or follow a link in it, add `--track` to both runs of `newsletter-send`. `newsletter-status` then also prints `opened` and `clicked`. Each email counts once for each, and the count names nobody and no link. The unsubscribe and preferences links are not counted. Without `--track` nothing is recorded, and automated emails are never tracked. It needs three things first:

1. The privacy policy says that emails can record whether they were opened and which links were followed, who does it, what for and how to refuse.
2. In Azure, the sender's own domain has user engagement tracking on. Azure allows it only on a verified custom domain with raised sending limits.
3. The event subscription of `email-feedback` also sends `Microsoft.Communication.EmailEngagementTrackingReportReceived`.

Azure measures it with an invisible picture and by sending each link through an address of its own. Read `opened` as a rough guide: some mail apps load every picture by themselves, and others load none.

To add a person by hand, run `os-deploy email-add --audience ID --email ADDRESS`. The list's own automation emails them, and they are `pending` until they confirm. Their confirmation is what records their consent. So the list must ask for confirmation and its automation must be on. An address that unsubscribed, bounced or complained is refused.

`os-deploy email-people --audience ID --file PEOPLE.jsonl` writes the whole list, with addresses, to a new file only you can read. Delete it when you are done.

## Optional product reviews

Reviews default to off. Exercise the schema twice in a disposable database, then install `deployables/reviews.sql` on an approved instance. Enable `MEMQL_PRODUCT_REVIEWS=on` on the API alone for private management. Keep both review switches off on the sites node while checking the merchant queues. Empty queues are valid. No display policy is required for private use.

The sites node needs its own `MEMQL_PRODUCT_REVIEWS=on` for public reading. Receiving reviews also requires `MEMQL_REVIEW_LINKS=on`. Before enabling intake, set up the invitations (below) and an approved retention and erasure process. Do not log query strings. There is no image handling or import job here. No public or administrative endpoint issues links.

**Review work** shows invitation totals for the selected account, website and bound store when the receipt table is installed. Whether invitations are on is in the review settings. Only moderators can see this section. It exposes no buyer, order, link, receipt or delivery controls.

The internal `reviewdue` worker and preview share a three-day catch-up window after the configured delay (14 days by default). Each paid product of an order qualifies once, with its own link. A later subscription delivery can qualify only after a confirmed failed request expires. The worker requires internal origin, the review and link switches, `MEMQL_REVIEW_INVITATIONS=on`, current merchant authorization, a live binding, an approved sender and template, and a trusted paid-order and delivery adapter: `review_invitations.go`, on the workbench's schedule. No public issuing endpoint is registered. Keep invitations disabled until operational and privacy review.

The adapter must resolve suppression and the same order recipient immediately before handover, provide opt-out, and deduplicate by the supplied key. The worker persists an encrypted retry envelope under the installation key before handover. A confirmed failure permits retry after 15 minutes with the original link and expiry. An uncertain handover allows only a receipt check. Its link works meanwhile, as only that email carries the code, and a review through it settles the invitation as sent. A confirmed send activates the buyer link for the remainder of its original 30 days. Completion and skipped delivery clear the envelope. Each pass of the schedule clears the expired envelopes of every store, invitations on or off, while `MEMQL_PRODUCT_REVIEWS` is on for the workbench. An instance that turns the reviews off needs a separate expiry cleanup before retirement. The isolated buyer test uses synthetic orders and a captured transport.

The request record binds one opaque paid-line digest to its account, website, store, product and issue time. Store only the SHA-256 digest of a random 32-byte base64url token. A verified request accepts edits for 30 days from issue until publication or removal. A link whose review was published, removed or erased answers `link_used`, however old it is; otherwise one past its 30 days answers `link_expired`, and one whose email was never confirmed as handed over answers `link_invalid`. Editing a declined review returns changed text to the waiting queue. A submitted request for the same product supplies verified buyer evidence. The draft read is private. Submitted contact addresses are discarded.

- **Review priorities** is for merchant moderators. It shows unresolved flags first, then correction requests, then reviews awaiting a decision. Each review appears once. Ordering within each group starts with the oldest task and ignores ratings. Open the current revision to record a decision or resolve a follow-up. A visibility change alone leaves flags open. Resolve a waiting review’s flag and it returns to the moderation group. If the previous page changed, restart from the first page.
- **Waiting for review** shows the oldest submissions first and their age at the last read. **Published reviews** and **All product reviews** use newest submission first. The totals cover all pages for the current account, website and store. Rows show a headline when available, the product, rating when supplied, and submission time. Open a review to see the full text.
- **Declined reviews** and **Removed reviews** list the newest submissions first. Purchase verification requires a submitted, verified request linked to that review in the current account, website and store.
- **Review follow-up** lists open flags and correction requests, oldest first. Changing visibility leaves the follow-up open. Check the decision history before choosing **Resolve follow-up**. Resolution records a decision and keeps visibility unchanged. An edit starts a new revision and leaves earlier flags in the decision log.
- **Review settings and readiness** shows the current display policy, website and shopper read readiness, queue totals and your moderation rights. The Instance Owner can confirm **Hide published reviews**, and so can a merchant moderator who is both the named removal approver and authorized to publish. The change pauses public display for the current store and records the actor and time. The approver turns it on again by command (below). No review text or decisions are deleted.
- **Review decision log** shows decisions newest first. Inspect an entry to compare its recorded revision with the review’s current revision and status. Choose **Open** on **Current review** to read it again with current permissions. Back returns to the decision. If the store binding changes, the earlier decision cannot open a different store’s review.
- Use **Search** in any review list to find a title or product. The decision log also searches the action and reason. Use up to 80 characters on one line. The match ignores case and treats `%` and `_` literally. Totals and pages use the same filter across the active store. Back restores your search and page. **Clear search** starts over. Search excludes review bodies, authors, moderators and contact fields.
- For actions that require a reason, check the current text against the reason description. Apply the same standard at every rating. A low rating or a poor experience alone does not justify withholding a review. The confirmation shows the revision, text and intended effect. Reopen the review after a conflicting edit.
- The queue requires read access to Deployables and data plus execute on `app:deployables/reviews`. Decisions require update on data and a session of a merchant or of the Instance Owner. A developer or an admin of the instance can inspect but cannot decide. Only the named removal approver and the Instance Owner may remove published text. Policy rows bind the canonical account ID, short site and store IDs and short approver ID. Without a policy only the Instance Owner removes a review, and no review is public.
- The decision log pages through every decision. A review detail includes the latest 50. An edit to the review text, author, product or rating returns the review to waiting. A correction request and a flag are recorded for follow-up. Neither sends mail.
- Public reading also requires shopper forms, the live binding, a matching store policy with display enabled and a published decision. The public projection excludes internal identifiers and moderation history. Never import a published state or an old approval for new text.
- To roll back, turn the optional feature off on both nodes and retain the tables. Recheck the public read, merchant grants and absence of controls in a restricted session. Never drop records as part of a rollout.

Keep search terms private. The generated interface holds them only in memory and sends them in the body of the authorized `deployableSection` list read. The optional argument is named `searchKey` because the Engine redacts values logged under argument names containing `key`. A secret annotation would also change discovery for the entire operation. Never log raw request bodies or SQL parameter values. Details and decisions use their own scoped identifiers and revisions. They receive no search argument.

Run the disposable tests with `make test`, `make test-web` and `make test-live`. The storefront fixture in `TestWholesaleIntakeLive` exercises both queues, a restricted session, revocation and public display.

### Decide on reviews by command

Every step above also runs without a screen, with `os-deploy` signed in as a person of the merchant's organization, or `memql-owner deploy` when that person signs in with a passkey. The checks are the server's own, the same for both. The person needs read and update on data, read on Deployables and execute on `app:deployables/reviews`, all in that organization. A developer or an admin of the instance reads and is offered no decision.

1. `os-deploy reviews --site ID` lists what waits, oldest first. `--state next` puts open flags and corrections before it.
2. `os-deploy review --site ID --id ID` prints one review as it was written, its history, the decisions open to you and `revision`.
3. `os-deploy review-decide --site ID --id ID --revision REVISION --decision publish` records the decision. `REVISION` is what the read printed. It stands for the exact text, the review's state and the store's settings, so a review that changed since is refused and has to be read again.
4. `os-deploy review-log --site ID` lists the decisions, and `--entry ID` shows one with who took it.

`os-deploy review-settings --site ID` shows the store's policy. Two people change it, both with the reviews and publish parts. The owner of the organization names the removal approver with `--approver ID`, or `--approver me`, which also creates the policy with the reviews hidden. The approver named may name the next one, and turns the reviews on the website on or off with `--display`. The approver has to be a member of the organization with both parts, and not somebody who only helps run the instance. The display, the approver and the invitations are changed one at a time, and each change is kept with who made it. An instance set up earlier runs `deployables/reviews.sql` again first; until then these changes are refused.

`decline`, `ask-to-fix` and `remove` take a `--reason`. The last one below only removes. A low rating is not among them.

| Reason | What it takes |
|---|---|
| `spam_or_advertising` | Promotes a different business, repeats advertising or posts promotional links. |
| `profanity` | Uses offensive language in context. A word fragment or mild frustration alone does not qualify. |
| `harassing_or_obscene` | Targets a person with threats or abuse, or contains obscene material. |
| `discriminatory` | Attacks a person or group on the basis of identity. |
| `personal_information` | Exposes personal information such as a private address or phone number. |
| `defamatory` | Makes an unsupported factual accusation that harms a reputation. Distinguish opinion from fact. |
| `false_or_dangerous` | Contains a demonstrably false claim or dangerous instructions. |
| `believed_fake` | Specific evidence suggests the writer did not have the experience described. |
| `unrelated` | Does not concern the product, purchase or service. Criticism and low ratings alone do not qualify. |
| `confidential` | Discloses restricted information that should remain private. |
| `undisclosed_connection` | There is evidence of a material relationship that the writer did not disclose. |
| `reviewer_request` | The writer has asked to withdraw this review. Verify the request first. |

`review-export --file FILE` saves the record to a new file that only you can read. `review-erase` takes the revision like a decision does, and nothing undoes it. Both are for the store's named approver and the Instance Owner, and need the switches in the next section.

### Prepare merchant work and verify its outcome

In **Wholesale intake**, publish the current documents and choose whether signed evidence is required. In the selected application, verify the external signed agreement first and enter its case reference. Keep names, contact details and signed files out of this field. Recheck after any document revision. An attestation records a staff check of existing evidence. The website does not collect a signature.

The generated actions prepare access changes and notices for staff. They stay held until a provider is connected. Withdraw a stale instruction or suppress the notice when appropriate. Verify access before preparing an approval notice and verify removal before preparing a revocation notice. A failure requires review before a retry. When a provider outcome is uncertain, reconcile the existing receipt before making another attempt.

### Protect review records

Both functions are for the Instance Owner and for the named removal approver, who also needs current review and publication rights. The platform operator can leave both disabled. With `MEMQL_REVIEW_EXPORT=on`, **Review settings and readiness** offers a confirmed JSON download of the bound store's reviews, decisions, policies and request dates. Keep the file private. A snapshot over 4 MiB is refused. Delivery data and credential digests stay out of the file.

With `MEMQL_REVIEW_ERASE=on`, verify the writer's request first. Select the individual record in **All product reviews**, review the consequences and confirm only the intended record. Erasure withdraws it permanently, clears the name, title, text and rating, and closes its buyer link. The decision history and a duplicate-prevention record remain. Erasing a record does not change previously downloaded files or backups. Both switches default to off.

### Invite buyers by command

An invitation is an email with a private link, sent once for each paid product some days after the order. The store's removal approver turns the invitations on, which also takes the right to send in Campaigns. The emails then go out as the app's own work, on that person's authority over reviews: when the person loses the reviews or publish part, or leaves the organization, they stop. Losing the right to send stops nothing.

```
os-deploy review-settings --site ID --invite 21 --template ID --sender ID
os-deploy review-settings --site ID --invite off
```

The days are 1 to 56, counted from when the order was processed. The template and the sender are the organization's own, applied with `os-deploy email-apply`, which prints their IDs. The template has to be published, for marketing, and carry `{{fields.productHandle}}` and `{{fields.reviewToken}}` in its text and in its HTML when it has one, so that the link opens the review form: `https://SHOP/reviews/write?product={{fields.productHandle}}&t={{fields.reviewToken}}`. `{{fields.productTitle}}` and `{{fields.expiresOn}}` are there for its words. No other `{{fields.…}}` is filled, and a buyer has no preferences, view or confirm link: a template with one of these tags is refused, and the refusal names it. The email always carries the one-click opt-out, so the organization needs the host its links open on (`os-deploy email-links`). The instance needs its email connection (`os-deploy email-connection`): without one the invitations are not turned on, and a pass stops before it makes any link. One website of a store invites, or each buyer would be asked twice. `os-deploy review-settings --site ID` then shows how many invitations were sent, met an opt-out, are to be tried again, were given up (the provider refused that email for good, or the link expired first) or are unconfirmed.

Whoever runs the instance sets up the rest, and nothing is sent until all of it is there:

1. Run `deployables/reviews.sql` again.
2. Run the paid orders reader beside the workbench node ([commerceapp/README.md](../commerceapp/README.md) has its container, its Shopify app and the permissions the shop has to approve).
3. On the workbench set `MEMQL_PRODUCT_REVIEWS=on`, `MEMQL_REVIEW_LINKS=on`, `MEMQL_REVIEW_INVITATIONS=on`, `MEMQL_REVIEW_ORDERS_STORE` and `MEMQL_REVIEW_ORDERS_DIR`. The sites node needs the first two, or the links open nothing.

A pass runs every fifteen minutes from 15:00 to 17:45 UTC, on the workbench alone. It asks for the orders of the three days that end the chosen number of days ago. It leaves out an order that is a test, cancelled, unpaid or free, one without an email address, a gift card and a product that cost nothing. A refunded order still counts. Right before each email it reads the order again and asks the opt-outs, the person's rights, the website, its store, the template and the sender again. Anything that changed holds the invitation. When the email provider says to wait, the pass ends there, and the next one carries on. An email it refuses for that message alone, such as for a bad address (Azure's 400), is not sent again. A template edited after an email was refused holds that one until its link expires.

The buyer's address is read for the email and kept nowhere: not in a table, a log or the campaigns' ledger. What stays is a digest of the order line, which keeps the buyer from being asked twice, and the email's receipt, without the address.
