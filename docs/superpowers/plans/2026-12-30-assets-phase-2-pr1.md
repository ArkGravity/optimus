# Assets Phase 2 PR 1 (History reads) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the 1B change records readable under the Phase 2 read rule:
the change list API and the Inventory › Changes section, a per-asset
timeline with the History tab on every detail page, coverage facts, a
standalone subnet list and detail, and run focus on Sync Runs. The PR
carries its own measurements and docs, and adds no migration.

**Architecture:** A new package `internal/modules/assets/history`
(`dto.go` → `repo.go` → `service.go` → `handler.go`) reads
`assets_changes` joined to a **scoped family projection** that `query`
exports. Scope is applied inside the derived projection with qualified
columns, and the include-deleted rule is the one the family detail uses.
Each request runs in one read-only `REPEATABLE READ` transaction with
`as_of = clock_timestamp()` captured first and `SET LOCAL jit = off`.
The transaction-taking helpers are exported so the PR 2 overview can
reuse them. `changes` keeps its no-import rule. It gains only a pure
field-name accessor. `unitspec` gains `UnitFor`. A new `subnet` module
serves `/assets/subnets[/:asset_key]`. `sync/runs` gains `focus_run`.
The web adds the Changes section, the History tab, a subnet detail and
run focus.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, swag; Vue 3, Ant Design Vue, Vitest, Bun.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`
(approved at `41e68ff`). "Spec §X" refers to its sections. This plan covers
**PR 1 only**: §PR 1 design and the PR 1 parts of §Scope rules,
§Permissions, menus and i18n, §Performance budgets, §Rollout, §Test
strategy, §Acceptance criteria and §Constraints kept. The format model is
`113bccf:docs/superpowers/plans/2026-12-26-assets-phase-1b-pr2.md`.

**Branching.** Work continues on `feature/assets-phase-2-pr1`, based on
`41e68ff`. This plan is committed there already, and no task commits it
again.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

- **No migration, no new permission code, no seed or menu change.** Schema
  head stays `00028`, with 41 tables including Goose. `codes.go`,
  `make dump-perms` and `make perm-check` stay unchanged. Inventory
  sections are header tabs, not seed menus, so
  `web/src/test/fixtures/menu-contract.json` is unchanged. **Scope gate
  (it must exit 0 in every task):**
  `git diff --exit-code 41e68ff -- migrations internal/infra/permissions docs/permissions.md internal/seed web/src/test/fixtures/menu-contract.json`.
- All new routes sit under `/api/v1/assets` behind `scope.Middleware`, in
  a nested `Group("", requirePermission(permissions.PermAssetsResourceRead))`.
  Responses use the envelope. No route writes audit rows. Validation errors
  use `apperr.CodeValidation` (`40002`, `common.validation`). Not found is
  `apperr.CodeNotFound` (`40401`, `common.not_found`). The spec adds no new
  error code.
- **Read rule (spec §Read rule implementation):** a change row is readable
  exactly when `FindFamily(g, c.asset_key, include_deleted=true)` succeeds.
  That means a live account join, `Grants.Predicate(policyFamily)` on the
  **current** asset row (`network` covers `vpc` and `subnet`), and
  soft-deleted assets only under `WholeAccountReadPredicate`. A family
  whose predicate is `FALSE` runs no SQL branch. Zero grants run no asset
  query at all, so the only statements allowed are the clock, `SET LOCAL`
  and the Goose read. Client filters only narrow (`AND`). Changes of
  deleted accounts are hidden for everyone, `System()` included.
- **Change list parameters (spec table, verbatim rules):**
  - `since`/`until` are RFC 3339, normalized to UTC and truncated to
    microseconds. The defaults are `until = as_of` and
    `since = until − 7 days`. A missing bound is derived from the other
    one, and from `as_of` when both are missing.
  - The window requires `since < until`, `until − since ≤ 31 days` and
    `until ≤ as_of + 5 min`, else `40002`.
  - `provider` ∈ `aws|aliyun|gcp`. `account_id` is between 1 and
    MaxInt64.
  - `family` ∈ `instance|vpc|subnet|firewall|database`.
  - `kind` is a comma list over
    `first_seen,updated,missing_sweep,reappeared,scope_removed,account_deleted`,
    deduplicated. Unknown elements and empty elements are `40002`.
  - `source` ∈ `sync|scope_change|account_delete`. `region` must match
    exactly, and `region=global` matches `''`.
  - `cursor` is base64url (no padding) of `"<observed_at unix micros>.<id>"`.
    `direction` ∈ `older` (default) `|newer`. `size` is between 1 and 100,
    default 50. The timeline defaults to 20.
- **Plan rulings where the spec is silent:**
  - `field` requires `family`. It must be one of
    `changes.Fields(family)` (instance `status`, `addresses`; database
    `publicly_accessible`, `engine_version`; vpc, subnet and firewall have
    none). It matches only `kind = 'updated' AND changed_fields @> ARRAY[field]`.
  - The window is inclusive at both ends:
    `observed_at >= since AND observed_at <= until`.
  - A cursor whose `observed_at` lies outside `[since, until]` returns an
    empty page with both cursors `null`.
- **Keyset (spec §Bidirectional keyset):**
  - Display order is always `observed_at DESC, id DESC`. `older` seeks
    `(observed_at, id) < cursor` descending, and `newer` seeks
    `(observed_at, id) > cursor` ascending. Both read `LIMIT size + 1`;
    `newer` reverses the page for display.
  - `older_cursor` is the last displayed tuple, set when an older row
    exists. `newer_cursor` is the first displayed tuple, set when a newer
    row exists inside the window.
  - Existence in the direction the page did not seek is one scoped
    `LIMIT 1` probe from the page boundary. The first page (no cursor) is
    `older`, and its `newer_cursor` is `null`.
- **Merge strategy (bound):**
  - Candidate accounts are the live accounts any **read** grant covers.
  - Per account, a `LATERAL` keyset scan of `idx_assets_changes_account`
    is joined to the scoped family branches with `LIMIT size + 1`. Scope
    is applied before every per-account limit.
  - The per-account pages are merged by `(observed_at, id)` and cut to
    `size + 1`.
  - The timeline probes `idx_assets_changes_asset` with one branch. The
    builder chooses the exact SQL.
- **`ChangeItem`:**
  - `name`, `asset_deleted` and `cloud_account_name` come from the current
    projection row. `native_id`, `region` and the rest come from the
    change row.
  - `sync` is non-null only when `source = 'sync'`, the caller holds
    **both** `assets:sync:read` and `assets:resource:read` (resolved once
    per request from the permission cache), and the row passes the
    **unit-facts test**. For legacy units in PR 1 that test is
    `g.WholeAccountRead(c.cloud_account_id)`.
  - `triggered_by_user_id` and `scope_revision` are never returned.
- **`HistoryFacts`:**
  - `schema_installed_on` is the `YYYY-MM-DD` date of `tstamp` of the
    newest `is_applied` `goose_db_version` row with `version_id = 28`, or
    `null` when that row is absent.
  - `recording_enabled` = `config.Assets.ChangeRecordsEnabled` and
    `retention_days` = `config.Assets.ChangeRetentionDays`.
  - `retention_horizon` = `as_of − retention_days` (nominal), or `null`
    when the retention is 0.
  - Every timestamp is UTC RFC 3339 with exactly six fractional digits
    (`2006-01-02T15:04:05.000000Z`).
- **Timeline:**
  - Routes: `GET /assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/changes`.
  - The asset is resolved through `query.Repo.Find<Family>(…, includeDeleted=true)`
    on the request transaction, exactly as the detail does. Legacy numeric
    AWS keys are accepted, as `resource.ParseAssetKey` accepts them.
    Anything else is **`40401` for every family**. This is a plan ruling:
    the VPC detail keeps its `43009`.
  - `earliest_retained_at` comes from one `ORDER BY observed_at, id LIMIT 1`
    probe of this asset and is always returned.
  - `coverage` (`UnitCoverage`) is non-null only for callers with both
    sync codes who pass the unit-facts test of the asset's unit.
- **`unitspec.UnitFor(provider, table, region, zone)`** inverts the
  descriptor map. A missing `assets_sync_units` row gives
  `unit_known: false` and null facts.
- **Run focus:**
  - `GET /assets/sync-runs?focus_run=<id>`. Under the caller's scope, the
    filters and the order `started_at DESC, id DESC`, the server counts the
    rows ahead of the run and returns the page that contains it, with
    `focused: true`. Both reads happen in the list's existing read
    transaction.
  - A run that is purged, out of scope or outside the filtered round
    returns page 1 with `focused: false`.
  - `ListResponse` gains `page` (always) and `focused` (only when
    `focus_run` was sent).
  - In the UI, changing the round, any filter, the page or the size drops
    `focus_run`. Dropping it on paging is a plan ruling: otherwise the
    server would keep returning the focus page.
- **Subnet surface:**
  - `GET /assets/subnets` uses the shared `query.Filter`: provider,
    account, project, region, zone, `q`, the tag trio and
    `include_deleted` with the usual rule. It includes orphaned subnets.
    The nested `GET /assets/vpcs/:asset_key/subnets` stays unchanged and
    still refuses tag parameters.
  - `GET /assets/subnets/:asset_key` returns the subnet projection plus
    `parent`: `{"asset_key": …}` when the parent VPC is readable and live
    in the same account, else `{"status": "unavailable"}`.
- **Web:**
  - Changes section key `changes` (`/assets/inventory/changes`,
    `assets:resource:read`), appended after `search`. PR 2 reorders it.
  - The webui allowlist gains `/assets/inventory/changes` and the detail
    shape `/assets/subnets/<key>`.
  - Every filter, the frozen window (`since`, `until`), `cursor` and
    `direction` live in the URL. Presets write absolute bounds, and a
    filter or window change drops both cursor fields. One generation token
    drops late responses.
  - The detail Back honours only `/assets/inventory/search` and
    `/assets/inventory/changes` locations, under the existing history-state
    key `assetsSearchFrom`.
  - The UI never offers `account_deleted`.
- **i18n:** zh-CN and en-US parity (`bun run i18n:check`). The fixed copy is
  in Task 8. Vitest asserts the rendered text in both locales, not only key
  parity (spec M2).
- **Environment.** Before any dbtest, `colima status`, `docker info` and
  `kubectl cluster-info` must succeed on the `colima` contexts. Then run
  `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
- **Per-task gate (no task is done until it passes):**
  - Backend: `make test`, `go vet -tags dbtest ./...`, the full
    `make test-int`, `GOTOOLCHAIN=go1.25.0 make lint` (when local Go is
    newer than 1.25) and the scope gate.
  - Web tasks additionally run, from `web/`: `bun run lint`,
    `bun run typecheck`, `bun run i18n:check` and `bun run test`.
  - Tasks that touch handler annotations or DTOs run `make swag` and
    commit the regenerated `api/docs/` and `docs/api/swagger.json`.
  - Focused runs:
    `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache go test -tags dbtest -race -count=1 <pkg> -run <re>`.
- Commit only with operator authorization for this branch. Code comments
  are in English. dbtests use `assetstest.NewEnv`/`Seed`/`SeedUnit`, plus
  `models.AssetsChange` rows inserted directly. They never go through
  private `sync` hooks.

## Review Focus

1. **Stale or hand-edited URLs.** Two cases:
   - A cursor whose row was pruned between requests still pages from its
     tuple, never duplicates and never errors.
   - A cursor from another window yields an empty page with `null`
     cursors, not `40002`.
   Tests in Task 2: `TestChangeListCursorOfPrunedRowContinues` and
   `TestChangeListCursorOutsideWindowEmpty`.
2. **Offsets and sub-microsecond input** (`since=2026-12-29T12:00:00.1234567+02:00`).
   The input is normalized to UTC and truncated to microseconds, the echo
   equals the normalized value, and a row at exactly that microsecond is
   included. Tests in Task 1 (`TestNormalizeWindowOffsetAndNanos`) and
   Task 2 (`TestChangeListInclusiveBounds`).
3. **`account_id` of an account the caller cannot read** (or a deleted
   account). The result is an empty page identical to a nonexistent
   account ID, never `403` or `404`. Test in Task 2:
   `TestChangeListForeignAccountFilterEqualsAbsent`.
4. **Legacy numeric and cross-family keys on the timeline.**
   `/instances/42/changes` resolves like `/instances/42`.
   `/instances/aws:vpc:1/changes` is `40002` like the detail. A hidden key
   and a missing key give byte-identical `40401` bodies. Test in Task 4:
   `TestTimelineKeyParityWithDetail`.
5. **Runs with identical `started_at`** (a round admits many children in
   one statement). The focus position uses the `id` tiebreak, so the
   returned page contains the run for every run of a 25-run tie. Test in
   Task 6: `TestFocusRunTiedStartedAt`.

---

### Task 1: History foundations (pure): DTOs, cursor, window, kinds, `UnitFor`, `changes.Fields`

**Files:**
- Create: `history/dto.go`, `history/params.go`, `history/params_test.go`
- Modify: `unitspec/descriptors.go` (+ `UnitFor`, `TableOf`), `unitspec/unitspec_test.go`, `changes/projection.go` (+ `Fields`), `changes/projection_test.go`

**Interfaces:**
- Produces (`unitspec`):
```go
// TableOf returns the asset table of a public family for a provider.
func TableOf(provider, family string) (string, bool)
// UnitFor is the inverse of the descriptor map: the canonical unit that
// publishes the row (global tables → location "global"; GCP instance → zone unit).
func UnitFor(provider, table, region, zone string) (Unit, error) // ErrInvalid outside the matrix
```
- Produces (`changes`): `func Fields(family string) []string`. It returns
  the sorted Projection v1 field names, or `nil` for lifecycle-only
  families. `Project` must use the same names (asserted).
- Produces (`history/dto.go`). These are the spec's shapes. The JSON names
  are exact.
```go
type Instant time.Time // MarshalJSON: UTC "2006-01-02T15:04:05.000000Z"; swaggertype:"string" format:"date-time"
type SyncRef struct {
    Trigger string `json:"trigger" enums:"cron,manual"`
    RunID   uint64 `json:"run_id"`
    RoundID uint64 `json:"round_id"`
}
type ChangeItem struct {
    ID                 uint64          `json:"id"`
    AssetKey           string          `json:"asset_key"`
    Provider           string          `json:"provider"`
    Family             string          `json:"family"`
    NativeID           string          `json:"native_id"`
    Name               string          `json:"name"`
    CloudAccountID     uint64          `json:"cloud_account_id"`
    CloudAccountName   string          `json:"cloud_account_name"`
    Region             string          `json:"region"`
    Kind               string          `json:"kind"`
    Evidence           string          `json:"evidence"`
    Source             string          `json:"source"`
    ChangedFields      []string        `json:"changed_fields"` // never null
    Before             json.RawMessage `json:"before" swaggertype:"object" extensions:"x-nullable"`
    After              json.RawMessage `json:"after" swaggertype:"object" extensions:"x-nullable"`
    ProjectionVersion  int16           `json:"projection_version"`
    ObservedAt         Instant         `json:"observed_at"`
    PreviousObservedAt *Instant        `json:"previous_observed_at" extensions:"x-nullable"`
    AssetDeletedAt     *Instant        `json:"asset_deleted_at" extensions:"x-nullable"`
    AssetDeleted       bool            `json:"asset_deleted"`
    Sync               *SyncRef        `json:"sync" extensions:"x-nullable"`
}
type Window struct { Since Instant `json:"since"`; Until Instant `json:"until"` }
type HistoryFacts struct {
    SchemaInstalledOn *string  `json:"schema_installed_on" extensions:"x-nullable"` // YYYY-MM-DD
    RecordingEnabled  bool     `json:"recording_enabled"`
    RetentionDays     int      `json:"retention_days"`
    RetentionHorizon  *Instant `json:"retention_horizon" extensions:"x-nullable"`
}
type ListResponse struct {
    AsOf        Instant      `json:"as_of"`
    Window      Window       `json:"window"`
    Items       []ChangeItem `json:"items"`
    OlderCursor *string      `json:"older_cursor" extensions:"x-nullable"`
    NewerCursor *string      `json:"newer_cursor" extensions:"x-nullable"`
    History     HistoryFacts `json:"history"`
}
type UnitRef struct { ResourceType string `json:"resource_type"`; LocationType string `json:"location_type"`; Location string `json:"location"` }
type UnitCoverage struct {
    Unit               UnitRef  `json:"unit"`
    UnitKnown          bool     `json:"unit_known"`
    BaselineAt         *Instant `json:"baseline_at" extensions:"x-nullable"`
    BaselineRunID      *uint64  `json:"baseline_run_id" extensions:"x-nullable"`
    GapOpenSince       *Instant `json:"gap_open_since" extensions:"x-nullable"`
    PreviousGapEndedAt *Instant `json:"previous_gap_ended_at" extensions:"x-nullable"`
}
type TimelineAsset struct { AssetKey string `json:"asset_key"`; Name string `json:"name"`; Deleted bool `json:"deleted"` }
type TimelineResponse struct {
    AsOf               Instant       `json:"as_of"`
    Asset              TimelineAsset `json:"asset"`
    Items              []ChangeItem  `json:"items"`
    OlderCursor        *string       `json:"older_cursor" extensions:"x-nullable"`
    NewerCursor        *string       `json:"newer_cursor" extensions:"x-nullable"`
    History            HistoryFacts  `json:"history"`
    EarliestRetainedAt *Instant      `json:"earliest_retained_at" extensions:"x-nullable"`
    Coverage           *UnitCoverage `json:"coverage" extensions:"x-nullable"`
}
type ListQuery struct { // form tags = parameter names
    Since, Until, Provider string; AccountID uint64; Family, Kind, Source, Region, Field, Cursor, Direction string; Size int
}
type TimelineQuery struct { Cursor, Direction string; Size int }
```
- Produces (`history/params.go`):
```go
type Direction string
const (DirectionOlder Direction = "older"; DirectionNewer Direction = "newer")
type Cursor struct { ObservedAt time.Time; ID uint64 }
func EncodeCursor(c Cursor) string
func DecodeCursor(s string) (Cursor, error)          // malformed → error (service maps to 40002)
func ParseKinds(raw string) ([]string, error)          // "" → nil; dedup, canonical order
func ParseDirection(raw string) (Direction, error)     // "" → older
// ListFilter is the validated input; Window is set by NormalizeWindow inside the transaction.
type ListFilter struct {
    SinceRaw, UntilRaw *time.Time // parsed, UTC, µs-truncated
    Since, Until       time.Time
    Provider           string
    AccountID          uint64
    Family             string
    Kinds              []string
    Source             string
    Region             *string // "global" → ""
    Field              string
    Cursor             *Cursor
    Direction          Direction
    Size               int
}
func ParseListQuery(q ListQuery) (ListFilter, error)            // syntax and static rules; 40002 errors
func NormalizeWindow(f *ListFilter, asOf time.Time) error       // defaults and the three window rules; 40002
func ParseTimelineQuery(q TimelineQuery) (cursor *Cursor, dir Direction, size int, err error) // size default 20, max 100
```

- [ ] **Step 1: Write failing tests**
  - `unitspec_test.go`: `TestUnitForInvertsEveryDescriptor`. For every
    provider × resource type × descriptor, build sample values (region
    `r1-x`, zone `r1-x-a` for zone units). Assert that
    `UnitFor(p, d.Table, region, zone)` returns `ResourceType = rt`,
    `Validate(u) == nil` and `LocationPredicate(d, 1, u)` returns no
    error. Global tables give `LocationType "global"`, `Location "global"`
    and `Region ""`. GCP instance gives `LocationType "zone"` and
    `Location = zone`. Aliyun and AWS instances give the region unit.
    `TestUnitForRejects`: an unknown table, or a zone unit with an empty
    zone, returns `ErrInvalid`. `TestTableOf`: `("aws","subnet")` →
    `aws_subnets`, and `("gcp","firewall")` → `gcp_firewalls`.
  - `projection_test.go`: `TestFieldsMatchProjection`. For each family,
    `Fields(f)` equals the sorted keys of `Project(f, Raw{})`: instance
    `[addresses status]`, database `[engine_version publicly_accessible]`,
    vpc, subnet and firewall `nil`.
  - `params_test.go`:
    - `TestCursorRoundTrip`: covers micro precision and IDs up to MaxInt64.
      The encoding has no `=` and is URL-safe.
    - `TestDecodeCursorMalformed`: `""`, `"!!"`, base64 of `"abc"`, of
      `"1.0"` (zero id), of `"-1.5"` and of `"1.5.6"` are all errors.
    - `TestParseKinds`: `"updated,first_seen,updated"` →
      `[first_seen updated]`. `"account_deleted"` is accepted.
      `"deleted"`, `"updated,,first_seen"` and `","` are errors.
    - `TestParseListQueryRules`: provider `azure`, `account_id` > MaxInt64,
      family `bucket`, source `manual`, size 0 and size 101, `field`
      without `family`, `field=status&family=vpc` and
      `field=engine_version&family=instance` are each `40002`.
      `region=global` → `Region = &""`.
    - `TestNormalizeWindowDefaults` (as_of fixed): no bounds → `until = as_of`
      and `since = as_of − 7 d`. Only `until` → `since = until − 7 d`.
      Only `since` → `until = as_of`.
    - `TestNormalizeWindowRules`: `since == until`, `until − since = 31 d + 1 µs`,
      and `until = as_of + 5 min + 1 µs` are `40002`. Exactly 31 d and
      exactly `as_of + 5 min` are OK.
    - `TestNormalizeWindowOffsetAndNanos`: `2026-12-29T12:00:00.1234567+02:00`
      → `2026-12-29T10:00:00.123456Z` (Review Focus 2).
    - `TestInstantMarshalsSixDigits`: a value at `.1Z` marshals as
      `"….100000Z"`.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/unitspec ./internal/modules/assets/changes ./internal/modules/assets/history -run 'TestUnitFor|TestTableOf|TestFieldsMatch|TestCursor|TestDecodeCursor|TestParse|TestNormalizeWindow|TestInstant'` → FAIL.
- [ ] **Step 3: Implement.** `UnitFor` searches `descriptors` (sorted
  provider and resource type, as in `DescriptorByTable`) and derives the
  location from `matrix`. `changes.Fields` stays a pure function, so
  `imports_test.go` keeps passing unchanged.
- [ ] **Step 4: Run** the Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): history params, cursor and unit inverse`

### Task 2: Scoped change-list read and the read-rule gate (spec §Read rule implementation)

**Files:**
- Create: `query/history.go`, `history/repo.go`, `history/scope_dbtest_test.go`, `history/paging_dbtest_test.go`
- Modify: `scope/grants.go` (+ `ReadAccountPredicate`), `scope/grants_test.go`

**Interfaces:**
- Consumes: Task 1 `ListFilter`, `Cursor`, `Direction`, `changes.Fields`.
- Produces (`scope`): `func (g Grants) ReadAccountPredicate(col string) (string, []any)`.
  It matches accounts covered by any **read** grant, never action grants.
  It returns `TRUE` for `System()` or any all-accounts read grant, and
  `FALSE` for none.
- Produces (`query/history.go`):
```go
// PublicFamilies lists the public families in canonical order with their policy family.
var PublicFamilies = []string{"instance", "vpc", "subnet", "firewall", "database"}
// ScopedFamilyRelation is the family projection of one public family with the read rule
// applied inside it, columns qualified by alias p: Predicate(policy family) via PredicateCols
// on p.*, plus (p.deleted_at IS NULL OR WholeAccountReadPredicate("p.cloud_account_id")).
// provider "" means every provider source. ok is false when the predicate is FALSE (no SQL).
// Exposes columns id, provider, cloud_account_id, cloud_account_name, name, region, zone, deleted_at.
func ScopedFamilyRelation(g scope.Grants, family, provider string) (sql string, args []any, ok bool)
```
- Produces (`history/repo.go`), exported for PR 2 reuse:
```go
type Repo struct{ db *gorm.DB }
func NewRepo(db *gorm.DB) *Repo
// ReadTx: read-only REPEATABLE READ; SELECT clock_timestamp() first; SET LOCAL jit = off.
func (r *Repo) ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error
type ChangeRow struct { /* every assets_changes column the DTO needs + Name, AssetDeleted, CloudAccountName */ }
type ChangePage struct { Rows []ChangeRow; HasOlder, HasNewer bool }
func ListChangesTx(ctx context.Context, tx *gorm.DB, g scope.Grants, f ListFilter) (ChangePage, error)
```

- [ ] **Step 1: Write failing tests**
  - `grants_test.go`: `TestReadAccountPredicate` covers four cases: an
    action-only grant → `FALSE`, one-account read on 3 →
    `cloud_account_id IN (?)` with args `[3]`, an all-accounts read →
    `TRUE` and `System()` → `TRUE`.
  - `history/scope_dbtest_test.go` uses a seed built once over two AWS
    accounts A and B plus one GCP account. It has every family, two
    regions, tagged (`env=prod`) and untagged rows and name-glob matches,
    an Aliyun database with and without `tags_observed_at`, and
    soft-deleted assets carrying `missing_sweep` rows. It also has a
    soft-deleted account C with rows, and `updated` and `first_seen` rows
    on every family.
    - `TestChangeListEqualsDetailReadRule` is table-driven over the
      Phase 0 grant matrix: none, one account, all accounts, regional,
      name glob, tag exact, tag present, Aliyun database evidence, whole
      account, action-only, `System()`. For each shape, the set of
      returned change IDs, collected by paging `older` with size 7 over a
      31-day window, equals
      `{c | query.Find<Family>(g, c.asset_key, true) succeeds}`. The
      second set is computed through the real `query.Repo` per row.
    - `TestChangeListHidesDeletedAccount`: no change row of C is returned,
      including under `System()`.
    - `TestChangeListFollowsCurrentRowVisibility`: a tag-conditioned
      grant. Change the asset's tags after its change rows exist, and the
      rows appear and disappear with the current tags (spec acceptance
      "Tag condition changes after the change happened").
    - `TestChangeListZeroGrantsNoAssetQuery`: wrap the logger
      (`captureLogger` pattern from `tests/perf/rounds_perf_dbtest_test.go:209`).
      Zero grants produce no statement naming `assets_changes` or any
      `unitspec.Tables()` entry.
    - `TestChangeListSkipsOutOfScopeFamilies`: an instance-only grant
      issues SQL that names no `*_vpcs`, `*_subnets`, `*_vswitches`,
      `*_networks`, `*_firewalls`, `*_security_groups` or `*_databases`
      table.
    - `TestChangeListPlanAppliesScopeBeforeLimit`: for a one-account
      region + tag-exact instance grant, take
      `EXPLAIN (FORMAT JSON)` of the generated statement. Assert that
      every `Limit` node has, in its subtree, a node over an instance
      table whose `Filter` or `Index Cond` contains the region and tag
      condition.
    - `TestChangeListForeignAccountFilterEqualsAbsent` (Review Focus 3):
      `account_id = B` under a grant on A, `account_id = C` (deleted) and
      `account_id = 999999` each return equal empty pages.
    - `TestChangeListClientFiltersOnlyNarrow`: each of `provider`,
      `account_id`, `family`, `kind`, `source`, `region=global` (GCP
      networks) and `field=status` (instance, only `updated`) returns a
      subset of the unfiltered set, equal to the set filtered in Go.
  - `history/paging_dbtest_test.go`:
    - `TestChangeListTiedTimestampsBothDirections`: 3 accounts × 40 rows
      share one `observed_at`, plus 30 rows at distinct times. Walking
      `older` with size 7 to the end, then `newer` back from the last
      cursor, yields each ID exactly once in display order, the same in
      both walks. The first page has `NewerCursor == nil`, the last page
      has `OlderCursor == nil`, and every inner page has both cursors.
    - `TestChangeListNewerPageReversed`: a `newer` page from the page-3
      `newer_cursor` equals page 2 of the forward walk, item for item.
    - `TestChangeListCursorOfPrunedRowContinues` (Review Focus 1): delete
      the cursor's own row between requests. The next page equals the
      page the original cursor would have returned, with no duplicates.
    - `TestChangeListPruneBetweenPagesNeverDuplicates`: delete rows on
      later pages between requests. Pages only shorten, and the union of
      all pages has no duplicates.
    - `TestChangeListCursorOutsideWindowEmpty` (Review Focus 1): a cursor
      at `since − 1 s` → `Rows` empty and both flags false.
    - `TestChangeListInclusiveBounds` (Review Focus 2): rows at exactly
      `since` and exactly `until` are both returned.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/scope ./internal/modules/assets/history -run 'TestReadAccountPredicate|TestChangeList'` → FAIL.
- [ ] **Step 3: Implement** `ReadAccountPredicate` with `idPredicate`, and
  `ScopedFamilyRelation` with `projection`/`union` and `PredicateCols`
  using `scope.Columns{Account: "p.cloud_account_id", Region: "p.region", Name: "p.name", Tags: "p.tags", Provider: "p.provider", TagsObservedAt: "p.tags_observed_at"}`
  over `SELECT * FROM (<union>) p`.
  `ListChangesTx` follows the bound merge strategy:
  1. Take the candidate live accounts from `ReadAccountPredicate("a.id")`
     joined to `cloud_accounts a WHERE a.deleted_at IS NULL`.
  2. For each account, run a `LATERAL` subquery: `assets_changes c`
     filtered by `c.cloud_account_id = a.id`, the window, the cursor
     (`(c.observed_at, c.id) < (?, ?)` or `>`), `family`, `kind`,
     `source`, `region` and `field`. Join it with
     `JOIN (<ScopedFamilyRelation>) r ON r.cloud_account_id = c.cloud_account_id AND r.provider = c.provider AND r.id = c.asset_row_id AND c.family = '<F>'`
     for each in-scope family, `UNION ALL` across families, ordered by
     the seek direction, `LIMIT size + 1`.
  3. Outer `ORDER BY` and `LIMIT size + 1`.
  Then run the one boundary probe for the other direction (`LIMIT 1`,
  same scoping). The probe is skipped on a page without a cursor.
- [ ] **Step 4: Run** the Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped change-list read`

### Task 3: Timeline, facts and coverage reads (spec §API Asset timeline, `HistoryFacts`, `UnitCoverage`)

**Files:**
- Modify: `history/repo.go`
- Create: `history/coverage_dbtest_test.go`, `history/timeline_dbtest_test.go`

**Interfaces:**
- Consumes: Task 1 `unitspec.UnitFor`, `unitspec.TableOf`, Task 2
  `ReadTx`/`ChangeRow`/`ChangePage`, and
  `query.Repo.FindInstance|FindVPC|FindSubnet|FindFirewall|FindDatabase`.
- Produces (`history/repo.go`):
```go
type FactsConfig struct { RecordingEnabled bool; RetentionDays int }
func FactsTx(ctx context.Context, tx *gorm.DB, cfg FactsConfig, asOf time.Time) (HistoryFacts, error)
type AssetRef struct { Provider, Family, AssetKey, Name, Region, Zone string; ID, CloudAccountID uint64; Deleted bool }
// ResolveAssetTx resolves exactly as the family detail with include_deleted=true on tx;
// gorm.ErrRecordNotFound when hidden or absent; resource.ParseAssetKey error when invalid.
func ResolveAssetTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (AssetRef, error)
func TimelineTx(ctx context.Context, tx *gorm.DB, a AssetRef, cursor *Cursor, dir Direction, size int) (ChangePage, error)
func EarliestRetainedAtTx(ctx context.Context, tx *gorm.DB, a AssetRef) (*time.Time, error)
func UnitCoverageTx(ctx context.Context, tx *gorm.DB, a AssetRef) (UnitCoverage, error)
```

- [ ] **Step 1: Write failing dbtests**
  - `timeline_dbtest_test.go`:
    - `TestTimelineResolveEqualsDetail`: for every family and grant shape
      of the Task 2 matrix, `ResolveAssetTx` succeeds exactly when
      `query.Find<Family>(g, key, true)` does. This covers deleted assets
      (whole-account only) and the deleted account C (never).
    - `TestTimelineTiedAndBothDirections`: an asset with 45 rows, 20 of
      them at one `observed_at`. Paging size 20 in both directions is
      complete and duplicate-free.
    - `TestTimelineUsesAssetIndex`: `EXPLAIN` of the `TimelineTx`
      statement uses `idx_assets_changes_asset`.
    - `TestEarliestRetainedAt`: the oldest `observed_at` of this asset
      only (another asset with older rows is ignored). `nil` when the
      asset has no rows. It is independent of the unit row.
  - `coverage_dbtest_test.go`, through `Env.SeedUnit` and change rows:
    - `TestUnitCoverageMissingUnitRow`: `UnitKnown == false` and all facts
      nil. `Unit` is still `UnitFor`'s unit.
    - `TestUnitCoverageDisabledBeforeFirstWrite`: `baseline_at` nil and
      `gap_open_since` set.
    - `TestUnitCoverageResetWithEarlierEvents`: the baseline was reset
      after rows existed. `baseline_at` is the new value, and older rows
      are still listed by `TimelineTx`.
    - `TestUnitCoverageRecovery`: gap closed. `gap_open_since` is nil and
      `previous_gap_ended_at` is set.
    - `TestUnitCoverageOverlappingGaps`: both gap fields set, returned
      as-is.
    - `TestUnitCoverageGCPZoneAndGlobal`: a GCP instance reads the zone
      unit `instance/zone/<zone>`, and a GCP firewall reads
      `firewall/global/global`.
    - `TestFactsSchemaInstalledOn`: on a migrated DB the value is the
      date of the version-28 `tstamp`. After deleting that Goose row it is
      `nil`.
    - `TestFactsRetention`: with `RetentionDays: 180`, `RetentionHorizon`
      = `asOf − 180 d`. With `0` it is `nil`. `RecordingEnabled` is echoed.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/history -run 'TestTimeline|TestEarliest|TestUnitCoverage|TestFacts'` → FAIL.
- [ ] **Step 3: Implement.** `ResolveAssetTx` builds `query.NewRepo(tx)`
  and calls the family's `Find*` with `includeDeleted = true`; the
  nested transaction becomes a savepoint inside `ReadTx`. `UnitCoverageTx`
  calls `UnitFor(a.Provider, TableOf(a.Provider, a.Family), a.Region, a.Zone)`,
  then reads `assets_sync_units` by
  `(cloud_account_id, resource_type, location_type, location)`.
- [ ] **Step 4: Run** the Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): asset timeline, history facts and unit coverage reads`

### Task 4: History service, handler, wiring and Swagger

**Files:**
- Create: `history/service.go`, `history/handler.go`, `history/service_test.go`, `history/handler_test.go`, `module/history_wire_dbtest_test.go`
- Modify: `module/wire.go` (construct and mount; `SetPermissionLookup(cache.Get)`), `api/docs/*`, `docs/api/swagger.json` (generated)

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces:
```go
type CallerCodes struct { SyncRead, ResourceRead bool } // resolved once per request
type Service struct { /* repo *Repo; cfg FactsConfig */ }
func NewService(repo *Repo, cfg FactsConfig) *Service
func (s *Service) List(ctx context.Context, q ListQuery, codes CallerCodes) (*ListResponse, error)
func (s *Service) Timeline(ctx context.Context, family, key string, q TimelineQuery, codes CallerCodes) (*TimelineResponse, error)
// unitFactsReadable is the unit-facts test; PR 1 (legacy units only) = g.WholeAccountRead(accountID).
func unitFactsReadable(g scope.Grants, accountID uint64, u unitspec.Unit) bool
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)
func NewHandler(svc *Service) *Handler
func (h *Handler) SetPermissionLookup(lookup PermissionLookup)
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc)
// Routes: GET /changes; GET /{instances,vpcs,subnets,firewalls,databases}/:asset_key/changes
```
- Wiring: `history.NewService(history.NewRepo(in.DB), history.FactsConfig{RecordingEnabled: in.Config.ChangeRecordsEnabled, RetentionDays: in.Config.ChangeRetentionDays})`.
  `cmd/optimus/server.go` needs no change: `MountRoutes` already receives
  the permission cache.

- [ ] **Step 1: Write failing tests**
  - `service_test.go` (fake repo seam):
    - `TestListSyncFactsRequireBothCodesAndWholeAccount`: a `source=sync`
      row on a whole-account account gets `sync` set only with
      `CallerCodes{true, true}`. `{false, true}` → `null`. Under a regional
      grant on the same account → `null`. `scope_change` and
      `account_delete` rows → `null` always (m1).
    - `TestTimelineCoverageVisibility`: the same three cases for
      `coverage`. `earliest_retained_at` is present in all three.
    - `TestListResponseShape`: `changed_fields` is `[]` and never `null`.
      `before`/`after` are JSON `null` when NULL. No
      `triggered_by_user_id` and no `scope_revision` key appears in the
      marshalled item. `window` echoes the normalized bounds.
    - `TestListValidationBeforeWindow`: a malformed cursor, an unknown
      kind or `size=101` → `40002` without opening a transaction. A window
      longer than 31 d → `40002`.
  - `handler_test.go`:
    - `TestHandlerRoutesRequireResourceRead`: each of the 6 routes is
      `403` without `assets:resource:read`.
    - `TestHandlerResolvesCodesOncePerRequest`: the lookup is called
      exactly once per request. A lookup error gives `CallerCodes{}`, a
      warn log `assets.history.permission_lookup_failed` and status `200`.
    - `TestTimelineKeyParityWithDetail` (Review Focus 4), run against the
      real repo in a dbtest subtest:
      - numeric `42` resolves like `/instances/42`;
      - `aws:vpc:1` on `/instances/…/changes` → `40002`;
      - a hidden key and a missing key give byte-identical `40401` bodies;
      - `/vpcs/<hidden>/changes` is `40401`, not `43009`.
  - `module/history_wire_dbtest_test.go`:
    `TestWireMountsHistoryRoutes`. Through `module.Wire` plus
    `MountRoutes` with a real permission cache, `GET /assets/changes`
    returns `200` with `history.retention_days` from config (set 45), and
    every timeline route is mounted. No audit row is written.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/history -run 'TestList|TestTimeline|TestHandler'` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/history ./internal/modules/assets/module -run 'TestTimelineKeyParity|TestWireMountsHistory'` → FAIL.
- [ ] **Step 3: Implement.** Parse first, then `ReadTx`, then
  `NormalizeWindow`, then `ListChangesTx` and `FactsTx`, then build the
  DTO, encode the cursors from the boundary rows and attach `sync` per
  row. Add swag annotations for every query parameter, with the enums and
  limits above and the description of the read rule. Mount the routes in a
  nested `Group("", requirePermission(PermAssetsResourceRead))`.
- [ ] **Step 4: Run** the Step 2 commands, `make swag`, `make swagger-diff` (the only diff is the 6 new paths and the history definitions), then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): change list and asset timeline API`

### Task 5: Standalone subnet list and detail (spec §Subnet surface)

**Files:**
- Create: `subnet/dto.go`, `subnet/repo.go`, `subnet/service.go`, `subnet/handler.go`, `subnet/service_test.go`, `subnet/handler_test.go`, `subnet/scope_dbtest_test.go`
- Modify: `query/subnets.go` (+ `FindSubnetParent`), `module/wire.go`, generated Swagger

**Interfaces:**
- Produces (`query`):
```go
// FindSubnetParent returns the asset key of the subnet's parent VPC when that VPC is
// readable (network predicate) and live in the same account; ok=false otherwise
// (hidden, absent, not collected, or a GCP Shared VPC host network — one state).
func (r *Repo) FindSubnetParent(ctx context.Context, g scope.Grants, s Subnet) (key string, ok bool, err error)
```
- Produces (`subnet`):
```go
type Parent struct {
    AssetKey string `json:"asset_key,omitempty"`
    Status   string `json:"status,omitempty" enums:"unavailable"`
}
type Detail struct { vpc.SubnetSummary; Parent Parent `json:"parent"` } // embeds the existing subnet DTO
type ListQuery = vpc.ListQuery // provider, project_id, zone, account_id, region, tag trio, q, include_deleted, page, size
type ListResponse struct { Items []vpc.SubnetSummary `json:"items"`; Total int64 `json:"total"` }
func NewService(r *Repo) *Service
func (s *Service) List(ctx context.Context, q ListQuery) (*ListResponse, error)
func (s *Service) FindByKey(ctx context.Context, key string, includeDeleted bool) (*Detail, error) // 40401 when not found
// Routes: GET /subnets, GET /subnets/:asset_key
```
  Parent matching: AWS `aws_vpcs.vpc_id = subnet.vpc_id`, Aliyun
  `native_ref = network_ref`, and GCP `native_ref = network_ref`, always
  with `cloud_account_id` equal, `deleted_at IS NULL` and the network
  predicate.

- [ ] **Step 1: Write failing tests**
  - `scope_dbtest_test.go`:
    - `TestSubnetListIncludesOrphans`: one VPC with 3 matched subnets, 2
      subnets whose VPC is absent and 1 whose VPC is soft-deleted.
      Network-whole reader: `List.Total == 6`. Nested
      `/vpcs/:key/subnets` total == 3.
    - `TestSubnetListScopeAndIncludeDeleted`: the Task 2 grant matrix for
      `network`. `include_deleted` shows deleted subnets only to
      whole-account readers, and the totals equal the readable set.
    - `TestSubnetListTagFilters`: `tag_op=equals` works on the standalone
      list. The nested list still refuses `tag_key` with `40002`.
    - `TestSubnetParentStates`: readable live VPC in the same account →
      `{"asset_key":"aws:vpc:N"}`. Hidden VPC (a regional network grant
      excluding it), absent VPC, deleted VPC, a VPC of another account
      with the same native ID and a GCP subnet with a Shared VPC host ref
      each give `{"status":"unavailable"}`. The JSON for the five
      unavailable cases is byte-identical.
    - `TestSubnetDetailNotFoundParity`: hidden equals missing (`40401`,
      same body). A deleted subnet is visible to whole-account readers
      with `include_deleted=true` only.
  - `handler_test.go`: `TestSubnetRoutesRequireResourceRead` returns
    `403`. `TestSubnetDetailInvalidKey`: `aws:vpc:1` → `40002`.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/subnet ./internal/modules/assets/query -run 'TestSubnet'` → FAIL.
- [ ] **Step 3: Implement.** The service validates through
  `query.Filter.Validate()` (shared rules and tag operators). The detail
  reads in one read-only RR transaction (find, then parent probe). Mount
  it in `module.Wire` and `MountRoutes`, and add swag annotations.
- [ ] **Step 4: Run** the Step 2 command, `make swag`, `make swagger-diff`, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): standalone subnet list and detail`

### Task 6: Run focus on the sync-runs list (spec §UI Run links, N9)

**Files:**
- Modify: `sync/runs/dto.go` (`ListQuery.FocusRun *uint64 form:"focus_run"`, `ListFilter.FocusRun uint64` + `HasFocus bool`, `ListPage.Page int` + `Focused *bool`, `ListResponse` + `Page`/`Focused`), `sync/runs/repo.go` (`list`), `sync/runs/service.go`, `sync/runs/handler.go` (annotation), generated Swagger
- Create: `sync/runs/focus_dbtest_test.go`

**Interfaces:**
- Produces:
```go
type ListResponse struct {
    Items   []Summary `json:"items"`
    Total   int64     `json:"total"`
    AsOf    time.Time `json:"as_of"`
    Page    int       `json:"page"`                                       // the page actually returned
    Focused *bool     `json:"focused,omitempty" extensions:"x-nullable"`  // only when focus_run was sent
}
```
  Rule: in `list`, after the filtered count and inside the same
  transaction, if `HasFocus`, select `(started_at, id)` of the focus run
  from the filtered and scoped query. If the run is present, run
  `ahead = count(*) WHERE (started_at, id) > (s, i)` on the same query,
  set `Page = ahead/size + 1` and `Focused = true`. Otherwise set
  `Page = 1` and `Focused = false`. The requested `page` is ignored while
  focusing. `focus_run=0` → `40002`.

- [ ] **Step 1: Write failing dbtests** (`focus_dbtest_test.go`):
  - `TestFocusRunPageTwoChildOfRound`: one round head with 25 children
    (`round_id = head`, size 20). Focusing the 22nd row in display order
    gives `Page == 2`, `Focused == true`, and the run is in `Items`.
  - `TestFocusRunTiedStartedAt` (Review Focus 5): all 25 children share
    `started_at`. For every child, the returned page contains it.
  - `TestFocusRunPurged`: the run is deleted, so `Page == 1` and
    `Focused == false`.
  - `TestFocusRunAccessLoss`: the caller loses whole-account read.
    `Focused == false`, and the response is identical to the purged case
    for a reader of another whole account.
  - `TestFocusRunOtherRound`: the run belongs to another round →
    `Focused == false`, `Page == 1`.
  - `TestListWithoutFocusUnchanged`: no `focus_run` gives JSON without
    `focused`, and `page` echoes the request.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestFocusRun|TestListWithoutFocus'` → FAIL.
- [ ] **Step 3: Implement** the rule above and the `@Param focus_run` annotation.
- [ ] **Step 4: Run** the Step 2 command, `make swag`, `make swagger-diff`, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): focus a run on the sync-runs list`

### Task 7: Web Changes section, API client, allowlist and return path

**Files:**
- Create: `web/src/api/assets/history.ts`, `web/src/views/assets/changes/List.vue`, `web/src/views/assets/changes/url-state.ts`, `web/src/views/assets/changes/__tests__/List.test.ts`, `web/src/views/assets/changes/__tests__/url-state.test.ts`
- Modify: `web/src/types/assets.ts` (history types mirroring the Task 1 DTOs, plus `SubnetDetail` with `parent: { asset_key?: AssetKey; status?: 'unavailable' }` and `SubnetStandaloneListParams` = resource list and tag params), `web/src/views/assets/sections.ts` (append `{ key: 'changes', label: 'menu.assets.changes', permissions: ['assets:resource:read'] }` after `search`), `web/src/views/assets/Inventory.vue`, `web/src/views/assets/components/detail-back.ts`, `web/src/views/assets/components/AssetDetail.vue` (Back), `web/src/router/static-routes.test.ts`, `internal/infra/webui/webui.go` (`"changes"` in the inventory list), `internal/infra/webui/webui_test.go`, locales (keys used here)

**Interfaces:**
- Produces (TS):
```ts
export interface ChangeListParams { since?: string; until?: string; provider?: Provider; account_id?: number; family?: ChangeFamily; kind?: string; source?: ChangeSource; region?: string; field?: string; cursor?: string; direction?: 'older' | 'newer'; size?: number }
export function makeAssetsHistoryApi(client: AxiosInstance): {
  listChanges(params: ChangeListParams): Promise<ChangeListResponse>
  getTimeline(family: TimelineFamily, key: AssetKey | number, params?: { cursor?: string; direction?: 'older' | 'newer'; size?: number }): Promise<TimelineResponse>
  listSubnets(params?: SubnetStandaloneListParams): Promise<ListResponse<SubnetSummary>>
  getSubnet(key: AssetKey | number, params?: ResourceDetailParams): Promise<SubnetDetail>
}
export type TimelineFamily = 'instances' | 'vpcs' | 'subnets' | 'firewalls' | 'databases'
// url-state.ts
export const windowPresets = ['24h', '7d', '31d'] as const
export function readChangesQuery(query: LocationQuery): ChangeListParams    // invalid values dropped
export function writeFilters(current: LocationQuery, patch: Partial<ChangeListParams>): LocationQuery // drops cursor+direction
export function presetWindow(preset: typeof windowPresets[number], asOf: string): { since: string; until: string }
// detail-back.ts
export function detailReturnPath(state: unknown): string | undefined // honours only /assets/inventory/search and /assets/inventory/changes
```
- The Changes page provides the `assetsHistoryApi` the same way
  `assetsResourceApi` is provided today.

- [ ] **Step 1: Write failing tests**
  - `url-state.test.ts`:
    - `writeFilters` with any filter or window patch removes `cursor` and
      `direction`.
    - `presetWindow('7d', asOf)` returns absolute ISO bounds 7 days apart
      ending at `asOf`.
    - `readChangesQuery` drops `kind=account_deleted` and unknown kinds
      from the UI state.
  - `List.test.ts`, with a mocked API:
    - Reloading a URL with `since`, `until`, `cursor` and `direction=newer`
      requests exactly those values. The presets never re-resolve on
      reload.
    - Older and Newer write the returned `older_cursor`/`newer_cursor`
      and `direction` into the URL (push). Back restores the previous
      page request.
    - A filter change drops both cursor fields (replace).
    - A late response after a filter change is ignored (generation token).
    - The family options are only the scope summary's families
      (`network` → vpc and subnet).
    - The kind options never include `account_deleted`.
    - With `recording_enabled: false` the page shows "Recording is
      disabled". The HistoryFacts lines render (Task 8 component, stubbed
      here).
    - A deleted asset row shows "Deleted" and still links to its detail.
      The link records `assetsSearchFrom = fullPath`.
    - The run cell links to `/assets/sync/runs?round_id=990&focus_run=991`
      only when `sync` is non-null.
  - `AssetDetail.test.ts`: Back with state
    `assetsSearchFrom='/assets/inventory/changes?kind=updated'` returns
    there. With `'//evil/assets/inventory/changes'` it returns to the
    family list.
  - `static-routes.test.ts`: `/assets/inventory/changes` resolves to
    `assets.inventory.changes` with `permissionsAny ['assets:resource:read']`
    and `assetsSection 'changes'`. `/assets/inventory` still lands on
    `vpcs`.
  - `webui_test.go`: `/assets/inventory/changes` is a known page, while
    `/assets/inventory/changes/extra` is `404`.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets/changes src/views/assets/components/AssetDetail.test.ts src/router/static-routes.test.ts` (from `web/`) and `go test -race -count=1 ./internal/infra/webui` → FAIL.
- [ ] **Step 3: Implement.** The filter row has the window preset (24 h,
  7 d, 31 d, a custom range limited to 31 d), provider, account (the
  existing account options source), family, kinds (multi), source, region
  and field (enabled only with a family that has fields). The columns are
  Observed at, Kind, Asset, Family, Provider, Account, Region, Change
  (`ChangeDiff` from Task 8), Evidence/Source and Run. Paging uses the
  "Newer" and "Older" buttons. `Inventory.vue` renders
  `<Changes v-else-if="active === 'changes'" />`. `sectionFamilies` gets
  no entry for `changes`.
- [ ] **Step 4: Run** the Step 2 commands, then the per-task gate (web + backend) → PASS.
- [ ] **Step 5: Commit** `feat(web): inventory changes section`

### Task 8: History tab, facts panel and rendered diff (spec §UI History tab, M2)

**Files:**
- Create: `web/src/views/assets/components/HistoryFacts.vue`, `web/src/views/assets/components/ChangeDiff.vue`, `web/src/views/assets/components/AssetHistory.vue`, `web/src/views/assets/components/__tests__/History.test.ts`
- Modify: `web/src/views/assets/components/AssetDetail.vue` (tabs `details` | `history`, active tab in `?tab=history`, replace), `web/src/views/assets/changes/List.vue` (use `HistoryFacts`, `ChangeDiff`), `web/src/locales/en-US.json`, `web/src/locales/zh-CN.json`

**Interfaces:**
- Produces:
```ts
// HistoryFacts.vue props
{ history: HistoryFacts; coverage?: UnitCoverage | null; earliestRetainedAt?: string | null; mode: 'list' | 'timeline' }
// ChangeDiff.vue props
{ item: ChangeItem }
// AssetHistory.vue props (loads lazily on first activation; own generation token)
{ family: TimelineFamily; assetKey: AssetKey | number }
```
- **i18n keys and fixed en-US copy.** Spec text is verbatim. zh-CN gets
  equivalent translations under the same keys.
  - `menu.assets.changes`: "Changes".
  - `assets.changes.kind.{first_seen,updated,missing_sweep,reappeared,scope_removed,account_deleted}`,
    `assets.changes.evidence.{sweep,local_scope}`,
    `assets.changes.source.{sync,scope_change,account_delete}`,
    `assets.changes.field.{status,addresses,publicly_accessible,engine_version}`,
    `assets.changes.window.{24h,7d,31d,custom,too_long}`,
    `assets.changes.paging.{newer,older,load_older}`,
    `assets.changes.columns.*` and `assets.changes.deleted` = "Deleted".
  - `assets.changes.run_pruned` = "This run is not available".
  - `assets.changes.coverage` keys:

    | Key | en-US copy |
    |---|---|
    | `schema_installed` | "Change-record schema installed on {date} (database server time)" |
    | `schema_unknown` | "Change-record schema installation date unknown" |
    | `recording_note` | "Recording begins with eligible writes — sync publishes and account cascades — of a release containing it; see the release record for this environment's deployment date" |
    | `recording_disabled` | "Recording is disabled" |
    | `baseline` | "Coverage start: {time}" |
    | `baseline_pending` | "Coverage not yet established" |
    | `unit_unknown` | "No sync of this unit recorded yet" |
    | `gap_open` | "Open gap since {time}" |
    | `gap_ended` | "Previous gap ended {time}; entries before this may be incomplete" |
    | `retention` | "Retention horizon: {time} (rows older than this are pruned daily)" |
    | `retention_disabled` | "Retention disabled: rows are kept indefinitely" |
    | `oldest` | "Oldest retained entry: {time}" |
    | `hidden` | "Coverage details need sync history access" |
    | `caveat` | "Entries are at most complete between the later of the coverage start and the previous gap end, and the open gap start; earlier resets and gaps are not visible." |

  - `assets.changes.empty` keys:

    | Key | en-US copy |
    |---|---|
    | `since` | "No recorded changes since {time}" |
    | `no_baseline` | "Coverage not yet established for this unit" |
    | `hidden` | "No coverage details visible" |
    | `list` | "No recorded changes match these filters in this window" |

  - `assets.detail.tabs.{details,history}` and `assets.detail.sections.subnet`.
  - Times render in local 24-hour time through `utils/date-time.ts`.
    `{date}` renders as-is.

- [ ] **Step 1: Write failing tests** (`History.test.ts`, mounted once per
  locale, asserting the rendered **text**):
  - The facts panel shows each line for a full fact set:
    `schema_installed` with `2026-12-30`, `recording_note`, `retention`
    and `oldest`. In timeline mode, coverage adds `baseline`, `gap_open`,
    `gap_ended` and `caveat`.
  - `retention_days: 0` → `retention_disabled`, and no horizon line.
  - `schema_installed_on: null` → `schema_unknown`.
  - `coverage: null` → `hidden`, and the empty list then reads "No
    coverage details visible".
  - `unit_known: false` → `unit_unknown`. `baseline_at: null` with an
    empty list → "Coverage not yet established for this unit". With a
    baseline and an empty list → "No recorded changes since {time}". The
    text "no changes happened" never appears.
  - `ChangeDiff`:
    - `updated` status `running → stopped` renders the localized field
      label with both values.
    - `addresses` renders the before and after lists.
    - `publicly_accessible: null → true` renders "Unknown → Yes"
      (localized).
    - `first_seen` renders the after projection.
    - A lifecycle-only family renders the kind label only.
  - `AssetHistory`:
    - "Load older" appends the older page.
    - "Newer" requests `direction=newer` with `newer_cursor`.
    - A late response after the `assetKey` changes is ignored.
    - Activating the History tab writes `?tab=history` (replace), and
      reloading with it opens History.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets/components/__tests__/History.test.ts src/views/assets/components/AssetDetail.test.ts` → FAIL.
- [ ] **Step 3: Implement** the three components. `AssetDetail` maps
  `DetailFamily` to `TimelineFamily`.
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate (including `bun run i18n:check`) → PASS.
- [ ] **Step 5: Commit** `feat(web): asset history tab and coverage facts`

### Task 9: Web subnet detail, subnet links and run focus UI

**Files:**
- Modify: `web/src/views/assets/components/detail-fields.ts` (`DetailFamily` + `'subnet'`, subnet section with `network_ref`, `cidr_blocks`, `availability_zone`, native details), `web/src/views/assets/components/AssetDetail.vue` (subnet load via `getSubnet`, parent row linking to `/assets/vpcs/<key>` or `assets.subnet.parent_unavailable`, `listPathByFamily.subnet = '/assets/inventory/vpcs'`), `web/src/router/static-routes.ts` (`assets/subnets/:id` → `AssetDetail` family `subnet`), `web/src/views/assets/sections.ts` (`detailFamilies` + `'subnets'`), `web/src/hooks/useSectionNav.ts` (`assetDetail` regex + `subnets`, mapped to section `vpcs`), `web/src/views/assets/components/VPCSubnets.vue` (row links), `web/src/views/assets/search/List.vue` (subnet rows link to the detail and record the search location), `web/src/views/assets/sync-runs/Runs.vue` (`focus_run`), `internal/infra/webui/webui.go` (`subnets` → family `subnet`), `internal/infra/webui/webui_test.go`, locales (`assets.subnet.{detail,parent,parent_unavailable}`; en-US `parent_unavailable` = "Parent network unavailable")
- Test: `web/src/views/assets/components/AssetDetail.test.ts`, `web/src/views/assets/components/VPCSubnets.test.ts`, `web/src/views/assets/search/__tests__/List.test.ts`, `web/src/views/assets/sync-runs/__tests__/List.test.ts`, `web/src/router/static-routes.test.ts`

- [ ] **Step 1: Write failing tests**
  - `AssetDetail.test.ts`:
    - `/assets/subnets/aws:subnet:5` loads `getSubnet` with
      `include_deleted: true`.
    - `parent.asset_key` renders a link to `/assets/vpcs/aws:vpc:2`.
    - `parent.status: 'unavailable'` renders "Parent network unavailable"
      in en-US and its zh-CN text, with no link.
    - The History tab requests `getTimeline('subnets', …)`.
    - The Inventory tab stays highlighted on `vpcs`.
  - `VPCSubnets.test.ts` and search `List.test.ts`: subnet rows link to
    `assets.subnets.detail`. Search records `assetsSearchFrom`.
  - `sync-runs/__tests__/List.test.ts`:
    - `?round_id=990&focus_run=991` sends both parameters, then highlights
      and scrolls the row with `id 991` (`data-testid="focused-run"`).
      The table moves to the returned `page`.
    - `focused: false` shows "This run is not available" (both locales)
      on page 1.
    - Changing the round chip, any filter, the page or the size removes
      `focus_run` from the URL (replace).
  - `webui_test.go`:
    - `/assets/subnets/aws:subnet:5` and `/assets/subnets/5` are known
      pages.
    - `/assets/subnets/aws:vpc:5`, `/assets/subnets` and
      `/assets/subnets/5/x` are `404`.
- [ ] **Step 2: Run** the listed Vitest files and `go test -race -count=1 ./internal/infra/webui` → FAIL.
- [ ] **Step 3: Implement** the modifications listed above.
- [ ] **Step 4: Run** the Step 2 commands and the per-task gate (web + backend) → PASS.
- [ ] **Step 5: Commit** `feat(web): subnet detail and run focus`

### Task 10: PR 1 change-read measurements (spec §Performance budgets, PR 1 rows)

**Files:**
- Create: `tests/perf/history_perf_dbtest_test.go` (`//go:build dbtest`, skips unless `OPTIMUS_PERF=1`)
- Modify: `docs/architecture/inventory.md` (new "Phase 2 PR 1 measurements" table under Query measurements)

**Interfaces:**
- Consumes: `history.Repo.ReadTx`, `ListChangesTx`, `ResolveAssetTx`,
  `TimelineTx`, `EarliestRetainedAtTx` and `UnitCoverageTx`, plus the
  harness helpers `requirePerf`, `startDB`, `timeIt`, `explain`,
  `newReport` and `timingBudgetsEnforced`.

- [ ] **Step 1: Seed the history model (outside timing).**
  - 20 AWS accounts × 5 regions, with 50,000 live rows in each of the five
    AWS family tables.
  - 1,125,000 `assets_changes` rows over 180 days at 6,250 per day:
    1,000 instance `updated` (status), 250 instance `updated` (addresses),
    2,500 `first_seen` and 2,500 `missing_sweep` across the families.
    Every row references a real asset row of its account.
  - The assets of `missing_sweep` rows stay soft-deleted.
  - 1,000 `scope_removed` cascade exits on one account.
  - One instance has exactly 500 change rows.
  - Account A1/region R1 instances are tagged `env=prod`. The per-day
    totals stay the same, but the instance `updated` rows are spread so
    that at least 1,100 of them fall in A1/R1 within the last 31 days.
    This keeps the conditional deep page populated.
  - The seed uses `INSERT … SELECT generate_series`. Then run
    `VACUUM ANALYZE` and `CHECKPOINT`.
  - Assert before timing: the row counts by kind equal the model.
- [ ] **Step 2: `TestPerfHistoryChangeList`.** 30 iterations each, client
  time of `ReadTx` plus `ListChangesTx`, under three scopes: `System()`,
  an all-accounts unconditional grant, and a one-account conditional
  instance grant (region R1 + tag exact `env=prod`) combined with a
  one-account `network` grant. Before timing, assert that each case is
  populated: the first page has 50 items, page 20 has 50 items, and the
  newer page has 50 items. Cases and budgets (p95, instrumentation-free):

  | Case | Budget |
  |---|---|
  | 7-day window, first page, each scope | ≤ 300 ms |
  | 31-day `kind=missing_sweep`, page 20 (19 `older` hops), whole-account reader (all-accounts grant) | ≤ 500 ms |
  | 31-day `kind=updated`, page 20, conditional reader | ≤ 500 ms |
  | `direction=newer` from the page-20 cursor | ≤ 500 ms |

  Denial (zero grants) and empty cases are timed and reported separately.
  They never count as a positive case.
- [ ] **Step 3: `TestPerfHistoryTimeline`:**
  - First page (20) of the 500-row asset: ≤ 50 ms.
  - `UnitCoverageTx` + `EarliestRetainedAtTx` for a sync reader
    (whole-account) and a resource-only reader, where the latter calls
    only `EarliestRetainedAtTx` as the service does: ≤ 20 ms.
  - Assert 20 items and a non-nil earliest value before timing.
- [ ] **Step 4: Run** `OPTIMUS_PERF=1 go test -tags dbtest -count=1 -timeout 2h ./tests/perf/ -run 'TestPerfHistory' -v` (instrumentation-free; it decides the budgets) and the `-race` variant (report only).
  - Write the results and the `EXPLAIN (ANALYZE, BUFFERS)` plans to
    `OPTIMUS_PERF_OUT`.
  - The evidence must show both tests as `--- PASS`, not `--- SKIP`.
  - On a breach, change the SQL within the bound merge strategy and rerun
    Tasks 2–3 unchanged. Never relax a budget. If the breach persists,
    **stop and report to the operator**.
- [ ] **Step 5: Record** the p50/p95 per case and scope, the environment
  (PostgreSQL 17-alpine defaults, 4 CPU / 6 GiB Colima, warm buffers, 30
  iterations, p50 = 16th and p95 = 29th sample) and the plan notes in
  `docs/architecture/inventory.md`.
- [ ] **Step 6: Run** the per-task gate → PASS.
- [ ] **Step 7: Commit** `test(assets): phase 2 PR 1 change-read measurements`

### Task 11: Docs and final gates

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/workspace-tabs.md`, `docs/testing/inventory.md`, `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md` (row 2: "PR 1 merged" status note only if the roadmap tracks PR status; otherwise unchanged)
- **Do not delete** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`. It stays until PR 8 merges. This plan is deleted only when its PR is folded, as the operator instructs.

- [ ] **Step 1: Architecture** (`docs/architecture/inventory.md`):
  - In "Change records", replace "Change records are write-only in 1B" with
    a **Reads** subsection: the routes, the read rule as implemented, the
    merge strategy, the keyset and window rules, the `sync`/`coverage`
    gating (unit-facts test = whole-account read for legacy units),
    `HistoryFacts` semantics, the timeline `40401` ruling and "no audit
    rows".
  - Rewrite the "Phase 2 read rule (documented now, implemented in Phase
    2)" bullet in the present tense.
  - Under Permissions, state that `assets:resource:read` covers every
    inventory family, change history and the subnet surface, while data
    policies decide the families.
  - Under Data scope, add read paths for the standalone subnet list and
    detail (parent state), the change list and the timeline, and add
    `focus_run` to Sync runs.
  - Add a Decisions entry for D5 (no total, bounded frozen window,
    bidirectional keyset) and one for D10 (coverage facts labelled by
    proof).
- [ ] **Step 2: Workspace state** (`docs/workspace-tabs.md`):
  - Changes section: URL state, frozen window, cursors, Back and the
    return path. Search subnets now link to the detail.
  - The subnet detail URL `/assets/subnets/:id`, which keeps Inventory ›
    VPCs highlighted.
  - The History tab's `?tab=history`.
  - Sync Runs `focus_run`, and the actions that drop it.
- [ ] **Step 3: Manual checklist** (`docs/testing/inventory.md`, new
  "History reads" items, each with an expected outcome). One item per
  §Acceptance criteria row that PR 1 owns:
  - region-limited reader;
  - whole-account reader with run links focused on the right page and
    coverage;
  - deleted account;
  - a tag change after the change happened;
  - kill switch off;
  - fresh install date wording;
  - subnet parent states.
  These items are recorded separately from CI evidence.
- [ ] **Step 4: Final gates**, all must PASS:
  - `make swag && make swagger-diff` (committed output current);
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int` and
    `make test-release` (41 tables, head 28, unchanged);
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run i18n:check`,
    `bun run test` and `bun run build`;
  - the scope gate;
  - `git status` clean except committed work.
- [ ] **Step 5: Commit** `docs(assets): phase 2 PR 1 history reads`
- [ ] Out of plan scope, recorded separately in an acceptance record: Dev
  acceptance against real providers with the Step 3 checklist. Fixture and
  CI evidence never substitute for it.
