# MemQL OS

## MemQL Headless Apps

A **MemQL Headless App** defines data, operations and rules independently
of the screens that use them. A command-line tool, a storefront and MemQL
Interface can use the same operations. Access depends on the caller, the
account and the permissions each operation requires.

An app also says what those permissions are, with `auth.RegisterPermissions`
in the package that links it into a node, as
[Campaigns](campaigns/permissions.go) does: the app's name, whether it is
core, licensed or an instance's own, and for each permission its words, who it
is for, whether it is money and the rights it opens. Every right on an `app:`
resource that the app asks for, or gives to a role, belongs to one permission.
A node does not start where one is missing, or where a permission opens a
right that nothing asks for or gives. This holds for an app of another
repository too. A permission that is of no use without another of the same app
names it in `Needs`, for whoever ticks them. No call is decided by it.

A declaration gives nobody a right: the app's seeds do. A right belongs to one
permission across all apps. One that only Go asks for is known by its seed row
alone, so without a row the start does not miss it. A DSL folder mounted into a
node brings no Go and cannot declare a permission, so its rights are left out of
the check.

The [OS node](node/main.go) includes ten MemQL Headless Apps.

| App | What it does |
| --- | --- |
| [Branding](branding/) | Manages brand kits, versions, default selections, palettes and assets. |
| [Campaigns](campaigns/) | Manages audiences, consent, suppressions, senders, templates, newsletters, automated journeys and email links. |
| [Commerce](commerceapp/) | Reads authorized, store-wide sales reports from bounded aggregate snapshots. |
| [Deployables](deployables/) | Builds and stages packages, publishes sites, controls private previews and manages store bindings and custom domains. |
| [Email](email/) | Connects the email provider and tracks delivery operations through completion. |
| [Fleet](fleet/) | Dispatches bounded inference requests to authorized machines when enabled. |
| [People](people/) | Shows a company's people, groups and open invitations, and lets those who manage them change roles and groups. |
| [Pipelines](pipelines/) | Registers package sources, manages repository access, checks upstream revisions and coordinates [reviewed pipeline attempts](pipelines/hosted.md). |
| [Wholesale](wholesale/) | Configures application forms, accepts submissions, tells a store's team of each new one and controls access to sealed fields. |
| [Work](work/) | Records what was done for a person, through which agent provider, and how it ended. |

For example, Pipelines checks for a new revision. Deployables stages the
result for preview and publishes a selected version. When a visitor joins
a newsletter, Campaigns records consent and runs the journey. Email tracks
the provider's send operation.

## Updating an instance to places

Since places decide who may do what, a title from before opens nothing. Everybody but the Owner is
a member with nothing open until the Owner ticks permissions for them, and an open invitation that
names a title is over. Keep the time short in which nodes of both versions run, because each goes by
its own rules, and end the older API nodes first.

A repository that somebody else connected is not built automatically from then on. Its websites stay
online as they are, and the Owner gets a letter. What changed meanwhile is built once that person has
the permissions `pipelines/connect` and `deployables/build`, or once the Owner has connected it. So that automatic builds never stop, start the new version with `MEMQL_PLACES=off` on every
node first, have the Owner connect the repositories that others connected, and take the setting away
after that. The last released version lets nobody but whoever added a repository connect it, so this
cannot be done before the update.

## MemQL Interface and the Engine

[MemQL Interface](interface/) provides screens. Its [backend](interface/store/)
stores screen versions, votes, appearance and individual choices. It ships
alongside the ten apps. A registered app can serve callers before it has
dedicated management screens.

[Artifacts](artifacts/) are pages that people open inside their AI assistant,
such as the control panel for Fleet and People.

The Engine supplies shared services such as identity, accounts and access
control. The [node entry point](node/main.go) shows which packages an OS
build includes. Check an instance's deployed version, permissions and
configuration to determine what a particular account can use.
