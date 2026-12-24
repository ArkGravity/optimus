# Asset data permissions — design

Date: 2026-12-23 · Branch: feature/assets-explore · Baseline: ad189e2
Roadmap context: [asset management roadmap](2026-12-23-asset-management-roadmap.md) (this is Phase 0).
Reviewed by a builder check and a Codex review (round 3, local `tmp/research/discussion/`).

## Intent

Today every asset permission (`assets:resource:read`, `assets:account:read`, …)
applies to every cloud account. The operator needs to grant visibility of
**part of the estate** to a **user, a user group or a role**. The leading case:
the `dba` role may only see the database assets of one specific GCP account,
optionally narrowed by region, name or tag.

This lands before the roadmap's cross-family search and export (Phase 1A):
every later read — search, counts, export, relationships, change history — is
filtered by the same scope.

## Goals

- Data policies grant asset scope to a user, user group or role.
- Two kinds of grant, managed on one screen:
  - **Resource read grant** — which asset rows are visible.
  - **Account action grant** — which account operations are allowed.
- Resource read grants compile into one SQL predicate applied server-side to
  every asset read: lists, counts, details, nested reads, account lists, sync
  runs, the dashboard numbers built from them, and `assets.Consumer`.
- User groups as a new subject that carries data policies only.
- Revocation takes effect on the next request.

## Non-goals

- Hand-picking individual assets (may later become a native-ID condition).
- Conditions on network and firewall families (operator chose option a).
- Groups carrying roles or function permissions (operator chose
  "data policies only" for this phase).
- Delegated policy administration (granting the right to grant).
- Scoping Credentials, Kubernetes, Docker, Apps or audit logs.
- Automatic policies for existing roles. Production has one admin user; the
  operator creates the policy by hand after upgrade.
- A generic policy engine or a precomputed user→asset table.

## Anti-goals (a failure even if it "works")

- Any count, total, run statistic, error text or preview revealing assets the
  user cannot list.
- Combining parts of different grants into a wider one (read on A + manage on
  B ⇒ manage on A; two regional grants ⇒ whole account; account action ⇒ data
  read).
- Defaulting to visible when no grant matches, when input is malformed, or when
  a read path forgets the scope.
- Out-of-scope requests revealing whether an account or asset exists.

## Approaches considered

1. **Data policies compiled to SQL (chosen).** Grants are rows; each request
   compiles the user's grants into a `WHERE` fragment shared by list, count and
   detail, so they cannot disagree. Function permissions (role → codes) still
   decide *what you can do*; grants decide *which data*. Both must hold.
2. Generic policy engine (Casbin). Rejected: per-object decisions force
   in-memory filtering of pages, breaking totals; extra dependency.
3. Precomputed user→asset table. Rejected: user × asset growth, recompute on
   every policy edit, stale after region/account cascades that bypass the
   publish path (`assets/account/repo.go:216`).

Scope options chosen by the operator: resource type (required) + optional
conditions, not hand-picked assets. Access levels were first drafted as one
`read < operate < manage` axis; the review showed that granting `operate`
silently opened all four families' data, so the design uses two independent
grant kinds instead.

## Current state this builds on

- RBAC: `users` → `user_roles` → `roles` → `role_permissions` → `permissions`
  (migrations 00001–00005). `rbac.PermissionCache` (`rbac/cache.go`) caches
  codes per user, TTL 60 s (`cmd/optimus/server.go:125`), single process. No
  super-admin bypass; the admin role holds all codes via seed.
- Asset handlers mount in `assets/module/wire.go:152–164` behind
  `RequirePermission` only. Reads mostly go through `query.Repo`
  (`query/repo.go`), but several paths bypass it (listed under "Read paths").
- Public families: `instance`, `vpc`, `subnet`, `database`, `firewall`
  (`resource/identity.go`); GCP networks and firewalls are global rows with an
  empty `region` (migration 00018).

## Design

### Data model (append-only migrations from 00024)

- `user_groups` — id, code (unique among live rows), name, description,
  timestamps, `deleted_at`.
- `user_group_members` — (group_id, user_id) PK.
- `asset_access_policies`
  - id, name, description, `created_by`, timestamps.
  - Subject: three mutually exclusive nullable FKs `user_id`, `group_id`,
    `role_id` with a CHECK that exactly one is set (no polymorphic ID).
  - `kind` CHECK IN ('resource_read', 'account_action').
  - Target: `account_mode` CHECK IN ('one','all') and `cloud_account_id`
    (required iff `one`, FK RESTRICT, never SET NULL). `all` covers accounts
    added later and must be chosen explicitly — a missing or zero ID is a
    validation error, never "all".
  - `resource_read` columns:
    - `families` TEXT[] — non-empty, no NULL/duplicates, sorted, values in
      `instance`, `network` (VPCs and subnets), `firewall` (security groups and
      firewall rules), `database`.
    - `regions` TEXT[] default '{}' (empty = all regions).
    - `name_pattern` TEXT NULL — glob, `*` only, max 128 chars.
    - `tag_exact` JSONB default '{}' — string→string pairs, all must match.
    - `tag_present` TEXT[] default '{}' — keys that must exist.
    - Conditions (`regions`, `name_pattern`, `tag_*`) are allowed only when
      `families` ⊆ {`instance`, `database`}; a policy that includes `network`
      or `firewall` has no conditions. Region conditions require
      `account_mode = one` (regions are validated against that account's
      enabled regions).
  - `account_action` columns: `action` CHECK IN ('operate','manage').
    `operate` = manual sync; `manage` = operate + edit + delete; `manage` with
    `account_mode = all` also allows creating accounts. No data read implied.
  - CHECKs enforce per-kind column use; limits on array lengths and tag pairs
    are enforced in both CHECKs and the service.
- New tables update the release smoke table count and Goose head.

Groups carry data policies only. `rbac/cache.go` and function permissions are
unchanged by group membership.

### Effective grants

A user's grants are the policies whose subject is the user, an active group
the user belongs to, or one of the user's active roles. Users, groups and roles
that are soft-deleted, and disabled users, contribute nothing.

Each policy is evaluated **alone**; grants are never merged. A request is
allowed only if the function permission holds **and** one single grant covers
the target.

| Action | Function permission | Grant required |
|---|---|---|
| List / detail resources | `assets:resource:read` | a `resource_read` grant covering the row (account, family, every condition) |
| Account list (summary) | `assets:account:read` | any `resource_read` or `account_action` grant on that account |
| Account detail (full) | `assets:account:read` | a `resource_read` grant on that account with all four families and no conditions ("whole-account read"), or `manage` on it |
| Region options for an existing account | `assets:account:write` | `manage` on it (key, provider, project taken from the stored account, not the request) |
| Region options for a new account, create | `assets:account:write` | `manage` on all accounts |
| Manual sync | `assets:account:write` | `operate` or `manage` on that account |
| Edit / delete | `assets:account:write` / `:delete` | `manage` on that account |
| Sync runs (raw) | `assets:sync:read` + `assets:resource:read` | whole-account read on the run's account |

Notes:
- Role grants follow the user's effective roles even when the role itself has
  no asset function codes (e.g. role X gives `assets:resource:read`, role Y
  carries only a DBA policy → the user reads those databases). User, group and
  role detail pages show each grant's source (direct, via group, via role).
- Partial-grant users see accounts as a minimal summary: id, name, provider,
  and per-account capability flags (`can_sync`, `can_manage`) computed on the
  server. Cloud key, external identity, project, region list and last-sync
  status are only in the full detail.
- Write endpoints check the grant before reading names, keys or state; a
  missing grant on a visible account returns 403, on an invisible account
  not-found. Write responses are trimmed to what the caller may read.
- Partial grants see active rows only; `include_deleted` needs whole-account
  read. Soft-deleted accounts and their resources are excluded for everyone.

### SQL compilation

A `scope` package under `internal/modules/assets/` (no dependency on `query`):

- `Resolve(ctx, tx, userID) (Grants, error)` loads active subject links and
  policies in the caller's transaction/snapshot. Grants are **not cached** in
  this phase.
- `Grants.Predicate(family) (sql, args)` returns `FALSE` when no grant includes
  the family, `TRUE` only for an `all`-accounts grant with no conditions, else a
  parenthesised `OR` of per-grant `AND`s:
  - `cloud_account_id = ?`;
  - `region = ANY(?::text[])` (zonal rows carry their region; global rows have
    an empty region and never match a region list);
  - `name ILIKE ? ESCAPE '\'` with `\`, `%`, `_` escaped and `*` → `%`, matched
    against the projected `name` column only (AWS DB instance ID for AWS
    databases, per `query/databases.go:63`);
  - `tags @> ?::jsonb` for exact pairs and `jsonb_exists(tags, ?)` for present
    keys (same forms as `query/repo.go:165–170`);
  - a tag condition never matches a row whose family/provider does not collect
    tags (Aliyun databases today, `providers/aliyun/databases.go:141`).
- `System()` returns an explicit unrestricted scope for non-HTTP callers (sync,
  cron, integrity checks). It is a distinct constructor, never a zero value.
- The scope is a required argument of `query.Repo.page`/`find` and every repo
  method below, not a `Filter` field; a zero scope fails closed. Client filters
  (`provider`, `account_id`, `q`, …) are ANDed outside the scope and can only
  narrow.
- Array binding and `ESCAPE` behaviour are verified against real PostgreSQL.

### Read paths that must take the scope

Each gets a regression test with mixed grants.

- `query.Repo` lists and `find` (`query/repo.go:138–214`) for instances,
  databases, VPCs, firewalls.
- Legacy security groups: `assets/securitygroup/repo.go:20–58` queries
  `aws_security_groups` directly and its detail is `Unscoped` by numeric ID.
  Route it through the scoped firewall read or apply the equivalent predicate.
- Numeric AWS VPC parent lookup: `vpc/repo.go:68–84` via
  `vpc/service.go:48–73`.
- VPC subnets (`query/subnets.go:68–93`): parent must be visible (else
  not-found); subnets inherit the parent's grant because network grants have
  no conditions.
- Firewall rules: returned inside the firewall detail; authorize the parent
  first; referenced peer groups are not loaded or named unless visible.
- Accounts: list, count, detail, dropdowns (`account/repo.go:122–165,
  296–316`, `account/service.go:231–277`) using the summary/detail split.
- Sync runs: count and list (`sync/runs/repo.go:19–78`) and the account
  last-sync status side channel.
- `assets.Consumer` (`consume.go:72–243`): ID and VPC lookups query AWS tables
  directly. Filter before judging ambiguity; callers pass a user scope or
  `System()` explicitly.
- Dashboard (`web/src/views/dashboard/estate.ts:41–49`) uses API totals only,
  so it follows the server; tests cover its empty and changed-grant states.

Deliberate exceptions, documented in the inventory architecture doc:
- **Audit logs** (`system:audit:read`) still show all asset events; audit
  readers are trusted administrators.
- **Cloud key in-use checks** (`assets/account/inuse`) count every account,
  including invisible and disabled ones, unchanged. The error text becomes a
  generic "referenced by cloud accounts" without a number; 43001, locks and
  nil-safety are kept.
- **Account name uniqueness** may reveal that a name is taken; return a generic
  "name unavailable" without details.

### Policy administration

- Permission codes (`internal/infra/permissions/codes.go`, then
  `make dump-perms`, `make perm-check`): `system:user_group:read|write|delete`,
  `system:data_policy:read|write|delete`. Seed grants them to admin only.
- Only trusted global administrators hold these codes; there is no delegation.
- System menu: **用户组 / User groups** `/system/user-groups` (members) and
  **数据权限 / Data policies** `/system/data-policies`.
- Policy form: subject picker; kind; account picker with an always-available
  "全部账号 (含未来账号)" option that needs explicit confirmation and does not
  depend on any asset grant; families; conditions only when families ⊆
  {instance, database}; region multi-select from the chosen account's enabled
  regions; name pattern; exact and present tag rows; a warning that name and
  tag conditions follow cloud-side values that cloud users can change.
- Pickers return minimal fields (id, name, provider, enabled regions) through
  `system:data_policy:*` endpoints, not the scoped asset account list.
- Preview "matches N assets" counts the candidate policy **intersected with the
  editor's own resource read grants**, per family.
- User detail shows effective grants with their source, gated by
  `system:data_policy:read`.
- All mutations of groups, memberships and policies go through the shared
  audit recorder with summaries (policy IDs, kind, target), not full
  conditions.

### Account deletion and concurrency

- `account/service.go:194–224` currently writes the audit event outside the
  transaction and ignores audit errors (`:288–294`). Change it to use
  `audit` `WithTx` so account soft-delete, deletion of policies that name the
  account, and the audit event commit or roll back together. All-accounts
  policies are untouched.
- Creating or retargeting a policy locks and re-checks the active account
  (fixed ID order when several), so it serialises with deletion. A recreated
  account with the same name does not inherit old policies.
- Soft-deleting a user, group or role deletes its policies (and group
  memberships) in the same transaction, with audit.
- Region removal keeps its current cascade (`account/repo.go:216–266`); a
  policy whose region list loses all valid regions matches nothing — it never
  widens to "all regions".

### Revocation and caching

- Grants are resolved per request (no cache), so policy and membership changes
  apply to the next request; reads already running finish on their snapshot.
- Fix the shared permission cache: entries carry a global generation counter
  checked before and after load so a late load cannot refill revoked codes;
  role, role-permission, user-role and user status changes bump the generation.
- `user/service.go:187–205` (`SetStatus`) must invalidate; the request path
  rejects disabled or deleted users even with an unexpired JWT
  (`middleware/jwt_auth.go` sets only the user ID today).
- Manual sync checks the grant when the job is queued; the worker then scans the
  account's full configured scope as today.
- Frontend clears asset lists, details, filter candidates and in-flight
  responses on logout, identity change and denied responses; row actions use the
  server's capability flags combined with function codes from the auth store.

### Rollout

- Fresh install: seed creates the admin-role policies (resource read: all
  accounts, all families; account action: all accounts, manage) only when it
  creates the admin role for the first time, recording an initialisation event.
  Re-running seed, restoring backups or repairing roles never re-adds policies.
- Upgrade (production): migrations, then seed registers the new codes for admin,
  then the operator creates the same two policies by hand. Release notes and
  the runbook say so.
- Before upgrading, verify the production admin user still holds the admin role
  (seed returns early for an existing admin user).
- Empty states distinguish "no asset scope granted yet (assets are not
  deleted)", "no match for your filters", "sync failed" and "inventory empty";
  only data-policy administrators see a "configure data policies" link.
- Cron, sync and integrity checks run with `System()` and are unaffected by the
  admin having no policy during the upgrade window.

## Constraints kept

All `AGENTS.md` inventory and credentials invariants: read-only cloud access,
only authoritative complete sweeps soft-delete, manual sync returns
immediately and the worker owns the lock, cron writes sync runs not audit rows,
cloud-key deletion refuses live references with 43001, credentials only via
`credentials.Consumer`. Region options keep using the Consumer with purpose,
actor and wipe. Mutations use `apperr` and the shared audit recorder; routes use
nested `Group("", RequirePermission(...))`. Seed, menu fixture, zh-CN/en-US,
Swagger and permission catalogue change together.

## Testing focus (merge gate)

- Grant truth table across direct/group/role subjects: A/B mismatch,
  multiple conditions on one account, regional splits, no grant, unknown family,
  missing account target — never wider; list totals equal the readable set.
- Account action never yields data read; data read never yields actions.
- Dual entry consistency: canonical vs numeric keys, legacy security groups vs
  firewalls, VPC parent/children, `include_deleted`, hidden vs missing targets.
- GCP global rows vs region conditions (rejected by validation for network and
  firewall anyway), zonal instances, empty-string regions rejected, uncollected
  tags never match, literal `%`/`_`/`\` in patterns.
- Side channels with a single-database grant: account summary, dashboard,
  preview, last-sync status, sync runs, error text.
- Revocation: disabled user with live JWT, role unbinding, group soft-delete,
  policy deletion, concurrent cache refill.
- Account transactions: delete vs concurrent policy create, audit failure rolls
  back, same-name recreation, sync on a hidden/disabled/busy account, region
  options with a foreign cloud key.
- Invariants: hidden or disabled accounts still block cloud-key deletion with a
  numberless 43001; partial sweeps do not delete; manual sync returns at once;
  cron adds no audit rows.
- Fresh install initialises once; upgrade adds no policies; repeated seed does
  not restore removed policies; the admin can grant from an empty inventory.

## Calls made by Claude (operator to check)

- Two grant kinds instead of one access-level axis.
- Policy administration limited to trusted global admins, no delegation.
- Raw sync runs only for whole-account readers.
- Partial grants see active rows only; deleted accounts hidden for everyone.
- Grants resolved per request without caching; permission-cache generation fix,
  `SetStatus` invalidation and disabled-user JWT rejection included here.
- Audit logs, cloud-key in-use checks and name uniqueness are documented
  exceptions.
- Preview intersected with the editor's own grants.
- Fresh-install seed creates admin policies once; upgrades get none.

## Left to the builder

- Error code numbers and i18n keys.
- Indexes for the predicate after `EXPLAIN` on realistic data.
- Exact limits (patterns, tag pairs, policies per subject).
- UI layout within the existing list-page and form patterns.
