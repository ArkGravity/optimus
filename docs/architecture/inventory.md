# Inventory

Read-only discovery of AWS, Aliyun and GCP resources under Assets > Overview,
Assets > Inventory (Search, Compute, Network with VPCs, Subnets and Firewalls,
Databases, Changes) and Assets > Sync Center (Cloud Accounts, Sync Rounds,
Sync Runs). Optimus never creates, changes or deletes cloud resources.

| Family | AWS | Aliyun | GCP |
| --- | --- | --- | --- |
| Instances | EC2 instances | ECS instances | Compute Engine VMs |
| VPCs (with subnets) | VPCs, subnets | VPCs, vSwitches | VPC networks, subnetworks |
| Firewalls | Security groups | Security groups | VPC firewall rules |
| Databases | RDS instances | ApsaraDB RDS instances | Cloud SQL instances |

## Cloud accounts

- `cloud_accounts` binds one cloud key ([credentials](credentials.md)) to a
  provider and one or more explicitly enabled regions; GCP also has a target
  `project_id`, which may differ from the key's home project. Region options
  come from the provider's authenticated catalog
  (`GET /assets/cloud-accounts/region-options`); there is never an implicit
  all-regions scan.
- Provider, cloud key and GCP target project are fixed after creation; use a
  new account to change them. Rotating the key's material in place is allowed.
- AWS and Aliyun pin the account's `external_account_id` from STS
  `GetCallerIdentity` on the first successful sync. Planning and every unit
  re-verify the key's identity before enumerating; a mismatch (`43209`) stops
  the sync without publishing or pruning anything.
- Removing a region soft-deletes that region's resources and increments
  `scope_revision`, so in-flight work for the old scope cannot revive them.
  Both cascades stamp `deleted_at` from one database `clock_timestamp()`
  and record one exit per live row ([change records](#change-records)).
  Deleting an account cascades soft-deletes to its resources and deletes the
  data policies that name it (all-accounts policies are untouched) in one
  transaction with its audit event (`WithTx`). The response is `{id}`; the
  cascade counts live only in the audit event. Sync history stays in the
  database but is no longer listed.
- A key referenced by a live account (enabled or disabled, visible to the
  caller or not) cannot be deleted (`43001`, generic "referenced by cloud
  accounts" without a count). Lock order: account creation takes the cloud
  key's advisory lock, then validates the key and inserts the account; cloud
  key update and deletion take the same advisory lock, then the key row, then
  count live accounts. Account deletion does not take the key lock: it locks
  the account row, cascades resources, deletes the account's policies
  (policy rows locked in ascending ID order, as subject deletion does) and
  soft-deletes the account without touching `cloudkey_id`. The two never
  wait on each other; a key deletion that runs while an account deletion is
  uncommitted still counts the account as live and refuses (`43001`), which
  is the safe outcome, and one that runs after it commits detaches the
  soft-deleted account. The binding is immutable, so no account write
  re-points a key.
- Account list and sync-run list read their total and page in one read-only
  `REPEATABLE READ` transaction, like the resource lists, so the total always
  matches the page.

## Synchronization

- Triggers: cron (`assets.sync_cron`, UTC, default every 15 minutes, after
  `assets.sync_startup_delay`) and **Sync now**
  (`POST /assets/cloud-accounts/:id/sync`), which returns immediately; the
  background worker owns the account's in-process lock. A busy account
  rejects a second sync.
- Each sync records a `planning` run, then one run per unit in
  `assets_sync_runs`: AWS and Aliyun run `instance`, `network`, `database` and
  `security_group` per region; GCP runs global `network` and `firewall`,
  regional `subnet` and `database`, and one `instance` unit per discovered
  zone. Runs older than `assets.sync_run_retention_days` are pruned. Cron
  writes runs and change records, not audit rows.
- **Rounds, fencing and expiry (migrations 00027 and 00030).** A planning
  run is the round head; unit runs are its children (`parent_run_id`), at
  most one per planned identity, and the head's effective plan (sorted
  `type/location_type/location/region` elements) fixes the plan. Rows
  written since 1B carry `round_version = 1`; older rows are legacy by
  provenance only.
  - *Shared value lists (00030).* The run CHECK
    `ck_assets_sync_run_resource_type` accepts `instance`, `network`,
    `database`, `security_group`, `subnet`, `firewall`, `planning`,
    `network_edge` and `route`; the change CHECK `ck_assets_changes_family`
    accepts `instance`, `vpc`, `subnet`, `firewall`, `database`, `eip`,
    `nat_gateway` and `route_table`. They are shared by all three providers'
    edge units and families (Phase 2 PR 5–7 add only tables); until then no
    provider registers or writes the new values.
  - *Plan storage (00030).* Each distinct plan is stored once in
    `assets_sync_plans(id, plan_hash BYTEA UNIQUE, units TEXT[]
    CHECK (cardinality(units) > 0))`, and a planning head references it
    through `assets_sync_runs.plan_id` (`REFERENCES assets_sync_plans(id)
    ON DELETE RESTRICT`). `plan_hash` is SHA-256 over the canonical
    (Go byte-order sorted, duplicate- and empty-free) elements, each
    encoded as its decimal UTF-8 byte length, `:` and its UTF-8 bytes
    (`runs.PlanHash`; the 00030 backfill computes the same in SQL), so
    element boundaries cannot alias. The unique index is on the hash
    because a plan array can exceed the btree row limit. Plan rows are
    immutable: no code path updates them, and reuse always compares the
    stored `units` with the canonical array (a difference is
    `runs.ErrPlanHashMismatch`, stored as `10002` on the planning head,
    never reused, never logged with its units).
    `idx_assets_sync_runs_plan ON assets_sync_runs(plan_id) WHERE plan_id
    IS NOT NULL` backs the `RESTRICT` checks and the prune sweep.
    00030 also re-creates `idx_assets_sync_runs_live_heads` covering the
    state columns (`INCLUDE (status, error_code, round_version,
    started_at, expires_at, closed_at)`) so the live branch of the round
    derivation is index-only ([measurements](#clean-rounds-reads-pr-4)).
  - *Effective plan.* `ck_assets_sync_run_planned` allows plan storage only
    on `planning` rows and makes `plan_id` and `planned_units` mutually
    exclusive (an inline plan stays non-empty). A head's effective plan is
    `COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id =
    h.plan_id), h.planned_units)`, and "has a plan" is
    `(h.planned_units IS NOT NULL OR h.plan_id IS NOT NULL)`, the predicate
    order of the re-created `idx_assets_sync_runs_open_heads`. Both are
    single fragments in `sync/runs/plan.go` (the only Go file whose SQL
    names the plan columns or table), used by admission, closure and the
    final counts, unplanned (stray) child detection, the reaper's
    expired-head pass (with its final counts), and the rounds, round detail and summary reads (the
    account `last_round` and the overview round tile through the same
    derivation); the 00030 Down checks use the same `COALESCE`. Health
    and coverage read no plan; prune uses the plan index. Inline heads stay valid
    (the inline regression fixtures); since 00030 the writer only attaches
    `plan_id`.
  - *Plan write.* Inside the identity-pin transaction, planning
    canonicalizes the unit list, hashes it, locks the running head
    `FOR UPDATE` and takes a checked `SAVEPOINT round_plan` (plain `Exec`,
    because the pinned GORM driver's savepoint helpers discard errors).
    Get-or-create then runs at most three attempts in total, shared by
    missing rows and foreign-key errors: `INSERT … ON CONFLICT (plan_hash)
    DO NOTHING RETURNING id`; on conflict `SELECT id, units … WHERE
    plan_hash = $1 FOR KEY SHARE` (a row pruned in between spends an
    attempt). The key-share lock is held through the guarded attach
    (status `success`, `finished_at`, `plan_id`, only while the head is
    still running and unexpired at `clock_timestamp()`) and until the pin
    commits. A `23503` rolls back to the savepoint with a checked
    `ROLLBACK TO` and spends an attempt; any other error returns at once;
    exhaustion is `ErrPlanUnavailable`. An expired head attaches nothing,
    and the rollback removes the pin and any plan row created. Lock order
    is account (pin), running head, plan row.
  - *Backfill (00030, writers drained).* The migration inserts every
    distinct stored `planned_units` array as a plan, sets `plan_id` and
    clears `planned_units` on every planned head (open heads included) in
    the same transaction. Heads open at the stop are closed after restart
    by the reaper through the effective plan.
  - *Fencing.* `assets_sync_units` holds one row per (account, unit),
    never pruned. A unit run takes `attempt` from a sequence and its
    `started_at` (database time, microseconds) is its sweep time. The
    publish transaction locks the scope, then the unit row, and accepts only
    an attempt and sweep time both newer than the accepted ones (else
    `43101`, nothing written); it advances the fence in the same
    transaction (empty successes too) and verifies every live row carries
    the sweep time. A new fence starts at the unit's newest `last_seen_at`,
    so a host clock ahead of the database can delay a unit's first round
    (logged `43101`). Every writer must run 1B code; a pre-1B writer
    cannot be fenced, and from 00028 a pre-00028 (PR 1) writer records
    neither change records nor gaps.
  - *Expiry.* One formula, `COALESCE(expires_at, started_at + sync_timeout +
    5 min) <= t`, serves display, reaping, admission, settlement and
    closure; mutations evaluate it with `clock_timestamp()` after locking
    the row, reads at the response's `as_of`. Finalising a running run
    locks it first: terminal rows stay as stored, an expired one takes the
    interruption transition (`43211`, a head also closes `expired`), else
    the requested transition. A new head gets `expires_at` = its database start time + the writer's
    account timeout + 60 s margin (legacy rows use the formula's fallback);
    children copy the head's `expires_at`; a skip is inserted terminal with
    none.
  - *Settlement* happens inside the publish transaction (guarded update of
    the unit run), so a committed snapshot always has a success run and a
    success run always has its snapshot; a lost commit acknowledgement is
    resolved from the run row, never by republishing.
  - *Admission and closure.* A child insert shares a lock with the head
    (`FOR SHARE`, which conflicts with the closure's `FOR UPDATE` and with
    the plan attach) and requires, evaluated on the locked head row, an
    open, unexpired, successful head whose effective plan contains the
    identity at the current scope revision. A statement that waited on the
    attach sees the head's new `plan_id` but, under `READ COMMITTED`, may
    not see the plan row committed after its snapshot; it then admits
    nothing and reports `stale_plan`, and the whole locking statement
    re-runs once with a fresh snapshot that rechecks every guard (a
    closure or expiry committed in between still wins). A second stale
    result is an error, not a refusal. The execution
    closure takes it `FOR UPDATE` and closes with `completed` or
    `stopped_{identity,deadline,canceled,error}` and stores the final
    counts on the head in the same statement (NULL when a planned child is
    still running); a disabled account
    fails planning with `43006`, a busy or hidden one is a skip.
  - *Reaper and retention.* `ReapExpired` runs at start (async), every five
    minutes and before each prune: expired running rows are interrupted
    first, then expired open heads with no running child are closed
    `expired` (`FOR UPDATE SKIP LOCKED`, 500 per batch; a pass ends on a
    batch that selects nothing). Prune deletes whole closed rounds whose
    newest run is older than the database-time cutoff, plus legacy rows by
    `started_at`; fences are never pruned. Each prune batch is its own
    transaction with `lock_timeout = '2s'`. A third branch, `plans`
    (00030), then sweeps every plan no head references (`NOT EXISTS`, so a
    plan left by an earlier skipped batch or never attached is revisited,
    and a plan another account still uses stays), 500 per batch, taken
    `FOR UPDATE SKIP LOCKED` under a checked `SAVEPOINT plan_sweep`: a
    plan a planner holds `FOR KEY SHARE` or has just inserted is skipped,
    never waited on. A `23503` (a head referenced the row after the
    snapshot) or `55P03` (the `RESTRICT` check waited on a locked head
    past the timeout) rolls back to the savepoint and ends this call's
    sweep; a failed rollback or any other error is returned with the
    committed round batches kept. Deleted plans are not counted in the
    prune result. The round branches lock only closed heads and the sweep
    never waits on a plan lock, so planning and prune cannot deadlock.
    Startup fails unless `sync_run_retention_days x 24h > 2 x sync_timeout`.
  - *Retention keeps the latest outcome.* Prune never deletes an account's
    latest non-skipped planning head by admission order (any round head
    outranks legacy evidence, then the highest id: the order the summary,
    the account payload and `latest=true` use), however old it is. A head
    is prunable only once a newer non-skipped head exists for the account;
    a skip never supersedes it. Retention therefore cannot turn a failed
    latest round into "Synced" by deleting it and promoting an older
    complete round: an account whose last round failed long ago still
    shows that failure until a new round is admitted. The cost is at most
    one retained head (with its children) per account beyond the window.
  - *Known gap.* A unit dropped from a plan without a scope change (for
    example a zone no longer discovered) is neither swept nor counted in
    any round's coverage; its rows linger until a scope change or a later
    plan that contains it again.
- Each unit fetches fresh key material through the credential Consumer with a
  sync purpose, builds a provider client with explicit credentials and the
  configured request timeout, and wipes the material afterwards. Units are
  capped at 15 minutes; `assets.sync_timeout` bounds the whole account.
- **Soft-delete rule:** only an authoritative, complete, successful sweep may
  mark missing resources deleted. Partial pages, failed detail calls or zone
  catalog failures keep the previous snapshot (`43206` Partial). VPC and subnet
  sweeps are one transaction and one `network` unit.
- Provider failures map to `43201`–`43210` (Unauthorized, Forbidden,
  Unreachable, Throttled, Config, Partial, APIDisabled, Other,
  IdentityMismatch, UnexpectedResponse); AWS also keeps `43102`–`43107`.
  `43205` Config is for input, scope, key-shape and region problems and for
  SDK errors the provider classifies as invalid parameters (Aliyun
  `InvalidParameter*`/`InvalidRegion*`, GCP 400/404). Aliyun and GCP response
  bodies that fail local validation (missing sets, inconsistent pagination,
  unexpected cursors, malformed addresses or references) return `43210`
  (HTTP 502), which the operator cannot fix in configuration.
- Failed units log `assets.sync.unit.failed` with `run_id`, the safe `code`
  and a payload-free diagnosis: `site` (the validating
  `<provider>/<file>.go:<line>` for `43210`), `native_code` (the provider
  error code, filtered to `[A-Za-z0-9._-]{1,64}`) and `status`. The diagnosis
  is never returned by the API or stored in `assets_sync_runs`; the Sync Runs
  tooltip shows the localized code text. Raw SDK payloads, SA JSON, tokens and
  AK/SK are never logged or returned, and collectors never change process-wide
  environment variables.
- Aliyun RDS tags come from `ListTagResources` (`ResourceType=INSTANCE`,
  `ResourceId` batches of 50, `NextToken` followed with a page bound) after
  the region's instance list completes; an empty list makes no call. A missing
  `TagResources` set, a foreign `ResourceId`, a repeated token, more than 100
  pages per batch or a malformed entry is `43210`. An entry is malformed when
  its `TagKey` is missing, null or empty, its `TagValue` is missing or null
  (an empty value arrives as `""`; omission is never read as empty), or its
  `ResourceType` is present but neither `INSTANCE` nor
  `ALIYUN::RDS::INSTANCE` (case-insensitive; absent is accepted). A `43202` denial on any batch degrades the whole unit:
  every row is published with `{}` tags and `tags_observed_at` NULL (earlier
  batches are discarded) and the snapshot carries a payload-free
  `SafeWarning{Code, NativeCode, Site}`; any other error fails the unit. Only
  after the publish commits does the engine log
  `assets.sync.unit.tags_unavailable` ("tag read denied", `run_id`, `code`,
  `native_code`, `site`); a rolled-back publish logs only the failure. The
  read-only RAM action is `rds:ListTagResources`; accounts without it keep
  syncing.

## Storage and reads

- Each provider/family has its own table (`aws_instances`,
  `aliyun_vswitches`, `gcp_firewalls`, ...) with a restrictive
  `cloud_account_id` foreign key, the native ID, location and network
  references, typed columns for listed fields, JSONB for tags and an
  allowlisted native detail, and `last_seen_at`/`deleted_at`. Unknown facts
  stay NULL rather than guessed. User data, startup scripts, keys and tokens
  are never stored.
- `internal/modules/assets/query` exposes one read projection per family as a
  static `UNION ALL` over the provider tables. Public identifiers are
  `provider:family:rowID` asset keys (`/assets/<family>/:asset_key`).
  GCP networks and firewalls are global and appear once per project.
  GCP firewall source/destination ranges accept a bare host address (as
  GKE-managed rules return them) and store it as `/32` or `/128`; subnet
  CIDRs still require an explicit prefix length.
- Network interfaces keep all private/public IPv4/IPv6 addresses; IP search
  uses address equality, not substring matching.
- **Tag evidence.** The 12 tables whose tags are collected
  (`aws_{instances,vpcs,subnets,security_groups,databases}`,
  `aliyun_{instances,vpcs,vswitches,security_groups,databases}`,
  `gcp_{instances,databases}`) have a nullable `tags_observed_at`
  (migration 00026, no backfill, no index); `gcp_{networks,subnets,firewalls}`
  have none and their projections emit `NULL`. Evidence is explicit, never
  inferred from the tag map: every collector row carries an in-memory
  `TagsObserved` flag (never persisted), and publishers write the publish's
  `last_seen_at` when it is true and `NULL` when false, on insert, conflict
  update and reactivation alike. `NULL` therefore means no tag evidence for
  the current snapshot, not that tags were never read: legacy rows can carry
  earlier tags, and a later denied Aliyun RDS read clears earlier evidence. Inline-tag collectors (EC2, RDS `TagList`,
  ECS, VPC, vSwitch, Aliyun security groups, GCP instance labels, Cloud SQL
  `userLabels`) always set it; Aliyun RDS sets it only when its tag read
  succeeds (see Synchronization). A failed unit publishes nothing, so rows keep
  their previous value, as do unvisited and soft-deleted rows.
- **Tag capability** (`resource/tagcap.go`, static, normalized key-value tags
  only):

  | | instance | vpc | subnet | firewall | database |
  | --- | --- | --- | --- | --- | --- |
  | aws | supported | supported | supported | supported | supported |
  | aliyun | supported | supported | supported | supported | supported, evidence required |
  | gcp | supported (labels) | not_applicable | not_applicable | not_applicable | supported (user labels) |

  GCP networks, subnets and firewalls are `not_applicable`: Compute v1 exposes
  no labels, and secure tags would need the Resource Manager tag-binding API.
  A row's `tag_status` is computed in Go: the capability when it is not
  `supported`, else `observed` when `tags_observed_at` is set and `unknown`
  otherwise.
- **Relation references** (migration 00029, Phase 2 PR 3). Nullable
  columns hold the references that the existing collectors already receive
  and that the tables did not store: `aws_instances.firewall_refs`,
  `aliyun_instances.firewall_refs`, `aws_databases.{network_ref,
  subnet_refs, firewall_refs}`, `aliyun_databases.{network_ref,
  subnet_refs}` and `gcp_databases.network_ref` (`TEXT` for `network_ref`,
  `TEXT[]` otherwise). There is no backfill.
  - `NULL` means "not collected for the current snapshot". That covers rows
    from before 00029 until their unit's next successful sweep. `''` and
    `'{}'` mean "observed: none". In Go a `nil` `StringArray` is written as
    `NULL`, and a collected array is never `nil`.
  - Publishers write the columns on insert, conflict update and
    reactivation alike (one `ON CONFLICT` path, as for tag evidence). A
    failed unit publishes nothing, so rows keep their previous values.
    Projection v1 does not include the columns, and they never produce
    change rows.
  - **Canonical arrays.** Every collector passes array references through
    `resource.CanonicalRefs`. It sorts in byte order (Go `slices.Sort`,
    which matches `COLLATE "C"`) and removes duplicates. It refuses an
    element that is empty after trimming or longer than 128 characters
    (`resource.MaxRefLength`). The 00029 CHECKs (`ck_aws_instances_firewall_refs`,
    `ck_aliyun_instances_firewall_refs`, `ck_aws_databases_refs`,
    `ck_aliyun_databases_refs`) bound only the array shape: `NULL`, empty,
    or one dimension from index 1 with no `NULL` element. They use an
    inlinable `CASE` expression, so a two-dimensional array fails as a
    CHECK violation (`23514`) instead of raising inside `array_position`.
    Order, uniqueness, blank elements and the 128-character bound are
    enforced only by the collectors. `aap_valid_text_array` is not used,
    because re-evaluating it on every zero-change upsert broke the publish
    budget ([measurements](#phase-2-pr-3-measurements)). `network_ref` has
    no CHECK and no length bound.
  - **Indexes.** 00029 adds four btree indexes:
    `idx_aws_instances_subnet (cloud_account_id, region, subnet_id)`,
    `idx_aws_databases_network_ref` and `idx_aliyun_databases_network_ref`
    (`cloud_account_id, region, network_ref`), and
    `idx_gcp_databases_network_ref (cloud_account_id, network_ref)`. There
    is **no GIN index on `firewall_refs`**. Reverse firewall reads filter on
    the account and region prefix of the existing key-tuple indexes.
  - **Collection** (no new cloud call, no new IAM action). A validation
    failure is `43210` (`CodeAssetsUnexpectedResponse`), and the whole unit
    publishes nothing, earlier pages included:

    | Column | Source | `43210` when | Absent |
    | --- | --- | --- | --- |
    | `aws_instances.firewall_refs` | `Instance.SecurityGroups[].GroupId` | empty, blank, duplicate or over-long `GroupId` | `'{}'` |
    | `aliyun_instances.firewall_refs` | `SecurityGroupIds.SecurityGroupId[]` | nil, blank or over-long element; a missing set on a VPC instance | `'{}'` (non-VPC instance) |
    | `aws_databases.network_ref`, `subnet_refs` | `DBSubnetGroup.VpcId`, `DBSubnetGroup.Subnets[].SubnetIdentifier` | a present subnet group with a blank `VpcId`; a blank or over-long subnet | no subnet group: `''` and `'{}'` |
    | `aws_databases.firewall_refs` | `VpcSecurityGroups[].VpcSecurityGroupId` | blank or over-long element | `'{}'` |
    | `aliyun_databases.network_ref`, `subnet_refs` | the `DescribeDBInstances` list item's `VpcId` and `VSwitchId` (split on `,`, each fragment trimmed) | an empty fragment, a trailing comma included, or an over-long one | `''` and `'{}'` |
    | `gcp_databases.network_ref` | `settings.ipConfiguration.privateNetwork` through `canonicalRef(raw, project, "networks")` | a malformed reference | `''` |

    - An Aliyun instance is a VPC instance when `InstanceNetworkType` is
      `vpc` (case-insensitive) or `VpcAttributes.VpcId` is non-empty.
    - Only AWS instance `GroupId` duplicates are `43210`. Every other array
      collector removes duplicates while canonicalizing, so Aliyun
      `" vsw-b , vsw-a"` stores `{vsw-a,vsw-b}`.
    - Aliyun database references are read from the list item, carried by
      ID into the rows built from the attribute call, and never re-read
      from it.
    - Only the Aliyun `VSwitchId` fragments are trimmed. Elements with
      surrounding spaces (`" sg-1"`) are stored as received, and so is a
      whitespace-only Aliyun database `VpcId`, which has no validation rule.
      Such a value matches no target, so it reads as a
      `{"visible":false,"ref":…}` placeholder. A non-empty `VSwitchId` with
      an empty `VpcId` is accepted.
    - GCP stores the canonical path `projects/<project>/global/networks/<name>`.
      Relative paths are expanded with the account's project, and a Shared
      VPC host project is kept.
- `assets.Consumer` is the non-HTTP lookup seam for other modules
  (instance by private IP, scoped by account/network when IPs repeat, by ID,
  by VPC). It returns `ErrAssetsInstanceNotFound` when nothing matches.
  Every method takes the caller's `scope.Grants` (a user's, or
  `scope.System()` for trusted background work); rows outside the instance
  scope and rows of soft-deleted accounts are filtered before ambiguity is
  judged.
- Provider values are lowercase slugs (`aws`, `aliyun`, `gcp`) in storage,
  check constraints, API payloads and filters. The UI shows brand names
  (AWS, Aliyun, GCP) only through `web/src/utils/cloud-provider.ts`, on
  inventory and cloud-key pages alike.

## Permissions

`assets:account:read|write|delete` (write also triggers sync and lists region
options), `assets:resource:read` for every inventory family, change
history (the change list and the asset timelines), the standalone subnet
surface, the overview (`GET /assets/overview` and the Overview page) and
relationships (the five `…/:asset_key/related` routes and the list
drill-downs, [Relationships](#relationships)), and
`assets:sync:read` for sync runs. Cloud keys use
`credentials:cloud_key:*`. Function permissions decide *what* a user may do;
data policies (below) decide *which* accounts, families and rows. Both must
hold. History adds no permission code: sync metadata on change rows and
timeline coverage additionally need `assets:sync:read` and a whole-account
read, exactly like Sync Runs ([Reads](#reads)). The overview adds none either:
its sync tile needs both `assets:sync:read` and `assets:resource:read`
([Overview](#overview)). Relationships need only `assets:resource:read`;
the source family's and each target family's data policy decide what is
shown.

## Data scope

Data policies (`asset_access_policies`, administered under System, see
[platform](platform.md#user-groups-and-data-policies)) grant asset scope to a
user, a user group or a role. A user's grants are the policies of the user,
of each live group the user belongs to and of each live role the user holds;
disabled or deleted users, deleted groups and deleted roles contribute
nothing. Role grants apply even when that role carries no asset function code.

- **Two grant kinds.** `resource_read` names families (`instance`, `network`
  = VPCs and subnets, `firewall` = security groups and firewall rules,
  `database`) and optional conditions: regions, a `*`-only name glob, exact
  tag pairs and present tag keys. Conditions are allowed only when the
  families are a subset of {instance, database}; regions need a single
  account and must be enabled on it. `account_action` is `operate` (manual
  sync) or `manage` (sync, edit, delete; with all accounts also create). An
  action grant never yields data read, and data read never yields actions.
- **Target.** One account, or explicitly all accounts including future ones
  (`account_mode = all`, confirmed in the request); a missing ID is never
  "all". Disabled (not deleted) accounts still yield grants and are valid
  targets. A policy whose region list loses all enabled regions matches
  nothing; it never widens to all regions.
- **Grants are never merged.** A request is allowed only when the function
  permission holds and one single grant covers the target: read on A plus
  manage on B is not manage on A, and two regional grants are not a whole
  account.
- **One SQL predicate.** `internal/modules/assets/scope` resolves grants per
  request (no cache; `scope.Middleware` after JWT) and compiles
  `Grants.Predicate(family)` into `FALSE`, `TRUE` (all accounts, no
  conditions) or an `OR` of per-grant `AND`s over `cloud_account_id`,
  `region = ANY(...)` (global rows have an empty region and never match a
  region list), `name ILIKE ... ESCAPE` on the projected name and
  `tags @> ...`/`jsonb_exists`. Tag coverage derives from the static
  capability table in `internal/modules/assets/resource/tagcap.go`: a tag
  condition never matches a provider whose tags are `not_applicable` for the
  family (GCP networks, subnets and firewalls), and Aliyun databases (the only
  pair marked "evidence required": their tag read can be denied, and rows
  from before the first tag read carry no tags) match only rows with
  `tags_observed_at` set (`provider <> 'aliyun' OR tags_observed_at IS NOT
  NULL`). AWS, GCP and Aliyun ECS rows keep matching historic tags without
  evidence. Projections carry `tags_observed_at` (`NULL` for GCP networks,
  subnets and firewalls, which have no column) and a derived `tag_status`
  (`observed`, `unknown` or the non-supported capability). List, count and
  detail share the predicate, so totals equal the readable set; client
  filters are ANDed outside it and only narrow. The scope is a required
  argument of every read; the zero value denies. `scope.System()` is the
  explicit unrestricted scope for sync, cron and integrity work.
- **Read paths.** Projections (lists and details), legacy security groups
  (mapped to `firewall`), numeric AWS VPC lookups, VPC subnets (the parent
  must be visible, otherwise not found), firewall rules (inside the parent
  detail; peer group names and owner accounts are stripped), accounts, sync
  runs and `assets.Consumer` all take the scope. Resource rows carry the
  account identifiers (`project_id`, the AWS `owner_id` of security groups and
  firewalls, unified and legacy) only when the caller has detail access to the
  row's account (whole-account read or `manage`); otherwise `project_id` and
  the legacy security-group `owner_id` stay in the JSON as empty strings, the
  unified firewall omits its empty `owner_id`, the UI shows "—", and the
  `project_id` filter
  matches only such accounts. The dashboard uses API totals
  only. `GET /assets/scope` returns `{has_read_grant, families,
  can_create_account}` for the UI without exposing policy detail.
- **Tag filters.** The instance, database, VPC and firewall lists accept
  `tag_key`, `tag_op` and `tag_value` (shared `query.Filter`, trimmed by the
  services). Without `tag_op` matching is the legacy one, unchanged: an empty
  value tests `jsonb_exists`, otherwise `tags @>` the exact pair, with no new
  length limit. `exists` (no value) and `equals` (value required) also match
  historic tags; `empty` (`tags @> {k:""}`) and `missing`
  (`NOT jsonb_exists`) take no value and additionally require
  `tags_observed_at IS NOT NULL`, so `unknown` and `not_applicable` rows
  never match them. `tag_op`/`tag_value` need `tag_key`; an unknown operator
  is `CodeValidation` (`common.validation`). The nested
  `GET /vpcs/:asset_key/subnets` shares `ListQuery` but refuses any of the
  three parameters, even empty, with `CodeValidation`. Every resource row,
  including legacy security groups, returns `tags_observed_at` and
  `tag_status`; tag cells show "Tags not yet observed" for `unknown` (historic
  pairs stay visible beside it), "—" with a tooltip for `not_applicable` and
  "Not collected" for `not_collected`.
- **Cross-family search.** `GET /assets/search` (`assets:resource:read`
  only; module `assets/search`, repository `query/search.go`) reads one
  public family per request (`family` = `instance|vpc|subnet|firewall|database`,
  `page` 1, `size` 10, max 50). At most one of `q` (trimmed, ≤ 128 runes,
  whitespace-only is absent), `ip`, `cidr`; with none, `tag_key` is required
  and the response echoes `match=filters`. `q_mode` (`auto`|`text`) is valid
  only with `q`; the response echoes the resolved `match` and the UI never
  writes it back. Auto resolution: a full `provider:family:id` key →
  `asset_key` (another family's key is an empty page; bare numbers are text,
  never legacy AWS row IDs), an IP → `ip` (IPv4-mapped unmapped), a canonical
  prefix → `cidr` (host bits set is `CodeValidation`, except in text mode; an
  IPv4-mapped prefix such as `::ffff:10.0.0.0/104` becomes its IPv4 prefix,
  as does an explicit `cidr`),
  a single `k=v` with a non-empty key → `tag_pair` (exact), else `text`
  (`name`/`native_id`/tag key or value `ILIKE` with `\ % _` escaped and
  `ESCAPE '\'`, or region/zone/location equal to `lower(q)`). IP is equality
  on instance NIC and database endpoint addresses that are valid inet
  (hostnames skipped) and block containment for VPCs and subnets; CIDR is
  "within" only (addresses or blocks `<<=` the query); firewalls never match
  either. Structured filters (tags, provider, account, project, region) AND.
  The predicate is compiled apart and passed to `scopedWhere` with an empty
  `Filter.Q`, over a narrow per-family relation (identity, tags,
  `tags_observed_at`, derived `addresses`/`cidrs`, subnet `network_ref`);
  count and page share one `REPEATABLE READ` read-only transaction with
  `SET LOCAL jit = off`, and the page selects only the result columns. No
  deleted rows, no `include_deleted`; families outside the scope, or
  criteria that cannot match the family, run no SQL. `project_id` is trimmed
  by the same `hideAccountIdentity` helper as the lists and filters through
  the `AccountDetailPredicate` guard. In the web UI the header search box opens
  the Search section, which keeps its query and filters in the URL and shows
  one independently paged group per family in the scope summary (VPCs and
  Subnets both need `network`); see
  [workspace state](../workspace-tabs.md).
- **Standalone subnets** (module `assets/subnet`, policy family
  `network`). `GET /assets/subnets` binds the VPC `ListQuery` into the
  shared `query.Filter`: provider, account, project, region, zone, `q`, the
  tag trio, `include_deleted`, `page` (default 1) and `size` (default 20,
  max 200). Unlike the change list it is not presence-aware: `account_id=0`
  means all accounts there, as on the other lists. It includes orphaned
  subnets (parent VPC absent, deleted or hidden); the nested
  `/vpcs/:asset_key/subnets` is unchanged. `GET /assets/subnets/:asset_key`
  (canonical or positive numeric AWS key, optional `include_deleted`)
  returns the subnet plus `parent`: `{"asset_key": "…"}` only when the
  subnet has a non-empty network reference and the parent is a **live**,
  network-readable VPC of the same provider and live account, matched by
  its full identity (AWS `vpc_id` and region, Aliyun `native_ref =
  network_ref` and region, GCP exact global `native_ref = network_ref`);
  otherwise the single state `{"status": "unavailable"}`, which covers
  hidden, absent, not collected, deleted, other-region and GCP Shared VPC
  host parents alike, and an AWS or Aliyun subnet with a blank region
  (never matched across regions). A malformed or wrong-family key is `40002`; a hidden
  or missing subnet is one `40401` envelope (as the subnet timeline).
  Grants without a `network` branch get an empty list or not found without
  SQL. Search and nested VPC subnet rows link to this detail.
- **Change history** (`assets:resource:read`): the change list and the
  five timelines apply the read rule above to the **current** asset row
  ([Reads](#reads)), so a region-, name- or tag-limited reader sees the
  changes of exactly the assets it reads now, soft-deleted assets only
  under a whole-account read, and nothing of deleted accounts. Run
  references and unit coverage need the Sync Runs codes and a
  whole-account read of the row's account.
- **UI states.** Without any read grant the resource sections show "no asset
  scope" (the account list stays, with limited rows, for action-only users).
  A resource section whose family the summary leaves out shows "scope does
  not include this resource type" instead of an empty table. An empty list
  says "no match" when filters are set, "latest visible sync failed" only when
  the newest sync run the caller may see failed, and otherwise that the scope
  holds no such resources. With no visible sync runs the dashboard says "No
  visible sync runs", never that no sync has run: runs are filtered by scope.
  An empty dashboard Instances or Databases node outside the summary's
  families reads "Outside your data scope" instead of suggesting a sync; an
  unknown summary keeps the default hint.
  The Sync Rounds (`/assets/sync/rounds`) and Sync Runs
  (`/assets/sync/runs`) sections, the Sync Runs legacy URLs and the
  dashboard sync feed require both `assets:sync:read` and
  `assets:resource:read`.
- **Accounts.** The list shows accounts with any grant. Rows without detail
  access (a `resource_read` grant on all four families with no conditions,
  "whole-account read", or `manage`) are limited summaries carrying only
  `id`, `name`, `provider`, `limited`, `can_sync` and `can_manage`; the
  `enabled` filter matches only rows whose state the caller may read. Only
  the full summary carries `can_view_sync_history` (= whole-account read,
  independent of `can_manage`, assigned once in the account service); limited
  rows keep exactly their six fields and the web treats the flag as false for
  them. The "last sync" cell links to the Sync Runs health view filtered by
  the account only when the flag is true and the caller can open the Sync
  Runs section (both codes). Writes
  check the grant before reading names, keys or state: a missing grant on a
  visible account is 403, on an invisible one not found. Region options for
  an existing account use the stored key, provider and project, never the
  request's. Create and update return the detail only to callers holding
  `assets:account:read` and a detail grant, otherwise `{id}`. Manual sync
  tells only detail readers why it was not queued (`43006` disabled, `43101`
  running); callers without detail access get `409 43010` ("sync unavailable
  for this account right now") for both, so the trigger never reveals the
  enabled or running state. Neither outcome writes an audit row.
- **Deleted rows.** Soft-deleted accounts, their resource rows and their sync
  runs are hidden for every caller, `System()` included; the account list
  never shows deleted accounts. `include_deleted` applies to resource rows and
  reveals deleted rows only on accounts the caller reads whole.
- **Sync runs** (`assets:sync:read` + `assets:resource:read`) list only runs
  of accounts the caller reads whole; the account last-sync status is part of
  the full detail only. Manual sync checks the grant when queuing; the worker
  then scans the account's full configured scope. Count and page share one
  read-only REPEATABLE READ transaction and one bound `as_of`, returned with
  the page (callers reading no account whole get an empty page from one clock
  read). Items carry `parent_run_id` and, next to the stored `status`, a
  derived `state` (`running|interrupted|success|failed|skipped`;
  `interrupted` = running past the expiry boundary at `as_of`, or failed with
  `43211`). `round_id` must name a visible planning head (otherwise an empty
  page) and keeps the head and its children; `round_id=0` semantics are
  unchanged. `focus_run=<id>` (presence-aware: explicit empty, `0` or
  malformed is `40002`) asks for the page holding that run under the
  caller's scope, the filters and `started_at DESC, id DESC`: inside the
  list's read transaction the server counts the rows ahead of it and
  returns that page with `focused: true`. A run that is purged, out of
  scope, filtered out or in another round gives page 1 with `focused:
  false`, including for callers who take the no-whole-account early
  return. `page` is always in the response (without `focus_run` it echoes
  the validated requested page on both paths); `focused` is present only
  when `focus_run` was requested.
- **Sync health** (`GET /assets/sync-health`, same codes and whole-account
  predicate as sync runs) is computed on read from `assets_sync_runs`; there
  is no health table. A unit is (account, resource type, location type,
  location) at the account's current `scope_revision`; `skipped` and
  `planning` runs never form a unit. The last attempt and last success are
  picked independently (`DISTINCT ON … ORDER BY started_at DESC, id DESC`).
  States: `ok` (success, items seen), `empty` (success, nothing seen),
  `failed`, `running` (not expired at `as_of`) and `interrupted` (running
  past the shared expiry boundary — `expires_at`, or `started_at` +
  `assets.sync_timeout` + 5 min for legacy rows — or failed with `43211`).
  Units, `total` and the separate `planning` array (newest current-revision
  planning run per account: `planned|failed|running|interrupted`; filtered
  only by account and provider) come from one read-only REPEATABLE READ
  transaction derived at one bound `as_of`, which the response returns.
  Units appear only after their first run at the current revision, so a
  region edit restarts the list; `last_success: null` means none within
  `assets.sync_run_retention_days`; accounts never planned at the current
  revision are absent from `planning`. Responses carry error codes, never
  error text or the triggering user. There is no denominator ("units
  expected") yet. In the UI the Sync Runs section has a `Runs | Health`
  switch (`?view=health`) with account, provider, resource type and state
  filters in the URL; failed or interrupted planning entries render as
  account banners ("Planning failed at …"). The table empty state reads "No
  visible sync records" only when both `items` and `planning` are empty,
  otherwise "No matching resource units".
- **Sync rounds** (`GET /assets/sync-rounds`, `GET /assets/sync-rounds/:id`,
  same codes and whole-account predicate) read planning heads and their unit
  children in one read-only REPEATABLE READ transaction. `as_of =
  clock_timestamp()` is captured first, bound into every query (the shared
  expiry formula) and returned; callers reading no account whole get an
  empty page from one clock read and no data query. Round state:
  `legacy` (no `round_version`), `skipped`, `planning`,
  `planning_interrupted` (running expired or `43211`), `planning_failed`,
  `running` (successful, open, unexpired), else `complete`/`partial`; unit
  states `ok|empty|failed|running|interrupted|pending|omitted` (an open
  expired head shows `pending` as `omitted` and `close_reason` `expired`).
  `latest` picks per account the highest-id round head, falling back to
  legacy heads; pages are `id DESC`. Counts have one derivation with two
  sources: the statement that closes a planning head (execution closure,
  the reaper's `expired` closure, planning failure or interruption, skip
  insert) stores its final counts in `final_*` (immutable: a closed head
  admits no child and terminal children never change; NULL when a planned
  child was still running), and open, legacy and such heads aggregate their
  children live; both feed the same state CASE, with expiry still evaluated
  at `as_of`. Without `state` a page of heads is derived; with it one
  statement returns the page's ids and the filtered total from the columns
  the state needs, then those heads are derived by id. The detail is not found alike for anything but a visible head:
  a malformed id is `400` (`40002`), a hidden, missing or child-run id is
  `40401`. A round's `finished_at` is the head's `finished_at` for skipped
  and failed (including interrupted) heads, `closed_at` for closed heads
  (for a reaped head that is the reap time), the stored expiry
  (`expires_at`) for an open expired head before reaping, else null.
  `coverage` is succeeded/planned (empty counts as succeeded) for
  `running` (progress), `complete` and `partial` rounds and null otherwise,
  so it is 1 only when every planned identity has a success child.
  `/sync-runs` and `/sync-health` derive their states the same way and
  return `as_of` too. In the UI the Sync Rounds section lists rounds with
  their state tag and coverage (`succeeded/planned`) and opens a per-round
  drawer of units with a link to Sync Runs filtered by `round_id`
  ([URL state](../workspace-tabs.md)); the Runs table shows the derived
  `state`.
- **Round summary** (`GET /assets/sync-rounds/summary`, same codes) is one
  snapshot (one REPEATABLE READ transaction, one bound `as_of`) over every
  live account the caller reads whole, optionally one `provider`, with no
  pagination. It reuses the list's head selection and derivation: per
  account the latest **non-skipped** head by admission order (any round head
  outranks legacy heads, then the highest `id`; timestamps never decide)
  puts the account in one bucket, precedence `missing` (no retained
  non-skipped head) > `legacy` > `prior_revision` (head at an older
  `scope_revision`) > `failed` (`planning_failed`/`planning_interrupted`) >
  `partial` > `running` (`planning`/`running`) > `complete`. `accounts` is
  the denominator; `progress {succeeded, planned}` sums running rounds;
  `newest_complete_at`/`oldest_complete_at` range over complete accounts
  (`closed_at`, or the expiry of an open expired head). Synced means
  `accounts > 0` and `complete = accounts`. Zero whole-account grants give
  zero counts from one clock read and no data query.
- **Account `last_round`** (`round_id`, `state`, `coverage`, `started_at`)
  is the same latest non-skipped head. It is set only when the caller holds
  both `assets:sync:read` and `assets:resource:read` (resolved once per
  request by the handler from the permission cache) and reads that account
  whole; list, detail, create and update responses share the rule, limited
  rows keep their six fields, and when no row qualifies (or the response is
  `{id}`) the rounds read is skipped. The read runs on the caller's handle
  (inside a savepoint, or a transaction of its own on the pool, so that
  `SET LOCAL jit = off` covers only this statement) as one statement with
  its own `clock_timestamp()` CTE, the live-account join and the
  whole-account predicate in SQL; writes read it inside their
  transaction, so a failing read rolls the write back like a failing detail
  read. Unit rows of soft-deleted accounts or removed regions are never
  treated as live scope. The existing `last_sync_*` fields are unchanged.
- **Locking.** Creating or retargeting a policy locks its subject `FOR SHARE`
  and its target account(s) `FOR UPDATE` in ascending ID order, so it
  serialises with account deletion; a recreated account with the same name
  inherits nothing. Subject deletes take `FOR NO KEY UPDATE` and remove the
  subject's policies (and group memberships) in the same transaction.

Deliberate exceptions to the scope:

- **Audit logs** (`system:audit:read`) still show every asset event; audit
  readers are trusted administrators.
- **Cloud-key in-use checks** count every account, including invisible and
  disabled ones; the `43001` text carries no count.
- **Account name uniqueness** may reveal that a name is taken; a duplicate
  returns the generic "cloud account name unavailable" without details.

### Overview

`GET /api/v1/assets/overview` (module `assets/overview`) backs the Overview
page (`/assets/overview`, the first Assets child). It sits behind
`scope.Middleware` in a nested `Group("", RequirePermission(assets:resource:read))`,
uses the envelope and writes no audit rows.

- **One snapshot (I4).** Every tile is read in one read-only `REPEATABLE
  READ` transaction (`history.Repo.ReadTx`) with `SET LOCAL jit = off` and
  one bound `as_of` taken from `clock_timestamp()`. The round-summary,
  recent-change and coverage-fact helpers take that transaction and `as_of`
  (including their zero-scope branches), so no tile opens its own
  transaction or reads its own clock. The order is accounts, counts and tag
  gaps, sync, recent changes, facts. The caller's grants are read once from
  the request context.
- **Provider narrowing.** `provider` binds presence-aware: absent means
  every provider; `aws`, `aliyun` or `gcp` narrows **every** tile (accounts,
  counts, tag gaps, the round summary and recent changes; the coverage facts
  take no provider). An explicit empty value or any other value is `40002`
  (`common.validation`) before the transaction opens. There are no new error
  codes; other failures are a generic database error.
- **Response.** `as_of` is a `history.Instant` (UTC, six fractional digits).
  `counts_mode` is `"inline"`.
  - `accounts.in_read_scope` counts live accounts (of the provider, when
    narrowed) covered by at least one **read** grant
    (`ReadAccountPredicate`). Action-only accounts are not counted; the
    account list stays the place where they appear. Zero read grants give 0
    with no SQL.
  - `counts[]` is `{family, provider, region, live}`: live rows of live
    accounts per public family (`instance`, `vpc`, `subnet`, `firewall`,
    `database`), ordered by that family list, then provider by explicit rank
    (`aws`, `aliyun`, `gcp`), then region ascending. Global rows have
    `region: ""`. Each family is one statement over its projection, filtered
    by its **own** policy predicate (`network` covers `vpc` and `subnet`).
  - `tag_gaps[]` is `{family, provider, capability, live, unknown?,
    untagged?}`, one row per (family, provider) present in `counts`, summed
    over regions, from the same statement as the counts. `capability` is
    `resource.Capability(provider, family)`. For `supported` pairs `unknown`
    counts live rows with `tags_observed_at IS NULL` and `untagged` counts
    observed rows whose `tags = '{}'::jsonb` (an unobserved row with stale
    tags is `unknown`, an observed empty map is `untagged`); both are always
    present, zeros included. Other capabilities (GCP networks, subnets and
    firewalls are `not_applicable`) omit both fields, because their
    projections carry no evidence column.
  - `sync` is `null` unless the caller holds both `assets:sync:read` and
    `assets:resource:read`, resolved once per request through the shared
    permission cache (`history.ResolveCallerCodes`; a failed lookup grants
    neither and logs `assets.overview.permission_lookup_failed`). With both,
    it is `{whole_account_accounts, summary}`, where `summary` is the round
    summary over the live accounts the caller reads whole (narrowed by
    provider) and `whole_account_accounts = summary.accounts`. The summary
    SQL runs only when the whole-account predicate is not `FALSE`; zero
    whole-read accounts give `{0, null}`. `sync.summary.as_of` keeps the
    existing round-summary format (RFC 3339 with nanoseconds in the database
    driver's time zone), unlike the six-digit UTC `Instant` of `as_of` and the
    recent window; it denotes the same instant, so clients compare instants,
    never strings.
  - `recent_changes` is `{window_hours: 24, window: {since, until}, by_kind,
    items}` with `until = as_of` and `since = as_of − 24 h`, both inclusive
    and echoed as `Instant`s. `items` are the 10 newest readable changes,
    read and mapped exactly as the change list does (`toItems`), so an item
    carries `sync` only under the [Reads](#reads) gate (both sync codes and a
    whole-account read of its account). `by_kind` counts the **whole**
    readable relation in the window, without a page limit, and always has
    the five offered kinds (`first_seen`, `updated`, `missing_sweep`,
    `reappeared`, `scope_removed`), zeros included.
  - `history` is the PR 1 `HistoryFacts`.
- **Absent families.** A family whose predicate is `FALSE` runs no
  statement, and groups with no rows are not returned, so a family missing
  from `counts` is either outside the scope **or** in scope with zero rows.
  The page tells them apart with the scope summary (`GET /assets/scope`
  `families`): a family outside it reads "Outside your data scope" without a
  link, a family inside it with no rows reads 0 and still links to its list.
  While the summary is unknown (pending or failed) no cell is labelled
  either way.
- **Zero grants.** Without any read grant the service runs no data
  statement: only the clock, `SET LOCAL` and the Goose read of the coverage
  facts remain (the middleware's policy resolution is separate). Deleted
  accounts and their rows, changes and rounds are hidden for every caller,
  `System()` included.
- **Variant.** `counts_mode` is `"inline"`: the Phase 2 PR 2 measurements
  kept every tile in the one snapshot within budget (50k worst p95 210 ms
  against 1.5 s, [measurements](#phase-2-pr-2-measurements)). The
  per-family fallback (`counts_mode: "separate"`, `counts` and `tag_gaps`
  null, one request per family) is reserved in the API schema but not built;
  `query.Repo.OverviewFamilyCountsTx` is the single-family read it would use.
- **Page.** The provider selector writes `?provider=` by replace ("All
  providers" removes it, an invalid value is removed while the request is
  sent without it). The KPI row shows visible assets (the sum of `counts`),
  accounts in your data scope, rounds complete (`complete /
  whole_account_accounts`, only with both sync codes and a summary, never
  0/0), changes in 24 h (the sum of `by_kind`) and assets without tag
  evidence. The family × provider grid is restricted to the selected
  provider; each count cell links to the family list with the one-shot
  `overview_provider` field ([workspace state](../workspace-tabs.md)). The
  region breakdown shows the top 10 regions (live descending, then region
  ascending), "Other" and a separate "Global" row. The sync card (both codes
  and `sync` present) uses the named denominator ("N accounts you read
  whole") and reads "No account is in your whole-account scope" for a null
  summary. Recent changes link to their details, show a Run link only to
  sync readers and only for items with `sync`, and link "All changes" to
  Changes with the exact `since`/`until` and provider. "Recording is
  disabled" appears beside the list whenever recording is off, also for
  resource-only readers. Tag gaps show unknown/untagged for supported pairs
  and the capability text otherwise.
- **Page states.** Losing `assets:resource:read` shows "You do not have
  access to asset resources" and sends nothing. A failed scope lookup shows
  "Could not load your asset data scope" with one retry; a pending scope
  shows a spinner; a summary without a read grant shows "no asset scope"
  with the data-policy link (policy read and write). None of these sends an
  overview request. A failed overview shows one error with a retry, which
  refreshes the scope once and then fetches the overview once. Scope,
  identity, permission or provider changes clear the page at once and drop
  late responses (one generation token); a provider change also refreshes
  the scope summary.

### Relationships

Phase 2 PR 3 shows the one-hop neighbours of an instance, VPC, subnet,
firewall or database. They are read at request time from the stored
references ([Storage and reads](#storage-and-reads)); there is no
relationship table. The static tables are `resource/relcap.go` (capability),
`resource/refpolicy.go` (public reference forms) and `query/edges.go` (the
group registry and the membership SQL). `query.Repo.RelatedTx` serves the
card, and module `assets/related` (`dto.go` → `service.go` → `handler.go`)
serves the routes.

- **Capability** (`resource.RelCap`, static per provider and forward edge
  key). A reverse group shares the capability of its forward edge. Per-row
  evidence never changes it, and pairs missing from the table are
  `not_applicable`.

  | Edge key | aws | aliyun | gcp |
  | --- | --- | --- | --- |
  | `instance.vpc`, `instance.subnet` | supported | supported | supported |
  | `instance.firewall` | supported | supported | supported (computed from firewall targets) |
  | `database.vpc` | supported | supported | supported |
  | `database.subnet` | supported | supported | not_applicable |
  | `database.firewall` | supported | not_collected | not_applicable |
  | `firewall.vpc`, `subnet.vpc` | supported | supported | supported |

- **Groups** (`query.GroupsFor`), returned in this fixed order per source
  family. `not_applicable` and `not_collected` groups keep their position.
  `relation` is the group ID before the first dot, and `direction` is
  `reverse` for `*.rev` groups and `forward` otherwise.

  | Source | Groups (ID → name, target family, class) |
  | --- | --- |
  | instance (aws, aliyun) | `R1` → `vpc` · `R2` → `subnet` · `R3` → `firewall`, all source-owned |
  | instance (gcp) | `R1`, `R2` as above · `R3.declared` → `firewall_declared_targets` and `R3.service_accounts` → `firewall_service_accounts`, both inferred, targeting firewalls |
  | vpc | `R9.rev` → `subnets` · `R1.rev` → `instances` · `R5.rev` → `databases` · `R8.rev` → `firewalls`, all reverse |
  | subnet | `R9` → `vpc` (source-owned) · `R2.rev` → `instances` · `R6.rev` → `databases` |
  | firewall | `R8` → `vpc` (source-owned) · `R3.rev` → `instances` · `R7.rev` → `databases` |
  | database | `R5` → `vpc` · `R6` → `subnet` · `R7` → `firewall`, all source-owned |

- **Joins.** Every join stays inside one `cloud_account_id`. AWS and Aliyun
  families also match `region`; GCP networks and firewalls are global, and
  the GCP subnet path carries its region. Targets are live. Each read uses
  the target family's existing projection, joined to its base table only
  for raw join columns, so names, statuses, tag evidence and the
  live-account join match the family list. The joins are:
  - R1 instance → VPC: AWS `vpc_id`; Aliyun and GCP NIC `network_ref` equals
    the VPC's `native_ref`.
  - R2 instance → subnet: AWS `subnet_id`; Aliyun NIC `subnet_ref` equals
    `subnet_id`; GCP NIC `subnet_ref` equals
    `projects/<account project>/regions/<region>/subnetworks/<name>`.
  - R3 instance → firewall: AWS `group_id` and Aliyun `firewall_id` in
    `firewall_refs` (`@> ARRAY[ref]`). GCP is computed: a firewall on one of
    the instance's NIC networks belongs to `R3.declared` when its rules
    declare no target tags and no target service accounts, or share a
    target tag with the instance's network tags. It belongs to
    `R3.service_accounts` when its rules declare target service accounts.
    Declared targets are the union over every element of `inbound_rules`
    and `outbound_rules`; a missing key or JSON `null` list is empty.
  - R5 database → VPC (`network_ref`), R6 database → subnet (`subnet_refs`,
    AWS and Aliyun), R7 database → firewall (`firewall_refs`, AWS only),
    R8 firewall → VPC and R9 subnet → VPC (the firewall's or subnet's VPC
    reference).
- **Classes and counts** (D4).
  - **Source-owned forward** groups list every distinct non-empty stored
    reference in byte order, with no cap and no drill-down. `total` is the
    number of references. A reference whose live target the caller can read
    is a visible item whose `ref` is the target's native ID. Every other
    reference is a placeholder that marshals exactly
    `{"visible":false,"ref":"…"}`. **Hidden equals absent:** a hidden, a
    soft-deleted and an absent target give the same placeholder, and the
    whole response is identical in all three cases.
  - **Reverse and inferred** groups apply the target family's data policy
    before counting, ordering or limiting. `total` counts readable matches
    only, `items` holds at most 20 members ordered by `name COLLATE "C",
    id`, and there are no placeholders.
  - Item `last_seen_at` is the evidence row's: the source row for
    source-owned groups, the item row for reverse and inferred groups.
    Placeholders omit it.
- **Status precedence**, first match wins:
  1. `out_of_scope`: the target policy family's predicate is `FALSE`;
  2. capability `not_applicable`, then capability `not_collected`;
  3. a source-owned group whose source column is SQL `NULL`:
     `not_collected`;
  4. `R3.rev` on a GCP firewall that targets service accounts:
     `not_collected` (instance service accounts are not collected, so
     membership cannot be evaluated). Its `capability` stays `supported`,
     and the card reads "Targets service accounts (not evaluated)";
  5. a reverse group with `unknown_candidates > 0`: `partial`, even with
     `total: 0`;
  6. `total == 0`: `empty`;
  7. otherwise `ok`.

  Cases 1–4 run no group statement and return `total: null`,
  `unknown_candidates: null` and `items: []`. An observed `''` or `'{}'` is
  `empty` with `total: 0`; AWS `vpc_id`/`subnet_id` and NIC references are
  never `NULL`, so their empty values are `empty` too.
- **Unknown candidates.** A reverse group over a reference column counts the
  live, readable rows of the evidence family in the source's account whose
  column is `NULL`, under the target family's data policy, so hidden `NULL`
  rows never count:
  - `R5.rev`: databases with `network_ref IS NULL` (AWS and Aliyun also
    match the region);
  - `R6.rev` (AWS, Aliyun): databases with `subnet_refs IS NULL`, same
    region;
  - `R3.rev` (AWS, Aliyun): instances with `firewall_refs IS NULL`, same
    region;
  - `R7.rev` (AWS): databases with `firewall_refs IS NULL`, same region.

  Every other group reports `unknown_candidates: 0` when it runs.
- **Public reference contract** (`resource.PublicRef`). The only new field
  is `gcp_databases.network_ref`, in the GCP database `R5` placeholder.
  Callers who `ReadsAccountDetail` of the source account get the canonical
  form; everyone else gets it without `projects/<id>/`
  (`projects/p/global/networks/n` becomes `global/networks/n`), and a value
  with the prefix but no `<id>/<tail>` fails closed to `""`. Existing
  fields (instance NIC `network_ref`/`subnet_ref`, subnet and firewall
  `network_ref`) are echoed in the form the source row already returns, as
  a documented exception. AWS and Aliyun IDs are native and unchanged.
- **API.** `GET /api/v1/assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/related`
  sits behind `scope.Middleware` in a nested
  `Group("", RequirePermission(assets:resource:read))`, uses the envelope,
  ignores query parameters and writes no audit rows.
  - The source is resolved like its family detail **without**
    `include_deleted` (subnets like the standalone subnet detail). A
    malformed or wrong-family key is `40002`. A hidden, an absent and a
    soft-deleted source all return one identical `40401` envelope on all
    five routes; the VPC detail keeps `43009`. Zero grants run no asset
    statement.
  - All groups are read in one read-only `REPEATABLE READ` snapshot
    (`db.SnapshotTx`, `SET LOCAL jit = off`), one statement per evaluated
    group (each led by `/* related:<group> */`). The source's internal
    identity (raw join columns, the account `project_id` for the GCP `R2`
    path) is read for the authorized source ID only and never emitted.
  - The response is `{as_of, asset_key, groups[]}`, with `as_of` a
    `history.Instant`. Each group carries `relation`, `group`, `name`,
    `direction`, `class`, `target_family`, `capability`
    (`supported|not_collected|not_applicable`, an additive field the card
    needs to tell "not collected yet" from the capability wording),
    `status`, `total`, `unknown_candidates`, `items` and `drill_down`.
    `drill_down` is `{related_to: <source asset key>, relation: <group ID>}`
    only on reverse and inferred groups with `total > 20`, and `null`
    everywhere else.
- **Drill-downs.** `GET /assets/{instances|subnets|firewalls|databases}`
  accept `related_to` and `relation` (`query.Filter.Related`, parsed by
  `query.ParseRelationParams`). Both absent means no drill-down.
  - **Validation (`40002`, before any statement):** exactly one is
    present, or either is empty; `relation` is not a drillable group that
    targets this list; `related_to` does not parse
    (`resource.ParseAssetKey`, canonical or positive numeric AWS row ID) as
    a key of the group's source family; or the group is not `supported` for
    the source provider (for example `R3.declared` on an AWS instance,
    `R6.rev` on a GCP subnet, `R7.rev` on an Aliyun firewall). The accepted
    tuples are `R1.rev`, `R2.rev`, `R3.rev` → instances; `R5.rev`, `R6.rev`
    (aws, aliyun), `R7.rev` (aws) → databases; `R9.rev` → subnets; `R8.rev`,
    `R3.declared`, `R3.service_accounts` (gcp instance) → firewalls.
  - **Live re-resolution.** `include_deleted` is ignored (forced live
    targets) before the target predicate is built. Inside the list's own
    read transaction the **live** source is re-resolved through its family
    detail. A hidden, absent or deleted source, or an ineligible group (the
    service-account `R3.rev` above), gives `{items: [], total: 0}` with no
    target count or page statement. Otherwise
    `assets.provider = <source provider> AND assets.id IN (<group members>)`
    constrains both the count and the page, beside the target scope and the
    client filters. The member relation is the related read's, so with no
    other filter the drill-down `total` equals the group's `total`.
  - **The VPC list is never a target.** `R1`, `R5`, `R8` and `R9` target
    `vpc`, but they are source-owned forward groups, which are never
    drillable, so the VPC list has no drill-down parameters.
- **UI.** The Related card sits below the facts on the instance, VPC,
  subnet, firewall and database details. It is mounted only while the
  Details tab is active and never on a deleted detail, which sends no
  related request. Lists never run related joins. Each group row links
  visible items to their details, shows placeholders as "Not visible or not
  collected" with the reference, and shows "N more" (a push to the
  drill-down list) when `drill_down` is set. Status lines: "Not collected
  yet — available after the next sync" for a `NULL` column, "At least N
  (some rows not collected yet)" for `partial`, the capability wording,
  "Outside your data scope", "None", and "Status unavailable" for any
  status this client has no copy for (`assets.related.status_unavailable`,
  implementer copy pending operator sign-off). Requests follow one generation token,
  the signed-in user and the permission set; losing `assets:resource:read`
  clears the card without a request. The list side is described in
  [workspace state](../workspace-tabs.md).

## Change records

Migration 00028 adds `assets_changes`: one row per asset entry, governed
field update or exit, written in the same transaction as the publish or
account cascade that caused it. Phase 1B only wrote them; Phase 2 PR 1
adds the scoped change list and per-asset timelines ([Reads](#reads)),
with no new permission code, menu or migration. Operators can still
inspect the table with the
[operator SQL](../testing/inventory.md#change-records). Package
`internal/modules/assets/changes` (projection, address normaliser, diff,
projector registry, capture, cascade writer, pruner) works on scalar
context only and never imports `account`, `sync`, `query` or `scope`
(`imports_test.go`).

- **Table and invariants.** Row identity is the asset key
  `provider:family:asset_row_id` plus `native_id`, `region` and
  `cloud_account_id` (the only foreign key besides
  `triggered_by_user_id → users`). `provider + family` names the table
  (`vpc`/`subnet` are two tables of one network unit; AWS and Aliyun
  security groups record family `firewall`), and every in-memory map is
  keyed by `(table, id)`. `run_id` and `round_id` carry **no foreign key**,
  there are **no triggers** and no raw provider payloads, only the
  projection. Six CHECKs fix the shape: provider and family lists; kinds
  `first_seen|updated|missing_sweep|reappeared|scope_removed|account_deleted`;
  sources `sync` (the first four kinds, `run_id` and `round_id` NOT NULL),
  `scope_change` (`scope_removed`) and `account_delete`
  (`account_deleted`), both `evidence = 'local_scope'` with NULL run and
  round; every exit carries `asset_deleted_at` (the tombstone written);
  `updated` has at least one `changed_fields` entry. Indexes: per asset
  `(provider, family, asset_row_id, observed_at DESC, id DESC)`, per account
  `(cloud_account_id, observed_at DESC, id DESC)` and a BRIN on
  `recorded_at` for retention. 41 tables including Goose (40 business).
- **Projection v1** (`projection_version = 1`), the only fields compared:

  | Family | Fields |
  | --- | --- |
  | instance | `status` (raw native status: AWS `state`, Aliyun/GCP `native_status`); `addresses` (sorted, de-duplicated canonical IPs over all NICs, private and public, IPv4-mapped unmapped, invalid skipped) |
  | database | `publicly_accessible` (`true`/`false`/`null` = unknown), `engine_version` |
  | vpc, subnet, firewall | none: lifecycle kinds only |

  Database status is excluded (daily `backing-up`/`maintenance` noise);
  revisit with measured transition rates. The Go address normaliser is
  pinned to the search SQL by canonical-set parity fixtures over all six
  instance/database sources; search keeps its SQL. JSON shape: `updated`
  stores only the changed fields in `before`/`after` (`unknown → known` is
  `updated` with JSON `null` in `before`); `first_seen` and `reappeared`
  store the full projection in `after`, `before` NULL; `missing_sweep`
  stores the pre-read projection in `before`, `after` NULL; cascade exits
  store both NULL. A family with no fields stores NULL, never `{}`.
- **Publish algorithm.** The change observer runs inside the fenced publish
  transaction, after the scope and unit-row locks and the fence check. For
  every table of the unit it pre-reads the live rows (projection,
  `native_id`, `region`, `last_seen_at`) and the scoped tombstone IDs with
  their stored `deleted_at` (no max-ID shortcut), calls the publisher once,
  then streams the post-live rows: a pre-live key compares to `updated`, a
  tombstone key is `reappeared`, anything else is `first_seen` unless the
  unit is in baseline mode. Remaining pre-live keys must now be tombstoned
  by this publish (`missing_sweep`, `asset_deleted_at` read back).
  Location predicates are `unitspec` functions bound from the canonical
  unit, proven per provider × unit by neighbour-seeded dbtests (a swapped
  predicate fails), independently of the runtime checks.
- **Reconciliation.** Post-live = rows with `deleted_at IS NULL AND
  last_seen_at = SweepAt` in the unit predicate; `|post-live| =
  Stats.Seen` and `|missing| = Stats.SoftDeleted` summed over the unit's
  tables, and every remaining pre-live key is tombstoned by this publish.
  A mismatch rolls the publish and its run back with `10002` ("asset
  persistence failed") and logs `assets.sync.changes.inconsistent`
  (`run_id` and counts only); recorder errors are stored as `10002` too.
  Valid empty sweeps and numeric IDs shared by the two network tables
  succeed. Every cursor is closed before the buffered rows are inserted
  (1,000 per statement); a zero diff inserts nothing.
- **Times.** Sync rows use `observed_at = SweepAt`. A cascade reads
  `clock_timestamp()` once and writes it as the rows' `deleted_at` and as
  the exits' `observed_at` and `asset_deleted_at`, so a cascade's
  tombstones and exits carry database time, never host time.
  `previous_observed_at` is the pre-read `last_seen_at` for `updated`,
  `missing_sweep` and cascade exits, NULL for `first_seen`, and the paired
  exit's `observed_at` for `reappeared`. `recorded_at` is the column
  default.
- **Pairing and `G`.** The gap end `G` is fixed before pairing: `G =
  COALESCE(change_gap_ended_at, '-infinity')`; a recovery publish (the
  unit has `change_gap_started_at` set) pairs nothing. A `reappeared` row
  binds an exit of the same `(provider, family, asset_row_id)` whose
  `asset_deleted_at` equals the tombstone's stored `deleted_at` and whose
  `observed_at` is **strictly after** `G`; the candidates are counted
  first, and exactly one candidate observed **strictly before** the
  current `SweepAt` gives its `observed_at` and `evidence` (`sweep`
  after `missing_sweep`; `local_scope` after `scope_removed`, meaning local
  visibility returned, not that the resource was absent in the cloud). Zero
  or several candidates (repeated timestamps, pruned history, exits
  recorded before the gap end, pre-1B tombstones), or one candidate at or
  after `SweepAt`, give NULL and `evidence = 'sweep'`; a reactivated row is never `first_seen` and is never matched
  to an older or ambiguous cycle. The recovery publish's own exits are
  observed at the new `G`, so they never bind a later `reappeared` either
  (a NULL bound: less precise, never wrong).
- **Clock rule.** The strict upper bound, applied after counting, keeps an
  exit dated at or after the current sweep (database clock stepped back)
  from inverting an interval or hiding an older matching cycle, and
  recovery sets `change_gap_ended_at = GREATEST(SweepAt, latest
  retained exit of any row in the unit's scope)`, so a pre-gap exit never
  binds after the clock catches up.
- **Baseline and gaps** live on `assets_sync_units` (00027). A unit is in
  baseline mode while `change_baseline_at` is NULL and on a recovery
  publish; baseline suppresses only `first_seen` (`updated`,
  `missing_sweep` and `reappeared` are still recorded). Only the first
  successful enabled publish (empty included) sets `change_baseline_at =
  SweepAt` and `change_baseline_run_id`: a recovery publish keeps an
  existing baseline and only suppresses `first_seen`, and a failed publish
  rolls everything back. After upgrade every existing unit starts in
  baseline mode against its existing rows, so updates and disappearances
  since the last pre-upgrade sync are recorded and only that interval's
  `first_seen` is lost.
- **Kill switch** `assets.change_records_enabled` (default `true`) disables
  history only. A disabled publish does no pre-reads, inserts or
  reconciliation and sets `change_gap_started_at =
  COALESCE(change_gap_started_at, SweepAt)`; fencing, completeness,
  settlement, sweep verification and scope checks always stay on. The first
  successful enabled publish after a gap sets `change_gap_ended_at =
  SweepAt` (or a later retained exit, see the clock rule), clears the start
  and counts as baseline. A disabled cascade writes no rows, opens a gap
  at its `$now` (unless one is open) and resets the baseline of the
  affected units: on removal the removed regions' units, on deletion every
  unit of the account.
- **Cascades and revisions.** `CascadeSoftDeleteResourcesReturning` runs
  one `UPDATE … SET deleted_at = $now … WHERE deleted_at IS NULL RETURNING
  id, <native_id>, region, last_seen_at` per allowlisted table (GCP global
  tables skipped on region removal) and drains each cursor before writing.
  Region removal records one `scope_removed` per live row with
  `scope_revision` = the **new** revision and actor = editor, and resets
  the baseline of the removed regions' units only (`location_type <>
  'global' AND region = ANY($regions)`); on re-add, existing IDs return as
  `reappeared` (`local_scope`) and new IDs are baselined, while other
  regions and GCP global units keep their baseline. Deletion records
  `account_deleted` with the locked account's revision and actor =
  deleter and changes no unit row. Already deleted rows are never touched
  again, so exits are never duplicated. Region-removal audit stays after
  commit, deletion audit stays transactional, and a recorder failure rolls
  back both cascades. Deletion rows are hidden afterwards like their
  account.
- **Retention.** `assets.change_retention_days` (default 180, `0..36500`,
  `0` disables) runs daily in its own cron entry `30 3 * * *`, independent
  of run retention: each transaction deletes 10,000 rows with `recorded_at
  < clock_timestamp() - make_interval(days => R)`, repeating until a batch
  deletes nothing. It never touches runs, resources or unit rows, and logs
  `assets.changes.prune.completed` (`deleted`) or
  `assets.changes.prune.failed`. Cron writes change rows, never audit
  rows. `run_id` and `round_id` may dangle in either direction: run
  retention deletes old rounds while their change rows live on, and keeps
  each account's latest head however old (the "latest outcome" exception
  under Synchronization) while change retention may already have deleted
  that round's rows. A tombstone whose exit was pruned reactivates as
  `reappeared` with a NULL bound, never `first_seen`.
- **Verification split.** The scripted gate matrix
  (`assetstest/changematrix`: lifecycle, zero diff, empty and failed first
  publish, reactivation IDs, gap recovery, after-gap-end pairing,
  falsified counts, pre-live key removal, network ID collision) runs every
  unit of all three providers through the real engine, fence,
  `PublishSnapshot`, observer and `Publish*` functions. AWS reaches it
  through the production `Provider.Fetch` over a scripted client-side
  fetcher; Aliyun and GCP have no injectable fetcher, so a fixture
  Provider (`aliyuntest`, `gcptest`) replaces their Plan and Fetch there.
  Their production SDK-backed Fetch is covered by `TestChangesSDKRecording`
  in each provider package, through the HTTP transport fixtures with
  recording on, for every unit: empty baseline, populated, changed
  (governed-field updates and selected replacements: Aliyun instance, VPC
  and database, with VSwitches unchanged; GCP network, subnet, database
  and instance; the Aliyun security-group and GCP firewall renames are
  rename-only controls that record nothing), an empty round that removes
  every table's rows, and a populated round again, asserting
  each run's kinds, `before`/`after` projections, changed fields,
  `previous_observed_at`, run and round IDs, and `items_seen` and
  `items_softdeleted` against the unit's rows. Interval, gap, clock,
  cascade and fault-injection cases (gap recovery and pairing bounds,
  falsified counts, insert failures, settlement expiry, cascades) live only
  in the scripted matrix and the `changes`, `sync` and `account` dbtests;
  they are not repeated at the SDK level.
- **Read rule**: a change row is readable exactly when its asset row is
  readable through the family detail with `include_deleted=true`, that is
  when `query.Find<Family>(g, provider:family:asset_row_id, true)` would
  succeed. That means a live account join, `Grants.Predicate(family)` on
  the **current** asset row (`network` covers `vpc`/`subnet`), and
  soft-deleted assets only for whole-account readers. Visibility therefore
  follows the asset as it is now: a caller who can read an asset today
  also sees its earlier changes, including those from before a tag or name
  made it readable, and loses them when the row leaves the scope. The zero
  value denies, deleted accounts are hidden for everyone (`System()`
  included), and `System()` is for background work only.
- **History coverage** is reported as separate facts, never as one
  "history since" date, and none of them promises uninterrupted entries:
  1. *Deployment date*: the release containing 00028; its release record
     states the date per environment. Nothing before it exists.
  2. *Per-unit coverage start*: `change_baseline_at` (with
     `change_baseline_run_id`), set only by a successful enabled sweep:
     the unit's first, or the first after a reset to NULL (an enabled
     region removal resets the removed regions' units, a disabled cascade
     every affected unit; a recovery publish sets it only while it is
     NULL). That sweep may itself emit no rows. Older rows of
     the same unit can exist: rows from before a reset, and cascade exits
     written while the baseline was NULL.
  3. *Gap fields*, which are independent: `change_gap_started_at` is the
     start of the currently open gap (first disabled publish or disabled
     cascade; it stays set after re-enablement until that unit's next
     successful enabled sweep, and indefinitely for a unit of a deleted
     account); `change_gap_ended_at` is the end of the last completed gap
     (the recovery's `SweepAt` or a later retained exit, see the clock
     rule). Recovery clears the start, so the start of a completed gap is
     not kept; when both are set, the end belongs to an earlier gap than
     the open start. No closed gap interval can be reconstructed from the
     unit row, and only the latest end is kept.
  4. *Retention*: for `change_retention_days` R > 0 the nominal horizon is
     `clock_timestamp() − R days` on `recorded_at`, applied by the daily
     job only, so rows a little older than the horizon remain until the
     next completed prune. The horizon is not the actual retained history:
     that starts at the oldest retained row and can be much later
     (deployment, resets, gaps, units without changes). R = 0 disables
     pruning: there is no cutoff and rows are kept indefinitely.

  Disabled publishes record nothing, but a gap window is not empty: an
  enabled cascade may record exits while the unit's gap is still open,
  and the recovery publish records `updated`, `missing_sweep`
  and `reappeared` (NULL bound) at its own `SweepAt`. `first_seen` is
  written only by enabled publishes after the coverage start that are
  neither baseline nor recovery publishes, so entries are at most complete
  between the later of the coverage start and the last completed gap end
  and the open gap start, if any. Earlier resets and gaps are not visible
  on the unit row at all.

### Reads

Package `internal/modules/assets/history` (`dto.go` → `repo.go` /
`timeline.go` → `service.go` → `handler.go`) serves the reads. Every
route is under `/api/v1/assets`, behind `scope.Middleware`, in a nested
`Group("", RequirePermission(assets:resource:read))`, and returns the
envelope. No read writes an audit row, and there are no new error codes.

- **Routes.** `GET /assets/changes` is the change list.
  `GET /assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/changes`
  are the five asset timelines; the subnet timeline is mounted by
  `history`, beside the standalone subnet routes.
- **One snapshot.** Each request runs in one read-only `REPEATABLE READ`
  transaction (`db.SnapshotTx`, shared with sync runs). Its first
  statement captures `as_of = clock_timestamp()`, then `SET LOCAL jit =
  off`. The window, page, probe, facts and coverage all read that snapshot,
  and `as_of` is returned.
- **Presence-aware parameters.** `ListQuery` and `TimelineQuery` bind every
  field as `*string`. An absent parameter takes its default; an explicit
  empty value, `account_id=0`, `size=0`, a negative or overflowing number
  or any malformed value is `40002` (`common.validation`), never "absent".
  The client therefore omits empty parameters. Parameters are parsed before
  the transaction opens; the window is completed inside it, at `as_of`.
- **List parameters.** `since`/`until` are RFC 3339, normalized to UTC and
  truncated to microseconds. A missing `until` is `as_of`; a missing
  `since` is the effective `until − 7 days`. The window must satisfy
  `since < until`, `until − since ≤ 31 days` and `until ≤ as_of + 5 min`,
  and is inclusive at both ends; the response echoes it as `window`.
  `provider` is `aws|aliyun|gcp`; `account_id` is 1..MaxInt64; `family` is
  `instance|vpc|subnet|firewall|database`; `kind` is a comma list of the six
  kinds, deduplicated and put in canonical order (unknown or empty elements
  are `40002`); `source` is `sync|scope_change|account_delete`. The values
  `account_deleted` and `account_delete` are accepted but never match,
  because deletion rows are hidden with their account. `region` matches
  exactly and `region=global` matches `''`. `field` requires `family`, must
  be one of `changes.Fields(family)` and matches only `kind = 'updated' AND
  changed_fields @> ARRAY[field]`. `size` is 1..100 (default 50 for the
  list, 20 for a timeline).
- **Keyset.** Display order is `observed_at DESC, id DESC`. `cursor` is
  unpadded base64url of `"<unix micros>.<id>"` (micros within 0001-01-01 ..
  9999-12-31 UTC, id 1..MaxInt64); `direction` is `older` (default) or
  `newer`. `older` seeks `(observed_at, id) < cursor` descending; `newer`
  seeks `> cursor` ascending and reverses the rows; both fetch `size + 1`.
  The first page (no cursor) always seeks older from the newest row, even
  with `direction=newer`, and its `newer_cursor` is null. A cursor page also
  runs one fully scoped and filtered `LIMIT 1` probe in the other direction
  from the displayed boundary (from the request cursor when the page is
  empty). `older_cursor` is the last displayed tuple and `newer_cursor` the
  first, each set only when a readable row exists beyond it inside the
  window; an empty cursor page hands the request cursor back for a set flag,
  so the UI can always step back. A cursor outside `[since, until]` returns
  an empty page with null cursors and runs no data statement; a pruned
  cursor tuple inside the window is still a valid seek point. There is no
  total (D5).
- **Read rule as implemented (list).** Each public family contributes one
  branch, `query.ScopedFamilyRelation(g, family, provider)`, the same
  scoped relation as the family lists and details; a family whose
  predicate is `FALSE`, or that the `family` or `provider` filter excludes,
  builds no branch. Candidate accounts are the live accounts that any read
  grant covers (`Grants.ReadAccountPredicate`), intersected with
  `account_id`. Zero grants, or grants that leave no branch or no account,
  return an empty page without any data statement: only the clock,
  `SET LOCAL` and the Goose read of the facts run.
- **Filters before limits.** `provider`, `account_id`, `family` and every
  other client filter apply **before** the per-account limits. The page
  and its probe share one relation: per candidate account, a `LATERAL`
  keyset over `idx_assets_changes_account` (window, filters and seek on the
  change row), in which each change row probes its current asset row in
  the branch relation through a `LATERAL … LIMIT 1` on account, provider
  and row ID; each branch stops after `size + 1` readable rows, the branches
  are merged and cut per account, then merged across accounts on
  `(observed_at, id)` and cut to `size + 1`. Provider and row ID identify
  at most one row, so the probe is the read rule itself; the plain join it
  replaced was measured too slow ([measurements](#phase-2-pr-1-measurements)).
- **Timeline resolution.** The asset is resolved on the same transaction
  exactly as the family detail with `include_deleted=true`
  (`query.Find<Family>`; subnets through `FindSubnet`, which is the
  standalone subnet detail). Canonical keys and positive numeric AWS keys
  are accepted. A malformed or wrong-family key keeps the typed `40002` of
  `resource.ParseAssetKey` and `query`. A valid key that is hidden and a
  valid key that does not exist return the same `40401`
  (`common.not_found`) envelope on all five timelines, VPC included; the
  VPC detail itself keeps `43009`. Every timeline statement is then bound
  to the resolved account, provider, family and row ID
  (`idx_assets_changes_asset`); a denied caller runs no data statement.
  `earliest_retained_at` is the oldest retained `observed_at` of the asset
  (one index probe) and is returned for every resolved asset.
- **Items.** `name`, `asset_deleted` and `cloud_account_name` come from the
  current asset and account rows; every other field comes from the change
  row. `changed_fields` is never null; `before`/`after` are JSON or null.
  `triggered_by_user_id` and `scope_revision` are never returned. All
  instants are UTC with six fractional digits.
- **The `sync`/`coverage` gate.** The handler resolves the caller's codes
  once per request from the shared permission cache (a failed lookup
  counts as neither code and is logged at warn level without its error
  text). The unit-facts test passes when the caller holds both
  `assets:sync:read` and `assets:resource:read` and one single grant reads
  the row's account whole (`g.WholeAccountRead`); for the legacy units of
  PR 1 that is the whole test. `sync {trigger, run_id, round_id}` is set
  only on `source = 'sync'` rows with a complete run reference that pass
  it; otherwise it is null. A timeline's `coverage` is read only for
  callers who pass it for the asset's account; otherwise it is null and no
  `assets_sync_units` statement runs. The unit is
  `unitspec.UnitFor(provider, table, region, zone)` of the current asset
  row (regional units carry the canonical empty zone); a unit without a
  row is `unit_known: false` with null facts, and `baseline_at`,
  `baseline_run_id`, `gap_open_since` and `previous_gap_ended_at` map
  `change_baseline_at`, `change_baseline_run_id`, `change_gap_started_at`
  and `change_gap_ended_at`. An asset whose unit cannot be derived fails the
  request with a generic database error; the cause is logged, never
  returned. `run_id` and `round_id` may name a purged run (they carry no
  foreign key); the UI's focused run link then reports the run as not
  available.
- **`HistoryFacts`** (`history` on both responses) reveal no row and take no
  grant. `schema_installed_on` is the `YYYY-MM-DD` date of the newest
  `is_applied` `goose_db_version` row with `version_id = 28`, formatted
  without timezone conversion (Goose stores a timezone-free timestamp in the
  migrating session's zone), or null when there is no such row.
  `recording_enabled` is `assets.change_records_enabled` and
  `retention_days` is `assets.change_retention_days`, both the current
  configuration; `retention_horizon` is `as_of − retention_days`, or null
  when retention is 0. Turning recording off opens no gap by itself.
- **UI.** The Inventory **Changes** section (`/assets/inventory/changes`)
  renders the list with the configuration facts above it; each asset
  detail has a **History** tab (`?tab=history`) with the timeline, its
  facts and coverage lines, and replace-style Older/Newer paging. Run links
  open Sync Runs focused on the run (`focus_run`, see [Data
  scope](#data-scope)). URL state is in [workspace
  state](../workspace-tabs.md).

## Query measurements

Recorded on 2026-12-25 for Phase 1A with the opt-in harness
`tests/explain` (`-tags dbtest`, runs only with `OPTIMUS_EXPLAIN=1`; writes
the full plans to `OPTIMUS_EXPLAIN_OUT`, replaying the repository's
`SET LOCAL` settings): PostgreSQL `17-alpine` with default settings
(`work_mem` 4 MB, JIT enabled) in dockertest on a 4 CPU / 6 GiB Colima VM,
`scope.System()`, all data in shared buffers. Seed: 20 AWS accounts × 5
regions; `aws_instances` with N rows; about N `assets_sync_runs` (400 units
plus planning, one run every 15 minutes). Run outcomes are staggered by unit
and cycle (1 in 17 failed, 1 in 5 empty), so the newest attempts give 301
`ok`, 75 `empty` and 24 `failed` units at both sizes (no `running` or
`interrupted`). The harness asserts each read's total and page occupancy
before timing it. Times are the repository call over 30 runs (count and
page together).

| Read (total, page) | N = 5,000 p50 / p95 | N = 50,000 p50 / p95 | Plan at 50,000 |
| --- | --- | --- | --- |
| Health, all accounts, page 1 (400, 20) | 30 / 34 ms | 429 / 451 ms | seq scan of the current-revision runs, `DISTINCT ON` sorts spill to temp (count 157 ms, page 294 ms) |
| Health, one account (20, 20) | 4 / 5 ms | 23 / 26 ms | bitmap scan on `idx_assets_sync_runs_account_type` |
| Health, `state=failed` (24, 20) | 30 / 31 ms | 437 / 446 ms | as all accounts; the state filter applies after the per-unit sorts |
| Search instance, text (1 / 11, ≤ 10) | 31 / 32 ms | 268 / 276 ms | seq scan of all rows; count 138 ms, page 140 ms |
| Search instance, IP (1, 1) | 103 / 106 ms | 989 ms / 1.01 s | seq scan plus per-row address derivation (count 547 ms, page 544 ms); no JIT |
| Search instance, `k=v` (50 / 500, 10) | 5 / 6 ms | 4 / 6 ms | bitmap scan on the tags GIN index |

Search runs `SET LOCAL jit = off` in its read transaction. With the same
seed and settings but JIT left on, IP search took 1.17 / 1.22 s (5,000) and
2.11 / 3.32 s (50,000): the derived address expressions push the estimated
cost past the JIT thresholds, and compilation (about 0.4–0.6 s per
statement) dominated. Text and `k=v` search were unchanged by JIT. The page
statement selects only the result columns, so the derived `addresses` and
`cidrs` arrays are no longer built for every row; text search at 50,000
rows took 578 / 647 ms in the first recording, which still selected every
column. Health plans never reach the JIT thresholds, so health keeps the
default. The planning array is a separate scan of about 2,380 planning runs
(7 ms at 50,000). Findings for 1B, deliberately not acted on in 1A (no
index migration):

- Health cost grows with retained runs per unit. The candidate index is
  `assets_sync_runs(cloud_account_id, scope_revision, resource_type,
  location_type, location, started_at DESC)`, which would let `DISTINCT ON`
  read each unit's newest rows instead of sorting every current-revision run.
  Measured in Phase 1B and rejected (below).
- IP search still derives every row's addresses to evaluate the predicate;
  an address index (or a stored, indexed address array) is the next step
  once inventories reach tens of thousands of rows per family.
- Text search scans every row of the family; a narrower relation for the
  predicate (or trigram indexes) would be the next step at the same scale.

### Phase 1B PR 1 measurements

Recorded on 2026-12-25 with the opt-in harness `tests/perf` (`-tags
dbtest`, runs only with `OPTIMUS_PERF=1`; Markdown results and full
`EXPLAIN (ANALYZE, BUFFERS)` plans go to `OPTIMUS_PERF_OUT`), same
environment as above (PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima,
warm buffers, `scope.System()`, 30 iterations, p50 the upper median (the
16th of 30 sorted samples) and p95 the nearest rank (the 29th), client
time through dockertest's port forward). The project gate runs it with
`-race`; the numbers below are from the separate instrumentation-free run
(`go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -v`), which is also
the only run that enforces the < 1 ms write-overhead budget, on p50
(planning insert, child insert, settlement); p95 is reported only, because
the p95 tails on the local Colima host track the database round-trip time.
`-race` runs are report-only. Each seed load is vacuumed, analysed and
checkpointed before timing. The fast `state` read relies on index-only scans
of the rounds index, so heavy autovacuum lag on `assets_sync_runs` (stale
visibility map) can slow it; normal autovacuum suffices.

**Rounds and storage model:** 20 accounts × 5 regions × 4 AWS types (20
units per round), a round every 15 minutes for 90 days: 172,800 heads and
3,390,735 children (planning failures have no children; ids interleave a head
with its children as admission does). About 2 rounds in 5 are partial.

- `assets_sync_runs`: heap 855 MiB, TOAST 0, indexes 690 MiB (with the
  final counts and the covering rounds index; 847 / 675 MiB before).
  `planned_units` (`sum(pg_column_size)`) is 150 MiB (157 MB, 910 B per
  planned head), under the 200 MB threshold at 20 units per round. The
  25-unit edge-era plan exceeds it, so 00030 moves plans to
  `assets_sync_plans` ([Phase 2 PR 4 measurements](#phase-2-pr-4-measurements)).

| Read (total, page) | p50 / p95 | Budget |
| --- | --- | --- |
| `GET /sync-rounds` (172,800, 20) | 29 / 33 ms | ≤ 100 ms |
| `GET /sync-rounds?latest=true` (20, 20) | 3 / 7 ms | ≤ 100 ms |
| `GET /sync-rounds?state=partial` (65,195, 20) | 71 / 77 ms | ≤ 100 ms |
| `GET /sync-rounds?latest=true&state=complete` (10, 10) | 3 / 7 ms | ≤ 100 ms |
| `GET /sync-rounds/summary` (20 accounts) | 3 / 5 ms | ≤ 100 ms |

Re-measured after the latest head became an explicit `COALESCE(newest round
head, newest legacy head)` lookup (two index probes and one primary-key read
per account) instead of `UNION ALL … LIMIT 1`; the latest reads did not
change measurably.

The first recording (heads selected by `DISTINCT ON` over every head, a
count needing heap visits, JIT on) gave 1.5 s / 0.73 s / 18 s / 1.0 s / 0.55 s.
Changes kept: `latest` probes the rounds index per account (newest round
head, else newest legacy head; same admission order); the rounds index is
`(cloud_account_id, id DESC) INCLUDE (…) WHERE resource_type =
'planning' AND parent_run_id IS NULL` (first with `status` only), so the
count is an index-only scan; rounds reads run with `SET LOCAL jit =
off` (the latest probe's estimated cost passed the JIT thresholds and
compilation took about 40 ms per statement). The state filter over the
whole retained history derived every head (3.4 M child lookups) and took
15.1 / 19.9 s; it now meets the budget through **final counts stored at
closure** (`final_*` on the head, see the rounds read above): 3.1 s with the
stored counts alone (a misestimated merge join still scanned every child),
0.42 s once the child aggregation became a per-head LATERAL gated off for
stored heads with the plan re-read by id, 0.13 s with the rounds index
covering the state's columns (`INCLUDE (status, error_code, round_version,
started_at, expires_at, closed_at, final_planned, final_succeeded)`, index
only, 25 MiB instead of 12 MiB) and stored and live heads split into two
branches of one relation, and 70 / 78 ms after three further changes: the
state scan restricts heads by `cloud_account_id = ANY (ARRAY(SELECT id FROM
acc))` instead of a join (the state predicate's tiny estimate planned a
nested loop rescanning 700 k rows), the live branch reads the new partial
`idx_assets_sync_runs_live_heads ON (cloud_account_id, id DESC) WHERE
resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS
NULL` (heads without stored counts; 12 ms of filtering otherwise; made
covering in 00030, see [Clean rounds reads](#clean-rounds-reads-pr-4)), and the
page's ids and total come from one statement (window count). The fixture
stores the counts a closure would and checks them against the children; a
dbtest asserts stored-path = live-path reads for every head shape and state
filter.

**Write path** on the rounds dataset (final 00027; client time, one
statement round trip through the port forward is 0.33 ms p50):

| Step | p50 / p95 | Budget |
| --- | --- | --- |
| planning insert | 0.73 / 0.89 ms | p50 < 1 ms (p95 recorded) |
| child insert (admission guard) | 0.62 / 0.93 ms | p50 < 1 ms (p95 recorded) |
| settlement (guarded unit success, in the transaction) | 0.76 / 1.14 ms | p50 < 1 ms (p95 recorded) |
| closure (plan target, not a spec budget; stores the final counts) | 2.04 / 3.04 ms | < 1 ms target |
| fenced empty publish (lock, fence, verify, advance, settle, commit) | 3.69 / 4.77 ms | reference |

The acceptance metric (spec budget, amended 2026-12-25) is write overhead
p50 < 1 ms, enforced in instrumentation-free runs; p95 is recorded, not
enforced, because local Colima p95 tracks the database round-trip time
(`SELECT 1` p95 up to 1.2 ms on the same host). **Re-measure p95 on a
representative host before release.** Every p50 is within the budget and is
two to four transport round trips. Settlement now issues
the guarded update right after the row lock and reads expiry again only to
classify a refusal (expiry first), two statements instead of three (1.07 ms
→ 0.8 ms p50 in the first comparison).

**Reaper and prune** (rounds dataset):

- Reaper probe with nothing to reap: 3 / 6 ms (was 1.4 s / 2.2 s: pass 2
  scanned every row in id order). Kept: `idx_assets_sync_runs_open_heads
  ON assets_sync_runs(id) WHERE resource_type = 'planning' AND planned_units
  IS NOT NULL AND closed_at IS NULL`. Pass 1 uses the running index.
- One 500-row batch, pass 1: about 14 ms; pass 2: about 39 ms, which
  includes storing the final counts of the 500 heads it closes (batch
  duration net of the probe, which is the batch transaction's lock hold).
- Prune with 500 eligible roots (10,220 rows), including the latest-head
  guard (a newer non-skipped round head must exist; an index-only probe of
  the rounds index per candidate): 1.8 / 2.2 s per call; the rounds batch
  statement alone (its lock hold) 0.49 s; a call with nothing eligible
  0.78 / 0.83 s (first recording without the guard: 2.0 / 2.2 s, 0.64 s and
  1.45 / 1.58 s, with the rounds branch about 0.56 s of heap visits over the
  heads and the legacy branch a 0.55 s sequential scan). The rounds branch repeats
  the cutoff on `h.started_at` (implied by the `GREATEST` condition), which
  stops the per-head child subquery for recent heads (4.7 s → 0.56 s). Prune
  runs once a day; no prune index.

**Health index decision** (the 1A model above at 5,000 / 50,000 rows;
"Health, all accounts", count and page statements): (a) current query
28 / 31 ms and 418 / 430 ms (temp spill at 50,000); (b) the candidate index
`(cloud_account_id, scope_revision, resource_type, location_type, location,
started_at DESC, id DESC) WHERE status <> 'skipped' AND resource_type <>
'planning'` with `cur AS NOT MATERIALIZED`: 23 / 25 ms and 251 / 276 ms
(−36 % p95 at 50,000) but the success branch still sorts to temp (external
merge, 3.6 MB) because `DISTINCT ON` cannot skip within an index; settlement
with the index was 1.08 ms p95. The gate (≥ 30 % and no spill and inserts
< 1 ms) fails: **no health index, no query rewrite**.

**Publish baseline** for PR 2 (fenced, nil observer; one AWS unit with N
live rows plus N tombstones, restored outside the timing; contender `UPDATE
cloud_accounts` started from inside the publisher, i.e. after the account
lock; heap high-water sampled every 1 ms; WAL from the insert LSN, because
`pg_stat_wal` is flushed late by backends):

| Scenario | N | tx p50 / p95 | lock wait p95 | heap high-water | allocations | WAL |
| --- | --- | --- | --- | --- | --- | --- |
| instance zero-change | 1,000 | 43 / 47 ms | 45 ms | 5.4 MiB | 7.7 MiB | 1.0 MiB |
| instance mass-change | 1,000 | 48 / 74 ms | 72 ms | 6.3 MiB | 7.9 MiB | 1.2 MiB |
| network zero-change | 1,000 | 40 / 43 ms | 41 ms | 3.9 MiB | 5.3 MiB | 0.7 MiB |
| network churn | 1,000 | 42 / 57 ms | 54 ms | 3.9 MiB | 5.3 MiB | 0.7 MiB |
| instance zero-change | 5,000 | 193 / 228 ms | 226 ms | 11.2 MiB | 38.5 MiB | 5.0 MiB |
| instance mass-change | 5,000 | 202 / 242 ms | 238 ms | 12.2 MiB | 40.4 MiB | 5.8 MiB |
| network zero-change | 5,000 | 155 / 189 ms | 187 ms | 10.0 MiB | 28.3 MiB | 3.3 MiB |
| network churn | 5,000 | 160 / 190 ms | 186 ms | 9.7 MiB | 28.3 MiB | 3.6 MiB |
| instance zero-change | 50,000 | 1.77 / 1.85 s | 1.85 s | 60.1 MiB | 387 MiB | 50.5 MiB |
| instance mass-change | 50,000 | 1.99 / 2.16 s | 2.16 s | 66.1 MiB | 406 MiB | 58.8 MiB |
| network zero-change | 50,000 | 1.51 / 1.59 s | 1.59 s | 48.6 MiB | 284 MiB | 33.4 MiB |
| network churn | 50,000 | 1.53 / 1.93 s | 1.93 s | 48.6 MiB | 284 MiB | 35.8 MiB |

Mass change: every live row flips status, 10 % change address, 10 % are
missing, 10 % are new and 5 % of tombstones reactivate; network churn: 10 %
missing and 10 % new (VPC:subnet 1:4). The contender waits for the rest of
the transaction, always within transaction p95 + 100 ms and under 2 s at
5,000. With `-race` the 50,000-row transactions take about twice as long.

### Phase 1B PR 2 measurements

Recorded on 2026-12-29 with `tests/perf` (`TestPerfChangesPublish`,
`TestPerfChangesCascade`, `TestPerfChangesVolume`), same host and settings
as PR 1 (PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima on an
otherwise idle VM, warm buffers, 30 iterations per variant, p50 the upper
median (the 16th of 30 sorted samples) and p95 the nearest rank (the 29th),
client time through dockertest's port forward). The numbers below
are from the **instrumentation-free run** (`OPTIMUS_PERF=1 go test -tags
dbtest -count=1 -timeout 3h ./tests/perf/ -run 'TestPerfChanges' -v`, all
three `--- PASS`), which decides every timing budget; the `-race` project
gate run reports timing breaches without failing and enforces the heap and
change-count checks. Before every sample, outside the timing, assets,
tombstones, the unit row (`change_baseline_*`, `change_gap_*`, fence) and
`assets_changes` are restored for both variants; off and on samples are
interleaved. **Off** is the PR 1 publish path (no change observer); **on**
wraps the production `NewChangeObserver` with recording enabled. Both start
the contender `UPDATE cloud_accounts` from the same post-lock hook (after the
scope lock and fence check, before any pre-read). Change counts by kind are
asserted outside the timing for every sample (for example mass change at N:
`updated` 0.9 N, `first_seen` 0.1 N, `missing_sweep` 0.1 N, `reappeared`
0.05 N; baseline: none, baseline established only when on). Heap is the
1 ms high-water maximum over the samples; allocations, WAL and the bytes added
to `assets_changes` are p50.

**Publish, off → on** (tx p50 / p95; lock wait p95 of the on variant):

| Scenario | N | off tx | on tx | on − off p95 | lock wait p95 (on) | heap off → on | allocations off → on | WAL off → on | change rows (heap + index) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| instance zero-change | 1,000 | 50 / 69 ms | 58 / 85 ms | +16 ms | 83 ms | 5.4 → 7.4 MiB | 7.7 → 11.1 MiB | 1.0 → 1.0 MiB | 0 |
| instance mass-change | 1,000 | 53 / 79 ms | 114 / 147 ms | +68 ms | 145 ms | 6.7 → 9.5 MiB | 8.0 → 24.4 MiB | 1.2 → 1.8 MiB | 1,150 (0.3 + 0.2 MiB) |
| network zero-change | 1,000 | 46 / 71 ms | 54 / 100 ms | +29 ms | 80 ms | 3.8 → 4.4 MiB | 5.4 → 6.8 MiB | 0.7 → 0.7 MiB | 0 |
| network churn | 1,000 | 47 / 74 ms | 64 / 91 ms | +17 ms | 89 ms | 3.8 → 5.0 MiB | 5.3 → 8.2 MiB | 0.7 → 0.8 MiB | 200 |
| instance baseline | 1,000 | 49 / 76 ms | 55 / 69 ms | −7 ms | 66 ms | 6.3 → 7.5 MiB | 7.5 → 9.2 MiB | 0.9 → 0.9 MiB | 0 |
| network baseline | 1,000 | 43 / 60 ms | 49 / 62 ms | +2 ms | 59 ms | 3.6 → 3.9 MiB | 5.4 → 5.7 MiB | 0.5 → 0.5 MiB | 0 |
| instance zero-change | 5,000 | 195 / 273 ms | 221 / 328 ms | +55 ms | 325 ms | 12.9 → 18.4 MiB | 38.7 → 54.5 MiB | 5.0 → 5.0 MiB | 0 |
| instance mass-change | 5,000 | 210 / 252 ms | 419 / 562 ms | +309 ms | 559 ms | 14.6 → 22.6 MiB | 40.5 → 124 MiB | 5.8 → 9.0 MiB | 5,750 (1.5 + 0.8 MiB) |
| network zero-change | 5,000 | 171 / 213 ms | 183 / 204 ms | −9 ms | 201 ms | 12.7 → 14.5 MiB | 28.2 → 33.7 MiB | 3.3 → 3.3 MiB | 0 |
| network churn | 5,000 | 167 / 192 ms | 209 / 261 ms | +69 ms | 257 ms | 13.5 → 15.2 MiB | 28.5 → 43.2 MiB | 3.6 → 4.1 MiB | 1,000 (0.2 + 0.2 MiB) |
| instance baseline | 5,000 | 208 / 245 ms | 219 / 330 ms | +85 ms | 326 ms | 16.1 → 15.5 MiB | 38.4 → 45.2 MiB | 4.4 → 4.4 MiB | 0 |
| network baseline | 5,000 | 172 / 234 ms | 190 / 302 ms | +68 ms | 299 ms | 13.5 → 13.5 MiB | 27.9 → 30.3 MiB | 2.7 → 2.7 MiB | 0 |
| instance zero-change | 50,000 | 1.85 / 2.10 s | 2.06 / 2.35 s | +256 ms (+12 %) | 2.35 s | 63.5 → 119.7 MiB | 387 → 542 MiB | 50.5 → 53.8 MiB | 0 |
| instance mass-change | 50,000 | 2.02 / 2.22 s | 3.84 / 4.06 s | +1.83 s | 4.05 s | 71.3 → 130.9 MiB | 406 → 1,263 MiB | 58.8 → 91.2 MiB | 57,500 (15.4 + 8.2 MiB) |
| network zero-change | 50,000 | 1.59 / 2.03 s | 1.74 / 2.15 s | +118 ms (+6 %) | 2.14 s | 54.1 → 72.5 MiB | 283 → 337 MiB | 33.4 → 33.4 MiB | 0 |
| network churn | 50,000 | 1.57 / 1.73 s | 1.86 / 2.03 s | +295 ms | 2.02 s | 54.8 → 73.3 MiB | 283 → 433 MiB | 35.8 → 41.1 MiB | 10,000 (2.0 + 1.9 MiB) |
| instance baseline | 50,000 | 1.88 / 2.07 s | 1.99 / 2.16 s | +98 ms | 2.16 s | 67.6 → 67.6 MiB | 386 → 451 MiB | 43.9 → 43.9 MiB | 0 |
| network baseline | 50,000 | 1.28 / 1.57 s | 1.31 / 1.57 s | −9 ms | 1.56 s | 55.1 → 55.6 MiB | 283 → 301 MiB | 26.9 → 26.9 MiB | 0 |

The off column reproduces the PR 1 baseline within run-to-run variation
(instance zero-change 50k p95 1.85 s then, 2.10 s now); the two runs do
not isolate what moving the contender to the post-lock hook does to
transaction time. TOAST stays empty in every scenario.

**Cascades** (one region; N live rows: 40 % instances, 10 % VPCs, 40 %
subnets, 10 % security groups, plus N untouched tombstones; each in a
service-equivalent transaction that takes the account row lock first, then
the contender, `UPDATE … RETURNING` and the recorder; off is the disabled
recorder, which returns before building any change row and in production
also opens the affected units' gaps (a few unit-row updates, negligible)
but here finds no unit rows, because the harness seeds none; every sample
asserts N exits on, none off, and every tombstone untouched; re-measured
on the same host after the disabled path stopped building rows,
`-run 'TestPerfChangesCascade'`, `--- PASS`):

| Cascade | N | off tx | on tx | lock wait p95 (on) | heap off → on | allocations off → on | WAL off → on | change rows (heap + index) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| region removal | 1,000 | 24 / 48 ms | 69 / 95 ms | 95 ms | 0.3 → 6.7 MiB | 0.3 → 9.1 MiB | 0.7 → 1.2 MiB | 1,000 (0.2 + 0.2 MiB) |
| account deletion | 1,000 | 24 / 43 ms | 60 / 72 ms | 72 ms | 0.3 → 6.5 MiB | 0.3 → 9.1 MiB | 0.7 → 1.2 MiB | 1,000 (0.2 + 0.2 MiB) |
| region removal | 5,000 | 83 / 107 ms | 236 / 317 ms | 316 ms | 2.3 → 14.2 MiB | 2.3 → 46.5 MiB | 3.7 → 6.3 MiB | 5,000 (1.0 + 0.9 MiB) |
| account deletion | 5,000 | 86 / 107 ms | 206 / 262 ms | 260 ms | 2.3 → 14.3 MiB | 2.3 → 46.5 MiB | 3.7 → 6.3 MiB | 5,000 (1.0 + 0.9 MiB) |
| region removal | 50,000 | 0.70 / 0.82 s | 2.10 / 2.49 s | 2.49 s | 16.6 → 56.2 MiB | 29 → 470 MiB | 37.6 → 63.1 MiB | 50,000 (9.7 + 8.2 MiB) |
| account deletion | 50,000 | 0.69 / 0.79 s | 1.75 / 1.86 s | 1.86 s | 16.6 → 57.5 MiB | 29 → 470 MiB | 37.6 → 63.2 MiB | 50,000 (10.0 + 8.2 MiB) |

**Recovery publish** (`TestPerfChangesRecovery`, same settings: one AWS
instance unit with N live rows, N tombstones and an update-heavy history of
13 change rows per live/tombstone pair, zero-change publishes; off is the PR
1 path, steady records with no gap, recovery closes an open gap and runs
the gap-end lookup). The first lookup probed the newest exit of every live
and tombstoned row (a LATERAL index walk per row): at 50k it added 579 /
898 ms (p50 / p95) over steady and its EXPLAIN ANALYZE read 422k shared
buffers (3.3 GiB) in 614 ms. Only exits observed after `SweepAt` can raise
the gap end, so the lookup now reads the account's observations after
`SweepAt` (`idx_assets_changes_account`, normally none) and keeps those of
rows in the unit's scope; re-measured:

| N | off tx | steady tx | recovery tx | recovery − steady | lock wait p95 (recovery) | lookup (EXPLAIN ANALYZE) |
| --- | --- | --- | --- | --- | --- | --- |
| 5,000 | 185 / 202 ms | 209 / 245 ms | 216 / 241 ms | +7 / −4 ms | 239 ms | 0.05 ms, 6 buffers |
| 50,000 | 1.82 / 1.92 s | 2.08 / 2.22 s | 2.09 / 2.38 s | +13 / +154 ms | 2.38 s | 0.15 ms, 6 buffers |

Heap and allocations of recovery match steady (116 / 113 MiB high-water,
542 MiB allocations at 50k). The lookup cost grows with the number of
future-dated exits of the account, which only a database clock step
produces.

**Budgets** (instrumentation-free run; all within, so the temp-table
compare fallback was not triggered and capture keeps the in-memory pre-read):

| Budget | Measured |
| --- | --- |
| Zero-change overhead 50k ≤ max(30 % of off p95, 500 ms) | instance +256 ms (limit 629 ms), network +118 ms (limit 608 ms) |
| Mass change 50k p95 ≤ 10 s | 4.06 s |
| Lock wait p95 ≤ tx p95 + 100 ms; ≤ 2 s at 5k | always within tx p95 + 100 ms; 5k maximum 559 ms |
| Heap high-water 50k ≤ 64 MiB above off | publish: instance zero-change +56.2 MiB, mass change +59.6 MiB, network +18.5 MiB, baselines +0.5 MiB; cascades +39.6 / +40.9 MiB (the off path no longer builds rows) |
| Cascade 50k p95 ≤ 10 s | region removal 2.49 s, account deletion 1.86 s |

**`-race` run** (project gate, `-run 'TestPerfChanges|TestPerfPublishBaseline'`,
all `--- PASS`): race and plain timings disagree at 50k instances, so the
plain run decides and both are recorded. Under the race detector instance
zero-change 50k is 3.94 / 4.47 s off and 6.36 / 6.94 s on (+2.47 s p95,
over its 1.34 s limit) and instance mass change 50k is 12.6 / 13.2 s on
(over 10 s), both reported only; network zero-change is +0.73 s (+21 %)
and lock waits stay within tx p95 + 100 ms. Publish heap deltas match the
plain run (instance +48.4 / +45.2 MiB, network +18–19 MiB); the volume
result is identical. The cascades were re-run under `-race` after the
disabled path stopped building rows (`-run 'TestPerfChangesCascade'`,
`--- PASS`, heap enforced): 50k on is 4.96 / 5.08 s (region removal) and
4.63 / 4.78 s (account deletion) against 0.90 / 0.96 s and 0.88 / 0.95 s
off, lock waits within tx p95 + 100 ms, heap high-water +41.0 / +49.5 MiB
above off (limit 64 MiB).

The instance heap margin is the smallest (4–8 MiB under the limit at 50k):
the pre-read holds every live row's projection until the compare. The
max-peak heap varies by about ±10 MiB from run to run (the off peak was
60.1 MiB in PR 1, 63.5 MiB in this plain run and 72.3 MiB under `-race`),
which is larger than that headroom. These are local Colima figures; the
operator re-measures on a representative host before release, and a heap
breach there (or after any growth of the instance projection or the
pre-read) triggers the mandatory temp-table compare fallback, not a relaxed
budget.

**Change volume** (`TestPerfChangesVolume`): 50,000 live rows in each of the
five AWS families, baselines established by a recording publish first, then
one simulated day through real captures: 1,000 instance status changes and
250 address changes on disjoint survivors (each `updated` row carries exactly
one field), 1 % creates and 1 % deletes per family on distinct rows. The day
produced exactly the model's 6,250 rows (1,250 `updated`, 2,500 `first_seen`,
2,500 `missing_sweep`): heap 1.4 MiB, indexes 1.2 MiB, total 2.7 MiB,
447 B/row including indexes. 180-day projection (1,125,000 rows): 480 MiB
linear (0.50 GB); replicating the captured day into 180 chronological days
(timestamps shifted, vacuumed) measured heap 258 MiB, TOAST 0, indexes
196 MiB, total 454 MiB (0.48 GB). The test enforces ≤ 2 GB (decimal) at the
configured default read from the config package (`change_retention_days`,
180), so **the 180-day default stays**. The model is the spec's churn model
and excludes cascade exits (`scope_removed`, `account_deleted`) and
`reappeared` rows; the 0.48 GB projection leaves about 4× headroom for
them, but 2 GB is not a ceiling for every event kind: a mass region removal
adds one row per live asset (about 375 B/row with indexes, from the cascade
table above).

### Phase 2 PR 1 measurements

Recorded on 2026-12-30 with `TestPerfHistory` in `tests/perf`
(`OPTIMUS_PERF=1`, Markdown results and plans to `OPTIMUS_PERF_OUT`; plain
run `-timeout 2h`, `-race` run `-timeout 3h`, separate output directories).
The environment is unchanged: PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB
Colima, warm buffers, 30 iterations, p50 the 16th and p95 the 29th of 30
sorted samples. The timed unit is the client time of the full production
`Service.List` or `Service.Timeline` call: read transaction, facts, asset
resolution and cursor probes. `AssetFactsTx` is timed as the repository call
on an open read transaction. The plain run enforces the budgets, and the
`-race` run reports only.

**History model.** The model has 20 AWS accounts × 5 regions:

- **Assets.** Every AWS family table has 50,000 live rows and 90,000
  soft-deleted rows; the deleted rows are the `missing_sweep` exits.
- **Churn.** There are 1,125,000 churn rows: 180 days × 6,250 rows per day,
  13.824 s apart, each with a sub-millisecond part. Each day has 1,000
  status and 250 address `updated` rows on live instances, 2,500
  `first_seen` rows and 2,500 `missing_sweep` rows.
- **Cascade exits.** 1,000 `scope_removed` exits sit on one account.
- **Conditional data.** Account A1, region R1 instances are tagged
  `env=prod`. The last 31 days hold 1,775 readable `updated` rows for the
  conditional reader, with the per-day totals unchanged.
- **Timeline asset.** A live A1/R1 `env=prod` instance has 500 rows. Its
  unit carries an exact baseline time, run ID and gap end.

The seed is vacuumed, analysed and checkpointed. Before timing, the harness
asserts:

- the live counts, the counts by kind and the per-day totals;
- every list page's occupancy, and the exact IDs of each first page, of
  page 20 and of its newer neighbour, against a plain-SQL oracle of the
  read rule;
- the timeline IDs, plus coverage set or null per scope.

The scopes are:

- `System()`;
- an all-accounts unconditional grant, with both codes and again without
  `assets:sync:read`;
- an A1 instance grant (R1 + `env=prod`) plus an A1 network grant. This
  scope sees coverage null.

| Case (budget) | Scope | Plain p50 / p95 | `-race` p50 / p95 |
| --- | --- | --- | --- |
| 7-day first page, 50 rows (≤ 300 ms) | `System()` | 8.4 / 14.0 ms | 12.8 / 16.5 ms |
| | all accounts, both codes | 7.6 / 10.3 ms | 14.2 / 19.1 ms |
| | all accounts, resource only | 7.8 / 9.9 ms | 13.8 / 20.6 ms |
| | A1 conditional | 5.5 / 8.8 ms | 10.4 / 14.1 ms |
| 31-day `kind=missing_sweep` page 20 (≤ 500 ms) | `System()` | 13.7 / 22.8 ms | 22.7 / 26.7 ms |
| | all accounts, both codes | 14.1 / 16.6 ms | 22.1 / 27.9 ms |
| | all accounts, resource only | 14.0 / 18.9 ms | 21.8 / 25.9 ms |
| 31-day `kind=updated` page 20 (≤ 500 ms) | A1 conditional | 9.5 / 15.6 ms | 20.1 / 24.5 ms |
| `direction=newer` from the page-20 cursor (≤ 500 ms) | `System()` | 13.9 / 21.4 ms | 21.1 / 29.3 ms |
| | all accounts, both codes | 13.6 / 17.3 ms | 22.5 / 33.6 ms |
| | all accounts, resource only | 13.5 / 19.2 ms | 20.3 / 25.0 ms |
| | A1 conditional | 11.2 / 18.2 ms | 20.2 / 26.3 ms |
| Timeline first page, 20 rows of the 500-row asset (≤ 50 ms) | `System()` | 5.9 / 8.4 ms | 8.0 / 10.6 ms |
| | all accounts, both codes | 5.4 / 13.7 ms | 11.6 / 24.9 ms |
| | all accounts, resource only | 4.8 / 6.4 ms | 7.0 / 8.5 ms |
| | A1 conditional | 5.0 / 5.9 ms | 7.5 / 9.3 ms |
| `AssetFactsTx`, sync reader with coverage set (≤ 20 ms) | `System()` | 2.3 / 2.6 ms | 3.3 / 3.9 ms |
| | all accounts, both codes | 2.2 / 2.6 ms | 3.0 / 3.8 ms |
| `AssetFactsTx`, resource-only reader with coverage null and oldest set (≤ 20 ms) | all accounts, resource only | 2.0 / 2.4 ms | 2.4 / 2.8 ms |
| | A1 conditional | 1.9 / 2.5 ms | 3.0 / 5.3 ms |

Every case is within budget in both runs. With its read transaction,
`AssetFactsTx` stays below 7 ms p95 plain.

The denied and empty cases are reported apart and never count as positive
results. Plain p95:

- zero grants, list: 3.4 ms, running only the Goose read;
- zero grants, timeline: 1.7 ms, a 40401 with no data statement;
- 31-day `kind=reappeared` under `System()`: 255 ms. No such rows exist, so
  every account's window is walked to its end.
- the timeline of a live VPC without rows: 10.5 ms.

**Plans.** Each call's statements are captured from GORM's raw, query and
row callbacks, as bound SQL with typed arguments. They are replayed
directly on the connection of a fresh `ReadTx`, which is
`REPEATABLE READ`, read-only and JIT off. On the replay:

- the page IDs match the service result for a cursor with a
  sub-millisecond part;
- every data statement is explained with `EXPLAIN (ANALYZE, BUFFERS)`,
  68 plans per run;
- the timeline page uses `idx_assets_changes_asset` (asserted on the
  plan); the oldest-entry read was observed on the same index, and the
  change-list pages and probes were observed walking
  `idx_assets_changes_account`, in the recorded plans but not asserted.

The first recording breached every whole-reader list budget, at 1.4–2.5 s
p95 and up to 4.2 s for `newer`. The conditional reader was within budget.
Each branch joined the scoped family relation with a plain `JOIN`. The
planner misestimated the join at one row, so it bitmap-scanned every asset
row of the account through the whole heap, sorted them, merge-joined them
with the window's change rows and sorted again.

The fix stays within the bound merge strategy. The branch now probes the
current asset row with `CROSS JOIN LATERAL (… WHERE s.cloud_account_id =
c.cloud_account_id AND s.provider = c.provider AND s.id = c.asset_row_id
LIMIT 1)`. Provider and ID identify at most one row of the relation, so
the read rule is unchanged. Each branch now walks the account index in
keyset order, probes the family's primary key (the provider arms reduce to
one-time filters) and stops after `size + 1` readable rows. The Task 2–4
suites pass unchanged.

### Phase 2 PR 2 measurements

Recorded on 2026-12-31 with `TestPerfOverview` in `tests/perf`
(`OPTIMUS_PERF=1`; plain run `-timeout 3h`, `-race` run `-timeout 4h`,
separate `OPTIMUS_PERF_OUT` directories). The environment is unchanged:
PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima, warm buffers, 30
iterations, p50 the 16th and p95 the 29th of 30 sorted samples. The timed
unit is the client time of the full production `overview.Service.Get` call
under real grants. The plain run enforces the budgets, and the `-race` run
reports only.

**Combined model.** Each N runs on its own database. The model is
`seedHistoryN(N)`, the PR 1 history model with N live rows per AWS family
table, plus `insertRounds` (the 1B rounds model: 172,800 heads and
3,390,735 children) on the same 20 accounts. It is vacuumed, analysed and
checkpointed before timing.

- **Change rows.** They are unchanged at both sizes: 1,126,000 rows, and
  about 6,230 readable rows in the 24 h window for a whole reader.
- **Seed rules derived from N.** The live/deleted boundary, the cascade
  IDs, the concentrated A1/R1 updates and the general update modulus all
  follow N.
- **First sightings.** They keep PR 1's modulus, N + 90,000 − 1, so some
  still point at deleted assets.
- **PR 1 parity.** `seedHistoryN(50,000)` reproduces PR 1:
  `TestPerfHistory` passes with the same oracle counts.
- **Seed checks at both sizes.** Every change row joins a current asset
  row of its account. `updated` rows reference live instances only. The
  A1/R1 concentration holds.

Before timing, each scope asserts its exact values:

- **Whole readers** see 20 read accounts and 5N live rows.
  `sync.summary.accounts` is 20 with both codes. With the resource code
  only, `sync` is null and no item carries `sync`.
- **The A1 conditional reader** sees one read account and N/100
  instances, N/20 VPCs and N/20 subnets, with no other family. `sync` is
  `{0, null}`.
- **Every positive scope:** counts, tag gaps, the 10 newest IDs and
  `by_kind` equal plain-SQL oracles evaluated at that response's window.
- **Tag gaps are all zero in this model.** The PR 1 history model had to
  stay identical, and every seeded row carries tags with `tags_observed_at`
  set, so `unknown` and `untagged` are 0 in every scope and the tag-gap
  oracle compares zeros only. Non-zero tag evidence (observed `{}` rows,
  unobserved rows with stale tags, deleted rows and rows of deleted
  accounts) is covered for correctness by `TestOverviewCountsTagEvidence` in
  `query`, not by the timing model.

| Case (budget) | Scope | Plain p50 / p95 | `-race` p50 / p95 |
| --- | --- | --- | --- |
| `GET /overview`, N = 5,000 (≤ 300 ms) | `System()` | 82.6 / 100.4 ms | 83.5 / 97.2 ms |
| | all accounts, both codes | 77.7 / 80.7 ms | 82.7 / 99.7 ms |
| | all accounts, resource only | 78.6 / 88.6 ms | 79.8 / 92.4 ms |
| | A1 conditional | 13.9 / 20.9 ms | 18.4 / 25.3 ms |
| `GET /overview`, N = 50,000 (≤ 1.5 s, gate) | `System()` | 191.2 / 209.9 ms | 200.4 / 226.8 ms |
| | all accounts, both codes | 176.4 / 197.4 ms | 181.4 / 197.8 ms |
| | all accounts, resource only | 173.7 / 193.6 ms | 175.8 / 184.2 ms |
| | A1 conditional | 18.3 / 25.4 ms | 23.5 / 30.3 ms |

Every case is within budget in both runs. The decision rule
(`DecideOverviewVariant`: any 5k p95 above 300 ms fails the gate, and a
maximum 50k p95 above 1.5 s selects the per-family fallback) gives
**`inline`**: the max 50k p95 is 210 ms. `counts_mode` stays `"inline"` and
the separate variant is not built: the conditional per-family fallback task of
the PR 2 plan was skipped, so there is no `/overview/families/:family` route
and the UI issues one overview request. Zero grants (report only) run only the
Goose read: 2.1 ms (5k) and 2.9 ms (50k) p95.

**Plans.** The PR 1 capture runs with typed variables. Each call's
statement inventory is required exactly before any replay:

- one family scan per in-scope family;
- the account count;
- the round summary, only with both codes;
- the recent page;
- the recent-changes histogram;
- the facts.

Each statement is replayed with its captured variables, including the
original clock, on the connection of a fresh `ReadTx`. Its decoded result
equals the response. It is then timed and explained
(`EXPLAIN (ANALYZE, BUFFERS)`, 36 plans per size).

- **Family scans** dominate the whole readers at 50k. Each one
  sequentially scans the AWS table (live and soft-deleted rows, about
  140,000), hash-joins the 20 accounts and hash-aggregates by provider and
  region. That costs about 26–30 ms replay p50, five times per call.
- **The histogram**, the unlimited per-row `LATERAL` probe grouped by
  kind, is the slowest single statement at 5k. Over the dense 24 h slice
  (about 6,230 readable rows) it costs 17–21 ms replay p50 (p95 ≤ 28 ms)
  at both sizes. It walks `idx_assets_changes_account` per account and
  probes each family's primary key.
- **The recent page** stays at 2–3 ms. The round summary costs about 1 ms.
- **The conditional reader's** family scans stay below 5 ms.

No SQL tuning was needed.

### Phase 2 PR 3 measurements

Recorded on 2026-12-31 with `TestRelatedPerf` and `TestRefsPublishPerf` in
`tests/perf` (`OPTIMUS_PERF=1`, plain run only). The environment is
unchanged: PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima, warm
buffers, 30 iterations after one discarded warm-up, p50 the 16th and p95 the
29th of 30 sorted samples.

**Related model.** 20 AWS accounts × 5 regions with 50,000 live rows in each
AWS family table. Every reference stays inside its row's account and region.

- **I** (an A1/R1 `env=prod` instance) references one VPC, one subnet and
  three security groups.
- **V** (an A1/R1 VPC) holds 1,000 instances, 40 subnets, 60 security groups
  and 270 databases. 30 more databases in A1/R1 have `network_ref` `NULL`,
  so V's `R5.rev` is `partial` with `unknown_candidates = 30`.
- **F** (security group 1, a member of V) exercises `R3.rev` and `R7.rev`
  without GIN indexes.
- **E** is a VPC without members. 5 % of instances (2,500) have
  `firewall_refs` `NULL`.

Before timing, every scope asserts its totals, unknown candidates,
statuses, V's first 20 `R1.rev` members and its drill-down against
plain-SQL oracles (333 instances under the conditional scope), and that
each read runs one statement per group.

| Read (budget) | Scope | I p50 / p95 | V p50 / p95 | F p50 / p95 |
| --- | --- | --- | --- | --- |
| `GET …/related` (≤ 150 ms) | `System()` | 6.0 / 9.2 ms | 8.1 / 11.6 ms | 7.5 / 10.3 ms |
| | all accounts, four families | 5.9 / 11.1 ms | 8.0 / 11.6 ms | 7.7 / 13.3 ms |
| | A1 conditional (instance R1 + `env=prod`; network, firewall, database) | 5.7 / 7.1 ms | 8.0 / 10.8 ms | 10.0 / 12.6 ms |

Every read is within budget, at 13.3 ms p95 at most. The slowest group
statement is V's `R1.rev` at about 1.3–3.3 ms of execution time. The
denied and empty reads, reported apart, take 1.7–5.8 ms p95: a 40401 with
zero grants, a 40401 for an instance-only reader on V, all groups
`out_of_scope`, and E.

**Reverse firewall groups without GIN** (spike, 30 iterations, all-accounts
scope; harness kept outside the tree). In a broad sparse scan, a security
group in an account and region holding 50,000 instances and 50,000
databases but matched by one instance and one database (match density
0.002 %, zero unknown candidates), the related read takes 79.4 ms p95
without GIN, against 38.8 ms with it. The `R3.rev` and `R7.rev` drill-down
lists take 145–310 ms p95 with or without GIN; their time is in the list
page statement. This case measures the candidate scan, not the cost of
counting and sorting a heavily shared group's members.

**Shared-group reverse reads** (`TestRelatedPerf`, reproducible, all-accounts
scope, no GIN; account Z, one region with 50,000 instances and 50,000
databases, 5 % of each with `NULL` `firewall_refs`):

| Security group | Members per family (density) | Unknown per family | p50 / p95 | Verdict |
| --- | --- | --- | --- | --- |
| S, sparse | 1 (0.002 %) | 2,500 | 48.6 / 55.6 ms | within 150 ms (enforced) |
| D, dense | 47,500 (95 %) | 2,500 | 196.9 / 204.2 ms | over 150 ms (report only) |

The dense group exceeds the 150 ms related budget: each reverse group
statement takes about 100 ms to count and order 47,500 members for the
first 20. It is recorded as release-sizing evidence; the budget is not
relaxed. None of these cases is a universal worst case.

**Drill-down lists** (report only, no budget; all accounts, page 1, size
20, from V): instances `R1.rev` (1,000) 189 ms, subnets `R9.rev` (40)
125 ms, firewalls `R8.rev` (60) 137 ms and databases `R5.rev` (270) 173 ms
p95. In every case the page statement takes most of the time.

**Publish overhead.** A pinned PR 2 control publisher in `tests/perf`
(`pr2_control.go`) keeps the exact head-28 insert and conflict-update
columns over a database migrated to head 28. It is compared with the
production publisher on head 29, with populated references. Both arms'
SQL is checked by `DryRun`, the datasets are identical (md5), samples are
interleaved, only `PublishSnapshot` is timed, and every sample emits zero
change rows. The N = 50,000 zero-change gate is
p95(production) − p95(control) ≤ max(40 % of control p95, 100 ms).

| Family | Control p95 (head 28) | Production p95 (head 29) | Delta | Allowed | WAL p50 |
| --- | --- | --- | --- | --- | --- |
| instance | 2,485 ms | 2,692 ms | +207 ms | 994 ms | 51.4 → 60.1 MiB |
| database | 1,835 ms | 2,309 ms | +474 ms | 734 ms | 29.3 → 40.9 MiB |

**Deviation (2026-12-31, pending operator sign-off).** The spec budget was
max(10 % of control p95, 100 ms). The first run, with spec-verbatim CHECKs
(`aap_valid_text_array`) and three `firewall_refs` GIN indexes, breached it
at +2,255 ms (instances) and +3,407 ms (databases). The CHECK function cost
about 2.0 s and 1.7 s per 50,000 rows, and the GIN indexes about 0.5–0.7 s.
None of the tested variants passed the original gate for both families.
In a ten-sample spike (10 interleaved samples per arm, so its p95 is the
sample maximum), writing the populated columns with no CHECK and no 00029
index at all cost +356 ms and +531 ms. The final 30-sample run of the
shipped 00029 passes 10 % for instances (+207 ms against 248 ms) but not
for databases (+474 ms against 184 ms). The shipped 00029 therefore uses
shape-only CHECKs without GIN, and the budget was revised to 40 %. The related budget is unchanged. Because 00029 is
unreleased, the operator can still restore stricter CHECKs or GIN indexes
before the release.

### Phase 2 PR 4 measurements

Recorded on 2026-12-31 with `TestPerfRoundsStorage` in `tests/perf`
(`OPTIMUS_PERF=1`, plain run only). The environment is unchanged:
PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima, warm buffers, each
seed vacuumed, analysed and checkpointed before measuring, 30 iterations,
p50 the 16th and p95 the 29th of 30 sorted samples.

**Rounds storage decision.** The 1B rounds model (20 accounts, a round every
15 minutes for 90 days: 172,800 heads, 3,261 of them failed planning) is
seeded twice: with the 1B plan of 20 units per round (4 AWS types × 5
regions, the reference) and with the edge-era plan of 25 units (one
`network_edge` unit per region added). The fixture database widens the
pre-00030 run CHECK for `network_edge` itself. Before measuring, the seed
checks its population and every read total against a Go oracle
(`expectRounds`).

| Model | Rows (heads / children) | Heap | TOAST | Indexes |
| --- | --- | --- | --- | --- |
| 20 units | 3,563,535 (172,800 / 3,390,735) | 893,313,024 B (851.9 MiB) | 8,192 B | 723,632,128 B (690.1 MiB) |
| 25 units | 4,411,205 (172,800 / 4,238,405) | 1,104,805,888 B (1,053.6 MiB) | 8,192 B | 901,668,864 B (859.9 MiB) |

| Plan storage, `sum(pg_column_size(planned_units))` | 20 units | 25 units |
| --- | --- | --- |
| Variant A: failed planning stores no plan (169,539 planned heads) | 157,332,192 B (928 B per head) | 198,021,552 B (1,168 B per head) |
| Variant B: every head stores the plan (172,800 heads) | — | 201,830,400 B (1,168 B per head) |

Variant B is measured on the 25-unit fixture by giving the failed-planning
heads the same plan inside one transaction that is rolled back. Variant A
is restored exactly afterwards. The threshold is 200,000,000 B (decimal),
and the layout changes only when B is strictly greater. B is 201,830,400 B,
so **the plan moves to the deduplicated `assets_sync_plans` table
(triggered)**. Both variants equal the spec estimates.

The rounds reads (`System()`, all accounts with four families, and a
one-account whole-account reader) were run twice, unchanged. These two
runs and the plan-ID run below are **instrumented history**: every timed
sample also ran a statement-capture logger (SQL interpolation and a locked
append), so their tails may be inflated by an unknown amount; the clean
figures are under [Clean rounds reads](#clean-rounds-reads-pr-4). The slowest
read is `state=partial` on 25 units (79,031 matches). Under the
all-accounts scope, the read gate failed in run 1 (105.2 ms p95, p50
77.2 ms) and passed in run 2 (81.9 ms); the same statement under
`System()` took 85.6 ms p95 in run 1 and 90.7 ms in run 2. Every other
read stayed within 100 ms p95 on both models in both runs. The conditional
reader is denied and gets empty pages in under 1 ms.

**Migration 00030 timing** (`TestPerfMigration00030`, one warm sample per
arm, because a migration runs once per database). Each arm is seeded at
head 29 with the rounds model above plus 1,126,000 change rows
(1,125,000 `sync`, 1,000 `scope_change`), vacuumed, analysed and
checkpointed. The four CHECK-swap statements are first timed alone in a
transaction that is rolled back; the whole Goose transaction (CHECK swaps,
plan table, column, backfill, CHECK and index replacement, plan index) is
then timed once. Run, head, child and change counts and a row checksum
(excluding the plan columns) are unchanged after the migration, the plan
table holds exactly the distinct pre-upgrade plan (one) with
`runs.PlanHash` as its hash, and all 169,539 planned heads reference it
with no inline plan left.

| Arm | Runs (heads / children) | CHECK swaps alone | Whole 00030 transaction | Difference (estimate) |
| --- | --- | --- | --- | --- |
| 25 units (sets the window) | 4,411,205 (172,800 / 4,238,405) | 1,348.93 ms | 13,465.62 ms | ≈ 12.1 s |
| 20 units (1B reference) | 3,563,535 (172,800 / 3,390,735) | 1,100.78 ms | 12,549.44 ms | ≈ 11.4 s |

Re-measured once after 00030 also re-created the covering live-heads index
(the [clean rounds-read fix](#clean-rounds-reads-pr-4); raw results
`tmp/perf/pr4-opt-m30/`): 25 units 1,248.73 ms CHECK swaps alone and
13,631.54 ms whole (≈ 12.4 s difference), 20 units 1,136.02 ms and
11,288.58 ms (≈ 10.2 s). These figures belong to the final 00030 and
supersede the table above (the earlier build) for sizing. One sample per
build cannot establish run-to-run variation, so the extra index build's
cost is not isolated; the published window below is unchanged.

The difference is only an estimate of the backfill's share: it also
contains the schema, index and foreign-key work, and the whole run follows
the CHECK-only run on a warmer cache. Rewriting the 169,539 heads and
re-creating the indexes over 3.5–4.4 M rows dominate. Both whole
transactions exceed the 10 s reporting threshold (a report, not a gate).
Each figure is one sample on this host and therefore a lower bound, so the
published maintenance window for a drained upgrade to head 30 is **at
least 20 s on a comparable host** (90 days of 20 accounts at 15-minute
rounds), scaled up with the size of `assets_sync_runs`; sizing it for a
real installation is an operator release item
([upgrade](../operations/recovery.md#upgrade-a-release)).

**Plan-ID costs** (`TestPerfRoundsStorage`, `TestPerfFenceAdmissionSettlement`
and `TestPerfReapAndPrune`, head 30, the three 172,800-head fixtures alive
at once). The `model25PlanID` arm is the 25-unit model with one shared plan
row and `plan_id` on every planned head; it is compared with the inline
25-unit arm (`planned_units`) and the 20-unit arm of the same run, and with
the recorded 1B numbers where the workload matches. The write path admits
all 25 units of a round, settles them and closes the round through
`OutcomeApplied`, checking the stored final counts (planned 25, succeeded
25, omitted 0). The first table is the pre-covering-index build (before
00030 re-created `idx_assets_sync_runs_live_heads`, raw results
`tmp/perf/pr4-cost/`); the final build's write path follows it.

| Measure (p50 / p95), pre-covering-index | plan_id | inline 25-unit | 1B (two-unit workload) | Budget |
| --- | --- | --- | --- | --- |
| Planning insert | 0.59 / 1.04 ms | 0.64 / 1.75 ms | 0.73 / 0.89 ms | p50 < 1 ms (enforced) |
| Child insert (admission) | 0.67 / 0.92 ms | 0.69 / 1.22 ms | 0.62 / 0.93 ms | p50 < 1 ms (enforced) |
| Settlement | 0.80 / 1.32 ms | 0.80 / 1.23 ms | 0.76 / 1.14 ms | p50 < 1 ms (enforced) |
| Plan attach (planning success with its plan) | 1.94 / 2.66 ms | 0.87 / 1.72 ms | N/A | reported |
| Closure | 2.25 / 3.09 ms | 2.36 / 4.74 ms | 2.04 / 3.04 ms | reported |
| Fenced empty publish | 3.85 / 5.38 ms | 3.76 / 10.90 ms | 3.69 / 4.77 ms | reference |
| Transport floor (`SELECT 1`) | 0.35 / 0.46 ms | 0.36 / 1.13 ms | 0.33 ms p50 | reference |

**Write path on the final 00030** (covering live-heads index;
`TestPerfFenceAdmissionSettlement` alone, fresh database, plain process,
30 samples). Run 1 (`tmp/perf/pr4-write-final/`) failed the **20-unit**
two-unit-row gate: child insert 1.01 ms and settlement 1.06 ms p50. That
arm ran first after seeding, with its transport floor at 0.43 ms p50
(0.34 ms otherwise). Its plan-ID and inline gates passed. The rerun
(`tmp/perf/pr4-write-final-run2/`) passed every gate, the 20-unit row at
0.59 / 0.68 / 0.78 ms p50. That is one failure, not two consecutive ones,
so it is not a breach; it is recorded as such.

| Measure (p50 / p95), final build | plan_id run 1 | plan_id run 2 | inline 25-unit run 1 / run 2 | Budget |
| --- | --- | --- | --- | --- |
| Planning insert | 0.66 / 1.56 ms | 0.66 / 1.09 ms | 0.62 / 1.00 ms; 0.65 / 0.97 ms | p50 < 1 ms (enforced) |
| Child insert (admission) | 0.71 / 1.28 ms | 0.71 / 1.45 ms | 0.69 / 0.87 ms; 0.71 / 0.89 ms | p50 < 1 ms (enforced) |
| Settlement | 0.83 / 1.04 ms | 0.82 / 1.21 ms | 0.83 / 1.24 ms; 0.83 / 1.53 ms | p50 < 1 ms (enforced) |
| Plan attach | 2.00 / 3.84 ms | 1.95 / 3.43 ms | 0.88 / 1.36 ms; 0.87 / 1.19 ms | reported |
| Closure | 2.36 / 3.68 ms | 2.31 / 3.55 ms | 2.27 / 2.98 ms; 2.31 / 4.30 ms | reported |
| Transport floor (`SELECT 1`) | 0.36 / 1.57 ms | 0.35 / 0.51 ms | 0.35 / 0.42 ms; 0.35 / 0.50 ms | reference |

The plan-ID planning insert p50 is 0.07 ms above the pre-covering-index
build (0.59 ms) and 0.01–0.04 ms above the same run's inline arm, which
writes the same index entry. These runs do not isolate the share of the
wider live-heads entry. Child insert and settlement do not enter the
partial index.

- The enforced gates pass, but settlement (0.80 ms p50) has the least
  headroom of the write budgets. Its SQL reads no plan and matches the
  inline arm's, so transport or cache variation plausibly explains its
  higher p95 than inline; these fixed-order arms cannot isolate how much
  each contributed.
- Plan attach is measured on the reuse path (the plan row already exists):
  reuse sends three more statements than the inline write (the savepoint,
  the no-op `INSERT … ON CONFLICT DO NOTHING` and the `FOR KEY SHARE`
  lookup), about 1.05 ms at 0.35 ms per round trip, which matches the
  +1.07 ms p50. It runs once per round and is not a budget.
- Rounds reads on the plan-ID arm (instrumented history, see above)
  stayed within 100 ms p95 under all three scopes; the slowest was again
  `state=partial` (79,031 matches): 90.33 ms under `System()` and 82.15 ms
  under the all-accounts scope. The clean re-measurement supersedes these
  figures ([Clean rounds reads](#clean-rounds-reads-pr-4)).

| Reaper and prune | plan_id | inline 25-unit | 20 units (this run) | 1B |
| --- | --- | --- | --- | --- |
| Reaper probe, nothing to reap (p50 / p95) | 3.38 / 7.42 ms | 3.28 / 3.58 ms | — | 3 / 6 ms |
| Reaper pass 1, one 500-row batch | ≈ 12.3 ms | ≈ 10.8 ms | — | ≈ 14 ms |
| Reaper pass 2 (p50 / p95; one batch) | 51.37 / 60.86 ms (≈ 48.0) | 54.63 / 68.29 ms (≈ 51.4) | 47.12 / 54.08 ms (≈ 43.9) | ≈ 39 ms |
| Prune call, 500 roots (p50 / p95) | 1,505 / 1,856 ms | 2,090 / 2,435 ms | 1,796 / 2,282 ms | 1.8 / 2.2 s |
| Prune rounds batch alone (one sample) | 362 ms | 589 ms | 616 ms | 0.49 s |
| Prune with nothing eligible (p50 / p95) | 954 / 1,426 ms | 1,302 / 1,868 ms | 1,143 / 1,528 ms | 0.78 / 0.83 s |
| Plan sweep, 500 unreferenced plans: statement / batch transaction (p50 / p95) | 12.30 / 18.70 ms; 14.26 / 21.00 ms | N/A | N/A | N/A |

- Pass 2 of the reaper uses `idx_assets_sync_runs_open_heads` on every arm
  (asserted from the plan). The saved pass-1 `EXPLAIN` of the cost run
  measured an empty probe (`rows=0`); it is now captured on the first
  populated pass-1 setup, outside the timer, and asserts 500 actual output
  rows (`tmp/perf/pr4-clean-reap/`). The plan-ID probe and pass-1 p95s above inline
  (7.42 vs 3.58 ms; 21.73 vs 19.16 ms) are the same statements, reading no
  plan, on a smaller heap; tail variation from transport or cache is
  plausible, but the fixed-order arms do not isolate it.
- The plan-ID prune call also sweeps the 50 exclusive plans of its 500
  roots (all deleted, the shared plan kept, asserted by SQL). Its lower
  times are **not** a layout result: the arms ran in a fixed order with
  three fixtures sharing the page cache. The buffer counts of the
  rounds-branch `EXPLAIN` differ (plan_id `shared hit=106170`, no reads;
  inline 25-unit `shared hit=136197 read=48518`), which makes a cache
  effect plausible, but these fixed-order arms cannot isolate how much
  cache and transport each contributed. The 20-unit arm's batch and probe
  above the 1B figures may have the same causes. Each "rounds batch alone"
  value is a single sample.
- The plan sweep never waits on a plan lock (`SKIP LOCKED`). Its batch
  transaction, about 21 ms p95 for 500 plans, includes BEGIN, the
  lock-timeout setup, the savepoint, client work and the commit
  acknowledgement; plan locks start only at the DELETE, so the figure is
  an upper bound on the measured batch's lock duration.

**Plan storage.** On the plan-ID arm the plan table is 49,152 B (one plan,
1,168 B of units) and `idx_assets_sync_runs_plan` 1,105,920 B (6.5 B per
planned head): a separate table-and-index footprint of 1,155,072 B
(1.1 MiB). It excludes the 169,539 non-null `plan_id` values in the runs
heap (1,356,312 B before alignment), so it is not comparable on its own
with the 198,021,552 B (188.8 MiB) of inline `planned_units` payload. The
layouts are compared on total storage sampled before any probe (runs heap
+ TOAST + indexes, plus the plan relation once on the plan-ID arm):
1,809,408,000 B (1,725.6 MiB) plan-ID against 2,006,491,136 B
(1,913.5 MiB) inline, 197,083,136 B (188.0 MiB) less (the PR 4 cost run
recorded 2,006,499,328 B inline). The runs heap is 906,575,872 B against
1,104,805,888 B inline, and the runs indexes, the plan index included,
902,774,784 B against 901,677,056 B. This is a seeded comparison of two
fresh fixtures: an in-place upgrade does not promise to reclaim the inline
space immediately (the backfill leaves dead tuples until vacuum). The
earlier heap comparison against 1,110,155,264 B sampled the inline heap
after the rolled-back variant B probe and its VACUUM. The 201,830,400 B
decision metric (variant B) is unaffected.

#### Clean rounds reads (PR 4)

`TestPerfRoundsStorage` alone, in a fresh plain process (no `-race`,
nothing else running), all three models, 30 samples, the same scopes.
Only the untimed warm-up runs on the statement-capturing repository;
every timed sample runs on the fixture's discard-logger repository, and
the test asserts that positive warm-ups capture data SQL, denials send no
asset SQL and the capture buffer stays empty through timing. Positive
reads are gated at 100 ms p95 only without `-race`. The run was repeated
once because the first exceeded the gate. Before the fix below (f2f4bea):

| Slowest positive read, p95 (p50) | Run 1 | Run 2 |
| --- | --- | --- |
| 20 units, `state=partial`, `System()` / all accounts | 75.83 (68.88) / 69.61 (66.02) ms | 81.92 (74.52) / 91.94 (72.82) ms |
| 25 units inline, `state=partial`, `System()` / all accounts | 80.49 (74.01) / 91.80 (73.84) ms | 86.22 (74.64) / 89.46 (75.67) ms |
| 25 units plan-ID, `state=partial`, `System()` / all accounts | **100.55** (82.87) / 88.19 (73.67) ms | 85.49 (79.06) / **135.59** (74.86) ms |

Every other positive read stayed under 40 ms p95 on every arm in both
runs except one plan-ID `latest=true` sample set in run 1 (62.93 ms p95,
11.16 ms p50, a tail outlier on a read that otherwise stays under 10 ms);
the whole-account reader stays under 16 ms p95 and denials under 1 ms.
**The plan-ID `state=partial` read exceeded 100 ms p95 in two consecutive
clean runs** (different scopes, p50 unchanged within 9 ms of the inline
arm). Under the rounds-read rule (two consecutive failures are a real
breach) this was a gate breach of the decided layout; no budget was
changed. Raw results: `tmp/perf/pr4-clean/` and
`tmp/perf/pr4-clean-run2/`.

*Cause.* `EXPLAIN (ANALYZE, BUFFERS)` of the page-ids statement on the
plan-ID fixture (JIT off, as the read runs) shows the same plan on all
three arms. The effective-plan lookup is not the cost: it runs only for
the 5 heads without stored counts (5 primary-key probes of
`assets_sync_plans`), never for the 79,031 stored heads, whose state reads
the stored counts. The statement took 71 ms (p50 of 20, `psql`): 51 ms
for the stored branch (an index-only scan of every head in
`idx_assets_sync_runs_rounds` with the state filter), 16 ms for the live
branch and about 10 ms for the window count and top-N sort. The live
branch scanned the whole rounds index too (172,800 entries, 172,795
filtered out) to find its 5 heads. The planner estimates `final_planned
IS NULL` from the whole table, where children make it 96 % null, so it
expected about 2,400 live heads. On that estimate the heap fetches the
non-covering `idx_assets_sync_runs_live_heads` needs cost more than an
index-only scan of the rounds index. The plans identify this avoidable
scan on every arm; the remaining difference between the plan-ID and inline
arms (p50 74–83 ms) is not isolated by these runs.

*Fix (00030, unreleased).* `idx_assets_sync_runs_live_heads` is
re-created with the same keys and predicate plus `INCLUDE (status,
error_code, round_version, started_at, expires_at, closed_at)`, the
columns the derived state reads (the rounds index's list without the
stored counts, which are null on these heads). The live branch is then an
index-only scan of 5 entries (16 → 2.7 ms) and the statement drops to
about 60 ms. No SQL, fragment, derivation, scope or budget changed; 00030
Down restores the 00027 definition. Inline and 20-unit arms gain the same.
A materialised id list in place of the window count saved nothing
measurable and was not adopted.

| Slowest positive read after the fix, p95 (p50) | Run 1 | Run 2 |
| --- | --- | --- |
| 20 units, `state=partial`, `System()` / all accounts | 68.20 (58.56) / 60.32 (57.51) ms | 86.21 (61.84) / 61.20 (58.29) ms |
| 25 units inline, `state=partial`, `System()` / all accounts | 65.02 (60.92) / 65.72 (60.33) ms | 70.00 (61.72) / 65.00 (59.83) ms |
| 25 units plan-ID, `state=partial`, `System()` / all accounts | 72.27 (61.82) / 75.37 (61.56) ms | 71.31 (63.78) / 65.36 (60.95) ms |

Both runs pass every gate. The other positive reads stay under 46 ms p95
(the highest is one inline `GET /sync-rounds` tail, 45.46 ms at a 29.98 ms
p50); the whole-account `state=partial` read under 13 ms p95; denials
under 3 ms. Raw results: `tmp/perf/pr4-opt/` and `tmp/perf/pr4-opt-run2/`.

The seeded fixtures are shared by every perf test of one process.
`TestPerfReapAndPrune` restores the rows it prunes, but leaves the 500
oldest roots and their children aged by 100 days and, on the
`model25PlanID` fixture, those roots referencing the 50 exclusive plans.
It is therefore the last test that uses the shared fixtures (source order;
do not run the perf package with `-shuffle`), and a test added after it
must seed its own fixture.

## Decisions

- **Provider-native tables plus unified projections** instead of one generic
  asset table: typed columns per provider, one query surface for the UI.
- **Explicit credentials only**: no ambient credentials, instance metadata,
  AssumeRole, workload identity or CLI dependencies; GCP uses fixed official
  endpoints and rejects `GOOGLE_API_USE_CLIENT_CERTIFICATE=true`.
- **Conservative deletion**: a resource disappears only after a successful
  full sweep or an explicit scope change.
- **Tag evidence is an explicit per-row flag** from collect to publish, and
  only the newly collected pair (Aliyun databases) requires it in grants;
  other providers keep matching historic tags. The governance operators
  `empty`/`missing` always require evidence; `exists`, `equals` and the
  legacy absent-operator path match historic facts.
- **Sync health is derived on read** from `assets_sync_runs`, with planning
  reported apart from units (never as `empty`) and no health table and no
  health index: the Phase 1B candidate failed its gate
  ([Query measurements](#phase-1b-pr-1-measurements)).
- **Round plans are deduplicated from 00030** (Phase 2 PR 4). 1B kept them
  inline in `planned_units` (150 MiB at 90 days of 20 accounts × 20 units
  every 15 minutes, under the 200 MB threshold); the 25-unit edge-era plan
  measured 201,830,400 B with every head planned, above the threshold, so
  heads reference immutable rows of `assets_sync_plans` through `plan_id`
  (a 1.1 MiB plan table and plan index footprint on the same model;
  188 MiB less total storage in a seeded comparison). The decision is taken
  against the fully planned variant and changes the layout only when it
  is strictly greater than 200,000,000 B
  ([measurements](#phase-2-pr-4-measurements)). Inline heads stay readable
  through the effective-plan fragment. Migration 00027 carries three measured indexes:
  the rounds index covers every column a stored head's round state reads
  (index-only count and state filter), a live-heads partial index serves
  heads without stored counts (covering the same state columns since
  00030, so that branch is index-only too), and an open-heads partial
  index serves the reaper's closing pass.
- **Admission keeps the shared head lock with one stale re-run**
  (Clarification 2026-12-31, pending operator sign-off; PR 4 ruling 3). The
  spec says unit membership is checked after the head's `FOR UPDATE` lock;
  what it requires is that membership is evaluated on the head as it
  stands after the lock wait. Admission keeps the 1B `FOR SHARE` lock in a
  materialized CTE, which conflicts with the closure's `FOR UPDATE` and the
  plan attach `UPDATE` without serializing concurrent admissions of one
  head. Under `READ COMMITTED` a statement that waited may see the new
  `plan_id` but not its plan row, so it admits nothing, reports
  `stale_plan` and re-runs the whole locking statement once; the fresh
  snapshot sees the immutable row and rechecks every guard, so a closure
  or expiry still wins, and a second stale result is an error.
- **One plan hash, defined twice** (ruling 4): SHA-256 over the canonical
  elements, each as decimal UTF-8 byte length, `:` and UTF-8 bytes, in Go
  (`runs.PlanHash`) and in the 00030 backfill (`convert_to(…, 'UTF8')`,
  `WITH ORDINALITY`; SQL never re-sorts). Reuse always compares the stored
  units, so a hash is never trusted alone.
- **A dedicated plan-ID index** (ruling 5): `idx_assets_sync_runs_plan`
  (partial, `plan_id IS NOT NULL`) backs the `RESTRICT` checks and the
  sweep probe, in addition to the re-created open-head index; it costs
  6.5 B per planned head.
- **The plan sweep is Prune's third branch** (ruling 6), revisiting every
  unreferenced plan rather than the plans of the heads just deleted, per
  batch under `lock_timeout` and a savepoint with `SKIP LOCKED`; `23503`
  and `55P03` skip the batch until the next prune, and deleted plans are
  not part of Prune's count.
- **00030 Down refuses a populated edge schema** (ruling 7) with
  `populated edge schema: restore from backup` while any `network_edge` or
  `route` run or unit row, effective-plan element, or `eip`,
  `nat_gateway` or `route_table` change row exists; deleting such rows
  would leave final counts, coverage, fences and baselines inconsistent.
  Otherwise Down re-inlines every plan and restores the 00027 and pre-00030
  definitions. The rollback for a populated system is the pre-upgrade
  backup.
- **PR 4 budgets** (ruling 10): on the plan-ID 25-unit arm,
  instrumentation-free, planning insert, child insert and settlement p50
  < 1 ms and the five rounds reads p95 ≤ 100 ms are enforced; closure,
  plan attach, reaping, pruning and the plan sweep are reported against
  the inline 25-unit arm and 1B, with the cause of every higher p95
  recorded. The existing 20-unit write and inline read gates also stay
  enforced.
- **00030 timing is one sample per arm** (ruling 11): the whole Goose
  transaction sets the maintenance window, the CHECK swaps are timed alone
  in an earlier rolled-back transaction, and their difference is labelled
  an estimate. 10 s is a reporting threshold, not a gate; the final 00030
  measured 13.63 s whole (1.25 s CHECK swaps alone; 13.47 s on the build
  before the covering live-heads index), published as a drained window of
  at least 20 s.
- **Final round counts are stored at closure** (`final_*`, six nullable
  columns, all or none, only on closed planning heads): the state filter
  over 90 days otherwise derives 3.4 M children per request. Reads keep one
  derivation and aggregate children live only for heads without them.
- **Change capture by pre-read, not triggers or max-ID inference**: live
  rows and scoped tombstones are read inside the fenced publish
  transaction, compared in memory and reconciled against the publisher's
  counts; predicate binding is proven by neighbour-seeded tests. All
  Phase 1B PR 2 budgets held in the instrumentation-free run, so the
  temp-table compare fallback stays unused (it becomes mandatory if a
  re-measure breaches a budget) and `change_retention_days` keeps its
  180-day default ([measurements](#phase-1b-pr-2-measurements)).
- **Exit and reappearance pair by stored tombstone `deleted_at`**, strictly
  between the gap end and the current sweep, on a unique match or not at
  all, and never on a recovery publish; a NULL bound is preferred to a
  wrong one. `evidence` separates cloud sweeps from
  local scope actions, and region removal resets only its own units'
  baselines.
- **Projection v1 is deliberately small** (instance status and addresses,
  database exposure and engine version; database status excluded) and
  versioned by `projection_version`, so a later projection never
  reinterprets old rows.
- **The overview is one snapshot** (Phase 2 I4): every tile, the round
  summary and the recent changes included, is read in one read-only
  `REPEATABLE READ` transaction at one `as_of`, through helpers that take the
  transaction and `as_of` instead of opening their own, so the figures on
  the page never disagree with each other. The measured variant is
  `inline` (50k worst p95 210 ms against the 1.5 s gate); the per-family
  fallback, which would give each family its own `as_of` and say so on the
  page, stays unbuilt unless a re-measure breaches that gate
  ([measurements](#phase-2-pr-2-measurements)).
- **Write-only history in 1B**: capture shipped before any reader, and the
  read rule (family detail with `include_deleted`) was fixed then and is
  what Phase 2 PR 1 implements, so history never widens what a caller can
  see. History coverage is reported as deployment date, per-unit coverage
  start, the independent gap fields and the retention horizon, never as one
  date.
- **Change list: keyset paging in both directions inside a bounded,
  URL-frozen window, without a total** (Phase 2 D5). `since`/`until`
  default to the last 7 days, are at most 31 days apart and are stored in
  the URL as the absolute, normalized bounds the server echoes; pages are
  `size` ≤ 100 with `older`/`newer` cursors. The read rule joins every
  candidate change row to its current asset row, so an exact total over 180
  days would scan up to 1.1 M joined rows per request. This is a documented
  exception to numbered pagination; the asset timeline pages independently.
- **Coverage facts are labelled by what proves them** (Phase 2 D10). The
  Goose apply time of version 28 is shown as "change-record schema
  installed", as a date only and never as the start of recording: the
  schema can precede the writer deployment, recording can be disabled, and
  the migrating session's zone cannot be established afterwards. The
  per-environment deployment date stays in the release record. Per-unit
  facts come from `assets_sync_units`, the retention horizon is computed at
  the response's `as_of`, and all instants are UTC RFC 3339 with
  microseconds, rendered in local 24-hour time.
- **Relationships read stored native references; no relationship table**
  (Phase 2 D3). The missing references are nullable columns (00029), filled
  from fields the current API calls already return, with no new cloud call
  or IAM action. `NULL` means not collected for the current snapshot, and
  `''`/`'{}'` mean observed none. Every insert, conflict-update and
  reactivation path writes them, both directions report unknown evidence
  (`not_collected`, `partial`), and old writers are drained before the
  upgrade.
- **Placeholders only from source-owned evidence; hidden equals absent**
  (Phase 2 D4). Only a reference stored on the readable source row may
  appear as a `visible: false` placeholder, in the form the source row
  already returns (the new `gcp_databases.network_ref` goes through the
  reference policy). Inferred and reverse groups are scoped before
  counting, ordering, limiting or linking, and list only readable targets.
  `out_of_scope` outranks everything. The complete response is therefore
  identical whether a target is hidden, deleted or absent.
- **Relationship API choices** (PR 3 plan resolutions). `drill_down` is
  `{related_to: <source key>, relation: <group ID>}`, set only on reverse
  and inferred groups above 20 members; the spec's example
  `{related_to: "aws:vpc:9", relation: "R1"}` contradicted that rule (5).
  Each group carries the static `capability`, so the UI can tell "not
  collected yet" from the capability wording (6). `R3.rev` on a GCP
  firewall that targets service accounts is `not_collected` with no SQL,
  and one check (`groupEligible`) decides it for the card and the
  drill-down, which returns an empty page; `40002` stays reserved for
  static validation (7). Status precedence is `out_of_scope`, capability,
  `NULL` source column, then `partial`, `empty`, `ok` (8).
- **Publish overhead is measured against a pinned PR 2 control** (PR 3 plan
  resolution 14): a test-only head-28 publisher with the exact PR 2 column
  lists, over a head-28 database, compared with production on head 29. A
  `NULL`-refs run with the 00029 indexes dropped is a diagnostic only.
- **Shape-only reference CHECKs and no `firewall_refs` GIN** (Deviation
  2026-12-31, pending operator sign-off). Canonical order, uniqueness, blank
  elements and the 128-character bound are enforced by
  `resource.CanonicalRefs` in every collector rather than by a per-row
  CHECK. The PR 3 publish budget is max(40 % of control p95, 100 ms)
  instead of the spec's 10 %; none of the tested variants passed the
  original gate for both families
  ([measurements](#phase-2-pr-3-measurements)). Without GIN, the measured
  reverse firewall reads stay within 150 ms p95 (79 ms in the sparse
  spike), except a densely shared group (95 % of 50,000 candidates), which
  takes 204 ms p95 and is report-only.
- **IP search index deferred to Phase 2** (owner: the Phase 2
  relationships / `assets.Consumer` design): a stored address array would
  need a column on the six instance/database tables, every publisher and a
  backfill, and CIDR "within" still needs a separate GiST-indexed relation;
  Phase 2 needs an address relation anyway, and the change-record Go
  normaliser is reusable for it. Pull it forward when one family exceeds
  50k rows in a real installation or IP search p95 exceeds 1.5 s.
- **Search** auto-detects only full asset keys, IPs, canonical CIDRs and
  `k=v`; bare numbers are text; one primary criterion; CIDR means "within".
  It compiles its own predicate and scan struct but shares `scopedWhere`,
  the transaction options and identity trimming. No account group and no
  `include_deleted` yet.
- **GCP network, subnet and firewall tags are `not_applicable`**, not a
  collection gap: Compute v1 exposes no labels on them, and secure tags need
  the Resource Manager tag-binding API and permission. Aliyun RDS tags need
  the read-only `rds:ListTagResources`; a denial degrades the whole unit to
  unknown instead of failing it.
- **Sync history visibility travels on rows**: `can_view_sync_history` is set
  only on the full account summary, never on the six-field limited row, and
  search keeps the request mode (`q_mode`) apart from the response echo
  (`match`) so only user choices enter the URL. No capability endpoint and no
  new permission codes.
- **Data policies compiled to SQL** instead of a policy engine (per-object
  decisions break page totals) or a precomputed user-to-asset table (grows
  with users times assets and goes stale on cascades). Two grant kinds instead
  of one read/operate/manage axis, so an action grant cannot open data.
- **Scope out of reach:** hand-picked assets, conditions on network and
  firewall families, delegated policy administration, and scoping of
  Credentials, Kubernetes, Docker, Apps or audit logs.
- **Out of scope:** any cloud write or manage API, SQL logins or SSH into
  resources, PolarDB/Spanner/AlloyDB, WAF and dedicated firewall products,
  effective-policy evaluation, organization discovery, GCP hierarchical
  firewall policies.

See also: [configuration](../operations/configuration.md#inventory-sync) and the
[inventory checklist](../testing/inventory.md).
