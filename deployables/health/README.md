# Website measurements

Public request health counts traffic through live aliases, including assets, probes and errors. The optional bot view counts self-declared bot, crawler, spider and headless browser markers. Only counters persist. Any interval containing older unclassified data stays blank. Install `schema.sql` before enabling `MEMQL_PUBLIC_REQUEST_HEALTH=on`. The API reads the hourly records and the sites node writes them. Use persistent file storage for interrupted writes.

The optional audience report uses a separate table and requires an explicit opt-in integration. Leave it off until the collection policy, retention and storage limits have been agreed. Install `audience.sql` separately and verify the schema before enabling `MEMQL_CONSENTED_AUDIENCE=on` on sites and API alongside request health. Only a live custom domain with both public settings `consentBanner` and `audienceAnalytics` set to `on` accepts page views. Disable collection by removing the audience setting and disabling the sites switch. Existing rows remain.

After consent the client sends a same-origin JSON POST to `/_memql/audience` without credentials or a referrer. The server checks the origin, size, allowed fields, routes and dimensions. It saves site-specific daily digests of random visitor and event values, event time, public page path and coarse categories. Client observations are untrusted. Limit request volume at ingress and keep bodies out of logs.

A visitor is counted once per browser identifier per UTC day. A new day or a gap greater than 30 minutes starts a visit. A bounce is a single-view visit. A visit crossing a bucket belongs to its starting bucket. Counts begin at the observation window, so visits already in progress can appear new. The top 100 pages use views, sources use visits and device categories use daily visitors. Missing observations stay blank. Prior-period curves require populated buckets on both sides. Current buckets can be partial. The rolling year compares with the preceding disjoint year when both are observed. Reads fail above 250,000 events across the two windows and there is no automatic purge.

Apply the idempotent `audience.sql` before upgrading a collector that already has the optional audience table. Country grouping is off by default. Only set `MEMQL_AUDIENCE_COUNTRY_PROXIES` to a comma-separated list of dedicated proxy CIDRs after verifying that those proxies always remove the incoming `X-MemQL-Visitor-Country` header and set a verified two-letter country code themselves. A forwarded address is never used as evidence. Unknown countries are omitted. The stored code is attributed to the first page seen for a daily visitor. No address is written.

Run `make test`, `make test-web` and `make test-live LIVE_RUN=TestAudienceLive` using a disposable local test environment. Check authorization and daily deduplication before release. Never fill visitor gaps using request totals.

A report has five periods: `day`, `week`, `month`, `quarter` and
`twelve-months`. `deployableHealth` takes one of them as `period`, and then
answers that one alone, computed as it is among the five. Without it the answer
has all of them.

## When a comparison is unavailable

A chart can have an observation in every day and still lack some hours.
For request health, the sampling counts use hours in each UTC period up to
the current reading. A bot measurement requires full classification for
that hour. Latency requires timing for every request. Audience sampling
counts the chart intervals containing observations for the selected metric.
A rolling year can span parts of thirteen calendar months.

When either period lacks measurements, the generated view shows the observed
and possible interval counts for each period. A gap does not establish zero
traffic. These counts say nothing about visitors who declined measurement.
The previous line still requires the complete coverage checks for its metric.

## Finalized history

The optional `history.sql` table is a separate account and website archive.
An account owner can choose Legacy history on either per-site report when
request reporting is enabled. The API accepts the usual metric prefixed by
`history-`. No page cursor is accepted. The live collector never writes to it.
The archive has the periods `week`, `month` and `quarter`; asking it for another
is refused.

Load only finalized, non-overlapping UTC days after checking the site mapping.
Retain the 64 log-scale duration counts and leave all four audience values null
on days before measurement. Check that each histogram sums to requests. Confirm
both directions of the row comparison in one transaction. Do not import request
logs, browser identifiers, URLs or store data.

The last imported date anchors the 7, 30 and 90 day windows. Totals use
observed days. A missing day in either period suppresses its comparison.
Daily visitor counts can count a returning visitor on multiple days. Visits
weight the period rates. The two response times use the combined original
histogram. These estimates must stay separate from live opt-in measurements.
