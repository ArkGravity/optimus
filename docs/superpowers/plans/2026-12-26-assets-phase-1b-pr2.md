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
PR 1 code at `d42d2e3` is the base. The plan for PR 1
(`docs/superpowers/plans/2026-12-25-assets-phase-1b-pr1.md`) is the format
model.

**Branching.** PR 2 branches from `main` **after PR #47 (PR 1) merges**,
e.g. `feature/assets-phase-1b-pr2`. This plan file is untracked until then
and is committed with Task 1.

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
  package, not a selector). Focused runs use
  `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache go test -tags dbtest -race -count=1 <pkg> -run <re>`.
  Run lint with `GOTOOLCHAIN=go1.25.0 make lint` when local Go > 1.25.
- Commit only with operator authorization for this branch. Code comments
  are in English. No changes under `web/`, `api/docs/`, `docs/api/`,
  `internal/infra/permissions/`, `internal/seed/`.

## Review Focus

1. **NIC reorder or duplicate address only** (provider returns the same IPs
   in a different NIC order, or one IP twice): no `updated` row, every sync.
   Test in Task 2 (`TestDiffAddressesOrderAndDuplicateInsensitive`).
2. **Malformed or absent NIC/endpoint JSON** (`null`, an object instead of an
   array, a non-string element): projection is `addresses: []`, no error, and
   no spurious `updated` across two identical syncs. Test in Task 2
   (`TestProjectMalformedNetworkInterfacesStable`).
3. **More than one insert batch** (1,001 change rows in one publish): all
   rows written with no off-by-one at the 1,000 boundary. Test in Task 4
   (`TestCaptureBatchBoundary1001`).
4. **Region removed or account deleted while a unit publish waits on the
   account lock:** the publish fails `43205`, writes no `sync` rows, and the
   cascade's exits are the only rows, with no duplicate exit on the next sync.
   Test in Task 6 (`TestCascadeWhilePublishWaitsWritesOnlyCascadeRows`).
5. **Sweep tombstone `deleted_at` written with host precision by GORM:**
   pairing uses the value read back from the database in step 4, never a Go
   value, so a later `reappeared` pairs exactly. Test in Task 4
   (`TestReappearedPairsOnStoredDeletedAt`, where the tombstone's `deleted_at`
   has a non-zero microsecond part).

---

### Task 1: Migration 00028, model, config keys and head 27 → 28 (spec ⑥, schema)

**Files:**
- Create: `migrations/00028_create_asset_changes.sql`, `cmd/optimus/migrate_asset_changes_test.go`
- Modify: `internal/models/assets.go` (+ `AssetsChange`), `internal/infra/config/config.go:94-178`,
  `internal/infra/config/config_test.go`, `configs/config.yaml:59-67`,
  `migrations/embed_test.go:14,32`, `cmd/optimus/migrate_test.go:29`,
  `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,178-233,254`,
  `cmd/optimus/migrate_multicloud_test.go:174`, `scripts/release/smoke.py:207-208`,
  `scripts/release/test_release.py:260-261`, this plan file (first commit)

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
  - `TestProjectMalformedNetworkInterfacesStable` (Review Focus 2): NICs `null`, `{}`, `[{"private_ipv4":"x"}]`, `[1]` → `addresses: []`, no panic, and `Diff(p, p)` empty.
  - `TestDiffUnknownToKnown`: `{"publicly_accessible":nil}` → `{…:false}` gives `["publicly_accessible"]`.
  - `TestDiffStatusAndEngine`: both change → `["engine_version"]` for database, `["status"]` for instance, sorted.
  - `TestChangesImportsOnlyAllowedPackages` (`changes/imports_test.go`): `go/parser` over non-test files. Project imports ⊆ {`internal/models`, `internal/modules/assets/unitspec`}, plus stdlib, `gorm.io/gorm`, `gorm.io/datatypes`. Never `account`, `sync`, `query`, `scope`.
- [ ] **Step 2: Write the failing parity dbtest** `TestAddressNormaliserMatchesSearchSQL` in `query/address_parity_dbtest_test.go` (package `query`, so it reads `instanceAddresses`/`databaseAddresses`). Seed one row per fixture in each of the six sources (`aws|aliyun|gcp` × instance/database). Fixtures: malformed JSON element, IPv4-mapped, duplicate, hostname endpoint, multi-NIC, IPv6, masked inet. For each row, compare the SQL's canonical set (`SELECT DISTINCT … ORDER BY`) with `changes.InstanceAddresses`/`DatabaseAddresses` over the same stored columns. Assert equal canonical sets (spec M3: compare deduplicated, sorted sets, not raw arrays).
- [ ] **Step 3: Run to verify failure**
  `go test -race -count=1 ./internal/modules/assets/changes/...` and
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run TestAddressNormaliserMatchesSearchSQL` → FAIL (package missing).
- [ ] **Step 4: Implement** with `net/netip`: accept `ParseAddr` or `ParsePrefix(...).Addr()`, reject zones, `Unmap()`, `String()`, then `slices.Sort` + `slices.Compact`. NIC keys are `private_ipv4|private_ipv6|public_ipv4|public_ipv6`, read only when they are arrays of strings. Fix Go-side rules (not the search SQL) until parity holds.
- [ ] **Step 5: Run** Step 3 commands, then the per-task gate → PASS.
- [ ] **Step 6: Commit** `feat(assets): change projection v1 and address normaliser`

### Task 3: Projector registry and predicate binding (spec §Publish algorithm step 5, ⑥ gate)

**Files:**
- Create: `changes/registry.go`, `changes/registry_test.go`, `changes/binding_dbtest_test.go`, `changes/export_test.go`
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
  - `TestPredicateBindingPerProviderUnit` (`changes/binding_dbtest_test.go`), table-driven over all 13 matrix units (aws 4, aliyun 4, gcp 5). It seeds target rows (live + tombstones) plus neighbours: sibling region (regional units), sibling zone in the same region (GCP instance), other account same location, and GCP global vs regional (network rows in a subnet's region). The helper `bindingSet(t, tx, unit)` returns `(table,id)` read through `specsFor` + `unitScope`. It must equal the target set. It then runs the **real provider publisher** with a complete empty snapshot (via each provider's fixture `Fetch`, as in `providers/*/engine_test.go`) and asserts: tombstoned-by-publish set == pre-publish binding live set; neighbours keep `deleted_at IS NULL` and their `last_seen_at`; post-publish binding tombstone set ⊇ pre-publish set.
  - `TestPredicateBindingDetectsSwap`: same helper with a deliberately swapped binding (GCP instance bound to the sibling zone; AWS network bound to the sibling region, both units empty). The comparison helper must return a mismatch error (`require.Error`).
- [ ] **Step 2: Run to verify failure**
  `go test -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/unitspec ./internal/modules/assets/account -run 'TestRegistry|TestDescriptorByTable|TestCascadeAllowlist'` and
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes -run TestPredicateBinding` → FAIL.
- [ ] **Step 3: Implement** the registry. `rawColumns` per instance/database table matches `Raw` (AWS: `state`, `host(private_ip)`, `host(public_ip)`; Aliyun/GCP instance: `native_status`, `network_interfaces`; databases: `publicly_accessible`, `engine_version`). Every select also reads `id`, `<native_id>`, `region`, `last_seen_at`, `deleted_at`. Keep the projector SQL the builder's choice within this contract. The binding test drives provider publishers (`providers/*` → `sync` → `changes`), so `binding_dbtest_test.go` uses the external test package `changes_test`. Expose the unexported helpers it needs through `changes/export_test.go`.
- [ ] **Step 4: Run** Step 2 commands, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): change projector registry bound from unitspec`

### Task 4: Publish capture: classify, reconcile, pair, baseline, gaps (spec §Publish algorithm, §Times, §Baseline and gaps)

**Files:**
- Create: `changes/capture.go`, `changes/insert.go`, `changes/capture_dbtest_test.go`

**Interfaces:**
- Consumes: `specsFor`, `unitScope`, `Project`, `Diff` (Tasks 2–3); `models.AssetsChange`, `models.AssetsSyncUnit` (Task 1 / PR 1).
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
```

- [ ] **Step 1: Write failing dbtests** in `changes/capture_dbtest_test.go`. Each test simulates the publisher with direct SQL on real asset tables at `SweepAt` (upsert + `last_seen_at < SweepAt` soft delete) inside one tx with a locked unit row:
  - `TestCaptureKinds`: an instance unit with pre-live {A status running, B, C} and tombstone {D}. The publish keeps A as stopped, keeps B unchanged, drops C, reactivates D and inserts E (non-baseline unit). Expected: A `updated` `changed_fields={status}`, `before={"status":"running"}`, `after={"status":"stopped"}`, `previous_observed_at`=A's old `last_seen_at`; C `missing_sweep` with `asset_deleted_at` = C's stored `deleted_at`; D `reappeared`; E `first_seen` with `previous_observed_at` NULL. No row for B. All rows: `source='sync'`, `evidence='sweep'`, `observed_at=SweepAt`, `run_id`/`round_id`/`trigger`/`triggered_by_user_id` from context, `projection_version=1`.
  - `TestCaptureZeroDiffWritesNothing`: `count(*)=0`. The baseline is set when NULL.
  - `TestCaptureBaselineSuppressesOnlyFirstSeen`: a unit with `change_baseline_at NULL` → new rows produce no `first_seen`, while `updated`/`missing_sweep`/`reappeared` are still written. Afterwards `change_baseline_at = SweepAt` and `change_baseline_run_id = run_id`. `TestCaptureEmptyFirstSuccessSetsBaseline`: empty pre and post → baseline set, 0 rows. `TestCaptureRolledBackFirstPublishKeepsBaselineNull`: Finish then tx rollback → baseline NULL.
  - `TestCaptureTombstoneReappearanceUsesScopedTombstones`: the reactivated row has the highest ID in the table, another reactivated one has an explicit high ID (`id = 10_000_000`), and a tombstone of a sibling region shares the native ID. Result: `reappeared` only for in-scope tombstones, never `first_seen`.
  - `TestCaptureOverlappingIDsAcrossNetworkTables`: VPC id 7 and subnet id 7, both changed/missing → separate rows per family. Reconciliation passes.
  - `TestCaptureValidEmptySweep`: live rows all missing, `seen=0` → all `missing_sweep`, no error.
  - `TestCaptureReconciliationMismatchRollsBack`: `seen` off by one → `errors.Is(err, ErrInconsistent)`, `InconsistentError` counts set, 0 rows after rollback. Plus a pre-live key not tombstoned (simulated publisher leaves it with old `last_seen_at` and the stats lie) → `ErrInconsistent`.
  - Interval rules (each asserting `previous_observed_at` and `evidence` of the `reappeared` row):
    - `TestPairingCurrentCycleOnly`: two exit cycles of the same asset → bound to the exit whose `asset_deleted_at` equals the current tombstone.
    - `TestPairingRepeatedTimestampsNull`: two exits with equal `asset_deleted_at` → NULL, `sweep`.
    - `TestPairingRecoveryRejectsPreGapExits`: `change_gap_started_at` set → NULL. Afterwards `change_gap_ended_at=SweepAt` and `change_gap_started_at` NULL, and on this recovery publish new IDs get no `first_seen`.
    - `TestPairingAfterGapEndUsesLaterExitOnly`: an exit observed before `change_gap_ended_at` → NULL; an exit observed after → bound.
    - `TestPairingPrunedHistoryNull`: no exit row → NULL, never `first_seen`.
    - `TestPairingAfterScopeRemovedIsLocalScope`: a `scope_removed` exit row with `asset_deleted_at` = tombstone → `evidence='local_scope'` and its `observed_at`.
  - `TestReappearedPairsOnStoredDeletedAt` (Review Focus 5): sweep 1 tombstones X via the GORM soft delete (host `deleted_at` with non-zero µs). Sweep 2 reactivates X → paired with sweep 1's `missing_sweep`.
  - `TestCaptureBatchBoundary1001` (Review Focus 3): 1,001 status flips → exactly 1,001 `updated` rows.
  - `TestCaptureDisabledOnlyMarksGap`: `NewRecorder(false)` → 0 rows, `change_gap_started_at = SweepAt`. A second disabled publish keeps the first value. Baseline unchanged.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes -run 'TestCapture|TestPairing|TestReappeared'` → FAIL.
- [ ] **Step 3: Implement** spec §Publish algorithm steps 1–6 in order, within one `(table,id)`-keyed map per table:
  1. BeginTx reads `change_baseline_at, change_gap_started_at, change_gap_ended_at` of the locked unit row and fixes `G`, then pre-reads live rows (projection + `native_id, region, last_seen_at`) and tombstones (`id, deleted_at`) through `unitScope`. There is no max-ID shortcut.
  2. FinishTx streams post-live rows with `Rows()`.
  3. It then runs one `SELECT id, deleted_at … WHERE id = ANY($keys)` per table for the remaining pre-live keys.
  4. It reconciles the counts.
  5. It runs one pairing query per table over the reappeared candidates (`unnest` of ids and stored `deleted_at`, `observed_at > G`, `count = 1`).
  6. It closes every cursor, then inserts, then updates the unit row.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): capture change records around a unit publish`

### Task 5: Recording in the engine (spec ⑦, observer in `PublishSnapshot`)

**Files:**
- Create: `sync/change_observer.go`, `sync/change_observer_dbtest_test.go`, `providers/aws/changes_engine_test.go`, `providers/aliyun/changes_engine_test.go`, `providers/gcp/changes_engine_test.go` (dbtest)
- Modify: `sync/scoped_engine.go:21-30,264-299` (observer per unit), `sync/engine.go` (field + setter), `module/wire.go:82-128` (recorder wiring)

**Interfaces:**
- Consumes: `changes.Recorder`, `changes.PublishContext`, `Capture.FinishTx`, `changes.ErrInconsistent`/`InconsistentError` (Task 4); `PublishObserver`, `PublishDeps`, `Settlement` (PR 1, **unchanged**).
- Produces (`sync`):
```go
func (e *Engine) SetChangeRecorder(r *changes.Recorder) // nil → no observer (tests)
// NewChangeObserver adapts one unit publish to a Capture; Begin/After map to
// BeginTx/FinishTx. An inconsistency logs assets.sync.changes.inconsistent
// (run_id, counts) and returns it for persistenceError → 10002.
func NewChangeObserver(r *changes.Recorder, unit Unit, s Settlement, roundID uint64, trigger string, actor *uint64, logger *slog.Logger) PublishObserver
```
- Produces (`module`): one `changes.NewRecorder(in.Config.ChangeRecordsEnabled)` shared by the engine (here) and the account service (Task 6).

- [ ] **Step 1: Write failing dbtests**
  - `sync/change_observer_dbtest_test.go`:
    - `TestPublishWithObserverRecordsAndSettles`: real `PublishSnapshot` with the observer → change rows plus run `success` plus fence advanced in one commit.
    - `TestRecorderErrorRollsBackPublishAndRun`: a test-only DB trigger on `assets_changes` raising an exception → no asset changes, fence and baseline unchanged, run stored `failed` with `error_code=10002`, `error='asset persistence failed'`.
    - `TestInconsistencyLogsAndStoresDBError`: a publisher returning a wrong `Seen` → log record `assets.sync.changes.inconsistent` with attributes exactly `run_id`, `post_live`, `seen`, `missing`, `soft_deleted` (captured `slog` handler) and stored code 10002.
    - `TestStaleAttemptWithRecordingWritesNoChanges`: an older attempt after a newer accepted fence, recording on → `43101`, 0 change rows, baseline unchanged (acceptance "Stale attempt").
    - `TestPartialUnitWritesNoChanges`: `ErrIncompleteSnapshot` → `43206`, no rows, no `missing_sweep`.
    - `TestSettlementGuardFailureRollsBackChanges`: run expired before publish → `43211`, 0 change rows.
    - `TestRolloutFirstPublishIsBaseline`: an existing PR 1 unit row with `change_baseline_at NULL` and existing rows → real updates and disappearances recorded, no `first_seen`.
  - Per-provider matrix (real `Fetch → PublishSnapshot` via each provider's fixtures, engine with `SetChangeRecorder(changes.NewRecorder(true))`), `TestChangesEngine<Provider>` with subtests per unit type: aws/aliyun `instance|network|database|security_group`; gcp `network|firewall|subnet|database|instance`. Per subtest:
    - round 1 (baseline) → 0 `first_seen`;
    - round 2 fixture with one modified, one new, one removed → `updated` (instance/database only, with exact `changed_fields`), `first_seen`, `missing_sweep`;
    - round 3 restoring the removed one → `reappeared` bound to round 2's exit (`evidence='sweep'`);
    - round 4 identical → 0 new rows.
    Every row's `run_id` is that unit run, `round_id` its head, and `trigger` is `manual`.
  - `TestChangesEngineDisabledMarksGapThenRecovers` (aws instance): disabled round → 0 rows, gap start set. The enabled round → gap end = its `SweepAt`, start NULL, reactivated IDs `reappeared` with NULL bound, new IDs no `first_seen`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync ./internal/modules/assets/providers/... -run 'TestPublishWithObserver|TestRecorderError|TestInconsistency|TestStaleAttemptWithRecording|TestPartialUnitWritesNoChanges|TestSettlementGuardFailureRollsBack|TestRolloutFirstPublish|TestChangesEngine'` → FAIL.
- [ ] **Step 3: Implement** the adapter, holding the `*Capture` between Before/After. In `runUnit`, pass `PublishDeps{Runs: e.runs, Observer: e.observer(unit, settlement, parentRunID, trigger, actor)}`. Wire the recorder in `module.Wire`. `persistenceError` already maps the untyped recorder errors to 10002; add no new error code.
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): record asset changes in the fenced publish`

### Task 6: Account cascades with `RETURNING` and the cascade writer (spec §Account cascades)

**Files:**
- Create: `changes/cascade.go`, `changes/cascade_dbtest_test.go`, `account/cascade_changes_dbtest_test.go`
- Modify: `account/repo.go:280-314`, `account/service.go:25-60,268-395`, `module/wire.go` (inject recorder)

**Interfaces:**
- Consumes: `unitspec.DescriptorByTable`, `cascadeTarget.table` (Task 3), `insertChanges` (Task 4), `changes.Recorder` (Task 4/5).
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
    - `TestCascadeWriterScopeRemoved`: rows → `scope_removed`, `evidence='local_scope'`, `source='scope_change'`, `observed_at=asset_deleted_at=Now`, `previous_observed_at=LastSeenAt`, `scope_revision` from context, NULL run/round/trigger, actor set. The baseline is reset only for the removed regions' units: a GCP global unit and another region keep theirs.
    - `TestCascadeWriterAccountDeleted`: `account_deleted` rows, no unit-row change.
    - `TestCascadeWriterDisabled`: 0 rows. Removal sets gap start + baseline reset on the removed regions' units. Deletion does the same for all units of the account. An existing gap start is kept (`COALESCE`).
  - `account/cascade_changes_dbtest_test.go` (service level, real recorder):
    - `TestRegionRemovalRecordsScopeRemovedWithNewRevision`: revision 3 → 4, one `scope_removed` per live row in the removed region, `scope_revision=4`. Already-deleted rows are untouched and get no row. GCP global rows are skipped.
    - `TestRegionReaddReappearsLocalScopeAndBaselinesNewIDs`: removal, re-add, real engine sync (AWS fixture) → existing IDs `reappeared` with `evidence='local_scope'` and the removal's `observed_at`, new IDs no `first_seen`, the other region's unit still records `first_seen` for a new ID.
    - `TestAccountDeletionRecordsWithLockedRevision`: `account_deleted` rows with the locked account's revision and actor = deleter.
    - `TestAccountDeletionAuditFailureRollsBackChanges`: failing audit recorder → no change rows, rows not deleted, account alive.
    - `TestCascadeRecorderFailureRollsBack` (removal and deletion): a test trigger on `assets_changes` → update/delete error, regions and rows unchanged, no audit row.
    - `TestDisabledRemovalReaddWithoutSweep`: recording off for removal, on for re-add and sync → reactivated IDs `reappeared` with NULL bound and `evidence='sweep'`, new IDs baselined, gap end set.
    - `TestCascadeWhilePublishWaitsWritesOnlyCascadeRows` (Review Focus 4): a publish blocked in its fetch-to-lock window (existing `crashFailpoint`-style seam or a held account lock) while the region is removed → publish `43205`, 0 `sync` rows, one exit per row, and the next sync writes no duplicate exit.
  - The existing `account/cascade_native_test.go` and `repo_test.go` cascades still pass unchanged (`int64` wrapper), including the `Unscoped` session case at `:140`.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/account -run 'TestCascadeWriter|TestRegionRemoval|TestRegionReadd|TestAccountDeletion|TestCascadeRecorderFailure|TestDisabledRemovalReadd|TestCascadeWhilePublishWaits'` → FAIL.
- [ ] **Step 3: Implement** the cascade in this order:
  1. Read `$now` with `SELECT clock_timestamp()` once.
  2. Per allowlist target (keep the GCP-global skip on removal), run `UPDATE <table> SET deleted_at = $now WHERE cloud_account_id = $1 [AND region = ANY($2)] AND deleted_at IS NULL RETURNING id, <native_id>, region, last_seen_at`. The native-ID column comes from `unitspec.DescriptorByTable`.
  3. Read every result fully, then close it.
  4. Only then call the recorder.
  `Update` passes `Source="scope_change"`, `ScopeRevision=row.ScopeRevision+1`, `Regions=removedRegions`. `Delete` passes `Source="account_delete"`, `ScopeRevision=row.ScopeRevision`, `Regions=nil`. With a nil recorder, nothing is recorded (unit tests only; production wires it).
- [ ] **Step 4: Run** Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): record scope exits in account cascades`

### Task 7: Change retention (spec §Change retention)

**Files:**
- Create: `changes/prune.go`, `changes/prune_dbtest_test.go`, `sync/runs/prune_changes_dbtest_test.go` (`TestRunPruneLeavesChangeRows`)
- Modify: `sync/scheduler.go:18-42` (+ `Config.ChangeRetentionDays`, `Config.PruneChanges`), `sync/scheduler_test.go`, `module/wire.go:120-125`

**Interfaces:**
- Produces (`changes`): `func Prune(ctx context.Context, db *gorm.DB, retentionDays int) (int64, error)`. `retentionDays <= 0` returns `(0, nil)` with no SQL. It uses the test seam `var pruneBatchDone func(deleted int64)`.
- Produces (`sync`): `Config{…, ChangeRetentionDays int, PruneChanges func(context.Context, int) (int64, error)}`. The entry `30 3 * * *` is registered only when `ChangeRetentionDays > 0 && PruneChanges != nil`.

- [ ] **Step 1: Write failing tests**
  - `TestPruneDeletesOnlyOldChangeRows`: rows with `recorded_at` = now−181 d (×3) and now−179 d (×2) at retention 180 → 3 deleted and 2 remain. Run, resource, `assets_sync_units` row counts and values are unchanged.
  - `TestPruneBatches10000`: 10,001 old rows → `pruneBatchDone` sees `[10000, 1]` (then 0 ends the loop), total 10,001.
  - `TestPruneZeroDisables`: retention 0 → 0 deleted and old rows kept.
  - `TestPruneUsesDBClock`: the cutoff is computed in SQL. Seed relative to `clock_timestamp()`, never `time.Now()`.
  - `TestPrunedHistoryReactivationIsReappearedNull`: exit pruned, then a real capture reactivates the row → `reappeared`, NULL bound, never `first_seen` (acceptance "Change prune").
  - `TestRunPruneLeavesChangeRows`: PR 1 `runs.Repo.Prune` deletes an old closed round whose ids are referenced by change rows → the change rows remain unchanged (no FK; acceptance "Run prune … change rows untouched").
  - `TestSchedulerRegistersChangePruneOnlyWhenEnabled` (`sync/scheduler_test.go`): 2 entries with retention 0 and 3 with retention 180 (`len(scheduler.Entries())`). The run prune entry is unaffected.
- [ ] **Step 2: Run to verify failure**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/changes ./internal/modules/assets/sync/runs -run 'TestPrune|TestRunPruneLeavesChangeRows'` and `go test -race -count=1 ./internal/modules/assets/sync -run TestSchedulerRegistersChangePrune` → FAIL.
- [ ] **Step 3: Implement.** Each batch is one transaction: `DELETE FROM assets_changes WHERE id IN (SELECT id FROM assets_changes WHERE recorded_at < clock_timestamp() - make_interval(days => $1) ORDER BY recorded_at LIMIT 10000)`. Loop until 0. Log `assets.changes.prune.completed` (`deleted`) or `assets.changes.prune.failed` in the scheduler. Wire `changes.Prune` with `in.DB` in the module.
- [ ] **Step 4: Run** Step 2 commands, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): daily change-record retention`

### Task 8: PR 2 measurements, fallback rule and churn sizing (spec ⑧, §Performance validation PR 2)

**Files:**
- Create: `tests/perf/changes_perf_dbtest_test.go` (`//go:build dbtest`, skips unless `OPTIMUS_PERF=1`)
- Modify: `tests/perf/publish_perf_dbtest_test.go` (observer parameter on `measurePublish`), `docs/architecture/inventory.md` (results table under "Phase 1B PR 2 measurements")
- Modify only if a budget fails: `changes/capture.go` (temp-table variant), `configs/config.yaml` + `internal/infra/config/config.go` (shorter retention default)

**Interfaces:**
- Consumes: `assetsync.NewChangeObserver` (Task 5), `account.Repo.CascadeSoftDeleteResourcesReturning` + `changes.Recorder.RecordCascadeTx` (Task 6), harness `restore`, `timeIt`, `contenderLockWait`, `heapHighWater`, `walBytes` (PR 1).
- Produces: `func (e *publishEnv) measurePublish(resourceType string, staged []string, observer bool, publish …) publishSample`. Off = `PublishDeps{Runs}` (the PR 1 baseline path); on = `NewChangeObserver(changes.NewRecorder(true), …)`. For the **off** path, the unit row's `change_baseline_at` is restored too (`assets_sync_units` is staged), so every iteration is identical.

- [ ] **Step 1: `TestPerfChangesPublish`.** AWS instance unit and AWS network unit (VPC:subnet 1:4), N = 1,000 / 5,000 / 50,000 live + N tombstones, 30 iterations each, restored outside the timing (`truncate` + `INSERT … SELECT` from staged copies incl. `assets_sync_units` and `assets_changes`, then `ANALYZE`). Scenarios, each with recording on and off:
  - zero change;
  - instance mass change (100 % status flips, 10 % address changes, 10 % inserted, 10 % missing, 5 % of tombstones reactivated);
  - network lifecycle churn (10 % inserted, 10 % missing);
  - baseline (new unit, N inserts).
  Report tx p50/p95, contender lock wait p95, heap high-water (on − off) and allocations separately, WAL bytes, and rows plus heap/TOAST/index bytes added to `assets_changes` (`pg_total_relation_size` deltas). `t.Errorf` on breach of:
  - zero-change overhead (on p95 − off p95) ≤ max(30 % of off p95, 500 ms) at 50k;
  - mass change 50k p95 ≤ 10 s;
  - lock wait p95 ≤ tx p95 + 100 ms, and ≤ 2 s at 5k;
  - heap high-water 50k ≤ 64 MiB above off.
- [ ] **Step 2: `TestPerfChangesCascade`.** Region removal and account deletion over N = 1k/5k/50k (AWS instances + network in one region), recording on and off. Budget: cascade 50k p95 ≤ 10 s. Report lock wait and WAL the same way.
- [ ] **Step 3: `TestPerfChangeVolume`.** Acceptance fleet size (plan decision, the largest budget N): 50,000 live rows per family across all five families. The daily churn model is: 2 % instance status changes, 0.5 % instance address changes, and 1 % creates plus 1 % deletes per unit in every family. Apply one simulated day through real captures, measure bytes/row incl. indexes, and project 180 days. Budget: projection ≤ **2 GB**. If it is exceeded, set the default to the largest multiple of 30 days that fits, update `configs/config.yaml`, config defaults and Task 1's default test, and rerun this test.
- [ ] **Step 4: Fallback rule (spec: "failure → temp-table compare fallback before 1B-2 merges").** If any Step 1/2 budget fails:
  1. Replace the in-memory pre-read in `Capture` with `CREATE TEMP TABLE … ON COMMIT DROP`, filled by `INSERT … SELECT` from the unit tables (live + scoped tombstones). Compare and pair in SQL with the same classification and the same public API.
  2. Rerun all Task 4–6 tests unchanged, then rerun Steps 1–2.
  3. Record both result sets in `docs/architecture/inventory.md`.
  If the fallback also fails a budget, **stop and report to the operator**. Do not merge, and do not relax the budget.
- [ ] **Step 5: Run** `OPTIMUS_PERF=1 go test -tags dbtest -race -count=1 -timeout 3h ./tests/perf/ -run 'TestPerfChanges|TestPerfPublishBaseline' -v` (project gate). The published numbers come from the instrumentation-free run `OPTIMUS_PERF=1 go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -run 'TestPerfChanges' -v` (4 CPU / 6 GiB Colima, PostgreSQL 17-alpine defaults, warm buffers), labelled as such. Compare against the PR 1 baseline table in `docs/architecture/inventory.md` (e.g. instance zero-change 50k p95 1.85 s).
- [ ] **Step 6: Run** the per-task gate → PASS.
- [ ] **Step 7: Commit** `test(assets): phase 1B PR 2 change-record measurements`

### Task 9: Docs fold, spec retirement and release checks (spec ⑧)

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/testing/inventory.md`, `docs/operations/configuration.md:39-44`, `docs/operations/recovery.md` (upgrade item for 00028 and the migration table row), `docs/development/releases.md` (checklist), `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md` (row 1B status), `AGENTS.md` (Status, Commands)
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
  - "**Earliest available history**: the first successful sync of each unit after upgrading to the release containing migration 00028; that release's record states the date per environment";
  - Task 8 results and any fallback/retention decision;
  - the IP index deferral pointer unchanged.
- [ ] **Step 2: Operator SQL** in `docs/testing/inventory.md`, each query with its expected outcome:
  - rows per kind for one account over the last round (`round_id`);
  - zero rows for a zero-change round;
  - `scope_removed` count equal to the live rows of a removed region, with `scope_revision` = new revision;
  - `reappeared` rows with `evidence='local_scope'` after a re-add;
  - `first_seen` absent on each unit's first post-upgrade sync (baseline);
  - unit rows with `change_gap_started_at IS NOT NULL` only while recording is disabled;
  - oldest `recorded_at` ≥ now − retention after the daily prune.
  Run each against a Task 6 fixture database and paste the observed output.
- [ ] **Step 3: Operations.**
  - `configuration.md`: the two keys with defaults, the `0..36500` range, "`0` disables pruning", and the statement that the kill switch disables history only.
  - `recovery.md`: an upgrade item for 00028. History starts at the first sync after upgrade. Existing units start in baseline mode, so no `first_seen` flood, and real updates and disappearances since the last pre-upgrade sync are recorded. Disabling the switch leaves a recorded gap. There is no read UI until Phase 2.
  - `releases.md`: a checklist line, "the release containing 00028 records the earliest available change history date per environment in its release record".
- [ ] **Step 4: AGENTS.md** Status: head `00028_create_asset_changes.sql`, next migration 00029, "00024–00028 … unreleased" (add "change records"). Commands: `make migrate-new` next is 00029.
- [ ] **Step 5: Final gates**
  `make swag && make swagger-diff` (no diff), `make perm-check` (unchanged), `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, `make test-release` (41 tables / head 28), and `git diff --stat main -- web/ api/docs/ docs/api/ internal/infra/permissions/ internal/seed/` (empty) → all PASS.
- [ ] **Step 6: Commit** `docs(assets): fold phase 1B change records and retire the 1B spec`
- [ ] Out of plan scope, recorded separately in an acceptance record: real-provider and operator acceptance on Dev. This includes one region removal/re-add and one disabled-switch window, run with the operator SQL above. Fixture and CI evidence never substitute for it.
