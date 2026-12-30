# Reviewed pipeline attempts

The hosted queue is optional. It connects the generated tracking view of whoever
[looks after a source](../deployables/management.md#who-looks-after-a-repository)
to a separately operated job runner. The API has no cluster credentials.
It cannot select a cluster or tell the operator to run an arbitrary command.
The operator reviews the source and image before allowing dispatch.

## Prepare an isolated installation

1. Apply [the queue schema](hosted_queue.sql) once to the instance database.
   Use a dedicated worker connection limited to reading the queue and updating
   state, progress, version and time. Keep its connection string off the command
   line. Jobs must have no route to the queue, secret store or management API.
2. Configure the API with `MEMQL_HOSTED_PIPELINE_IMAGE` set to the exact
   repository and digest of the preloaded isolated worker image. An unset
   value leaves the existing tracking view unchanged. Set
   `MEMQL_GENERATED_CHANGES=on` to offer confirmations. Drain all active
   attempts before removing the setting, changing the image or disabling the
   feature, including on other replicas. After rotation the previous result
   stays visible. A new deployment is required to use the new worker image.
3. Build the operator with `make pipeline-cli`. Retain the standalone
   operator's private record directory, explicit kubeconfig, isolated context,
   dedicated namespace, deny-all network policy and pinned image requirements.
   Keep the control plane and the machine running untrusted jobs separate.

## Request, claim and observe

Open **Pipelines and repository tracking** for a website backed by an active
repository. The person must own the source and hold the existing membership,
Pipelines and Deployables permissions. The latest successful package attempt
must be the newest attempt and have a saved declaration, immutable snapshot
and matching revision. Only plans supported by the isolated runner can queue.

**Run pipeline** reviews every step at that revision. Confirmation re-reads
the latest deployment under the package lock and checks the archive. The
queue records a digest, target identifiers, image, counters and state. Commands,
source bytes, Job names, credentials and logs stay outside the queue. A package
has one active attempt across all deployments. Scheduled and manual deployments
wait for it to finish, on every node and also while the setting is empty. No attempt stages or publishes a website.

The operator reads the one intended queued row in
`public.hosted_pipeline_attempts`, reviews its account, package, owner,
deployment, commit, image and archive digest, and obtains the corresponding
immutable archive. Provide `MEMQL_PIPELINE_QUEUE_DSN` privately to the operator
process. Add both `-hosted-package` with the qualified package ID and
`-hosted-version` with the exact queued version to the usual archive and
isolation flags. The operator verifies the archive and image before claiming
work. A second worker cannot claim the same version. The operator removes the
connection setting from the environment before starting any cluster client.

Reopen the tracking section to see the attempt, status and count of completed
steps. **Cancel pipeline** stops a queued attempt immediately. Running work
shows a cancellation request until the worker has stopped and checked cleanup.
**Rerun pipeline** queues a new attempt of all steps from the same archive
after success, failure or cancellation. The earlier row stays available.

## Recover interrupted work

An expired connection or a process exit never releases the claim for automatic
retry. Inspect the private runner records and cluster with the assigned
operator. Match the deployment ID and attempt in the private record to the
queue before using its run ID and Job identifiers. Verify the original worker is stopped and all Jobs and input objects
for that attempt have gone. Treat an uncertain creation or deletion as
outstanding work. Never clear a row to unblock a retry.

After verifying cleanup, the trusted operator can use
`HostedQueue.Report` with the original target, current status, existing
completed count and a terminal failure or cancellation. A cancelling attempt
requires cancellation acknowledgement. A version mismatch requires another
inspection. The browser has no recovery override.

## Automatic dispatch

Run the node with the single argument `pipeline-worker` in its own Deployment.
Give it an isolated namespace, worker pool and digest through
`MEMQL_PIPELINE_NAMESPACE`, `MEMQL_PIPELINE_POOL` and `MEMQL_HOSTED_PIPELINE_IMAGE`.
Use a restricted service account there. It needs to list network policies,
Secrets and Pods, create Secrets, and create, get, list and delete Jobs. Apply
one deny-all policy with enforced egress and ingress isolation. Label and taint
the build nodes with `memql.io/pipeline-pool` set to the selected pool and
NoSchedule. Jobs can pull the pinned image on a cold node. They receive no
operator configuration, service account token or database access.

Mount individual files under `/etc/pipeline` for the qualified `account`,
`package` and `owner`, plus `host`, `user`, `database`, `password` and the
database CA at `ca.crt`. Use a direct PostgreSQL session with at least two
connections. The worker holds a session advisory lock. Grant SELECT on the
attempts table and UPDATE on state, completed, failed_step, version and
updated_at only. Keep the notification tables private.

Mount just this package's immutable snapshot directory read-only at
`/var/lib/pipeline/source`. Give the operator private persistent storage at
`/var/lib/pipeline/state` with working exclusive locks and a writable temporary
`/run/pipeline`. Check readiness using the node argument `pipeline-ready`.
Use one replica with replacement updates and allow time for termination.
Automatic dispatch processes owner-confirmed queue requests only. It never
promotes a site. Keep private markers and recovery records across restarts.
While the instance does not have Deployables, nobody can request an attempt. The
schedule that checks repositories cancels those that are queued, on whichever node
it runs. That node needs no setting for it, and `MEMQL_HOSTED_PIPELINE_IMAGE` stays
on the API and the worker alone. The worker ends the attempt it has claimed.

A worker restart checks the existing record and cleans up acknowledged
work without replay. Missing or inconsistent records block recovery. For
an uncertain create, independently verify the original process has stopped
and all creates have settled. An operator may then call
`HostedDispatcher.ConfirmCleanup` with the exact inspected target and status.
This still requires repeated evidence of absence. Never infer success.

**Rerun failed steps** is available after a verified workload failure with
a completed prefix and confirmed cleanup. It reuses that prefix and reruns
the failed and skipped steps on the same archive and image. A first-step
failure offers the full rerun. Each step uses a fresh workspace.

See [owner notification preferences](hosted_notifications.md) for the
optional inbox and separately configured external delivery.

### Limit files in the Job

Use `pipeline.inputs` to select 1–256 distinct regular files by exact
repository-relative path. Include every file the commands use. A missing
file, directory or invalid path prevents dispatch. Leave the list out to
project the repository on small archives. The isolated Job receives at most
16 MiB of compressed inputs. A larger archive requires a selection and can
be at most 64 MiB compressed and 128 MiB expanded. The owner review and
worker still verify the entire snapshot. Give both a writable temporary
directory for bounded extraction.
