# Fleet workstations, version 1

A workstation is a reservation linked to a Fleet machine. The machine keeps its identity across installations. A bootable file conveys the intended instance and an invitation to ask for admission. A download never admits a device. A replacement never issues an erase command.

## Calls and data

Use the ordinary signed-in Fleet transport and capability discovery. The account and person come from the authenticated actor. Each row is visible to the reserving person in that account. The normal machine enrollment path remains available. See [typed inputs and limits](machine/workstation/profile.go) and [database definitions](schema.sql).

| Task | Inputs | Access and behavior |
| --- | --- | --- |
| `fleetWorkstations.list` | Empty | Machines. Returns one record with `ok`, `version`, `platforms`, `profiles` and `workstations`. Read the platform flags before offering installation. |
| `fleetWorkstationProfile.save` | `profile, revision` | Manage. Use zero to create, the displayed revision to change. A conflict returns `staleProfile`. A saved policy never changes an existing reservation. |
| `fleetWorkstationReserve.create` | `requestId, platform, arch, profileId, revision` | Machines. Generate one canonical UUID per intended workstation and reuse it on retry. |
| `fleetWorkstationDownload.prepare` | `id, generation` | Machines. Returns `download.url, filename, size, version, sha256, expiresAt`. Refetch after expiry. Adopt the generation in the response. |
| `fleetWorkstationCancel.cancel` | `id, generation` | Machines. Invalidates pending media. Cancelling replacement preserves the prior machine and its pause. |
| `fleetWorkstationRebuild.prepare` | `id, generation, requestId` and optional `resumeEnrollment` | Machines. Prepare replacement after the owner verifies recovery. Set `resumeEnrollment` to true only to finish pairing an installed system with a recorded handoff. Use a distinct UUID per decision and reuse it on retry. |

Mutations return `ok` and, as applicable, `code`, `workstation`, `profile` or `download`. Treat null as absent. Check `ok` before acting. Refetch after a change. Do not automatically retry destructive intent on a new generation. The list caps at 200, prioritizing pending work. The status of an enrolled computer comes from the machine with the matching `machineId`.

Each workstation row carries the pinned `network` (mode and optional SSID) and `backupMode` as well as the profile ID and revision. Later changes to the profile do not change these fields. Avoid inferring the backup policy from an empty backup history. When `download.prepare` returns `releaseChanged`, the running instance serves a different base. Keep the original reservation and check which release should be available before proceeding.

The platform is `linux` and architecture is `x64` in this release. The other combinations are reserved. The counter is shared across the instance, starts at one and ends at 99999 without wrapping. `lnx-x64-001` is an example. A second download keeps the name. The default profile `standard` starts at revision one with Ethernet. Use explicit, allowlisted profile settings. Keep all credentials out of profile fields, including the name and SSID. An SSID included on an image is visible to anyone who has it.

Use the authenticated headless operations directly. The setup program and presentation are supplied by the operator. Ordinary assistant tool discovery does not expose these operations.

The Owner's [Fleet export](exporting.go) includes the organization's saved profiles, including network and share names when configured. Treat that file as private. Individual computers, enrollment state, backup evidence, download grants, rebuild requests and the instance-wide counter stay out of it. Back up workstation files separately.

## Release and transport

An unset `MEMQL_WORKSTATION_IMAGE` disables media issuance. Build the immutable Linux x64 base with the operator's completed setup executable, its pinned verification key and a blank, aligned 16 KiB slot. Review the signed upstream distribution and build inputs, expected files and independent release digest before mounting the base and same-stem JSON inventory read-only. Use the same trusted release on the API and sites nodes. Each process that loads Fleet requires its own signing input. Configuration errors stop startup. Require a working identity approval service and the correct external HTTPS origin.

| Configuration | Source |
| --- | --- |
| `MEMQL_WORKSTATION_IMAGE` | Absolute path to the immutable `.iso` with adjacent `.json` inventory |
| `MEMQL_WORKSTATION_VERSION` | Approved release name, matching the inventory |
| `MEMQL_WORKSTATION_SHA256` | Independently pinned lowercase digest of the base |
| `MEMQL_WORKSTATION_OFFSET` | Decimal byte offset of the blank slot |
| `MEMQL_WORKSTATION_PUBLIC_KEY` | Standard base64 of the 32-byte Ed25519 public key pinned in the Linux agent |
| `MEMQL_WORKSTATION_SIGNER_FD` | Number of an inherited pipe, at least 3. A trusted launcher writes the 32 raw seed bytes from a secret manager. |
| `MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY` | Different verifier public key in standard base64. Omission blocks recovery authorization. |

Preallocate one set of inputs per process. Keep both signing keys, machine credentials and recovery passwords out of arguments, files, logs and installation media. Use a separate trust boundary per deployment. Pin each approved digest outside the directory holding the image. Never use a test signing identity for a release.

Allow streamed GET and HEAD with byte ranges under `/fleet/v1/workstation/download/`. Disable proxy response buffering, caching and URL logging for that prefix. Use timeouts and response limits suitable for the complete image. The digest in the download response covers the personalized bytes. Verify it independently before boot. The bootstrap's signature and normalized base checksum are checked again by the installer. Booting executes code from the medium, so this internal check cannot replace external verification.

At startup both the API and the site serving the image verify its full contents. Allow time for this read on each node before checking readiness. The database operations before and after verification each have a separate 15-second timeout.

On a successful GET the service allows up to one hour per response. A stalled write times out after at most one minute. Configure the download route and its upstream connection for large responses. The normal timeout still applies to other requests. A transfer that has already started can finish after its ticket expires. A resumed transfer makes a new request. If the ticket has expired, prepare a new link to the same pending reservation and check the digest before resuming.

The default reservation lasts 24 hours. A file ticket lasts at most 15 minutes. Keep the URL private. Only its digest is persisted. A new preparation may evict older tickets for that reservation. Range requests recheck membership, generation, state and release. Only explicit preparation can renew an expired unpaired reservation, and only while its profile revision is current. Cancellation and pairing invalidate tickets. Retire old releases after outstanding handoffs have completed or been explicitly cancelled. Changing the pinned release invalidates outstanding admission against the old base.

## Enrollment

Only the installer calls the following POST routes under `/fleet/v1/workstation/`. Send one bounded JSON object and never log request bodies, approval URLs, numbers, or authorization headers. See [machine calls](machine/workstation.go), [messages](machine/workstation/enrollment.go) and [signed media](machine/workstation/media.go).

1. `check` validates the target against the current reservation. The narrow preview contains the permitted choices. The operator reviews the exact local disk, hostname, instance and software. Both a first installation and a replacement call `begin` at the last handoff to the native installer. There is no remote disk operation.
2. The installed agent generates and securely stores a new random key. `request` binds a proof of the key to the instance and target facts. Have the owner compare the number on the workstation with the trusted approval page. `claim` consumes that approval for the same owner, proof and target. A different person, generation or key cannot claim it.
3. Authenticated `context` returns the active device, pinned profile, pause and epoch and, on replacement, a restore point. It allows safe recovery from a lost reply. `progress` accepts only running, waiting and failed events for a specific backup attempt. `backup` accepts a signed proof. These device operations can work while the machine is paused.

## Independent recovery verification

`make backup-verifier` builds `bin/memql-backup-verify` for a trusted Linux x64 recovery host. Keep this host and its credentials separate from every workstation, with a distinct hostname, a non-root service account, trusted `/usr/bin/restic` and `/usr/bin/findmnt`. Use a protected read-only snapshot or keep the repository idle during the lock-free check. Mount the approved storage at a dedicated absolute directory with `nodev,nosuid,noexec`. Network shares require the configured UNC and encrypted CIFS. The local alternative requires a distinct approved block filesystem. Repositories live under `workstations/<id>/restic` on that mount.

The verifier takes the mount directory as its sole argument. A trusted process supplies all of the following.

* Send a strict JSON policy on stdin, limited to 16 KiB. Fields are `device`, `roots`, `snapshot`, `expectedFiles`, `expectedBytes`, `sample`, `sampleSHA256` and `final`. Use trusted inventory and independent expectations. Check the device, account, source, coverage, scope and destination before signing. Never accept policy supplied by the source computer on its own authority.
* Use the [device schema](machine/workstation/enrollment.go), the full snapshot ID, exact file and byte totals and a nonempty sample path relative to the selected home roots. Use lowercase SHA-256. The verifier reads the complete sample in chunks and requires the exact listed length and trusted digest. A single large data export is eligible. Choose a small representative file where possible to allow time for the full repository check. No path to a credential belongs in the policy.
* Pipe the raw 32-byte verifier signing seed to descriptor 3 and the independently recovered Restic password to descriptor 4. Close the write ends. Neither credential is part of the policy or the result.
* Check the exit status. Only a successful check returns a signed proof on stdout. Forward that JSON unchanged to the authenticated machine's backup submission. The machine cannot sign evidence. On failure keep the original machine and snapshots intact.

The verifier inspects snapshot metadata, roots and tags, checks repository data, counts files and bytes, reads a known sample back and checks its digest. The server validates the signature, destination, generation, attempt, epoch, freshness and coverage. An incomplete check cannot lower the historical file count. A drop of more than 20 percent blocks a rebuild. A verified selection may add folders to the last accepted set. Removing or substituting any of them, including after a replacement, blocks recovery. An older or unrecognized scope can only match itself. The verifier still checks the exact current set, independent totals and sample. Review the contents of the original folders before accepting an expansion. Verify unexpected differences manually even within the file count margin.

## Timing, recovery and rollback

When Fleet is disabled the instance refuses new workstation downloads and machine enrollment, including previously prepared links. Erasing a person deletes their reservations, rebuild requests, download handles and stored backup evidence before deleting their devices. It leaves organization profiles and the high-water mark of assigned names intact. Backups outside Fleet have their own retention and deletion policies.

A normal proof remains healthy for 25 hours. `backup.state` distinguishes `never`, `running`, `waiting`, `failed`, `stale` and `verified`. Check `updatedAt`, `checkedAt` and `lastGoodAt` when present. Always consult `blockers`. A normal snapshot never suffices for replacement.

Pause the enrolled computer, drain all assignments, freeze writers and take a fresh final backup. Check the independent evidence and recovery-key custody. Prepare replacement, download, confirm the disk locally and reach the Ubuntu handoff before `installBy`, 30 minutes from the snapshot. Once `startedAt` is recorded, enrollment may finish by `expiresAt`, 24 hours from preparation. A slow install cannot extend the deadline to start another one. Pairing still requires the correct generation, current authorization, a drained pause, unchanged proof, pinned release and fresh human approval. Keep the machine quiescent through handoff.

Before removing a paused machine, consult `removeSays`. Its details warn the owner and authorized managers if removal would end an active rebuild or prevent finishing an interrupted installation. The warning remains during a temporary approval outage. It provides no approval or recovery credentials.

During an active replacement Fleet withholds the pause control and rejects both pause and resume under the account lock. An orderly shutdown cannot change the proof epoch of a paused computer. Cancellation, missed start, expiration or successful claim lifts the restriction. The prior credential remains paused until the owner resumes it or the replacement is approved.

### Finishing an interrupted installation

The installer calls `begin` just before it hands control to Ubuntu. Both first installations and replacements can record `startedAt`. This timestamp does not prove that a disk changed. Confirm with the operator that installation finished. Read the workstation again. Offer to finish setup only when `canResumeEnrollment` is true. Send `fleetWorkstationRebuild.prepare` with the current ID and generation, a new request UUID and `resumeEnrollment: true`. Never retry a failed continuation as ordinary preparation.

A successful continuation returns `enrollmentOnly: true`, the existing generation and `startedAt`, and a fresh 24-hour approval deadline. Use the installed setup program. Do not write a new USB. The server refuses download, media check and install start for this window. After local expiry the installed agent checks `continuation` using the signed target before requesting fresh human approval. A previous challenge is invalid even if two windows began at the same instant.

For a new computer the result is `pending` without a machine ID. Only an expired invitation with a timely handoff and the same release can be continued. The same owner, current profile revision and pending capacity are required. A cancelled first invitation stays cancelled. A new download requested on the expired row deliberately creates a new generation and clears the old handoff. Existing media and approvals for the prior generation then fail. A first reservation without a recorded handoff has no approval-only path.

For a replacement the result is `rebuilding`. Preserve the verified backup and leave the old machine paused. This path requires a recorded handoff within the original safety window, unchanged release, original verifier, proof, generation, membership, pause and drained machine. Resuming the original or starting a different backup after cancellation invalidates this handoff. If the offer is absent, keep the recovery materials and investigate. If installation never started, get a fresh final backup before trying a new replacement.

Successful claim rotates the old key and keeps the machine ID. Recover only selected data into a fresh staging area. Verify the recovered files, service startup, heartbeat and a new backup before retiring old snapshots. Do not restore device identity, host keys or live application credentials from a previous generation.

For rollout, exercise both firmware paths, concurrent reservations, loss of a reply, denial, cancellation, a failed backup, restore and replacement on disposable instances. To retreat, stop new issuance, let active handoffs finish, invalidate unused invitations and remove release configuration before reverting binaries. The schema additions can remain. Preserve backups, names, counters and the last working release. Never use a rollback to replay a credential or an approval.
