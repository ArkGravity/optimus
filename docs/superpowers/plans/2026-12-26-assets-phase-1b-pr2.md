# Assets Phase 1B PR 2 (1B-2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Write-only change records for governed asset fields, authoritative
disappearances and local scope exits, captured inside the fenced publish
transaction and the account cascades. Includes baselines, gap tracking, a
kill switch and change retention, all through migration 00028, plus PR 2's
own measurements, docs and release checks.

**Architecture:** 00028 adds `assets_changes` (no FK to runs). A new package
`internal/modules/assets/changes` (imports `models`, `gorm`, `unitspec`
only; scalar context, never `account` or `sync` types) owns Projection v1,
the Go address normaliser, the per-table projector registry, the publish
`Capture` (pre-read → compare → reconcile → pair → batch insert → baseline/gap
update), the cascade writer and the pruner. `sync` adapts a `Capture` to its
existing `PublishObserver` (unchanged interface) per unit publish. `account`
turns its cascade into per-table `UPDATE … RETURNING` and hands the rows to
the cascade writer in the same transaction. Baseline and gap state live in
the 00027 columns of `assets_sync_units`.

**Tech Stack:** Go 1.25, GORM, PostgreSQL 17, Goose, pgx v5.9.2, `net/netip`.

**Spec:** `docs/superpowers/specs/2026-12-25-assets-phase-1b-design.md`
(binding; "spec §X" refers to its sections; PR 2 = spec tasks ⑥–⑧ only).
The base is merged `main` at `6d2f290` (PR #47, same tree as `d42d2e3`).
The plan for PR 1 (`docs/superpowers/plans/2026-12-25-assets-phase-1b-pr1.md`)
is the format model.

**Branching.** Work continues on `feature/assets-phase-1b-pr2`, branched from
`6d2f290`. This plan is already committed there; no task commits it again.

**Scope ruling (no creep).** The spec makes change records **write-only in
1B**. Non-goals: "Any change-record read API or UI (Phase 2)". Resolved
decisions: "Capture only; operator SQL with expected outcomes". Constraints:
"change records unreadable in 1B". This PR therefore adds **no** read
endpoint, DTO, handler, permission code, menu, route, web view or locale key.
The Phase 2 read rule is fixed in docs only. Swagger, permission catalog,
`web/` and `menu-contract.json` must be unchanged, and the gates assert this.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

- One migration, `migrations/00028_create_asset_changes.sql`: table
  `assets_changes`, its six CHECKs (`ck_assets_changes_provider|family|kind|source|exit|updated`)
  and three indexes (`idx_assets_changes_asset`, `idx_assets_changes_account`,
  `idx_assets_changes_recorded_brin` BRIN on `recorded_at`), **verbatim from
  spec §Migration 00028**. Down drops the table (indexes and constraints go with
  it). **41 tables incl. Goose (40 business), head 28.** 00027 is frozen and is
  never edited. `cmd/optimus/migrate_tags_observed_test.go:88` stays at 26,
  and `migrate_sync_rounds_test.go` keeps its explicit 26/27 targets.
- Kinds: `first_seen|updated|missing_sweep|reappeared|scope_removed|account_deleted`.
  Sources: `sync` (first four kinds, `run_id` and `round_id` NOT NULL),
  `scope_change` (`scope_removed`), `account_delete` (`account_deleted`),
  both with `evidence='local_scope'` and NULL run/round. Evidence ∈
  `sweep|local_scope`. Exits carry `asset_deleted_at`. `updated` has ≥ 1
  changed field.
- Asset key `provider:family:asset_row_id`. `provider + family` names the
  table: `vpc`/`subnet` are separate tables of one network unit, and AWS/Aliyun
  `security_group` records as family `firewall`. Every in-memory map is keyed
  by `(table, id)`, never by ID alone.
- Projection v1, `ProjectionVersion = 1`: instance `status` (raw native
  status: AWS `state`, Aliyun/GCP `native_status`) and `addresses` (sorted,
  de-duplicated canonical IPs over all NICs, private and public,
  IPv4-mapped unmapped, invalid skipped); database `publicly_accessible`
  (`true|false|null`) and `engine_version`. vpc, subnet and firewall have no
  fields. Database status is excluded.
- JSON shape (plan decision where the spec is silent): `updated` → `before`/`after`
  hold only the changed fields. `first_seen` and `reappeared` → `after` = full
  projection, `before` NULL. `missing_sweep` → `before` = pre-read projection,
  `after` NULL. Cascade exits → both NULL (RETURNING carries no projection).
  A family with no fields stores NULL, never `{}`. `unknown → known` =
  `updated` with JSON `null` in `before`.
- Times: sync `observed_at = SweepAt`. Cascade `observed_at = $now`, where
  `$now = clock_timestamp()` is read **once** per cascade.
  `previous_observed_at` is the pre-read `last_seen_at` for `updated`,
  `missing_sweep` and cascade exits, NULL for `first_seen`, and the paired exit's
  `observed_at` for `reappeared` (else NULL). `recorded_at` uses its column default.
  No host clock anywhere.
- Reappearance pairing: the gap end `G` is fixed **before pairing**:
  `G = SweepAt` if the unit row has `change_gap_started_at` set (recovery
  publish), else `COALESCE(change_gap_ended_at, '-infinity')`. A candidate is
  an exit row (kind ∈ exits) of the same `(provider, family, asset_row_id)`
  with `asset_deleted_at = <tombstone's stored deleted_at from the pre-read>`
  and `observed_at > G`. Exactly one candidate → its `observed_at` and
  `evidence`. Zero or several → NULL and `evidence='sweep'`.
- Baseline: a unit is in baseline mode while `change_baseline_at IS NULL`,
  and also on a recovery publish. Baseline suppresses **only** `first_seen`. The
  first successful **enabled** publish (empty included) sets
  `change_baseline_at = SweepAt, change_baseline_run_id = run_id`. A failed
  publish rolls this back.
- Kill switch `assets.change_records_enabled` (default `true`). When it is
  disabled, a publish does no pre-reads, inserts or reconciliation, and only
  sets `change_gap_started_at = COALESCE(change_gap_started_at, SweepAt)`. The
  first enabled publish after a gap sets `change_gap_ended_at = SweepAt`,
  clears `change_gap_started_at` and counts as baseline. A disabled cascade
  writes no rows. It sets `change_gap_started_at = COALESCE(…, $now)` and
  resets the baseline of the affected units: on removal, units of the removed
  regions; on deletion, every unit of the account. Fencing, completeness,
  settlement, sweep verification and scope checks always stay on.
- Region removal (enabled): one `scope_removed` per live row, `scope_revision`
  = the **new** revision, actor = editor. Baseline reset for the removed
  regions' units only (`location_type <> 'global' AND region = ANY($regions)`).
  GCP global units and other regions keep their baseline. Deletion (enabled):
  `account_deleted`, `scope_revision` = the locked account's revision, actor =
  deleter, no unit-row change. Rows that are already deleted are never touched
  again, so exits are never duplicated.
- Reconciliation: post-live = rows with `deleted_at IS NULL AND last_seen_at =
  SweepAt` in the unit predicate. The checks are `|post-live| = Stats.Seen` and
  `|missing| = Stats.SoftDeleted`, summed over the unit's tables, and every
  remaining pre-live key must be tombstoned by this publish. A mismatch rolls
  back with the safe database error (`apperr.CodeDBError` 10002, `asset
  persistence failed`) and one log `assets.sync.changes.inconsistent` with
  `run_id` and counts only. Recorder errors are stored as 10002 too.
- Writes: rows are buffered, and every cursor is closed before any insert.
  `CreateInBatches` uses 1,000 rows per statement. Zero diff inserts nothing.
- Retention `assets.change_retention_days` (default **180**, `0` disables;
  valid range `0..36500`, plan decision). It runs daily in its own cron entry
  `30 3 * * *`. Each transaction deletes a batch of 10,000 rows by
  `recorded_at < clock_timestamp() - make_interval(days => $n)`, repeating
  until zero. It never touches runs, resources or unit rows. Logs:
  `assets.changes.prune.completed` (`deleted`) and `assets.changes.prune.failed`.
  `run_id`/`round_id` may dangle in either direction (the run prune keeps each
  account's latest head however old; change prune is independent), which is
  documented.
- Cron writes change rows, never audit rows. Region-removal audit stays
  after commit. Deletion audit stays transactional. A recorder failure rolls
  back both.
- Read rule for Phase 2, documented only: a change row is readable exactly
  when its asset row is readable through the family detail with
  `include_deleted`. That means a live account join, `Grants.Predicate(family)`
  on the current asset row (`network` covers `vpc`/`subnet`), and soft-deleted
  assets only for whole-account readers. The zero value denies, and `System()`
  is for background work only.
- Environment: before any dbtest run `colima status`, `docker info`,
  `kubectl cluster-info` succeed on the `colima` contexts; then
  `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
- **Per-task gate (lesson from PR 1). No task is done until all of the
  following pass:** `make test`, `go vet -tags dbtest ./...` and the **full
  `make test-int`** (`go test ./... -tags=dbtest -race -count=1`, every
  package, not a selector), plus the scope gate below. Focused runs use
  `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache go test -tags dbtest -race -count=1 <pkg> -run <re>`.
  Run lint with `GOTOOLCHAIN=go1.25.0 make lint` when local Go > 1.25.
- **Scope gate (failing, every task and the final gate):**
  `git diff --exit-code 6d2f290 -- web api/docs docs/api docs/permissions.md internal/infra/permissions internal/seed`
  must exit 0. Any output is a failure, not information. (`web` covers
  `web/src/test/fixtures/menu-contract.json`; `internal/seed` holds the seed
  menus and permissions.)
- Commit only with operator authorization for this branch. Code comments
  are in English.
- **Shared fixtures (M1).** Cross-package dbtests use only the exported
  builders from Task 3 (`internal/modules/assets/assetstest` and the
  per-provider `providers/<p>/<p>test` fixture fetchers). Flows that combine
  `changes`, `sync`, `account` and providers live in external test packages
  (`changes_test`, `account_test`); no in-package `account` test imports
  `sync` (cycle through `sync/scope.go:14`). A publish is held in its
  fetch-to-lock window by the fixture fetcher's Fetch barrier, never by
  private `sync` failpoints.
- Every test that adds an "unchanged" assertion compares full state: asset
  rows (`id, deleted_at, last_seen_at` and governed fields), the unit row
  (fence, `change_baseline_*`, `change_gap_*`), the run rows and the
  per-run `assets_changes` rows, before and after.

## Review Focus

1. **NIC reorder or duplicate address only** (provider returns the same IPs
   in a different NIC order, or one IP twice): no `updated` row, every sync.
   Test in Task 2 (`TestDiffAddressesOrderAndDuplicateInsensitive`).
2. **Malformed or absent NIC/endpoint JSON** (`null`, an object instead of an
   array, non-string elements mixed with valid ones): each element is decoded
   independently, valid siblings are kept across fields and NICs, nothing
   errors, and adding malformed elements to a clean snapshot yields no
   `updated`. Tests in Task 2 (`TestProjectMalformedNetworkInterfacesStable`,
   `TestProjectMixedMalformedKeepsValidSiblings`) and Task 5
   (`TestCaptureMalformedAddedElementsNoUpdate`).
3. **More than one insert batch** (1,001 change rows in one publish):
   statements of exactly 1,000 and 1 rows, all rows written, and a failure
   in the second statement rolls back the first. Test in Task 5
   (`TestCaptureBatchBoundary1001`, `TestCaptureSecondBatchFailureRollsBackAll`).
4. **Region removed or account deleted while a unit publish waits on the
   account lock:** proven contention, the publish fails `43205`, writes no
   `sync` rows, the cascade writes exactly one exit per previously live row,
   and the next eligible sync writes no duplicate. Test in Task 8
   (`TestCascadeWhilePublishWaits/{removal,deletion}`).
5. **Sweep tombstone `deleted_at` written with host precision by GORM:**
   pairing uses the value read back from the database, never a Go value, so
   a later `reappeared` pairs exactly. Test in Task 5
   (`TestReappearedPairsOnStoredDeletedAt`, where the tombstone's `deleted_at`
   has a non-zero microsecond part).
6. **Settlement fails after changes were staged** (run expired or reaped at
   `at_guarded_update`): the whole transaction rolls back, including change
   rows, baseline and gaps. Test in Task 6
   (`TestSettlementGuardExpiredAfterChangesStaged`).

---

### Task 1: Migration 00028, model, config keys and head 27 → 28 (spec ⑥, schema)

**Files:**
- Create: `migrations/00028_create_asset_changes.sql`, `cmd/optimus/migrate_asset_changes_test.go`
- Modify: `internal/models/assets.go` (+ `AssetsChange`), `internal/infra/config/config.go:94-178`,
  `internal/infra/config/config_test.go`, `configs/config.yaml:59-67`,
  `migrations/embed_test.go:14,32`, `cmd/optimus/migrate_test.go:29`,
  `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,178-233,254`,
  `cmd/optimus/migrate_multicloud_test.go:174`, `scripts/release/smoke.py:207-208`,
  `scripts/release/test_release.py:260-261`

**Interfaces:**
- Produces (`internal/models`):
```go
type AssetsChange struct {
    ID                 uint64 `gorm:"primaryKey"`
    CloudAccountID     uint64
    Provider, Family   string
    AssetRowID         uint64
    NativeID, Region   string
    Kind, Evidence     string
    ChangedFields      StringArray    `gorm:"type:text[];not null;default:'{}'"`
    Before, After      datatypes.JSON `gorm:"type:jsonb"` // nil → SQL NULL
    ProjectionVersion  int16
    PreviousObservedAt *time.Time
    ObservedAt         time.Time
    AssetDeletedAt     *time.Time
    RecordedAt         time.Time `gorm:"->"` // DB default; never written by Go
    Source             string
    ScopeRevision      int64
    RunID, RoundID     *uint64
    Trigger            *string `gorm:"column:trigger"`
    TriggeredByUserID  *uint64
}
func (AssetsChange) TableName() string { return "assets_changes" }
```
- Produces (`internal/infra/config`): `AssetsConfig.ChangeRetentionDays int` (`change_retention_days`, default 180) and `AssetsConfig.ChangeRecordsEnabled bool` (`change_records_enabled`, default `true`).

- [ ] **Step 1: Write failing tests**
  - `cmd/optimus/migrate_asset_changes_test.go` (dbtest):
    - `TestMigrateAssetChangesUpFrom27`: `goose.UpTo(…, 27)`, insert a PR 1 head + child + unit row, `UpTo(…, 28)` gives head 28. `assets_changes` exists. Reuse `indexShape` (`migrate_sync_rounds_test.go:72`): `idx_assets_changes_asset` keys `provider, family, asset_row_id, observed_at, id` with the last two DESC. `idx_assets_changes_account` keys `cloud_account_id, observed_at, id` with the last two DESC. `idx_assets_changes_recorded_brin` uses access method `brin` (`pg_class.relam` → `pg_am.amname`) on `recorded_at`.
    - `TestMigrateAssetChangesConstraints` (table-driven, each case names the violated constraint): provider `azure` → `ck_assets_changes_provider`; family `bucket` → `_family`; kind `deleted` → `_kind`; `source='sync'` with NULL `run_id` → `_source`; `source='sync'` kind `scope_removed` → `_source`; `scope_change` with `evidence='sweep'` → `_source`; `account_delete` with `run_id` set → `_source`; `missing_sweep` with NULL `asset_deleted_at` → `_exit`; `updated` with `'{}'` fields → `_updated`; `triggered_by_user_id` 999999 → FK; `cloud_account_id` 999999 → FK. Valid rows of each of the six kinds insert OK. `run_id` 999999 with no such run inserts OK (no FK). `recorded_at` defaults non-NULL.
    - `TestAssetsChangeModelWritesNulls`: gorm `Create` with nil `Before/After/RunID/Trigger` stores SQL NULL. `ChangedFields` nil stores `'{}'`.
    - `TestMigrateAssetChangesDownPopulated`: seeds one row per kind, `DownTo(…, 27)` leaves the table and its three indexes absent while `assets_sync_units` rows stay intact. `UpTo(…, 28)` again succeeds.
  - Counts: `TestFreshBaselinePopulatedDownAndReinitialize` seeds one valid `assets_changes` row (`source='sync'`, `kind='first_seen'`, `run_id`/`round_id` from the seeded head/child), so all **40** business tables are non-empty before downgrade (`require.Len(t, tables, 40)`). Head assertions go from `27` to `28` at the lines listed. `embed_test` names gain `"create_asset_changes"`, and `require.Len(t, collected, 28)`. `smoke.py` expects `"41"` tables / `"28"` head with the message `"fresh baseline must contain 40 business tables and Goose head 28"`. The `test_release.py` fake prints `41` / `28`.
  - `internal/infra/config/config_test.go`: `TestLoad_AssetsChangeDefaults` (block omitted → 180, `true`). `TestLoad_AssetsChangeEnvOverride` (`OPTIMUS_ASSETS_CHANGE_RECORDS_ENABLED=false`, `OPTIMUS_ASSETS_CHANGE_RETENTION_DAYS=30`). `TestValidateStrict_ChangeRetentionBounds`: `-1` and `36501` error with `"assets.change_retention_days must be between 0 and 36500"`, while `0` and `36500` are OK.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./cmd/optimus ./migrations ./internal/infra/config -run 'TestMigrateAssetChanges|TestAssetsChangeModel|TestEmbeddedFreshBaselineLayout|TestFreshBaselinePopulated|TestMulticloud|TestRunGoose_UpAppliesAllMigrations|TestLoad_AssetsChange|TestValidateStrict_ChangeRetention'` → FAIL.
- [ ] **Step 3: Implement** the migration verbatim from spec §Migration 00028 (Down: `DROP TABLE assets_changes`), the model, config fields, defaults (`v.SetDefault("assets.change_retention_days", 180)`, `v.SetDefault("assets.change_records_enabled", true)`), validation, and both keys in `configs/config.yaml` with one comment line each.
- [ ] **Step 4: Run** the Step 2 command, `make test-release`, then the per-task gate (`make test`, `go vet -tags dbtest ./...`, `make test-int`) → PASS.
- [ ] **Step 5: Commit** `feat(assets): migration 00028 asset change records`

### Task 2: Projection v1, address normaliser and diff (spec §Projection v1)

**Files:**
- Create: `changes/doc.go` (package comment with the import rule), `changes/projection.go`, `changes/address.go`, `changes/projection_test.go`, `changes/address_test.go`, `query/address_parity_dbtest_test.go`
- Test: `changes/imports_test.go`

**Interfaces:**
- Produces (`changes`):
```go
const ProjectionVersion int16 = 1
// Projection holds v1 fields by name; a nil value is JSON null (unknown).
type Projection map[string]any
// Raw is what a projector reads per row; only the family's fields are used.
type Raw struct {
    Status             string
    NICs               []byte   // Aliyun/GCP network_interfaces JSON
    HostAddrs          []string // AWS host(private_ip), host(public_ip); "" skipped
    PubliclyAccessible *bool
    EngineVersion      string
}
func Project(family string, raw Raw) Projection  // nil for vpc|subnet|firewall
func Diff(before, after Projection) []string     // sorted changed field names
func CanonicalAddresses(values []string) []string // sorted, deduped, unmapped; invalid skipped
func InstanceAddresses(nics []byte, hostAddrs ...string) []string
func DatabaseAddresses(endpoints []byte, endpoint string) []string // parity/reuse only, not in v1 projection
```

- [ ] **Step 1: Write failing unit tests**
  - `TestCanonicalAddresses`: `["10.0.0.2","10.0.0.1","10.0.0.1"]` → `["10.0.0.1","10.0.0.2"]`; `"::ffff:192.0.2.1"` → `"192.0.2.1"`; `"10.0.0.1/24"` → `"10.0.0.1"` (inet text with mask); `"db.example.com"`, `""`, `"fe80::1%eth0"`, `"999.1.1.1"` skipped; `"2001:DB8::1"` → `"2001:db8::1"`.
  - `TestProjectInstance`: AWS raw `{Status:"running", HostAddrs:["10.0.0.5","54.1.2.3"]}` → `{"status":"running","addresses":["10.0.0.5","54.1.2.3"]}`. GCP NICs with two NICs (private/public v4 and v6) gives the union, sorted.
  - `TestProjectDatabase`: `PubliclyAccessible:nil` → `"publicly_accessible": nil`; `EngineVersion:"8.0.35"` kept.
  - `TestProjectLifecycleFamiliesNil`: `vpc`, `subnet`, `firewall` → `nil`.
  - `TestDiffAddressesOrderAndDuplicateInsensitive` (Review Focus 1): same IPs in reversed NIC order plus one duplicate → `Diff` empty.
  - `TestProjectMalformedNetworkInterfacesStable` (Review Focus 2): NICs `null`, `{}`, `[{"private_ipv4":"x"}]`, `[1]`, `[{"private_ipv4":{}}]` → `addresses: []`, no panic.
  - `TestProjectMixedMalformedKeepsValidSiblings` (I7): table-driven, each case with an explicit expected canonical set: `[{"private_ipv4":["10.0.0.5",{}]}]` → `["10.0.0.5"]`; `[{"private_ipv4":[1,"10.0.0.6"],"public_ipv4":null},{"public_ipv4":["54.1.2.3",[]]}]` → `["10.0.0.6","54.1.2.3"]`; `[7,{"private_ipv6":["2001:db8::1",true]}]` → `["2001:db8::1"]`; `[{"private_ipv4":"10.0.0.9"}]` (string, not array) → `[]`.
  - `TestDiffCleanVersusMalformedProjection` (I7): project a clean NIC document and, separately, the same document with malformed elements added to each field and an extra malformed NIC → `Diff(clean, dirty)` empty and both `addresses` equal (two separately projected values, never `Diff(p,p)`).
  - `TestDiffUnknownToKnown`: `{"publicly_accessible":nil}` → `{…:false}` gives `["publicly_accessible"]`.
  - `TestDiffStatusAndEngine`: both change → `["engine_version"]` for database, `["status"]` for instance, sorted.
  - `TestChangesImportsOnlyAllowedPackages` (`changes/imports_test.go`): `go/parser` over non-test files. Project imports ⊆ {`internal/models`, `internal/modules/assets/unitspec`}, plus stdlib, `gorm.io/gorm`, `gorm.io/datatypes`. Never `account`, `sync`, `query`, `scope`.
- [ ] **Step 2: Write the failing parity dbtest** `TestAddressNormaliserMatchesSearchSQL` in `query/address_parity_dbtest_test.go` (package `query`, so it reads `instanceAddresses`/`databaseAddresses`). Seed one row per fixture in each of the six sources (`aws|aliyun|gcp` × instance/database). Fixtures: malformed JSON element, mixed arrays `["10.0.0.5",{}]` with a valid sibling in another field and another NIC, IPv4-mapped, duplicate, hostname endpoint, multi-NIC, IPv6, masked inet. For each row, compare the SQL's canonical set (`SELECT DISTINCT … ORDER BY`) with `changes.InstanceAddresses`/`DatabaseAddresses` over the same stored columns. Each fixture also states its expected canonical set; assert SQL set == expected == Go set, compared as sorted text slices (spec M3: deduplicated, sorted sets, not raw arrays).
- [ ] **Step 3: Run to verify failure**
  `go test -race -count=1 ./internal/modules/assets/changes/...` and
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run TestAddressNormaliserMatchesSearchSQL` → FAIL (package missing).
- [ ] **Step 4: Implement** with `net/netip`: accept `ParseAddr` or `ParsePrefix(...).Addr()`, reject zones, `Unmap()`, `String()`, then `slices.Sort` + `slices.Compact`. NIC keys are `private_ipv4|private_ipv6|public_ipv4|public_ipv6`. Decode the document as `[]json.RawMessage`, each NIC as `map[string]json.RawMessage`, each field as `[]json.RawMessage`, and each element independently as a string; a malformed element, field or NIC is skipped alone, never its siblings (mirrors `query/search.go:69-89`). Fix Go-side rules (not the search SQL) until parity holds.
- [ ] **Step 5: Run** Step 3 commands, then the per-task gate → PASS.
- [ ] **Step 6: Commit** `feat(assets): change projection v1 and address normaliser`

### Task 3: Shared dbtest fixture builders (M1; precedes every cross-package dbtest)

**Files:**
- Create: `internal/modules/assets/assetstest/assetstest.go` (`//go:build dbtest`, package `assetstest`), `assetstest/assetstest_dbtest_test.go`, `providers/aws/awstest/fetcher.go`, `providers/aliyun/aliyuntest/fetcher.go`, `providers/gcp/gcptest/fetcher.go` (all `//go:build dbtest`)
- Modify: `providers/*/engine_test.go` (switch their private fakes to the new fetchers; behaviour unchanged), `tests/perf/publish_perf_dbtest_test.go` (`admit` uses `assetstest.Admit`)

**Interfaces** (signatures only; bodies are the builder's choice):
```go
// assetstest: imports models, unitspec, sync/runs, account, internal/dbtest; never changes.
type Env struct{ DB *gorm.DB; Account *models.CloudAccount; Runs *runs.Repo }
func NewEnv(t *testing.T, provider string, regions ...string) *Env
// Row seeds one asset row with an explicit id (0 = sequence) in a unitspec table.
type Row struct{ Table string; ID uint64; NativeID, Region, Zone string; LastSeenAt time.Time; DeletedAt *time.Time; Raw map[string]any }
func (e *Env) Seed(t *testing.T, rows ...Row) []Row
func (e *Env) SeedUnit(t *testing.T, u unitspec.Unit, baselineAt *time.Time, gapStartedAt, gapEndedAt *time.Time)
// Admit opens a planning head for one unit and admits its run; returns the real head ID.
type Admitted struct{ HeadID, RunID uint64; Unit unitspec.Unit; Attempt int64; SweepAt time.Time }
func (e *Env) Admit(t *testing.T, u unitspec.Unit, trigger string, actor *uint64) Admitted
type State struct{ Assets, Unit, Runs, Changes []map[string]any } // full rows, ordered by (table,id)
func (e *Env) Snapshot(t *testing.T, u unitspec.Unit) State // compared with require.Equal
func (e *Env) ChangesForRun(t *testing.T, runID uint64) []models.AssetsChange
func FailChangeInserts(t *testing.T, db *gorm.DB, afterRows int) // test trigger on assets_changes, dropped by t.Cleanup
func CaptureLogs(t *testing.T) (*slog.Logger, func() []LogRecord)

// <p>test: scripted per-round fixture fetcher for the provider's Fetcher interface.
type Fetcher struct{ /* per resource type and region: rounds of items or an error */ }
func NewFetcher() *Fetcher
func (f *Fetcher) Round(resourceType, region string, items any) // next Fetch returns items
func (f *Fetcher) Fail(resourceType, region string, err error)
// Barrier blocks the next Fetch of resourceType after it has read its items:
// Reached() closes once the publish is in its fetch-to-lock window; Release() lets it continue.
func (f *Fetcher) Barrier(resourceType string) (reached <-chan struct{}, release func())
func NewEngine(t *testing.T, env *assetstest.Env, f *Fetcher) *assetsync.Engine // fixture factory/consumer as in engine_test.go:224
```

- [ ] **Step 1: Write failing tests** in `assetstest/assetstest_dbtest_test.go` (package `assetstest_test`): `TestSeedExplicitIDsAndTombstones` (explicit `id = 10_000_000` and a tombstone with non-zero µs `deleted_at` round-trip; colliding ids 7 in `aws_vpcs` and `aws_subnets`); `TestAdmitReturnsHeadID` (head row exists, child `parent_run_id = HeadID`); `TestSnapshotDetectsAnyFieldChange` (mutating one gap field or one `last_seen_at` makes `Snapshot` differ); `TestFetcherBarrier` (a sync blocks at the barrier; `pg_stat_activity` shows no open publish tx; release completes it).
- [ ] **Step 2: Run to verify failure** `go test -tags dbtest -race -count=1 ./internal/modules/assets/assetstest/... ./internal/modules/assets/providers/...` → FAIL.
- [ ] **Step 3: Implement**, then move `providers/*/engine_test.go` onto the new fetchers without changing their assertions.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `test(assets): shared dbtest fixture builders for change records`

### Task 4: Projector registry and predicate binding (spec §Publish algorithm step 5, ⑥ gate)

**Files:**
- Create: `changes/registry.go`, `changes/registry_test.go`, `changes/binding_dbtest_test.go` (package `changes_test`), `changes/export_test.go`
- Modify: `unitspec/descriptors.go` (+ `DescriptorByTable`), `unitspec/unitspec_test.go`, `account/repo.go:250-278` (`cascadeTarget.table`), `account/cascade_unitspec_test.go`

**Interfaces:**
- Produces (`unitspec`): `func DescriptorByTable(table string) (provider string, d Descriptor, ok bool)`.
- Produces (`changes`):
```go
// tableSpec binds one descriptor to its projector columns.
type tableSpec struct {
    Provider string
    unitspec.Descriptor
    rawColumns string // SELECT list producing Raw for the family; "" for lifecycle-only
}
func specsFor(provider, resourceType string) ([]tableSpec, error) // from unitspec.Descriptors; ErrInvalid outside matrix
func unitScope(d unitspec.Descriptor, accountID uint64, u unitspec.Unit) (string, []any, error) // = unitspec.LocationPredicate, the only predicate source
```
- Produces (`account`): `cascadeTarget` gains `table string`. The allowlist test asserts `table == schema table` for each target.

- [ ] **Step 1: Write failing tests**
  - `TestRegistryEqualsUnitspecAndCascadeAllowlist` (`changes/registry_test.go`): the set of `specsFor` tables over the whole matrix equals `unitspec.Tables()` (15). Each instance/database table has non-empty `rawColumns`, and the other families have empty ones. `account/cascade_unitspec_test.go` extends `TestCascadeAllowlistMatchesUnitspec` to assert each `cascadeTarget.table` equals its parsed model table and that `unitspec.DescriptorByTable` resolves all 15 tables with `Global` equal to `target.global`.
  - `TestDescriptorByTable` (`unitspec`): `"aws_subnets"` → `("aws", {Family:"subnet", NativeIDColumn:"subnet_id"}, true)`, and `"nope"` → `ok=false`.
  - `TestPredicateBindingPerProviderUnit` (I2), table-driven over all 13 matrix units (aws 4, aliyun 4, gcp 5), built with `assetstest`. Each case seeds **independently identified** rows, with fixed explicit IDs, in four groups for every table of the unit (both `vpc` and `subnet` tables for network units): target live, target tombstones, neighbour live, neighbour tombstones. Neighbours: sibling region (regional units), sibling zone in the same region (GCP instance), other account same location, and GCP global vs regional. `bindingSet(t, tx, unit, state)` returns the exact `(table,id)` set read through `specsFor` + `unitScope` for `state ∈ {live, deleted}`. Assertions:
    - before publish: `bindingSet(live) == targetLive` and `bindingSet(deleted) == targetTombstones`, exact equality against the seeded IDs (never ⊇);
    - run the **real provider publisher** with a complete empty snapshot (`<p>test.Fetcher` + `NewEngine`);
    - after publish: `bindingSet(live) == ∅`, `bindingSet(deleted) == targetLive ∪ targetTombstones` exactly; every neighbour row (live and tombstone) keeps its `deleted_at`, `last_seen_at` and governed values byte-identical (`assetstest.Snapshot` of neighbour rows).
  - `TestPredicateBindingEmptySuccessfulSweep`: a separate positive case per provider: a unit with no target rows (neighbours seeded) publishes an empty complete snapshot → success, binding sets empty before and after, neighbours unchanged.
  - `TestPredicateBindingDetectsSwap` (negative control): swap the binding to a location whose expected IDs differ: (a) GCP instance bound to the sibling zone, where both have live rows; (b) AWS network bound to the sibling region, where **both have zero live rows but different tombstone IDs**; (c) Aliyun instance bound to another account. The comparison helper returns a mismatch error for each (`require.Error`), including case (b) through the tombstone set alone.
- [ ] **Step 2: Run to verify failure**
  `go test -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/unitspec ./internal/modules/assets/account -run 'TestRegistry|TestDescriptorByTable|TestCascadeAllowlist'` and
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes -run TestPredicateBinding` → FAIL.
- [ ] **Step 3: Implement** the registry. `rawColumns` per instance/database table matches `Raw` (AWS: `state`, `host(private_ip)`, `host(public_ip)`; Aliyun/GCP instance: `native_status`, `network_interfaces`; databases: `publicly_accessible`, `engine_version`). Every select also reads `id`, `<native_id>`, `region`, `last_seen_at`, `deleted_at`. Keep the projector SQL the builder's choice within this contract. Expose the unexported helpers the external test package needs through `changes/export_test.go`.
- [ ] **Step 4: Run** Step 2 commands, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): change projector registry bound from unitspec`

### Task 5: Publish capture: classify, reconcile, pair, baseline, gaps (spec §Publish algorithm, §Times, §Baseline and gaps)

**Files:**
- Create: `changes/capture.go`, `changes/insert.go`, `changes/capture_dbtest_test.go`

**Interfaces:**
- Consumes: `specsFor`, `unitScope`, `Project`, `Diff` (Tasks 2, 4); `assetstest` builders (Task 3); `models.AssetsChange`, `models.AssetsSyncUnit` (Task 1 / PR 1).
- Produces (`changes`):
```go
type Recorder struct{ enabled bool }
func NewRecorder(enabled bool) *Recorder
func (r *Recorder) Enabled() bool

type PublishContext struct {
    AccountID     uint64
    Unit          unitspec.Unit // Provider set
    ScopeRevision int64
    RunID, RoundID uint64
    Trigger       string
    ActorID       *uint64
    SweepAt       time.Time
}
// BeginTx runs after the fence row is locked and before the publisher: it
// reads the unit's change state and, when enabled, pre-reads live rows and
// scoped tombstones of every unit table.
func (r *Recorder) BeginTx(ctx context.Context, tx *gorm.DB, pc PublishContext) (*Capture, error)
// FinishTx runs after the publisher and sweep verification: classify,
// verify exits, reconcile against stats, pair reappearances, insert, then
// update baseline/gap fields. Disabled: only the gap start.
func (c *Capture) FinishTx(ctx context.Context, tx *gorm.DB, seen, softDeleted int64) (Summary, error)
type Summary struct{ FirstSeen, Updated, MissingSweep, Reappeared int }
var ErrInconsistent = errors.New("change capture does not match the publish")
type InconsistentError struct{ PostLive, Seen, Missing, SoftDeleted int64 } // errors.Is(err, ErrInconsistent)
func insertChanges(ctx context.Context, tx *gorm.DB, rows []models.AssetsChange) error // CreateInBatches 1,000
var insertBatchDone func(n int) // test seam: rows per executed INSERT statement
```

- [ ] **Step 1: Write failing dbtests** in `changes/capture_dbtest_test.go`. Each test simulates the publisher with direct SQL on real asset tables at `SweepAt` (upsert + `last_seen_at < SweepAt` soft delete) inside one tx with a locked unit row:
  - `TestCaptureKinds`: an instance unit with pre-live {A status running, B, C} and tombstone {D}. The publish keeps A as stopped, keeps B unchanged, drops C, reactivates D and inserts E (non-baseline unit). Expected: A `updated` `changed_fields={status}`, `before={"status":"running"}`, `after={"status":"stopped"}`, `previous_observed_at`=A's old `last_seen_at`; C `missing_sweep` with `asset_deleted_at` = C's stored `deleted_at`; D `reappeared`; E `first_seen` with `previous_observed_at` NULL. No row for B. All rows: `source='sync'`, `evidence='sweep'`, `observed_at=SweepAt`, `run_id`/`round_id`/`trigger`/`triggered_by_user_id` from context, `projection_version=1`.
  - `TestCaptureStoredProjectionShapes` (M3, SQL assertions on the stored row, not Go structs): a database row going `publicly_accessible` NULL→false and `engine_version` 8.0.35→8.0.36 with no other change → one `updated`, `changed_fields='{engine_version,publicly_accessible}'`, `before::text = '{"engine_version": "8.0.35", "publicly_accessible": null}'` (JSON `null`, `jsonb_typeof(before->'publicly_accessible')='null'`), `after` holds only those two keys; an instance changing only `status` stores no `addresses` key in `before`/`after`. `first_seen`/`reappeared`: `before IS NULL` (SQL NULL) and `after` = full projection with every v1 key. `missing_sweep`: `after IS NULL`, `before` = full pre-read projection. Fieldless families (`vpc`, `subnet`, `firewall`, AWS/Aliyun `security_group` → family `firewall`): `before IS NULL AND after IS NULL` for every kind, never `'{}'`, and `changed_fields='{}'`.
  - `TestCaptureMalformedAddedElementsNoUpdate` (I7, Review Focus 2): round 1 stores clean NICs, round 2 stores the same NICs with malformed elements and a malformed extra NIC → 0 rows.
  - `TestCaptureZeroDiffWritesNothing`: `count(*)=0`. The baseline is set when NULL.
  - `TestCaptureBaselineSuppressesOnlyFirstSeen`: a unit with `change_baseline_at NULL` → new rows produce no `first_seen`, while `updated`/`missing_sweep`/`reappeared` are still written. Afterwards `change_baseline_at = SweepAt` and `change_baseline_run_id = run_id`. `TestCaptureEmptyFirstSuccessSetsBaseline`: empty pre and post → baseline set, 0 rows. `TestCaptureRolledBackFirstPublishKeepsBaselineNull`: Finish then tx rollback → baseline NULL.
  - `TestCaptureTombstoneReappearanceUsesScopedTombstones`: the reactivated row has the highest ID in the table, another reactivated one has an explicit high ID (`id = 10_000_000`), and a tombstone of a sibling region shares the native ID. Result: `reappeared` only for in-scope tombstones, never `first_seen`.
  - `TestCaptureOverlappingIDsAcrossNetworkTables`: VPC id 7 and subnet id 7, both changed/missing → separate rows per family. Reconciliation passes.
  - `TestCaptureValidEmptySweep`: live rows all missing, `seen=0` → all `missing_sweep`, no error.
  - `TestCaptureReconciliationMismatchRollsBack`: subtests (a) `seen` off by one; (b) only `softDeleted` falsified, `seen` correct; (c) a pre-live key **physically removed** (`DELETE`) with otherwise plausible counts (the old-`last_seen_at` variant is not used: in a real publish PR 1 `verifySweepTx` rejects it first, `sync/fence.go:144-165`). Each → `errors.Is(err, ErrInconsistent)`, `InconsistentError` counts set, 0 rows and unchanged unit row after rollback.
  - Interval rules (each asserting `previous_observed_at` and `evidence` of the `reappeared` row):
    - `TestPairingCurrentCycleOnly`: two exit cycles of the same asset → bound to the exit whose `asset_deleted_at` equals the current tombstone.
    - `TestPairingRepeatedTimestampsNull`: two exits with equal `asset_deleted_at` → NULL, `sweep`.
    - `TestPairingRecoveryRejectsPreGapExits`: `change_gap_started_at` set → NULL. Afterwards `change_gap_ended_at=SweepAt` and `change_gap_started_at` NULL, and on this recovery publish new IDs get no `first_seen`.
    - `TestPairingAfterGapEndUsesLaterExitOnly`: an exit observed before `change_gap_ended_at` → NULL; an exit observed after → bound.
    - `TestPairingPrunedHistoryNull`: no exit row → NULL, never `first_seen`.
    - `TestPairingAfterScopeRemovedIsLocalScope`: a `scope_removed` exit row with `asset_deleted_at` = tombstone → `evidence='local_scope'` and its `observed_at`.
  - `TestReappearedPairsOnStoredDeletedAt` (Review Focus 5): sweep 1 tombstones X via the GORM soft delete (host `deleted_at` with non-zero µs). Sweep 2 reactivates X → paired with sweep 1's `missing_sweep`.
  - `TestCaptureBatchBoundary1001` (Review Focus 3, M3): 1,001 status flips → `insertBatchDone` observes exactly `[1000, 1]`, and `count(*)` = 1,001 `updated` rows with 1,001 distinct `asset_row_id`.
  - `TestCaptureSecondBatchFailureRollsBackAll`: `assetstest.FailChangeInserts(t, db, 1000)` makes the second statement fail → `FinishTx` error, and after rollback 0 change rows, unit row and assets unchanged (proves the first 1,000 do not survive).
  - `TestCaptureClosesCursorsBeforeNextQuery`: the capture runs on a single pgx connection tx; any undrained result surfaces as `conn busy`. Covers post-live streaming followed by the remaining-key and pairing queries with 1,001+ rows; asserts no error.
  - `TestCaptureDisabledOnlyMarksGap`: `NewRecorder(false)` → 0 rows, `change_gap_started_at = SweepAt`. A second disabled publish keeps the first value. Baseline unchanged. The captured SQL (gorm logger) shows no pre-read of asset tables.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes -run 'TestCapture|TestPairing|TestReappeared'` → FAIL.
- [ ] **Step 3: Implement** spec §Publish algorithm steps 1–6 in order, within one `(table,id)`-keyed map per table:
  1. BeginTx reads `change_baseline_at, change_gap_started_at, change_gap_ended_at` of the locked unit row and fixes `G`, then pre-reads live rows (projection + `native_id, region, last_seen_at`) and tombstones (`id, deleted_at`) through `unitScope`. There is no max-ID shortcut.
  2. FinishTx streams post-live rows with `Rows()`. Every result set is drained, `Rows.Err()` checked and `Close()`d before the next query on the tx.
  3. It then runs one `SELECT id, deleted_at … WHERE id = ANY($keys)` per table for the remaining pre-live keys.
  4. It reconciles the counts.
  5. It runs one pairing query per table over the reappeared candidates (`unnest` of ids and stored `deleted_at`, `observed_at > G`, `count = 1`).
  6. It closes every cursor, then inserts, then updates the unit row.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): capture change records around a unit publish`

### Task 6: Engine adapter, settlement and fence interaction (spec ⑦, observer in `PublishSnapshot`)

**Files:**
- Create: `sync/change_observer.go`, `sync/change_observer_dbtest_test.go`
- Modify: `sync/scoped_engine.go:21-30,264-299` (observer per unit), `sync/engine.go` (field + setter), `module/wire.go:82-128` (engine recorder wiring), `sync/settlement_dbtest_test.go` (lines 261, 348, 444), `sync/fence_dbtest_test.go` (line 118)

**Interfaces:**
- Consumes: `changes.Recorder`, `changes.PublishContext`, `Capture.FinishTx`, `changes.ErrInconsistent`/`InconsistentError` (Task 5); `PublishObserver`, `PublishDeps`, `Settlement` (PR 1, **unchanged**); `assetstest` (Task 3).
- Produces (`sync`):
```go
func (e *Engine) SetChangeRecorder(r *changes.Recorder) // nil → no observer (tests only)
// NewChangeObserver adapts one unit publish to a Capture; Before/After map to
// BeginTx/FinishTx. An inconsistency logs assets.sync.changes.inconsistent
// (run_id, counts) and returns it for persistenceError → 10002.
func NewChangeObserver(r *changes.Recorder, unit Unit, s Settlement, roundID uint64, trigger string, actor *uint64, logger *slog.Logger) PublishObserver
```
- Produces (`module`): one `changes.NewRecorder(in.Config.ChangeRecordsEnabled)` shared by the engine (here) and the account service (Task 8).

- [ ] **Step 1: Write failing dbtests.** Engine-level cases go through `runUnit` (or call the engine's failure finalization, `sync/scoped_engine.go:291-299`), because a direct `PublishSnapshot` leaves failure finalization to the engine.
  - `TestPublishWithObserverRecordsAndSettles`: change rows plus run `success` plus fence advanced in one commit.
  - `TestRecorderErrorRollsBackPublishAndRun`: `assetstest.FailChangeInserts` → `Snapshot` unchanged (assets, fence, baseline, gaps, history), run stored `failed` with `error_code=10002`, `error='asset persistence failed'`.
  - `TestInconsistencyLogsAndStoresDBError`: a publisher returning a wrong `Seen` → log record `assets.sync.changes.inconsistent` with attributes exactly `run_id`, `post_live`, `seen`, `missing`, `soft_deleted` (`assetstest.CaptureLogs`) and stored code 10002.
  - `TestSettlementGuardExpiredAfterChangesStaged` (I1, Review Focus 6; extends `TestSettlementGuardExpired` at `settlement_dbtest_test.go:261-305`): recorder enabled, the unit has one known update and one disappearance. A wrapping observer asserts after `AfterPublish`, on the same tx, that 2 change rows for this run are staged. At `publishFailpoint("at_guarded_update")` another connection (a) sets the run's `expires_at` into the past, or (b) reaps it to a terminal state. Assert: `Snapshot` byte-identical to before the attempt (assets, fence, `change_baseline_*`, `change_gap_*`, history, 0 change rows for the run); (a) stored `error_code=43211`; (b) the already-terminal run row byte-identical to the reaper's write.
  - Extend `TestCommitFailedNotCommitted` (line 348) with recording on: per-run change count 0 after the rollback. Extend `TestLostAckTwoConnections` (line 444): attempt A committed then attempt B → A's deltas exist exactly once for run A and B's exactly once for run B, none duplicated.
  - `TestStaleWinnerMatrix` (I4; complements `TestFenceStaleAttemptRejected` at `fence_dbtest_test.go:118-142`, which uses a nil observer): subtests crossing winner {empty, non-empty} × recorder {enabled, disabled}. After the newer attempt wins, take `Snapshot`; the older attempt → `43101`; `Snapshot` equal afterwards, including gap fields and the winner's change rows. With the recorder disabled, the winning publish itself must have set `change_gap_started_at` (the disabled recorder still runs, unlike nil).
  - `TestRejectedPublishWithRecordingDisabledMarksNoGap`: recorder disabled, (a) `ErrIncompleteSnapshot` → `43206`, (b) stale scope → `43205`; both leave `change_gap_started_at` NULL and `Snapshot` unchanged.
  - `TestFailedRecoveryKeepsGapOpen`: a gap opened by a disabled publish; the first enabled publish fails (`FailChangeInserts`) → `change_gap_started_at` unchanged, `change_gap_ended_at` unchanged, baseline unchanged; the retry succeeds and closes it.
  - `TestPartialUnitWritesNoChanges`: `ErrIncompleteSnapshot`, recording on → `43206`, no rows, no `missing_sweep`.
  - `TestRolloutFirstPublishIsBaseline`: an existing PR 1 unit row with `change_baseline_at NULL` and existing rows → real updates and disappearances recorded, no `first_seen`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync -run 'TestPublishWithObserver|TestRecorderError|TestInconsistency|TestSettlementGuardExpired|TestCommitFailedNotCommitted|TestLostAckTwoConnections|TestStaleWinnerMatrix|TestRejectedPublishWithRecordingDisabled|TestFailedRecoveryKeepsGapOpen|TestPartialUnitWritesNoChanges|TestRolloutFirstPublish'` → FAIL.
- [ ] **Step 3: Implement** the adapter, holding the `*Capture` between Before/After. In `runUnit`, pass `PublishDeps{Runs: e.runs, Observer: e.observer(unit, settlement, parentRunID, trigger, actor)}`. Wire `engine.SetChangeRecorder(recorder)` in `module.Wire`. `persistenceError` already maps the untyped recorder errors to 10002; add no new error code.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): record asset changes in the fenced publish`

### Task 7: Real-provider gate matrix (spec ⑦ acceptance; I3)

**Files:**
- Create: `providers/aws/changes_engine_dbtest_test.go`, `providers/aliyun/changes_engine_dbtest_test.go`, `providers/gcp/changes_engine_dbtest_test.go` (external test packages, `<p>test.Fetcher` + `NewEngine`, recorder via `SetChangeRecorder`)

Every subtest is a real Fetch → `PublishSnapshot` through the engine; no simulated SQL. `TestChangesEngine<Provider>/<unit>/<gate>` runs each applicable gate for each of the 13 units (aws/aliyun `instance|network|database|security_group`; gcp `network|firewall|subnet|database|instance`):

| Gate | Assertions |
|---|---|
| `lifecycle` | round 1 baseline → 0 `first_seen`; round 2 one modified, one new, one removed → `updated` (instance/database only, exact `changed_fields`), `first_seen`, `missing_sweep`; round 3 restores the removed one → `reappeared` bound to round 2's exit, `evidence='sweep'`; round 4 identical → 0 rows. Every row: `run_id` = that unit run, `round_id` = its head, `trigger='manual'`. |
| `zero_diff` | 0 rows, run `success`, fence advanced (`accepted_attempt`, `accepted_sweep_at`). |
| `empty_first_success` | round 1 empty → success, baseline set, 0 rows; round 2 one new ID → exactly one `first_seen`. |
| `failed_first_publish_retry` | round 1 fails (`FailChangeInserts`) → baseline NULL, 0 rows, 10002; retry succeeds → baseline = retry's `SweepAt`/run, no `first_seen`. |
| `reactivation_ids` | tombstones with the table's highest ID and with explicit `id = 10_000_000`, plus a sibling-location tombstone with the same native ID → `reappeared` for in-scope ones only, never `first_seen`. |
| `gap_recovery` | disabled round → 0 rows, gap start; enabled round → gap end = its `SweepAt`, start NULL, reactivations `reappeared` with NULL bound, new IDs no `first_seen`. |
| `after_gap_end` | an exit observed before `change_gap_ended_at` → NULL bound; one after → bound. |
| `soft_deleted_falsified` | wrap the provider snapshot so only `Stats.SoftDeleted` is off by one → rollback (`Snapshot` unchanged), one `assets.sync.changes.inconsistent` log with counts only, stored 10002. |
| `prelive_key_removed` | a pre-live row physically deleted inside the publish (wrapping `Snapshot.Publish`) with plausible counts → same assertions as above. |
| `network_id_collision` | aws/aliyun network only: VPC and subnet/vSwitch rows with the same numeric `id` both change lifecycle → separate rows per family; reconciliation passes with the combined counts of `providers/aws/provider.go:105-113` and `providers/aliyun/persist.go:134-146` (`Seen = vpcs + subnets`, `SoftDeleted = vpcDeleted + subnetDeleted`). |

Explicit exceptions (asserted as skipped with a reason, not silently omitted): `network_id_collision` is inapplicable to every non-network unit and to GCP (GCP `network` and `subnet` are separate units, each one table). The `updated` part of `lifecycle` applies only to instance/database. Reducing the required matrix to representative units needs a spec decision first; do not do it in this plan.

- [ ] **Step 1: Write the failing matrix** as above.
- [ ] **Step 2: Run to verify failure** `go test -tags dbtest -race -count=1 ./internal/modules/assets/providers/... -run TestChangesEngine` → FAIL (or skips nothing that is applicable).
- [ ] **Step 3: Fix** only defects the matrix exposes (in `changes`/`sync`); provider persistence is unchanged unless a count is wrong.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `test(assets): real-provider change-record gate matrix`

### Task 8: Account cascades with `RETURNING` and the cascade writer (spec §Account cascades)

**Files:**
- Create: `changes/cascade.go`, `changes/cascade_dbtest_test.go`, `account/cascade_changes_dbtest_test.go` (package `account_test`)
- Modify: `account/repo.go:280-314`, `account/service.go:25-60,268-395`, `module/wire.go` (inject recorder)

**Interfaces:**
- Consumes: `unitspec.DescriptorByTable`, `cascadeTarget.table` (Task 4), `insertChanges` (Task 5), `changes.Recorder` (Tasks 5/6), `assetstest` + `awstest` (Task 3).
- Produces (`changes`):
```go
type ExitRow struct {
    Table      string
    AssetRowID uint64
    NativeID   string
    Region     string
    LastSeenAt time.Time
}
type CascadeContext struct {
    AccountID     uint64
    Source        string // "scope_change" | "account_delete"
    ScopeRevision int64
    ActorID       *uint64
    Regions       []string // removal only; nil = whole account
    Now           time.Time
}
// RecordCascadeTx inserts exits (enabled) or marks the gap (disabled) and
// resets baselines as the spec rules.
func (r *Recorder) RecordCascadeTx(ctx context.Context, tx *gorm.DB, cc CascadeContext, rows []ExitRow) error
```
- Produces (`account`):
```go
type CascadeResult struct {
    Now   time.Time
    Rows  []changes.ExitRow
    Total int64
}
func (r *Repo) CascadeSoftDeleteResourcesReturning(ctx context.Context, tx *gorm.DB, accountID uint64, regions []string) (CascadeResult, error)
// CascadeSoftDeleteResources keeps its signature (int64) and delegates.
type CascadeRecorder interface {
    RecordCascadeTx(ctx context.Context, tx *gorm.DB, cc changes.CascadeContext, rows []changes.ExitRow) error
}
func (s *Service) SetChangeRecorder(r CascadeRecorder)
```

- [ ] **Step 1: Write failing dbtests**
  - `changes/cascade_dbtest_test.go`:
    - `TestCascadeWriterScopeRemoved`: rows → `scope_removed`, `evidence='local_scope'`, `source='scope_change'`, `observed_at=asset_deleted_at=Now`, `previous_observed_at=LastSeenAt`, `scope_revision` from context, NULL run/round/trigger, actor set, and SQL-asserted `before IS NULL AND after IS NULL AND changed_fields='{}'` (M3). The baseline is reset only for the removed regions' units: a GCP global unit and another region keep theirs.
    - `TestCascadeWriterAccountDeleted`: `account_deleted` rows with the same NULL-projection assertions, no unit-row change.
    - `TestCascadeWriterDisabled`: 0 rows. Removal sets gap start + baseline reset on the removed regions' units. Deletion does the same for all units of the account. An existing gap start is kept (`COALESCE`).
  - `account/cascade_changes_dbtest_test.go` (service level, real recorder):
    - `TestRegionRemovalRecordsScopeRemovedWithNewRevision`: revision 3 → 4, one `scope_removed` per live row in the removed region, `scope_revision=4`. Already-deleted rows are untouched and get no row. GCP global rows are skipped.
    - `TestRegionReaddReappearsLocalScopeAndBaselinesNewIDs`: removal, re-add, real engine sync (`awstest`) → existing IDs `reappeared` with `evidence='local_scope'` and the removal's `observed_at`, new IDs no `first_seen`, the other region's unit still records `first_seen` for a new ID.
    - `TestAccountDeletionRecordsWithLockedRevision`: `account_deleted` rows with the locked account's revision and actor = deleter.
    - `TestAccountDeletionAuditFailureRollsBackChanges`: failing audit recorder → no change rows, rows not deleted, account alive.
    - `TestCascadeRecorderFailureRollsBack` (removal and deletion): `FailChangeInserts` → update/delete error, regions and rows unchanged, no audit row.
    - `TestDisabledRemovalReaddWithoutSweep`: recording off for removal, on for re-add and sync → reactivated IDs `reappeared` with NULL bound and `evidence='sweep'`, new IDs baselined, gap end set.
    - `TestCascadeWhilePublishWaits` (Review Focus 4, M2), subtests `removal` and `deletion`: a sync is held at the `awstest` Fetch barrier; a transaction holding the account lock (service-equivalent: the cascade runs inside it) is opened; the barrier is released and contention is **proven** as in `account/publish_scope_test.go:82-106` (`pg_stat_activity` shows a `Lock` wait); the cascade commits. Assert: publish `43205`; 0 rows with `source='sync'` for that run; exactly one exit per previously live row (`count = live_before`, distinct `asset_row_id`); no other change for the run. `removal`: on the next eligible sweep of a remaining region no duplicate exit is written for the removed rows (count unchanged). `deletion`: the account stays unavailable (soft-deleted, excluded from lists, sync refused).
  - The existing `account/cascade_native_test.go` and `repo_test.go` cascades still pass unchanged (`int64` wrapper), including the `Unscoped` session case at `:140`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/account -run 'TestCascadeWriter|TestRegionRemoval|TestRegionReadd|TestAccountDeletion|TestCascadeRecorderFailure|TestDisabledRemovalReadd|TestCascadeWhilePublishWaits'` → FAIL.
- [ ] **Step 3: Implement** the cascade in this order:
  1. Read `$now` with `SELECT clock_timestamp()` once.
  2. Per allowlist target (keep the GCP-global skip on removal), run `UPDATE <table> SET deleted_at = $now WHERE cloud_account_id = $1 [AND region = ANY($2)] AND deleted_at IS NULL RETURNING id, <native_id>, region, last_seen_at`. The native-ID column comes from `unitspec.DescriptorByTable`.
  3. Drain every result, check `Rows.Err()`, close it before the next statement.
  4. Only then call the recorder.
  `Update` passes `Source="scope_change"`, `ScopeRevision=row.ScopeRevision+1`, `Regions=removedRegions`. `Delete` passes `Source="account_delete"`, `ScopeRevision=row.ScopeRevision`, `Regions=nil`. With a nil recorder, nothing is recorded (unit tests only; production wires it, proven in Task 10).
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): record scope exits in account cascades`

### Task 9: Change retention (spec §Change retention)

**Files:**
- Create: `changes/prune.go`, `changes/prune_dbtest_test.go`, `sync/runs/prune_changes_dbtest_test.go` (`TestRunPruneLeavesChangeRows`)
- Modify: `sync/scheduler.go:18-42` (+ `Config.ChangeRetentionDays`, `Config.PruneChanges`), `sync/scheduler_test.go`, `module/wire.go:120-125`

**Interfaces:**
- Produces (`changes`): `func Prune(ctx context.Context, db *gorm.DB, retentionDays int) (int64, error)`. `retentionDays <= 0` returns `(0, nil)` with no SQL. It uses the test seam `var pruneBatchDone func(deleted int64)`.
- Produces (`sync`): `Config{…, ChangeRetentionDays int, PruneChanges func(context.Context, int) (int64, error)}`. The entry `30 3 * * *` is registered only when `ChangeRetentionDays > 0 && PruneChanges != nil`. Test seam: the registered callbacks are reachable by name (`scheduler.jobs["change_prune"]` or equivalent) so a test can invoke one.

- [ ] **Step 1: Write failing tests**
  - `TestPruneDeletesOnlyOldChangeRows`: rows with `recorded_at` = DB now−181 d (×3) and now−179 d (×2) at retention 180 → 3 deleted and 2 remain. Run, resource and `assets_sync_units` rows are byte-identical before and after.
  - `TestPruneCutoffUsesRecordedAtAndDBClock` (M4): seed opposite ages: row A `recorded_at` now−181 d with `observed_at` now−1 d (deleted); row B `recorded_at` now−1 d with `observed_at` now−400 d (kept). The DELETE statement captured through the gorm logger contains `clock_timestamp()` and binds only the day count (no timestamp parameter), and an AST check over `changes/prune.go` finds no `time.Now`/`time.Since` call; together these prove a DB-clock cutoff, which seeding relative to DB time alone cannot.
  - `TestPruneBatches10000`: 10,001 old rows → `pruneBatchDone` sees `[10000, 1]` (then 0 ends the loop), total 10,001. Inside the first `pruneBatchDone` callback a **second connection** counts 1 remaining old row (the first batch is committed and durable before the second starts).
  - `TestPruneZeroDisables`: retention 0 → 0 deleted, old rows kept, no SQL issued.
  - `TestPrunedHistoryReactivationIsReappearedNull`: exit pruned, then a real capture reactivates the row → `reappeared`, NULL bound, never `first_seen` (acceptance "Change prune").
  - `TestRunPruneLeavesChangeRows` (M4): seed an account with an **old** closed round (head + child) and a **newer non-skipped head**, so PR 1's latest-head exception (`sync/runs/repo.go:358-384`) does not protect the old one. Change rows reference the old head/child IDs. `runs.Repo.Prune` → assert the old head **and** child are actually gone, the newer head stays, and the change rows are byte-identical (no FK; acceptance "Run prune … change rows untouched").
  - `TestSchedulerRegistersChangePruneOnlyWhenEnabled` (`sync/scheduler_test.go`): 2 entries with retention 0 and 3 with retention 180 (`len(scheduler.Entries())`). The run prune entry is unaffected.
  - `TestSchedulerChangePruneCallbackUsesConfiguredRetention`: invoke the registered change-prune callback with a recording `PruneChanges` fake → called once with `retentionDays = 180` (and 45 for a config of 45); a fake error logs `assets.changes.prune.failed`, success logs `assets.changes.prune.completed` with `deleted`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/sync/runs -run 'TestPrune|TestRunPruneLeavesChangeRows'` and `go test -race -count=1 ./internal/modules/assets/sync -run 'TestSchedulerRegistersChangePrune|TestSchedulerChangePruneCallback'` → FAIL.
- [ ] **Step 3: Implement.** Each batch is one transaction: `DELETE FROM assets_changes WHERE id IN (SELECT id FROM assets_changes WHERE recorded_at < clock_timestamp() - make_interval(days => $1) ORDER BY recorded_at LIMIT 10000)`. Loop until 0. Log `assets.changes.prune.completed` (`deleted`) or `assets.changes.prune.failed` in the scheduler. Wire `changes.Prune` with `in.DB` and `ChangeRetentionDays` from config in the module.
- [ ] **Step 4: Run** Step 2 commands, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): daily change-record retention`

### Task 10: Production wiring acceptance through `module.Wire` (I4)

**Files:**
- Create: `module/changes_wire_dbtest_test.go` (package `module_test`)

- [ ] **Step 1: Write failing dbtests**, each building the module through the real `module.Wire` with a real `config.Config` (loaded from defaults plus overrides) and `awstest` fixture clients injected at the existing client-factory seam; no recorder is passed by hand:
  - `TestWireRecordsManualAndCronSyncs`: enabled config; a manual sync by user U → rows with `trigger='manual'`, `triggered_by_user_id=U`; a cron-triggered sync (the scheduler's sync callback invoked directly) → rows with `trigger='cron'`, `triggered_by_user_id IS NULL`, and no audit row.
  - `TestWireRegionRemovalRecordsThroughService`: removal through the account service built by `Wire` → `scope_removed` rows with actor U and the new revision (proves `SetChangeRecorder` on the service).
  - `TestWireDisabledMarksGapAndRecovers`: `change_records_enabled=false` → sync writes 0 rows and sets `change_gap_started_at`; region removal writes 0 rows, sets the gap and resets the baseline; rebuilding with `true` → the next sync closes the gap (`change_gap_ended_at = SweepAt`, start NULL) and writes no `first_seen`.
  - `TestWireSchedulesChangePrune`: `change_retention_days=45` → the scheduler built by `Wire` has the `30 3 * * *` entry, and invoking it deletes a row with `recorded_at` now−46 d while keeping now−44 d (proves `changes.Prune` is wired with the configured retention); `0` → entry absent.
- [ ] **Step 2: Run to verify failure** `go test -tags dbtest -race -count=1 ./internal/modules/assets/module -run TestWire` → FAIL if any setter or config link is missing (temporarily commenting out one setter must make a test fail; note this check in the commit message body, do not commit it).
- [ ] **Step 3: Implement** only missing wiring.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `test(assets): change-record wiring through module.Wire`

### Task 11: PR 2 measurements, fallback rule and churn sizing (spec ⑧, §Performance validation PR 2)

**Files:**
- Create: `tests/perf/changes_perf_dbtest_test.go` (`//go:build dbtest`, skips unless `OPTIMUS_PERF=1`)
- Modify: `tests/perf/publish_perf_dbtest_test.go` (`admit` returns the real head ID via `assetstest.Admit`; post-lock contender hook; observer parameter on `measurePublish`), `docs/architecture/inventory.md` (results table under "Phase 1B PR 2 measurements")
- Modify only if a budget fails: `changes/capture.go` (temp-table variant), `account/repo.go` (cascade path), `configs/config.yaml` + `internal/infra/config/config.go` + `config_test.go` + `docs/operations/configuration.md` (shorter retention default, changed together)

**Interfaces:**
- Consumes: `assetsync.NewChangeObserver` (Task 6), `account.Repo.CascadeSoftDeleteResourcesReturning` + `changes.Recorder.RecordCascadeTx` (Task 8), harness `restore`, `timeIt`, `contenderLockWait`, `heapHighWater`, `walBytes` (PR 1).
- Produces: `func (e *publishEnv) admit(resourceType string) (assetsync.Unit, assetsync.Settlement, uint64 /*headID*/)` and `func (e *publishEnv) measurePublish(resourceType string, staged []string, observer bool, publish …) publishSample`. Off = `PublishDeps{Runs}` wrapped in a **no-op observer** whose `BeforePublish` only closes the contender's start channel; on = a wrapping observer that closes the start channel and then delegates to `NewChangeObserver(changes.NewRecorder(true), …, headID, …)`. Both variants therefore start the contender at the same post-lock point (after `LockScopeTx` and `checkFenceTx`, before any pre-read; `sync/scope.go:126-138`), never inside `snapshot.Publish` (I6).

- [ ] **Step 1: `TestPerfChangesPublish`.** AWS instance unit and AWS network unit (VPC:subnet 1:4), N = 1,000 / 5,000 / 50,000 live + N tombstones, 30 samples per variant. Before every sample, outside timing, restore identical assets, tombstones, unit row (`change_baseline_*`, `change_gap_*`, fence) and `assets_changes` for **both** variants (`truncate` + `INSERT … SELECT` from staged copies, then `ANALYZE`). Churn scenarios start from an established baseline (`change_baseline_at` set); the baseline scenario uses a genuinely new unit (no unit row, `change_baseline_at NULL`). Scenarios:
  - zero change;
  - instance mass change (100 % status flips, 10 % address changes, 10 % inserted, 10 % missing, 5 % of tombstones reactivated);
  - network lifecycle churn (10 % inserted, 10 % missing);
  - baseline (new unit, N inserts).
  Outside timing, assert the expected change counts by kind for each scenario (e.g. mass change at N: `updated = N_survivors`, `first_seen = 0.1N`, `missing_sweep = 0.1N`, `reappeared = 0.05N`; baseline: 0 rows). Report tx p50/p95, contender lock wait p50/p95, heap high-water sampled every 1 ms (on − off) and allocations separately, WAL bytes, and rows plus heap/TOAST/index bytes added to `assets_changes` (`pg_total_relation_size` deltas). `t.Errorf` on breach of:
  - zero-change overhead (on p95 − off p95) ≤ max(30 % of off p95, 500 ms) at 50k;
  - mass change 50k p95 ≤ 10 s;
  - lock wait p95 ≤ tx p95 + 100 ms, and ≤ 2 s at 5k;
  - heap high-water 50k ≤ 64 MiB above off.
- [ ] **Step 2: `TestPerfChangesCascade`.** Region removal and account deletion, each run inside a service-equivalent transaction that first takes the account lock as `account.Service` does (the repo method alone takes none, `account/repo.go:282-310`), with the same post-lock contender. N = total live rows per cascade, 1k/5k/50k, mix 40 % instances, 10 % VPCs, 40 % subnets, 10 % security groups in one region (plus N tombstones that must stay untouched), recording on and off, 30 samples, identical restore outside timing. Outside timing assert `count(scope_removed|account_deleted) = N` (on) and 0 (off). Report p50/p95, lock wait, 1 ms heap peak, allocations, WAL, change rows/bytes. Enforce: cascade 50k p95 ≤ 10 s, lock wait p95 ≤ tx p95 + 100 ms and ≤ 2 s at 5k, heap 50k ≤ 64 MiB above off.
- [ ] **Step 3: `TestPerfChangesVolume`** (renamed so `-run TestPerfChanges` selects it, I5). Fleet: 50,000 live rows per family across all five families, baselines established before churn. One simulated day through real captures with this model: instance 2 % status changes (1,000) and 0.5 % address changes (250), applied to **disjoint** surviving rows so each `updated` row carries exactly one field; 1 % creates and 1 % deletes per family on distinct rows (never a row that is also updated). Expected per day: 1,000 + 250 `updated` and 5,000 lifecycle rows (2,500 `first_seen` + 2,500 `missing_sweep`), i.e. 6,250/day and **1,125,000 rows over 180 days**. Assert counts by kind equal the model. Measure total bytes incl. indexes (`pg_total_relation_size`), always log the 180-day projection, then enforce ≤ **2 GB** at the **actual configured positive default** (read from `config` defaults, not a literal 180). If 180 does not fit: set the default to the largest positive multiple of 30 days that fits, change `configs/config.yaml`, config defaults, `TestLoad_AssetsChangeDefaults` and `docs/operations/configuration.md` together, and rerun. Never round down to 0. If no positive 30-day multiple fits, **stop and report to the operator**.
- [ ] **Step 4: Fallback rule (spec: "failure → temp-table compare fallback before 1B-2 merges").** The decision run is the instrumentation-free run (Step 5, no `-race`); if race and plain timings disagree, the plain run decides and both are recorded. If any Step 1/2 budget fails there:
  1. Publish failure: replace the in-memory pre-read in `Capture` with `CREATE TEMP TABLE … ON COMMIT DROP`, filled by `INSERT … SELECT` from the unit tables (live + scoped tombstones). Compare and pair in SQL with the same classification and the same public API. This fallback is mandatory before any other remedy.
  2. Cascade-only failure: the cascade never calls `Capture`, so work on the cascade path (`RETURNING` handling, batched recorder inserts) as well; the temp-table change alone does not count.
  3. Rerun all Task 5–8 tests unchanged, then rerun Steps 1–2.
  4. Record both result sets in `docs/architecture/inventory.md`.
  If the fallback also fails a budget, or failures persist, **stop and report to the operator**. Do not merge, and do not relax the budget.
- [ ] **Step 5: Run** `OPTIMUS_PERF=1 go test -tags dbtest -race -count=1 -timeout 3h ./tests/perf/ -run 'TestPerfChanges|TestPerfPublishBaseline' -v` (project gate). The published numbers come from the instrumentation-free run `OPTIMUS_PERF=1 go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -run 'TestPerfChanges' -v` (4 CPU / 6 GiB Colima, PostgreSQL 17-alpine defaults, warm buffers), labelled as such. The published evidence must show `TestPerfChangesPublish`, `TestPerfChangesCascade` and `TestPerfChangesVolume` as `--- PASS` (not `--- SKIP`); a skipped result fails the task. Compare against the PR 1 baseline table in `docs/architecture/inventory.md` (e.g. instance zero-change 50k p95 1.85 s).
- [ ] **Step 6: Run** the per-task gate → PASS.
- [ ] **Step 7: Commit** `test(assets): phase 1B PR 2 change-record measurements`

### Task 12: Docs fold, spec retirement and release checks (spec ⑧)

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/testing/inventory.md`, `docs/operations/configuration.md:39-44`, `docs/operations/recovery.md` (upgrade item for 00028, the migration table row, and the old-writer stop instruction at `:10-15`), `docs/development/releases.md` (checklist), `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md` (row 1B status), `AGENTS.md` (Status, Commands)
- Delete: `docs/superpowers/specs/2026-12-25-assets-phase-1b-design.md`, `docs/superpowers/plans/2026-12-25-assets-phase-1b-pr1.md`, this plan. First `grep -rn '2026-12-25-assets-phase-1b\|2026-12-26-assets-phase-1b' docs AGENTS.md` and repoint any links to `docs/architecture/inventory.md`.

- [ ] **Step 1: Architecture fold** into `docs/architecture/inventory.md`, as a new "Change records" section with Decisions entries:
  - table and invariants (no FK to runs, no triggers, no payloads);
  - Projection v1 and its JSON shape;
  - publish algorithm and reconciliation;
  - pairing and `G`;
  - baseline and gaps;
  - kill switch scope;
  - cascades and revisions;
  - retention, dangling run references, and its interaction with the PR 1 "latest head never pruned" exception;
  - the **Phase 2 read rule** verbatim from Global Constraints;
  - **write-only in 1B**;
  - **History coverage (M5)**, three separate statements: (1) the *deployment date*: the release containing 00028, whose release record states the date per environment; (2) the *per-unit coverage start*: each unit's `change_baseline_at` (its first successful enabled sweep, which may itself emit no rows; a cascade may record exits before it); (3) *gaps*: `[change_gap_started_at, change_gap_ended_at]` per unit, and an open gap (`change_gap_ended_at` unset, start set) persists after re-enablement until that unit's next successful enabled sweep, indefinitely for a unit of a deleted account;
  - Task 11 results and any fallback/retention decision;
  - the IP index deferral pointer unchanged.
- [ ] **Step 2: Operator SQL** in `docs/testing/inventory.md`, each query with its expected outcome:
  - rows per kind for one account over the last round (`round_id`);
  - zero rows for a zero-change round;
  - `scope_removed` count equal to the live rows of a removed region, with `scope_revision` = new revision;
  - `reappeared` rows with `evidence='local_scope'` after a re-add;
  - `first_seen` absent on each unit's first post-upgrade sync (baseline);
  - per-unit coverage start (`change_baseline_at`) and open gaps (`change_gap_started_at IS NOT NULL`), stating that an open gap may outlive re-enablement until the unit's next successful sweep;
  - after the daily prune with positive retention `R`: `min(recorded_at) >= <the prune's actual cutoff, clock_timestamp() − R days at its run time>`, checked against the logged prune time rather than "now".
  Run each against a Task 8 fixture database and paste the observed output.
- [ ] **Step 3: Operations.**
  - `configuration.md`: the two keys with defaults, the `0..36500` range, "`0` disables pruning", and the statement that the kill switch disables history only.
  - `recovery.md`: an upgrade item for 00028. History starts per unit at its first successful sync after upgrade. Existing units start in baseline mode, so no `first_seen` flood, and real updates and disappearances since the last pre-upgrade sync are recorded. Disabling the switch leaves a recorded gap that stays open until the unit's next successful enabled sweep. There is no read UI until Phase 2. **Keep the old-writer stop instruction (`recovery.md:10-15`) and extend it to 00028**: stop every PR 1 (pre-00028) writer before migrating, because such a writer records neither history nor gaps.
  - `releases.md`: a checklist line, "the release containing 00028 records the deployment date per environment in its release record; per-unit coverage and gaps are read from `assets_sync_units`".
- [ ] **Step 4: AGENTS.md** Status: head `00028_create_asset_changes.sql`, next migration 00029, "00024–00028 … unreleased" (add "change records"). Commands: `make migrate-new` next is 00029.
- [ ] **Step 5: Final gates**, all must PASS:
  `make swag && make swagger-diff` (no diff), `make perm-check` (unchanged), `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, `make test-release` (41 tables / head 28), and the failing scope gate
  `git diff --exit-code 6d2f290 -- web api/docs docs/api docs/permissions.md internal/infra/permissions internal/seed` (exit 0 required; any diff fails the PR).
- [ ] **Step 6: Commit** `docs(assets): fold phase 1B change records and retire the 1B spec`
- [ ] Out of plan scope, recorded separately in an acceptance record: real-provider and operator acceptance on Dev. This includes one region removal/re-add and one disabled-switch window, run with the operator SQL above. Fixture and CI evidence never substitute for it.
