-- Private, unversioned service rows. No DSL reader, history table or event
-- contains a prompt or response. One account lock serializes all transitions.
CREATE TABLE IF NOT EXISTS fleet_account (
 account text PRIMARY KEY, revision integer NOT NULL DEFAULT 1,
 next_ticket bigint NOT NULL DEFAULT 0, settings text NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS fleet_machine (
 account text NOT NULL REFERENCES fleet_account, id text NOT NULL,
 payload text NOT NULL, PRIMARY KEY(account,id)
);
CREATE TABLE IF NOT EXISTS fleet_presence (
 account text NOT NULL, id text NOT NULL, seen timestamptz NOT NULL,
 PRIMARY KEY(account,id), FOREIGN KEY(account,id) REFERENCES fleet_machine
);
CREATE TABLE IF NOT EXISTS fleet_call (
 account text NOT NULL REFERENCES fleet_account, ticket bigint NOT NULL,
 created timestamptz NOT NULL, finished timestamptz, collected boolean NOT NULL,
 payload text NOT NULL, PRIMARY KEY(account,ticket)
);
CREATE INDEX IF NOT EXISTS fleet_recent ON fleet_call(account,created);
CREATE TABLE IF NOT EXISTS fleet_device (
 account text NOT NULL REFERENCES fleet_account, id text NOT NULL,
 digest text UNIQUE, hardware text NOT NULL, revoked_at timestamptz, revoked_by text,
 generation bigint NOT NULL DEFAULT 0, PRIMARY KEY(account,id)
);
CREATE TABLE IF NOT EXISTS fleet_invite (
 lookup text PRIMARY KEY, digest text NOT NULL, account text NOT NULL REFERENCES fleet_account,
 person text NOT NULL, expires timestamptz NOT NULL, failures integer NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS fleet_throttle (
 source_hash text PRIMARY KEY, expires timestamptz NOT NULL, strikes integer NOT NULL
);
-- A person who pressed "Add machine", in which account, from when until when, and
-- what the machine is to be called, or "" when it names itself. One press is open
-- for each person, and the machine that it adds uses it up.
CREATE TABLE IF NOT EXISTS fleet_expected (
 person text PRIMARY KEY, account text NOT NULL REFERENCES fleet_account,
 began timestamptz NOT NULL, expires timestamptz NOT NULL, name text NOT NULL
);
-- Whether there is a MemQL Cockpit to hand out: one row, which the sites node
-- writes when it starts.
CREATE TABLE IF NOT EXISTS fleet_cockpit (
 one boolean PRIMARY KEY DEFAULT true CHECK (one), included boolean NOT NULL
);

-- A single transactional counter per instance, shared across accounts. Keep
-- every allocation, even a cancellation, so a name can never be reassigned.
CREATE TABLE IF NOT EXISTS fleet_ws_counter (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 ordinal integer NOT NULL CHECK (ordinal BETWEEN 0 AND 99999)
);
CREATE TABLE IF NOT EXISTS fleet_ws_profile (
 account text NOT NULL REFERENCES fleet_account, id text NOT NULL,
 revision integer NOT NULL CHECK (revision > 0), payload text NOT NULL,
 PRIMARY KEY(account,id)
);
CREATE TABLE IF NOT EXISTS fleet_workstation (
 id text PRIMARY KEY, account text NOT NULL REFERENCES fleet_account,
 person text NOT NULL, request_id text NOT NULL, hostname text NOT NULL UNIQUE,
 platform text NOT NULL, arch text NOT NULL, profile text NOT NULL,
 generation integer NOT NULL DEFAULT 1 CHECK (generation > 0),
 state text NOT NULL CHECK (state IN ('pending','paired','cancelled','rebuilding')),
 created_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
 machine_id text, release_sha text NOT NULL,
 active_generation integer NOT NULL DEFAULT 1, proof text NOT NULL DEFAULT '',
 baseline bigint NOT NULL DEFAULT 0, scope text NOT NULL DEFAULT '',
 UNIQUE(account,person,request_id), UNIQUE(account,machine_id),
 FOREIGN KEY(account,machine_id) REFERENCES fleet_device(account,id)
);
-- An ALTER still takes an exclusive lock when the column already exists.
-- A second node can start while the first serves workstation reads.
DO $workstation$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_workstation'::regclass AND attname='install_started' AND NOT attisdropped) THEN
  ALTER TABLE fleet_workstation ADD COLUMN IF NOT EXISTS install_started timestamptz;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_workstation'::regclass AND attname='resume_request' AND NOT attisdropped) THEN
  ALTER TABLE fleet_workstation ADD COLUMN IF NOT EXISTS resume_request text NOT NULL DEFAULT '';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_workstation'::regclass AND attname='last_good' AND NOT attisdropped) THEN
  ALTER TABLE fleet_workstation ADD COLUMN IF NOT EXISTS last_good timestamptz;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_workstation'::regclass AND attname='progress' AND NOT attisdropped) THEN
  ALTER TABLE fleet_workstation ADD COLUMN IF NOT EXISTS progress text NOT NULL DEFAULT '';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_workstation'::regclass AND attname='restore_from' AND NOT attisdropped) THEN
  ALTER TABLE fleet_workstation ADD COLUMN IF NOT EXISTS restore_from text NOT NULL DEFAULT '';
 END IF;
END;
$workstation$;
CREATE INDEX IF NOT EXISTS fleet_ws_person ON fleet_workstation(account,person,created_at);
CREATE TABLE IF NOT EXISTS fleet_ws_rebuild (
 account text NOT NULL, person text NOT NULL, request_id text NOT NULL,
 workstation text NOT NULL REFERENCES fleet_workstation, generation integer NOT NULL,
 PRIMARY KEY(account,person,request_id)
);
DO $workstation$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_ws_rebuild'::regclass AND attname='enrollment_only' AND NOT attisdropped) THEN
  ALTER TABLE fleet_ws_rebuild ADD COLUMN IF NOT EXISTS enrollment_only boolean NOT NULL DEFAULT false;
 END IF;
END;
$workstation$;
CREATE TABLE IF NOT EXISTS fleet_ws_download (
 digest text PRIMARY KEY, workstation text NOT NULL REFERENCES fleet_workstation,
 generation integer NOT NULL, expires_at timestamptz NOT NULL,
 image_sha text NOT NULL
);
CREATE INDEX IF NOT EXISTS fleet_ws_download_expiry ON fleet_ws_download(expires_at);
