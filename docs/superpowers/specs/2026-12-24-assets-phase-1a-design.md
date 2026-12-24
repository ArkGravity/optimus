# Assets Phase 1A: sync health, cross-family search, tag evidence

Date: 2026-12-24 · Baseline: `c677715` (main after PR #42), rebased in review
onto `d611cc6` plus the security branch's account-identity trimming
(`query/repo.go` `hideAccountIdentity`, `scope.ReadsAccountDetail`) · Schema
head 00025 · Roadmap: `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md`
(row 1A). Revision 3 resolves Codex reviews `tmp/specs/codex-1a-spec-review.md`
(I1–I6, M1–M4) and `tmp/specs/codex-1a-spec-rereview.md` (N1–N8).

## Intent

Make the snapshot honest before anything is built on it. An operator should be
able to tell, per collection unit, "collected and empty" apart from "could not
collect"; find any resource across families from one box; and tell "no tags"
apart from "tags never read". No new cloud write paths, no new tables, no new
permission codes.

## Goals

1. **Sync health** derived from existing `assets_sync_runs`: per resource unit
   (account + current `scope_revision` + resource_type + location) the last
   attempt and last success; a successful empty resource sweep counts as
   success; planning is reported separately.
2. **Cross-family search** over a narrow in-code `UNION ALL` projection, one
   paged request per family, entered from a header box and shown at
   `/assets/inventory/search?q=`.
3. **Tag evidence** for normalized key-value tags (AWS tags, Aliyun tags, GCP
   labels): a static provider × family capability declaration, per-row
   `tags_observed_at`, and explicit tag filter operators.
4. **Close the real collection gap**: Aliyun RDS tags. Declare GCP network,
   subnet and firewall labels "not applicable" (see Calls made).

## Non-goals

Sync rounds, coverage ratios, planned unit lists, in-transaction settlement and
the Sync Center menu (1B). Change records (1B). **Account search group (1B
backlog, lands with Sync Center accounts).** Search export, saved searches,
query DSL, match highlighting. Compliance rates and tag policies (3). Other tag
kinds (GCP Resource Manager secure tags, GCP network tags). Firewall-rule CIDR
search. New resource families.

## Anti-goals

- No materialized search index or health table. Cascades soft-delete outside
  the publish path (`account/repo.go:252`), so a copy would go stale.
- No backfill of `tags_observed_at`; `updated_at` is never used as evidence
  (conflict upserts refresh it unconditionally, e.g. `sync/sweep.go:177`).
- Unknown tags never count as violations: the governance operators `missing`
  and `empty` require observation evidence.
- No tightening of existing tag grants on AWS, GCP or Aliyun ECS rows.
- No merged grants, no `TRUE` fallback, no SQL for a family whose predicate is
  `FALSE`.
- No raw SDK payloads, tag-API bodies or keys in logs, runs or responses.

## Approaches considered

| | Search | Health | Verdict |
|---|---|---|---|
| A | Static narrow `UNION ALL` in `query`, own search predicate, one call per family, scope predicate per family | Computed on read from runs | **Chosen** |
| B | PostgreSQL `VIEW` by migration, one endpoint returning all groups | Same | Rejected: each projection change becomes an append-only migration; one response forces counts for all families and breaks "no request for out-of-scope families"; groups cannot page independently |
| C | Materialized `assets_index` + engine-written `assets_sync_unit_status` | Status table | Rejected: misses cascade soft-deletes and region removal, needs backfill and verification; inherits the publish-then-finish gap 1B fixes |

A keeps one query surface, reuses `scopedWhere` and the count-plus-page
`REPEATABLE READ` read-only transaction, and reads live rows, so a region
removal is invisible to search the moment its transaction commits.

## Current state

Paths are relative to `internal/modules/assets/` unless rooted; line numbers
are at `c677715`.

- Projections: `query/repo.go:122-131` builds each family `SELECT` from static
  strings, joining live accounts only; the scan struct (`:91-109`) has no
  `network_ref`. `commonWhere` (`:140-176`) matches a non-empty `Q` against
  `facts` columns without escaping `%`/`_` (`:162-166`); an empty tag value
  means "key exists" (`:167-174`). `stableOrder` `:178`; `scopedWhere`
  (`:183-207`) returns `ok=false` for `FALSE`; `page` (`:209-229`) then skips
  SQL. Security branch: `page` blanks `project_id` (and AWS `owner_id`) for
  rows whose account the caller cannot read in detail, and a `project_id`
  filter is ANDed with `AccountDetailPredicate`. Sources:
  `query/instances.go:46-50`, `vpcs.go:26-30`, `subnets.go:26-30`,
  `firewalls.go:66-70`, `databases.go:63-67`. Exact IP equality with
  IPv4-mapped unmapping: `query/instances.go:93-118`.
- Asset keys: `resource/identity.go:16-39` treats a bare number as a legacy AWS
  row ID of the requested family and rejects other-family keys. GCP instance
  native IDs are decimal (`query/instances.go:49`).
- Tag filter: only instances expose `tag_key`/`tag_value`
  (`instance/dto.go:43-44`), trimmed in `instance/service.go:58-59`, no length
  limit; UI `web/src/views/assets/components/AssetFilters.vue:108`,
  `web/src/hooks/use-asset-filters.ts:12-13`, `web/src/api/assets/resource.ts:34-35`.
  Family DTOs map rows by hand (`instance/dto.go:10-39`, `database/dto.go:20-43`,
  `vpc/dto.go:15-59`).
- Scope: `scope/grants.go:34-36` hard-codes Aliyun databases as tagless; tag
  branches look only at tag content and provider (`:207-229`);
  `WholeAccountReadPredicate` `:292-306`; `FamilyOf` `:39-51`; conditions only
  on instance and database (`:29`). Tests assume the exclusion:
  `scope/grants_test.go:81-89`, `scope/resolve_dbtest_test.go:237-269`.
- Runs: `migrations/00019_create_assets_sync_runs.sql:2-30` (statuses
  `running|success|failed|skipped`, `items_seen` default 0). Planning is
  finished `success` before any unit runs, with no counts
  (`sync/scoped_engine.go:40-42,77`). Listing needs whole-account read
  (`sync/runs/repo.go:25-41`) and both codes (`sync/runs/handler.go:15-19`).
  `skipped` is only the busy-lock record (`sync/engine.go:168-185`). Units
  publish, then finish outside the transaction (`sync/scoped_engine.go:136-140`).
  Any region edit bumps `scope_revision` (`account/service.go:254`).
- Snapshot contract: `sync/contracts.go:18-40` carries only `Complete` and a
  publish closure; the run ID lives in `sync/scoped_engine.go:118-140`. Aliyun
  passes rows straight to `PublishDatabases` (`providers/aliyun/provider.go:77-85`).
- Tag gaps: Aliyun RDS writes `{}` (`providers/aliyun/databases.go:141`); the
  permitted APIs (`databases.go:63-64,117-118,153-154`; RAM list
  `docs/testing/inventory.md:57-75`) return no tags in RDS SDK v17.0.2.
  GCP writes `{}` at `providers/gcp/network.go:144,209`, `firewalls.go:150`;
  Compute v1 `Network`/`Subnetwork`/`Firewall` have no `labels`.
  `providers/aliyun/maperror.go:47-59` maps some generic 403s to `43202`.
- Upserts that must carry the new column: `sync/sweep.go:177,184,191,198`,
  `sync/security_group_sweep.go:39`, `providers/aliyun/persist.go:57,122,127,177,224`,
  `providers/gcp/persist.go:58,190`.
- Head 25 is hard-coded in `scripts/release/smoke.py:207-208`,
  `scripts/release/test_release.py:260-261`,
  `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,249`,
  `cmd/optimus/migrate_multicloud_test.go:168`; that test stores whole AWS rows
  as JSON at version 16 and compares them after `up` (`:106-112,138-169`).
- UI: header tools `web/src/components/AppHeader.vue:17-33`; sections
  `web/src/views/assets/sections.ts:6-17`; section routes
  `web/src/router/static-routes.ts:105-110`; detail routes `:129-144`
  (`assets.vpcs.detail`, `assets.{instances,databases,firewalls}.detail`);
  default section = first readable (`web/src/hooks/useSectionNav.ts:63-68`).
  Account rows carry `limited`, `can_sync`, `can_manage` (`account/dto.go:25-61`).

## Design

### Data model and migration

**00026_add_tags_observed_at.sql** (only migration). `ALTER TABLE … ADD COLUMN
tags_observed_at TIMESTAMPTZ NULL` on the 12 tables whose tags are collected:
`aws_{instances,vpcs,subnets,security_groups,databases}`,
`aliyun_{instances,vpcs,vswitches,security_groups,databases}`,
`gcp_{instances,databases}`. Nullable, no default, no backfill, no index. Down
drops them. `gcp_{networks,subnets,firewalls}` get no column; projections emit
`NULL::timestamptz`. Still 39 tables including `goose_db_version` (38
business tables); Goose head becomes 26.

**Evidence is explicit, never inferred from the tag map.** Every collector
row passed to a publisher carries `TagsObserved bool`. Publishers write
`tags_observed_at` = the publish's `last_seen_at` when true, `NULL` when false
(both on insert, conflict update and reactivation; `DoUpdates` gains the
column). Inline-tag collectors (EC2, RDS `TagList`, ECS, VPC, vSwitch, Aliyun
SG, GCP instance labels, Cloud SQL `userLabels`) always set true. A failed unit
publishes nothing, so rows keep their previous value; soft-deleted and
unvisited rows keep theirs. `TagsObserved` is an in-memory field only (a
`gorm:"-"` field or a wrapper around the persisted model passed from collect
to publish, e.g. `providers/aliyun/databases.go:58,100` →
`providers/aliyun/persist.go:147-177`); the database stores only the
timestamp.

**Tag capability** (`resource/tagcap.go`, static, normalized key-value tags
only): `Capability(provider, publicFamily) → supported | not_collected |
not_applicable`, plus `RequiresEvidence(provider, family)` for capabilities
introduced after rows already existed.

| | instance | vpc | subnet | firewall | database |
|---|---|---|---|---|---|
| aws | supported | supported | supported | supported | supported |
| aliyun | supported | supported | supported | supported | supported, evidence required |
| gcp | supported (labels) | not_applicable | not_applicable | not_applicable | supported (user labels) |

Row `tag_status` (computed in Go): capability ≠ supported → that status; else
`observed` when `tags_observed_at` is set, otherwise `unknown`.

### Grants and Aliyun databases

`scope.taglessProviders` is replaced by a derivation from the capability table:
providers whose capability is not `supported` never match a tag condition
(unchanged for existing rows). For pairs with `RequiresEvidence` (only Aliyun
database), each tag branch adds `(provider <> 'aliyun' OR tags_observed_at IS
NOT NULL)`. `scope.Columns` gains `TagsObservedAt` (`DefaultColumns`:
`tags_observed_at`); every projection, including `Repo.Count` used by policy
preview counts, emits it. AWS, GCP and Aliyun ECS branches are unchanged, so
historic tag grants keep matching. Release notes tell administrators that
existing database tag policies start matching Aliyun RDS rows after the first
sync that reads tags.

### Tag filter operators

Shared `Filter` gains `TagOp`. All four family lists (instances, databases,
VPCs, firewalls) and search accept `tag_key`, `tag_op`, `tag_value`; the nested
subnet list (`GET /vpcs/:asset_key/subnets`) does not: it shares `ListQuery`
and validation with the VPC list (`vpc/service.go:34-35,150-165`), so that
entry explicitly rejects any of the three parameters with `CodeValidation`
(subnets filter tags only in search).

| `tag_op` | Match | Value rule |
|---|---|---|
| *(absent)* | legacy: trim both; empty value → `jsonb_exists`, else `@>` exact | unchanged, no new length limit |
| `exists` | `jsonb_exists(tags, k)` (historic facts allowed) | value must be empty |
| `equals` | `tags @> {k: v}` (historic facts allowed) | value required, non-empty after trim |
| `empty` | `tags_observed_at IS NOT NULL AND tags @> {k: ""}` | value must be empty |
| `missing` | `tags_observed_at IS NOT NULL AND NOT jsonb_exists(tags, k)` | value must be empty |

`tag_op`/`tag_value` require `tag_key`; unknown `tag_op` is `CodeValidation`
(`common.validation`). Unknown and not-applicable rows never match `empty` or
`missing`; the UI says so in the operator help text.

### Aliyun RDS tag collection

In `providers/aliyun/databases.go`, after the region's ID list is complete:
skip the call when it is empty; else call `ListTagResources` (`RegionId`,
`ResourceType=INSTANCE`, `ResourceId` batches ≤ 50, follow `NextToken` with a
page bound). A missing `TagResources` structure, a `ResourceId` outside the
batch, a repeated token or a malformed entry is `43210` with a payload-free
`site`; an empty valid page is fine. Outcome is unit-wide:

- all batches succeed → every row `TagsObserved=true` (empty map when untagged);
- any batch returns `43202` → **degrade the whole unit**: every row `tags={}`,
  `TagsObserved=false` (earlier batches' results are discarded, existing
  timestamps are overwritten with NULL); the snapshot carries a safe warning;
- any other error → unit fails through the existing mapping; nothing published
  or pruned.

`sync.Snapshot` gains `Warnings []SafeWarning{Code, NativeCode, Site}`, filled
from the existing payload-free diagnosis (`errs/diagnosis.go:44-58`). Only
after the publish transaction commits does the engine log
`assets.sync.unit.tags_unavailable` once per warning with that unit's `run_id`;
a rolled-back publish logs no degrade warning (the unit's failure log
applies). The log says "tag read denied" (not "RAM action missing", since
`43202` also covers generic 403s). The new read-only RAM action
`rds:ListTagResources` is documented in `docs/testing/inventory.md` and
`docs/architecture/inventory.md`; accounts without it keep syncing.

### Sync health

`GET /api/v1/assets/sync-health` in `sync/runs` (repo → service → handler),
mounted next to `/sync-runs` behind `assets:sync:read` then
`assets:resource:read`.

- Scope: live accounts the caller reads whole
  (`WholeAccountReadPredicate("a.id")`; `FALSE` → empty response, no SQL).
  An unreadable `account_id` yields an empty response, as `/sync-runs`.
- Params: `account_id`, `provider`, `resource_type` (resource types only, no
  `planning`), `state`, `page`, `size` (≤ 200).
- Units: runs at the account's current `scope_revision`, `status <>
  'skipped'`, `resource_type <> 'planning'`, keyed by `(cloud_account_id,
  resource_type, location_type, location)`. Select last attempt and last
  `success` independently (`DISTINCT ON … ORDER BY started_at DESC, id DESC`),
  left-join success onto attempt, compute `state`, then filter, count and page
  in one `REPEATABLE READ` read-only transaction. The time base is
  `transaction_timestamp()`. Page order: account name, account id,
  resource_type, location_type, location. `total` counts readable units after
  filters.
- `state`: `ok` (last attempt success, `items_seen > 0`), `empty` (success,
  `items_seen = 0`), `failed`, `running` (started within `assets.sync_timeout`
  + 5 min), `interrupted` (older `running`; covers the publish-then-finish gap
  until 1B).
- Item: account id/name, provider, scope_revision, resource_type,
  location_type, location, region, `state`, `last_attempt {run_id, started_at,
  finished_at, status, error_code}`, `last_success {run_id, finished_at,
  items_seen, items_softdeleted} | null`. No error text, no trigger user.
- `planning`: a separate array read in the same transaction snapshot as the
  unit page. It contains **only readable accounts that have a planning attempt
  at their current revision** (new accounts, accounts edited since their last
  sync and accounts whose runs were pruned are absent, never padded).
  `account_id` and `provider` filter it; `resource_type`, `state` and paging do
  not. Element: `cloud_account_id`, `cloud_account_name`, `provider`,
  `scope_revision`, `run_id`, `started_at`, `finished_at` (nullable while
  running), raw `status` (`running|success|failed`), derived `state`
  (`planned` | `failed` | `running` | `interrupted`, same time base and bound as
  units), `error_code` (nullable; set only when failed). Counts do not apply.
- Response: `{items, total, planning}`.
- Documented semantics: units appear after their first run at the current
  revision (a region edit restarts the list); `last_success: null` means none
  within `assets.sync_run_retention_days`; no denominator until 1B.

### Cross-family search

`GET /api/v1/assets/search` (`assets:resource:read`), handler in a new
`assets/search` module (dto → service → handler); repository in
`query/search.go`.

- Params: `family` (required: `instance|vpc|subnet|firewall|database`), `q`,
  `q_mode` (`auto` default | `text`), `ip`, `cidr`, `tag_key`, `tag_op`,
  `tag_value`, `provider`, `account_id`, `project_id`, `region`, `page` (1),
  `size` (default 10, max 50). All appear in the Swagger annotations.
- **Request vs echo are separate fields.** `q_mode` is a request input that
  applies only to a non-empty `q`; the response echoes the resolved
  `match` (`text | ip | cidr | asset_key | tag_pair | filters`). The UI keeps
  only the user's own choices in the URL (`q`, `q_mode`, filters) and never
  writes `match` back.
- **One primary criterion**: at most one of `q` (non-empty after trim), `ip`,
  `cidr`; `q_mode` with explicit `ip`/`cidr` or without `q` is
  `CodeValidation`. A request without a primary criterion must have `tag_key`
  and echoes `match=filters`; a whitespace-only `q` counts as absent. Structured
  filters (tags, provider, account, project, region) always AND. `q` is
  trimmed, ≤ 128 runes. `project_id` filters through the
  `AccountDetailPredicate` guard (below).
- **Auto resolution of `q`** (echoed as `match`): a full `provider:family:id` that
  `ParseAssetKey` accepts for its own family → `asset_key` (match `provider` +
  `id` when that family is the requested one, else empty page); a valid IP →
  `ip`; a canonical prefix (host bits zero) → `cidr`, a prefix with host bits
  set → `CodeValidation`; a single `=` with non-empty key → `tag_pair` (exact
  key and value only); anything else, **including bare numbers** → `text`.
  Bare numbers never become legacy AWS row IDs here; the numeric detail URLs
  keep their meaning. `q_mode=text` skips detection and echoes `match=text`
  (an IP-like, prefix-like, key-like or `k=v` string is then a literal
  substring; a host-bit prefix is not rejected in text mode).
- **Text**: `name` or `native_id` `ILIKE '%' || ? || '%' ESCAPE '\'` with the
  bound value escaped in Go (`\`→`\\`, `%`→`\%`, `_`→`\_`; the final SQL has a
  single-character escape); `lower(?)` equals region, zone or location; any
  tag key or value `ILIKE` (same escaping).
- **IP** (equality; mapped IPv6 unmapped as today): instance NIC addresses and
  database endpoint addresses that are valid inet (hostnames skipped by
  `pg_input_is_valid`); VPC/subnet rows whose block contains the address
  (`?::inet <<= block`); firewalls never match.
- **CIDR** (within, one direction): instance/database addresses `<<= ?::cidr`;
  VPC/subnet blocks `<<= ?::cidr`; firewalls never match.
- **Compilation**: the search predicate is compiled separately and passed as
  `extra/extraArgs` to `scopedWhere` with a `Filter` copy whose `Q` is empty,
  so `commonWhere` never references `facts`. Tables and columns come from the
  static family map; every user value is bound. Rows and count share the
  relation and args.
- **Narrow projection** per family (`searchRow`): identity columns, `tags`,
  `tags_observed_at`, `last_seen_at`, `deleted_at`, derived `addresses`
  (instances, databases) or `cidrs` (VPCs, subnets) jsonb arrays, and
  `network_ref` for subnets. `query/search.go` has its own count-plus-page
  function using the same transaction options. Identity trimming is shared,
  not copied: the per-row rule in `hideAccountIdentity` (today over
  `[]projectionRow`) is extracted into one helper over the common account
  fields (e.g. `accountIdentity{CloudAccountID, ProjectID}` or an interface)
  used by both `projectionRow` and `searchRow`, so `project_id` is blanked
  without account detail access identically; the `project_id` filter goes
  through the same `scopedWhere` `AccountDetailPredicate` guard (no detail
  access → `FALSE`/narrowed). `projection()` also gains `tags_observed_at`.
- Scope: `scopedWhere(g, FamilyOf(family), …)`; `vpc` and `subnet` use
  `network`. No `include_deleted`. Order `stableOrder`; groups never merge.
- Item: `asset_key`, `family`, provider, account id/name, `project_id`
  (trimmed), location fields, `native_id`, `name`, `native_status`, `tags`,
  `tags_observed_at`, `tag_status`, `last_seen_at`; subnets add `network_ref`.

### Response adaptations for tag status

Add `tags_observed_at` and `tag_status` to `query.Base` and to each hand-mapped
DTO: instance list/detail (`instance/dto.go`, `instance/repo.go:20-42`),
database (`database/dto.go`), VPC and subnet summaries (`vpc/dto.go`), firewall
(`firewall`), legacy security groups (`securitygroup`, AWS only). Add
`tag_op` to the query DTOs and service whitelists of instances, databases,
VPCs and firewalls. Web: `web/src/types/assets.ts`, `api/assets/resource.ts`,
`hooks/use-asset-filters.ts`, `AssetFilters.vue` (tag op select on the four
lists), and the list tag cells.

### UI

- **Header box** (`AppHeader.vue` tools, before the version), rendered via
  `v-permission="'assets:resource:read'"`; Enter pushes
  `/assets/inventory/search?q=<trimmed>`; empty input does nothing; below
  768 px it collapses to an icon that expands the input.
- **Search section**: `inventorySections` gains `{ key: 'search', label:
  'menu.assets.search', permissions: ['assets:resource:read'] }` after
  Databases, so `/assets/inventory` keeps its default landing (1B reorders).
  `views/assets/search/List.vue`: query bar (q, "treat as text", provider,
  account, region, tag key/op/value); all state in the URL. The account
  selector follows `AssetFilters.vue:13-20` (`canReadAccounts`, else numeric
  ID). Groups: Instances, Databases, VPCs, Subnets, Firewalls; a group renders
  and requests only when its family is in the scope summary (`network` → VPCs
  + Subnets). Each group card pages independently; the generation token covers
  q, q_mode, every filter, scope, identity, and each group's page and size, so
  late responses after filter edits, fast paging or browser Back are dropped.
  Rows link through named routes (`assets.vpcs.detail`,
  `assets.instances.detail`, `assets.databases.detail`,
  `assets.firewalls.detail`); subnets show `network_ref`, no link. A chip shows
  the echoed `match` (display only, never put in the URL).
- **Tags**: `unknown` → "Tags not yet observed"; `not_applicable` → "—" with
  tooltip; `not_collected` → "Not collected".
- **Sync health**: the Sync Runs section gets a `Runs | Health` switch above
  the toolbar (`?view=health`) with account/provider/resource type/state
  filters. Failed or interrupted `planning` entries render as account banners
  ("Planning failed at …"); when such a banner shows and `total` is 0, the
  table empty state reads "No matching resource units" instead of "No visible
  sync records" (used only when both `items` and `planning` are empty).
  **Only the full account summary** gains `can_view_sync_history`
  (= `WholeAccountRead`, independent of `can_manage`), assigned in one place
  in `account/service.go:70-74`; the limited row keeps exactly its six fields
  (`account/dto.go:46-62`) and the web type treats the flag as false for
  limited rows (`web/src/types/assets.ts:106-141` keeps the two summary
  shapes). The "last sync" cell links to health filtered by account only when
  the flag is true and `canOpenSection(syncRunsSection)` holds.
- **i18n** (zh-CN/en-US parity): `menu.assets.search`, `assets.search.*`,
  `assets.sync_health.*`, `assets.tags.status.*`, `assets.tags.op.*`.

### Error codes

None new. Validation uses `CodeValidation`; collection uses `43201`–`43210`.

## Constraints kept

Read-only cloud access; only authoritative complete sweeps soft-delete; cron
writes runs, not audit rows; `credentials.Consumer` with purpose and wipe; GCP
fixed endpoints; append-only migrations (00026 only); every new read takes
`scope.Grants`, grants evaluated one at a time, zero value denies; soft-deleted
accounts hidden for everyone; account identifiers trimmed without detail
access; sync-run data only for whole-account readers holding both codes; no new
permission codes, menus or seed changes (`make perm-check` unchanged;
`menu-contract.json` unchanged); envelope; locale parity; permissions only via
route meta and `v-permission`.

## Task breakdown

Dependencies: ① → ② → ③ → ④ is one line (search needs the tag contract); ⑤
(sync health) has no dependency on ①–④ and may be built in parallel; ⑥ depends
on both lines (④ and ⑤). Each task's gate must pass before that task merges
into the feature branch. Every task that changes a handler annotation or DTO
runs `make swag` + `make swagger-diff` in its own gate; ⑥ regenerates and
verifies both Swagger artifacts once more after all contracts are final.

**Fallback decision point:** the default plan is the 12-table migration with
Aliyun RDS collection. The RAM fallback in Calls made (2) can only be chosen
before task ① starts; once ① merges, the 12-table plan is fixed.

1. **① Migration and evidence writes.** 00026 (12 tables); in-memory
   `TagsObserved` on collector rows; all 12 upserts. Update head 25 → 26 in
   `smoke.py` (check and message), `test_release.py`,
   `migrate_multicloud_acceptance_test.go`, `migrate_multicloud_test.go`,
   `AGENTS.md` status. *Gate:* the version-16 JSON comparison excludes only the
   new key after `up`, asserts the column exists and is NULL, and compares the
   full row after `down`; new 25 → 26 → 25 test over 12 target and 3
   non-applicable tables with live and soft-deleted rows; dbtest for insert,
   conflict update and reactivation setting the time, failed unit leaving it
   untouched; `TagsObserved` never persisted (no column, model round-trip);
   `make test-release`.
2. **② RDS collection, capability, grants.** `resource/tagcap.go`;
   `ListTagResources`; `Snapshot.Warnings` and engine log; grant derivation and
   the Aliyun evidence clause; `scope.Columns.TagsObservedAt`. *Gate:* SDK
   fixtures for batching, pagination, empty ID list (no call), missing
   structure and foreign ID (`43210`); cross-sync dbtest through the real
   Fetch → Publish path: tagged success → second batch denied (whole unit
   `{}`+NULL, no first-batch leak, old time overwritten) → empty success (time
   set; the successful-empty and degraded-empty rows differ only in
   `tags_observed_at`) → throttled (no publish, no prune); warning logged once
   with the correct `run_id` after commit, not logged when the publish rolls
   back, payload-free; grants: Aliyun database rows with tags but NULL time
   never match, AWS/GCP/ECS historic rows still match; preview `Count` agrees
   with lists; update `providers/aliyun/databases_test.go:26-48`,
   `scope/grants_test.go:81-89`, `scope/resolve_dbtest_test.go:237-269`.
3. **③ Tag filters and responses.** `TagOp`, DTO and web type changes; nested
   subnet entry rejects tag parameters. *Gate:* operator truth table incl.
   unknown and not-applicable rows never matching `empty`/`missing`; legacy
   requests (absent op, empty, whitespace, multibyte, long values) return the
   same rows as before; validation table; `GET /vpcs/:key/subnets?tag_key=…`
   → `CodeValidation`; `make swag` + `swagger-diff`.
4. **④ Search.** Module, `query/search.go`, shared identity helper, auto
   resolution. *Gate:* real routes: `assets:resource:read` with a matching
   scope succeeds (no `assets:sync:read` needed), without it 403; dbtest:
   Phase 0 truth table per family (regional, name glob, tag condition, two
   grants not merged, action-only, zero grants); out-of-scope family runs no
   SQL; region removal through the account service hides rows and counts on
   the next query while GCP global rows stay and a stale-revision publish
   cannot revive them; account deletion hides; `project_id` trimmed exactly as
   the family list and `project_id` filter guarded (no detail access → empty);
   text with `\`, `%`, `_` literals; tag key/value; bare number equal to an
   AWS row ID stays text; GCP decimal ID found; other-family key empty; IP
   equality incl. mapped IPv6; CIDR within, host-bit prefix rejected in auto,
   parent/child blocks; DB hostnames skipped; `q_mode=text` on IP-like,
   prefix-like (incl. host-bit), full-key and `k=v` strings, and the auto
   fallback for each; `match=filters` for tag-only; whitespace `q` absent;
   `q_mode` with `ip`/`cidr` or without `q` rejected; primary-criterion
   exclusivity; cross-page totals; existing list `q` unchanged;
   `make swag` + `swagger-diff`.
5. **⑤ Sync health.** *Gate:* real routes (`sync/runs/handler.go:15-19`
   nesting): missing `assets:sync:read` → 403, missing `assets:resource:read`
   → 403, both missing → 403, both present → 200; both codes without a
   whole-account grant → `items` and `planning` empty, `total` 0. dbtest:
   planning success followed by non-empty units shows no `empty`; genuine
   empty then failure keeps last success; first failure has `last_success`
   null; same `started_at` tie broken by id; `running` just inside and just
   outside the `assets.sync_timeout` + 5 min bound (`running` vs
   `interrupted`), for units and planning; `skipped` excluded; older revision
   excluded after region add and removal; pruned runs; planning array: only
   accounts with a current-revision attempt (new, re-scoped and pruned
   accounts absent), filtered by `account_id`/`provider`, unaffected by
   `resource_type`/`state`/paging, nullable `finished_at`/`error_code`, same
   snapshot as the page; planning failed with `total` 0; partial grant,
   action-only, manage-only and deleted account see nothing; total equals
   readable filtered units across pages; `make swag` + `swagger-diff`.
6. **⑥ Web, account flag, docs, release checks.** Header box, search page, tag
   cells, health switch, `can_view_sync_history` on the full summary. *Gate:*
   backend JSON assertions: limited row still exactly six fields (update
   `account/scope_dbtest_test.go:115-131` only to keep asserting that), full
   row carries the flag, true only for whole-account read; Vitest: header
   visibility, no request for out-of-scope groups, stale responses after filter
   edits / fast paging / Back, `match` never written to the URL, named detail
   links, health link gating for limited row, manage-only, whole read without
   the codes, whole read with both codes; planning banner plus "No matching
   resource units" empty state; static route permissions and default section;
   `bun run typecheck`, `lint`, `i18n:check`; final `make swag` +
   `make swagger-diff` over all new endpoints and DTO fields; `make lint`,
   `make test`, `make test-int`; fold decisions into
   `docs/architecture/inventory.md` (matrix, evidence, search, health, account
   flag, RAM action, replacing `:162-165`), `platform.md` (header search),
   `docs/workspace-tabs.md` (search section, health view),
   `docs/testing/inventory.md` (RAM action, replacing `:169`). Real Aliyun
   acceptance with and without `rds:ListTagResources` is recorded separately
   from fixtures.

## Calls made

1. **GCP network/subnet/firewall labels are `not_applicable`**, not a gap.
   Compute v1 exposes no labels; secure tags need the Resource Manager
   tag-binding API and permission, out of 1A.
2. **Aliyun RDS needs one new read-only action** (`rds:ListTagResources`).
   Denial degrades the whole unit instead of failing it. If the operator
   **Default: the 12-table plan with collection.** The fallback is chosen only
   before task ① starts; if chosen, Aliyun database stays `not_collected` and
   the plan switches as a whole: 00026 covers 11 target tables and 4 tables
   without the column (the Aliyun database projection emits
   `NULL::timestamptz`), the 25 → 26 → 25 test uses 11/4, no collector and no
   evidence clause, the tagless derivation keeps excluding it, ② instead
   asserts no tag API call, `tag_status = not_collected` and that tag grants
   never match Aliyun databases, and docs and acceptance record "RDS tags not
   collected".
3. Evidence is an explicit per-row flag from collect to publish, and only the
   newly collected pair (Aliyun database) requires evidence in grants; other
   providers keep historic matching (Codex I5 option, narrowed).
4. Governance operators `empty`/`missing` require evidence; `exists`/`equals`
   and the legacy absent-op path query historic facts (Codex I4).
5. Search auto-detects only full keys, IP, canonical CIDR and `k=v`; bare
   numbers are text; one primary criterion; CIDR is one-direction "within"
   (Codex I3).
6. Search compiles its own predicate and scan struct but shares `scopedWhere`,
   transaction options and identity trimming (Codex I2, security branch).
7. Planning is reported apart from units and never `empty` (Codex I1).
8. Account search group deferred to 1B; search tab appended, not first; no
   `include_deleted`; firewalls excluded from IP/CIDR matching; no error text
   in health; no new permission codes or capability endpoint (status travels
   on rows).
9. `can_view_sync_history` only on the full account summary, never on the
   six-field limited row, instead of inferring from `limited` or `can_manage`
   (Codex M2, N5).
10. Planning entries exist only for accounts with a current-revision planning
    attempt; nullable fields are documented rather than synthesizing "never
    planned" rows (Codex N3).
11. Search request mode (`q_mode`) and response echo (`match`) are separate
    fields; only user choices enter the URL (Codex N4).

## Left to the builder

- Exact `addresses`/`cidrs` SQL per provider (AWS columns, Aliyun/GCP
  `network_interfaces`/`endpoints`) with `pg_input_is_valid` guards.
- `EXPLAIN (ANALYZE, BUFFERS)` for search and health count and page at 5k/50k
  rows, recording rows scanned and P95; any index (for example
  `assets_sync_runs(cloud_account_id, scope_revision, resource_type,
  location_type, location, started_at DESC)`) is a later migration decided on
  that evidence.
- Whether `scope` imports `resource/tagcap` or receives the derived lists
  (avoid an import cycle).
- `ListTagResources` page bound and `site` labels.
