-- One finalized UTC day per site from the earlier edge rollup. Never write
-- live observations here. Null audience columns predate visitor measurement.
CREATE TABLE IF NOT EXISTS deployables_history (
 account_id text NOT NULL, site_id text NOT NULL, day date NOT NULL,
 requests bigint NOT NULL CHECK (requests >= 0),
 errors bigint NOT NULL CHECK (errors BETWEEN 0 AND requests),
 not_found bigint NOT NULL CHECK (not_found BETWEEN 0 AND requests),
 bytes bigint NOT NULL CHECK (bytes >= 0),
 bot_requests bigint NOT NULL CHECK (bot_requests BETWEEN 0 AND requests),
 duration_hist bigint[] NOT NULL CHECK (array_ndims(duration_hist)=1 AND cardinality(duration_hist)=64
    AND array_position(duration_hist,NULL) IS NULL AND 0 <= ALL(duration_hist)),
 visitors bigint CHECK (visitors >= 0), visits bigint CHECK (visits >= 0),
 page_views bigint CHECK (page_views >= 0), bounces bigint CHECK (bounces BETWEEN 0 AND visits),
 CHECK (num_nonnulls(visitors, visits, page_views, bounces) IN (0,4)),
 PRIMARY KEY (account_id,site_id,day)
);
