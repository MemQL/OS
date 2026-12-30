# Hosted pipeline notifications

Notifications start off. Install [the optional migration](hosted_notifications.sql)
after [the queue](hosted_queue.sql) as a trusted schema owner. Give the API
read and update access to notices and read, insert and update access to
subscriptions. The workbench needs to read subscriptions and read and update
notices. The isolated runner needs no additional grants. Keep both tables
private. The trigger writes a notice in the same transaction as an eligible
state change. Without a matching subscription it writes nothing.

Enable the inbox with `MEMQL_HOSTED_PIPELINE_NOTIFICATIONS=on` on the API.
Whoever added the active repository opens **Pipelines and repository tracking**.
Nobody else is shown its notices. Changes require the same grants and
`MEMQL_GENERATED_CHANGES` as the other reviewed operations. Each subscription
covers one account, repository package and owner, across all its websites and
deployments.

- **All pipeline outcomes** includes success, failure, cancellation and
  pending cleanup. Resolving cleanup creates another notice.
- **Pipeline issues only** includes failure and pending cleanup.
- The inbox shows three notices at a time, unread first. **Mark shown notices
  as read** acknowledges only the displayed notices. Reopen tracking to see
  earlier unread items.
- **Turn notifications off** stops capture for that subscription and clears
  both external selections. It preserves prior inbox entries.

## Optional delivery

Obtain approval for each destination first. Use the instance's existing email
connection and an approved sender for that account. Use a private Discord
destination appropriate for the owner. The generated interface accepts no
address, connection string or webhook.

1. On the workbench only, set `MEMQL_HOSTED_PIPELINE_ROUTES_FILE` to the
   absolute path of an operator-managed JSON array. Each entry has a `Scope`
   object with fully qualified `Account`, `Package` and `Owner` IDs. For email,
   set `From` and `Email` to bare sender and recipient mailboxes. For Discord,
   set `Discord` to the HTTPS webhook at discord.com with no query or fragment.
   Omit unused fields. Never copy this file into a project or a job.
2. On the API and workbench set `MEMQL_HOSTED_PIPELINE_CHANNELS_FILE` to the
   absolute path of a separate array with the same scopes. Omit `From` and
   replace the destinations with lowercase SHA-256 hex fingerprints. For
   email hash the exact sender, one LF byte and the recipient. For Discord
   hash the exact webhook. Use UTF-8 and no trailing newline. Both files
   require owner-only access, up to 128 KiB, at most 256 distinct scopes
   and one entry per scope.
3. Enable `MEMQL_HOSTED_PIPELINE_NOTIFICATIONS=on` and
   `MEMQL_HOSTED_PIPELINE_DELIVERY=on` on both nodes. The owner must select
   an inbox mode and confirm each channel individually. A new destination
   requires turning off the previous selection and approving the new one.

The workbench checks current ownership, membership, grants, selection and
both fingerprints before sending. Each message carries only the attempt
number, outcome and directions to the tracking view. Preference changes
invalidate pending deliveries for that subscription. Submissions already in
flight can complete. The operator can inspect `email_state` and
`discord_state` on notices. **Accepted** records provider acceptance.
**Skipped** indicates a failed eligibility check. **Pending** also covers a
notice whose owner, account or source could not be read. The next pass checks
it again. A notice that has waited for more than a week is skipped. Treat **sending** after an interruption and **unknown** as possibly
submitted. Nothing is submitted twice.

To pause external dispatch disable the delivery switch on the workbench.
To pause inbox capture across the installation disable the
`hosted_pipeline_notify` trigger as the schema owner. Turning off the API
switch hides the inbox and preserves subscriptions. Review pending notices
before resuming dispatch.
