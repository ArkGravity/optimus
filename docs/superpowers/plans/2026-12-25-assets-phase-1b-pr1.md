# Assets Phase 1B PR 1 (1B-1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fenced, round-aware asset sync: database-ordered unit attempts,
one database-time expiry boundary, rounds with execution closure, settlement
inside the publish transaction, reaping, round-aware retention, a rounds read
API with a scoped summary, false-"synced" fixes and a Sync Center menu —
through migration 00027, with PR 1's own measurements, docs and release checks.

**Architecture:** 00027 adds `assets_sync_units` (per-unit fence, never
pruned), `assets_sync_attempt_seq` and round columns on `assets_sync_runs`.
A new leaf package `unitspec` owns the provider/unit matrix, canonical
identity and per-unit table descriptors. `sync/runs` owns every run write
(DB-time inserts, guarded terminal writes with one expiry precedence rule,
closure, reaper, prune) and every rounds read (one bound `as_of` per
response). `sync.PublishSnapshot` runs scope lock → fence check → publisher
→ sweep verification → fence advance → guarded unit success in one
transaction. The web moves Accounts and Runs into a new Sync Center
(`/assets/sync`) with a Rounds section; the dashboard reads the scoped
summary. Change records (00028) are PR 2 and out of scope.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, Goose, pgx v5.9.2; Vue 3,
Ant Design Vue, Bun, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-25-assets-phase-1b-design.md`
(binding; "spec §X" refers to its sections; PR 1 = spec tasks ①–⑤ only).
Revision 2 resolves the Codex plan review `tmp/specs/codex-1b-plan-review.md`
(I1–I9, coverage gaps, minors); revision 3 resolves round 2
`tmp/specs/codex-1b-plan-r2.md` (N1–N5 and the partially resolved rows).

**Sequencing decision (I5).** Fencing (Task 3) precedes expiry as a staging
step: its `InsertUnit` links a child to a planning head without the round
guard, and only legacy-style heads exist then. **Task 4 moves plan
serialisation and the full admission guard together with DB-time expiry**,
so no commit ever writes a `round_version = 1` successful head without
`planned_units`. Task 5 adds closure, skips and the disabled split on top.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

- One migration, `migrations/00027_add_sync_units_and_rounds.sql`, exactly the
  spec §Migration SQL (sequence, table, seven columns, four CHECKs,
  `uq_assets_sync_runs_child_unit`, `idx_assets_sync_runs_rounds`,
  `idx_assets_sync_runs_running`); Down drops all of it. 40 tables incl.
  Goose (39 business), head 27; `cmd/optimus/migrate_tags_observed_test.go:88`
  stays at 26. 00027 may change only in Task 14 (health index, plan table) and
  is frozen when PR 1 merges.
- `close_reason` ∈ `completed|stopped_identity|stopped_deadline|stopped_canceled|stopped_error|planning_failed|skipped|expired`.
  `round_version = 1` on every row written by 1B (heads, units, skips);
  `NULL` = legacy provenance, never inferred from a null plan or expiry.
- `planned_units` element `resource_type/location_type/location/region`
  (region `''` for global), sorted; identity = first three segments. Zone is
  the location of zone units. Elements are always **derived** from validated
  unit fields (`unitspec.Element`), never accepted as independent input.
- Matrix: aws, aliyun → `instance|network|database|security_group` on
  `region`; gcp → `network|firewall` `global`, `subnet|database` `region`,
  `instance` `zone` with `zone = region + "-" + suffix`, suffix non-empty and
  without `-`.
- Expiry: `expired(r, t) := COALESCE(r.expires_at, r.started_at + sync_timeout + 5 min) <= t`.
  Planning `expires_at = clock_timestamp() + (writer's account timeout + 60 s)`;
  children copy the head's at admission; skips have none. Mutations evaluate
  `t = clock_timestamp()` **after** locking the target row; reads bind one
  `as_of = clock_timestamp()` per response and return it. No host clock in
  any ordering, expiry or retention decision for new rows.
- Expiry precedence for finalising a running run: lock row → terminal: no
  change → (units) attempt ≠ expected: no change, `ErrAttemptMismatch` →
  expired: interruption transition (`status='failed'`, `error_code=43211`,
  `error='sync run interrupted'`, planning heads also `closed_at`,
  `close_reason='expired'`) → else requested transition, exactly one row.
- Fencing: accept only `attempt > COALESCE(accepted_attempt,0)` **and**
  `SweepAt > accepted_sweep_at` **and** unit, snapshot and settlement carry
  the same run's attempt and sweep time as the run row; otherwise
  `ErrStaleAttempt` → stored `43101`, safe text
  `a newer sync of this unit already committed`. First unit row:
  `accepted_sweep_at = COALESCE(max(last_seen_at) over live and tombstoned rows of the unit, '-infinity')`.
  The comparison is done **in SQL** (returns a boolean); Go never orders
  against the sentinel. Fences never pruned.
- Stored codes: `43101` stale/ambiguous attempt; `43006` account disabled at
  worker load (`CodeAssetsCloudAccountDisabled`); `43205` missing key/GCP
  project or later scope change; `43206` incomplete snapshot; `43211`
  interrupted (new `CodeAssetsInterrupted`, stored only, never an API error);
  persistence / `ErrRunNotRunning` → `apperr.CodeDBError` (10002),
  `asset persistence failed`.
- Reaper: `SET LOCAL lock_timeout = '2s'`, batches of 500,
  `FOR UPDATE SKIP LOCKED`, repeat until zero; pass 1 running expired rows,
  pass 2 open successful expired heads with no running child; at module start
  (async), every 5 minutes, before each prune; one log
  `assets.sync.runs.reaped`; never audit rows.
- Prune: closed roots with no running child and
  `GREATEST(head.started_at, max(child.started_at)) < cutoff`, 500 roots per
  transaction; legacy rows (`round_version IS NULL`) by
  `started_at < cutoff AND status <> 'running'`; cutoff
  `clock_timestamp() - make_interval(days => $retention)`. Config:
  `sync_run_retention_days × 24h > 2 × sync_timeout` (strict). Exception
  (see `docs/architecture/inventory.md`): an account's latest non-skipped
  planning head is never pruned; it is one extra outcome incremental to any
  straddling rounds, and a retained latest success may be older than the
  window. PR 2 must carry this forward.
- Reads: `/sync-rounds*` and `/sync-runs` behind `assets:sync:read` then
  `assets:resource:read`, `WholeAccountReadPredicate`, live accounts,
  read-only `REPEATABLE READ`, `size ≤ 200`. Latest head = after the skip
  filter, highest `id` among `round_version = 1` heads, else highest legacy
  `id`; timestamps are display-only. Every read takes `scope.Grants`; zero
  value denies with **no repository data SQL** (the repository short-circuits).
  Every successful collection response still carries a real DB `as_of`: for
  such empty responses the service obtains it with one
  `SELECT clock_timestamp()` (`runs.Repo.Now`). Applies to `/sync-rounds`,
  `/sync-rounds/summary`, `/sync-runs` and `/sync-health`; detail of an
  invisible head is `40401`. No new permission codes.
- Logs: `assets.sync.unit.outcome_unknown` (`run_id`), `assets.sync.runs.reaped`
  (counts). Never raw SQL/SDK text. Cron writes no audit rows.
- Web: zh-CN/en-US parity; lowercase kebab-case paths; permissions via route
  meta and `v-permission`; API, menu and UI in this PR; code comments English.
- Environment: before any dbtest run `colima status`, `docker info`,
  `kubectl cluster-info` succeed on the `colima` contexts; then
  `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
- Commands (Makefile sets `TMPDIR`/`GOCACHE` under `tmp/`; for direct
  `go test` prefix `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache`). Unit:
  `go test -race -count=1 <pkg> -run <re>`. Dbtest:
  `go test -tags dbtest -race -count=1 <pkg> -run <re>`. **`make test` excludes
  dbtest**, so every task from Task 2 on also runs the regression gate
  `go vet -tags dbtest ./... && go test -tags dbtest -race -count=1 ./internal/modules/assets/... ./cmd/optimus/...`
  (earlier fence, engine and round dbtests rerun after Tasks 4–7).
  Handler/DTO tasks run `make swag && make swagger-diff`. Lint with
  `GOTOOLCHAIN=go1.25.0 make lint` when local Go > 1.25.
- Commit only with operator authorization for this branch; conventional
  messages as given per task.

## Review Focus

1. **Unit dropped from a plan without a scope change** (provider stops
   reporting a zone): it must not appear in the new round's coverage, its
   fence stays untouched and its rows are never pruned by that round —
   test in Task 8 (`TestRoundsDroppedUnitNotInCoverage`); documented gap in Task 15.
2. **Host clock far from DB clock** (±1 h): the engine deadline comes only
   from `expires_at − started_at`, so a skewed host neither expires a round
   early nor overruns it — tests in Task 4 (`TestRoundDeadlineIgnoresHostSkew`,
   `TestEngineHostSkew`).
3. **Region removed or account deleted mid-round:** remaining units of that
   region fail `43205` without prune or fence advance, the head still closes,
   and the summary reports `prior_revision` (or hides a deleted account) —
   tests in Task 5 (`TestRoundScopeChangeMidRound`) and Task 9.
4. **Location values that break the element encoding** (`/` in a location or
   region, empty region on a regional unit, GCP zone with a two-dash suffix):
   rejected by `unitspec.Validate` before pinning; `ParseElement(Element(u))`
   round-trips for every valid unit — test in Task 2 (`TestElementRoundTrip`).
5. **Process restart leaves an open head while a new round starts** (in-memory
   account lock lost): the old head admits no child after expiry, the new
   round runs, latest = new head, reaper closes the old one `expired` — test in
   Task 7 (`TestReapStaleHeadAfterRestart`), surfaced in Task 9 and Task 13.

---

### Task 1: Migration 00027, models and head 26 → 27 (spec ①, schema)

**Files:**
- Create: `migrations/00027_add_sync_units_and_rounds.sql`, `cmd/optimus/migrate_sync_rounds_test.go`
- Modify: `internal/models/assets.go:124-145` (+ new `AssetsSyncUnit`), `migrations/embed_test.go:14,32`,
  `cmd/optimus/migrate_test.go:29`, `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,217-233,249`,
  `cmd/optimus/migrate_multicloud_test.go:174`, `scripts/release/smoke.py:207-208`, `scripts/release/test_release.py:260-261`

**Interfaces:**
- Produces (Go, `internal/models`):
```go
// AssetsSyncRun gains (pointers so gorm writes NULL, never '{}' or 0):
ParentRunID  *uint64      `gorm:"column:parent_run_id"`
PlannedUnits *StringArray `gorm:"column:planned_units;type:text[]"`
Attempt      *int64       `gorm:"column:attempt"`
ExpiresAt    *time.Time   `gorm:"column:expires_at"`
ClosedAt     *time.Time   `gorm:"column:closed_at"`
CloseReason  *string      `gorm:"column:close_reason;size:24"`
RoundVersion *int16       `gorm:"column:round_version"`

type AssetsSyncUnit struct {
    CloudAccountID uint64 `gorm:"primaryKey;autoIncrement:false"`
    ResourceType, LocationType, Location string `gorm:"primaryKey"`
    Region, Zone string
    AcceptedAttempt *int64; AcceptedSweepAt time.Time; AcceptedRunID *uint64; AcceptedScopeRevision *int64
    ChangeBaselineAt *time.Time; ChangeBaselineRunID *uint64; ChangeGapStartedAt, ChangeGapEndedAt *time.Time
}
func (AssetsSyncUnit) TableName() string { return "assets_sync_units" }
```

- [ ] **Step 1: Write failing dbtests** in `cmd/optimus/migrate_sync_rounds_test.go`:
  - `TestMigrateSyncRoundsUpgradeFrom26`: at 26 insert legacy `running` and `success` runs (planning + unit + old `instance` skip); `up` → head 27, `round_version IS NULL`, `expires_at IS NULL`, `closed_at IS NULL` on all; `assets_sync_units` exists with PK `(cloud_account_id, resource_type, location_type, location)`; both partial indexes exist (`pg_indexes.indexdef` contains `WHERE (resource_type = 'planning'` / `WHERE (status = 'running'`); `assets_sync_attempt_seq` exists.
  - `TestMigrateSyncRoundsConstraints` (table): child with `resource_type='planning'` and `parent_run_id` → `ck_assets_sync_run_parent`; second child same `(parent, rt, lt, location)` → `uq_assets_sync_runs_child_unit`; `planned_units` on a unit run or `'{}'` on planning → `ck_assets_sync_run_planned`; `closed_at` without reason, reason without `closed_at`, reason `'done'`, closed unit run → `ck_assets_sync_run_closed`; `round_version = 2` → `ck_assets_sync_run_version`; valid head + child + skipped head insert OK; deleting the head cascades children.
  - `TestSyncRunModelWritesNulls`: gorm `Create(&models.AssetsSyncRun{...})` stores `planned_units IS NULL`, `attempt IS NULL`, `round_version IS NULL`.
  - `TestMigrateSyncRoundsDownPopulated`: populated head/child/unit rows; `down` to 26 → table, sequence, both indexes, constraints and seven columns gone; legacy columns intact.
  - Acceptance: `TestFreshBaselinePopulatedDownAndReinitialize` seeds a valid head + 2 children + skipped head and one `assets_sync_units` row so all **39** business tables are non-empty before downgrade; head assertions `26`→`27` in the files listed; `embed_test` names list gains `"add_sync_units_and_rounds"` and `require.Len(t, collected, 27)`; `smoke.py` expects `"40"` tables / `"27"` head with message "fresh baseline must contain 39 business tables and Goose head 27"; `test_release.py` fake prints `40` / `27`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./cmd/optimus ./migrations -run 'TestMigrateSyncRounds|TestSyncRunModelWritesNulls|TestEmbeddedFreshBaselineLayout|TestFreshBaselinePopulated|TestMulticloud'` → FAIL (no 00027, head 26).
- [ ] **Step 3: Implement** the migration verbatim from spec §Migration and the model fields above.
- [ ] **Step 4: Run** the Step 2 command, `make test`, `make test-release` → PASS.
- [ ] **Step 5: Commit** `feat(assets): migration 00027 sync units and rounds`

#### Task 1 addendum (revision 2; forward to the running Task 1 implementer)

Same task, same commit scope (`feat(assets): migration 00027 sync units and rounds`);
adds assertions and one model change only.

- **Index verification by catalog, not rendering.** In
  `TestMigrateSyncRoundsUpgradeFrom26` replace the `indexdef` substring checks
  with a helper `indexShape(t, db, name) (unique bool, keys []string, desc []bool, pred string)`
  reading `pg_index` / `pg_attribute` (key order from `indkey`, DESC from
  `indoption`) and `pg_get_expr(indpred, indrelid)`. Expected predicate text
  is obtained by creating the same partial index on
  `CREATE TEMP TABLE ref (LIKE assets_sync_runs)` and comparing
  `pg_get_expr` outputs. Assert:
  `uq_assets_sync_runs_child_unit` unique, keys `parent_run_id, resource_type, location_type, location`, predicate `parent_run_id IS NOT NULL`;
  `idx_assets_sync_runs_rounds` keys `cloud_account_id, id` with `id` DESC, predicate `resource_type = 'planning'`;
  `idx_assets_sync_runs_running` keys `expires_at, id`, predicate `status = 'running'`.
  `TestMigrateSyncRoundsDownPopulated` asserts all three names absent after Down.
- **Tagged selector** for Step 2/4 becomes
  `go test -tags dbtest -race -count=1 ./cmd/optimus ./migrations -run 'TestMigrateSyncRounds|TestSyncRunModelWritesNulls|TestSyncUnitModelInfinity|TestEmbeddedFreshBaselineLayout|TestFreshBaselinePopulated|TestMulticloud|TestRunGoose_UpAppliesAllMigrations|TestNativeAssetMigrationsPreserveAWSAndDowngradeOnlyOwnTables'`.
- **`-infinity` sentinel (I6).** pgx v5.9.2 returns nonfinite timestamps as
  strings, so `AssetsSyncUnit.AcceptedSweepAt` is
  `pgtype.Timestamptz` (`github.com/jackc/pgx/v5/pgtype`, `gorm:"column:accepted_sweep_at;not null"`),
  not `time.Time`. New dbtest `TestSyncUnitModelInfinityRoundTrip`: insert a
  unit row with `accepted_sweep_at = '-infinity'` by SQL; gorm `First` →
  `Valid`, `InfinityModifier == pgtype.NegativeInfinity`; save a finite value
  through gorm → SQL reads it back finite and equal (µs).

### Task 2: `unitspec` matrix and plan validation (spec §Shared unit matrix)

**Files:**
- Create: `unitspec/unitspec.go`, `unitspec/descriptors.go`, `unitspec/unitspec_test.go`, `account/cascade_unitspec_test.go`, `sync/validate_plan_dbtest_test.go`
- Modify: `sync/scope.go:49-97` (`validatePlan` delegates), `account/repo.go:265-284` (targets → package var `cascadeTargets`)

**Interfaces:**
- Produces (`unitspec` imports `models`, `resource` only):
```go
type Unit struct{ Provider, ResourceType, LocationType, Location, Region, Zone string }
var ErrInvalid = errors.New("unit outside the provider unit matrix")
func Validate(u Unit) error           // matrix, region/zone rules, no '/' in any segment, region required unless global
func Identity(u Unit) string          // "rt/lt/location"
func Element(u Unit) string           // "rt/lt/location/region"
func ParseElement(s string) (Unit, error) // Provider empty; Zone = Location when lt = "zone", else empty
func SortedElements(us []Unit) []string
type Descriptor struct{ Table, Family, NativeIDColumn string; Global bool }
func Descriptors(provider, resourceType string) []Descriptor // aws/aliyun network → vpc + subnet/vswitch tables
func LocationPredicate(d Descriptor, accountID uint64, u Unit) (string, []any)
    // = publisher prune scope: region units "cloud_account_id = ? AND region = ?";
    // gcp zone "cloud_account_id = ? AND zone = ?"; gcp global "cloud_account_id = ?"
func Tables() []string // the 15 asset tables
```
- Produces (`account`): `var cascadeTargets = []cascadeTarget{...}` (same 15 models, same order, `global` flag) used by `CascadeSoftDeleteResources`.

- [ ] **Step 1: Write failing tests**
  - `TestValidateMatrix` (table over the full cross product of providers × `instance|network|database|security_group|subnet|firewall|planning` × `region|zone|global`): exactly the matrix passes; every other combination → `ErrInvalid` (incl. aws/aliyun `subnet`/`firewall`, gcp `instance` on `region`, gcp `network` on `region`); gcp zone `us-central1-a` with region `us-central1` OK; `us-central1-a-b`, `us-central1-`, `europe-west1-b` with region `us-central1` → `ErrInvalid`.
  - `TestElementRoundTrip`: for each valid unit `ParseElement(Element(u))` equals u with Provider cleared (Zone = Location for zone units); location or region containing `/`, regional unit with empty region → `ErrInvalid`; `SortedElements` sorted; global units carry `''` region (`network/global/global/`).
  - `TestDescriptorsExact` (table, one row per matrix entry): exact `[]Descriptor` (table, family, native-ID column, `Global`) — e.g. aws `network` → `aws_vpcs` (`vpc`) + `aws_subnets` (`subnet`); gcp `network` → `gcp_networks` global; union equals `Tables()`; `LocationPredicate` SQL and args for each of the three shapes.
  - `TestCascadeAllowlistMatchesUnitspec` (account pkg): table names of `cascadeTargets` (via gorm `Statement.Parse`) equal `unitspec.Tables()` as sets; `global` true exactly for `gcp_networks`, `gcp_firewalls`.
  - `TestValidatePlanRejectsUnproducedUnits` (dbtest, real engine, fake provider returning an AWS plan with a `subnet` unit): planning stored `43205`; the previously unpinned account still has `external_account_id = ''` (pin never ran).
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/unitspec/ ./internal/modules/assets/account/ -run 'Validate|Element|Descriptors|CascadeAllowlist'` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/ -run ValidatePlanRejects` → FAIL.
- [ ] **Step 3: Implement** `unitspec`; `validatePlan` keeps its key/budget/enabled-region/duplicate checks and replaces the type/location switches with `unitspec.Validate`.
- [ ] **Step 4: Run** Step 2 commands, `make test` and the dbtest regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): shared unit matrix for sync plans`

### Task 3: Attempt fencing and DB sweep time (spec §Attempt fencing; staging step, see I5)

**Files:**
- Create: `sync/fence.go`, `sync/fence_dbtest_test.go`, `sync/fence_engine_dbtest_test.go`
- Modify: `sync/contracts.go` (Unit, Snapshot), `sync/scope.go` (`PublishSnapshot`), `sync/scoped_engine.go:42,87-103,118-143,237-265` (parent ID threaded through the loop into `runUnit`, `safeProviderError`), `sync/runs/repo.go` (`InsertUnit`), `providers/aws/provider.go:92,135`, `providers/aliyun/provider.go:56,64-95`, `providers/gcp/provider.go:124,135-183`; direct `PublishSnapshot` callers and fake snapshots: `sync/scoped_engine_test.go:104,137,224,400`, `providers/aliyun/tags_dbtest_test.go:52-56`, `providers/aliyun/engine_test.go:165-190`, `providers/gcp/families_engine_test.go:156-159`, other `sync/*_test.go`

**Interfaces:**
- Consumes: `unitspec.Descriptors`, `unitspec.LocationPredicate`, `unitspec.Element`, `models.AssetsSyncUnit`.
- Produces:
```go
// sync/contracts.go
type Unit struct{ /* existing */; Attempt int64; SweepAt time.Time }
type Snapshot struct{ /* existing */; Attempt int64; SweepAt time.Time }
// sync/fence.go
var ErrStaleAttempt = errors.New("a newer sync of this unit already committed")
func checkFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error
    // INSERT … ON CONFLICT DO NOTHING (rollout init), then one SELECT … FOR UPDATE returning
    // the boolean (attempt > COALESCE(accepted_attempt,0) AND $sweep > accepted_sweep_at)
func verifySweepTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot) error // count(live AND last_seen_at <> SweepAt) = 0
func advanceFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error
var fenceInitObserved func(tx *gorm.DB) // test seam inside the tx after the rollout insert
// sync/scope.go (final signature; deps.Runs becomes mandatory in Task 6)
type Settlement struct{ RunID uint64; Attempt int64; SweepAt time.Time }
type PublishObserver interface {
    BeforePublish(ctx context.Context, tx *gorm.DB, unit Unit) error
    AfterPublish(ctx context.Context, tx *gorm.DB, unit Unit, stats Stats) error
}
type UnitSettler interface {
    FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error
}
type PublishDeps struct{ Runs UnitSettler; Observer PublishObserver } // Observer nil in PR 1
func PublishSnapshot(ctx context.Context, db *gorm.DB, deps PublishDeps, unit Unit, snap Snapshot, s Settlement) (Stats, error)
// sync/runs/repo.go (runs may import the leaf unitspec)
type UnitRequest struct{ ParentRunID, CloudAccountID uint64; Provider string; ScopeRevision int64; ResourceType, LocationType, Location, Region, Zone, Trigger string; TriggeredByUserID *uint64 }
type UnitRun struct{ ID uint64; Attempt int64; StartedAt time.Time; ExpiresAt *time.Time }
var ErrAdmissionRefused = errors.New("round head refused the unit")
func (r *Repo) InsertUnit(ctx context.Context, req UnitRequest) (UnitRun, error)
```
`InsertUnit` in this task: one `INSERT … SELECT nextval('assets_sync_attempt_seq'), date_trunc('microseconds', clock_timestamp()), h.expires_at, …, 1 FROM assets_sync_runs h WHERE h.id = $parent AND h.resource_type = 'planning' RETURNING id, attempt, started_at, expires_at`; zero rows → `ErrAdmissionRefused` (Task 4 replaces the WHERE with the full guard). `PublishSnapshot` first requires `unit.Attempt == snap.Attempt == s.Attempt` and equal `SweepAt` (else `ErrStaleAttempt`), then in the tx: `LockScopeTx` → `checkFenceTx` (also compares `s` with the run row's `attempt, started_at`) → `Observer.BeforePublish` (nil-safe) → `snap.Publish` → `verifySweepTx` → `Observer.AfterPublish` → `advanceFenceTx`. Success is still finished outside the tx in this task.

- [ ] **Step 1: Write failing dbtests.** Helper-level (`sync/fence_dbtest_test.go`, call `PublishSnapshot` directly; assert rollback only — the helper never finalises runs). Each attempt uses its **own successful planned head** (Task 1's unique child index forbids two attempts of one identity under one head):
  - `TestFenceStaleAttemptRejected`: A (a1, t1) and B (a2 > a1) admitted under heads H1, H2; B publishes empty → OK; A publishes non-empty → `errors.Is(err, ErrStaleAttempt)`; rows, `last_seen_at`, `deleted_at` and the unit row (`accepted_attempt = a2`, `accepted_run_id = B`) unchanged. Repeat with a non-empty winner.
  - `TestFenceOrderedAttemptsBothSucceed`: A then B in order with increasing sweep times → both OK; fence on B.
  - `TestFenceEqualOrReversedSweepRejected`: seed `accepted_sweep_at` = B's `started_at` (equal) and `+1s` (DB clock stepped back) → rejected.
  - `TestFencePruneBoundaryMovesForward`: after A accepted, a row with `last_seen_at = A.SweepAt` is deleted by B only if absent from B's snapshot.
  - `TestFenceRolloutInitFromLastSeen`: live and tombstoned rows with max `last_seen_at = T`; inside the tx (`fenceInitObserved`) the new unit row has `accepted_sweep_at = T`; sweep ≤ T → rejected and, after rollback, **no unit row remains**; > T accepted and the initial value is overwritten by the attempt's sweep; empty unit → initial `-infinity` (read as text in SQL), first attempt accepted; neighbour rows (other region, other account, sibling zone, GCP global vs regional) do not affect `T`.
  - `TestFenceSettlementMismatch` (table): snapshot token ≠ run row; matching token with wrong `SweepAt`; settlement `RunID` of another run → `ErrStaleAttempt`, no publish, no fence change.
  - `TestVerifySweepRejectsForeignTimestamp`: test publisher writing host time → error, rollback.
  - `TestFenceEmptySuccessAdvances`: empty publish advances `accepted_attempt`, `accepted_sweep_at`, `accepted_run_id`, `accepted_scope_revision`.
- [ ] **Step 2: Write failing engine-level dbtests** (`sync/fence_engine_dbtest_test.go`, real engine, fake provider): stale unit stored `error_code = 43101`, `error = 'a newer sync of this unit already committed'`; foreign-timestamp publisher stored `10002`; first-ever empty and first-ever populated unit succeed through the engine; one stale unit does not prevent later units of the same round from publishing.
  Provider unit tests (`providers/{aws,aliyun,gcp}/provider_test.go`): `Fetch` passes `unit.SweepAt` as publisher `sweepStart` and copies `Attempt/SweepAt` into the snapshot (host clock never consulted). `TestSafeProviderErrorStale`: `ErrStaleAttempt` → `43101`, key `assets.sync.busy`, message above.
- [ ] **Step 3: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/ -run 'Fence|VerifySweep'` and `go test -race -count=1 ./internal/modules/assets/providers/... ./internal/modules/assets/sync/ -run 'Fetch|SafeProviderErrorStale'` → FAIL.
- [ ] **Step 4: Implement** per Interfaces; the planning run ID is passed from `runScopedAccount` through the loop to `runUnit`; existing fakes and raw publisher calls supply DB sweep times (from `InsertUnit` or a seeded run) and real run metadata.
- [ ] **Step 5: Run** Step 3 commands, `make test` and the dbtest regression gate → PASS.
- [ ] **Step 6: Commit** `feat(assets): fence unit attempts by DB token and sweep time`

### Task 4: DB-time expiry, guarded terminal writes, plan serialisation and admission guard (spec §Expiry, §Rounds admission)

**Files:**
- Create: `sync/runs/expiry.go`, `sync/runs/expiry_dbtest_test.go`, `sync/runs/admission_dbtest_test.go`, `sync/round_deadline_test.go`, `sync/expiry_engine_dbtest_test.go`
- Modify: `sync/runs/repo.go` (`InsertPlanning`, `FinishUnitFailed`, `FinishPlanningFailed`, `FinishPlanningSuccessTx`, `InsertUnit` guard), `sync/runs/repo_test.go:29-54,69-81,168-191` (migrated to the new methods with their item, total and snapshot assertions preserved; old `Insert` and `insertRun` stay until Task 5 converts the skip path, `Finish` and the success `finishRun` caller stay until Task 6), `sync/scoped_engine.go:38-104` (planning insert, plan list, pin + planning success in one tx, deadline, failure finaliser), `sync/engine.go:125-139` (`finishRun` → outcome-aware), `internal/infra/errors/codes.go` (`CodeAssetsInterrupted Code = 43211`), `errs/codes.go` (alias + `KeyInterrupted = "assets.provider.interrupted"`), `module/wire.go:85` (`runs.NewRepo(in.DB).WithLegacyBound(accountTimeout + healthRunningGrace)`), locales (`error.43211`)

**Interfaces:**
- Consumes: `unitspec.SortedElements`, `unitspec.Element`.
- Produces:
```go
// sync/runs/expiry.go
const ExpiryMargin = 60 * time.Second
const DefaultLegacyBound = 20 * time.Minute // DefaultAccountTimeout + 5 min
func (r *Repo) WithLegacyBound(d time.Duration) *Repo
func (r *Repo) expiredSQL(alias, at string) (string, []any) // COALESCE(alias.expires_at, alias.started_at + make_interval(secs => ?)) <= at
type Outcome int
const ( OutcomeApplied Outcome = iota; OutcomeInterrupted; OutcomeAlreadyFinal; OutcomeDeferred )
var ErrRunInterrupted = errors.New("sync run expired before finalisation")
var ErrAttemptMismatch = errors.New("sync run belongs to another attempt")
var beforeGuardedLock, afterGuardedUpdate func(id uint64) // test seams
// sync/runs/repo.go
type PlanningRequest struct{ CloudAccountID uint64; Provider string; ScopeRevision int64; Trigger string; TriggeredByUserID *uint64; Timeout time.Duration }
type Head struct{ ID uint64; StartedAt, ExpiresAt time.Time }
func (r *Repo) InsertPlanning(ctx context.Context, req PlanningRequest) (Head, error)       // round_version 1, location global
func (r *Repo) FinishUnitFailed(ctx context.Context, runID uint64, attempt int64, req FinishRequest) (Outcome, error) // attempt verified under lock
func (r *Repo) FinishPlanningFailed(ctx context.Context, headID uint64, req FinishRequest) (Outcome, error) // also closes 'planning_failed' (or 'expired' when interrupted)
func (r *Repo) FinishPlanningSuccessTx(ctx context.Context, tx *gorm.DB, headID uint64, planned []string) error // ErrRunInterrupted | ErrRunNotRunning; writes nothing on either
func (r *Repo) interruptTx(tx *gorm.DB, id uint64) error // shared with the reaper (Task 7)
// sync/scoped_engine.go
func roundDeadline(hostNow time.Time, head runs.Head) time.Time // hostNow + (head.ExpiresAt-head.StartedAt) - runs.ExpiryMargin
var errSimulatedCrash = errors.New("simulated process stop") // test-only: engine returns at once, no finalisation, no closure
var roundFailpoint func(stage string) error // "after_pin": INSIDE the pin+planning-success tx right after PinIdentityTx
var headObserved func(*runs.Head)           // test-only: may shift the returned DB pair before the deadline is computed
```
`InsertPlanning` uses one DB instant for both columns (`WITH now AS (SELECT clock_timestamp() AS t) … started_at = t, expires_at = t + interval`).
`InsertUnit` guard (same statement, CTE): `SELECT … FROM assets_sync_runs WHERE id = $head FOR SHARE`, then require `resource_type='planning'`, `status='success'`, `closed_at IS NULL`, not expired at `clock_timestamp()` evaluated after the lock, matching `cloud_account_id`, `provider`, `scope_revision`, and `unitspec.Element(<the inserted fields>) = ANY(planned_units)`. Unique violation → `ErrAdmissionRefused`. Unit context deadline = earlier of `roundDeadline(time.Now(), head)` and the existing `boundedPlanBudget` deadline. `finishScopedFailure` calls `FinishUnitFailed`/`FinishPlanningFailed`; `OutcomeAlreadyFinal` and `ErrAttemptMismatch` log only.

- [ ] **Step 1: Write failing tests**
  - `TestRoundDeadlineIgnoresHostSkew` (unit): head times one hour before and after host now, timeout 15m → deadline = hostNow + 15m exactly.
  - `TestExpiredPredicateBoundary` (dbtest): evaluate `expiredSQL` with the same bound instant on both sides (`at = expires_at`) → true; `at = expires_at - 1µs` → false (an implementation using `<` fails); legacy fallback likewise at `started_at + bound`.
  - `TestInsertPlanningDBTimes` (dbtest): capture `db_now := clock_timestamp()` before and after; `db_before ≤ started_at ≤ db_after`; `expires_at - started_at = timeout + 60s` exactly (single instant); repos with 5m and 30m write their own expiries; `round_version = 1`.
  - `TestFinishFailedPrecedence` (dbtest, table): running not expired → `failed` with given code; `expires_at` in the past (`-1s`) → `43211`, `sync run interrupted`, `OutcomeInterrupted`; planning head expired → also `closed 'expired'`; planning head not expired → `closed 'planning_failed'`; already `success`/`failed` → row byte-identical, `OutcomeAlreadyFinal`; unit with wrong attempt → `ErrAttemptMismatch`, row unchanged; legacy row (`expires_at NULL`) older than the legacy bound → `43211`; worker repo legacy bound 20m vs reaper-config repo 40m on the same legacy row → each applies its own bound.
  - `TestLateFailureAfterLockWait` (two connections): conn 2 holds `FOR UPDATE`; expiry passes while conn 1's `FinishUnitFailed(43208)` waits; release → `43211`, never `43208`/`10002`.
  - `TestFinishPlanningSuccessExpired`: expired head → `ErrRunInterrupted`, head still `running`, `planned_units NULL`; `FinishPlanningFailed` then stores `43211` + closed `expired`.
  - `TestPausedWorkerBeforeAndAfterGuardedUpdate`: `beforeGuardedLock` pause past expiry → interruption; `afterGuardedUpdate` pause (update passed, tx open) → a second connection's `FOR UPDATE SKIP LOCKED` select returns no row; commit → terminal success unchanged.
  - `TestAdmissionGuard` (table): head running / failed / closed / expired / other account / other provider / other scope revision / fields whose derived element is not planned (same region, other location) → `ErrAdmissionRefused`, no child; duplicate identity in one head → refused; valid → child copies head `expires_at`, `parent_run_id = head`, `round_version = 1`.
  - `TestAdmissionExpiryDuringLockWait`: conn 2 holds `FOR UPDATE` on the head; head expires; release → admission refused (expiry evaluated after lock).
  - Engine (`sync/expiry_engine_dbtest_test.go`): `TestPlanningSuccessWritesPlan` — head `planned_units` = sorted elements and identity pinned in the same tx; `TestCrashAfterPinRollsBack` — `roundFailpoint("after_pin")` returns `errSimulatedCrash` → engine returns without finalisation; account `external_account_id` unchanged (pin rolled back), head `running` with `planned_units NULL`, no children (reaping asserted in Task 7); `TestPlanningFailureStoresInterruptedWhenExpired`; `TestEngineHostSkew` — runtime timers stay on real time; `headObserved` shifts the DB pair `(started_at, expires_at)` by ±1h together; the unit context deadline equals the minimum of the inherited account deadline, `roundDeadline`, the plan-budget deadline and the unit budget (cases where each one wins).
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/sync/ -run RoundDeadline` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... -run 'ExpiredPredicateBoundary|CrashAfterPinRollsBack|InsertPlanning|FinishFailed|LateFailure|FinishPlanningSuccess|PausedWorker|Admission|PlanningSuccessWritesPlan|PlanningFailureStores|EngineHostSkew'` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; Task 3 fence fixtures switch to heads written by `InsertPlanning` + `FinishPlanningSuccessTx`.
- [ ] **Step 4: Run** Step 2 commands, `make test`, the dbtest regression gate (incl. Task 3 fence tests), `cd web && bun run i18n:check` → PASS.
- [ ] **Step 5: Commit** `feat(assets): DB-time run expiry, plan serialisation and admission guard`

### Task 5: Execution closure, skips and disabled-at-worker (spec §Rounds closure, §Duplicates)

**Files:**
- Create: `sync/runs/rounds_write.go`, `sync/runs/rounds_write_dbtest_test.go`, `sync/rounds_engine_dbtest_test.go`
- Modify: `sync/scoped_engine.go:38-104` (stop event, closure, `!row.Enabled` split, pin scope-change translation), `sync/engine.go:117-123,168-185` (`recordLockedSkip`; delete `insertRun` and `runs.Repo.Insert`), `sync/scoped_engine.go:237-265` (`43006` case), `module/wire_test.go` (manual duplicate/disabled)

**Interfaces:**
- Consumes: `runs.Head`, `Outcome`, `ErrAdmissionRefused`.
- Produces:
```go
// sync/runs/rounds_write.go
const ( CloseCompleted = "completed"; CloseStoppedIdentity = "stopped_identity"; CloseStoppedDeadline = "stopped_deadline"
        CloseStoppedCanceled = "stopped_canceled"; CloseStoppedError = "stopped_error"; ClosePlanningFailed = "planning_failed"
        CloseSkipped = "skipped"; CloseExpired = "expired" )
type StopEvent string
const ( StopNone StopEvent = ""; StopIdentity = "identity"; StopDeadline = "deadline"; StopCanceled = "canceled"; StopError = "error" )
func (r *Repo) CloseRound(ctx context.Context, headID uint64, stop StopEvent) (Outcome, error)
    // head FOR UPDATE; closed → OutcomeAlreadyFinal; expired → OutcomeInterrupted (no write, reaper closes);
    // stop != none → close 'stopped_<stop>'; stop == none: every planned identity has a terminal child (checked
    // under the lock) → 'completed', else OutcomeDeferred (no write; reaper closes 'expired' once children settle).
    // UPDATE … WHERE id=$head AND resource_type='planning' AND status='success' AND planned_units IS NOT NULL AND closed_at IS NULL (exactly 1 row)
type SkipRequest struct{ CloudAccountID uint64; Provider string; ScopeRevision int64; Trigger string }
func (r *Repo) InsertSkippedHead(ctx context.Context, req SkipRequest) (uint64, error) // one INSERT; started_at=finished_at=closed_at=one clock_timestamp()
```
The engine records the **event that broke the loop** separately from accumulated failures: identity failure → `StopIdentity`; `ctx.Err()` DeadlineExceeded → `StopDeadline`, Canceled → `StopCanceled`; `ErrAdmissionRefused` or a non-unit error → `StopError`; loop exhausted → `StopNone`. Stale (`43101`) and ordinary unit failures continue the loop. Closure runs with `context.WithoutCancel(ctx)` + `syncRunFinishTimeout`. The disabled branch checks the row loaded by `RunAccountLocked`; a later disable reaches `PinIdentityTx`, whose scope-recheck failure (`account/scope.go:76-83`, today a busy-style error) is translated to `account.ErrScopeIneligible` at that call site so it stores `43205`; `43101` remains reserved for stale attempts.

- [ ] **Step 1: Write failing dbtests**
  - `TestAdmissionVsClosureSerialised` (two connections): closure `FOR UPDATE` held → `InsertUnit` blocks, then refused; admission `FOR SHARE` held → closure waits, then sees the child.
  - `TestCloseRoundCompletedKeepsPlanningSuccess`: all children terminal → `closed 'completed'`, `status` still `success`, `finished_at` unchanged; second `CloseRound` → `OutcomeAlreadyFinal`.
  - `TestCloseRoundDeferredWhileChildRunning`: `StopNone` with one running child → `OutcomeDeferred`, `closed_at` NULL.
  - `TestCloseRoundExpiredLeftForReaper`: expired head → `OutcomeInterrupted`, `closed_at` NULL.
  - `TestRoundsEngineFlow` (real engine, fake provider, 3 units): 3 children, head `closed 'completed'`.
  - `TestRoundsEngineStopEvents` (table): identity failure on unit 1 → `stopped_identity`, units 2–3 no child; identity failure on the **final** unit → `stopped_identity`; ordinary failure on the final unit → `completed`; cancel after an earlier recoverable unit failure → `stopped_canceled` despite cancellation; deadline → `stopped_deadline`; refused admission (seam revokes the plan element) → `stopped_error`.
  - `TestRoundsEngineIndeterminateChild`: one-unit round whose child stays `running` (finaliser seam fails) → head stays open (`OutcomeDeferred`); completion is decided in Task 7's reaper test.
  - `TestWorkerDisabledAccount` (queued-worker path): account disabled after queueing and **before** the worker loads it → head `failed`, `error_code = 43006`, `closed 'planning_failed'`, `planned_units NULL`, no children, no `assets_sync_units` rows. `TestWorkerLaterDisable`: disabled after the load, before pin → `43205` (not `43101`). `TestInvalidConfigCopy`: a valid persisted account is loaded, then a modified copy (`CloudKeyID = 0`; GCP `ProjectID = ""`) is passed directly to `runScopedAccount` → `43205` (the schema forbids persisting either).
  - `TestPlanningFailedClosesHead`: provider plan error → `failed`, `closed 'planning_failed'`, no units, no prune, fence untouched.
  - `TestScheduledContentionRecordsSkippedRound`: `RunAccount` with lock held → exactly one row: `resource_type='planning'`, `location_type='global'`, `location='global'`, `region=''`, `status='skipped'`, `started_at = finished_at = closed_at` (one timestamp), `close_reason='skipped'`, `planned_units NULL`, current `scope_revision`, `trigger='cron'`, `round_version=1`, `expires_at NULL`, no audit row; health output unchanged.
  - `TestManualDuplicateCreatesNoRound` (module): busy → `43101`, disabled → `43006`, unavailable → `43010`; zero new `assets_sync_runs` rows.
  - `TestRoundScopeChangeMidRound`: region removed after unit 1 commits → remaining units of that region `43205`, rows not pruned, fence not advanced, head closed; account deleted mid-round → same.
  - `TestSafeProviderErrorDisabled` (unit): `43006` maps to itself, key `assets.cloud_account.disabled`.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... ./internal/modules/assets/module/ -run 'AdmissionVsClosure|CloseRound|RoundsEngine|WorkerDisabled|WorkerLaterDisable|InvalidConfigCopy|PlanningFailedCloses|ScheduledContention|ManualDuplicate|RoundScopeChange'` → FAIL.
- [ ] **Step 3: Implement**; `recordLockedSkip` calls `InsertSkippedHead`.
- [ ] **Step 4: Run** Step 2 command, `make test` and the dbtest regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): round execution closure, skipped rounds and disabled worker code`

### Task 6: Settlement in the publish transaction and lost-ack resolution (spec §Settlement, §Commit semantics)

**Files:**
- Create: `sync/runs/resolve.go`, `sync/runs/resolve_dbtest_test.go`, `sync/settlement_dbtest_test.go`
- Modify: `sync/scope.go` (`PublishSnapshot` commit handling, failpoints), `sync/runs/repo.go` (`FinishUnitSuccessTx`; delete `Finish`), `sync/scoped_engine.go:118-143,190-202` (classification, resolution, crash seam), `module/wire.go` (`PublishDeps{Runs: runsRepo}`); every successful direct `PublishSnapshot` caller from Task 3 (now passes a real `UnitSettler`)

**Interfaces:**
- Consumes: `PublishDeps`, `Settlement`, `FinishUnitFailed`, `ErrRunInterrupted`, `ErrStaleAttempt`, `ErrAttemptMismatch`.
- Produces:
```go
// sync/runs/repo.go — lock row; terminal → ErrRunNotRunning; attempt ≠ → ErrAttemptMismatch; expired → ErrRunInterrupted;
// else status='success', counts, finished_at=clock_timestamp()
func (r *Repo) FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error
// sync/runs/resolve.go
type Resolution int
const ( ResolvedCommitted Resolution = iota; ResolvedNotCommitted; ResolvedTerminal; ResolvedIndeterminate )
func (r *Repo) ResolveUnitOutcome(ctx context.Context, runID uint64, attempt int64) (Resolution, string, error)
    // SELECT … FOR UPDATE on the run row only; success+same attempt → Committed; running+same attempt → NotCommitted;
    // other terminal → Terminal(status); missing / read error / attempt ≠ → Indeterminate
// sync/scope.go
var ErrCommitUnknown = errors.New("publish commit outcome unknown")
var publishFailpoint func(stage string, runID uint64) error
    // "after_prune", "at_guarded_update": return error inside the tx (ordinary rollback);
    // "before_commit": tx.Rollback() after the guarded success, then return ErrCommitUnknown;
    // "after_commit": tx.Commit(), then return ErrCommitUnknown
// sync/scoped_engine.go
// Engine gains: resolveOutcome func(ctx context.Context, runID uint64, attempt int64) (runs.Resolution, string, error)
// defaulting to e.runs.ResolveUnitOutcome; sync-package tests replace it to inject read errors.
var crashFailpoint func(stage string) error // "before_publish_tx"; returns errSimulatedCrash (Task 4)
```
A real commit error also returns `ErrCommitUnknown`. Engine on `ErrCommitUnknown`: `ResolveUnitOutcome` with `context.WithoutCancel` + 5 s → Committed: log warnings once, report success; NotCommitted: `FinishUnitFailed` (precedence); Terminal: report the stored status; Indeterminate: write nothing, no retry, log `assets.sync.unit.outcome_unknown` (`run_id`), return `10002`. Never republish. Classification before finalisation: `ErrStaleAttempt` → `43101`; `ErrIncompleteSnapshot` → `43206`; `ErrRunInterrupted` → `FinishUnitFailed` stores `43211`; `ErrRunNotRunning`/DB → `10002`. Warnings are logged exactly once, only after a committed (or resolved-committed) publish.

- [ ] **Step 1: Write failing dbtests** `sync/settlement_dbtest_test.go` (real engine, AWS publisher, finaliser and publisher call counters, captured logger):
  - `TestSettlementAtomicWithSnapshot`: success → run `success` with `items_seen`/`items_softdeleted` equal to the snapshot (non-empty and empty cases) and rows visible in one commit; warnings logged once.
  - `TestSettlementRollbackThenFailure`: `at_guarded_update` error → immediately after rollback (seam before finalisation) rows, fence and run unchanged (`running`); then the run is stored `10002`; no warnings logged.
  - `TestSettlementGuardExpired`: expired before guarded update → snapshot rolled back, stored `43211`; already reaped (terminal) → snapshot rolled back, run byte-identical, finaliser outcome `OutcomeAlreadyFinal`.
  - `TestFailpointAfterPrune`: rollback → prior rows intact, fence unchanged, stored classified code.
  - `TestCommitFailedNotCommitted`: `before_commit` (explicit rollback after guarded success) → resolver ran (counter = 1) → `ResolvedNotCommitted` → run `failed` (or `43211` when expired), fence unchanged, publisher count 1.
  - `TestLostAckTwoConnections`: A `after_commit`; before A resolves, B (next attempt, same unit, other head) commits; A resolves `ResolvedCommitted`; engine **reports** A as success (nil error, warnings once); both runs `success`; `accepted_run_id = B`; A publisher count 1.
  - `TestLostAckIndeterminate` (engine `resolveOutcome` replaced by a function returning a read error): committed case (`after_commit`) and rolled-back case (`before_commit`, row left `running`) → finaliser calls 0 in both, no retry, publisher count 1, log `assets.sync.unit.outcome_unknown` with `run_id`, returned `10002`; a second connection confirms the row intact and writable (the running one is reaped later in Task 7).
  - `sync/runs/resolve_dbtest_test.go` (real locked rows): `TestResolveLockedInFlightRow` — another tx holds the row lock with an uncommitted success → resolver blocks, then sees `ResolvedCommitted`; `TestResolveOtherAttempt` → Indeterminate, nothing written; `TestResolveTerminalFailure` → `ResolvedTerminal("failed")`, unchanged; `TestResolveMissingRow` → Indeterminate.
  - `TestStoredCodesAndTexts` (table): stale → `43101` text above; partial snapshot → `43206`, no publish, no prune, no fence advance; DB error → `10002` `asset persistence failed`; ordinary cancellation mid-fetch → run finalised (detached context) with the `safeProviderError` code and `context.Canceled` returned; already-reaped row → unchanged, log only.
  - `TestZeroChangeSuccess`: unchanged snapshot → run `success`, fence advanced.
  - `TestCrashBeforePublishTx`: `crashFailpoint("before_publish_tx")` → previous snapshot intact, run `running`, head open (display/reap in Tasks 7–8).
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/ -run 'Settlement|Failpoint|CommitFailed|LostAck|StoredCodes|ZeroChange|CrashBeforePublish'` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ -run Resolve` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; `runUnit` no longer calls a separate success finish; the success caller in `finishRun` (`sync/engine.go:125-139`) and `runs.Repo.Finish` are deleted.
- [ ] **Step 4: Run** Step 2 command, `make test`, the dbtest regression gate (incl. `./internal/modules/assets/providers/...`) → PASS.
- [ ] **Step 5: Commit** `feat(assets): settle unit runs inside the publish transaction`

### Task 7: Reaper and round-aware pruning (spec §Reaper, §Retention)

**Files:**
- Create: `sync/runs/reap.go`, `sync/runs/reap_dbtest_test.go`, `sync/runs/prune_dbtest_test.go`, `sync/reaper.go`, `sync/reaper_test.go`, `sync/reaper_engine_dbtest_test.go`
- Modify: `sync/runs/repo.go:181-188` (`Prune`), `sync/engine.go` (`PruneSyncRuns` reaps first), `module/wire.go` (reaper goroutine registered in `module.workers`), `module/wire_test.go`, `internal/infra/config/config.go:155-162`, `internal/infra/config/config_test.go`

**Interfaces:**
- Consumes: `interruptTx`, `expiredSQL`, `CloseExpired`, `errSimulatedCrash`, `roundFailpoint` (Task 4), `crashFailpoint` (Task 6).
- Produces:
```go
// sync/runs/reap.go
const ReapBatch = 500
type ReapResult struct{ Runs, Heads int64 }
func (r *Repo) ReapExpired(ctx context.Context) (ReapResult, error)
// sync/runs/repo.go
const PruneBatch = 500
func (r *Repo) Prune(ctx context.Context, retentionDays int) (int64, error)
// sync/reaper.go
const ReapInterval = 5 * time.Minute
func RunReaper(ctx context.Context, engine *Engine, logger *slog.Logger, interval time.Duration)
    // blocking loop: one pass immediately, then one per tick; owns and stops its ticker; returns on ctx cancellation;
    // one log assets.sync.runs.reaped (runs, heads) per pass with > 0
func (e *Engine) ReapExpiredRuns(ctx context.Context) (runs.ReapResult, error)
// module/wire.go owns registration: if module.workers.add() { go func() { defer module.workers.done(); assetsync.RunReaper(moduleCtx, engine, in.Logger, assetsync.ReapInterval) }() }
```
Each batch is its own transaction with `SET LOCAL lock_timeout = '2s'`. Config error: `assets.sync_run_retention_days must exceed twice assets.sync_timeout`.

- [ ] **Step 1: Write failing tests**
  - `TestReapPassOneRunning`: expired running unit → `43211`; expired running head → `43211` + `closed 'expired'`; not-expired untouched; terminal rows byte-identical; legacy running row past the legacy bound reaped.
  - `TestReapPassTwoAfterChildrenSettle`: open successful expired head with a running child locked by another connection → pass 1 skips the child, pass 2 leaves the head; after release the next call reaps the child then closes the head `expired` with `status` still `success`; a further pass changes nothing.
  - `TestReapLockHeldPastExpiry`: a running row locked past its expiry by another connection is skipped (call returns in < 2 s); reaped after release.
  - `TestReapBatches`: 1,201 expired rows → ≥ 3 batches, `ReapResult.Runs = 1201`, exactly one `assets.sync.runs.reaped` log per pass, zero new `audit_logs` rows.
  - `TestReapIndeterminateLater`: row left running by Task 6's indeterminate path → untouched before expiry, reaped after.
  - `TestReapCompletesIndeterminateRound` (real engine + reaper): Task 5's one-unit indeterminate round → after expiry the child gets `43211` and the head closes `expired` (never `completed`).
  - `TestPausedWorkerAfterLastChildWithReaper`: closure delayed past expiry → reaper closes `expired`, then the worker's `CloseRound` → `OutcomeAlreadyFinal`; resumed before expiry → `completed`, then a reaper pass leaves it unchanged.
  - `TestReapStaleHeadAfterRestart`: open head H1 (worker gone), new round H2 after H1 expires → `InsertUnit` on H1 refused; H2 completes; reaper closes H1 `expired`; latest head id = H2.
  - `TestCrashAfterPin`: Task 4's crash fixture; after expiry one reaper pass → `43211`, `closed 'expired'`, fence untouched.
  - `TestReapUsesStoredExpiry`: a v1 row written by a worker with timeout 5m; a reaper repo configured with timeout 30m and legacy bound 40m leaves it before its stored `expires_at` and reaps it right after (no recomputation from the reaper's config).
  - `TestProcessStopsMidRound`: 2 of 4 units committed, unit 3 running (`crashFailpoint`), unit 4 never inserted → after expiry and reaping: unit 3 `43211`, head `closed 'expired'`, committed units `success`, fences advanced for 1–2 only. (Fixture reused by Tasks 8, 9 and 13.)
  - `TestPruneRounds` (retention 90 days, DB cutoff): closed round wholly older deleted with children; open round older kept; straddling round kept whole; reversed child time uses `GREATEST`; closed round with a running child kept; `round_version = 1` heads never deleted by the legacy branch; legacy rows older deleted unless `running`; `assets_sync_units` untouched; batches of 500 roots; host clock faked +1 year has no effect.
  - `TestPruneReapsFirst` (unit): `PruneSyncRuns` calls `ReapExpiredRuns` before `Prune`.
  - `TestRunReaperLoop` (unit, fake ticker interval): one pass at start, one per tick, returns after ctx cancel. `TestModuleShutdownStopsReaper` (module): `Wire` then cancel/close → the real `workerGroup` wait returns, no reaper goroutine remains (goroutine count or `goleak`), Wire itself did not block on a blocking first pass.
  - `TestConfigRetentionVsTimeout`: retention 1 day + `sync_timeout` 12h → error (equality is not "greater"); + 11h59m → OK; + 13h → error.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... -run 'Reap|Prune|ProcessStopsMidRound|CrashAfterPin|PausedWorkerAfterLastChild'` and `go test -race -count=1 ./internal/infra/config/ ./internal/modules/assets/sync/ -run 'RetentionVsTimeout|RunReaperLoop|PruneReapsFirst'` and `go test -race -count=1 ./internal/modules/assets/module/ -run ModuleShutdownStopsReaper` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; registration as shown in Interfaces.
- [ ] **Step 4: Run** Step 2 commands, `make test` and the dbtest regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): reap expired sync runs and prune whole rounds`

### Task 8: Rounds list and detail API (spec §API, §Round state)

**Files:**
- Create: `sync/runs/rounds.go` (shared CTE + derivation), `sync/runs/rounds_dbtest_test.go`, `sync/runs/rounds_test.go`, `cmd/optimus/sync_rounds_routes_test.go` (`//go:build dbtest`, production-mounted like `cmd/optimus/sync_health_routes_test.go:1,29-56`)
- Modify: `sync/runs/{dto,service,handler}.go`, `module/wire.go` (`WithRounds`), Swagger outputs (`api/docs/`, `docs/api/swagger.json`)

**Interfaces:**
- Consumes: `expiredSQL`, close reasons, `unitspec.ParseElement`.
- Produces:
```go
const ( RoundStateLegacy = "legacy"; RoundStateSkipped = "skipped"; RoundStatePlanning = "planning"; RoundStatePlanningInterrupted = "planning_interrupted"
        RoundStatePlanningFailed = "planning_failed"; RoundStateRunning = "running"; RoundStateComplete = "complete"; RoundStatePartial = "partial" )
// RoundState* avoid colliding with the RoundPlanning DTO below
// unit states: ok | empty | failed | running | interrupted | pending | omitted
type RoundsQuery struct{ AccountID uint64 `form:"account_id"`; Provider string `form:"provider"`; State string `form:"state"`; Latest bool `form:"latest"`; Skipped *bool `form:"skipped"`; Page int `form:"page,default=1"`; Size int `form:"size,default=20"` }
type RoundsFilter struct{ AccountID uint64; Provider, State string; Latest, Skipped bool; Page, Size int }
type RoundPlanning struct{ Status string `json:"status"`; FinishedAt *time.Time `json:"finished_at"`; ErrorCode *int32 `json:"error_code"` }
type RoundItem struct {
    RoundID uint64 `json:"round_id"`; CloudAccountID uint64 `json:"cloud_account_id"`; CloudAccountName, Provider string
    ScopeRevision, CurrentRevision int64; Trigger string; StartedAt time.Time; FinishedAt *time.Time
    Planning RoundPlanning; State string; CloseReason *string
    Planned, Succeeded, Empty, Failed, Running, Interrupted, Pending, Omitted int64; Coverage *float64
} // JSON snake_case as spec §API (cloud_account_name, scope_revision, current_revision, close_reason, …)
type RoundUnit struct{ Identity, Region, Zone, State string; RunID *uint64; StartedAt, FinishedAt *time.Time; ItemsSeen *int32; ErrorCode *int32 }
type RoundDetail struct{ RoundItem; AsOf time.Time `json:"as_of"`; Units []RoundUnit `json:"units"`; UnplannedRuns []Summary `json:"unplanned_runs"` }
type RoundsPage struct{ AsOf time.Time `json:"as_of"`; Items []RoundItem `json:"items"`; Total int64 `json:"total"` }
type roundsRepository interface {
    Rounds(context.Context, scope.Grants, RoundsFilter) (*RoundsPage, error)
    Round(context.Context, scope.Grants, uint64) (*RoundDetail, error)
}
func (s *Service) WithRounds(repo roundsRepository) *Service
func (r *Repo) Now(ctx context.Context) (time.Time, error) // SELECT clock_timestamp(); the service's clock for empty responses (injected as func in Service for nil-DB unit tests)
func (s *Service) Rounds(ctx context.Context, q RoundsQuery) (*RoundsPage, error)
func (s *Service) Round(ctx context.Context, id uint64) (*RoundDetail, error) // not visible head → apperr.CodeNotFound (40401)
var roundsBetweenReads func() // test seam between count and page
```
Query order (one RR read-only tx, `as_of` captured first and bound everywhere; the repo returns the bound `as_of`): readable live accounts → account/provider → heads (`skipped=false` excludes skipped) → if `latest`, latest head per account by admission order → derive state and counts (the one shared derivation also used by Task 9) → filter `state` → count and page, `ORDER BY id DESC`. Page-first aggregation only without `state`. Zero grants → empty page without repository data SQL; the service fills `as_of` from `runs.Repo.Now(ctx)` (one `SELECT clock_timestamp()`). Round `finished_at`: head `finished_at` for skipped/failed/interrupted, `closed_at` for closed, `expires_at` (or legacy bound) for open expired, else null. Open expired heads display `close_reason = 'expired'` and `pending` → `omitted`. Coverage = succeeded / planned for running (progress), complete, partial; `null` otherwise. Mount `read.GET("/sync-rounds", h.Rounds)`, `read.GET("/sync-rounds/:id", h.Round)`.

- [ ] **Step 1: Write failing tests**
  - `TestValidateRoundsQuery` (unit): bad `state`/`provider` → `CodeValidation`; `size=201` → error; `skipped` default true.
  - `TestRoundStates` (dbtest, one head per spec §Round state row): legacy success/failure/interrupted → `legacy`, coverage null; skipped → `skipped`; **running planning head** not expired → `planning`; the same head after expiry (and after reaping, `43211`) → `planning_interrupted` (separate case); failed other code → `planning_failed`; success open not expired → `running` with progress coverage; that head after expiry → `partial` (separate case); closed all ok/empty → `complete` 1.0; open expired all ok → `complete` with `close_reason` `expired`.
  - `TestRoundFinishedAt` (table): skipped, failed, interrupted, closed, open expired, open → the rule above; JSON uses `null`, not omitted keys.
  - `TestRoundOneThirdExample`: one empty success, one failure, one omitted (`stopped_identity`) → `partial`, `1/3`, `empty = 1`, `succeeded = 1`, `failed = 1`, `omitted = 1`; list item and detail counts equal.
  - `TestRoundsPendingVsOmitted`: open → `pending`; closed → `omitted`; open expired before reaping → `omitted`.
  - `TestRoundsDroppedUnitNotInCoverage`: unit in round N's plan, absent from N+1's → N+1 `planned` excludes it, fence unchanged, rows not pruned.
  - `TestRoundsWholeAccountTruthTable` (list, detail, totals individually): zero grants (no data SQL by counting callback; exactly one `clock_timestamp()` query; `as_of` non-zero), partial grant, action-only, manage-only, deleted account, unreadable `account_id` → empty / `40401`; whole-account read → visible.
  - `TestRoundsStateFilterAcrossPages`: sparse `state=partial` over 3 pages; ties on `started_at`; `latest+state`; `skipped=false`; asserted page IDs and `total`.
  - `TestRoundsExpiryCrossingSameAsOf`: `roundsBetweenReads` sleeps past a running head's expiry → count and page both `running` with one `as_of`; next request → `partial`.
  - `TestRoundDetailUnits`: plan order, identity, region, zone (GCP zone unit), state, `run_id`, times, items, `error_code`; `unplanned_runs` empty; child id, skipped-but-invisible, hidden head → `40401`.
  - `TestRoundsMultiProcessHeads`: two heads of one account each with a child of the same identity → both listed.
  - `TestRoundsProcessStopped`: Task 7 fixture → `partial` before and after reaping.
  - Route `TestSyncRoundsRoutePermissions` (dbtest, production router): list and detail each → 403 without `assets:sync:read`, 403 without `assets:resource:read`; both + whole grant → 200 with a non-empty snake_case body; both without whole grant → empty list / detail `40401`.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/sync/runs/ -run ValidateRounds`, `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ ./cmd/optimus -run 'TestRound|TestSyncRoundsRoute'` → FAIL.
- [ ] **Step 3: Implement** repo → service → handler with Swagger annotations for every param.
- [ ] **Step 4: Run** Step 2 commands, `make swag && make swagger-diff`, `make test`, regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): sync rounds list and detail API`

### Task 9: Rounds summary and account `last_round` (spec §Latest head, §API summary, §False-success fixes Accounts)

**Files:**
- Create: `sync/runs/summary.go`, `sync/runs/summary_dbtest_test.go`, `account/last_round_dbtest_test.go`
- Modify: `sync/runs/{dto,service,handler}.go` (summary route registered before `/sync-rounds/:id`), `account/{dto,service,handler}.go`, `module/wire.go` (adapter), `account/scope_dbtest_test.go`, `cmd/optimus/sync_rounds_routes_test.go`, Swagger outputs

**Interfaces:**
- Consumes: Task 8 shared derivation.
- Produces:
```go
// sync/runs/summary.go
type RoundProgress struct{ Succeeded, Planned int64 }
type RoundSummary struct {
    AsOf time.Time; Accounts, Missing, Legacy, PriorRevision, Failed, Partial, Running, Complete int64
    Progress RoundProgress; NewestCompleteAt, OldestCompleteAt *time.Time
} // JSON: as_of, accounts, missing, legacy, prior_revision, failed, partial, running, complete, progress{succeeded,planned}, newest_complete_at, oldest_complete_at
func (r *Repo) RoundSummary(ctx context.Context, g scope.Grants, provider string) (*RoundSummary, error) // roundsRepository gains it
type RoundBrief struct{ RoundID uint64; State string; Coverage *float64; StartedAt time.Time }
func (r *Repo) LatestRoundsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, accountIDs []uint64) (map[uint64]RoundBrief, error)
    // runs on the caller's handle; live-account join + WholeAccountReadPredicate in SQL; one clock_timestamp() as_of
    // per call (CTE); latest non-skipped head by admission order; zero grants → empty map, no SQL
// account
type LastRound struct{ RoundID uint64 `json:"round_id"`; State string `json:"state"`; Coverage *float64 `json:"coverage"`; StartedAt time.Time `json:"started_at"` }
type LastRoundReader func(ctx context.Context, db *gorm.DB, g scope.Grants, accountIDs []uint64) (map[uint64]LastRound, error)
func (s *Service) SetLastRoundReader(r LastRoundReader)
func WithRoundAccess(syncRead, resourceRead bool) WriteOption // also accepted by List and Get
// Summary gains: LastRound *LastRound `json:"last_round,omitempty"`; limit() clears it
func (s *Service) List(ctx context.Context, query ListQuery, opts ...WriteOption) (*ListResponse, error)
func (s *Service) Get(ctx context.Context, id uint64, opts ...WriteOption) (*Detail, error)
```
Buckets with precedence `missing` > `legacy` > `prior_revision` > `failed` > `partial` > `running` > `complete` per spec §API table; skips never count; `accounts` = whole-readable live accounts (optionally by provider). `last_round` is set only when `syncRead && resourceRead && g.WholeAccountRead(id)`; the service **skips the reader call entirely** when no row qualifies (missing code, `IDOnlyResponse`, limited or non-whole rows). List reads through the repo handle; create/update read through the write transaction (`detailFor`/`detailTx`), so a failing reader rolls a qualifying write back exactly like a failing detail read. The handler resolves the caller's codes once per request from `PermissionLookup` (generalising `holdsReadCode`). Existing `last_sync_*` fields unchanged. Mount `read.GET("/sync-rounds/summary", h.RoundSummary)`.

- [ ] **Step 1: Write failing tests**
  - `TestLatestHeadAdmissionOrder` (dbtest; list `latest=true`, summary and `LatestRoundsTx` each asserted): later-admitted failed head with lower `started_at` than an earlier complete head → failed wins; future-dated legacy head then a current round → current wins; legacy head with explicitly **higher id** than a v1 head → v1 wins; a newer skip → ignored by summary/`last_round`, shown by `latest=true` (skips included), hidden by `latest=true&skipped=false`; `latest=true&state=failed|complete` page IDs and totals.
  - `TestRoundSummaryCases`: zero readable accounts → `accounts = 0`; no runs → `missing`; only skips → `missing`; scope edit after a complete round → `prior_revision`; mixed legacy/current → `legacy 1, complete 1`; 201 accounts with the oldest-id account's latest round failed → `failed = 1`; running → `running` and progress; complete timestamps over complete accounts only; Task 7 process-stopped fixture → `partial` before and after reaping; Task 7 restart fixture → latest is the new head.
  - `TestRoundSummaryScope`: zero grants (no data SQL, `as_of` from `Now`), partial grant, action-only, manage-only, deleted account excluded from `accounts`; provider filter.
  - `TestAccountLastRoundGating` (dbtest): seed round history, then list, detail and update responses for a whole-account reader with both codes → `last_round` present with state/coverage; **create** of a new account → no `last_round` (no rounds yet); missing `assets:sync:read` or `assets:resource:read` (incl. account-only users) → key absent and reader spy not called; partial grant → absent; zero grants → absent; limited rows serialise exactly the six fields; `IDOnlyResponse` → `{id}` and reader not called; failing reader on a qualifying update → update rolled back (`updated_at` unchanged), error returned.
  - `TestAccountLastRoundProcessStopped`: Task 7 mid-round fixture → `last_round.state = 'partial'`, coverage < 1, before and after reaping.
  - Route (dbtest, production router): `GET /sync-rounds/summary` → 403 with either code missing; with both codes and one seeded readable complete account → `accounts = 1`, `complete = 1`, other buckets 0, `newest_complete_at = oldest_complete_at` = that round's `closed_at`, `as_of` set; with both codes and zero grants → all counts 0, `progress {0,0}`, null timestamps, non-zero `as_of`.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ ./internal/modules/assets/account/ ./cmd/optimus -run 'LatestHead|RoundSummary|AccountLastRound|TestSyncRoundsRoute'` → FAIL.
- [ ] **Step 3: Implement**; wire adapts `runsRepo.LatestRoundsTx` into `account.LastRoundReader`.
- [ ] **Step 4: Run** Step 2 command, `make swag && make swagger-diff`, `make test`, regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped sync round summary and account last round`

### Task 10: Runs `round_id`, derived run state and health expiry (spec §API `/sync-runs`, `/sync-health`)

**Files:**
- Modify: `sync/runs/{dto,repo,service,handler}.go`, `sync/runs/repo_test.go:72,87,94,123,144,152,171,197` (all eight `List` calls move to the page result, keeping their item, total and snapshot assertions), `sync/runs/service.go:18-42`, `sync/runs/health.go:20-50,112-127,132,186-189,247-249`, `sync/runs/health_test.go:61-96`, `sync/runs/health_dbtest_test.go:87`, `sync/runs/handler_test.go:73`, `sync/runs/service_test.go:21`, `sync/runs/scope_dbtest_test.go`, `tests/explain/explain_dbtest_test.go:90,118`, `cmd/optimus/sync_health_routes_test.go`, `module/wire.go`, Swagger outputs

**Interfaces:**
- Produces:
```go
type ListPage struct{ Items []Summary; Total int64; AsOf time.Time }
type listRepository interface{ List(context.Context, scope.Grants, ListFilter) (*ListPage, error) }
type HealthPage struct{ Items []HealthItem; Total int64; Planning []PlanningItem; AsOf time.Time }
type healthRepository interface{ Health(context.Context, scope.Grants, HealthFilter) (*HealthPage, error) } // bound from the repo's expiry rule
func (s *Service) WithHealth(repo healthRepository) *Service
// ListQuery/ListFilter gain RoundID uint64 `form:"round_id"`
// Summary gains: ParentRunID *uint64 `json:"parent_run_id"`; State string `json:"state"` // running|interrupted|success|failed|skipped
// ListResponse and HealthResponse gain AsOf time.Time `json:"as_of"`
var healthBetweenReads func() // existing seam, now crossing expiry
```
Derived run `state`: `running` if running and not expired at `as_of`; `interrupted` if running expired or `failed` with `error_code = 43211`; else raw status. `round_id` must name a visible planning head (else empty page, `total = 0`) and matches the head plus its children. Health: both CASEs use `expiredSQL(…, as_of)` and map `failed` + `43211` to `interrupted`; `runningStateSQL` removed. Zero-scope behaviour preserved for data reads (empty, no repository data SQL); the service supplies `as_of` from its clock (`runs.Repo.Now`, injectable — `health_test.go:52-66` uses a nil DB and a stub clock).

- [ ] **Step 1: Write failing dbtests**
  - `TestRunsRoundIDFilter`: head id → head + children only; child id → empty; invisible head (partial grant, deleted account) → empty; combined with `status`.
  - `TestRunsDerivedState`: expired running → `interrupted` (raw `running`); `43211` → `interrupted`; skipped → `skipped`; `as_of` returned; `parent_run_id` null for heads.
  - `TestSyncHealthExpiryBoundary`: running unit and planning at `expires_at - 1s` → `running`, `+1s` → `interrupted`; reaped `43211` unit → `interrupted` (units CASE) and reaped `43211` planning → `interrupted` (planning CASE); legacy rows use `started_at + sync_timeout + 5 min`; skipped still excluded.
  - `TestSyncHealthExpiryBetweenReads`: `healthBetweenReads` sleeps past a planning head's expiry → page and planning report `running` with one `as_of`.
  - `TestEmptyResponsesCarryAsOf` (route, dbtest, zero grants): `/sync-runs` and `/sync-health` (and, re-asserted here, `/sync-rounds` and `/sync-rounds/summary`) return 200 with a non-zero `as_of` within the DB clock window.
  - Existing `TestSyncHealth*`, `TestExplainSearchAndHealth` compile and pass with the new interfaces.
- [ ] **Step 2: Run** `go vet -tags dbtest ./...` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ ./cmd/optimus ./tests/explain -run 'RunsRoundID|RunsDerivedState|SyncHealth|Explain|EmptyResponsesCarryAsOf'` and `go test -race -count=1 ./internal/modules/assets/sync/runs/` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 commands, `make swag && make swagger-diff`, `make test`, regression gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): round filter and derived state for sync runs`

### Task 11: Sync Center menus, seed, routes and redirects (spec §Sync Center UI)

**Files:**
- Create: `web/src/views/assets/SyncCenter.vue`, `web/src/views/assets/__tests__/SyncCenter.test.ts`, `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts`
- Modify: `internal/seed/seed.go:288-290`, `internal/seed/seed_test.go:278,300,433`, `web/src/test/fixtures/menu-contract.json`, `web/src/views/assets/sections.ts`, `web/src/utils/section-access.ts`, `web/src/hooks/useSectionNav.ts`, `web/src/router/{static-routes,dynamic-routes,guards}.ts` (+ tests), `web/src/components/AppSidebar.vue:137-148`, `web/src/views/assets/Inventory.vue:4-15,26,46`, `web/src/views/assets/Inventory.test.ts:7-10,41-79`, `web/src/views/assets/__tests__/v-permission.test.ts:17-41,53-69` (manifest + SyncCenter), `web/src/views/assets/cloud-accounts/List.vue:283`, `web/src/views/assets/cloud-accounts/__tests__/List.test.ts:191`, `web/src/views/dashboard/Index.vue:69`, `web/src/views/dashboard/estate.ts:42`, `web/src/views/dashboard/__tests__/estate.test.ts`, `web/src/views/assets/components/use-asset-list.ts:5,88`, `internal/infra/webui/webui.go:110-130`, `internal/infra/webui/webui_test.go`, locales

**Interfaces:**
```ts
// sections.ts
export const syncRunsSection = { key: 'runs', label: 'menu.assets.sync_runs', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true } as const
export const syncSections = [
  { key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] },
  syncRunsSection,
] as const // Task 12 inserts syncRoundsSection between them
export const inventorySections // vpcs, firewalls, instances, databases, search (accounts and sync-runs removed); inventoryPermissions removed
// section-access.ts
export function anySectionOpen(sections: readonly SectionAccess[], granted: readonly string[] | ((code: string) => boolean)): boolean
// useSectionNav.ts: SectionGroup['key'] gains 'sync' { base: '/assets/sync', label: 'menu.assets.sync_center', sections: syncSections, owns: under('/assets/sync'), requested: route => route.meta.syncSection }
// route meta: dynamic 'assets.inventory' and 'assets.sync' carry meta.sectionGroup ('inventory' | 'sync'); guards.ts denies unless anySectionOpen(sectionGroups[key].sections, has)
```
Seed: `assets` parent `PermissionCode: nil`; `assets.inventory` `sp("assets:resource:read")`; new `{Code: "assets.sync", Name: "menu.assets.sync_center", Path: "/assets/sync", Component: "assets/SyncCenter"}` after Inventory (NULL code). Static routes `assets/sync/<key>` per `syncSections` (`name: assets.sync.<key>`, `meta: {...sectionRouteMeta(section), syncSection: key}`); guarded redirects (pattern `static-routes.ts:119-128`, keep `query` and `hash`): `/assets/inventory/accounts`, `/assets/cloud-accounts` → `/assets/sync/accounts`; `/assets/inventory/sync-runs`, `/assets/sync-runs` → `/assets/sync/runs`. The account-only no-scope notice and its gated data-policy link (`Inventory.vue:4-15`) move with the accounts section into `SyncCenter.vue`. Webui allows `/assets/sync`, `/assets/sync/accounts`, `/assets/sync/runs` and keeps every existing inventory and legacy path. i18n: `menu.assets.sync_center`.

- [ ] **Step 1: Write failing tests**
  - Go `TestSeedAssetsMenus`: parent `permission_code IS NULL`, children `assets.inventory` (`assets:resource:read`), `assets.sync` (NULL) in order. `TestSeedUpgradeAssetsParentNull`: existing parent `assets:resource:read` → NULL after seed, IDs preserved. `TestMeMenusIncludesSyncCenterRaw` (rbac): an account-only and a sync-only user's raw `/me/menus` both contain `assets` > `assets.sync` (rendered gating tested separately below).
  - Go `TestKnownAssetsPage`: `/assets/sync`, `/assets/sync/accounts`, `/assets/sync/runs` → true; `/assets/sync/x`, `/assets/sync/runs/1` → false; `/assets/inventory/search`, `/assets/inventory/accounts`, `/assets/cloud-accounts`, `/assets/sync-runs` still true.
  - Vitest `AppSidebar.menu-matrix.test.ts` (none; account only; resource only; sync only; sync+resource; account+sync without resource; all): rendered sidebar, first accessible section, active menu, hidden single-section switcher, and an API spy with no unauthorised request (sync+resource never calls `/assets/cloud-accounts`; sync only renders no Assets entry).
  - Vitest `SyncCenter.test.ts`: account-only no-scope notice and policy link (link only with both policy codes); runs section renders `sync-runs/List.vue`.
  - Vitest `static-routes.test.ts`: four redirects preserve `?account_id=3&view=health#x`; denied when the target section is not permitted. `guards.test.ts` / `dynamic-routes.test.ts`: `/assets/sync` without any sync section → denied; account read → `accounts`.
  - Migrated fixtures: `v-permission.test.ts` manifest includes `SyncCenter.vue`; `Inventory.test.ts` no longer imports `inventoryPermissions` and expects the five inventory sections; `cloud-accounts/__tests__/List.test.ts:191` Health link → `/assets/sync/runs?view=health&account_id=…` (dual check unchanged); `estate.test.ts` account node → `/assets/sync/accounts`; menu-contract fixture test passes.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/infra/webui/ -run KnownAssetsPage`, `go test -tags dbtest -race -count=1 ./internal/seed/ ./internal/modules/rbac/ -run 'SeedAssetsMenus|SeedUpgradeAssetsParentNull|MeMenusIncludesSyncCenter'`, `cd web && bun x vitest run src/components src/router src/views/assets src/views/dashboard` → FAIL.
- [ ] **Step 3: Implement**; `SyncCenter.vue` mirrors `Inventory.vue`; links updated to `/assets/sync/...`.
- [ ] **Step 4: Run** Step 2 commands, `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 5: Commit** `feat(web): Sync Center menu, routes and redirects`

### Task 12: Rounds page, drawer and Runs `round_id` chip (spec §Rounds page, §Runs round_id wiring)

**Files:**
- Create: `web/src/views/assets/sync-rounds/List.vue`, `web/src/views/assets/sync-rounds/RoundDrawer.vue`, `web/src/views/assets/sync-rounds/__tests__/List.test.ts`
- Modify: `web/src/api/assets/sync.ts`, `web/src/types/assets.ts`, `web/src/views/assets/sections.ts`, `web/src/views/assets/SyncCenter.vue`, `web/src/views/assets/sync-runs/Runs.vue:83-94`, `web/src/views/assets/sync-runs/__tests__/List.test.ts`, `web/src/views/assets/__tests__/v-permission.test.ts` (manifest + two pages), `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts`, `docs/workspace-tabs.md` (rounds URL state, Runs `round_id`), `internal/infra/webui/webui.go` (+ `rounds`), `internal/infra/webui/webui_test.go`, locales

**Interfaces:**
```ts
export const syncRoundsSection = { key: 'rounds', label: 'menu.assets.sync_rounds', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true } as const
export type RoundState = 'legacy' | 'skipped' | 'planning' | 'planning_interrupted' | 'planning_failed' | 'running' | 'complete' | 'partial'
export type RoundUnitState = 'ok' | 'empty' | 'failed' | 'running' | 'interrupted' | 'pending' | 'omitted'
export type SyncRunState = 'running' | 'interrupted' | 'success' | 'failed' | 'skipped'
export interface SyncRoundListParams { account_id?: number; provider?: Provider; state?: RoundState; latest?: boolean; skipped?: boolean; page?: number; size?: number }
// SyncRunListParams gains round_id?: number; SyncRunSummary gains parent_run_id: number | null; state: SyncRunState; list responses gain as_of
listRounds(params): Promise<{ as_of: string; items: SyncRound[]; total: number }>
getRound(id: number): Promise<SyncRoundDetail>
getRoundSummary(params?: { provider?: Provider }): Promise<SyncRoundSummary>
```
URL state: `account_id, provider, state, latest, page, size, round` (drawer). A generation token drops late list and drawer responses. Drawer: unit state tags; `pending`/`omitted` show the `close_reason` text; "View runs" → `/assets/sync/runs?round_id=<id>`. Runs: `round_id` from the URL resets restored filters and page to defaults, shows a removable "Round #id" chip; clearing removes it from the URL; status column shows derived `state`. i18n: `menu.assets.sync_rounds`, `assets.sync_rounds.*` (states, close reasons, unit states), `assets.sync.run_state.interrupted`.

- [ ] **Step 1: Write failing Vitest**
  - Rounds list: `1/3` fixture shows coverage and `partial` tag; filters write URL; `round=7` opens the drawer, closing removes it; late list and drawer responses of an older generation dropped; `legacy` row reads "Recorded before rounds"; Back restores previous filters, page and size; API params asserted.
  - Drawer: `pending` vs `omitted` text uses `close_reason` (`stopped_identity`, `expired`); "View runs" target.
  - Runs: `?round_id=5` resets restored `status=failed` and page 3 and calls `listRuns({round_id: 5, page: 1, …})`; chip "Round #5"; clear → URL without `round_id`, list reloaded; Back and reload restore the chip; `state='interrupted'` row reads "Interrupted" in the before- and after-reaping fixtures.
  - Full menu matrix rerun with Rounds: sync+resource without account read defaults to `/assets/sync/rounds` (route, active section, no account request); `v-permission` manifest includes both new pages; Go `TestKnownAssetsPage` gains `/assets/sync/rounds` → true.
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/assets src/components` and `go test -race -count=1 ./internal/infra/webui/` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 commands, `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 5: Commit** `feat(web): sync rounds page and runs round filter`

### Task 13: Dashboard summary and account round cell (spec §False-success fixes)

**Files:**
- Modify: `web/src/views/dashboard/Index.vue:186-201`, `web/src/views/dashboard/__tests__/Index.test.ts`, `web/src/views/dashboard/__tests__/scope.test.ts:280,320-326` (stub `getRoundSummary`), `web/src/views/assets/cloud-accounts/List.vue:58-69,280-284`, `web/src/views/assets/cloud-accounts/__tests__/List.test.ts`, `web/src/types/assets.ts` (`last_round`), locales

**Interfaces:**
```ts
export function summaryTone(s: SyncRoundSummary): { tone: 'failed' | 'partial' | 'unknown' | 'running' | 'success' | 'idle'; key: string; params?: Record<string, unknown> }
// precedence failed > partial > (legacy > prior_revision > missing → unknown) > running > complete; accounts = 0 → idle 'dashboard.summary.no_visible_runs'
```
Keys (both locales): `dashboard.summary.synced` ("Synced {time}" from `newest_complete_at`, only when `accounts > 0 && complete === accounts`), `.partial` ("Partially synced: {n} accounts incomplete"), `.failed`, `.legacy` ("Unknown (recorded before rounds)"), `.prior_revision` ("Scope changed, not yet synced"), `.missing` ("Never synced in retention"), `.running` ("Running ({x} / {y} units)"). Freshness comes only from the summary (fetched only when `showRuns`); the raw feed shows derived `state`. Accounts: column relabelled `assets.cloud_accounts.latest_run` ("Latest run"); round cell only when `last_round` is present, linking to `/assets/sync/rounds?round=<id>`; Health deep link and its dual check unchanged.

- [ ] **Step 1: Write failing Vitest**
  - `summaryTone` table rendered through a real `createI18n` instance loaded with `web/src/locales/en-US.json` and `zh-CN.json` (not the key-echo mock of `Index.test.ts:8,22`), asserting the exact translated text for each bucket in **both locales**: only skips (`missing`) → unknown/missing; `prior_revision` → unknown/prior_revision; `legacy` + `prior_revision` + `missing` mixed → legacy text; `partial` + `running` → partial (progress shown beside); `failed` + `partial` → failed; crash before first unit (summary `partial` after expiry) → partial; last success of a partial round → partial; legacy success/failure/interrupted → legacy; first current complete round → synced; zero accounts → "No visible sync runs"; 201 accounts one failed → failed; process-stopped round before and after reaping → partial; restart case (H1 expired and reaped, H2 complete for the only account; summary `complete = accounts = 1`) → synced.
  - Mounted dashboard: summary `failed` while the raw feed's newest run is `success` → failed tone (freshness follows the summary); no summary request without both codes; feed row `state: 'interrupted'` → "Interrupted"; `scope.test.ts` stubs both `listRuns` and `getRoundSummary`.
  - Accounts: round cell and drawer link hidden when `last_round` absent (account-only, missing either code, limited row); shown with state and coverage when present together with the authorised Health link (both rendered in one row); header "Latest run".
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/dashboard src/views/assets/cloud-accounts` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 command, `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 5: Commit** `feat(web): round-based dashboard freshness and account round cell`

### Task 14: PR 1 measurements, plan-storage and health-index decisions (spec §Performance validation PR 1, §Health index)

**Files:**
- Create: `tests/perf/harness.go`, `tests/perf/rounds_perf_dbtest_test.go`, `tests/perf/publish_perf_dbtest_test.go`, `tests/perf/health_index_dbtest_test.go` (all `//go:build dbtest`, `t.Skip` unless `OPTIMUS_PERF=1`)
- Modify (only if a decision requires it, before merge): `migrations/00027_add_sync_units_and_rounds.sql`, `internal/models/assets.go`, `sync/runs/*.go`, `sync/runs/health.go`, Task 1 count assertions, `docs/architecture/inventory.md` (results)

**Interfaces:**
```go
func restore(t *testing.T, db *gorm.DB, staged string) // truncate + INSERT … SELECT + ANALYZE, outside timing
func timeIt(t *testing.T, n int, fn func()) (p50, p95 time.Duration)
func contenderLockWait(t *testing.T, db *gorm.DB, accountID uint64, start <-chan struct{}) time.Duration // UPDATE cloud_accounts after the publish tx holds the lock
func heapHighWater(fn func()) (peak uint64, allocs uint64) // runtime/metrics sampled every 1 ms; allocations reported separately
```
Environment: PostgreSQL 17-alpine defaults, Colima 4 CPU / 6 GiB, warm buffers, 30 iterations.

- [ ] **Step 1: Decide plan storage first.** `TestPerfRoundsStorage` seeds 20 accounts × 5 regions × 4 AWS types, 96 rounds/day × 90 days (172,800 heads, 3.46 M children) and records heap/TOAST/index bytes of `assets_sync_runs` and the `planned_units` share (`sum(pg_column_size(planned_units))`). If > 200 MB: change 00027 to `assets_sync_plans(id BIGSERIAL PRIMARY KEY, digest BYTEA NOT NULL UNIQUE, units TEXT[] NOT NULL CHECK (cardinality(units) > 0))` with head `plan_id BIGINT NULL REFERENCES assets_sync_plans(id)` (CHECK `ck_assets_sync_run_planned` on `plan_id`), and update every consumer: model, `FinishPlanningSuccessTx` (digest upsert), admission guard, closure, reaper pass 2, rounds derivation, summary, Task 1/addendum tests (41 tables / 40 business, smoke, test_release, acceptance seeding), operator SQL in Task 15. Add `TestPlanDigestReuse` (identical plans share one row) and `TestPlanRoundTrip` (stored units equal the canonical sorted elements). Else keep `planned_units`.
- [ ] **Step 2: Health index on the chosen layout.** `TestPerfHealthIndex`: `EXPLAIN (ANALYZE, BUFFERS)` "Health, all accounts" at 5k/50k for (a) current query, (b) `CREATE INDEX idx_assets_sync_runs_health ON assets_sync_runs(cloud_account_id, scope_revision, resource_type, location_type, location, started_at DESC, id DESC) WHERE status <> 'skipped' AND resource_type <> 'planning'` with `cur AS NOT MATERIALIZED` (or branches on the base table). Keep index + rewrite in 00027 only if 50k p95 improves ≥ 30 %, no temp spill, and planning insert, child insert and settlement each stay < 1 ms with the index; record both plans either way.
- [ ] **Step 3: Measure on final 00027.**
  - `TestPerfRoundsStorage` (final layout): `GET /sync-rounds` p95 for all, `latest`, `state`, `latest+state`, and `/sync-rounds/summary` — budget ≤ 100 ms each (`t.Errorf` on breach).
  - `TestPerfFenceAdmissionSettlement`: planning insert, child insert (guard) and settlement each: write overhead p50 < 1 ms (enforced in instrumentation-free runs); p95 recorded, not enforced, because local Colima p95 tracks DB round-trip time; re-measure p95 on a representative host before release (spec budget, amended 2026-12-25); the `-race` run is report-only and never used for timing acceptance; closure reported against the plan's own < 1 ms target, labelled as such.
  - `TestPerfReapAndPrune`: 500-row reaper batch and 500-root prune batch duration and lock hold.
  - `TestPerfPublishBaseline` (PR 2 baseline): fenced publish, nil observer; AWS instance unit at N = 1k/5k/50k + N tombstones: zero-change and mass-change (100% status flips, 10% address changes, 10% inserted, 10% missing, 5% tombstones reactivated); AWS network unit (VPC:subnet 1:4): zero-change and lifecycle churn only (10% inserted, 10% missing). Report transaction p50/p95, contender lock wait p95 with the gate "≤ transaction p95 + 100 ms; ≤ 2 s at 5k", heap high-water and allocations separately, WAL bytes (`pg_stat_wal`).
- [ ] **Step 4: Run** `OPTIMUS_PERF=1 go test -tags dbtest -race -count=1 -timeout 3h ./tests/perf/ -v` (project gate); a separate instrumentation-free timing run `OPTIMUS_PERF=1 go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -v` is allowed for published numbers and documented as such in `docs/architecture/inventory.md`.
- [ ] **Step 5: Run** `make test`, `go vet -tags dbtest ./...`, the dbtest regression gate (counts, summary, closure, reaper, pruning on final 00027), `make test-release` → PASS.
- [ ] **Step 6: Commit** `test(assets): phase 1B PR 1 measurements and storage decisions`

### Task 15: Docs, operator upgrade instructions and release checks (spec ⑤)

**Files:**
- Modify: `docs/architecture/inventory.md` (fencing, expiry precedence, rounds, closure, retention, summary, Task 14 measurements and decisions, gap: units dropped from a plan without a scope change are never swept and never in coverage), `docs/architecture/platform.md` (Assets menus, `anySectionOpen`), `docs/workspace-tabs.md` (Sync Center; verify Task 12 entries), `docs/testing/inventory.md` (round, fence and reaper checks with operator SQL and expected outcomes), `docs/operations/configuration.md` (retention × 24h > 2 × timeout), `docs/operations/recovery.md:34-44` (row "unreleased (after v0.1.6) | 00027" + upgrade notes), `docs/development/releases.md` (checklist item), `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md` ("S + R" wording), `AGENTS.md` (Status: head `00027_add_sync_units_and_rounds.sql`, next 00028; 00024–00027 unreleased; `make migrate-new` next 00028)

- [ ] **Step 1: Operator upgrade instructions** in `docs/operations/recovery.md`: stop every old binary before starting the new one (Compose `up` recreates the container; a pre-1B writer cannot be fenced); fences initialise from existing `last_seen_at`, so a host clock ahead of the DB clock can delay a unit's first round (logged `43101`); legacy rows read "Unknown (recorded before rounds)" on the dashboard until each account's first round; Accounts and Runs moved to Sync Center with old URLs redirected; `sync_run_retention_days × 24h` must exceed `2 × sync_timeout` or startup fails. Add to `docs/development/releases.md`'s release-preparation checklist: "versioned notes `docs/releases/vX.Y.Z.md` carry the upgrade instructions from `docs/operations/recovery.md` for every unreleased migration"; no release is published in this PR.
- [ ] **Step 2: Operator SQL checks** in `docs/testing/inventory.md`, written only for the storage variant chosen in Task 14 (`cardinality(planned_units)` or the `assets_sync_plans` join); the unselected form is explicitly retired and not documented. Each with expected outcomes: latest head per account using the API rule (skip filter first, highest `id` among `round_version = 1`, else highest legacy `id`) and its state; open heads past `expires_at` with no running child (expect 0 after one reaper pass; a head may survive a pass while it or a child is locked or a child is still settling — recheck after release); children per head vs planned count; `assets_sync_units` fences advancing per round; no `43208` on rows with `expires_at < finished_at`. Run each query against a Task 7 fixture database that also holds a newer skip and a higher-id legacy head, and paste the observed output (latest must match `GET /sync-rounds?latest=true&skipped=false`).
- [ ] **Step 3: Fold the rest** of the docs listed above; mark the spec's PR 1 sections as implemented (spec stays until PR 2 folds).
- [ ] **Step 4: Run final gates**
  `make swag && make swagger-diff`, `make perm-check` (unchanged), `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, `make test-release` (40 tables / head 27, or 41 / 27 if Task 14 added the plan table), `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test && bun run build` → all PASS.
- [ ] **Step 5: Commit** `docs(assets): phase 1B PR 1 architecture, operations and upgrade notes`
- [ ] Out of plan scope, recorded separately in an acceptance record: real-provider and operator acceptance on Dev (fixture and CI evidence never substitute).
