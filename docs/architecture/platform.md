# Platform

The platform is everything the feature areas share: one binary, one database,
authentication, RBAC, menus, audit, the API envelope and the web UI shell.
Feature areas are described in the other [architecture](README.md) documents.

## Delivery shape

- One Go binary (`cmd/optimus`) serves the API under `/api/v1`, Swagger at
  `/swagger/index.html` and the embedded Vue build at `/`. Subcommands:
  `server` (default), `migrate`, `seed`, `vault-keygen`, `version`.
- PostgreSQL 17 is the only store. Goose migrations are embedded and
  append-only; published migrations are never edited (see
  [recovery](../operations/recovery.md) for the schema-head table).
- The container image and the release archives are built from the same
  source. `docker-compose.yml` runs `postgres`, one-shot `migrate` and `seed`,
  then `optimus`, all from one image selected by `OPTIMUS_VERSION`.
- One application instance per database. In-process schedulers and workers
  (inventory sync, compose deployments) assume a single instance.
- Configuration is YAML plus `OPTIMUS_*` environment overrides; see
  [configuration](../operations/configuration.md).

## Backend structure

- Each module under `internal/modules/<area>` is layered
  `dto.go` → `repo.go` → `service.go` → `handler.go`. Handlers bind and
  validate, services own business rules plus audit and cache effects,
  repositories own GORM access.
- `cmd/optimus/server.go` is the only composition root: it loads
  configuration, opens the vault and database, registers permissions, builds
  the shared RBAC cache and audit recorder, wires credential consumers and
  cross-module counters, and mounts routes.
- Cross-module checks (for example "is this cluster used by applications")
  are small interfaces declared by the owner and injected at the composition
  root; modules do not import each other's internals.

### API envelope and errors

- Business JSON responses use `{code, data, message, message_key?}`;
  `code = 0` is success. `GET /api/v1/health` is the exception and returns a
  raw `{db, version}` probe for container health checks (GET only).
- Errors are created with `apperr.New`/`apperr.Wrap` and carry a numeric code
  plus an i18n `message_key`. Raw upstream or SDK error text never reaches the
  client. Codes live in `internal/infra/errors/codes.go`: `40xxx` generic,
  `41xxx` Kubernetes, `42xxx` Helm applications, `43xxx` inventory, `44xxx`
  Docker, `45xxx` Git, `46xxx` user groups and data policies. See
  [troubleshooting](../operations/troubleshooting.md).
- Unknown `/api*` and `/swagger*` paths return the envelope with `40401`,
  never the SPA shell.

## Authentication

- Username/password login (bcrypt) returns a short-lived JWT access token
  (`jwt.access_ttl`, default 15m) and an opaque refresh token
  (`jwt.refresh_ttl`, default 168h). The JWT secret must be at least 32 bytes.
- Refresh tokens are stored hashed and **rotated** on every refresh. Presenting
  a revoked refresh token is treated as replay: all of the user's refresh
  tokens are revoked and `auth.refresh.replay` is audited.
- Refresh also requires the token's user to exist and be enabled. A disabled
  user's refresh is refused with `40105`, all of their refresh tokens are
  revoked and `auth.refresh.failed` (`account_disabled`) is audited; a deleted
  user's refresh returns `40102`. Disabling a user through the user service
  revokes their refresh tokens in the same transaction as the status change
  and its audit event.
- Login is rate-limited per IP and per username (default 5 per minute, 1 minute
  block); rate-limited attempts are audited.
- The browser keeps tokens in the persisted auth store. Refresh is
  single-flight per tab and serialized across tabs with the Web Locks API;
  tabs re-read storage before refreshing and follow each other's sign-out
  through `storage` events, so concurrent tabs never replay a rotated token.
- `server.trusted_proxies` is empty by default, so the client IP used for
  rate limiting and audit is the TCP peer; set it only to the TLS proxy.

## Authorization

- Permission codes (`<area>:<resource>:<action>`) are declared only in
  `internal/infra/permissions/codes.go`, registered into the database at
  startup and listed in [permissions](../permissions.md) (`make dump-perms`).
- Users have roles; roles have permissions. Resolution excludes soft-deleted
  users and roles and is cached in a shared permission cache (TTL 60 s, single
  process) that services invalidate when roles, user roles, role permissions
  or user status change.
- The cache carries a global generation counter. Every invalidation bumps it;
  an entry is served only if it was loaded under the current generation, and
  a load that raced an invalidation is neither stored nor served, so a late
  load cannot refill revoked codes. `InvalidateUser` also bumps the global
  generation, so every cached entry (not only that user's) reloads.
- `RequireActiveUser` runs after JWT authentication on protected routes and
  rejects disabled or deleted users with `40105` even while their access token
  is unexpired.
- Routes are protected by nesting `Group("", RequirePermission(...))`; passing
  middleware as variadic route arguments is not equivalent.
- Built-in roles, re-applied by every `seed`:
  - `admin`: every permission;
  - `editor`: every permission except `system:*`;
  - `viewer`: every `*:read` permission except `system:*` and `credentials:*`.
  Custom roles keep their grants and must be granted new permissions
  explicitly after upgrades.
- `credentials:*:use` codes exist for role visibility only; consumption is
  authorized by the feature permission of the caller (for example deploying a
  compose app), not by `:use`.

## User groups and data policies

- Function permissions say what a user may do; data policies say which asset
  data. Data policies currently scope Inventory only; the rules are in
  [inventory](inventory.md#data-scope).
- User groups (`user_groups`, `user_group_members`) carry data policies only:
  membership never grants roles or function permissions and does not touch
  the permission cache. Codes are unique among live groups (`46001`).
  Adding members also needs `system:user:read`, and the server enforces it:
  a `PUT /system/user-groups/:id/members` whose set contains any user who is
  not already a member is refused with `403` (`40302`) under the group lock,
  before user IDs are checked, so it writes nothing, records no audit event
  and never reveals usernames or whether an ID exists. Removing members, or
  resubmitting the current set, needs only `system:user_group:write`. The
  member picker hides additions without `system:user:read`.
- `asset_access_policies` rows name exactly one subject (user, group or role,
  three nullable foreign keys with a check) and one target (one account or all
  accounts). Missing or deleted targets fail with `46101`, subjects with
  `46102`. Limits (names, regions, patterns, tag pairs and keys) are enforced
  by the service and by named check constraints.
- The policy API (`/system/data-policies`) uses a strict decoder: unknown
  fields and non-string tag values fail with `40002`. Update is a full
  replace guarded by optimistic concurrency: the body carries
  `expected_updated_at`, the `updated_at` of the version the editor opened
  (required, `40002` when missing). After locking the policy row a different
  stored value fails with `46103`; the form keeps the draft and asks the
  administrator to reload. Account and subject pickers have their own minimal option
  endpoints and do not depend on the caller's asset scope. Subject options of
  type `user` also need `system:user:read` and of type `role`
  `system:role:read` (`403` otherwise); groups need only
  `system:data_policy:read`. The form offers only the subject types the
  editor may list; an edited policy keeps its current subject shown without
  searching. Preview counts the
  draft per family intersected with the editor's own read grants and returns
  zero for every family without `assets:resource:read`.
  `/system/data-policies/effective?user_id=` lists, with source (direct, group
  or role), only the grants the resolver would apply.
- Write responses for cloud accounts, user groups and data policies are `{id}`
  unless the caller holds the matching read code. The handler decides the
  shape before the write: an `{id}` write never reads the detail, so a
  failing read cannot affect it. A full response is read inside the write
  transaction, so a failed read rolls the write back rather than reporting a
  committed change as failed, and a member replacement returns exactly the
  set it committed. The handler trims again with the same permission answer.
- Deleting a user, group or role takes `FOR NO KEY UPDATE` on the subject and
  deletes its policies (and memberships) in the same transaction with audit;
  policy writes lock the subject `FOR SHARE`. Subject and account deletion
  share one cascade step (`datapolicy/policyrows`): while holding the parent
  lock it locks the matching policy rows `FOR UPDATE` in ascending ID order,
  then deletes the locked rows (bound as one `bigint[]` parameter, so any
  number of policies fits), so overlapping cascades wait instead of
  deadlocking. Group, membership and policy
  mutations are audited with summaries (IDs, kind, target), not full
  conditions.
- Codes: `system:user_group:read|write|delete` and
  `system:data_policy:read|write|delete`, held by `admin` only. There is no
  delegated administration.

## Menus and seed

- `seed` is idempotent: it creates the first administrator (password printed
  once, never reset), the built-in roles and their grants, and the menu tree.
  Menu codes are stable; renames happen in place so menu IDs and custom grants
  survive.
- Only a completely fresh install (no users, no roles including soft-deleted
  ones, no earlier initialisation event) also gets two admin-role data
  policies, created under an advisory lock with an initialisation audit event:
  read on every family of all accounts, and manage on all accounts. Upgrades,
  reruns, restored backups and repaired roles never get them; the operator
  creates them by hand (see the [inventory checklist](../testing/inventory.md)).
- Top-level menus: Dashboard, Assets (Overview, Inventory, Sync Center), Containers (Kubernetes,
  Docker), Applications (Apps, Chart Repos), Observability (Coming Soon page),
  Credentials (SSH Keys, Kubeconfigs, Cloud Keys) and System (Users, Roles, User
  Groups, Data Policies, Permissions, Menus, Audit Logs). Menu names are locale
  keys, so wording changes need no reseed.
- The Assets parent and the Sync Center row carry no permission code; the
  sidebar, the route guard (`meta.sectionGroup`) and the default section
  decide visibility with one predicate, `anySectionOpen` over each section's
  permission codes (Sync Center sections: accounts, rounds, runs). The retired
  Accounts and Sync Runs URLs redirect to `/assets/sync/accounts` and
  `/assets/sync/runs`.
- The Assets children are, in order, Overview (`assets.overview`,
  `/assets/overview`, `assets/Overview`, `assets:resource:read`, sort 1),
  Inventory (`assets.inventory`, sort 2) and Sync Center (`assets.sync`,
  sort 3); existing rows keep their IDs. `assets.overview` is a reserved
  code: immediately before inserting it the seed runs a preflight that
  accepts no row (the seed creates it) or exactly one live row under the
  live Assets parent with the built-in path and component and no **live**
  children (adopted as is; a soft-deleted child does not disqualify it, by
  choice, since it is no longer part of the tree). Anything else (a
  soft-deleted row, a duplicate, another path, component or parent, or live
  children) fails with `assets overview menu collision: reconcile reserved
  menu codes before seeding` and rolls the whole seed transaction back.
- The seed advisory lock serializes seed processes only; ordinary menu
  writes (the Menus page and API) do not take it. Run `seed` against a
  stopped server or otherwise quiesce menu writes: during an online reseed
  on a database that lacks a reserved row, a custom row committed between
  the preflight and the insert could be adopted and overwritten.
- A user whose server menu omits Overview or Inventory (no
  `assets:resource:read`) has no dynamic `/assets/overview` or
  `/assets/inventory` route and gets the 404 catch-all there, while
  `/assets/sync` always has a route and is 403 when no section is readable.
- `web/src/test/fixtures/menu-contract.json` is the reviewed snapshot of the
  seed menus used by frontend route tests.

## Audit

- One shared recorder is created at the composition root; every mutating
  service path records through it, usually in the same transaction as the
  change. Do not construct a second recorder.
- Rows carry actor, action, target, IP, user agent and a JSON payload. Secrets
  never enter payloads: credential and environment changes record names or
  key names only. Deleted objects keep a name snapshot in the payload.
- Background work records its own history tables (inventory sync runs,
  compose deployments) rather than audit rows, except where a user action
  started it.

## Web UI

### Serving

- `internal/infra/webui` is Gin's `NoRoute` handler, so API routes always win.
  The embedded build is preloaded with ETags and gzip variants;
  `server.web_dir` serves a build from disk instead.
- Hashed `/assets/*` files are immutable, `index.html` is `no-store`, other
  files revalidate. Only GET and HEAD are served. Client routes fall back to
  `index.html`; missing hashed or dotted resources return 404. Under
  `/assets/`, only known pages (`/assets/overview`, the Inventory sections
  `/assets/inventory/{search,compute,network,databases,changes}`, the network
  types `/assets/inventory/network/{vpcs,subnets,firewalls}`, the Sync Center
  sections), legacy list URLs and valid detail URLs fall back to the shell;
  other paths there, such as `/assets/inventory/network/eips`, return 404.
- `SecurityHeaders` sets `nosniff`, `X-Frame-Options: SAMEORIGIN` and a
  referrer policy on every response. The embedded UI is same-origin and needs
  no CORS entry.

### Application shell

- Bootstrap order: Pinia, Ant Design Vue, i18n, API client, module APIs,
  router guards, mount. On the first authenticated navigation the app loads
  `/me`, `/me/menus` and `/me/permissions` in parallel, registers dynamic
  routes and replays the original URL.
- Permissions are enforced twice from the same store: route
  `meta.permission` and the `v-permission` directive. Components never fetch
  permissions themselves.
- The API client validates the envelope, turns non-zero codes into
  `BizError`, and replays each request at most once after a shared refresh.
  Streams (pod logs) use `fetch` + `ReadableStream`, never `EventSource`, so
  the token stays in the `Authorization` header; logout aborts them.
- Locales are `zh-CN` and `en-US` with enforced key parity
  (`bun run i18n:check`). The app locale also selects the Ant Design locale
  and the Day.js locale (`zh-cn` or `en`, `applyDayjsLocale`), which the
  date pickers use for month and weekday names. Frontend paths are
  lowercase kebab-case.
- Theme (light/dark/system) and language are switched from the sidebar account
  menu. The jade palette lives in `web/src/theme/brand.ts`; custom surfaces use
  Ant Design tokens. Absolute timestamps use a 24-hour clock
  (`web/src/utils/date-time.ts`).
- Section areas (Inventory, Sync Center, Kubernetes, Docker) show their
  sections as header tabs (`useSectionNav`). The asset areas (Inventory, Sync
  Center) hide the tabs and show the page name when only one section is
  readable; Kubernetes and Docker keep a single tab. The header also shows the version, Docs and Submit
  issue. Users with `assets:resource:read` (via `v-permission`) get an asset
  search box before the version: Enter opens
  `/assets/inventory/search?q=<trimmed>`, an empty box does nothing, and below
  768 px it collapses to an icon that expands the input. The tools also give
  way to the header's measured content width (the sidebar takes the rest,
  `web/src/components/header-layout.ts`): below 900 px the version and link
  labels are hidden, below 640 px the search box collapses to its icon, so
  the section tabs keep room for at least the active tab in both languages
  and sidebar states. A section group may name a `defaultSection`: the
  Inventory base `/assets/inventory` (trailing slash included) is redirected
  by the route guard, by replace and keeping query and hash, to
  `/assets/inventory/compute` whenever Compute can open, and the active tab
  falls back to the default before the first readable section. The Network
  section has an in-page type switch (VPCs, Subnets, Firewalls) above the
  toolbar; each type is its own URL
  (`/assets/inventory/network/:type(vpcs|subnets|firewalls)`), and
  `/assets/inventory/network` lands on the first type in scope. Legacy list
  URLs are guarded `beforeEnter` records with the target section's meta;
  they keep query and hash and reach the target in one hop:
  `/assets/inventory/instances` and `/assets/instances` go to Compute,
  `/assets/inventory/vpcs` and `/assets/vpcs` to Network > VPCs,
  `/assets/inventory/firewalls`, `/assets/firewalls` and
  `/assets/security-groups` to Network > Firewalls, and `/assets/databases`
  to Databases ([workspace state](../workspace-tabs.md)). The tab strip scrolls with a hidden scrollbar; after
  any layout change (strip resize, language, tool compaction or search
  expansion) or section change it moves by the minimum delta, once per
  frame, to keep the active tab fully visible, and never reacts to manual
  scrolling.
  `web/public/optimus-logo.svg` serves the sidebar, login and favicon
  ([branding](../branding.md)). In section areas list cards have no title,
  create actions sit in the filter row and resource-type switches sit above
  the toolbar. Only approved list state is kept across navigation; see
  [workspace state](../workspace-tabs.md).

## Decisions

- **Single binary and one image** instead of separate API, web and nginx
  images: one version to deploy, no proxy configuration to keep in sync.
- **Append-only migrations with a consolidated v0.1.0 baseline**: earlier
  development migrations were collapsed into 00019 before the first release
  (see [history](../history.md)); since then only additive migrations.
- **Rotating refresh tokens with replay detection** over long-lived access
  tokens: a stolen refresh token is usable once and then revokes the session.
- **Permission codes in code, roles in the database**: code owns what can be
  checked; operators own who gets it.
- **Out of scope:** SSO/OIDC, multi-tenancy, multiple application instances
  sharing one database, and an observability backend (the Observability menu
  is a placeholder).
