# Commerce

Commerce owns a store-wide report. The operator tool reads Shopify Admin agreements and replaces one aggregate snapshot. A disabled instance has no connection, subscriber or background task. An authorized client calls `commerceStatistics` with the bare account and site, the production or sandbox placement and a period. The website binds the store. The caller cannot supply a store or shop domain. Each call rechecks membership, site visibility, the binding and the distinct sales grant. Two placements on the same shop share one set of figures.

Build with `make commerce-cli`. Run `bin/os-commerce -account ACCOUNT -store STORE -domain STORE.myshopify.com -directory ABSOLUTE_PATH` under the account that owns a private directory outside the public tree. Use a hidden terminal prompt or a secret manager pipe with a read-only Admin token. Never pass a token as an argument or use a public Storefront token. The default rejects a live shop. A separately authorized live configuration must explicitly specify `-development=false`. The API needs read-only access to the aggregate directory through `MEMQL_COMMERCE_DIR`. The operator and API must both be able to read the files, which have mode 0600. Keep the credential outside this mount. No credentials or raw orders are written by the collector.

The reader uses Admin GraphQL 2026-07 with read_orders, without customer contact fields. A successful refresh replaces all five windows atomically. Schedule repeated runs through the operator's existing scheduler, for example every 15 minutes. A failed pass keeps the previous timestamp. The API hides an overdue snapshot after 30 minutes. No changes to the remote shop or webhooks are made.

## Scheduled reads

For an installed app and store in the same Shopify organization, the scheduler can pass one private JSON object containing only `client_id` and `client_secret` to standard input and add `-client-credentials` to the command. The operator provides the shop domain from trusted configuration. Keep the secret manager and its pipe private to that job. Never supply these values as arguments, embed them in the image, mount them in the report directory or pass them to the browser or API. The collector makes one [client credentials exchange](https://shopify.dev/docs/apps/build/authentication-authorization/client-credentials-grant) per run, by default checks for exactly `read_orders` and uses that token for every order page in the run. This mode refuses interactive input. The default mode still accepts an existing read token.

The app also needs [level 1 order data access](https://shopify.dev/docs/apps/launch/protected-customer-data). Leave individual protected contact fields unselected. Run a single writer for each account and store. Avoid overlapping jobs, alert on a failed run, and verify the latest timestamp through the API. The CLI exits after each run. No schedule is installed by the build.

## Coverage

The bounded scan reads the last 59 days of updates within Shopify's default order history grant. Large, truncated, malformed or unknown results fail closed. Older order changes outside this grant can be missed. Only full current windows have totals. Comparable prior windows end at the same local point in the prior period. Rankings on an incomplete period describe recorded dates only. Cancelled orders are excluded, including their returns. Development data includes tests. Live data excludes test orders. Sales are store-wide across channels. The report performs no extrapolation, currency conversion or wholesale classification.

## Buyers and products

The default reader groups products by order title and leaves buyer classification unavailable. For an approved development store, first roll out the compatible reader with `MEMQL_COMMERCE_REFERENCES=on` on the reader container only. Confirm a refresh with the existing order grant. The development client-credentials flow now also accepts the exact set `read_orders`, `read_products` and `read_customers`. Other scopes are refused. Approve the two extra permissions separately before changing an app. For rollback, first restore the order-only grant and verify a basic refresh before removing the flag or reverting to an earlier image.

The expanded query selects only the [customer](https://shopify.dev/docs/api/admin-graphql/2026-07/objects/Customer) and [product](https://shopify.dev/docs/api/admin-graphql/2026-07/objects/Product) IDs attached to orders and line items. No contacts, addresses or profiles are selected. References are transient. The aggregate snapshot contains buyer counts and product labels with opaque lookup keys. It omits buyer and order IDs. A missing reference field fails the scan. A null buyer is an unassigned order. A deleted product falls back to the original line title.

**Buyer breakdown** counts each observed buyer once per period. A buyer with a counted order before the period is returning. Otherwise the buyer is new within the available history. Show the observation boundary because an older purchase may be outside the scan. Report orders without assigned customers separately.

**View product** takes the key of an item in the selected period’s top 100 by net sales or net units. The query repeats all site and sales checks and resolves that key only against the current authorized snapshot. It returns five product measures with gaps and previous values where available. No shipping, store-wide counts or customer references belong to this projection. An unknown key, revoked grant or invalid snapshot cannot expose the previous data.

**Reconcile with the merchant's reference reports before granting client access.** This first adapter uses signed shop-money sale amounts, product discounts before tax, separately dated reversals, and net units. Total sales includes shipping, duties and fees, excluding tips and gift cards. Sales reversals do not prove a cash refund. A nonzero unallocated adjustment needs reconciliation. The report uses the store's time zone. The current interval is still in progress. A partial month, a recent store installation, a currency change or a permission change can prevent a reliable comparison.

## Business access and the in-pod development reader

The Instance Owner reads the sales. For anybody else the API refuses them and hides the report entry point unless the account and signed-in user have an explicit business grant. Set `MEMQL_COMMERCE_READERS_SHA256` to a comma-separated list of lowercase SHA-256 digests of the UTF-8 text `account/user` using bare identifiers with no newline. An absent or malformed list denies everybody else. The list is an authorization setting. A digest is an identifier, never a login credential. The API still checks membership, site access, Deployables and sales capabilities. Apply grant changes to all replicas and recheck the API with the old session.

In a separate container run the node image with argument `commerce-reader`. Set `MEMQL_COMMERCE_DEVELOPMENT_STORE` to `account/store/shop.myshopify.com` and `MEMQL_COMMERCE_DIR` to a new directory within a shared memory volume. Set both on the API as well. Only the reader mounts the private app credential JSON at `/etc/commerce/credentials` and can write to this volume. Give the reader no application or database credentials. Use matching non-root user IDs. The reader runs at startup and every 15 minutes after success. A failed read retries after one minute. The pin is for reporting only. It requires the exact binding and a development snapshot regardless of the storefront's original development flag. Every refresh checks the provider's domain and development plan before requesting order data. A live shop is refused.

## Paid orders for review invitations

Review invitations ([deployables/management.md](../deployables/management.md)) start from paid orders and need the buyer's address, which the sales reader never asks for. They have a reader and a Shopify app of their own. Run the node image with argument `review-orders-reader` in a separate container beside the workbench node. It answers one three-day window of orders, or one order as it is now, over a socket in a directory that only its own user can open. It keeps nothing: no order or address is written to disk or to a log.

| Setting | Where | Value |
|---|---|---|
| `MEMQL_REVIEW_ORDERS_STORE` | reader and workbench | `account/store/shop.myshopify.com`, the one store whose orders are read |
| `MEMQL_REVIEW_ORDERS_DIR` | reader and workbench | a new directory within a shared memory volume |
| `MEMQL_REVIEW_ORDERS_LIVE` | reader | `on` allows a live shop. Without it only a development shop is read |
| `/etc/review-orders/credentials` | reader only | the app's private JSON with `client_id` and `client_secret` |

Give the reader no database, instance or email settings, and the same non-root user ID as the workbench. The app needs, and the reader accepts, exactly these permissions:

- `read_orders`: the [orders](https://shopify.dev/docs/api/admin-graphql/2026-07/objects/Order) of the last 60 days. An invitation goes out at most 59 days after the order, so `read_all_orders` is not needed.
- `read_products`: the handle of the [product](https://shopify.dev/docs/api/admin-graphql/2026-07/objects/Product) on each line, which the review link names.
- [Protected customer data](https://shopify.dev/docs/apps/launch/protected-customer-data), level 1 for the orders, and level 2 for the field Email alone. Leave name, address and phone unselected. Level 2 comes with duties for whoever runs the instance, among them limited access to the data, a record of that access, separate test and live data, and encrypted backups.

A shop that has not approved the Email field makes Shopify answer with an error, and the reader then answers nothing. `read_customers` is not asked for: a subscription's buyer is known by their address. In a development shop, whose orders are all tests, a test order counts. In a live shop it never does. A window holds at most 500 orders, and an order's first 25 lines are read. An order of a window that cannot be used, such as one with no payment status, is left out, and the workbench's log says how many were. A unit price with more decimals than the currency is read as it is. When Shopify says to slow down, this reader and the sales reader wait one, two and three seconds and ask for the same page again, then give up until their next pass.
