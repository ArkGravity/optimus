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

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, Goose; Vue 3, Ant Design
Vue, Bun, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-25-assets-phase-1b-design.md`
(binding; "spec §X" refers to its sections; PR 1 = spec tasks ①–⑤ only).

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
  the location of zone units.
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
  change → expired: interruption transition (`status='failed'`,
  `error_code=43211`, `error='sync run interrupted'`, planning heads also
  `closed_at`, `close_reason='expired'`) → else requested transition, exactly
  one row (`attempt` must match for units).
- Fencing: accept only `attempt > COALESCE(accepted_attempt,0)` **and**
  `SweepAt > accepted_sweep_at` **and** snapshot attempt/sweep equal the run
  row's; otherwise `ErrStaleAttempt` → stored `43101`, safe text
  `a newer sync of this unit already committed`. First unit row:
  `accepted_sweep_at = COALESCE(max(last_seen_at) over live and tombstoned rows of the unit, '-infinity')`.
  Fences never pruned.
- Stored codes: `43101` stale/ambiguous attempt; `43006` account disabled at
  worker (`CodeAssetsCloudAccountDisabled`); `43205` missing key/GCP project;
  `43206` incomplete snapshot; `43211` interrupted (new
  `CodeAssetsInterrupted`, stored only, never an API error); persistence /
  `ErrRunNotRunning` → `apperr.CodeDBError`, `asset persistence failed`.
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
  `sync_run_retention_days × 24h > 2 × sync_timeout`.
- Reads: `/sync-rounds*` and `/sync-runs` behind `assets:sync:read` then
  `assets:resource:read`, `WholeAccountReadPredicate`, live accounts,
  read-only `REPEATABLE READ`, `size ≤ 200`. Latest head = highest `id` among
  `round_version = 1` heads, else highest legacy `id`; timestamps are
  display-only. No new permission codes.
- Logs: `assets.sync.unit.outcome_unknown` (`run_id`), `assets.sync.runs.reaped`
  (counts). Never raw SQL/SDK text.
- Web: zh-CN/en-US parity; lowercase kebab-case paths; permissions via route
  meta and `v-permission`; API, menu and UI in this PR; code comments English.
- Commands (Makefile sets `TMPDIR`/`GOCACHE` under `tmp/`; for direct
  `go test` prefix `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache`). Unit:
  `go test -race -count=1 <pkg> -run <re>`. Dbtest: first
  `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`, then
  `go test -tags dbtest -race -count=1 <pkg> -run <re>`. Handler/DTO tasks run
  `make swag && make swagger-diff`. Lint with `GOTOOLCHAIN=go1.25.0 make lint`
  when local Go > 1.25.
- Commit only with operator authorization for this branch; conventional
  messages as given per task.

## Review Focus

1. **Unit dropped from a plan without a scope change** (provider stops
   reporting a zone): it must not appear in the new round's coverage, its
   fence stays untouched and its rows are never pruned by that round —
   test in Task 8 (`TestRoundsDroppedUnitNotInCoverage`); documented gap in Task 15.
2. **Host clock far from DB clock** (±1 h): the engine deadline comes only
   from `expires_at − started_at`, so a skewed host neither expires a round
   early nor overruns it — test in Task 4 (`TestRoundDeadlineIgnoresHostSkew`).
3. **Region removed or account deleted mid-round:** remaining units of that
   region fail `43205` without prune or fence advance, the head still closes,
   and the summary reports `prior_revision` (or hides a deleted account) —
   test in Task 5 (`TestRoundScopeChangeMidRound`).
4. **Location values that break the element encoding** (`/` in a location or
   region, empty region on a regional unit, GCP zone with a two-dash suffix):
   rejected by `unitspec.Validate` before pinning; `ParseElement(Element(u))`
   round-trips for every valid unit — test in Task 2 (`TestElementRoundTrip`).
5. **Process restart leaves an open head while a new round starts** (in-memory
   account lock lost): the old head admits no child after expiry, the new
   round runs, latest = new head, reaper closes the old one `expired` — test in
   Task 7 (`TestReapStaleHeadAfterRestart`).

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

### Task 2: `unitspec` matrix and plan validation (spec §Shared unit matrix)

**Files:**
- Create: `unitspec/unitspec.go`, `unitspec/descriptors.go`, `unitspec/unitspec_test.go`, `account/cascade_unitspec_test.go`
- Modify: `sync/scope.go:49-97` (`validatePlan` delegates), `account/repo.go:265-284` (targets → package var `cascadeTargets`), `sync/scoped_engine_test.go` (plan cases)

**Interfaces:**
- Produces (`unitspec` imports `models`, `resource` only):
```go
type Unit struct{ Provider, ResourceType, LocationType, Location, Region, Zone string }
var ErrInvalid = errors.New("unit outside the provider unit matrix")
func Validate(u Unit) error           // matrix, region/zone rules, no '/' in any segment, region required unless global
func Identity(u Unit) string          // "rt/lt/location"
func Element(u Unit) string           // "rt/lt/location/region"
func ParseElement(s string) (Unit, error) // Provider and Zone left empty; zone = location for lt=zone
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
  - `TestValidateMatrix` (table): every allowed `(provider, rt, lt)` passes; aws/aliyun `subnet` and `firewall` → `ErrInvalid`; gcp `instance` on `region` → `ErrInvalid`; gcp zone `us-central1-a` with region `us-central1` OK; `us-central1-a-b`, `us-central1-`, `europe-west1-b` with region `us-central1` → `ErrInvalid`.
  - `TestElementRoundTrip`: for each valid unit `ParseElement(Element(u))` equals u (minus provider; zone restored for zone units); location or region containing `/`, regional unit with empty region → `ErrInvalid`; `SortedElements` is sorted and global units carry `''` region (`network/global/global/`).
  - `TestDescriptorsCoverTables`: union of `Descriptors` over the matrix equals `Tables()`; `LocationPredicate` args for each shape as listed above.
  - `TestCascadeAllowlistMatchesUnitspec` (account pkg): table names of `cascadeTargets` (via `gorm` `Statement.Parse`) equal `unitspec.Tables()` as sets; `global` flag true exactly for `gcp_networks`, `gcp_firewalls`.
  - `TestValidatePlanRejectsUnproducedUnits` (sync pkg): AWS plan containing a `subnet` unit → `43205` before `PinIdentityTx` is called (pin spy not invoked).
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/unitspec/ ./internal/modules/assets/account/ ./internal/modules/assets/sync/ -run 'Validate|Element|Descriptors|CascadeAllowlist|ValidatePlan'` → FAIL.
- [ ] **Step 3: Implement** `unitspec`; `validatePlan` keeps its key/budget/enabled-region/duplicate checks and replaces the type/location switches with `unitspec.Validate`.
- [ ] **Step 4: Run** Step 2 command and `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): shared unit matrix for sync plans`

### Task 3: Attempt fencing and DB sweep time (spec §Attempt fencing)

**Files:**
- Create: `sync/fence.go`, `sync/fence_dbtest_test.go`
- Modify: `sync/contracts.go` (Unit, Snapshot), `sync/scope.go` (`PublishSnapshot`), `sync/scoped_engine.go:118-143,190-202,237-265` (`runUnit`, `safeProviderError`), `sync/runs/repo.go` (`InsertUnit`), `providers/aws/provider.go:92,135`, `providers/aliyun/provider.go:56,64-95`, `providers/gcp/provider.go:124,135-183`, every direct `PublishSnapshot` caller (`sync/*_test.go`, `providers/*/engine_test.go`)

**Interfaces:**
- Consumes: `unitspec.Descriptors`, `unitspec.LocationPredicate`, `models.AssetsSyncUnit`.
- Produces:
```go
// sync/contracts.go
type Unit struct{ /* existing */; Attempt int64; SweepAt time.Time }
type Snapshot struct{ /* existing */; Attempt int64; SweepAt time.Time }
// sync/fence.go
var ErrStaleAttempt = errors.New("a newer sync of this unit already committed")
func checkFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error // insert-if-absent, FOR UPDATE, compare
func verifySweepTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot) error         // count(live AND last_seen_at <> SweepAt) = 0
func advanceFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error
// sync/scope.go (final signature; deps.Runs is used from Task 6)
type Settlement struct{ RunID uint64 }
type PublishObserver interface {
    BeforePublish(ctx context.Context, tx *gorm.DB, unit Unit) error
    AfterPublish(ctx context.Context, tx *gorm.DB, unit Unit, stats Stats) error
}
type UnitSettler interface {
    FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error
}
type PublishDeps struct{ Runs UnitSettler; Observer PublishObserver } // Observer nil in PR 1
func PublishSnapshot(ctx context.Context, db *gorm.DB, deps PublishDeps, unit Unit, snap Snapshot, s Settlement) (Stats, error)
// sync/runs/repo.go
type UnitRequest struct{ ParentRunID, CloudAccountID uint64; Provider string; ScopeRevision int64; ResourceType, LocationType, Location, Region, Element, Trigger string; TriggeredByUserID *uint64 }
type UnitRun struct{ ID uint64; Attempt int64; StartedAt time.Time; ExpiresAt *time.Time }
var ErrAdmissionRefused = errors.New("round head refused the unit")
func (r *Repo) InsertUnit(ctx context.Context, req UnitRequest) (UnitRun, error)
```
`InsertUnit` is one `INSERT … SELECT nextval('assets_sync_attempt_seq'), date_trunc('microseconds', clock_timestamp()), h.expires_at, … , 1 FROM assets_sync_runs h WHERE h.id = $parent AND h.resource_type = 'planning' RETURNING id, attempt, started_at, expires_at`; zero rows → `ErrAdmissionRefused` (Task 5 extends the WHERE to the full guard). Publish order in this task: `LockScopeTx` → `checkFenceTx` → `Observer.BeforePublish` (nil-safe) → `snap.Publish` → `verifySweepTx` → `Observer.AfterPublish` → `advanceFenceTx`. The run row match reads `attempt, started_at` of `s.RunID`.

- [ ] **Step 1: Write failing dbtests** `sync/fence_dbtest_test.go` (real AWS instance publisher over a seeded account, runs via `InsertUnit`):
  - `TestFenceStaleAttemptRejected`: A inserted (attempt a1, sweep t1), B inserted (a2 > a1), B publishes empty → B success; A publishes non-empty → `errors.Is(err, ErrStaleAttempt)`; rows, `last_seen_at`, `deleted_at` and the unit row (`accepted_attempt = a2`, `accepted_run_id = B`) unchanged; A's run stored `error_code = 43101`, `error = 'a newer sync of this unit already committed'`. Repeat with a non-empty winner.
  - `TestFenceOrderedAttemptsBothSucceed`: A then B publish in order with increasing sweep times → both success; fence on B.
  - `TestFenceEqualOrReversedSweepRejected`: seed `accepted_sweep_at` = B's `started_at` (equal) and `+1s` (DB clock stepped back) → later token rejected `43101`.
  - `TestFencePruneBoundaryMovesForward`: after A accepted, a row with `last_seen_at = A.SweepAt` is never deleted by B unless absent from B's snapshot.
  - `TestFenceRolloutInitFromLastSeen`: pre-existing live and tombstoned rows with max `last_seen_at = T`; first unit row gets `accepted_sweep_at = T`; an attempt with sweep ≤ T rejected, > T accepted; unit with no rows → `-infinity`; neighbour rows (other region, other account, other zone, GCP global vs regional) do not affect `T`.
  - `TestFenceSnapshotMustMatchRun`: snapshot attempt ≠ run row attempt → `ErrStaleAttempt`.
  - `TestVerifySweepRejectsForeignTimestamp`: publisher writing host time instead of `SweepAt` (test publisher) → rollback, stored `CodeDBError`.
  - `TestFenceEmptySuccessAdvances`: empty publish advances `accepted_attempt`, `accepted_sweep_at`, `accepted_run_id`, `accepted_scope_revision`.
  - Provider tests (`providers/{aws,aliyun,gcp}/provider_test.go`): `Fetch` passes `unit.SweepAt` as publisher `sweepStart` and sets `Snapshot.Attempt/SweepAt` from the unit (fake clock never consulted).
  - `TestSafeProviderErrorStale`: `safeProviderError(ErrStaleAttempt)` → code `43101`, key `assets.sync.busy`, message above.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/ -run 'Fence|VerifySweep'` and `go test -race -count=1 ./internal/modules/assets/providers/... ./internal/modules/assets/sync/ -run 'Fetch|SafeProviderErrorStale'` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; `runUnit` calls `InsertUnit` (parent = current planning run), copies `Attempt/SweepAt` into the unit before `providerFetch`, and calls `PublishSnapshot(ctx, e.db, PublishDeps{}, unit, snap, Settlement{RunID: run.ID})`; success still finished outside as today.
- [ ] **Step 4: Run** Step 2 commands and `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): fence unit attempts by DB token and sweep time`

### Task 4: DB-time expiry and guarded terminal writes (spec §Expiry)

**Files:**
- Create: `sync/runs/expiry.go`, `sync/runs/expiry_dbtest_test.go`, `sync/round_deadline_test.go`
- Modify: `sync/runs/repo.go` (`InsertPlanning`, `FinishFailed`, `FinishPlanningSuccessTx`; old `Insert`/`Finish` removed once unused), `sync/scoped_engine.go` (planning insert, deadline, failure finaliser), `sync/engine.go:125-139` (`finishRun` → outcome-aware), `internal/infra/errors/codes.go` (`CodeAssetsInterrupted Code = 43211`), `errs/codes.go` (alias + `KeyInterrupted = "assets.provider.interrupted"`), `module/wire.go:85` (`runs.NewRepo(in.DB).WithLegacyBound(accountTimeout + healthRunningGrace)`), locales (`error.43211`)

**Interfaces:**
- Produces:
```go
// sync/runs/expiry.go
const ExpiryMargin = 60 * time.Second
const DefaultLegacyBound = 20 * time.Minute // DefaultAccountTimeout + 5 min
func (r *Repo) WithLegacyBound(d time.Duration) *Repo
func (r *Repo) expiredSQL(alias, at string) (string, []any) // COALESCE(alias.expires_at, alias.started_at + make_interval(secs => ?)) <= at
type Outcome int
const ( OutcomeApplied Outcome = iota; OutcomeInterrupted; OutcomeAlreadyFinal )
var ErrRunInterrupted = errors.New("sync run expired before finalisation")
// sync/runs/repo.go
type PlanningRequest struct{ CloudAccountID uint64; Provider string; ScopeRevision int64; Trigger string; TriggeredByUserID *uint64; Timeout time.Duration }
type Head struct{ ID uint64; StartedAt, ExpiresAt time.Time }
func (r *Repo) InsertPlanning(ctx context.Context, req PlanningRequest) (Head, error)       // round_version 1, location global
func (r *Repo) FinishFailed(ctx context.Context, runID uint64, req FinishRequest) (Outcome, error) // precedence; planning heads also close 'planning_failed' (or 'expired' when interrupted)
func (r *Repo) FinishPlanningSuccessTx(ctx context.Context, tx *gorm.DB, headID uint64, planned []string) error // ErrRunInterrupted | ErrRunNotRunning; writes nothing on either
func (r *Repo) interruptTx(tx *gorm.DB, id uint64) error // shared with the reaper (Task 7)
// sync/scoped_engine.go
func roundDeadline(hostNow time.Time, head runs.Head) time.Time // hostNow + (head.ExpiresAt-head.StartedAt) - runs.ExpiryMargin
```
Unit context deadline = earlier of `roundDeadline(time.Now(), head)` and the existing `boundedPlanBudget` deadline. `finishScopedFailure` calls `FinishFailed`; `OutcomeAlreadyFinal` logs only.

- [ ] **Step 1: Write failing tests**
  - `TestRoundDeadlineIgnoresHostSkew` (unit): head `StartedAt`/`ExpiresAt` one hour before and after host now, timeout 15m → deadline = hostNow + 15m exactly.
  - `TestInsertPlanningDBTimes` (dbtest): `started_at` within the DB `clock_timestamp()` window (not host); `expires_at - started_at = timeout + 60s`; two repos with timeouts 5m and 30m write their own expiries; `round_version = 1`.
  - `TestFinishFailedPrecedence` (dbtest, table): running not expired → `failed` with given code; running expired (seed `expires_at = clock_timestamp() - 1s`) → `43211`, `sync run interrupted`, `OutcomeInterrupted`; planning head expired → also `closed_at` set, `close_reason='expired'`; planning head not expired → `closed 'planning_failed'`; already `success` / already `failed` → row byte-identical, `OutcomeAlreadyFinal`; legacy row (`expires_at NULL`) older than legacy bound → `43211`.
  - `TestLateFailureAfterLockWait` (dbtest, two connections): conn 2 holds `FOR UPDATE` on the run; expiry passes while conn 1's `FinishFailed(43208)` waits; release → stored `43211`, never `43208`/`CodeDBError`.
  - `TestFinishPlanningSuccessExpired` (dbtest): expired head → `ErrRunInterrupted`, head still `running`; then `FinishFailed` stores `43211` + closed `expired`.
  - `TestPausedWorkerBeforeAndAfterGuardedUpdate` (dbtest, failpoint seam `beforeGuardedUpdate func()` in `expiry.go`): pause before lock past expiry → interruption; pause after a passing guarded update inside an open tx → reaper-style skip-locked reader sees the row locked and skips; commit → terminal success unchanged.
  - Engine test `TestPlanningFailureStoresInterruptedWhenExpired` (sync pkg).
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/sync/ -run RoundDeadline` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... -run 'InsertPlanning|FinishFailed|LateFailure|FinishPlanningSuccess|PausedWorker|PlanningFailureStores'` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; the planning success path still writes no plan until Task 5 (pass `nil` → column stays NULL); `PinIdentityTx` and `FinishPlanningSuccessTx` share one transaction.
- [ ] **Step 4: Run** Step 2 commands, `make test`, `cd web && bun run i18n:check` → PASS.
- [ ] **Step 5: Commit** `feat(assets): DB-time run expiry with one finalisation precedence`

### Task 5: Rounds, admission guard, closure, skips and disabled-at-worker (spec §Rounds, §Duplicates)

**Files:**
- Create: `sync/runs/rounds_write.go`, `sync/runs/rounds_write_dbtest_test.go`, `sync/rounds_engine_dbtest_test.go`
- Modify: `sync/runs/repo.go` (`InsertUnit` guard), `sync/scoped_engine.go:38-104` (plan list, loop, closure, `!row.Enabled` split), `sync/engine.go:168-185` (`recordLockedSkip`), `sync/scoped_engine.go:237-265` (`43006` case), `module/wire_test.go` (manual duplicate/disabled)

**Interfaces:**
- Consumes: `unitspec.SortedElements`, `unitspec.Element`, `runs.Head`, `roundDeadline`.
- Produces:
```go
// sync/runs/rounds_write.go
const ( CloseCompleted = "completed"; CloseStoppedIdentity = "stopped_identity"; CloseStoppedDeadline = "stopped_deadline"
        CloseStoppedCanceled = "stopped_canceled"; CloseStoppedError = "stopped_error"; ClosePlanningFailed = "planning_failed"
        CloseSkipped = "skipped"; CloseExpired = "expired" )
func (r *Repo) CloseRound(ctx context.Context, headID uint64, reason string) (Outcome, error)
    // FOR UPDATE; closed → OutcomeAlreadyFinal; expired → OutcomeInterrupted (no write, reaper closes);
    // else UPDATE … WHERE id=$head AND resource_type='planning' AND status='success' AND planned_units IS NOT NULL AND closed_at IS NULL (exactly 1 row)
type SkipRequest struct{ CloudAccountID uint64; Provider string; ScopeRevision int64; Trigger string }
func (r *Repo) InsertSkippedHead(ctx context.Context, req SkipRequest) (uint64, error) // one INSERT; started_at=finished_at=closed_at=clock_timestamp()
// sync/scoped_engine.go
func closeReason(loopErr error, attempted, planned int) string // identity → stopped_identity; DeadlineExceeded → stopped_deadline; Canceled → stopped_canceled; ErrAdmissionRefused/other stop → stopped_error; attempted == planned → completed
```
`InsertUnit` guard (same statement, CTE): `SELECT … FROM assets_sync_runs WHERE id = $head FOR SHARE`, then require `resource_type='planning'`, `status='success'`, `closed_at IS NULL`, not expired at `clock_timestamp()`, matching `cloud_account_id`, `provider`, `scope_revision`, and `$element = ANY(planned_units)`. Closure runs with `context.WithoutCancel(ctx)` + `syncRunFinishTimeout`. Stale (`43101`) unit failures do not stop the loop.

- [ ] **Step 1: Write failing dbtests**
  - `TestAdmissionGuard` (table): head running / failed / closed / expired / other account / other scope revision / element not planned → `ErrAdmissionRefused`; duplicate identity in the same head → unique violation surfaced as `ErrAdmissionRefused`; valid → child copies head `expires_at`, `parent_run_id = head`, `round_version = 1`.
  - `TestAdmissionVsClosureSerialised` (two connections): conn 1 holds the closure `FOR UPDATE`; conn 2's `InsertUnit` blocks; after closure commits → refused; reverse order: admission `FOR SHARE` held → closure waits, then closes with the child present.
  - `TestCloseRoundCompletedKeepsPlanningSuccess`: after all children terminal → `closed 'completed'`, `status` still `success`, `finished_at` unchanged; a second `CloseRound(expired)` → `OutcomeAlreadyFinal`.
  - `TestCloseRoundExpiredLeftForReaper`: expired head → `OutcomeInterrupted`, `closed_at` NULL.
  - `TestRoundsEngineFlow` (real engine, fake provider, 3 units): head `planned_units` = sorted elements, 3 children with `parent_run_id`, head `closed 'completed'`.
  - `TestRoundsEngineEarlyStop` (table): identity failure on unit 1 → `stopped_identity`, units 2–3 have no child; context cancel after unit 1 → `stopped_canceled` despite cancellation; deadline → `stopped_deadline`.
  - `TestPausedWorkerAfterLastChild`: last child committed, closure delayed (seam `beforeCloseRound func()`) past expiry → `CloseRound` returns `OutcomeInterrupted`; not expired → `completed`; never both reasons.
  - `TestWorkerDisabledAccount`: account disabled after the engine loads it → head `failed`, `error_code = 43006`, `closed 'planning_failed'`, `planned_units NULL`, no children, no `assets_sync_units` rows; missing cloud key → `43205`.
  - `TestPlanningFailedClosesHead`: provider plan error → head `failed`, `closed 'planning_failed'`, no units, no prune, fence untouched.
  - `TestScheduledContentionRecordsSkippedRound`: `RunAccount` with lock held → exactly one row: `resource_type='planning'`, `status='skipped'`, `started_at = finished_at = closed_at`, `close_reason='skipped'`, `planned_units NULL`, `trigger='cron'`, `round_version=1`, no `expires_at`; health endpoint output unchanged (no `skipped` planning or unit).
  - `TestManualDuplicateCreatesNoRound` (module wire): busy → `43101`, disabled → `43006`, unavailable → `43010`; zero new `assets_sync_runs` rows.
  - `TestRoundScopeChangeMidRound`: region removed after unit 1 commits → remaining units of that region fail `43205`, rows of that region not pruned by them, fence not advanced, head closed; account deleted mid-round → same, head closed.
  - `TestSafeProviderErrorDisabled` (unit): `43006` maps to itself with key `assets.cloud_account.disabled`.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... ./internal/modules/assets/module/ -run 'Admission|CloseRound|RoundsEngine|PausedWorkerAfterLastChild|WorkerDisabled|PlanningFailedCloses|ScheduledContention|ManualDuplicate|RoundScopeChange'` → FAIL.
- [ ] **Step 3: Implement**; the engine closes the head after the loop with `closeReason(...)`; `recordLockedSkip` calls `InsertSkippedHead` (no region-based unit row).
- [ ] **Step 4: Run** Step 2 command and `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): sync rounds with admission guard and execution closure`

### Task 6: Settlement in the publish transaction and lost-ack resolution (spec §Settlement, §Commit semantics)

**Files:**
- Create: `sync/runs/resolve.go`, `sync/settlement_dbtest_test.go`
- Modify: `sync/scope.go` (`PublishSnapshot` commit handling, failpoints), `sync/runs/repo.go` (`FinishUnitSuccessTx`), `sync/scoped_engine.go:118-143,190-202` (classification, resolution), `module/wire.go` (engine passes `PublishDeps{Runs: runsRepo}`)

**Interfaces:**
- Consumes: `PublishDeps`, `Settlement`, `FinishFailed`, `ErrRunInterrupted`, `ErrStaleAttempt`.
- Produces:
```go
// sync/runs/repo.go — lock row, terminal → ErrRunNotRunning, expired → ErrRunInterrupted, else status='success', counts, finished_at=clock_timestamp() WHERE attempt=$attempt
func (r *Repo) FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error
// sync/runs/resolve.go
type Resolution int
const ( ResolvedCommitted Resolution = iota; ResolvedNotCommitted; ResolvedTerminal; ResolvedIndeterminate )
func (r *Repo) ResolveUnitOutcome(ctx context.Context, runID uint64, attempt int64) (Resolution, string, error) // SELECT … FOR UPDATE on the run row only
// sync/scope.go
var ErrCommitUnknown = errors.New("publish commit outcome unknown")
var publishFailpoint func(stage string, runID uint64) error // test-only; stages "after_prune", "at_guarded_update", "before_commit", "after_commit"
```
`PublishSnapshot` order: lock → fence check → observer before → publisher → `after_prune` → verify → observer after → fence advance → `at_guarded_update` → `deps.Runs.FinishUnitSuccessTx` → explicit `Commit`; a commit error (or the `after_commit` failpoint, which commits first) returns `ErrCommitUnknown`. Engine on `ErrCommitUnknown`: `ResolveUnitOutcome` with `context.WithoutCancel` + 5 s → Committed: log warnings, done; NotCommitted: `FinishFailed` (expiry precedence); Terminal: report as stored; Indeterminate: write nothing, log `assets.sync.unit.outcome_unknown` with `run_id`, return the safe DB error. Never republish. Classification before finalisation: `ErrStaleAttempt` → `43101`; `ErrIncompleteSnapshot` → `43206`; `ErrRunInterrupted` → `FinishFailed` stores `43211`; `ErrRunNotRunning`/DB → `CodeDBError`.

- [ ] **Step 1: Write failing dbtests** `sync/settlement_dbtest_test.go` (real engine, AWS publisher, failpoints):
  - `TestSettlementAtomicWithSnapshot`: success → run `success` and rows visible in one commit; failpoint `at_guarded_update` returns error → rows, fence, run unchanged; run stored `CodeDBError`.
  - `TestSettlementGuardExpired`: run expired before guarded update → snapshot rolled back, stored `43211`; run already reaped (terminal) → snapshot rolled back, run byte-identical.
  - `TestFailpointAfterPrune`: rollback → prior rows intact, fence unchanged, stored classified code.
  - `TestCommitFailedNotCommitted`: `before_commit` error → `ResolvedNotCommitted`, run `failed` (or `43211` when expired), fence unchanged.
  - `TestLostAckTwoConnections`: A publishes, `after_commit` returns error (A committed); before A resolves, B (next attempt, same unit) commits; A resolves → `ResolvedCommitted`; both runs `success`; fence `accepted_run_id = B`; A's publisher call count = 1 (no republish).
  - `TestLostAckIndeterminate`: resolution read fails (seam closes the pool / deletes row) → nothing written, log `assets.sync.unit.outcome_unknown` with `run_id`, return code `CodeDBError`; later reaper (Task 7) settles only if running and expired — asserted there.
  - `TestStoredCodesAndTexts` (table): stale → `43101` text above; disabled → `43006` (stored, separately from the HTTP case in Task 5); partial snapshot → `43206`, no publish, no prune, no fence advance; DB error → `CodeDBError` `asset persistence failed`; cancellation → stored code per `safeProviderError` and `context.Canceled` returned; already-reaped row → unchanged, log only.
  - `TestZeroChangeSuccess`: unchanged snapshot → run `success`, fence advanced.
  - `TestCrashBeforePublishTx`: process "stops" (context canceled, no finalisation) before publish → previous snapshot intact, run `running` (display/reap in Tasks 7–8).
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/ -run 'Settlement|Failpoint|CommitFailed|LostAck|StoredCodes|ZeroChange|CrashBeforePublish'` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; `runUnit` no longer calls a separate success finish.
- [ ] **Step 4: Run** Step 2 command, `make test`, `go test -tags dbtest -race -count=1 ./internal/modules/assets/providers/...` → PASS.
- [ ] **Step 5: Commit** `feat(assets): settle unit runs inside the publish transaction`

### Task 7: Reaper and round-aware pruning (spec §Reaper, §Retention)

**Files:**
- Create: `sync/runs/reap.go`, `sync/runs/reap_dbtest_test.go`, `sync/runs/prune_dbtest_test.go`, `sync/reaper.go`, `sync/reaper_test.go`
- Modify: `sync/runs/repo.go:181-188` (`Prune`), `sync/engine.go` (`PruneSyncRuns` reaps first), `sync/scoped_engine.go` (test seam `roundFailpoint func(stage string) error`, stage `"after_pin"`, called after the pin transaction and before the planning finish), `module/wire.go` (start reaper in `workers`), `internal/infra/config/config.go:155-162`, `internal/infra/config/config_test.go`

**Interfaces:**
- Consumes: `interruptTx`, `expiredSQL`, `CloseExpired`.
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
func StartReaper(ctx context.Context, engine *Engine, logger *slog.Logger, interval time.Duration) // immediate async pass, then ticker; logs assets.sync.runs.reaped (runs, heads) when > 0
func (e *Engine) ReapExpiredRuns(ctx context.Context) (runs.ReapResult, error)
```
Each batch is its own transaction with `SET LOCAL lock_timeout = '2s'`. Config error text: `assets.sync_run_retention_days must exceed twice assets.sync_timeout`.

- [ ] **Step 1: Write failing tests**
  - `TestReapPassOneRunning` (dbtest): expired running unit → `43211`; expired running head → `43211` + `closed 'expired'`; not-expired running untouched; terminal rows byte-identical; legacy running row past legacy bound reaped.
  - `TestReapPassTwoAfterChildrenSettle`: open successful expired head with a running (not yet expired-locked) child → untouched in pass 2; after the child settles, next pass closes `expired` with `status` still `success`.
  - `TestReapSkipLockedRetry`: a row locked by another connection is skipped, the call returns without waiting > 2 s; after release a second call reaps it.
  - `TestReapBatches`: 1,201 expired rows → all reaped in ≥ 3 batches; `ReapResult.Runs = 1201`.
  - `TestReapIndeterminateLater`: row left running by Task 6's indeterminate path → reaped only once expired.
  - `TestReapStaleHeadAfterRestart`: open head H1 of account A (worker gone), new round H2 starts after H1 expires → `InsertUnit` on H1 refused; H2 completes; reaper closes H1 `expired`; latest head id = H2.
  - `TestCrashAfterPin`: `roundFailpoint("after_pin")` stops the worker → head `running`, `planned_units NULL`, no children; after expiry one reaper pass → `43211`, `closed 'expired'`, fence untouched.
  - `TestProcessStopsMidRound`: 2 of 4 units committed, unit 3 running, unit 4 never inserted, worker gone → after expiry and reaping: unit 3 `43211`, head `closed 'expired'`, committed units still `success`, fences advanced for 1–2 only.
  - `TestPruneRounds` (dbtest, retention 90 days via `clock_timestamp()`): closed round wholly older than cutoff deleted with children; open round older than cutoff kept; straddling round (head old, child in window) kept whole; reversed child time (child `started_at` older than head) uses `GREATEST`; closed round with a running child kept; new heads (`round_version = 1`) never deleted by the legacy branch; legacy rows older than cutoff deleted unless `running`; `assets_sync_units` untouched; batches of 500 roots; cutoff computed by DB (host clock faked +1 year has no effect).
  - `TestPruneReapsFirst` (sync pkg): `PruneSyncRuns` calls `ReapExpiredRuns` before `Prune`.
  - `TestStartReaperRunsAsync` (unit): returns immediately with a blocking repo; one pass at start, one per tick.
  - `TestConfigRetentionVsTimeout`: retention 1 day + `sync_timeout` 13h → error above; retention 1 day + 11h → OK.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... -run 'Reap|Prune|ProcessStopsMidRound|CrashAfterPin'` and `go test -race -count=1 ./internal/infra/config/ ./internal/modules/assets/sync/ -run 'RetentionVsTimeout|StartReaper|PruneReapsFirst'` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; wire `StartReaper(moduleCtx, engine, in.Logger, assetsync.ReapInterval)` under `module.workers`.
- [ ] **Step 4: Run** Step 2 commands and `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): reap expired sync runs and prune whole rounds`

### Task 8: Rounds list and detail API (spec §API, §Round state)

**Files:**
- Create: `sync/runs/rounds.go` (CTE + derivation), `sync/runs/rounds_dbtest_test.go`, `sync/runs/rounds_test.go`, `cmd/optimus/sync_rounds_routes_test.go`
- Modify: `sync/runs/{dto,service,handler}.go`, Swagger outputs (`api/docs/`, `docs/api/swagger.json`)

**Interfaces:**
- Consumes: `expiredSQL`, close reasons, `unitspec.ParseElement`.
- Produces:
```go
const ( RoundLegacy = "legacy"; RoundSkipped = "skipped"; RoundPlanning = "planning"; RoundPlanningInterrupted = "planning_interrupted"
        RoundPlanningFailed = "planning_failed"; RoundRunning = "running"; RoundComplete = "complete"; RoundPartial = "partial" )
// unit states: ok | empty | failed | running | interrupted | pending | omitted
type RoundsQuery struct{ AccountID uint64 `form:"account_id"`; Provider string `form:"provider"`; State string `form:"state"`; Latest bool `form:"latest"`; Skipped *bool `form:"skipped"`; Page int `form:"page,default=1"`; Size int `form:"size,default=20"` }
type RoundsFilter struct{ AccountID uint64; Provider, State string; Latest, Skipped bool; Page, Size int }
type RoundPlanning struct{ Status string `json:"status"`; FinishedAt *time.Time `json:"finished_at"`; ErrorCode *int32 `json:"error_code"` }
type RoundItem struct {
    RoundID uint64 `json:"round_id"`; CloudAccountID uint64 `json:"cloud_account_id"`; CloudAccountName, Provider string
    ScopeRevision, CurrentRevision int64; Trigger string; StartedAt time.Time; FinishedAt *time.Time
    Planning RoundPlanning; State string; CloseReason *string
    Planned, Succeeded, Empty, Failed, Running, Interrupted, Pending, Omitted int64; Coverage *float64
} // JSON snake_case as spec §API
type RoundUnit struct{ Identity, Region, Zone, State string; RunID *uint64; StartedAt, FinishedAt *time.Time; ItemsSeen *int32; ErrorCode *int32 }
type RoundDetail struct{ RoundItem; AsOf time.Time `json:"as_of"`; Units []RoundUnit `json:"units"`; UnplannedRuns []Summary `json:"unplanned_runs"` }
type RoundsResponse struct{ AsOf time.Time `json:"as_of"`; Items []RoundItem `json:"items"`; Total int64 `json:"total"` }
func (r *Repo) Rounds(ctx context.Context, g scope.Grants, f RoundsFilter) (*RoundsResponse, error)
func (r *Repo) Round(ctx context.Context, g scope.Grants, id uint64) (*RoundDetail, error) // not visible head → apperr.CodeNotFound (40401)
func (s *Service) Rounds(ctx context.Context, q RoundsQuery) (*RoundsResponse, error)
func (s *Service) Round(ctx context.Context, id uint64) (*RoundDetail, error)
var roundsBetweenReads func() // test seam between count and page
```
Query order (one RR read-only tx, `as_of` captured first and bound everywhere): readable live accounts → account/provider → heads (`skipped=false` excludes skipped) → if `latest`, latest head per account by admission order → derive state and counts → filter `state` → count and page, `ORDER BY id DESC`. Page-first aggregation only without `state`. Round `finished_at`: head `finished_at` for skipped/failed/interrupted, `closed_at` for closed, expiry for open expired, else null. Open expired heads display as closed `expired` and their `pending` units as `omitted`. Coverage = succeeded / planned for running (progress), complete and partial; `null` otherwise. Mount: `read.GET("/sync-rounds", h.Rounds)`, `read.GET("/sync-rounds/:id", h.Round)` on the existing nested group (`/sync-rounds/summary` is registered in Task 9 before `:id`).

- [ ] **Step 1: Write failing tests**
  - `TestValidateRoundsQuery` (unit): bad `state`/`provider` → `CodeValidation`; `size=201` → error; `skipped` default true.
  - `TestRoundStates` (dbtest, one head per spec §Round state row): legacy success/failure/interrupted heads (`round_version NULL`) → `legacy`, coverage null; skipped → `skipped`; running not expired → `planning`; running expired and failed `43211` → `planning_interrupted`; failed other code → `planning_failed`; success open not expired → `running` with progress coverage; closed all ok/empty → `complete` 1.0; open expired → `partial`/`complete` with `close_reason` displayed `expired`.
  - `TestRoundOneThirdExample`: one empty success, one failure, one omitted (closed `stopped_identity`) → `partial`, coverage `1/3`, `empty = 1`, `succeeded = 1`, `failed = 1`, `omitted = 1`.
  - `TestRoundsPendingVsOmitted`: open head, no child → `pending`; closed → `omitted`; open expired before reaping → `omitted`.
  - `TestRoundsDroppedUnitNotInCoverage`: unit in round N's plan, absent from N+1's → N+1 `planned` excludes it, its fence unchanged, its rows not pruned.
  - `TestRoundsWholeAccountTruthTable` on list, detail and totals: zero grants, partial grant, action-only, manage-only, deleted account, unreadable `account_id` → empty / `40401`; whole-account read → visible.
  - `TestRoundsStateFilterAcrossPages`: sparse `state=partial` across 3 pages, ties on `started_at`, `latest+state`, `skipped=false`; `total` equals filtered count.
  - `TestRoundsExpiryCrossingSameAsOf`: `roundsBetweenReads` sleeps past a running head's expiry → count and page both `running`, same `as_of`; next request → `planning_interrupted`/`partial`.
  - `TestRoundDetailUnits`: units in plan order with identity, region, zone (GCP zone unit), state, `run_id`, times, items, `error_code`; `unplanned_runs` empty; child id or invisible head → `40401`.
  - `TestRoundsMultiProcessHeads`: two concurrent heads for one account each with a child of the same identity → both listed; unique index per parent holds.
  - Route `TestSyncRoundsRoutePermissions`: missing either code → 403; both → 200; both without whole-account grant → empty.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/sync/runs/ -run ValidateRounds`, `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ -run 'TestRound'`, `go test -race -count=1 ./cmd/optimus -run TestSyncRoundsRoute` → FAIL.
- [ ] **Step 3: Implement** repo → service → handler with Swagger annotations for every param.
- [ ] **Step 4: Run** Step 2 commands, `make swag && make swagger-diff`, `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): sync rounds list and detail API`

### Task 9: Rounds summary and account `last_round` (spec §Latest head, §API summary, §False-success fixes Accounts)

**Files:**
- Create: `sync/runs/summary.go`, `sync/runs/summary_dbtest_test.go`, `account/last_round_test.go`
- Modify: `sync/runs/{dto,service,handler}.go` (summary route registered before `/sync-rounds/:id`), `account/{dto,service,handler,repo}.go`, `module/wire.go` (adapter), `account/scope_dbtest_test.go`, Swagger outputs

**Interfaces:**
- Consumes: Task 8 derivation (shared CTE).
- Produces:
```go
// sync/runs/summary.go
type RoundProgress struct{ Succeeded, Planned int64 }
type RoundSummary struct {
    AsOf time.Time; Accounts, Missing, Legacy, PriorRevision, Failed, Partial, Running, Complete int64
    Progress RoundProgress; NewestCompleteAt, OldestCompleteAt *time.Time
} // JSON: as_of, accounts, missing, legacy, prior_revision, failed, partial, running, complete, progress{succeeded,planned}, newest_complete_at, oldest_complete_at
func (r *Repo) RoundSummary(ctx context.Context, g scope.Grants, provider string) (*RoundSummary, error)
type RoundBrief struct{ RoundID uint64; State string; Coverage *float64; StartedAt time.Time }
func (r *Repo) LatestRounds(ctx context.Context, accountIDs []uint64) (map[uint64]RoundBrief, error) // latest non-skipped head by admission order; caller pre-filters IDs
// account
type LastRound struct{ RoundID uint64 `json:"round_id"`; State string `json:"state"`; Coverage *float64 `json:"coverage"`; StartedAt time.Time `json:"started_at"` }
type LastRoundReader func(ctx context.Context, accountIDs []uint64) (map[uint64]LastRound, error)
func (s *Service) SetLastRoundReader(r LastRoundReader)
func WithRoundAccess(syncRead, resourceRead bool) WriteOption // also accepted by List and Get
// Summary gains: LastRound *LastRound `json:"last_round,omitempty"`; limit() clears it
func (s *Service) List(ctx context.Context, query ListQuery, opts ...WriteOption) (*ListResponse, error)
func (s *Service) Get(ctx context.Context, id uint64, opts ...WriteOption) (*Detail, error)
```
Buckets with precedence `missing` > `legacy` > `prior_revision` > `failed` > `partial` > `running` > `complete` exactly per spec §API table; skips never count; `accounts` = whole-readable live accounts (optionally by provider). `last_round` set only when `syncRead && resourceRead && g.WholeAccountRead(id)`; the handler resolves the caller's codes once per request from `PermissionLookup` (generalising `holdsReadCode`) and passes `WithRoundAccess` to list, detail and every write response. Existing `last_sync_*` fields unchanged. Mount `read.GET("/sync-rounds/summary", h.RoundSummary)`.

- [ ] **Step 1: Write failing tests**
  - `TestLatestHeadAdmissionOrder` (dbtest): later-admitted failed head with lower `started_at` than an earlier complete head → latest = failed, summary `failed`; future-dated legacy head then a current round → latest = current round, bucket not `legacy`.
  - `TestRoundSummaryCases` (dbtest): zero readable accounts → `accounts = 0`; account with no runs → `missing`; only skips → `missing`; scope edit after a complete round → `prior_revision`; mixed legacy/current → `legacy` 1 + `complete` 1; 201 accounts with the oldest-id account's latest round failed → `failed = 1` (no pagination effect); running round → `running` and progress `{succeeded, planned}`; `newest_complete_at`/`oldest_complete_at` over complete accounts only; process-stopped round → `partial` before and after reaping.
  - `TestRoundSummaryScope`: partial grant, action-only, manage-only, deleted account excluded from `accounts`; provider filter.
  - `TestAccountLastRoundGating` (dbtest, list, detail, create/update responses): whole-account reader with both codes → `last_round` present with state/coverage; missing `assets:sync:read` or `assets:resource:read` (incl. account-only users) → key absent; partial-grant (non-whole) → absent; limited rows serialise exactly the six fields.
  - Route test: `GET /sync-rounds/summary` with either code missing → 403.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ ./internal/modules/assets/account/ -run 'LatestHead|RoundSummary|AccountLastRound'` and `go test -race -count=1 ./cmd/optimus -run TestSyncRoundsRoute` → FAIL.
- [ ] **Step 3: Implement**; wire adapts `runsRepo.LatestRounds` into `account.LastRoundReader`.
- [ ] **Step 4: Run** Step 2 commands, `make swag && make swagger-diff`, `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped sync round summary and account last round`

### Task 10: Runs `round_id`, derived run state and health expiry (spec §API `/sync-runs`, `/sync-health`)

**Files:**
- Modify: `sync/runs/{dto,repo,service,handler}.go` (list), `sync/runs/health.go:132,186-189,247-249`, `sync/runs/scope_dbtest_test.go`, `sync/runs/health_dbtest_test.go`, `module/wire.go` (`WithHealth` drops its bound; repo legacy bound used), Swagger outputs

**Interfaces:**
- Produces:
```go
// ListQuery/ListFilter gain RoundID uint64 `form:"round_id"`
// Summary gains: ParentRunID *uint64 `json:"parent_run_id"`; State string `json:"state"` // running|interrupted|success|failed|skipped
// ListResponse and HealthResponse gain AsOf time.Time `json:"as_of"`
func (s *Service) WithHealth(repo healthRepository) *Service
// healthRepository.Health(ctx, g, f) — bound comes from the repo's expiry rule and the tx as_of
```
Derived run `state`: `running` if running and not expired at `as_of`; `interrupted` if running expired or `failed` with `error_code = 43211`; else raw status. `round_id` must name a visible planning head (else empty page, `total = 0`) and matches the head plus its children. Health: both CASEs use `expiredSQL(…, as_of)` and map `failed` + `43211` to `interrupted`; `runningStateSQL` replaced.

- [ ] **Step 1: Write failing dbtests**
  - `TestRunsRoundIDFilter`: head id → head + children only; child id → empty; invisible head (partial grant, deleted account) → empty; combined with `status`.
  - `TestRunsDerivedState`: expired running → `interrupted` (raw `running`); `43211` failed → `interrupted`; skipped → `skipped`; `as_of` returned and equal across count/page.
  - `TestSyncHealthExpiryBoundary`: running unit and planning at `expires_at - 1s` → `running`, `+1s` → `interrupted`; reaped `43211` unit → `interrupted` (not `failed`); legacy rows still use `started_at + sync_timeout + 5 min`; skipped rows still excluded; existing `TestSyncHealth*` pass unchanged otherwise.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs/ -run 'RunsRoundID|RunsDerivedState|SyncHealth'` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 command, `make swag && make swagger-diff`, `make test` → PASS.
- [ ] **Step 5: Commit** `feat(assets): round filter and derived state for sync runs`

### Task 11: Sync Center menus, seed, routes and redirects (spec §Sync Center UI)

**Files:**
- Create: `web/src/views/assets/SyncCenter.vue`, `web/src/views/assets/__tests__/SyncCenter.test.ts`, `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts`
- Modify: `internal/seed/seed.go:288-290`, `internal/seed/seed_test.go:278,300,433`, `web/src/test/fixtures/menu-contract.json`, `web/src/views/assets/sections.ts`, `web/src/utils/section-access.ts`, `web/src/hooks/useSectionNav.ts`, `web/src/router/{static-routes,dynamic-routes,guards}.ts` (+ their tests), `web/src/components/AppSidebar.vue:137-148`, `web/src/views/assets/Inventory.vue:26,46`, `web/src/views/assets/cloud-accounts/List.vue:283`, `web/src/views/dashboard/Index.vue:69`, `web/src/views/dashboard/estate.ts:42`, `web/src/views/assets/components/use-asset-list.ts:5,88`, `internal/infra/webui/webui.go:110-130`, `internal/infra/webui/webui_test.go`, locales

**Interfaces:**
```ts
// sections.ts
export const syncRunsSection = { key: 'runs', label: 'menu.assets.sync_runs', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true } as const
export const syncSections = [
  { key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] },
  syncRunsSection,
] as const // Task 12 inserts syncRoundsSection between them
export const inventorySections // vpcs, firewalls, instances, databases, search (accounts and sync-runs removed)
// section-access.ts
export function anySectionOpen(sections: readonly SectionAccess[], granted: readonly string[] | ((code: string) => boolean)): boolean
// useSectionNav.ts: SectionGroup['key'] gains 'sync' { base: '/assets/sync', label: 'menu.assets.sync_center', sections: syncSections, owns: under('/assets/sync'), requested: route => route.meta.syncSection }
// route meta: dynamic 'assets.inventory' and 'assets.sync' carry meta.sectionGroup ('inventory' | 'sync'); guards.ts denies unless anySectionOpen(sectionGroups[key].sections, has)
```
Seed: `assets` parent `PermissionCode: nil`; `assets.inventory` `sp("assets:resource:read")`; new `{Code: "assets.sync", Name: "menu.assets.sync_center", Path: "/assets/sync", Component: "assets/SyncCenter"}` after Inventory (NULL code). Static routes `assets/sync/:section` per `syncSections` (`name: assets.sync.<key>`, `meta: {...sectionRouteMeta(section), syncSection: key}`); guarded redirects (pattern `static-routes.ts:119-128`, keep `query` and `hash`): `/assets/inventory/accounts`, `/assets/cloud-accounts` → `/assets/sync/accounts`; `/assets/inventory/sync-runs`, `/assets/sync-runs` → `/assets/sync/runs`. Webui allows `/assets/sync`, `/assets/sync/accounts`, `/assets/sync/runs` and keeps every existing inventory and legacy path. i18n: `menu.assets.sync_center`.

- [ ] **Step 1: Write failing tests**
  - Go `TestSeedAssetsMenus`: parent `permission_code IS NULL`, children `assets.inventory` (`assets:resource:read`), `assets.sync` (NULL) in that order; `TestSeedUpgradeAssetsParentNull`: an existing DB with parent `assets:resource:read` → after seed NULL, menu IDs preserved. `TestMeMenusIncludesSyncCenterRaw` (rbac): account-only user's `/me/menus` contains `assets` > `assets.sync`.
  - Go `TestKnownAssetsPage` table: `/assets/sync`, `/assets/sync/accounts`, `/assets/sync/runs` → true; `/assets/sync/x`, `/assets/sync/runs/1` → false; `/assets/inventory/search`, `/assets/inventory/accounts`, `/assets/cloud-accounts`, `/assets/sync-runs` still true.
  - Vitest `AppSidebar.menu-matrix.test.ts` (rows: none; account only; resource only; sync only; sync+resource; account+sync without resource; all) asserting sidebar items, first accessible section, active menu, hidden single-section switcher, and the API spy records no unauthorised request (e.g. sync+resource never calls `/assets/cloud-accounts`; sync only renders no Assets entry).
  - Vitest `static-routes.test.ts`: four redirects preserve `?account_id=3&view=health#x`; redirect denied when target section not permitted.
  - Vitest `guards.test.ts` / `dynamic-routes.test.ts`: `/assets/sync` without any sync section → denied; with account read → lands on `accounts`.
  - Vitest `menu-contract` fixture test passes with the new entry.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/infra/webui/ -run KnownAssetsPage`, `go test -tags dbtest -race -count=1 ./internal/seed/ ./internal/modules/rbac/ -run 'SeedAssetsMenus|SeedUpgradeAssetsParentNull|MeMenusIncludesSyncCenter'`, `cd web && bun x vitest run src/components src/router src/views/assets` → FAIL.
- [ ] **Step 3: Implement**; `SyncCenter.vue` mirrors `Inventory.vue` (accounts → `cloud-accounts/List.vue`, runs → `sync-runs/List.vue`); links updated to `/assets/sync/...`.
- [ ] **Step 4: Run** Step 2 commands, `cd web && bun run typecheck && bun run lint && bun run i18n:check` → PASS.
- [ ] **Step 5: Commit** `feat(web): Sync Center menu, routes and redirects`

### Task 12: Rounds page, drawer and Runs `round_id` chip (spec §Rounds page, §Runs round_id wiring)

**Files:**
- Create: `web/src/views/assets/sync-rounds/List.vue`, `web/src/views/assets/sync-rounds/RoundDrawer.vue`, `web/src/views/assets/sync-rounds/__tests__/List.test.ts`
- Modify: `web/src/api/assets/sync.ts`, `web/src/types/assets.ts`, `web/src/views/assets/sections.ts`, `web/src/views/assets/SyncCenter.vue`, `web/src/views/assets/sync-runs/Runs.vue:83-94`, `web/src/views/assets/sync-runs/__tests__/List.test.ts`, `internal/infra/webui/webui.go` (+ `rounds`), `internal/infra/webui/webui_test.go`, locales

**Interfaces:**
```ts
export const syncRoundsSection = { key: 'rounds', label: 'menu.assets.sync_rounds', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true } as const
export type RoundState = 'legacy' | 'skipped' | 'planning' | 'planning_interrupted' | 'planning_failed' | 'running' | 'complete' | 'partial'
export type RoundUnitState = 'ok' | 'empty' | 'failed' | 'running' | 'interrupted' | 'pending' | 'omitted'
export type SyncRunState = 'running' | 'interrupted' | 'success' | 'failed' | 'skipped'
export interface SyncRoundListParams { account_id?: number; provider?: Provider; state?: RoundState; latest?: boolean; skipped?: boolean; page?: number; size?: number }
// SyncRunListParams gains round_id?: number; SyncRunSummary gains parent_run_id: number | null; state: SyncRunState
listRounds(params): Promise<{ as_of: string; items: SyncRound[]; total: number }>
getRound(id: number): Promise<SyncRoundDetail>
getRoundSummary(params?: { provider?: Provider }): Promise<SyncRoundSummary>
```
URL state of the rounds page: `account_id, provider, state, latest, page, size, round` (drawer). Generation token drops late list and drawer responses. Drawer lists units with state tags; `pending`/`omitted` show the `close_reason` text; link "View runs" → `/assets/sync/runs?round_id=<id>`. Runs: `round_id` read from the URL resets restored filters and page to defaults, shows removable "Round #id" chip; clearing removes it from the URL; status column shows derived `state`. i18n: `menu.assets.sync_rounds`, `assets.sync_rounds.*` (states, close reasons, unit states), `assets.sync.run_state.interrupted`.

- [ ] **Step 1: Write failing Vitest**
  - Rounds list: renders coverage `1/3` and state tag for the one-third fixture; filters write URL; `round=7` opens the drawer; closing removes it; a late response for an older generation is dropped (list and drawer); `legacy` row reads "Recorded before rounds"; Back restores previous filter.
  - Drawer: `pending` vs `omitted` text uses `close_reason` (`stopped_identity`, `expired`); "View runs" link target.
  - Runs: `?round_id=5` resets a restored `status=failed` filter and page 3 to defaults and calls `listRuns({round_id: 5, page: 1, …})`; chip "Round #5"; clear → URL without `round_id`, list reloaded; Back and reload keep/restore the chip; `state='interrupted'` row reads "Interrupted" before and after reaping fixtures.
  - Sections: rounds section hidden without both codes; Go `TestKnownAssetsPage` gains `/assets/sync/rounds` → true.
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/assets/sync-rounds src/views/assets/sync-runs` and `go test -race -count=1 ./internal/infra/webui/` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 commands, `cd web && bun run typecheck && bun run lint && bun run i18n:check` → PASS.
- [ ] **Step 5: Commit** `feat(web): sync rounds page and runs round filter`

### Task 13: Dashboard summary and account round cell (spec §False-success fixes)

**Files:**
- Modify: `web/src/views/dashboard/Index.vue:186-201`, `web/src/views/dashboard/__tests__/Index.test.ts`, `web/src/views/assets/cloud-accounts/List.vue:58-69,280-284`, `web/src/views/assets/cloud-accounts/__tests__/List.test.ts`, `web/src/types/assets.ts` (`last_round`), locales

**Interfaces:**
```ts
export function summaryTone(s: SyncRoundSummary): { tone: 'failed' | 'partial' | 'unknown' | 'running' | 'success' | 'idle'; key: string; params?: Record<string, unknown> }
// precedence failed > partial > (legacy | prior_revision | missing → unknown) > running > complete; accounts = 0 → idle 'dashboard.summary.no_visible_runs'
```
Keys (both locales): `dashboard.summary.synced` ("Synced {time}" from `newest_complete_at`, only when `accounts > 0 && complete === accounts`), `dashboard.summary.partial` ("Partially synced: {n} accounts incomplete"), `.failed`, `.legacy` ("Unknown (recorded before rounds)"), `.prior_revision` ("Scope changed, not yet synced"), `.missing` ("Never synced in retention"), `.running` ("Running ({x} / {y} units)"). Within "unknown", legacy text wins over prior_revision over missing. The summary is fetched only when `showRuns` (same codes); the runs feed shows derived `state`. Accounts: column relabelled `assets.cloud_accounts.latest_run` ("Latest run"); new round cell renders only when `last_round` is present and links to `/assets/sync/rounds?round=<id>`; the Health deep link and its dual check stay unchanged.

- [ ] **Step 1: Write failing Vitest**
  - `summaryTone` table: skipped-only (`missing`) → unknown; partial → partial; running with progress and a partial account → partial (progress shown beside it); crash before first unit (open head, 0 children; summary `partial` after expiry) → partial, never synced; last success of a partial round → partial; legacy success/failure/interrupted → legacy text in en-US and zh-CN; first current round complete → synced; zero accounts → "No visible sync runs"; 201 accounts with one failed → failed; process-stopped round before and after reaping → partial.
  - Dashboard: no summary request without both codes; feed row with `state: 'interrupted'` shows "Interrupted".
  - Accounts: round cell and drawer link hidden when `last_round` absent (account-only user, missing either code, limited row); shown with state and coverage when present; Health link behaviour unchanged; column header "Latest run".
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/dashboard src/views/assets/cloud-accounts` → FAIL.
- [ ] **Step 3: Implement**.
- [ ] **Step 4: Run** Step 2 command, `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 5: Commit** `feat(web): round-based dashboard freshness and account round cell`

### Task 14: PR 1 measurements, plan-storage and health-index decisions (spec §Performance validation PR 1, §Health index)

**Files:**
- Create: `tests/perf/rounds_perf_dbtest_test.go`, `tests/perf/publish_perf_dbtest_test.go`, `tests/perf/health_index_dbtest_test.go`, `tests/perf/harness.go` (`//go:build dbtest`)
- Modify (conditional, before merge only): `migrations/00027_add_sync_units_and_rounds.sql`, `sync/runs/health.go`, `docs/architecture/inventory.md` (results)

**Interfaces:**
```go
// tests/perf/harness.go — every test t.Skip unless OPTIMUS_PERF=1
func restore(t *testing.T, db *gorm.DB, staged string) // truncate + INSERT … SELECT + ANALYZE, outside timing
func timeIt(t *testing.T, n int, fn func()) (p50, p95 time.Duration)
func contenderLockWait(t *testing.T, db *gorm.DB, accountID uint64, start <-chan struct{}) time.Duration // UPDATE cloud_accounts after the publish tx holds the lock
```
Environment: PostgreSQL 17-alpine defaults, Colima 4 CPU / 6 GiB, warm buffers, 30 iterations.

- [ ] **Step 1: Write the harness tests**
  - `TestPerfRoundsStorage`: 20 accounts × 5 regions × 4 AWS types, 96 rounds/day × 90 days → 172,800 heads, 3.46 M children; record heap/TOAST/index bytes of `assets_sync_runs` and of `planned_units` (`pg_column_size` sum); `GET /sync-rounds` p95 for all, `latest`, `state`, `latest+state`, and `/sync-rounds/summary` (budget ≤ 100 ms each) — `t.Errorf` on breach.
  - `TestPerfFenceAdmissionSettlement`: planning insert, child insert (guard), settlement, closure each < 1 ms p95.
  - `TestPerfReapAndPrune`: 500-row reaper batch and 500-root prune batch duration and lock hold.
  - `TestPerfPublishBaseline`: fenced publish (nil observer) on one AWS instance unit and one AWS network unit (VPC:subnet 1:4) at N = 1k/5k/50k + N tombstones, zero-change and mass-change (100% status flips, 10% address changes, 10% inserted, 10% missing, 5% tombstones reactivated): transaction p50/p95, contender lock wait p95, heap high-water (1 ms `runtime/metrics` sampling), WAL bytes (`pg_stat_wal`).
  - `TestPerfHealthIndex`: `EXPLAIN (ANALYZE, BUFFERS)` "Health, all accounts" at 5k/50k for (a) current query, (b) candidate `CREATE INDEX idx_assets_sync_runs_health ON assets_sync_runs(cloud_account_id, scope_revision, resource_type, location_type, location, started_at DESC, id DESC) WHERE status <> 'skipped' AND resource_type <> 'planning'` with `cur AS NOT MATERIALIZED` (or branches on the base table); report p95, temp spill, insert cost.
- [ ] **Step 2: Run** `OPTIMUS_PERF=1 go test -tags dbtest -count=1 -timeout 2h ./tests/perf/ -v` → numbers printed; record them.
- [ ] **Step 3: Decide plan storage.** If `planned_units` storage > 200 MB: add to 00027 `assets_sync_plans(id BIGSERIAL PRIMARY KEY, digest BYTEA NOT NULL UNIQUE, units TEXT[] NOT NULL CHECK (cardinality(units) > 0))` and replace `planned_units` with `plan_id BIGINT NULL REFERENCES assets_sync_plans(id)` (CHECK moved accordingly), update admission/derivation SQL and Task 1 counts to 41 tables / 40 business (smoke, test_release, acceptance seeding). Else keep `planned_units`.
- [ ] **Step 4: Decide health index.** Keep index + query rewrite in 00027 only if 50k p95 improves ≥ 30 %, no temp spill, and planning insert, child insert, settlement each stay < 1 ms; else leave both out. Record before/after plans either way.
- [ ] **Step 5: Run** `make test`, `go test -tags dbtest -race -count=1 ./cmd/optimus ./internal/modules/assets/...`, `make test-release` → PASS (after any 00027 change).
- [ ] **Step 6: Commit** `test(assets): phase 1B PR 1 measurements and storage decisions`

### Task 15: Docs, operator upgrade instructions and release checks (spec ⑤)

**Files:**
- Modify: `docs/architecture/inventory.md` (fencing, expiry precedence, rounds, closure, retention, summary, Task 14 measurements and decisions, gap: units dropped from a plan without a scope change are never swept and never in coverage), `docs/architecture/platform.md` (Assets menus, `anySectionOpen`), `docs/workspace-tabs.md` (Sync Center, rounds URL state, Runs `round_id`), `docs/testing/inventory.md` (round, fence and reaper checks with operator SQL and expected outcomes), `docs/operations/configuration.md` (retention × 24h > 2 × timeout), `docs/operations/recovery.md:40` (row "unreleased (after v0.1.6) | 00027" + upgrade notes), `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md` ("S + R" wording), `AGENTS.md` (Status: head `00027_add_sync_units_and_rounds.sql`, next 00028; 00024–00027 unreleased; commands `make migrate-new` next 00028)

- [ ] **Step 1: Write the operator upgrade instructions** in `docs/operations/recovery.md` under the head table (the release-preparation PR copies them verbatim into `docs/releases/vX.Y.Z.md`): stop every old binary before starting the new one (Compose `up` recreates the container; a pre-1B writer cannot be fenced); fences initialise from existing `last_seen_at`, so a host clock ahead of the DB clock can delay a unit's first round (logged `43101`); legacy rows read "Unknown (recorded before rounds)" on the dashboard until each account's first round; Accounts and Runs moved to Sync Center with old URLs redirected; `sync_run_retention_days × 24h` must exceed `2 × sync_timeout` or startup fails.
- [ ] **Step 2: Write the operator SQL checks** in `docs/testing/inventory.md` with expected outcomes: latest head per account and its state; open heads past `expires_at` (expect 0 after one reaper pass); children per head vs `cardinality(planned_units)`; `assets_sync_units` fence rows advancing per round; no `43208` on rows with `expires_at < finished_at`.
- [ ] **Step 3: Fold the rest** of the docs listed above; mark the spec's PR 1 sections as implemented (spec stays until PR 2 folds).
- [ ] **Step 4: Run final gates**
  `make swag && make swagger-diff`, `make perm-check` (unchanged), `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, `make test-release` (40 tables / head 27, or 41 / 27 if Task 14 added the plan table), `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test && bun run build` → all PASS.
- [ ] **Step 5: Commit** `docs(assets): phase 1B PR 1 architecture, operations and upgrade notes`
- [ ] Out of plan scope, recorded separately: real-provider and operator acceptance on Dev (fixture and CI evidence never substitute).
