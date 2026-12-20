-- Opt-in only. The site-scoped state contains pass digests, never raw codes.
CREATE TABLE IF NOT EXISTS deployables_site_access (
 scope text PRIMARY KEY,
 revision bigint NOT NULL DEFAULT 0,
 last_use jsonb NOT NULL DEFAULT '{}',
 codes jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS deployables_access_events (
 scope text NOT NULL REFERENCES deployables_site_access,
 revision bigint NOT NULL,
 operator_id text NOT NULL,
 code_id text NOT NULL,
 action text NOT NULL,
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (scope, revision)
);
CREATE TABLE IF NOT EXISTS deployables_access_sessions (
 scope text NOT NULL REFERENCES deployables_site_access,
 token_digest text NOT NULL,
 host text NOT NULL,
 code_id text NOT NULL,
 expires timestamptz NOT NULL,
 PRIMARY KEY (scope, token_digest)
);
CREATE INDEX IF NOT EXISTS deployables_access_session_expiry ON deployables_access_sessions(scope, expires);
REVOKE ALL ON deployables_site_access, deployables_access_events, deployables_access_sessions FROM PUBLIC;
