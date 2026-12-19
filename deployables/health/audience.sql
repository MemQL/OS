-- Optional. Install separately before enabling consented page views.
CREATE TABLE IF NOT EXISTS deployables_audience (
 account_id text NOT NULL, site_id text NOT NULL, at timestamptz NOT NULL,
 visitor text NOT NULL, event text NOT NULL, page text NOT NULL, source text NOT NULL,
 device text NOT NULL, browser text NOT NULL, os text NOT NULL,
 PRIMARY KEY (account_id,site_id,event)
);
CREATE INDEX IF NOT EXISTS deployables_audience_time ON deployables_audience(account_id,site_id,at);
ALTER TABLE deployables_audience ADD COLUMN IF NOT EXISTS country text NOT NULL DEFAULT '' CHECK (country = '' OR country ~ '^[A-Z]{2}$');
