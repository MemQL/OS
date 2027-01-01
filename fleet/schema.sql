-- Private, unversioned service rows. No DSL reader, history table or event
-- contains a prompt or response. One account lock serializes all transitions.
CREATE TABLE IF NOT EXISTS fleet_account (
 account text PRIMARY KEY, revision integer NOT NULL DEFAULT 1,
 next_ticket bigint NOT NULL DEFAULT 0, settings text NOT NULL DEFAULT '{}'
);
-- Installers serialize with each other via the advisory lock. Drain live
-- writers at their first table before locking any tables they use next.
LOCK TABLE fleet_account IN SHARE ROW EXCLUSIVE MODE;
CREATE TABLE IF NOT EXISTS fleet_machine (
 account text NOT NULL REFERENCES fleet_account, id text NOT NULL,
 payload text NOT NULL, PRIMARY KEY(account,id)
);
CREATE TABLE IF NOT EXISTS fleet_presence (
 account text NOT NULL, id text NOT NULL, seen timestamptz NOT NULL,
 PRIMARY KEY(account,id), FOREIGN KEY(account,id) REFERENCES fleet_machine
);
-- What a machine has said that it can be used for, and how far it is with getting
-- ready for that. One whose program does not say it has no row.
CREATE TABLE IF NOT EXISTS fleet_ability (
 account text NOT NULL, id text NOT NULL, payload text NOT NULL,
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
-- Even ADD COLUMN IF NOT EXISTS takes an exclusive lock. Only upgrade
-- older tables, leaving readers of current releases undisturbed.
DO $fleet$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_ability'::regclass AND attname='cockpit_version' AND NOT attisdropped) THEN
  ALTER TABLE fleet_ability ADD COLUMN IF NOT EXISTS cockpit_version text NOT NULL DEFAULT '';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='fleet_cockpit'::regclass AND attname='published' AND NOT attisdropped) THEN
  ALTER TABLE fleet_cockpit ADD COLUMN IF NOT EXISTS published text NOT NULL DEFAULT '';
 END IF;
END;
$fleet$;
