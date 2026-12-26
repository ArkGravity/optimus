# Assets Phase 1B: sync rounds, fenced settlement, Sync Center, change records

Status: **Accepted (Codex rounds 1–3); PR 1 (1B-1, through 00027) implemented, PR 2 pending** · Date: 2026-12-25 · Revision 4 (resolves Codex review
`tmp/specs/codex-1b-spec-review.md` C1, I1–I12, M1–M4 and re-review
`tmp/specs/codex-1b-spec-rereview.md` N1–N6, remaining details and rulings,
and round 3 `tmp/specs/codex-1b-spec-r3.md` R3-1, R3-2 and minors;
see [Review resolution](#review-resolution)) · Implementation base: `main`
`ce731b4` (after PR #46, the webui search-route fix), branch
`feature/assets-phase-1b` · Schema head
00026 · Roadmap: `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md`
(row 1B, Target menu) · Agreed direction: `tmp/research/整合方案-资产管理演进.md`
§1, §5, §9 and the 分期 table.

## Intent

Make every sync outcome auditable as a whole and start accumulating history
on a snapshot that can be trusted. An operator should be able to say "this
round planned 20 units, 18 succeeded, 2 were never attempted because the
identity check stopped it", and no screen may call that "synced". No
interleaving of processes, crash, clock skew, duplicate trigger or retention
job may commit an older snapshot over a newer one, leave a committed snapshot
with a non-success run, or a success run without its snapshot. From the
release that ships change records, every observed change to a governed
field, every authoritative disappearance and every local scope exit is
recorded, because unrecorded changes cannot be recovered. Sync administration
moves out of Inventory into its own Sync Center.

## Delivery: two pull requests (ruled)

| PR | Scope | Migration | Ends with |
|---|---|---|---|
| **PR 1 (1B-1)** | Unit registry and attempt fencing, DB-time expiry with one precedence rule, rounds with execution closure, in-transaction settlement, reaping, round-aware retention, rounds API and scoped summary, false-success fixes, Sync Center menu | 00027 | Its own rounds/storage benchmark and plan-storage decision, fencing/reaper/prune measurements, health-index decision, head-27 release checks, operator upgrade instructions and architecture/configuration/workspace/acceptance docs (task ⑤) |
| **PR 2 (1B-2)** | Change records in the publish transaction and the account cascades, baselines, gap tracking, change retention | 00028 | History overhead vs the actual PR 1 path, churn sizing, head-28 release checks, history docs (task ⑧) |

PR 1 merges to `main` on its own; PR 2 branches from the merged PR 1. This
spec stays in `docs/superpowers/specs/` until both are merged and folded.
**Why:** history is only as trustworthy as the ordering and settlement under
it (C1, I1, I2). PR 1 makes those guarantees and is shippable alone; 00027
is final (incl. the plan-storage decision) before PR 1 merges, so a published
migration never needs changing. PR 2 is a pure addition on a fenced publish
path. **History start:** change records exist only from the first sync of
the release containing PR 2; the release record and
`docs/architecture/inventory.md` state that date as "earliest available
history", and Phase 2 displays it.

## Goals

1. **Fencing.** Every unit attempt gets a database-ordered token and a
   database-time sweep time before it fetches. The last accepted token and
   sweep time per account and canonical unit are persisted (also for empty
   successes, independently of runs and of recording) and checked and
   advanced under the account lock in the publish transaction. Older or
   ambiguous attempts are rejected with `43101`.
2. **Rounds.** The planning run is the round head with the planned unit list
   (identities and locations only); unit runs carry `parent_run_id`; the head
   records execution closure separately from planning success. Coverage =
   successful planned units / planned units; planning and skipped runs never
   count; failed, interrupted or unknown planning shows coverage *unknown*.
3. **Settlement and expiry.** Runs settle in the transaction that publishes
   their snapshot, guarded by one database-time expiry boundary shared by
   display, reaping, child admission and settlement. Expired rows are reaped
   in bounded, skip-locked batches; terminal rows never change.
4. **Sync Center** (`/assets/sync`: `accounts | rounds | runs`) by permission,
   old URLs redirected with query and hash, the Assets parent menu visible when
   any child section is permitted, and no existing summary (dashboard,
   account list) able to show false success.
5. **Minimal change records** (1B-2), write-only in 1B.

## Non-goals

- Any change-record read API or UI (Phase 2). The Phase 2 read rule is fixed
  here; operator acceptance uses documented SQL with expected outcomes.
- Account search group in global search (backlog; Accounts keeps its name
  filter, `web/src/views/assets/cloud-accounts/List.vue:173`).
- Address index or stored address column (deferred to Phase 2, see
  [IP search](#ip-search-index-decision)).
- Multi-replica scheduling, advisory locks, Aliyun retries, notifications,
  relationships, new families, tag or binding fields in change records.
- Changing who may read sync data: rounds use the sync-run rule.
- The webui `/assets/inventory/search` fix (PR #46); 1B only keeps its
  regression test next to the new paths.

## Anti-goals

- No rewrite of the 15 upserts and no `RETURNING` on them; change capture
  wraps `Snapshot.Publish`. Providers change only where the sweep time comes
  from and in the snapshot constructors that carry the two new fields
  (`providers/aws/provider.go:92,135`, `providers/aliyun/provider.go:56,64-95`,
  `providers/gcp/provider.go:124,135-183`).
- No host clock in any ordering, expiry or retention decision for new rows.
- No triggers, no current-state copy, no full native details or SDK payloads
  in change rows; no FK from change records to runs.
- No mass `first_seen`; no `missing_sweep` except from an authoritative prune
  of this fenced publish; no fabricated change times; trigger user never
  presented as cloud actor; cron writes no audit rows.

## Current state (verified)

Backend paths are relative to `internal/modules/assets/` unless rooted; line
numbers at `8f22b35`.

- **Round flow.** `sync/scoped_engine.go:38-104`: planning run inserted
  (`:41-45`); lookup, eligibility (a disabled account is a config failure,
  `:50-51`) and planning failures finish it `failed`; identity pinned in its
  own transaction (`:62-73`); planning finished `success` before any unit
  and stores no plan (`:77`); units run serially, the loop breaks on identity
  failure or deadline (`:85-103`) with nothing recording why.
- **Publish then settle.** `runUnit` (`:118-143`) inserts the run, fetches,
  publishes (`:136`, `sync/scope.go:26-43`: `LockScopeTx` + closure in one
  transaction), then finishes in a separate statement (`:142`). Failures are
  sanitised by `finishScopedFailure`/`safeProviderError` (`:190-202,237-265`),
  which has **no case for `43101`** (would store `43208`); raw SQL errors fall
  to `43208` too; `ErrIncompleteSnapshot` maps to `43206` (`:238-240`).
- **Clocks.** Runs record host time (`sync/runs/repo.go:141`, `:161`).
  Sweep times are host time per provider (`providers/aws/provider.go:92`,
  `providers/aliyun/provider.go:56`, `providers/gcp/provider.go:124`).
  Publishers prune `last_seen_at < sweepStart` per unit scope (AWS
  `sync/sweep.go:53-56`, `sync/security_group_sweep.go:46`; Aliyun
  `providers/aliyun/persist.go:62-64`; GCP zone `providers/gcp/persist.go:63-65`,
  account-wide networks/firewalls `:107-108,243-244`, region subnets/databases
  `:151-153,196-198`). Upserts reactivate tombstones in place (same ID) and
  never touch `created_at`.
- **Ordering.** The account row lock (`account/scope.go:108-147`) serialises
  commits only; nothing orders attempts. An older fetch committing after a
  newer empty sweep revives deleted rows (C1).
- **Timeouts** request cancellation only (`sync/engine.go:102,125-139`,
  `module/wire.go:283`); health derives `interrupted` from host-written
  `started_at` against `transaction_timestamp()` and config
  (`sync/runs/health.go:132`, `module/wire.go:72-74,99`).
- **Duplicates.** Scheduled contention inserts a regional `instance` run then
  finishes it `skipped` in a second statement (`sync/engine.go:90-95,168-185`);
  manual busy and disabled requests are rejected by the handler with
  `43101`/`43006`/`43010` before the engine (`module/wire.go:236-261`); cron
  lists enabled accounts (`sync/engine.go:69-80`).
- **Retention.** `DELETE … WHERE started_at < cutoff`, including running rows
  (`sync/runs/repo.go:181-188`), daily (`sync/scheduler.go:31-38`); retention
  and timeout validated independently (`internal/infra/config/config.go:155-162`).
- **Plan validation** (`sync/scope.go:49-97`) accepts AWS/Aliyun `subnet` and
  `firewall` regional units no provider produces; the GCP zone check enforces a
  prefix only (`:83`); `resource/location.go:13-26` does not tie zone to region.
- **Summaries.** Dashboard freshness maps every non-running, non-failed status
  of the newest run (a skip, or the last success of a partial round) to
  "synced" (`web/src/views/dashboard/Index.vue:191-201`). Account rows show the
  newest raw run (`account/repo.go:334-357`,
  `web/src/views/assets/cloud-accounts/List.vue:58-69`). Runs list filters are
  in-memory page state (`web/src/views/assets/sync-runs/Runs.vue:83-94`); the
  client has no `round_id` (`web/src/api/assets/sync.ts:6-30`).
- **Cascades** `account/repo.go:252-301` (gorm `Delete`, 15-model allowlist);
  region removal inside the update transaction with audit after commit
  (`account/service.go:217-297`), deletion with transactional audit
  (`:309-335`).
- **Menus.** Seed `assets` parent requires `assets:resource:read`
  (`internal/seed/seed.go:288-290`); `/me/menus` prunes accordingly
  (`internal/modules/rbac/service.go:89-97`), so account-only users get no
  Assets entry. Sections `web/src/views/assets/sections.ts:6-26`; routes
  `web/src/router/static-routes.ts:105-128`; sidebar
  `web/src/components/AppSidebar.vue:137-148`; `web/src/router/dynamic-routes.ts:28-30`.
- **Heads and counts.** 39 tables incl. Goose. Head 26 asserted in
  `scripts/release/smoke.py:207-208`, `scripts/release/test_release.py:260-261`,
  `cmd/optimus/migrate_test.go:29`, `migrations/embed_test.go:14,23-27,32`
  (file-name list, expected slice, collected count),
  `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,249` (and 38
  business tables each non-empty before downgrade, `:217-233`),
  `cmd/optimus/migrate_multicloud_test.go:174`; `migrate_tags_observed_test.go:88`
  intentionally targets 26.

## 1B-1 design

### Migration 00027_add_sync_units_and_rounds.sql

```sql
CREATE SEQUENCE assets_sync_attempt_seq;

-- One row per (account, canonical unit), never pruned with runs.
CREATE TABLE assets_sync_units (
  cloud_account_id        BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  resource_type           VARCHAR(16) NOT NULL,
  location_type           VARCHAR(16) NOT NULL,
  location                TEXT        NOT NULL,
  region                  VARCHAR(64) NOT NULL DEFAULT '',
  zone                    VARCHAR(64) NOT NULL DEFAULT '',
  accepted_attempt        BIGINT      NULL,
  accepted_sweep_at       TIMESTAMPTZ NOT NULL,   -- initialised at first lock, see Rollout
  accepted_run_id         BIGINT      NULL,       -- no FK
  accepted_scope_revision BIGINT      NULL,
  -- 1B-2 recording state, NULL until used:
  change_baseline_at      TIMESTAMPTZ NULL,
  change_baseline_run_id  BIGINT      NULL,
  change_gap_started_at   TIMESTAMPTZ NULL,
  change_gap_ended_at     TIMESTAMPTZ NULL,
  PRIMARY KEY (cloud_account_id, resource_type, location_type, location)
);

ALTER TABLE assets_sync_runs
  ADD COLUMN parent_run_id BIGINT NULL REFERENCES assets_sync_runs(id) ON DELETE CASCADE,
  ADD COLUMN planned_units TEXT[] NULL,
  ADD COLUMN attempt BIGINT NULL,              -- unit runs only
  ADD COLUMN expires_at TIMESTAMPTZ NULL,      -- NULL for legacy rows and for new terminal skips; provenance is round_version
  ADD COLUMN closed_at TIMESTAMPTZ NULL,       -- planning heads only
  ADD COLUMN close_reason VARCHAR(24) NULL,
  ADD COLUMN round_version SMALLINT NULL,      -- 1 on every row written by 1B; NULL = legacy provenance
  ADD COLUMN final_planned INTEGER NULL,       -- final round counts, stored at closure (all six or none)
  ADD COLUMN final_succeeded INTEGER NULL,
  ADD COLUMN final_empty INTEGER NULL,
  ADD COLUMN final_failed INTEGER NULL,
  ADD COLUMN final_interrupted INTEGER NULL,
  ADD COLUMN final_omitted INTEGER NULL,
  ADD CONSTRAINT ck_assets_sync_run_parent CHECK (parent_run_id IS NULL OR resource_type <> 'planning'),
  ADD CONSTRAINT ck_assets_sync_run_planned CHECK (planned_units IS NULL OR (resource_type = 'planning' AND cardinality(planned_units) > 0)),
  ADD CONSTRAINT ck_assets_sync_run_closed CHECK (
       (closed_at IS NULL AND close_reason IS NULL)
    OR (resource_type = 'planning' AND closed_at IS NOT NULL AND close_reason IS NOT NULL AND close_reason IN
       ('completed','stopped_identity','stopped_deadline','stopped_canceled','stopped_error','planning_failed','skipped','expired'))),
  ADD CONSTRAINT ck_assets_sync_run_version CHECK (round_version IS NULL OR round_version = 1),
  ADD CONSTRAINT ck_assets_sync_run_final CHECK (
       (final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted all NULL)
    OR (resource_type = 'planning' AND closed_at IS NOT NULL AND all six NOT NULL));
CREATE UNIQUE INDEX uq_assets_sync_runs_child_unit ON assets_sync_runs(parent_run_id, resource_type, location_type, location)
  WHERE parent_run_id IS NOT NULL;
CREATE INDEX idx_assets_sync_runs_rounds ON assets_sync_runs(cloud_account_id, id DESC)
  INCLUDE (status, error_code, round_version, started_at, expires_at, closed_at, final_planned, final_succeeded)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL;   -- PR 1 measurement: index-only rounds count and state filter
CREATE INDEX idx_assets_sync_runs_live_heads ON assets_sync_runs(cloud_account_id, id DESC)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL;  -- PR 1 measurement: live derivation branch
CREATE INDEX idx_assets_sync_runs_running ON assets_sync_runs(expires_at, id) WHERE status = 'running';
CREATE INDEX idx_assets_sync_runs_open_heads ON assets_sync_runs(id)
  WHERE resource_type = 'planning' AND planned_units IS NOT NULL AND closed_at IS NULL;  -- PR 1 measurement: reaper pass 2
```

- **Legacy provenance** is explicit: `round_version IS NULL` marks rows
  written before 1B (planning heads, unit runs and old `instance` skips). It
  is not inferred from a null plan (new failed heads also have none) or from
  a null expiry (new terminal skips have none); every new row, including new
  skips, carries `round_version = 1`.
- `planned_units` element: `resource_type/location_type/location/region`
  (region explicit, `''` for global), sorted; identity = the first three
  segments (the validator's scope key, `sync/scope.go:90`). Zone is the
  location of zone units.
- **Final round counts** (`final_*`, PR 1 measurement: the `state` filter
  over 90 days derived 3.4 M children per request, 15–20 s): the statement
  that closes a planning head also stores its final counts (planned,
  succeeded, empty, failed, interrupted, omitted). A closed head admits no
  child and terminal children never change, so the counts are immutable;
  running and pending are 0 on a closed head. The execution closure and the
  reaper's closing pass compute them with the read path's unit-state rule
  (a missing child reads `omitted`) and store NULL when a planned child is
  still `running` (its state would still change with time); closing a head
  without a plan (planning failed or interrupted, skipped) stores zeros.
  NULL = derive live (open heads, legacy heads, closed with a running
  child).
- Down drops the table, sequence, indexes, constraints and columns. Counts:
  **40 tables incl. Goose (39 business)**; head 27.
- The candidate health index is **not** in 00027 unless PR 1's measurement
  (task ⑤, before/after plans) passes (see
  [Health index](#health-index-decision)); it is then added to 00027 before
  PR 1 merges. 00027 is frozen when PR 1 merges; nothing in PR 2 may change it.

### Shared unit matrix (I7)

New leaf package `internal/modules/assets/unitspec` (imports `models`,
`resource` only) is the single source of truth for allowed `(provider,
resource_type, location_type)`, canonical identity and region/zone rules, and
the per-unit table descriptors (table, family, native-ID column, location
predicate equal to the publisher's prune predicate) — used by 1B-1's sweep
verification and 1B-2's capture:

| Provider | Unit types and location |
|---|---|
| aws, aliyun | `instance`, `network`, `database`, `security_group` — region |
| gcp | `network`, `firewall` — global; `subnet`, `database` — region; `instance` — zone |

`validatePlan` delegates to it **before pinning** (rejecting today's
accepted-but-unproduced AWS/Aliyun `subnet`/`firewall`). A zone unit must
satisfy `zone = region + "-" + suffix` with a non-empty suffix containing no
`-` (GCP zone names), so region is recoverable, and region is persisted
anyway. The account cascade allowlist (`account/repo.go:265-284`), the
descriptor registry and the matrix are asserted equal by test.

### Attempt fencing (C1)

1. **Attempt start** (`runs.Repo.InsertUnit`, one statement):
   `INSERT … SELECT nextval('assets_sync_attempt_seq'), date_trunc('microseconds', clock_timestamp()), h.expires_at …
   FROM assets_sync_runs h WHERE <admission guard> RETURNING id, attempt, started_at, expires_at`.
   `started_at` is DB time at microsecond precision and **is the sweep time**:
   `Unit` gains `Attempt int64` and `SweepAt time.Time`; the three provider
   `Fetch` implementations use `unit.SweepAt` instead of `time.Now()` for the
   publisher's `sweepStart`, and set `Snapshot.Attempt/SweepAt` from the unit.
2. **Publish check** (in `PublishSnapshot` after `LockScopeTx`, before the
   publisher): `SELECT … FROM assets_sync_units … FOR UPDATE`, inserting the
   row first if absent (`INSERT … ON CONFLICT DO NOTHING`, then lock). Accept
   only if `attempt > COALESCE(accepted_attempt, 0)` **and** `SweepAt >
   accepted_sweep_at` **and** the snapshot's attempt/sweep equal its run row's.
   Otherwise return typed `ErrStaleAttempt` → nothing written, run `failed`
   with `43101` (I9). Equal or reversed sweep times are ambiguous and rejected
   the same way (clock stepped back on the DB host).
3. **Advance** in the same transaction after the publisher: `accepted_attempt,
   accepted_sweep_at, accepted_run_id, accepted_scope_revision` ← this
   attempt. Empty successes advance it too. It is written whether or not
   recording is enabled and never pruned.
4. **Verify** after the publisher (cheap, always on): every live row of the
   unit has `last_seen_at = SweepAt` (`SELECT count(*) … WHERE deleted_at IS
   NULL AND last_seen_at <> $sweep` must be 0, over the unit's descriptor
   tables), so the publisher used the fenced sweep time.

Scope revision checks in `LockScopeTx` stay. **Rollout:** when a unit row is
first created, `accepted_sweep_at = COALESCE(max(last_seen_at) over all rows of
the unit (live and tombstones), '-infinity')`, so a first 1B attempt must be
newer than anything a pre-1B writer published. Host clocks ahead of the DB
clock by more than one interval would stall that unit until DB time passes
(logged as `43101`; documented). Old binaries must be stopped before the new
one starts (Compose `up` recreates the container; documented in the release
notes); a pre-1B writer cannot be fenced.

Why both token and time: the token orders attempts even with equal clocks;
the time guarantees the prune boundary `last_seen_at < sweepStart` moves
strictly forward, so an accepted attempt can never prune a row a newer
attempt published.

### Expiry: one boundary (I1)

- Planning insert: `started_at = clock_timestamp()`, `expires_at =
  clock_timestamp() + (writer's account timeout + 60 s)`. The writer's own
  configured timeout is used, so processes with different settings stay
  correct. Children copy the head's `expires_at` at admission. Skipped rows
  are inserted terminal (no expiry).
- The engine's deadline is derived from the returned DB values: `deadline =
  host_now + (expires_at − db_started_at) − 60 s`, never from an absolute host
  time. The 60 s margin covers finalisation (5 s) and commit.
- **The formula** `expired(r, t) := COALESCE(r.expires_at, r.started_at +
  sync_timeout + 5 min) <= t` (legacy fallback = today's health bound) is
  shared by display, reaping, child admission, settlement, closure and
  failure finalisation. Only the time `t` differs by use:
  - **Mutations** use fresh `clock_timestamp()` evaluated **after** the
    target row is locked (so lock waits count).
  - **Reads** bind one database **as-of** timestamp per response (N3):
    `as_of = clock_timestamp()` captured once at the start of the read
    transaction and passed as a parameter to every query of that response
    (count, page, planning array, unit detail, summary). The response returns
    `as_of`. A row therefore cannot be `running` in the count and
    `interrupted` in the page; it transitions on the next request.
- **Expiry precedence for run finalisation** (N2). Any write that finalises
  a **running** run — unit success, unit failure, planning success/failure —
  first locks its target row (`SELECT … FOR UPDATE`), then decides in this
  order:
  1. already terminal → no change (the stored row is final);
  2. `expired(r, clock_timestamp())` → the **interruption transition**
     instead, atomically and identical to the reaper's (`status='failed'`,
     `43211`, "sync run interrupted"; a planning head is also closed
     `expired`); a success transition in the publish transaction therefore
     rolls the snapshot back and the outer failure path then records the
     interruption, never an ordinary failure code;
  3. otherwise (`status = 'running'`, and `attempt` matches for units) → the
     requested transition, exactly one row.
  The ordinary failure finaliser (`finishScopedFailure` →
  `runs.Repo.FinishFailed`) follows the same rule, so an expired worker can no
  longer store `43208`/database error over what is an interruption.
  Execution closure of a **successful** open head is a different transition
  with its own rule (lock, then closed check, then expiry; planning status
  never changes): see [Rounds](#rounds-and-execution-closure-i2).
- **Commit semantics.** In the publish transaction the guarded update runs
  after `LockScopeTx` and the target row lock; if it passes, the transaction
  may still roll back (the success is not durable until commit). If commit
  fails or its acknowledgement is lost (R3-1), the engine reconnects and
  resolves the outcome from **the original attempt's own run row**, read with
  `SELECT … FOR UPDATE` (so any in-flight transaction on it has finished):
  - `status = 'success'` with this run's `attempt` → **committed** (settlement
    is atomic with the snapshot, so a terminal success proves the publish).
    A unit fence that has since advanced to a later attempt (`accepted_run_id
    ≠ run`, `accepted_attempt > attempt`) is compatible with that success and
    is not consulted for the decision;
  - `status = 'running'` (confirmed) → not committed; finalised under the
    expiry rule above (failure, or `43211` if expired);
  - any other terminal status → final as stored; reported as that outcome;
  - row missing or unreadable (reconnect fails, read errors) →
    **indeterminate**: nothing is written, the engine logs
    `assets.sync.unit.outcome_unknown` (`run_id`) and returns the safe
    database error; the reaper later settles the row only if it is still
    running and expired.
  The publish is never repeated on reconnect. The reaper never touches a row
  locked by an in-flight transaction (skip locked) and, after commit, sees a
  terminal row.
- **Reaper** (`runs.Repo.ReapExpired`, `SET LOCAL lock_timeout = '2s'`,
  batches of 500, `FOR UPDATE SKIP LOCKED`, repeat until zero), in order:
  1. **Running rows** (`status = 'running' AND expired(r, clock_timestamp())`)
     — unit runs and planning heads still planning — get the interruption
     transition; a planning head is also closed `expired`.
  2. **Open successful heads**: `resource_type = 'planning' AND status =
     'success' AND planned_units IS NOT NULL AND closed_at IS NULL AND
     expired(r, clock_timestamp())` **and no child still `running`** are
     closed `expired` (planning status preserved). Heads whose children are
     not yet settled wait for the next pass.
  Runs at module start (async, never blocking startup), every 5 minutes, and
  before each prune. Terminal rows are never changed. One count log
  (`assets.sync.runs.reaped`), never audit rows.

### Rounds and execution closure (I2)

Engine flow:

1. Insert the planning head (`running`, DB times, `expires_at`).
2. Plan; validate against `unitspec`.
3. One transaction: `PinIdentityTx` + guarded planning finish (`status =
   success`, `planned_units`; expiry precedence applies). Planning failure:
   guarded finish `failed` and closure `planning_failed` in one statement.
4. Units: admitted by guard (below), fetched, published.
5. After the loop, the **execution closure** (N1) — a separate update that
   never touches planning status:
   `SELECT … FROM assets_sync_runs WHERE id = $head FOR UPDATE`, then, if not
   expired at `clock_timestamp()`, `UPDATE … SET closed_at =
   clock_timestamp(), close_reason = $reason WHERE id = $head AND
   resource_type = 'planning' AND status = 'success' AND planned_units IS NOT
   NULL AND closed_at IS NULL` (exactly one row); if expired, the head is left
   for the reaper, which closes it `expired` once its children are settled.
   Reasons: `completed` (every planned identity has a terminal child),
   `stopped_identity`, `stopped_deadline`, `stopped_canceled`,
   `stopped_error`. The closure uses a cancellation-independent context
   (`context.WithoutCancel` + 5 s, like `finishRun`, `sync/engine.go:125-139`)
   so early stops caused by cancellation or deadline still close.
   The closing `UPDATE` stores the head's final counts in the same statement
   (see [Final round counts](#migration-00027_add_sync_units_and_roundssql)),
   as does the reaper's `expired` closure.

**Disabled at worker (43006).** `sync/scoped_engine.go:50-51` is split:
`!row.Enabled` finishes planning `failed` with `CodeAssetsCloudAccountDisabled`
(`43006`, `internal/infra/errors/codes.go:95`); a missing key or GCP project
stays `43205`. `safeProviderError` (`:237-265`) gains an explicit `43006`
case (it would otherwise store `43208`). The stored worker code is asserted
separately from the immediate HTTP response (`43006`/`43010` from the
handler, `module/wire.go:236-261`).

**Child admission guard** (part of the child insert, serialised with
closure): the insert first takes `SELECT … FROM assets_sync_runs WHERE id =
$head FOR SHARE` (conflicts with the closure's `FOR UPDATE`), then requires
the head to be `planning`, `status='success'`, `closed_at IS NULL`, not
expired at `clock_timestamp()` after the lock, with the unit's account,
provider and scope revision, and the identity in `planned_units`. A closure
therefore never races an admission. The partial unique index rejects a second
child for the same identity. A refused admission stops the loop
(`stopped_error`).

**Unit outcome** per planned identity: `ok` / `empty` (success; empty ⊂
succeeded), `failed`, `running`, `interrupted` (expired running, or failed
`43211`), **`pending`** (no child, head open) or **`omitted`** (no child, head
closed; the close reason says why).

**Round state:**

| Head (evaluated at the response's `as_of`) | State | Coverage |
|---|---|---|
| `round_version IS NULL` (any status) | `legacy` | `null` ("recorded before rounds") |
| `skipped` | `skipped` | n/a (`null`) |
| running, not expired | `planning` | `null` |
| running expired, or failed `43211` | `planning_interrupted` | unknown (`null`) |
| `failed` (other codes) | `planning_failed` | unknown (`null`) |
| success, open, not expired | `running` | progress only: succeeded / planned so far |
| success, closed, or open and expired (display as closed `expired` before reaping) | `complete` if every planned identity `ok`/`empty`, else `partial` | succeeded / planned |

Legacy is decided by provenance only; Runs and Health keep showing a legacy
row's factual planning status. `finished_at` of a round: the head's
`finished_at` for skipped/failed/interrupted heads, `closed_at` for closed
heads, the expiry for open expired heads, else null. Before reaping an open
expired head, its `pending` units display as `omitted` (reason `expired`). Coverage is never 1.0 unless every
planned identity has a success child; failed, interrupted and legacy are
always `null`. Example gate: one empty success, one failure, one omitted →
`partial`, 1/3, `empty = 1`, `succeeded = 1`.

### Settlement inside the publish transaction

`PublishSnapshot(ctx, db, deps, unit, snapshot, settlement)` runs, in one
transaction: `LockScopeTx` → fence check → (1B-2 pre-read) →
`snapshot.Publish` → sweep verification → (1B-2 compare and insert) → fence
advance → guarded unit success (`status`, counts). `deps` carries the run
finisher and an optional `PublishObserver` interface defined in `sync`
(nil in 1B-1; implemented by 1B-2), so every task compiles (M4); direct
callers (tests, `providers/*` engine tests) are updated in ②.

Failure handling (I9): errors are classified **before** finalisation outside
the rolled-back transaction: `ErrStaleAttempt` → `43101` with safe text "a
newer sync of this unit already committed"; `ErrIncompleteSnapshot` → `43206`
(unchanged); `ErrRunNotRunning` or any database/recorder error → the existing
safe database error (`asset persistence failed`). `safeProviderError` gains
the `43101` and `43006` cases. The failure finaliser applies expiry
precedence: an expired row gets `43211`; an already terminal row (e.g. reaped)
stays exactly as stored and the engine logs only.

| Crash or failure point | Snapshot | Run | Unit fence |
|---|---|---|---|
| Before publish transaction | previous | `interrupted` (display), then `43211` | unchanged |
| After pin, before planning finish | none | head `planning_interrupted`, then `43211` + closed `expired` | unchanged |
| Inside publish (after prune, after event insert, at guarded update), rollback before commit | rolled back | `failed` with the classified code, or `43211` if expired (finaliser or reaper) | unchanged |
| Commit failed or acknowledgement lost | committed **or** not — decided from the attempt's own locked run row (success = committed; running = not; missing/unreadable = indeterminate) | `success` iff committed; confirmed running → finaliser with expiry precedence; indeterminate → untouched, reaper rule | advanced iff committed (may later be advanced again by a newer attempt) |
| Worker paused after its last child commits, before closure | children final | head closed `completed` by the worker if before expiry, else `expired` by the reaper after expiry; never both | unchanged |

### Duplicates (I3)

- **Scheduled contention only** records a round: one atomic `INSERT` of a
  terminal head (`resource_type='planning'`, `location_type='global'`,
  `location='global'`, `region=''`, `status='skipped'`, DB `started_at =
  finished_at = closed_at`, `close_reason='skipped'`, `planned_units` NULL,
  current `scope_revision`, `trigger='cron'`, `round_version = 1`). No running
  window exists.
- **Manual** busy, disabled and unavailable requests keep `43101`/`43006`/
  `43010` from the handler and create no round (unchanged code path,
  `module/wire.go:236-261`).
- Both health queries already exclude `skipped` (`sync/runs/health.go:156,253`);
  gates assert neither is affected.
- Cross-process duplicates are handled by fencing (above).

### Retention (I4)

- **Runs:** `Prune` deletes **closed roots** only: planning heads with
  `closed_at IS NOT NULL`, no running child, and `GREATEST(head.started_at,
  max(child.started_at)) < cutoff`, in batches of 500 roots per transaction
  (FK removes children). **Legacy rows only** — `round_version IS NULL`
  (pre-1B heads, unit runs and old `instance` skips) — are pruned by
  `started_at < cutoff AND status <> 'running'`; a null parent alone is not
  the criterion, since every new head has one. New terminal skips are closed
  roots and follow the round rule. The cutoff is database time
  (`clock_timestamp() - make_interval(days => $retention)`), replacing the
  host cutoff in `sync/runs/repo.go:185-186`. The reaper runs first. Retention therefore applies to **whole
  rounds by their newest run**: a straddling round is kept until its newest
  run leaves the window, so a successful child inside the window is never
  removed and health's "no success within retention" keeps its meaning
  (documented extension of at most one round). Active rounds are never pruned.
  **Implemented exception (PR 1, see `docs/architecture/inventory.md`
  retention):** prune also never deletes an account's latest non-skipped
  planning head. This is one extra retained outcome, incremental to any
  straddling rounds kept by the rule above, and a retained latest success may
  be older than the configured window. PR 2 change retention must account for it.
- Config validation adds `sync_run_retention_days × 24 h > 2 × sync_timeout`.
- **Unit fences** are never pruned (they are the ordering state).

### API (I5)

Under `/api/v1/assets`, in `sync/runs`, behind `assets:sync:read` then
`assets:resource:read`; whole-account predicate on live accounts; one
read-only `REPEATABLE READ` transaction per request with one bound `as_of`
(N3) used by every query and returned in every response (including
`/sync-runs` and `/sync-health`, whose derived states use it).

#### Latest head: admission order (R3-2)

"Latest" never depends on wall-clock time. Round heads are ordered by their
`id` (`BIGSERIAL`, assigned by `nextval` when the head is inserted, i.e. a
durable database admission order). Per account:

1. if the account has any head with `round_version = 1` (subject to the
   query's skip filter), the latest head is the one with the highest `id`
   among them — **any new head takes precedence over all legacy evidence**,
   whatever their timestamps;
2. only if it has none is a legacy head (`round_version IS NULL`) used, again
   the highest `id`.

Because every 1B head is inserted after the upgrade, rule 1 also holds by
`id` alone; the precedence is stated explicitly anyway and tested. The same
selection is used by `GET /sync-rounds/summary`, `GET /sync-rounds?latest=true`
and the account `last_round` payload. List pages are ordered by `id DESC`
too. `started_at`/`finished_at` are display values only (shown, never
compared for "latest" or ordering).

- `GET /sync-rounds/summary` (N4) — one snapshot over **all** live accounts
  the caller reads whole (no pagination, no Accounts request), optional
  `provider`. Per account it takes the latest **non-skipped** head (by
  [admission order](#latest-head-admission-order-r3-2)) and classifies the account, with this precedence for the account's bucket:

  | Bucket | Condition |
  |---|---|
  | `missing` | no retained non-skipped head |
  | `legacy` | newest non-skipped head has `round_version IS NULL` |
  | `prior_revision` | newest non-skipped head is at an older `scope_revision` than the account |
  | `failed` | `planning_failed` or `planning_interrupted` |
  | `partial` | `partial` |
  | `running` | `planning` or `running` (progress `succeeded/planned` reported separately) |
  | `complete` | `complete` at the current revision |

  Response: `as_of`, `accounts` (denominator), one count per bucket,
  `progress {succeeded, planned}` over running rounds, and
  `newest_complete_at` / `oldest_complete_at` over complete accounts. **Synced
  = `accounts > 0` and `complete = accounts`.** Dashboard tone precedence:
  `failed` > `partial` > `missing`/`prior_revision`/`legacy` ("unknown") >
  `running` > `complete`; running progress is shown next to, never instead
  of, terminal partial coverage. Skips never count. Same function codes and
  whole-account rule as the list.

- `GET /sync-rounds` — `account_id`, `provider`, `state`, `latest` (bool),
  `skipped` (bool, default true), `page`, `size` ≤ 200. Query order: readable
  live accounts → account/provider filters → heads (excluding skipped when
  `skipped=false`) → if `latest`, the latest head per account by
  [admission order](#latest-head-admission-order-r3-2) → derive state and counts → filter `state` → count and page, all in
  one snapshot. There is one derivation: a head's counts are its stored
  final counts when present and are otherwise aggregated live from its
  children (open and legacy heads, heads closed with a running child); both
  feed the same state CASE, and everything time- or revision-dependent
  (expiry at `as_of`, `current_revision`) is still evaluated per request. `latest` includes skips by default (history view). The
  page-first optimisation (select a page of heads, then aggregate children)
  is used only without a `state` filter; with one, a single statement returns
  the page's ids and the filtered total (window count) from the columns the
  state needs (index-only for heads with stored counts), then the page's
  heads are derived by id, all at the same `as_of`. Item: `round_id`, account id/name,
  `provider`, `scope_revision`, `current_revision`, `trigger`, `started_at`,
  `finished_at`, `planning {status, finished_at, error_code}`, `state`,
  `close_reason`, `planned`, `succeeded`, `empty`, `failed`, `running`,
  `interrupted`, `pending`, `omitted`, `coverage` (0..1 | null).
- `GET /sync-rounds/:id` — item + `units` (one per planned identity, plan
  order: identity, region, zone, `state`, `run_id|null`, times, items,
  `error_code`) + `unplanned_runs` (expected empty). Not a visible planning
  head → `40401` alike.
- `GET /sync-runs` gains `round_id`: must name a **visible planning head**
  (otherwise an empty page); matches the head and its children. Items gain
  `parent_run_id` and a derived `state` (`running|interrupted|success|failed|skipped`)
  next to raw `status`.
- `GET /sync-health`: unchanged contract; both CASE expressions
  (`health.go:186-189,247-249`) use the expiry boundary and map `failed` +
  `43211` to `interrupted`.

### False-success fixes (I6)

- **Dashboard** (`Index.vue:191-201`): freshness comes from
  `GET /sync-rounds/summary` (same codes as today's feed, so no new request
  for users who cannot see the feed). Wording: "Synced <time>" only when
  synced (above); "Partially synced: n accounts incomplete" for `partial`;
  failed tone for `failed`; "Unknown (recorded before rounds)" when any
  account is `legacy` (applies even when the old planning row says failed;
  the factual old outcome stays visible in Runs and Health); "Scope changed,
  not yet synced" for `prior_revision`; "Never synced in retention" for
  `missing`; "Running (x / y units)" for `running` only when no terminal
  bucket outranks it. Zero readable accounts → "No visible sync runs"
  (existing text). The raw feed shows derived `state`, so a reaped or expired
  run reads "Interrupted". Both locales.
- **Accounts** (N5): the existing latest-run fields keep their current
  account contract (`assets:account:read` + detail access); their column is
  relabelled "Latest run". The new `last_round {round_id, state, coverage,
  started_at}` (the latest non-skipped head by admission order) is included only when the caller holds **both**
  `assets:sync:read` and `assets:resource:read` **and** `can_view_sync_history`
  (whole-account read) for that row; the handler passes the two function-code
  facts from the request's permission set into the service, and the same rule
  applies to list, detail and every write response reusing the DTO. Limited
  rows keep exactly their six fields. The cell links to the rounds drawer
  under the same rule; the existing Health deep link and its dual check
  (`cloud-accounts/List.vue:280-284`) are preserved unchanged.
- **Runs `round_id` wiring:** `SyncRunListParams.round_id`
  (`api/assets/sync.ts`), read from the URL in `Runs.vue`; when present it
  resets restored in-memory filters and page to defaults, shows a removable
  "Round #id" chip, and clearing it removes it from the URL. Gates cover Back,
  reload and clear, and the false-success cases before and after reaping.

### Sync Center UI, menus and routes

Sections (`views/assets/sections.ts`):

| Group | Section | Permissions |
|---|---|---|
| Inventory `/assets/inventory` | vpcs, firewalls, instances, databases, search | `assets:resource:read` |
| Sync Center `/assets/sync` | accounts | `assets:account:read` |
| | rounds | `assets:sync:read` + `assets:resource:read` (`requireAll`) |
| | runs (Runs \| Health) | `assets:sync:read` + `assets:resource:read` (`requireAll`) |

Rounds and runs keep both codes because their APIs require both (the roadmap's
"S only" shorthand is corrected in the roadmap during ⑦).

- **Gate predicate** `anySectionOpen(sections, has)` (over `canOpenSection`,
  `web/src/utils/section-access.ts:10-17`) replaces the flattened code lists
  for sidebar, dynamic route meta (`meta.sectionGroup` checked in
  `router/guards.ts`) and default section. Kubernetes and Docker keep their
  behaviour.
- **Seed:** `assets` parent `PermissionCode` NULL; `assets.inventory`
  `assets:resource:read`; new `assets.sync` (`menu.assets.sync_center`,
  `/assets/sync`, `assets/SyncCenter`, NULL, after Inventory). Seed updates
  write NULL in place (`seed.go:349-354`); `menu-contract.json` updated. Raw
  `/me/menus` still contains Sync Center for users without access (NULL code);
  the rendered sidebar, dynamic base guard, static sections and redirects are
  tested separately.
- **Routes:** `assets/sync/{accounts,rounds,runs}`; guarded redirects
  (pattern `static-routes.ts:119-128`) keep query and hash:
  `/assets/inventory/accounts`, `/assets/cloud-accounts` → `/assets/sync/accounts`;
  `/assets/inventory/sync-runs`, `/assets/sync-runs` → `/assets/sync/runs`.
  Links updated: accounts last-sync (`cloud-accounts/List.vue:283`), dashboard
  (`Index.vue:69`, `estate.ts:42`). `useSectionNav.ts` gains the `sync` group.
- **Server allowlist** (`internal/infra/webui/webui.go`): add `/assets/sync`
  and its three sections; the table test keeps `/assets/inventory/search`
  (PR #46) and legacy deep links.
- **Rounds page:** URL state (account, provider, state, latest, page, size,
  `round`) documented in `docs/workspace-tabs.md`; drawer per round with units
  (`pending`/`omitted` explained by `close_reason`) and a link to Runs by
  `round_id`; generation token drops late responses.
- **Menu matrix** (gate): none; account only; resource only; sync only (sees
  nothing); sync + resource (Inventory + rounds/runs, no account fetch);
  account + sync without resource (Sync Center › Accounts only); all. Each
  asserts sidebar, first accessible section, active menu, hidden single-section
  switcher and no unauthorised requests.
- **i18n** parity: `menu.assets.sync_center`, `menu.assets.sync_rounds`,
  `assets.sync_rounds.*` (states, close reasons, unit states), dashboard
  summary texts, "Latest run", `43211`.

### Error codes

`43211 CodeAssetsInterrupted` (stored by the reaper, never an API error).
`43101` reused for stale or ambiguous attempts (new safe mapping).
`43006` for a worker finding the account disabled. No new permission codes.

## 1B-2 design: change records

### Migration 00028_create_asset_changes.sql

```sql
CREATE TABLE assets_changes (
  id                   BIGSERIAL PRIMARY KEY,
  cloud_account_id     BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  provider             VARCHAR(16) NOT NULL,
  family               VARCHAR(16) NOT NULL,
  asset_row_id         BIGINT      NOT NULL,
  native_id            TEXT        NOT NULL,
  region               VARCHAR(64) NOT NULL DEFAULT '',
  kind                 VARCHAR(16) NOT NULL,
  evidence             VARCHAR(16) NOT NULL,   -- sweep | local_scope
  changed_fields       TEXT[]      NOT NULL DEFAULT '{}',
  before               JSONB       NULL,
  after                JSONB       NULL,
  projection_version   SMALLINT    NOT NULL,
  previous_observed_at TIMESTAMPTZ NULL,
  observed_at          TIMESTAMPTZ NOT NULL,
  asset_deleted_at     TIMESTAMPTZ NULL,       -- exits: the tombstone written
  recorded_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  source               VARCHAR(16) NOT NULL,
  scope_revision       BIGINT      NOT NULL,
  run_id               BIGINT      NULL,       -- no FK
  round_id             BIGINT      NULL,       -- no FK
  trigger              VARCHAR(16) NULL,
  triggered_by_user_id BIGINT      NULL REFERENCES users(id),
  CONSTRAINT ck_assets_changes_provider CHECK (provider IN ('aws','aliyun','gcp')),
  CONSTRAINT ck_assets_changes_family CHECK (family IN ('instance','vpc','subnet','firewall','database')),
  CONSTRAINT ck_assets_changes_kind CHECK (kind IN ('first_seen','updated','missing_sweep','reappeared','scope_removed','account_deleted')),
  CONSTRAINT ck_assets_changes_source CHECK (
       (source = 'sync' AND kind IN ('first_seen','updated','missing_sweep','reappeared') AND run_id IS NOT NULL AND round_id IS NOT NULL)
    OR (source = 'scope_change' AND kind = 'scope_removed' AND evidence = 'local_scope' AND run_id IS NULL AND round_id IS NULL)
    OR (source = 'account_delete' AND kind = 'account_deleted' AND evidence = 'local_scope' AND run_id IS NULL AND round_id IS NULL)),
  CONSTRAINT ck_assets_changes_exit CHECK (kind NOT IN ('missing_sweep','scope_removed','account_deleted') OR asset_deleted_at IS NOT NULL),
  CONSTRAINT ck_assets_changes_updated CHECK (kind <> 'updated' OR cardinality(changed_fields) > 0)
);
CREATE INDEX idx_assets_changes_asset ON assets_changes(provider, family, asset_row_id, observed_at DESC, id DESC);
CREATE INDEX idx_assets_changes_account ON assets_changes(cloud_account_id, observed_at DESC, id DESC);
CREATE INDEX idx_assets_changes_recorded_brin ON assets_changes USING BRIN (recorded_at);
```

Counts: **41 tables incl. Goose (40 business)**; head 28. Baseline and gap
state live in `assets_sync_units` (00027). `provider + family` names the
table; asset key `provider:family:asset_row_id`.

### Package

`internal/modules/assets/changes` imports `models`, `gorm`, `unitspec` only
and takes scalar context (account ID, provider, revision, run/round IDs,
trigger, actor, observed time) — never `account` or `sync` types (M2). It
provides the `PublishObserver` implementation, the cascade writer and the
pruner.

### Projection v1

| Family | Fields |
|---|---|
| instance | `status` (raw native status); `addresses` (sorted, de-duplicated canonical IPs over all NICs, private and public, IPv4-mapped unmapped, invalid skipped) |
| database | `publicly_accessible` (`true`/`false`/`null` = unknown), `engine_version` |
| vpc, subnet, firewall | none — lifecycle kinds only |

- Addresses use a Go normaliser in `changes` (search keeps its SQL,
  `query/search.go:75-90`); **SQL-parity fixtures** run both over malformed,
  IPv4-mapped, duplicate, hostname and multi-NIC inputs for all six
  instance/database sources (`query/instances.go:46-50`,
  `query/databases.go:64-66`) and compare **canonical sets** (deduplicated,
  sorted), because the search SQL aggregates addresses without enforcing
  unique sorted output (M3).
- "Lifecycle" = the kinds, for all five families. Database status excluded in
  v1 (daily `backing-up`/`maintenance` noise); revisit with measured rates.
- `unknown → known` is `updated` with JSON `null` in `before`.

### Publish algorithm (observer, inside the fenced transaction)

Before the publisher, for **all** descriptor tables of the unit (both network
tables together), keyed by `(table, id)`:

1. Pre-read live rows (projection, `native_id`, `region`, `last_seen_at`).
2. Pre-read **tombstone IDs and their `deleted_at`** in the unit scope (I8;
   no max-ID shortcut). Memory gate includes tombstones.

The publisher is called exactly once. Then:

3. Stream post-live rows per table: in pre-live → compare (changed fields
   only → `updated`); in tombstones → `reappeared`; else → inserted →
   `first_seen` unless the unit is in baseline mode.
4. Remaining pre-live keys must now be tombstoned by this publish: verify with
   one `SELECT id, deleted_at … WHERE id = ANY($keys)` per table (all present
   with `deleted_at IS NOT NULL`) → `missing_sweep` with `asset_deleted_at`.
5. **Reconciliation** (I7): post-live keys = keys with `last_seen_at =
   SweepAt` in the unit predicate (already enforced in 1B-1);
   `|post-live| = Stats.Seen` and `|missing| = Stats.SoftDeleted` summed over
   the unit's tables (AWS and Aliyun combine network counts,
   `providers/aws/provider.go:112`, `providers/aliyun/persist.go:146`). Any
   actual mismatch rolls back with the safe database error and logs
   `assets.sync.changes.inconsistent` (`run_id`, counts only). Valid empty
   sweeps and numeric IDs that overlap between the two network tables
   (maps are keyed by table) must succeed.
   **Predicate binding is proven independently of these checks**, because a
   swapped descriptor reading an empty sibling passes every runtime check
   when the intended unit is also empty: each descriptor's location predicate
   is a `unitspec` function bound from the requested canonical unit
   (account, location type, region/zone), and a table-driven dbtest per
   provider × unit seeds neighbour rows (sibling zone, sibling region, other
   account, GCP global vs regional) and asserts the descriptor selects exactly
   the publisher's prune set — before and after a real publish — and that
   neighbours are neither read nor tombstoned. A deliberately swapped
   predicate must fail that test.
6. Close cursors, then batch-insert (1,000 per statement) and update baseline
   and gap fields.

### Times and intervals (I10)

- `observed_at` = `SweepAt` (sync) or the cascade's DB `clock_timestamp()`.
- `updated`, `missing_sweep`: `previous_observed_at` = pre-read `last_seen_at`.
- `first_seen`: NULL.
- `reappeared`: the exit record of **the current tombstone cycle**. The
  effective gap end `G` is determined **before pairing**: if the unit row has
  `change_gap_started_at` set, this publish is the recovery publish and `G =
  SweepAt`; otherwise `G = change_gap_ended_at` (or `-infinity`). A candidate
  exit must have the same asset, `asset_deleted_at` equal to the tombstone's
  pre-read `deleted_at` (the stored value, read back in step 4 for sweeps and
  set from the cascade's `$now`), and `observed_at > G`. Exactly one
  candidate → `previous_observed_at` = its `observed_at`, `evidence` = its
  evidence (`sweep` after `missing_sweep`; `local_scope` after
  `scope_removed`, meaning local visibility returned, not that the resource
  was absent in the cloud). Zero or more than one (repeated timestamps,
  pruned, recorded during a gap, pre-1B) → NULL and `evidence = sweep`. Never
  matched to an older or ambiguous cycle; on the recovery publish itself all
  pre-gap exits are rejected.
- Cascade exits: `observed_at` = local action time, `evidence = local_scope`,
  `previous_observed_at` = `last_seen_at`.

### Baseline and gaps

- A unit is in **baseline mode** while `assets_sync_units.change_baseline_at`
  is NULL. Baseline mode suppresses only `first_seen`; `updated`,
  `missing_sweep`, `reappeared` are recorded. The first successful publish
  (empty included) sets it; a failed first publish does not.
- **Region removal resets the baseline of that region's units only** (same
  account transaction): new IDs on re-add do not flood `first_seen`; existing
  IDs reactivate as `reappeared` (`local_scope`). Unaffected regions and GCP
  global units keep theirs.
- Rollout: existing units start in baseline mode; existing rows are compared,
  so real updates and disappearances since the last pre-rollout sync are
  recorded; only `first_seen` for that single interval is lost.
- **Kill switch** `assets.change_records_enabled` disables history only (pre-
  reads, inserts, reconciliation). Fencing, completeness, settlement and scope
  checks stay active. Each disabled publish sets `change_gap_started_at =
  COALESCE(change_gap_started_at, SweepAt)`; the first enabled publish sets
  `change_gap_ended_at = SweepAt`, clears the start and is treated as baseline
  for `first_seen`. Exits recorded before `change_gap_ended_at` never bound a
  later `reappeared` (pairing rule above, including on the recovery publish).
- **Disabled cascades:** a region removal or account deletion while recording
  is disabled writes no change rows but sets `change_gap_started_at =
  COALESCE(…, $now)` and resets the baseline on the affected units in the same
  transaction. A disabled removal followed by a re-add with no intervening
  sweep is therefore handled like any gap: the first enabled sweep is a
  baseline for new IDs, and reactivated IDs get `reappeared` with a NULL
  bound.
- Zero diff writes nothing to `assets_changes`.

### Account cascades (M2)

`CascadeSoftDeleteResources` becomes per-table `UPDATE … SET deleted_at = $now
WHERE cloud_account_id = $1 [AND region = ANY($2)] AND deleted_at IS NULL
RETURNING id, <native_id>, region, last_seen_at` (same allowlist, GCP-global
skip, `$now = clock_timestamp()` read once). Rows are fully read and closed
before batch-inserting:

- Region removal: `scope_removed`, `scope_revision` = the **new** revision,
  actor = editor, plus baseline reset for the removed regions' units.
- Deletion: `account_deleted`, `scope_revision` = the locked account's
  revision, actor = deleter.
- `asset_deleted_at = $now`; already deleted rows untouched (no duplicate
  exits). Deletion events are hidden afterwards like their account.

The audit-failure rollback test applies to deletion (transactional audit);
update audit stays after commit (unchanged semantics). Recorder failure rolls
back both.

### Change retention

`assets.change_retention_days` (default **180**, provisional; `0` disables
pruning), daily, independent of runs: batches of 10,000 by `recorded_at` per
transaction until zero. Never touches runs, resources or unit rows.

### Phase 2 read rule (fixed now)

A change row is readable exactly when its asset row is readable through the
family detail with `include_deleted`: live account join,
`Grants.Predicate(family)` on the **current** asset row (`network` covers
`vpc`/`subnet`), soft-deleted assets only for whole-account readers
(`query/repo.go:256-265`). Zero value denies; `System()` only for background
work.

## Health index decision

Measured in PR 1 (task ⑤) before 00027 is final; the before and after
`EXPLAIN (ANALYZE, BUFFERS)` plans are recorded in
`docs/architecture/inventory.md`. Note `cur` is a CTE referenced by both
`DISTINCT ON` branches (`sync/runs/health.go:163-179`), so it is materialised
and a base-table index may not be used at all. The gate compares plans and
timings for (a) current query, (b) the index with `cur` `NOT MATERIALIZED` or
the two branches reading the base table, at 5k/50k; the index (and the query
rewrite) is kept only if "Health, all accounts" p95 at 50k improves ≥ 30% with
no temp spill and insert cost (planning insert, child insert, settlement)
stays < 1 ms each.

## IP search index decision

Defer to Phase 2 (owner: Phase 2 relationships/`Consumer` design). At 50k
rows IP search is 1.01 s p95 (`docs/architecture/inventory.md` Query
measurements). A stored address array would need a column on the **six**
instance/database tables, every instance/database publisher and a backfill,
and CIDR "within" still needs a separate GiST-indexed relation. Phase 2 needs
an address relation for `assets.Consumer` and EIP associations anyway. 1B-2's
Go normaliser is reusable. Triggers to pull forward: > 50k rows in one family
in a real installation or p95 > 1.5 s.

## Acceptance criteria

| Scenario | Must hold (committed rows **and** what operators see) |
|---|---|
| Planning fails / account disabled at worker | Head `failed` (`43006` for disabled), closed `planning_failed`, `planned_units` NULL; round `planning_failed`, coverage unknown; dashboard failed tone; no units, publish, prune, fence advance or change rows |
| Planning interrupted | Display `planning_interrupted` at expiry; reaper sets `43211` and closes `expired`; dashboard never "synced" |
| Process stops mid-round | Committed units `success` with fence advanced; in-flight unit rolled back, `interrupted` → `43211`; unreached `pending` → displayed `omitted` at expiry (before reaping), closed `expired` by the reaper; round `partial`, coverage < 1; dashboard "partially synced" before and after reaping; account `last_round` partial |
| Identity mismatch | Remaining units `omitted` (`stopped_identity`), round `partial`, no prune |
| Stale attempt (an attempt behind an accepted fence: older fetch commits after newer, empty or non-empty winner, recording on or off) | Rejected `43101` with safe text; rows, `last_seen_at`, `deleted_at`, fence and baseline unchanged; no change rows; newer result intact |
| Ordered attempts | Older then newer, committing in order with increasing sweep times, both succeed; equal or reversed sweep times reject the later token (`43101`) |
| Settlement guard fails (expired or reaped) | Snapshot and changes rolled back; expired → `43211`, already terminal → unchanged |
| Late failure of an expired worker (before first reaper pass, after a lock wait) | Stored `43211`, never `43208` or database error |
| Commit fails / acknowledgement lost | Outcome from the attempt's own locked run row; two-connection test: A commits and loses its ack, B commits the next attempt, then A inspects → both `success`, fence on B, A's snapshot not republished; missing evidence → indeterminate, nothing written |
| Latest-head ordering (R3-2) | A later-admitted failed head with a lower `started_at` than an earlier complete head wins (dashboard not "synced"); a future-dated legacy head followed by a current round → the current round is latest and replaces the legacy wording |
| Normal round completion | Head closed `completed` by the worker with planning status still `success`; never later re-closed `expired` |
| Early stop (identity, deadline, cancellation) | Head closed with the stop reason despite cancellation |
| Worker paused after its last child commits | Closed `completed` if it resumes before expiry, else `expired` by the reaper after children settle; never both |
| Running row crosses expiry during a read | Count and page agree (same `as_of`); next request shows `interrupted` |
| Dashboard summary | Synced only when every readable account is `complete` at its current revision; zero accounts, no runs, only skips, scope edit (`prior_revision`), mixed legacy/current, 201 accounts with an older failure last — none reads "synced" |
| Legacy wording | Legacy success, failure and interrupted heads read "Unknown (recorded before rounds)" on the dashboard in both locales; Runs/Health show their factual status; the first current round replaces it |
| Account round cell | Whole-account reader missing `assets:sync:read` or `assets:resource:read` (incl. account-only users) gets no `last_round` and no drawer link, in list, detail and write responses; Health deep link unchanged |
| Scheduled duplicate | One terminal `skipped` round; health unaffected; never success |
| Manual duplicate / disabled | `43101` / `43006` / `43010`; no round |
| Partial unit (`43206`) | No publish, prune, fence advance or `missing_sweep`; stored code `43206` |
| Run prune | Only closed roots wholly older than cutoff; active rounds kept; in-window success never removed; legacy unlinked rows by start; unit fences and change rows untouched |
| Change prune | Only old change rows; reactivation of a pruned-history tombstone → `reappeared` with NULL bound, never `first_seen` |
| Rollout | No `first_seen` flood; first 1B attempt per unit accepted only if newer than existing `last_seen_at` |
| Region removal / re-add | One `scope_removed` per live row in the account transaction; re-add: existing IDs `reappeared` (`local_scope`), new IDs baselined |
| Two exit cycles, disabled window | `reappeared` bound only from the current tombstone's exit, else NULL |
| Zero change | No change rows; run `success`; fence advanced |
| Menus | Matrix above |

## Performance validation plan (I12)

Opt-in harness beside `tests/explain` (`-tags dbtest`, `OPTIMUS_PERF=1`),
PostgreSQL 17-alpine defaults, 4 CPU / 6 GiB Colima, shared buffers warm.

**PR 1 (task ⑤, decides 00027 before merge):** the rounds and storage model
below (3.46 M children), `planned_units` storage decision, rounds list and
summary p95, fence + admission + settlement + closure overhead, reaper and
prune batch duration and lock hold, and the health-index plans. The PR 1
publish path (fenced, nil observer) is measured at N = 1k/5k/50k zero-change
and mass-change as the **baseline** that PR 2 compares against.

**PR 2 (task ⑧):** history overhead (observer on vs off, against the PR 1
baseline), cascades with recording, churn sizing for change retention.

- **Inputs:** one AWS instance unit and one AWS network unit (VPC:subnet 1:4)
  at N = 1,000 / 5,000 / 50,000 live rows plus N tombstones. Each timed
  iteration starts from an identical state restored **outside** the timing
  (truncate + `INSERT … SELECT` from staged copies, then `ANALYZE`), 30
  iterations.
- **Scenarios** (percentages of the starting live set): zero change; mass
  change on instances (100% status flips, 10% address changes, 10% inserted,
  10% missing, 5% of tombstones reactivated); network lifecycle churn only
  (10% inserted, 10% missing); baseline (new unit, N inserts); cascades
  (region removal and account deletion over N). Each with recording on and off.
- **Measurements:** transaction duration p50/p95; **lock wait** of a contender
  `UPDATE cloud_accounts` started via a test seam *after* the publish
  transaction acquires the account lock; Go heap high-water sampled every 1 ms
  from `runtime/metrics` during the call, allocations reported separately;
  WAL bytes from `pg_stat_wal` on an otherwise idle instance; rows and bytes
  (heap, TOAST, indexes) added to `assets_changes`.
- **Budgets** (failure → temp-table compare fallback before 1B-2 merges):

  | | Budget |
  |---|---|
  | Zero change overhead vs off | ≤ 30% or ≤ 500 ms at 50k, whichever larger |
  | Mass change 50k p95 | ≤ 10 s |
  | Lock wait p95 | ≤ transaction p95 + 100 ms; ≤ 2 s at 5k |
  | Heap high-water 50k | ≤ 64 MiB above off |
  | Cascade 50k p95 | ≤ 10 s |
  | 1B-1 fence + settlement overhead (planning insert, child insert, settlement, each) | write overhead p50 < 1 ms (enforced in instrumentation-free runs); p95 recorded, not enforced, because local Colima p95 tracks DB round-trip time; re-measure p95 on a representative host before release |

- **Rounds and storage model:** 20 accounts × 5 regions × 4 AWS types (20
  units per round), 96 rounds/day, 90-day run retention → 172,800 heads and
  3.46 M children; measure heap/TOAST/index size of `assets_sync_runs` with
  `planned_units`, and `GET /sync-rounds` p95 for all, `latest`, `state`,
  `latest + state` and `GET /sync-rounds/summary` with real counts (budget
  ≤ 100 ms each). If `planned_units` storage exceeds 200 MB, PR 1 switches to
  the deduplicated plan table **inside 00027 before merge** (table count then
  recalculated); PR 2 never revisits it. Prune and reaper batches measured
  for duration and lock hold.
- **Change volume model:** daily churn of 2% instance status changes, 0.5%
  address changes, 1% create/delete per unit at the acceptance fleet size;
  record bytes/row (incl. indexes) and project 180 days against **2 GB**;
  shorten the default and retest if exceeded.
- Results go into `docs/architecture/inventory.md` like the 1A table.

## Constraints kept

Read-only cloud; only authoritative, complete, successful, **fenced** sweeps
soft-delete; cron writes runs, fences and change rows, never audit rows;
`credentials.Consumer` untouched; append-only migrations (00027, 00028); every
new read takes `scope.Grants`, zero denies (rounds via
`WholeAccountReadPredicate`, account `last_round` only for whole-account
rows; change records unreadable in 1B); deleted accounts hidden; envelope;
locale parity; permissions via route meta and `v-permission`; API, menu and UI
land together.

## Task breakdown

Each task compiles and passes `make test` on its own; tasks touching handlers
or DTOs run `make swag` + `make swagger-diff`.

**PR 1 (1B-1, through 00027)**

1. **① 00027, `unitspec`, run repo primitives.** Migration; `unitspec` matrix
   wired into `validatePlan`; repo: DB-time inserts with expiry and
   `round_version`, admission guard with head `FOR SHARE`, terminal writes with
   expiry precedence (success, failure, planning, closure), separate closure
   update, `ReapExpired` (two passes), round-aware `Prune` with legacy branch
   and DB cutoff. Head 26 → 27 everywhere listed in Current state (smoke 40
   tables / 39 business; `embed_test` file list, expected slice and 27
   collected), keeping `migrate_tags_observed_test.go:88` at 26. *Gate (I11):* the multicloud
   acceptance test seeds valid linked runs (head + children + skipped) and a
   unit row so every business table is non-empty before downgrade; upgrade
   from 26 with old `running` and `success` rows (legacy fallback expiry);
   downgrade with populated new tables; constraint tests (parent on planning,
   duplicate child, planned list on unit, null or unknown close reason,
   `round_version` values); expiry precedence: two connections, worker paused
   before and after its guarded update, late failure before the first reaper
   pass and after a lock wait, different timeout settings, terminal rows
   unchanged, skip-locked retry; closure: normal completion keeps planning
   `success`, early stop, worker paused after its final child commits (before
   and after reaping), admission vs closure serialisation, reaper pass 2 only
   after children settle; prune: active round kept, straddling round kept
   whole, reversed child time, new heads never caught by the legacy branch,
   legacy rows, DB cutoff; `make test-release`.
2. **② Engine: fencing, rounds, settlement.** Unit `Attempt/SweepAt`; provider
   sweep time and snapshot constructors (`providers/aws/provider.go:92,135`,
   `providers/aliyun/provider.go:56,64-95`, `providers/gcp/provider.go:124,135-183`);
   `PublishSnapshot` with fence, verification, guarded settlement, nil
   `PublishObserver`; closure with cancellation-independent context; scheduled
   atomic skip; disabled-at-worker split (`43006`); `43101`/`43006` mapping;
   reconnect-and-inspect after commit failure; reaper wiring. *Gate (C1, I9):*
   real engine with failpoints after pin, after prune, at guarded update,
   commit failure and lost acknowledgement (incl. the two-connection case: A
   loses its ack, B commits the next attempt, A inspects → both success, fence
   on B, no republish; unreadable row → indeterminate); stale-attempt matrix (an attempt
   behind an accepted fence fails; older-then-newer in order both succeed;
   empty and non-empty winner; equal and reversed timestamps reject the later
   token; DB clock step back simulated by seeding `accepted_sweep_at`; prune
   boundary; recording off); stored codes and safe texts for `43101`, `43006`
   (separately from the HTTP response), `43206`, database error, cancellation,
   already-reaped row; identity stop; deadline; scheduled vs manual duplicate;
   rollout initialisation from existing `last_seen_at`.
3. **③ Rounds API, summary and account payload.** List/detail/summary with
   bound `as_of`, `round_id` head check, derived run `state`, health CASE,
   account `last_round` (both codes + whole-account read). *Gate (I5, N3–N5):*
   403 matrix; whole-account truth table (zero grants, partial, action-only,
   manage-only, deleted account, unreadable ID) on list, detail, summary and
   totals; every state row incl. provenance-based `legacy`; 1/3 example;
   sparse `state` matches across pages, ties, `latest + state`,
   `skipped=false`; latest by admission order (later failed head with lower
   `started_at` wins; future-dated legacy head then current round → current);
   expiry crossing between count and page; summary cases
   (zero accounts, no runs, only skips, scope edit, mixed legacy/current, 201
   accounts with an older failure last); `round_id` of a child or invisible
   head → empty; `last_round` absent for whole-account readers missing either
   code, in list, detail and write responses; limited rows unchanged.
4. **④ Sync Center web, menus, seed, false-success UI.** *Gate:* menu matrix;
   redirects (query, hash, permission); dashboard from the summary for
   skipped, partial, running progress, crash-before-first-unit,
   last-success-of-partial, legacy success/failure/interrupted and first
   current round, before and after reaping, both locales; account cell and
   drawer link gating; Runs `round_id` Back/reload/clear; drawer URL state and
   stale drops; seed upgrade (parent NULL, IDs preserved); webui table incl.
   search and legacy links; `bun run typecheck`, `lint`, `i18n:check`, `test`.
5. **⑤ PR 1 measurements, docs and release checks.** PR 1 part of the
   [performance plan](#performance-validation-plan-i12) incl. the
   `planned_units` storage decision and health-index plans (00027 frozen
   afterwards); fold PR 1 decisions into `docs/architecture/inventory.md`
   (fencing, expiry precedence, rounds, closure, retention, summary,
   measurements, existing gap: units dropped from a plan without a scope
   change are never swept and never in coverage), `platform.md` (menus),
   `docs/workspace-tabs.md` (Sync Center, rounds URL state, Runs `round_id`),
   `docs/testing/inventory.md` (round, fence and reaper checks with operator
   SQL and expected outcomes), configuration doc (retention cross-check),
   roadmap wording ("S + R"), `AGENTS.md` status (head 27); **operator upgrade
   instructions** in the release notes (stop the old binary before starting
   the new one; fences initialise from existing `last_seen_at`; legacy rows
   read "Unknown (recorded before rounds)" until the first round). *Gate:*
   `make lint`, `make test`, `make test-int`, `make swag` + `swagger-diff`,
   `make test-release` at head 27. PR 1 merges here.

**PR 2 (1B-2, through 00028, branched from merged PR 1)**

6. **⑥ 00028 and `changes` package.** Table, descriptors bound from
   `unitspec`, projector, normaliser with canonical-set SQL parity, cascade
   writer, config keys. Head 27 → 28 (smoke 41 / 40; `embed_test` file list,
   expected slice, 28 collected). *Gate:* acceptance test seeds a change row;
   registry ≡ cascade allowlist ≡ `unitspec`; predicate-binding dbtest with
   seeded neighbours per provider × unit (swapped predicate fails); constraints;
   27 → 28 → 27 populated.
7. **⑦ Recording.** Observer in `PublishSnapshot`, reconciliation, baseline
   and gaps, cascades with `RETURNING`, kill switch incl. disabled cascades,
   change prune. *Gate:* per provider × unit through real Fetch → Publish:
   every kind; zero diff; baseline (incl. empty first success, failed first
   publish); tombstone-based reappearance incl. highest-ID tombstone and
   explicit high IDs; interval rules (two exit cycles, repeated timestamps →
   NULL, recovery on the first enabled sweep rejecting pre-gap exits, disabled
   removal + re-add without sweep, pruned history, scope removal and re-add
   with baseline reset only for that region); valid empty sweeps and
   overlapping IDs across network tables succeed, real mismatches roll back;
   recorder error rolls back publish and run (stored code = database error);
   cascades: deletion revision, new revision on removal, audit-failure
   rollback (deletion), recorder rollback (both).
8. **⑧ PR 2 measurements, docs and release.** PR 2 part of the performance
   plan against the PR 1 baseline; churn sizing for retention (2 GB); fold
   change-record decisions, the Phase 2 read rule and the **earliest available
   history date** into `docs/architecture/inventory.md` and the release
   record; `docs/testing/inventory.md` change SQL with expected outcomes;
   configuration doc (`change_retention_days`, `change_records_enabled`);
   `AGENTS.md` status (head 28). *Gate:* `make lint`, `make test`,
   `make test-int`, swagger diff, `make test-release` at head 28. Real-provider
   and operator acceptance recorded separately from fixtures. The spec is
   deleted only after this PR's fold.

Order: ① → ② → ③ → ④ → ⑤ (PR 1 merges) → ⑥ → ⑦ → ⑧ (PR 2 merges). Each task
compiles and passes `make test`; direct `PublishSnapshot` callers are updated
in ②.

## Calls made

1. Two PRs: PR 1 through 00027 (self-contained, with its own measurements,
   docs and release checks), PR 2 from merged PR 1 through 00028; one spec
   kept until both are folded; the earliest history date is recorded.
2. Fencing by DB sequence token plus strictly increasing DB sweep time per
   unit in `assets_sync_units`, independent of runs and recording.
3. One expiry formula from DB-stored `expires_at` (writer-specific), legacy
   fallback; fresh DB time after locks for mutations, one bound `as_of` per
   read response; expiry precedence for every terminal write; bounded
   skip-locked two-pass reaper.
4. Execution closure is a separate update on a successful open planning head,
   serialised with admission (`FOR UPDATE` vs `FOR SHARE`); `pending` vs
   `omitted`; admission guard and unique child index.
5. Only scheduled contention records a (terminal) skipped round.
6. Retention by closed whole rounds; legacy rows by explicit provenance; DB
   cutoff; fences never pruned; change retention independent.
7. Rounds, runs, the summary and the account `last_round` payload require
   `assets:sync:read` and `assets:resource:read` plus whole-account scope.
8. Dashboard freshness from a scoped all-account summary with missing,
   prior-revision and legacy buckets; "synced" only when every account is
   complete at its current revision.
9. Legacy provenance via `round_version`; dashboard reads "Unknown (recorded
   before rounds)" for legacy evidence while Runs and Health keep factual
   outcomes.
10. Change capture via pre-read of live rows **and scoped tombstones**; no
    max-ID inference; predicate binding proven by neighbour-seeded tests.
11. Exit/reappearance paired by stored tombstone `deleted_at`, after the
    effective gap end, unique match or NULL; `evidence` separates cloud
    sweeps from local scope actions; region removal resets baselines of its
    units only.
12. Projection v1 as above; database status excluded.
13. Write-only history in 1B; Phase 2 read rule fixed.
14. IP index deferred to Phase 2; health index only on measured benefit,
    decided in PR 1.

## Resolved decisions

| Question | Decision |
|---|---|
| Change-record read in 1B | Capture only; operator SQL with expected outcomes in `docs/testing/inventory.md` |
| Rounds/runs on `assets:sync:read` alone | No; both codes plus whole-account scope; roadmap shorthand corrected |
| Change retention | 180 days provisional; sized against 2 GB in ⑧, shortened and retested if exceeded |
| Kill switch | History only; fencing, completeness, settlement and scope checks stay on; disabled interval recorded on the unit |
| Account search group | Backlog |
| `account_deleted` events | Keep, under normal retention; deleted accounts stay hidden |
| Database status | Excluded in v1; revisit with measured transition rates and a normalised policy |
| Delivery (ruling 1) | Two PRs as above; spec kept until both are done; history start recorded |
| Legacy dashboard wording (ruling 2) | "Unknown (recorded before rounds)", explicit legacy provenance, distinct from no history and from new skips |

## Open decisions

None blocking. The builder records measured values (storage, index, retention)
in the architecture document and applies the fallbacks named above.

## Left to the builder

- Projector SQL per provider, gorm `Rows()` cursor handling, batch sizes.
- Failpoint seams (test-only, like `healthBetweenReads`,
  `sync/runs/health.go:18`).
- Rounds and summary CTE shape within the ordering fixed in [API](#api-i5).
- How the handler hands the two function-code facts to the account service
  (from the request's permission set, never re-fetched).

## Review resolution

| Finding | Round 1 resolution | Round 2 (re-review) | Round 3 |
|---|---|---|---|
| C1 | `assets_sync_units` + `assets_sync_attempt_seq` in 00027 (task ①); token and DB sweep time at admission, providers use `unit.SweepAt`; check/advance under the account lock, empty successes included, independent of runs and recording; sweep verification; rollout from existing `last_seen_at`, old binaries stopped ([Attempt fencing](#attempt-fencing-c1)) | Resolved; ② gate clarified: only an attempt behind an accepted fence fails, older-then-newer in order both succeed, equal/reversed clocks reject the later token | Resolved; acceptance matrix aligned: ordered attempts both succeed with increasing sweep times (minor) |
| I1 | DB `started_at`/`expires_at` (writer-specific, legacy fallback); guarded single-row updates; skip-locked bounded reaper ([Expiry](#expiry-one-boundary-i1)) | N1–N3 below: expiry precedence for all terminal writes, bound `as_of` for reads, explicit reaper passes | Resolved |
| I2 | `closed_at`/`close_reason`; `pending` vs `omitted`; admission guard; partial unique index; 1/3 example ([Rounds](#rounds-and-execution-closure-i2)) | N1: separate closure update; open expired heads display as closed `expired` before reaping | Resolved; matrix: pending displays as omitted at expiry, before reaping (minor) |
| I3 | Atomic terminal skip for scheduled contention only; manual rejects create no round ([Duplicates](#duplicates-i3)) | Resolved; skip rows carry `round_version = 1` | Resolved |
| I4 | Prune closed roots by newest run; straddling rounds kept whole ([Retention](#retention-i4)) | Legacy branch limited to `round_version IS NULL`; DB cutoff replaces `sync/runs/repo.go:185-186` | Resolved |
| I5 | Accounts → filters → heads → latest → state → count/page; `round_id` must be a visible head ([API](#api-i5)) | Resolved; N3 adds one `as_of` per response | Resolved |
| I6 | Derived run `state`; `43211` in both health CASEs; Runs `round_id` wiring ([False-success fixes](#false-success-fixes-i6)) | N4 summary endpoint replaces paged inference; N5 account payload gating; ruling 2 legacy wording | Resolved |
| I7 | `unitspec` matrix before pinning; region persisted; single publisher call; key-set reconciliation, timestamp and tombstone checks ([Publish algorithm](#publish-algorithm-observer-inside-the-fenced-transaction)) | PR 2: predicate binding proven by neighbour-seeded dbtests independent of runtime checks; valid empty sweeps and overlapping IDs succeed; rollback only on real mismatch | Resolved |
| I8 | Scoped tombstone pre-read replaces max-ID; explicit-ID tests | Resolved | Resolved |
| I9 | Typed `ErrStaleAttempt` → `43101`; persistence errors wrapped; `43206` preserved | Resolved; `43006` worker branch split at `sync/scoped_engine.go:50-51` with explicit sanitizer case, stored code asserted apart from HTTP | Resolved |
| I10 | Exit pairing by tombstone `deleted_at`; `evidence`; region re-add baseline reset ([Times](#times-and-intervals-i10)) | PR 2: effective gap end decided before pairing (recovery publish rejects pre-gap exits); unique match or NULL; disabled cascades set gaps and reset baselines | Resolved |
| I11 | Counts 40/39 then 41/40; all head assertions; populated fixtures | Citation corrected to `migrations/embed_test.go:14,23-27,32` | Resolved |
| I12 | Restored inputs, contender after lock, heap high-water, WAL, storage and churn models | N6: measurements split by PR; PR 1 baseline for PR 2 comparison | Resolved |
| M1 | Base = `main` after #46; search regression kept | Base `ce731b4` | Resolved |
| M2 | Revisions, scalar context, RETURNING closed before writes, audit-rollback scope | Resolved | Resolved |
| M3 | Go normaliser with SQL parity over six sources | Parity compares canonical (deduplicated, sorted) sets | Resolved |
| M4 | `PublishObserver` nil in ②, implemented in ⑦ | "Three lines" dropped; constructor sites cited | Resolved |
| N1 | — | Closure: separate `FOR UPDATE` + conditional update on `planning`/`success`/planned/open head; admission `FOR SHARE`; expiry after lock; reaper closes expired heads only after children settle; cancellation-independent closure context; `close_reason IS NOT NULL` in CHECK; tests for completion, early stop, paused worker before/after reaping ([Rounds](#rounds-and-execution-closure-i2)) | Resolved; finalisation rule limited to running runs, closure cross-referenced (minor) |
| N2 | — | Expiry precedence for every terminal write incl. the failure finaliser; expired rows get the interruption transition; crash table splits rollback-before-commit from commit failure/lost ack with reconnect-and-inspect ([Expiry](#expiry-one-boundary-i1)) | R3-1: lost acknowledgement resolved from the attempt's own locked run row; later fence compatible; missing evidence indeterminate; finalise only a confirmed running attempt; two-connection test with B committing in between ([Expiry](#expiry-one-boundary-i1)) |
| N3 | — | One DB `as_of` bound per read response and returned; fresh `clock_timestamp()` only for mutation guards; crossing-expiry test | Resolved |
| N4 | — | `GET /sync-rounds/summary` over all whole-readable live accounts in one snapshot with `missing`/`prior_revision`/`legacy` buckets, non-empty denominator, current-revision completeness, tone precedence, progress shown separately; listed test cases ([API](#api-i5)) | R3-2: latest head by admission order (head `id`), new heads over legacy evidence, used by summary, latest-only list and account `last_round`; timestamps display-only; tests for a later failed head with lower timestamp and a future-dated legacy head ([Latest head](#latest-head-admission-order-r3-2)) |
| N5 | — | `last_round` and drawer link require both function codes plus whole-account read, in list, detail and write responses; latest-run fields keep their contract; Health deep link unchanged ([False-success fixes](#false-success-fixes-i6)) | Resolved |
| N6 | — | PR 1 ends with task ⑤ (rounds benchmark at 3.46 M children, plan-storage decision inside 00027, fencing/reaper/prune measurements, health-index plans, head-27 release checks, operator upgrade instructions, architecture/configuration/workspace/acceptance docs); PR 2 keeps history overhead, churn sizing, 00028 checks and history docs (task ⑧) | Resolved |
| Ruling 1 | — | Two PRs, spec kept until both done, earliest history date recorded ([Delivery](#delivery-two-pull-requests-ruled)) | Resolved |
| Ruling 2 | — | "Unknown (recorded before rounds)" with `round_version` provenance; factual outcomes kept in Runs/Health; tested for legacy success, failure, interrupted and first current round in both locales | Resolved; legacy precedence now by admission order (R3-2) |
| R3-1 | — | — | See N2 row; operative text in [Expiry](#expiry-one-boundary-i1), crash table and acceptance matrix |
| R3-2 | — | — | See N4 row; operative text in [Latest head](#latest-head-admission-order-r3-2), index `(cloud_account_id, id DESC)` and acceptance matrix |
| R3 minors | — | — | Null-expiry SQL comment no longer implies legacy; finalisation rule scoped to running runs with terminal check first and closure cross-reference; matrix aligned on omitted-at-expiry and ordered attempts |
