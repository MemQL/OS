# Generated website management

The app description in `interface/web/app/src/builtin/apps.json` controls the navigation and action groups. Each read resolves the signed-in person, session account, membership and current grants. Confirmation reads the page again, checks the supplied revision and accepts only an action offered by the server. Keep `MEMQL_GENERATED_CHANGES` off to disable changes. The release, source and settings operations keep their existing grants.

## Versions and build settings

Build settings shows the latest analysis for the matching app. Configure builds in the source manifest. An authorized deployer with the preview grant can stage a confirmed single-app plan. For a manual plan of two to eight existing websites in one account, Versions and builds shows every proposed destination together. A manager with deploy and preview grants can review and stage all private candidates after checking the revision. Any missing, ambiguous, archived or cross-account placement withholds the action. Recheck every candidate after a failed build because stages are written individually. Publishing is a separate action for each website. New sites and changes of account or hostname require separate placement review. Only deployers receive diagnostics. New runs keep up to sixteen event codes in the existing history field. The worker classifies a bounded prefix of each line. Old text is also filtered before display. No event is proof of a successful deployment. Use the recorded result.

If the manifest names a testing store, a generated build requires the store grant and an existing matching sandbox connection. Review any change in Store connections first. Staging checks the destinations again and leaves both bindings untouched.

## Recover a pending build

A package can wait for confirmation across scheduled checks. In **Source and automation**, find the waiting revision. Open that attempt in **Versions and builds**. If the package has a later observation of a different source revision, an operator with the deploy and repositories grants can review **Discard stale analysis**. Check both full revisions and the automatic build setting. A current analysis stays available for its ordinary placement review.

Confirmation takes the same package lock as the build worker and checks the branch head again. A changed branch, package, website, or attempt invalidates the review. A successful discard marks only the selected attempt cancelled and keeps its report and snapshot. Existing candidates, production versions and store connections stay in place. With automatic builds on, the next scheduled check may stage a candidate according to the existing policy. With automation off, use **Retry analysis from latest source** to create a separate attempt and review it before staging.

## Store selection

Under Store connections, review the current production and sandbox domains independently. A manager with the store grant and access to the account’s store rows can choose an existing destination by domain. A development store carries an explicit label. Review the destination and the affected placement before confirming. Only the selected placement changes. On a packaged site, automatic builds can reapply the manifest’s testing store. Check the manifest before changing the sandbox connection. Reopen the section to check both after applying.

The service reads up to 101 destinations without caching. A list over 100 or repeated store domains disables changes. Both current connections remain visible. A change to any option since review invalidates confirmation. The selector exposes a short key and a display label. It omits token references. Registration, credential updates and store-level settings are separate operations.

## Wholesale

The application queue requires both app reads in the same account. Only the store's bound applications appear. The detail view excludes sealed fields and values. A merchant needs create on data and execute on `app:deployables/wholesale` to record an approval, rejection or subsequent revocation of an approval. Cluster operators cannot decide. Decisions are append-only and do not send email, create buyer accounts or grant store access.

## Optional product reviews

The feature defaults to off. Apply `deployables/reviews.sql` to an approved database before setting `MEMQL_PRODUCT_REVIEWS=on` on the API and sites nodes. Verify the schema twice in a disposable environment first. Leave it off until an approved source exists for incoming reviews. The schema stores review text, a display name and the decision history. It has no invitation sender, buyer verification, image handling, erasure service or import job.

- The queue requires read access to Deployables and data plus execute on `app:deployables/reviews`. Decisions require update on data and a merchant session. Cluster operators can inspect but cannot decide. Only the named removal approver may remove published text. Policy rows bind the canonical account ID, short site and store IDs and short approver ID. The absence of a policy denies removal and hides all public reviews.
- The decision log pages through every decision. A review detail includes the latest 50. An edit to the review text, author, product or rating returns the review to waiting. A correction request and a flag are recorded for follow-up. Neither sends mail.
- Public reading also requires shopper forms, the live binding, a matching store policy with display enabled and a published decision. The public projection excludes internal identifiers and moderation history. Never import a published state or an old approval for new text.
- To roll back, turn the optional feature off on both nodes and retain the tables. Recheck the public read, merchant grants and absence of controls in a restricted session. Never drop records as part of a rollout.

Run the disposable tests with `make test`, `make test-web` and `make test-live`. The storefront fixture in `TestWholesaleIntakeLive` exercises both queues, a restricted session, revocation and public display.
