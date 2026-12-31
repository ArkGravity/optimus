# Single-page workspace and container navigation

The 2026-11-12 navigation update replaces the application menu-tab bar. Clicking
a sidebar menu opens that page directly; browser Back/Forward remains available.
Only one page is mounted at a time. There is no close-tab or empty-workspace flow.

Safe filter, pagination and scroll controls remain in memory per route. They
are cleared on logout or changes to permissions/menus; a reload starts a fresh
workspace. The saved scroll offset is re-applied while a visit's content
grows, until the user interacts or the page claims the scroll for an
explicit target (`useScrollClaim`, used by the Sync Runs focused run), which
then wins over the restore. Pages fetch current data on each visit. API responses, form drafts,
credentials, Secret data and active streams are never saved in page state.
Installation, upgrade and profile forms retain their unsaved-change guards.

Containers / 容器管理 has two built-in sidebar children. Pages with sections
show them as tabs in the app header in place of a breadcrumb; other pages show
their menu name there. Asset detail pages keep their section tab highlighted.

- Kubernetes: `/containers/kubernetes`, with permission-filtered header tabs for
  Clusters, Nodes, Namespaces, Workloads, Network, Storage and Configs. Each
  section has a direct URL under `/containers/kubernetes/<section>`.
- Docker: `/containers/docker`, with header tabs for Hosts, Images and Containers.
  Each section has a direct URL under `/containers/docker/<section>` and every
  section requires `docker:environment:read`. Mutation controls (host
  create/edit/delete, image delete/prune, container start/stop/restart/delete)
  additionally require `docker:environment:write`; connection tests are reads.
  Images and Containers share the selected host from HostPicker; an absent
  selection shows a prompt and never auto-selects. Deleting the selected host,
  or a persisted host that no longer exists, clears the selection. Image and
  container lists are live Docker API reads; late responses are discarded after
  host or permission changes. Host passwords are write-only and never shown.

List cards carry no page title (the header already names the page); create
actions sit in the filter row. Resource-type switches sit above each resource
toolbar. The Clusters section has no cluster picker; the other
Kubernetes sections select the cluster. Storage
offers PV, PVC and StorageClass with `k8s:storage:read`; only PVC uses a namespace
filter. Configs offers ConfigMap and Secrets, each with its existing permission.
Nodes and Namespaces keep `k8s:cluster_resource:read`; Events remain available
in the Namespaces card. Existing workload, network, cluster and Secret-reveal
permissions remain unchanged. Resource pages use the shared selected cluster and
namespace; an absent cluster selection shows a prompt and never auto-selects.
Late list/detail/reveal responses are discarded after scope changes or unmount.

For existing installations, run migrate (head includes `00021_create_docker_hosts.sql`)
then `optimus seed` with the updated binary to update built-in menus and
built-in role grants (admin/editor receive `docker:environment:write` through
normal seed rules). Seed preserves the old parent and Clusters menu IDs, moves
custom descendants off retired built-in menu rows and rejects reserved-code
collisions atomically. Custom roles must receive Storage/Docker permissions
explicitly. Migrations 00001–00020 remain immutable; 00021 is additive.
Legacy `/k8s/...` page URLs check their existing permission before forwarding to
the corresponding new page; Kubernetes HTTP APIs remain under `/api/v1/k8s`.
Docker HTTP APIs are under `/api/v1/docker`.

Assets / 资产管理 has three built-in sidebar children, in this order:

- Overview / 概览: `/assets/overview` (`assets:resource:read`, also the
  seeded menu code), one page without sections or tabs. Its only URL state
  is `?provider=` (one of `aws`, `aliyun`, `gcp`), written by replace; "All
  providers" removes it, and an invalid or empty value is removed by replace
  while the request is sent without it. Nothing is retained in page state:
  every visit fetches the scope summary and the overview again. The page
  clears at once on a scope, identity, permission or provider change and
  drops late responses; a provider change and the retry also refresh the
  scope summary, so a data-policy change without an RBAC change is picked
  up. Family cells link to the family lists with the one-shot
  `overview_provider` field (below); "All changes" opens Changes with the
  exact `since`/`until` of the recent tile and the provider; a Run link
  (sync readers, items with `sync` only) opens
  `/assets/sync/runs?round_id=<round>&focus_run=<run>`. The page states are
  described in the [inventory architecture](architecture/inventory.md#overview).
- Inventory / 资产清单: `/assets/inventory`, with permission-filtered header
  tabs for Search, Compute, Network, Databases and Changes, each needing
  `assets:resource:read` (also the seeded menu code). Compute is the default:
  the route guard replaces `/assets/inventory` (query and hash kept) with
  `/assets/inventory/compute` (`defaultSection`), never the generic first
  readable tab, while the header search box keeps opening Search. Each
  section has a direct URL under `/assets/inventory/<section>`. Lists stay
  cross-account and keep the existing provider and account filters. A
  family list loads its account choices only for a signed-in user holding
  both `assets:resource:read` and `assets:account:read`; losing either
  clears the choices, drops any pending account page and sends no account
  or sync-run lookup.
- Network (`/assets/inventory/network`) has an in-page type switch above
  the toolbar, always shown: VPCs (`vpcs`) and Subnets (`subnets`) need the
  `network` family, Firewalls (`firewalls`) the `firewall` family. Choosing
  a type pushes `/assets/inventory/network/<type>`; any other type, such as
  `/assets/inventory/network/eips`, is the 404 catch-all (and 404 from the
  server). Types are shown by permission, never by data presence. The bare
  section path **waits for the scope summary** of the current identity and
  sends no list request before it lands:
  - pending: a spinner, no list and no landing (a direct type URL also waits
    before mounting its list);
  - fetched with a read grant: replaced (query and hash kept) with the first
    type whose family is in scope, so a firewall-only reader lands on
    Firewalls, else VPCs;
  - fetched without a read grant: lands on VPCs and shows "no asset scope"
    with the data-policy link below the switch, without a list request;
  - failed: shows "Could not load your asset data scope" with a retry, lands
    on VPCs and mounts the list below the alert.
  A type whose family the summary leaves out shows "scope does not include
  this resource type" and sends nothing; the switch keeps working. A landing
  computed for an earlier identity, or for a route already left, is dropped.
  The other sections keep the PR 1 rule: while the summary is unknown they
  mount their list, which may send one request before a fetched summary
  without a read grant (or without the section's family) replaces it with
  the notice. Each network type keeps its own in-memory filters and page,
  because page state is keyed by route path; switching types also remounts
  the workspace, so the scope summary is fetched again on every remount (a
  landing costs two scope requests). Subnets (`/network/subnets`) is the
  standalone subnet list (`GET /assets/subnets`), including orphaned subnets.
- **Overview handoff.** An Overview cell links to the family's canonical
  list path with `?overview_provider=<provider>`. The target list reads it
  before its account watcher and first load, replaces its retained filters
  with `{provider}` and page 1, and removes only that field from the URL by
  replace, so the first request is already narrowed, Back and Forward never
  carry the field and never re-seed, and the link also works in a new tab
  or after a reload. A same-path navigation that adds it resets filters and
  page and loads once. An invalid value is ignored and removed. The field
  survives a legacy redirect or the network landing (query is kept) and is
  consumed by the list that finally mounts.
- **Relation drill-downs.** The instance (`/assets/inventory/compute`),
  subnet (`/assets/inventory/network/subnets`), firewall
  (`/assets/inventory/network/firewalls`) and database
  (`/assets/inventory/databases`) lists accept the pair
  `related_to=<source asset key>&relation=<group ID>`. The VPC list does
  not. The Related card's "N more" link opens it by push, so Back leaves the
  drill-down.
  - **URL-only.** The pair lives only in the URL and is never written to
    page state. While a pair is active the list does not retain its
    controls: the stored page state keeps the list state from before the
    drill-down.
  - **Entry.** A new valid pair (a fresh entry or a same-path change of the
    pair) starts at page 1 without the restored filters and keeps the page
    size. It omits `include_deleted`, which is shown unchecked and disabled
    while the pair is present. The pair is sent on every request, and
    filters the user adds afterwards are combined with it. A late response
    for an earlier pair is discarded.
  - **Validation.** The client checks the pair against the same tuple
    matrix as the server: single non-empty values, a relation whose target
    is this list, a source key of the matrix source family and provider,
    and a row ID of 1 to 9223372036854775807 compared as a decimal string.
    An invalid or half pair is removed by replace (other keys and the hash
    are kept), and the list then requests without it. A bare numeric AWS
    key is rewritten to `aws:<source family>:<id>` by replace.
  - **Banner.** The list shows "Showing <family> related to <source key>".
    The two GCP instance → firewall groups add the group's own line below
    it, the same copy as on the Related card: `R3.declared` "Firewalls whose
    declared targets include this instance (reachability not evaluated)"
    and `R3.service_accounts` "Firewalls on this network targeting service
    accounts (not evaluated)". Ordinary reverse links have no second line.
  - **Clear.** "Clear relation" in the banner removes the pair by replace,
    keeps the current filters at page 1 and retains them from then on. Back
    afterwards goes to the page before the drill-down.
  - **Back.** Leaving the drill-down by Back (the pair disappears from the
    URL) restores the retained state from before the drill-down, so
    filters edited during the drill-down are kept only through Clear.
  - **With `overview_provider`.** Both are read in one normalization pass:
    the provider seeds the filter, the pair stays, and one replace removes
    `overview_provider` and normalizes or drops the pair. Exception to the
    overview handoff: because the pair is active, the stored page state is
    **not** replaced with `{provider}` and keeps its earlier filters until
    the pair is left.
  - The Related card itself is not list state: it is mounted only on a
    detail's Details tab and keeps nothing across navigation.
- Sync Center / 同步中心: `/assets/sync`, with sections Cloud Accounts
  (`accounts`, `assets:account:read`), Sync Rounds (`rounds`) and Sync Runs
  (`runs`), the last two each needing both `assets:sync:read` and
  `assets:resource:read`, as their APIs require. Each
  section has a direct URL under `/assets/sync/<section>`. The menu row and the
  Assets parent carry no permission code, so the raw `/me/menus` keeps them
  for every user; the sidebar entry, the base route guard (`meta.sectionGroup`)
  and the default section all use one predicate, `anySectionOpen` over
  `canOpenSection`. A user holding only one of the two sync-run codes sees no
  Sync Runs entry and sends no sync-run request; a user with only
  `assets:sync:read` sees no Assets entry at all. The account-only "no asset
  scope" notice and its data-policy link sit above the accounts list.
- In the asset workspaces (Inventory, Sync Center) the header hides the
  section switcher when only one section is readable and shows the page name
  instead; Kubernetes and Docker keep the switcher with a single tab.
- Search (`/assets/inventory/search`, `assets:resource:read`) is the first
  tab; `/assets/inventory` still lands on Compute. All of
  its state (`q`, `q_mode`, provider, account, region, tag key/operator/value
  and each group's page and size) lives in the URL, not in page state; the echoed `match` is shown as a chip
  and never written back. Result groups (Instances, Databases, VPCs, Subnets,
  Firewalls) render and request only for families in the scope summary
  (`network` covers VPCs and Subnets), page independently and drop late
  responses after query, filter, scope, identity, page or size changes. Each
  group's non-default page and size are in the URL as `<family>_page` and
  `<family>_size` (for example `vpc_page=3&vpc_size=20`), so Back from a
  detail and reload restore every group's page; paging one group reloads only
  that group and keeps unsent edits in the query bar, and a criterion edit
  drops every group's page. Submitting unchanged criteria keeps every
  group's page and size and retries only what failed (the scope lookup, a
  rejected query or the failed groups). Searches wait for a fresh scope
  summary: a failed lookup is shown with a retry, and a rejected query is
  reported once above the groups. A group whose total shrinks below its URL
  page is moved (URL replace) to its last valid page and re-requested. Rows
  link to the named detail routes and record the search location in the
  history entry's state (`assetsSearchFrom`), so the detail's in-page Back
  returns to that search (only an internal `/assets/inventory/search` or
  `/assets/inventory/changes` location is honoured; a detail opened any
  other way returns to its family list). Subnet rows link to the subnet
  detail like the other families and keep their network reference column.
  The header search box opens this section.
- Changes (`/assets/inventory/changes`, `assets:resource:read`) is the last
  tab. All of its state lives in the URL, not in page state: the
  window (`since`, `until`), `provider`, `account_id`, `family`, `kind`
  (canonical order), `source`, `region`, `field`, `size`, and the paging
  `cursor` and `direction`. Empty values are never written or sent. The
  range picker always shows the frozen bounds themselves (never a preset
  label inferred from their span, so a historical or bookmarked window is
  not presented as a recent one) and edits them as a custom range; a custom
  range over 31 days or with the end not after the start shows an error and
  sends nothing. The last 24 hours, 7 days and 31 days buttons are actions:
  each click, including the one that produced the current window, counts
  back from the server clock (the last `as_of` plus the elapsed client time)
  and drops both cursor fields. The
  window is frozen: when a current response echoes bounds that differ from
  the URL (missing, preset or non-canonical), the URL is **replaced** once
  with the server's strings, without a second request, so reload, Back and
  a later visit re-request the same absolute window and never re-resolve a
  preset. Filter, window and size changes replace the URL and drop both
  cursor fields (a family change also drops `field`); Older and Newer push
  the returned cursor and direction, so Back walks the pages. A cursor page
  also offers First page, which pushes the same filters and frozen window
  without the cursor fields; an empty cursor page says only that this page
  has no entries (retention may have pruned what it continued from), never
  that the window matches nothing, so a stale bookmark always has a way
  back. There is no total. One generation token drops late responses. The UI never offers
  `account_deleted` or `account_delete`; `field` is enabled only for a
  family with Projection v1 fields. Account readers pick the account from
  a selector, a resource-only reader types an account ID and no accounts
  request is sent. The typed ID is raw text (numeric input mode) committed on
  Enter or blur and stays a decimal string from the input to the URL and
  the request (1 to 9223372036854775807, never rounded or coerced); any
  other text, such as `0`, `-2` or `7.6`, shows an error and leaves the
  filter unchanged. The selector's options carry string IDs, so a
  bookmarked ID that matches no option is shown verbatim and a rounded
  numeric value is refused. Asset cells link to the family detail with the list's
  location in `assetsSearchFrom`, so the detail's Back returns to the same
  window, filters and page; deleted assets keep the link and a "Deleted"
  tag. The Run cell (only when the row carries `sync`) links to
  `/assets/sync/runs?round_id=<round>&focus_run=<run>`.
- Sync Rounds (`/assets/sync/rounds`) keeps all of its state in the URL:
  `account_id`, `provider`, `state`, `latest=true`, non-default `page` and
  `size`, and `round=<id>` for the open round drawer. Filter changes return to
  page one and close the drawer; closing the drawer removes `round`; Back and
  reload restore filters, page, size and the drawer. Late list and drawer
  responses are dropped (one generation token each). The drawer lists the
  round's units in plan order; `pending` units read as waiting to run and
  `omitted` units name the round's `close_reason`. Its "View runs" link opens
  `/assets/sync/runs?round_id=<id>`.
- Sync Runs has a `Runs | Health` switch above the toolbar. Runs keeps its
  in-memory filters, except that a `round_id` in the URL resets the restored
  filters and page to their defaults and shows a removable "Round #id" chip;
  the round combines with later filters, and clearing the chip removes
  `round_id` from the URL (Back and reload restore it) and returns to page
  one. A `focus_run` in the URL (from a change row's Run link) resets the
  restored filters and page the same way and requests the run's page; the
  focused run is highlighted with a "Linked run" tag and scrolled into view
  (on initial load, reload and Back alike; the focus wins over the page's
  scroll restore),
  and a run the server cannot focus (purged, out of scope, filtered out or
  in another round) shows "This run is not available" on page one.
  `focus_run` is never retained in page state. Any filter, reset, page or
  size change drops it (URL replace) and discards a late focused response;
  clearing the round chip drops it too. The status column
  shows the derived `state`, so an expired or reaped run reads "Interrupted";
  the status filter still matches the stored status. Health (`?view=health`) keeps its account, provider,
  resource type, state and paging filters in the URL, so the Cloud Accounts
  "last sync" link (`?view=health&account_id=<id>`) and Back restore it.
  Switching views drops the other view's URL filters.

Detail URLs stay at `/assets/vpcs/:id`, `/assets/instances/:id`,
`/assets/databases/:id` and `/assets/firewalls/:id`; subnets have
`/assets/subnets/:id`. Opening one keeps the Inventory menu selected and
highlights its new section: instances highlight Compute, VPC, subnet and
firewall details highlight Network, databases highlight Databases. The
in-page Back goes to the new list paths (`/assets/inventory/compute`,
`/assets/inventory/network/{vpcs,subnets,firewalls}`,
`/assets/inventory/databases`) unless a validated Search or Changes return
path (`assetsSearchFrom`) is present. Each detail has Details and History tabs once the
detail has loaded. History is `?tab=history`, written by replace (other
query keys and the `assetsSearchFrom` return path are kept, so the tab
adds no history entry), and a reload opens it directly. The timeline loads
only while History is active and starts at its first page on every
activation and whenever the asset, the signed-in user, `assets:resource:read`
or `assets:sync:read` changes: the visible page and its cursors are cleared
at once and earlier responses are dropped (without a signed-in user, as
during sign-out, nothing is requested), and coverage lines and Run links
render only while `assets:sync:read` is held. Older and Newer **replace** the visible page with exactly one
server page (a deliberate reading of the spec's paging labels: no appended
or duplicated rows); the paging position is not kept in the URL. A failed
Older, Newer or First page keeps the visible page and its cursors and shows the error
only when the failure is retryable (network, server-side or rate-limited),
so the step can be retried; a definitive answer (hidden and absent alike as
`40401`, or a denial such as `40302`) clears the page, its facts, Run links
and cursors. A cursor page also offers First page, and an
empty cursor page names only that page, never the whole history.

Legacy list URLs check the same permissions as the section they open (a
reader without `assets:resource:read` gets the forbidden page and no
request), then replace the address with the new location, keeping the query
and hash, in exactly one hop:

| Legacy URL | New URL |
| --- | --- |
| `/assets/inventory/instances`, `/assets/instances` | `/assets/inventory/compute` |
| `/assets/inventory/vpcs`, `/assets/vpcs` | `/assets/inventory/network/vpcs` |
| `/assets/inventory/firewalls`, `/assets/firewalls`, `/assets/security-groups` | `/assets/inventory/network/firewalls` |
| `/assets/databases` | `/assets/inventory/databases` |

The moved Sync Center sections redirect the same way: `/assets/inventory/accounts` and `/assets/cloud-accounts`
to `/assets/sync/accounts`, `/assets/inventory/sync-runs` and `/assets/sync-runs`
to `/assets/sync/runs`.

For existing installations, run `optimus seed` with the updated binary. Seed
renames `assets.cloud_accounts` to `assets.inventory` in place, moves custom
children off the retired VPC, firewall, instance, database and sync-run rows,
then deletes those rows. It also clears the Assets parent's permission code
in place, sets `assets:resource:read` on Inventory and adds the Sync Center
row (`assets.sync`). A reserved-code collision rolls the seed transaction
back. Custom roles keep their existing assets grants. Published migrations are
unchanged.

For the Overview (Phase 2 PR 2), run `optimus seed` again with the updated
binary; there is no migration. Seed adds `assets.overview` as the first
Assets child (Overview 1, Inventory 2, Sync Center 3), keeping every existing
row's ID, and fails atomically, changing nothing, when the reserved code is
already taken by anything but the built-in row
([platform](architecture/platform.md#menus-and-seed)). The Inventory menu
path stays `/assets/inventory`, which now lands on Compute.

Quiesce menu writes while seeding. The seed advisory lock serializes only
seed processes, not edits through the Menus page or API, so run the seed with
the server stopped (the documented upgrade order) or with no one editing
menus. Otherwise, during an online reseed on a database that still lacks
`assets.overview`, a custom row created between the preflight and the insert
could be adopted and overwritten.

See also the [platform architecture](architecture/platform.md#application-shell).
