# Reviewed pipeline attempts

The hosted queue is optional. It connects the source owner's generated tracking
view to a separately operated job runner. The API has no cluster credentials.
It cannot select a cluster or tell the operator to run an arbitrary command.
The operator must review the repository code before claiming an attempt.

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
wait for it to finish. No attempt stages or publishes a website.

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
inspection. The browser has no recovery override. This adapter handles
individual reviewed jobs. It provides no automatic dispatcher, failed-step
selection or notification delivery.
