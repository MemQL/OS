-- Apply once to the instance before enabling the reader and collector.
-- Each writer has one cumulative snapshot per UTC hour per placement.
CREATE TABLE IF NOT EXISTS deployables_request_health (
 account_id text NOT NULL,
 site_id text NOT NULL,
 bucket timestamptz NOT NULL,
 writer text NOT NULL,
 requests bigint NOT NULL CHECK (requests > 0),
 snapshot jsonb NOT NULL,
 PRIMARY KEY (account_id,site_id,bucket,writer)
);
