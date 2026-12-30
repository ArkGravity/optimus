# Assets Phase 2 PR 1 (History reads) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the 1B change records readable under the Phase 2 read rule.
This PR ships:

- the change list API and the Inventory › Changes section;
- a per-asset timeline, shown in a History tab on every detail page;
- coverage facts;
- a standalone subnet list and detail;
- run focus on Sync Runs.

The PR also carries its own measurements and docs. It has no migration.

**Architecture:** A new package `internal/modules/assets/history` (`dto.go`
→ `repo.go` → `service.go` → `handler.go`) reads `assets_changes`. It joins
them to a **scoped family projection** exported by `query`. Scope is applied
inside the derived projection, with qualified columns, using the
include-deleted rule of the family detail.

Every exported read takes `scope.Grants` as a required argument:

- The timeline is **one scoped operation**. It resolves the key, reads the
  page, its probe and the oldest entry, and reads coverage only when that is
  allowed. The resolved identity stays private to that operation.
- Each request runs in one read-only `REPEATABLE READ` transaction.
  `as_of = clock_timestamp()` is captured first and `SET LOCAL jit = off` is
  set. The `*Tx` repository methods take that transaction and `as_of`, so
  PR 2 can reuse them.

Smaller changes in this PR:

- `changes` keeps its no-import rule and gains only a pure field-name
  accessor.
- `unitspec` gains `TableOf` and `UnitFor`.
- A new `subnet` module serves `/assets/subnets[/:asset_key]`.
- `sync/runs` gains `focus_run`.
- The web side adds the Changes section, the History tab, a subnet detail
  page and run focus. The shared pieces are built first (see the task
  order).

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, swag. Vue 3, Ant Design
Vue, Vitest, Bun.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`,
approved at `41e68ff`. "Spec §X" refers to its sections. This plan covers
**PR 1 only**:

- §PR 1 design;
- the PR 1 parts of §Scope rules, §Permissions, menus and i18n,
  §Performance budgets, §Rollout, §Test strategy, §Acceptance criteria and
  §Constraints kept.

The format model is
`113bccf:docs/superpowers/plans/2026-12-26-assets-phase-1b-pr2.md`.

**Review.** Revised after the Codex review `tmp/specs/codex-p2-pr1-plan-review.md`
(I1–I10, M1–M4 adopted as written).

**Branching.** Work continues on `feature/assets-phase-2-pr1`, based on
`41e68ff`. This plan is already committed there. No task commits it again.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

**Scope gate (must pass in every task; it includes untracked files).** PR 1
adds no migration, no permission code, no seed and no menu change. Schema
head stays `00028` (41 tables including Goose). `codes.go`,
`make dump-perms` and `make perm-check` are unchanged. Inventory sections
are header tabs, not seed menus, so
`web/src/test/fixtures/menu-contract.json` is unchanged. Both commands below
must succeed with no output:

```bash
P='migrations internal/infra/permissions docs/permissions.md internal/seed web/src/test/fixtures/menu-contract.json'
git diff --exit-code 41e68ff -- $P && test -z "$(git status --porcelain -- $P)"
```

**Routes and errors.**

- Every new route lives under `/api/v1/assets`, behind `scope.Middleware`,
  in a nested `Group("", requirePermission(permissions.PermAssetsResourceRead))`.
- Responses use the envelope. No route writes audit rows.
- Validation failures return HTTP 400 with `apperr.CodeValidation`
  (`40002`, `common.validation`). Not found is `apperr.CodeNotFound`
  (`40401`, `common.not_found`). There are no new error codes.

**Read rule (spec §Read rule implementation).** A change row is readable
exactly when `query.Find<Family>(g, key, includeDeleted=true)` succeeds for
`key = provider:family:asset_row_id`. That requires:

- a live account join;
- `Grants.Predicate(policyFamily)` on the **current** asset row (`network`
  covers `vpc` and `subnet`);
- soft-deleted assets only under `WholeAccountReadPredicate`.

Families whose predicate is `FALSE` run no SQL branch. Zero grants, or grants
that leave no branch, run no data statement at all. That includes
`cloud_accounts` and `assets_sync_units`; only the clock, `SET LOCAL` and the
Goose read remain. Client filters only narrow results. Deleted accounts are
hidden for everyone, `System()` included.

**Presence-aware parameters.** `ListQuery` and `TimelineQuery` bind every
field as `*string`, and the parse functions convert them:

- An absent parameter takes its default.
- An explicit `account_id=0`, `size=0`, a negative or overflowing number, or
  a malformed value is `40002`. It is never treated as absent.
- The same applies to `focus_run`, which binds as `*string` in `sync/runs`.

**Change list parameters (spec table):**

- `since` and `until` are RFC 3339 values. They are normalized to UTC and
  truncated to microseconds.
- Defaults (ruling #1, corrected):
  - a missing `until` is always `as_of`;
  - a missing `since` is the effective `until − 7 days`.
- The window is valid only when `since < until`, `until − since ≤ 31 days`
  and `until ≤ as_of + 5 min`. Anything else is `40002`.
- `provider` is one of `aws|aliyun|gcp`.
- `account_id` is between 1 and MaxInt64.
- `family` is one of `instance|vpc|subnet|firewall|database`.
- `kind` is a comma list of
  `first_seen,updated,missing_sweep,reappeared,scope_removed,account_deleted`.
  Duplicates are removed and the list is put in canonical order. Unknown or
  empty elements are `40002`. Omitting `kind` means no filter.
- `source` is one of `sync|scope_change|account_delete`. `account_deleted`
  and `account_delete` are API-only and never match.
- `region` must match exactly. `region=global` matches `''`.
- `cursor` is unpadded base64url of `"<unix micros>.<id>"`. The micros must
  lie between 0001-01-01 and 9999-12-31 UTC, and the id between 1 and
  MaxInt64.
- `direction` is `older` (the default) or `newer`.
- `size` is between 1 and 100. The default is 50 for the list and 20 for
  the timeline.

**Rulings.**

- `field` requires `family`. It must be one of `changes.Fields(family)` and
  matches only `kind = 'updated' AND changed_fields @> ARRAY[field]`.
- The window is inclusive at both ends. Seeks on the `(observed_at, id)`
  tuple are strict.
- A cursor outside `[since, until]` returns an empty page with null cursors.
- A pruned cursor tuple inside the window is still a valid seek point.

**Keyset and merge (spec §Bidirectional keyset, merge strategy).**

- Display order is `observed_at DESC, id DESC`.
- `older` seeks `< cursor` in descending order. `newer` seeks `> cursor` in
  ascending order and then reverses the rows. Both fetch `LIMIT size + 1`.
- `older_cursor` is the last displayed tuple, set only when an older row
  exists. `newer_cursor` is the first displayed tuple, set only when a newer
  row exists inside the window.
- On a page with a cursor, one fully scoped and fully filtered `LIMIT 1`
  probe decides the direction that was not sought. The first page, which
  has no cursor, is `older`, and its `newer_cursor` is null.
- Candidate accounts are the live accounts that any **read** grant covers,
  intersected with `account_id`.
- `provider`, `account_id`, `family` and every other client filter apply
  **before** the per-account limits. The page and the probe share one
  filtered relation: per account, a `LATERAL` keyset over
  `idx_assets_changes_account` joined to the scoped branches, `LIMIT size + 1`,
  then merged on `(observed_at, id)` and cut to `size + 1`.

**`ChangeItem` fields.**

- `name`, `asset_deleted` and `cloud_account_name` come from the current
  projection row. The other fields come from the change row.
- `sync` is set only when all three hold:
  - `source = 'sync'`;
  - the caller holds both `assets:sync:read` and `assets:resource:read`,
    resolved once per request;
  - one single grant passes the **unit-facts test** for the row's account.
    In PR 1 that test is `g.WholeAccountRead(accountID)`.
- `triggered_by_user_id` and `scope_revision` are never returned.

**`HistoryFacts`.**

- `schema_installed_on` is the `YYYY-MM-DD` date of the newest `is_applied`
  row in `goose_db_version` with `version_id = 28`, taken without timezone
  conversion. It is null when no such row exists.
- `recording_enabled` comes from `config.Assets.ChangeRecordsEnabled`.
- `retention_days` comes from `config.Assets.ChangeRetentionDays`.
- `retention_horizon` is `as_of − retention_days`, or null when the value
  is 0.
- All instants are UTC with six fractional digits.

**Timeline.**

- Routes are `GET /assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/changes`.
- Keys (ruling #10, corrected):
  - A malformed or wrong-family key is `40002`, preserved from
    `resource.ParseAssetKey` and `query`'s typed validation errors.
  - Canonical keys and positive numeric AWS keys are accepted.
  - A valid hidden key and a valid missing key return identical `40401`
    envelopes on all five timelines, including VPC. The VPC detail keeps
    `43009`.
- `earliest_retained_at` is always returned for a resolved asset.
- `coverage` is read only for callers holding both codes who pass the
  unit-facts test. Otherwise it is null, and no `assets_sync_units` query
  runs.

**Units.** `unitspec.UnitFor(provider, table, region, zone)` inverts the
descriptor map. Regional units carry the canonical empty zone. A missing
mapping is an error. A known unit without a database row gives
`unit_known: false` and null facts.

**Run focus.**

- Request `GET /assets/sync-runs?focus_run=<id>`, under the caller's scope,
  the filters and `started_at DESC, id DESC`.
- The server counts the rows ahead of the run and returns its page with
  `focused: true`, all inside the list's read transaction.
- A run that is purged, out of scope, filtered out or in another round gives
  page 1 with `focused: false`. This includes callers who take the
  no-whole-account early return.
- `ListResponse` gains `page`, always present, and `focused`, present only
  when `focus_run` is requested.
- Without `focus_run`, `page` echoes the validated requested page on both
  paths, including the early return. Page 1 and `focused: false` replace
  it only for an unavailable requested focus.
- `round_id=0` semantics are unchanged.
- The UI drops `focus_run` on a round, filter, page or size change.

**Subnet surface (ruling #13, corrected).**

- `GET /assets/subnets` uses the shared `query.Filter`: provider, account,
  project, region, zone, `q`, the tag trio and `include_deleted`. It
  includes orphaned subnets. The nested `/vpcs/:asset_key/subnets` is
  unchanged.
- `GET /assets/subnets/:asset_key` returns the subnet plus `parent`:
  - `{"asset_key": "…"}` only when the subnet has a non-empty reference and
    the parent is a **live**, network-readable VPC with the same provider and
    live account, matched by its full identity: AWS `vpc_id` and region,
    Aliyun `native_ref = network_ref` and region, GCP exact global
    `native_ref = network_ref`;
  - otherwise `{"status": "unavailable"}`. This single representation
    covers hidden, absent, not collected, deleted, wrong region and Shared
    VPC host parents.

**Web.**

- The section key is `changes` (`/assets/inventory/changes`,
  `assets:resource:read`), appended after `search`. `vpcs` stays the
  default section.
- The webui allowlist gains `/assets/inventory/changes` and
  `/assets/subnets/<key>`.
- Every filter, the window, `cursor` and `direction` live in the URL.
- On the first current response, missing or non-canonical bounds are
  **replaced** by the server's echoed strings, so the first window is frozen
  too.
- Filter, window and size changes drop both cursor fields.
- One generation token per view.
- The detail Back link honours only `/assets/inventory/search` and
  `/assets/inventory/changes`, under the history-state key
  `assetsSearchFrom`.
- The UI never offers `account_deleted`.
- Timeline paging **replaces** the visible page.

**i18n.** zh-CN and en-US keys must match (`bun run i18n:check`). Tests
assert the rendered text in both locales.

**Environment.** Before running dbtests, `colima status`, `docker info` and
`kubectl cluster-info` must all succeed. Then run
`export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.

**Per-task gate.**

- Backend: `make test`, `go vet -tags dbtest ./...`, the full
  `make test-int`, and `GOTOOLCHAIN=go1.25.0 make lint` when the local Go
  is newer than 1.25. The scope gate must also pass.
- Web tasks also run, from `web/`: `bun run lint`, `bun run typecheck`,
  `bun run i18n:check` and `bun run test`.
- Route or DTO tasks run `make swag`, `make swagger-diff` and the task's
  generated-schema assertion.
- Focused runs use
  `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache go test -tags dbtest -race -count=1 <pkg> -run <re>`.

**Test files.**

- Database tests live in `//go:build dbtest` files. Files without the tag
  must build and run under `make test`.
- dbtests build their worlds through `assetstest` (extended in Task 2) on
  **one** database per world. They never use private `sync` hooks.

**Conventions.** Commit only with operator authorization. Code comments are
in English.

## Review Focus

1. **Stale or hand-edited URLs.** Two cases:
   - A cursor whose row was pruned between requests keeps paging from its
     tuple, with no duplicates and no error.
   - A cursor outside the window returns an empty page with null cursors,
     not `40002`.
   Tests in Task 2: `TestChangeListCursorOfPrunedRowContinues` and
   `TestChangeListCursorOutsideWindowEmpty`.
2. **Offsets and sub-microsecond input.**
   `since=2026-12-29T12:00:00.1234567+02:00` normalizes to UTC microseconds,
   the echo equals the normalized value, and a row at exactly that instant
   is included. Tests: `TestNormalizeWindowOffsetAndNanos` (Task 1) and
   `TestChangeListInclusiveBounds` (Task 2). The web side keeps the echoed
   string verbatim (Task 9).
3. **`account_id` of an unreadable, deleted or nonexistent account.** The
   result is the same empty page, never `403` or `404`, and the cursor
   flags are the same. Test: `TestChangeListForeignAccountFilterEqualsAbsent`
   (Task 2).
4. **Legacy numeric and cross-family keys on the timeline.**
   - `/instances/42/changes` resolves like `/instances/42`.
   - `aws:vpc:1` on `/instances/…/changes` is `40002`.
   - A hidden key and a missing key return identical `40401` bodies on all
     five routes.
   Test: `TestTimelineKeyParityWithDetail` (Task 4, dbtest).
5. **Runs with identical `started_at`.** The focus position uses the `id`
   tiebreak, so every run in a tie of the head plus 25 children lands on the
   page that contains it. Test: `TestFocusRunTiedStartedAt` (Task 6).

---

### Task 1: History foundations (pure): DTOs, presence-aware params, cursor, window, kinds, `TableOf`/`UnitFor`, `changes.Fields`

**Files:**
- Create: `history/dto.go`, `history/params.go`, `history/params_test.go`
- Modify: `unitspec/descriptors.go`, `unitspec/unitspec_test.go`, `changes/projection.go`, `changes/projection_test.go`

**Interfaces:**
- Produces (`unitspec`):
```go
func TableOf(provider, family string) (table string, ok bool)
// UnitFor inverts the descriptor map. Global tables → location "global", region ""; GCP
// instance → zone unit (Zone = Location = zone); regional units → Zone "" (canonical).
func UnitFor(provider, table, region, zone string) (Unit, error) // ErrInvalid outside the matrix
```
  Callers unpack the mapping first:
  `table, ok := TableOf(p, f); if !ok { … }; u, err := UnitFor(p, table, region, zone)`.
- Produces (`changes`): `func Fields(family string) []string`. It returns
  the sorted Projection v1 field names, or `nil` for lifecycle-only
  families.
- Produces (`history/dto.go`). JSON names are exact. `Instant` carries
  `swaggertype:"string" format:"date-time"` on every field that uses it, and
  `schema_installed_on` carries `swaggertype:"string" format:"date"`.
```go
type Instant time.Time // MarshalJSON: UTC "2006-01-02T15:04:05.000000Z"
type SyncRef struct { Trigger string `json:"trigger" enums:"cron,manual"`; RunID uint64 `json:"run_id"`; RoundID uint64 `json:"round_id"` }
type ChangeItem struct {
    ID uint64 `json:"id"`; AssetKey string `json:"asset_key"`; Provider string `json:"provider"`; Family string `json:"family"`
    NativeID string `json:"native_id"`; Name string `json:"name"`; CloudAccountID uint64 `json:"cloud_account_id"`
    CloudAccountName string `json:"cloud_account_name"`; Region string `json:"region"`
    Kind string `json:"kind"`; Evidence string `json:"evidence"`; Source string `json:"source"`
    ChangedFields []string `json:"changed_fields"` // never null
    Before json.RawMessage `json:"before" swaggertype:"object" extensions:"x-nullable"`
    After  json.RawMessage `json:"after" swaggertype:"object" extensions:"x-nullable"`
    ProjectionVersion int16 `json:"projection_version"`
    ObservedAt Instant `json:"observed_at"`; PreviousObservedAt *Instant `json:"previous_observed_at" extensions:"x-nullable"`
    AssetDeletedAt *Instant `json:"asset_deleted_at" extensions:"x-nullable"`; AssetDeleted bool `json:"asset_deleted"`
    Sync *SyncRef `json:"sync" extensions:"x-nullable"`
}
type Window struct { Since Instant `json:"since"`; Until Instant `json:"until"` }
type HistoryFacts struct {
    SchemaInstalledOn *string `json:"schema_installed_on" extensions:"x-nullable"`
    RecordingEnabled bool `json:"recording_enabled"`; RetentionDays int `json:"retention_days"`
    RetentionHorizon *Instant `json:"retention_horizon" extensions:"x-nullable"`
}
type ListResponse struct {
    AsOf Instant `json:"as_of"`; Window Window `json:"window"`; Items []ChangeItem `json:"items"`
    OlderCursor *string `json:"older_cursor" extensions:"x-nullable"`; NewerCursor *string `json:"newer_cursor" extensions:"x-nullable"`
    History HistoryFacts `json:"history"`
}
type UnitRef struct { ResourceType string `json:"resource_type"`; LocationType string `json:"location_type"`; Location string `json:"location"` }
type UnitCoverage struct {
    Unit UnitRef `json:"unit"`; UnitKnown bool `json:"unit_known"`
    BaselineAt *Instant `json:"baseline_at" extensions:"x-nullable"`; BaselineRunID *uint64 `json:"baseline_run_id" extensions:"x-nullable"`
    GapOpenSince *Instant `json:"gap_open_since" extensions:"x-nullable"`; PreviousGapEndedAt *Instant `json:"previous_gap_ended_at" extensions:"x-nullable"`
}
type TimelineAsset struct { AssetKey string `json:"asset_key"`; Name string `json:"name"`; Deleted bool `json:"deleted"` }
type TimelineResponse struct {
    AsOf Instant `json:"as_of"`; Asset TimelineAsset `json:"asset"`; Items []ChangeItem `json:"items"`
    OlderCursor *string `json:"older_cursor" extensions:"x-nullable"`; NewerCursor *string `json:"newer_cursor" extensions:"x-nullable"`
    History HistoryFacts `json:"history"`; EarliestRetainedAt *Instant `json:"earliest_retained_at" extensions:"x-nullable"`
    Coverage *UnitCoverage `json:"coverage" extensions:"x-nullable"`
}
// Presence-aware: every field *string, form tag = parameter name.
type ListQuery struct { Since, Until, Provider, AccountID, Family, Kind, Source, Region, Field, Cursor, Direction, Size *string }
type TimelineQuery struct { Cursor, Direction, Size *string }
```
- Produces (`history/params.go`):
```go
type Direction string
const (DirectionOlder Direction = "older"; DirectionNewer Direction = "newer")
type Cursor struct { ObservedAt time.Time; ID uint64 }
func EncodeCursor(c Cursor) string
func DecodeCursor(s string) (Cursor, error)
func ParseKinds(raw string) ([]string, error) // dedup, canonical order; empty element → error
type ListFilter struct {
    SinceRaw, UntilRaw *time.Time // explicit bounds, UTC µs
    Since, Until       time.Time  // effective, set by NormalizeWindow
    Provider, Family, Source, Field string
    AccountID uint64; Kinds []string; Region *string // "global" → ""
    Cursor *Cursor; Direction Direction; Size int
}
func ParseListQuery(q ListQuery) (ListFilter, error)       // 40002 apperr on every violation
func NormalizeWindow(f *ListFilter, asOf time.Time) error  // defaults (ruling #1) + three rules
type TimelineParams struct { Cursor *Cursor; Direction Direction; Size int }
func ParseTimelineQuery(q TimelineQuery) (TimelineParams, error) // size default 20, 1..100
```

- [ ] **Step 1: Write failing tests**
  - `unitspec_test.go`:
    - `TestUnitForInvertsEveryDescriptor`: for every provider, resource
      type and descriptor, including AWS/Aliyun `vpc` and `subnet` under
      `network`, their `firewall` under `security_group`, GCP regional
      `subnet` and GCP zone `instance`, use region `r1-x` and the
      **non-empty** zone `r1-x-a` on regional rows as well. Then
      `TableOf(p, d.Family)` equals `(d.Table, true)`, and `UnitFor`
      returns `ResourceType = rt`. `Validate(u)` returns nil and
      `LocationPredicate(d, 1, u)` returns no error. Regional units have
      `Zone == ""`. Global units have `Location "global"` and `Region ""`.
    - `TestUnitForRejects`: an unknown table, or a zone table with an empty
      zone, is `ErrInvalid`.
    - `TestTableOfUnknown`: `("aws","route_table")` returns `ok == false`.
  - `projection_test.go`: `TestFieldsMatchProjection`. For each family,
    `Fields(f)` equals the sorted keys of `Project(f, Raw{})`:
    - instance: `[addresses status]`
    - database: `[engine_version publicly_accessible]`
    - vpc, subnet, firewall: `nil`
  - `params_test.go`:
    - `TestCursorRoundTrip`: microsecond precision, ID up to MaxInt64,
      URL-safe output with no `=`. The pre-epoch tuple `"-1.5"`
      (`1969-12-31T23:59:59.999999Z`, id 5) is valid and round-trips, and
      so does the first microsecond of year 1 (`"-62135596800000000.5"`).
    - `TestDecodeCursorMalformed`: rejects `""`, `"!!"`, padded input, and
      base64 of `"abc"`, `"1.0"`, `"1.-5"`, `"1.5.6"`,
      `"1.9223372036854775808"` (MaxInt64+1), `"-62135596800000001.5"`
      (one microsecond before year 1) and micros beyond 9999-12-31.
    - `TestParseKinds`: `"updated,first_seen,updated"` gives
      `[first_seen updated]`. `"account_deleted"` is accepted. `"deleted"`,
      `"updated,,first_seen"` and `","` are errors.
    - `TestParseListQueryPresence`: absent `size` gives 50. `size` values
      `"1"` and `"100"` are OK. `size` values `"0"`, `"101"`, `"-1"` and
      `"x"` are `40002`. Absent `account_id` gives 0 (no filter).
      `account_id` values `"0"`, `"-3"`, `"9223372036854775808"` and
      `"x"` are `40002`, and `"9223372036854775807"` is OK. An invalid
      `direction` is `40002`.
    - `TestParseListQueryRules`: each of these is `40002`: provider
      `azure`, family `bucket`, source `manual`, `field` without `family`,
      `field=status&family=vpc`, `field=engine_version&family=instance`.
      `region=global` gives `Region = &""`.
    - `TestParseTimelineQuery`: absent `size` gives 20. `size` values `0`
      and `101` are `40002`. Cursor errors are `40002`.
    - `TestNormalizeWindowDefaults`: with no bounds, `until = as_of` and
      `since = as_of − 7 d`. With only `until`, `since = until − 7 d`. With
      only `since`, `until = as_of`.
    - `TestNormalizeWindowRules`: `since == until` is `40002`. A span of
      exactly 31 d is OK and 31 d + 1 µs is `40002`. `until = as_of + 5 min`
      is OK and `as_of + 5 min + 1 µs` is `40002`.
    - `TestNormalizeWindowOffsetAndNanos`:
      `2026-12-29T12:00:00.1234567+02:00` gives
      `2026-12-29T10:00:00.123456Z`.
    - `TestInstantMarshalsSixDigits`: `.1Z` marshals as `"….100000Z"`.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/unitspec ./internal/modules/assets/changes ./internal/modules/assets/history` → FAIL.
- [ ] **Step 3: Implement.** `UnitFor` searches `descriptors` (sorted, as
  `DescriptorByTable` does) and reads the location type from `matrix`.
  `changes.Fields` is pure, so `imports_test.go` passes unchanged.
- [ ] **Step 4: Run** the Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): history params, cursor and unit inverse`

### Task 2: Scoped change-list read, shared fixture and the read-rule gate

**Files:**
- Create: `query/history.go`, `history/repo.go`, `history/fixture_dbtest_test.go`, `history/scope_dbtest_test.go`, `history/paging_dbtest_test.go`
- Modify: `scope/grants.go` (+ `ReadAccountPredicate`), `scope/grants_test.go`, `assetstest/assetstest.go` (+ `AddAccount`, `SeedFor`, `InsertChange`), `assetstest/assetstest_dbtest_test.go`

**Interfaces:**
- Produces (`scope`):
  `func (g Grants) ReadAccountPredicate(col string) (string, []any)`.
  It covers read grants only, never action grants. `System()` or any
  all-accounts read gives `TRUE`. No read grant gives `FALSE`.
- Produces (`assetstest`). Each call works on the Env's single database:
```go
func (e *Env) AddAccount(t *testing.T, provider string, regions ...string) *models.CloudAccount // own key, same DB
func (e *Env) SeedFor(t *testing.T, accountID uint64, rows ...Row) []Row                        // Seed for another account
// InsertChange writes one valid 00028 row; it fails the test on a CHECK violation, never silently fixes.
func (e *Env) InsertChange(t *testing.T, c models.AssetsChange) models.AssetsChange
```
- Produces (`query/history.go`):
```go
var PublicFamilies = []string{"instance", "vpc", "subnet", "firewall", "database"}
// ScopedFamilyRelation: family projection with the read rule inside, columns qualified by p
// (PredicateCols on p.*, plus p.deleted_at IS NULL OR WholeAccountReadPredicate("p.cloud_account_id")).
// provider "" = every provider source; ok=false when the predicate is FALSE (no SQL).
// Columns: id, provider, cloud_account_id, cloud_account_name, name, region, zone, deleted_at.
func ScopedFamilyRelation(g scope.Grants, family, provider string) (sql string, args []any, ok bool)
```
- Produces (`history/repo.go`), the exported read contract for PR 2.
  Every method requires grants and works on the transaction and `as_of`
  passed in.
```go
type Repo struct{ db *gorm.DB }
func NewRepo(db *gorm.DB) *Repo
// ReadTx: read-only REPEATABLE READ; first statement SELECT clock_timestamp(); then SET LOCAL jit = off.
func (r *Repo) ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error
type ChangeRow struct { /* assets_changes columns used by the DTO + Name, AssetDeleted, CloudAccountName */ }
type ChangePage struct { Rows []ChangeRow; HasOlder, HasNewer bool }
func (r *Repo) ListChangesTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, f ListFilter) (ChangePage, error)
```

- [ ] **Step 1: The shared world (`fixture_dbtest_test.go`)**
  - Build function: `func buildWorld(t *testing.T) *world`, on one
    `assetstest.NewEnv("aws", "eu-west-1", "us-east-1")` database.
  - Accounts added with `AddAccount`:
    - AWS account B;
    - an Aliyun account;
    - a GCP account;
    - AWS account C, soft-deleted after seeding.
  - Asset rows come from `Seed`/`SeedFor` and cover:
    - every family, in two regions;
    - tagged (`env=prod`) and untagged rows;
    - names that match and miss the glob `web-*`;
    - an Aliyun database with `tags_observed_at` and one without;
    - soft-deleted assets;
    - **colliding local IDs**: the same row ID in `aws_vpcs` and
      `aws_subnets`, and across providers.
  - Change rows come from `InsertChange` in real 00028 shapes:
    - VPC, subnet and firewall rows are lifecycle only (`first_seen`,
      `missing_sweep`, `reappeared`);
    - `updated` rows exist only for instance and database, with non-empty
      `changed_fields`;
    - `scope_removed` rows use `source=scope_change`,
      `evidence=local_scope` and `asset_deleted_at` set;
    - `account_deleted` rows exist on C;
    - `sync` rows carry a run and a round.
  - Timing layout:
    - more than `size+1` hidden rows before and after allowed rows;
    - one `observed_at` shared by 40 rows across 3 accounts;
    - a boundary whose neighbours are all hidden or filtered out.
  - Expose `world.keyOf(c) = resource.AssetKey{Provider: c.Provider, Family: c.Family, ID: c.AssetRowID}.String()`.
  - Oracle `func oracle(t, w, g, f ListFilter, asOf) []uint64`:
    - load every change row in plain SQL;
    - keep a row when `query.Find<Family>(g, keyOf(c), true)` succeeds;
    - apply the window and the client filters in Go;
    - sort by `observed_at DESC, id DESC`.
    It shares no code with `ListChangesTx`.
- [ ] **Step 2: Write failing tests**
  - `grants_test.go`, `TestReadAccountPredicate`:
    - action-only gives `FALSE`;
    - a one-account read on 3 gives `cloud_account_id IN (?)` with `[3]`;
    - all-accounts gives `TRUE`;
    - `System()` gives `TRUE`.
  - `assetstest_dbtest_test.go`: `TestAddAccountSameDB`, and
    `TestInsertChangeRejectsInvalidShape`: an `updated` row with an empty
    `changed_fields` array (`'{}'`) fails on `ck_assets_changes_updated`.
    The helper does not repair it.
  - `scope_dbtest_test.go`:
    - `TestChangeListEqualsOracle` runs over the grant matrix: none, one
      account, all accounts, regional, name glob, tag exact, tag present,
      Aliyun database evidence, whole account, action-only, irrelevant
      family, split grants that together cover all families on A (not
      whole), mixed whole A plus partial B, and `System()`. Each shape runs
      in two directions:
      - walk `older` at size 7 over 31 days, compare exact IDs and the
        `HasOlder`/`HasNewer` flags of each page against slices of the
        oracle;
      - walk back with `newer` (see the paging tests) and compare the same
        way.
    - `TestChangeListHidesDeletedAccount`: no row of C appears, under
      `System()` too.
    - `TestChangeListFollowsCurrentRowVisibility`: under a tag grant, rows
      appear and disappear with the current tags.
    - `TestChangeListDenialRunsNoDataStatement`: wrap the logger
      (`captureLogger` pattern, `tests/perf/rounds_perf_dbtest_test.go:209`).
      For zero grants, action-only and an irrelevant family (a database
      grant with `family=vpc`), no statement names `assets_changes`,
      `cloud_accounts`, `assets_sync_units` or any `unitspec.Tables()`
      entry.
    - `TestChangeListSkipsOutOfScopeFamilies`: under an instance-only
      grant, no statement names a network, firewall or database table.
    - `TestChangeListPlanScopesEveryBranch`: for a one-account
      region + tag-exact instance grant together with a one-account
      network grant, run `EXPLAIN (FORMAT JSON)` on the page statement and
      on the probe statement. Walk each tree. For every `Limit` node, each
      asset-table scan beneath it must lie under a node at or below that
      `Limit` whose `Filter`, `Index Cond`, `Join Filter` or `Hash Cond`
      carries that branch's scope condition: region and tag for
      instances, the account ID for network.
    - `TestChangeListForeignAccountFilterEqualsAbsent` (Review Focus 3):
      a grant on A with `account_id` set to B, to C, or to 999999 gives
      equal empty pages with equal flags.
    - `TestChangeListAccountAndProviderNarrow`: a reader of A and B with
      `account_id=A` sees only A rows, including the cursor flags across a
      boundary where B rows are adjacent. `provider=gcp` sees only GCP
      rows.
    - `TestChangeListFilterControls`: each case has a positive control
      that returns rows and a negative control that returns none:
      `kind` with several values; `field=status` (only `updated`
      instances); `region=global` (GCP networks and firewalls);
      `source=scope_change`; `kind=account_deleted` and
      `source=account_delete` (always empty, because C is deleted); and
      `family=subnet` (rows that share a colliding VPC ID never leak).
  - `paging_dbtest_test.go`. All of these tests compare against the oracle.
    - `TestChangeListPageSequenceBothDirections`: 150 readable rows at
      size 7 give 22 pages, and the last page has 3 rows.
      - The forward walk takes pages 1 to 22 using `older`.
      - The return walk starts from page 22 and follows each page's first
        tuple with `newer` until it reaches page 1.
      - Reversing the order of the returned pages must give the forward
        pages. Rows stay descending inside each page, and the lookahead row
        is discarded before reversing.
      - Page 1 has `HasNewer == false`, page 22 has `HasOlder == false`, and
        every inner page has both flags set.
    - `TestChangeListCursorOfPrunedRowContinues` (Review Focus 1): delete
      the cursor's row, then continue in both directions. The result is
      the oracle sequence for the remaining rows, with no duplicates.
    - `TestChangeListPruneBetweenPagesNeverDuplicates`: rows are pruned
      ahead of and behind the walk while it runs. Pages only get shorter
      and the union of all pages has no duplicates.
    - `TestChangeListCursorOutsideWindowEmpty` (Review Focus 1): a cursor
      at `since − 1 s` returns no rows and both flags false.
    - `TestChangeListInclusiveBounds` (Review Focus 2): rows at exactly
      `since` and exactly `until` are both returned.
- [ ] **Step 3: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/scope ./internal/modules/assets/assetstest ./internal/modules/assets/history -run 'TestReadAccountPredicate|TestAddAccount|TestInsertChange|TestChangeList'` → FAIL.
- [ ] **Step 4: Implement the SQL** (scope helpers first, then the read,
  each with its own focused run):
  1. `ReadAccountPredicate` uses `idPredicate`.
  2. `ScopedFamilyRelation` wraps `SELECT * FROM (<union of one provider or all>) p WHERE <PredicateCols(p.*)> AND (p.deleted_at IS NULL OR <whole on p.cloud_account_id>)`.
  3. `ListChangesTx` collects the surviving branches, keeping only those
     that pass both the `family` and `provider` filters. If no branch
     survives, or the candidate account predicate is `FALSE`, it returns
     an empty page without any statement.
  4. Build one filtered relation per account: candidate accounts are
     `cloud_accounts a WHERE a.deleted_at IS NULL AND <ReadAccountPredicate(a.id)> [AND a.id = ?]`.
     Each account gets a `LATERAL` subquery over `assets_changes c`
     (`c.cloud_account_id = a.id`, provider, window, kinds, source, region,
     field, cursor seek), joined to each surviving branch on
     `r.cloud_account_id = c.cloud_account_id AND r.provider = c.provider AND r.id = c.asset_row_id AND c.family = '<F>'`.
     The branches are combined with `UNION ALL`, ordered in the seek
     direction and limited to `size + 1`.
  5. The outer query orders and limits again.
  6. The probe reuses the same relation with the opposite seek and
     `LIMIT 1`.
- [ ] **Step 5: Run** the Step 3 command, then the per-task gate → PASS.
- [ ] **Step 6: Commit** `feat(assets): scoped change-list read`

### Task 3: Scoped timeline operation, facts, coverage and the snapshot gate

**Files:**
- Modify: `history/repo.go`
- Create: `history/timeline_dbtest_test.go`, `history/coverage_dbtest_test.go`, `history/snapshot_dbtest_test.go`

**Interfaces:**
- Consumes: the Task 1 `TableOf`, `UnitFor` and `TimelineParams`. The
  Task 2 `ReadTx`, `ChangeRow`, `ChangePage` and world fixture.
  `query.Repo.FindInstance|FindVPC|FindSubnet|FindFirewall|FindDatabase`.
- Produces:
```go
type CallerCodes struct { SyncRead, ResourceRead bool }
// unitFactsReadable: both codes and one single grant passing the unit-facts test for the
// account (PR 1, legacy units: g.WholeAccountRead(accountID)). Shared by sync metadata and coverage.
func unitFactsReadable(g scope.Grants, codes CallerCodes, accountID uint64, u unitspec.Unit) bool
type FactsConfig struct { RecordingEnabled bool; RetentionDays int }
func (r *Repo) FactsTx(ctx context.Context, tx *gorm.DB, cfg FactsConfig, asOf time.Time) (HistoryFacts, error) // no asset grant: configuration only
type TimelinePage struct {
    Asset TimelineAsset; Rows []ChangeRow; HasOlder, HasNewer bool
    EarliestRetainedAt *time.Time; Coverage *UnitCoverage // nil unless unitFactsReadable
}
// TimelineTx resolves family/key exactly as the detail with include_deleted=true on tx, then reads
// page, probe, oldest entry and (conditionally) coverage, every statement bound to the resolved
// account, provider, family and row ID. The resolved identity never leaves this method.
// Errors: typed 40002 apperr for malformed/wrong-family keys; gorm.ErrRecordNotFound for hidden/absent.
func (r *Repo) TimelineTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, family, key string, p TimelineParams) (TimelinePage, error)
// AssetFactsTx is the same scoped resolution followed by only the oldest entry and coverage (perf seam, Task 12).
func (r *Repo) AssetFactsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, family, key string) (*time.Time, *UnitCoverage, error)
```

- [ ] **Step 1: Write failing dbtests**
  - `timeline_dbtest_test.go`, on the Task 2 world:
    - `TestTimelineResolveEqualsDetail`: for every family and every grant
      shape in the matrix, `TimelineTx` succeeds exactly when
      `query.Find<Family>(g, key, true)` does. Malformed and wrong-family
      keys return the typed `40002`. Numeric and canonical AWS keys both
      resolve.
    - `TestTimelineDenialRunsNoUnitQuery`: for zero grants, action-only and
      an irrelevant family, no data statement runs after resolution fails.
      A readable asset under a regional grant returns an exact
      `EarliestRetainedAt`, `Coverage == nil`, and no statement that names
      `assets_sync_units`. The same asset under whole-account read plus
      both codes does query the unit.
    - `TestTimelinePageSequenceBothDirections`: an asset with 45 rows, 20
      of them sharing one `observed_at`, paged at size 20. Check it with
      the reversed-page-sequence method from Task 2, against a per-asset
      oracle. Probes are bound to the asset: rows of a colliding-ID
      neighbour (same row ID, other family or provider) never appear and
      never set a flag.
    - `TestEarliestRetainedAtOwnAssetOnly`: an older row of another asset
      is ignored. The value is `nil` when the asset has no rows, and it
      does not depend on the unit row.
    - `TestTimelineCurrentNamesHistoricalEvents`: rename the asset and the
      account. `Asset.Name` and each row's name follow the current values.
      `native_id`, `region` and `observed_at` keep their stored values.
  - `coverage_dbtest_test.go`. Unit rows come from `SeedUnit`;
    `change_baseline_run_id` is set separately with a raw `UPDATE`. Each
    test asserts every field, null fields included.
    - `TestUnitCoverageMissingUnitRow`: `UnitKnown == false`, all facts
      nil, and `Unit` equal to `UnitFor`'s unit.
    - `TestCoverageRecordingOffBeforeAnyDisabledWrite`:
      `FactsConfig{RecordingEnabled: false}`, so `recording_enabled` is
      false. There is no gap: `GapOpenSince == nil`.
    - `TestCoverageGapAfterFirstDisabledWrite`: the gap start is set to an
      exact instant. Re-enabling, before recovery, keeps the same
      `GapOpenSince`.
    - `TestUnitCoverageResetWithEarlierEvents`: after a reset,
      `BaselineAt` holds the new value and `BaselineRunID` the seeded ID.
      Rows from before the reset are still returned by `TimelineTx`.
    - `TestUnitCoverageRecovery`: `GapOpenSince == nil`, and
      `PreviousGapEndedAt` is exact.
    - `TestUnitCoverageOverlappingGaps`: both gap fields are returned
      exactly as stored.
    - `TestUnitCoverageGCPZoneAndGlobal`: a GCP instance reports the unit
      `instance/zone/<zone>`. A GCP firewall reports
      `firewall/global/global`.
    - `TestFactsSchemaInstalledOn`: the date of `tstamp` for Goose version
      28. It is `nil` after that row is deleted.
    - `TestFactsRetention`: 180 days gives exactly `asOf − 180 d`. 0 gives
      `nil`. `RecordingEnabled` is echoed back.
  - `snapshot_dbtest_test.go`, `TestReadTxSnapshotAndClock`. Inside
    `ReadTx`:
    - `current_setting('transaction_isolation')` is `repeatable read`,
      `transaction_read_only` is `on`, and `jit` is `off`;
    - the first logged statement is the clock;
    - after the first `ListChangesTx`, a second session commits a pruned
      row and a tag change that hides an asset. Then `ListChangesTx`, its
      probe, `TimelineTx` and `FactsTx` return the same results as before
      the commit, and `as_of` is unchanged.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/history -run 'TestTimeline|TestEarliest|TestUnitCoverage|TestCoverage|TestFacts|TestReadTxSnapshot'` → FAIL.
- [ ] **Step 3: Implement.** Resolution runs `query.NewRepo(tx).Find<Family>(…, true)`;
  the nested transaction becomes a savepoint. Coverage reads
  `assets_sync_units` by `(cloud_account_id, resource_type, location_type, location)`.
- [ ] **Step 4: Run** the Step 2 command, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped asset timeline, facts and coverage`

### Task 4: History service, handler, wiring and Swagger

**Files:**
- Create: `history/service.go`, `history/handler.go`, `history/service_test.go`, `history/handler_test.go` (no build tag), `history/routes_dbtest_test.go`, `module/history_wire_dbtest_test.go` (`//go:build dbtest`)
- Modify: `module/wire.go`, `api/docs/*`, `docs/api/swagger.json` (generated)
- Create: `api/docs/history_schema_test.go` (extended by Tasks 5 and 6)

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces:
```go
// reader is the injectable seam; *Repo implements it.
type reader interface {
    ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error
    ListChangesTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, f ListFilter) (ChangePage, error)
    TimelineTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, family, key string, p TimelineParams) (TimelinePage, error)
    FactsTx(ctx context.Context, tx *gorm.DB, cfg FactsConfig, asOf time.Time) (HistoryFacts, error)
}
func NewService(r reader, cfg FactsConfig) *Service
// g is read once from scope.FromContext(ctx) per call and passed to every read.
func (s *Service) List(ctx context.Context, q ListQuery, codes CallerCodes) (*ListResponse, error)
func (s *Service) Timeline(ctx context.Context, family, key string, q TimelineQuery, codes CallerCodes) (*TimelineResponse, error)
// Pure mapping (unit-testable): item conversion with the sync gate, cursors from boundary rows.
func toItems(rows []ChangeRow, g scope.Grants, codes CallerCodes) []ChangeItem
func pageCursors(p ChangePage) (older, newer *string)
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)
func NewHandler(svc *Service) *Handler
func (h *Handler) SetPermissionLookup(lookup PermissionLookup)
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc)
```
- Wiring: `history.NewService(history.NewRepo(in.DB), history.FactsConfig{RecordingEnabled: in.Config.ChangeRecordsEnabled, RetentionDays: in.Config.ChangeRetentionDays})`.
  `MountRoutes` calls `SetPermissionLookup(cache.Get)`.
  `cmd/optimus/server.go` stays unchanged.

- [ ] **Step 1: Write failing tests**
  - `service_test.go` (fake `reader`):
    - `TestToItemsSyncGate`: a `sync` row on a whole-account account keeps
      `sync` only with both codes. It is `null` with `{false, true}` or
      under a regional grant. `scope_change` and `account_delete` rows
      always get `null`.
    - `TestPageCursorsExactTuples`: the encoded `older_cursor` is the last
      displayed `(observed_at, id)` and `newer_cursor` is the first one,
      set only by their flags.
    - `TestListResponseShape`: `changed_fields` is `[]`, never `null`.
      `before` and `after` are JSON `null`. The keys
      `triggered_by_user_id` and `scope_revision` are absent. `window`
      echoes the normalized bounds.
    - `TestServiceValidationBeforeTransaction`: a malformed cursor, an
      unknown kind, `size=101` or `account_id=0` returns `40002`, and the
      fake records no `ReadTx` call.
    - `TestServiceWindowValidatedAtAsOf`: a span of 31 d + 1 µs returns
      `40002`.
  - `handler_test.go`: `TestHandlerOptionalLookup`. A failed lookup logs
    `assets.history.permission_lookup_failed` at warn level, passes
    `CallerCodes{}` and returns `200`. The lookup runs once per request.
  - `routes_dbtest_test.go` is in the external package `history_test`,
    because it imports the composition module. It uses the real
    `module.Wire` and `MountRoutes` with a real `rbac.PermissionCache` and
    the JWT and active-user chain, on the Task 2 world.
    - `TestRoutesParameterPresence`:
      - on the list and on a timeline, an omitted `size` returns 50 or 20
        items, `size=0` is `400` with `40002`, `size=100` is OK and
        `size=101` is `40002`;
      - on the list only, an omitted `account_id` means no filter, and
        `account_id=0` is `400` with `40002`. Timelines accept only
        `cursor`, `direction` and `size`.
    - `TestRoutesPreEpochCursorEmpty`: the cursor `"-1.5"`, encoded, is
      outside the window. It returns `200` with empty `items` and both
      cursors `null`.
    - `TestRoutesRequireResourceRead`: the list and all five timelines
      return `403` without `assets:resource:read`, and no history
      statement runs.
    - `TestRoutesScopeAndCodes`: the list and each timeline are checked
      for allowed and hidden rows under whole-account A and under a
      partial grant on B. Each runs with resource read alone and with
      sync plus resource read. Assert:
      - `sync` and `coverage` are present exactly in the whole-account
        case with both codes;
      - fields that may be null (`sync`, `coverage`, `previous_observed_at`)
        appear as JSON `null`;
      - no audit row is written.
    - The optional-lookup failure case lives in the module test below, not
      here.
    - `TestTimelineKeyParityWithDetail` (Review Focus 4), per family:
      - numeric and canonical keys resolve like the detail;
      - a wrong-family key and a malformed key return `400` with `40002`;
      - hidden and missing keys return byte-identical `40401` envelopes,
        and `/vpcs/<hidden>/changes` returns `40401`.
  - `module/history_wire_dbtest_test.go` is in `package module`.
    - `TestWireHistoryConfig`: with `change_retention_days=45`,
      `history.retention_days` is 45. With
      `change_records_enabled=false`, `recording_enabled` is false.
    - `TestWireHistoryFailedLookupSuppressesFacts`: after mounting,
      replace only the history handler's lookup with one that fails. The
      mandatory middleware keeps the real cache. On populated data with
      sync rows and a known unit, the response is `200` and `sync` and
      `coverage` are `null`. The failing lookup's call count is asserted
      separately from the middleware's.
- [ ] **Step 2: Run** `go test -race -count=1 ./internal/modules/assets/history` and `go test -tags dbtest -race -count=1 ./internal/modules/assets/history ./internal/modules/assets/module -run 'TestRoutes|TestTimelineKeyParity|TestWireHistory'` → FAIL.
- [ ] **Step 3: Implement.** The service flow:
  1. Parse the request.
  2. Open `ReadTx`.
  3. Run `NormalizeWindow`.
  4. Call `ListChangesTx` (or `TimelineTx`), then `FactsTx`.
  5. Map the result. Error mapping: a `40002` apperr passes through,
     `gorm.ErrRecordNotFound` becomes `40401`, and anything else becomes
     `10002`.

  Swagger: write `@Param` annotations for every parameter, with its enums
  and limits, and describe the read rule in the description.
- [ ] **Step 4: Run** the Step 2 commands, `make swag` and
  `make swagger-diff`. Then add `TestSwaggerHistorySchema` in
  `api/docs/history_schema_test.go` (package `docs`, reading
  `../../docs/api/swagger.json`). It asserts:
  - the six history paths and their parameters (`size` `maximum: 100`,
    `direction` enum);
  - each instant is `type: string, format: date-time`;
  - `schema_installed_on` is `format: date`;
  - the nullable properties carry `x-nullable`;
  - the history responses have no `total`.
  Then run the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): change list and asset timeline API`

### Task 5: Standalone subnet list and detail (spec §Subnet surface)

**Files:**
- Create: `subnet/dto.go`, `subnet/repo.go`, `subnet/service.go`, `subnet/handler.go`, `subnet/service_test.go`, `subnet/scope_dbtest_test.go`, `subnet/routes_dbtest_test.go`
- Modify: `query/subnets.go` (+ `FindSubnetParent`), `vpc/repo.go` (export `SubnetFromProjection`, unchanged behaviour), `vpc/tag_status_test.go`, `module/wire.go`, generated Swagger, the Task 4 schema test (+ two subnet paths)

**Interfaces:**
- Produces (`query`):
```go
// FindSubnetParent: the live, network-readable parent VPC of s by full identity — non-empty ref,
// same provider and live account; AWS vpc_id + region, Aliyun native_ref + region, GCP exact global
// native_ref — applied for deleted subnets too. ok=false for every other case (one state).
func (r *Repo) FindSubnetParent(ctx context.Context, g scope.Grants, s Subnet) (key string, ok bool, err error)
```
- Produces (`vpc`): `func SubnetFromProjection(row query.Subnet) SubnetSummary`,
  the existing private mapper exported so that identity trimming and tag
  evidence are reused.
- Produces (`subnet`):
```go
type Parent struct { AssetKey string `json:"asset_key,omitempty"`; Status string `json:"status,omitempty" enums:"unavailable"` }
type Detail struct { vpc.SubnetSummary; Parent Parent `json:"parent"` }
type ListResponse struct { Items []vpc.SubnetSummary `json:"items"`; Total int64 `json:"total"` }
func NewService(r *Repo) *Service
func (s *Service) List(ctx context.Context, q vpc.ListQuery) (*ListResponse, error)
func (s *Service) FindByKey(ctx context.Context, key string, includeDeleted bool) (*Detail, error) // 40002 malformed, 40401 hidden/missing
// Routes: GET /subnets, GET /subnets/:asset_key
```

- [ ] **Step 1: Write failing tests**
  - `scope_dbtest_test.go`:
    - `TestSubnetListIncludesOrphans`: a network-whole reader sees one VPC
      with 3 matched subnets, plus 2 subnets with an absent VPC and 1 with
      a deleted VPC. `List.Total == 6`, and the nested list total is 3.
    - `TestSubnetListScope`: run the Task 2 matrix for `network`. Totals
      equal the readable set. `include_deleted` reveals deleted rows only
      to whole readers. Zero grants run no SQL. A `project_id` filter
      matches only accounts with detail access, and `project_id` is
      redacted otherwise.
    - `TestSubnetListTagFilters`: `tag_op=equals` works here. The nested
      list still rejects `tag_key` with `40002`.
    - `TestSubnetParentStates`: a live readable VPC with the same identity
      gives `{"asset_key":"aws:vpc:N"}`. A GCP subnet whose ref equals a
      readable global network's exact `native_ref` gives that network's
      key. Each of these returns a `parent` object byte-equal to the
      others, `{"status":"unavailable"}`:
      - a VPC with the same `vpc_id` in **another region**;
      - an empty reference;
      - an absent VPC;
      - a deleted VPC, for a live subnet and for a deleted one read by a
        whole reader;
      - another account's VPC with the same native ID;
      - a GCP Shared VPC host ref.
    - `TestSubnetDetailNotFoundParity`: a denied source subnet and a
      missing one return the same `40401` body. `aws:vpc:1` returns
      `40002`.
  - `routes_dbtest_test.go` (external package `subnet_test`),
    `TestSubnetRoutes`: the real mounted routes return `403` without
    resource read, and allowed and hidden rows behave as above through
    HTTP. A subnet on an account without a network grant is itself hidden,
    so it returns `40401`.
  - `query` dbtest `TestFindSubnetParentNoNetworkGrant`: called directly
    with a subnet row and grants lacking `network` on the parent's account,
    the parent helper returns `ok == false` and no error.
  - `vpc/tag_status_test.go` uses the exported mapper and keeps its
    current assertions.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/subnet ./internal/modules/assets/query ./internal/modules/assets/vpc -run 'TestSubnet|TestTagEvidence'` → FAIL.
- [ ] **Step 3: Implement.** Validation goes through `query.Filter.Validate()`.
  The detail does its find and the parent probe in one read-only `RR`
  transaction. Wire the module and add swag annotations.
- [ ] **Step 4: Run** the Step 2 command, `make swag`, `make swagger-diff` and the schema test, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): standalone subnet list and detail`

### Task 6: Run focus on the sync-runs list (spec §UI Run links, N9)

**Files:**
- Modify: `sync/runs/dto.go`, `sync/runs/repo.go` (`List` early return and `list`), `sync/runs/service.go` (`validateListQuery`, response mapping), `sync/runs/handler.go` (annotation), generated Swagger, the Task 4 schema test (`focus_run`, `page`, `focused`)
- Create: `sync/runs/focus_dbtest_test.go` (external package `runs_test`, so it can use `assetstest`, which imports `runs`), plus cases in `sync/runs/service_test.go`

**Interfaces:**
```go
type ListQuery struct { /* existing */; FocusRun *string `form:"focus_run"` } // presence-aware
type ListFilter struct { /* existing */; FocusRun uint64; HasFocus bool }
type ListPage struct { Items []Summary; Total int64; AsOf time.Time; Page int; Focused *bool }
type ListResponse struct {
    Items []Summary `json:"items"`; Total int64 `json:"total"`; AsOf time.Time `json:"as_of"`
    Page int `json:"page"`; Focused *bool `json:"focused,omitempty" extensions:"x-nullable"`
}
```
- Rule:
  - Both paths start the response with the validated requested page and
    no `Focused`.
  - The early return (no whole-account predicate) runs no run SQL. Only
    when focus was requested does it override the response with
    `Page = 1` and `Focused = false`.
  - Inside `list`, all statements derive from the same filtered base
    query. They are independent: the total, the target
    `(started_at, id) WHERE id = ?`, the ahead count
    `(started_at, id) > (s, i)`, and the page select.
  - When the target exists, `Page = ahead/size + 1` and `Focused = true`.
    Otherwise `Page = 1` and `Focused = false`. The requested `page` is
    ignored while focusing.
  - The service maps `Page` and `Focused`.
  - `focus_run` values `0`, `-1`, `x` and `9223372036854775808` are
    `40002`.

- [ ] **Step 1: Write failing tests** (`focus_dbtest_test.go`):
  - `TestFocusRunPageTwoChildOfRound`: one round head with 25 children,
    size 20. The 22nd row in display order gives `Page == 2` and
    `Focused == true`. Items equal page 2 of an unfocused request, and
    `Total == 26`.
  - `TestFocusRunTiedStartedAt` (Review Focus 5): the head and all 25
    children share one `started_at`. Each focused run is in its returned
    page, and those pages equal the unfocused pages.
  - `TestFocusRunUnavailableCases`: a purged run, a run of a different
    round, a run filtered out by `status`, and a run of a deleted account
    each give `Page == 1`, `Focused == false` and the unfocused page-1
    items.
  - `TestFocusRunLossOfLastGrant`: at `page=3` with focus, the early
    return gives `Page == 1` and `Focused == false`.
  - `TestEarlyReturnEchoesPage`: at `page=3` without focus, the early
    return gives `Page == 3` and no `focused` key.
  - In both early-return tests, captured statements contain no run SQL.
  - `TestFocusRunLossOfAWithBVisible`: focusing a run of A returns
    `Focused == false`, with B's page 1.
  - `TestFocusHiddenEqualsMissing`: same caller and filters, with
    **terminal** rows only (`success`/`failed`, so no state depends on the
    clock). Focusing a hidden run and a nonexistent one returns JSON equal
    in every field except `as_of`. `Repo.clock` does not reach the list
    transaction, so the test does not rely on it.
  - `TestRoundZeroPreserved`: `round_id=0` still returns an empty page.
  - `service_test.go`, `TestFocusRunValidation`: the four invalid values
    each give `40002`. Without focus, `page` echoes the request and
    `focused` is absent.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestFocus|TestRoundZero'` and `go test -race -count=1 ./internal/modules/assets/sync/runs -run TestFocusRunValidation` → FAIL.
- [ ] **Step 3: Implement** the rule and the `@Param focus_run` annotation.
- [ ] **Step 4: Run** the Step 2 commands, `make swag`, `make swagger-diff` and the schema test, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): focus a run on the sync-runs list`

### Task 7: Web foundation: types, clients, facts panel, diff, locale keys

**Files:**
- Create: `web/src/api/assets/history.ts`, `web/src/views/assets/components/HistoryFacts.vue`, `web/src/views/assets/components/ChangeDiff.vue`, `web/src/views/assets/components/__tests__/HistoryFacts.test.ts`, `web/src/views/assets/components/__tests__/ChangeDiff.test.ts`
- Modify: `web/src/types/assets.ts`, `web/src/api/assets/resource.ts` (+ `getSubnet`, `listStandaloneSubnets`), `web/src/main.ts` (provide `assetsHistoryApi` next to `assetsResourceApi`), `web/src/locales/en-US.json`, `web/src/locales/zh-CN.json`

**Interfaces:**
```ts
// types/assets.ts mirrors Task 1 and Task 5 DTOs exactly:
// ChangeItem, HistoryFacts, UnitCoverage, ChangeListResponse, TimelineResponse,
// SubnetDetail = SubnetSummary & { parent: { asset_key?: AssetKey; status?: 'unavailable' } }
export type TimelineFamily = 'instances' | 'vpcs' | 'subnets' | 'firewalls' | 'databases'
export interface ChangeListParams { since?: string; until?: string; provider?: Provider; account_id?: number; family?: ChangeFamily; kind?: string; source?: ChangeSource; region?: string; field?: string; cursor?: string; direction?: 'older' | 'newer'; size?: number }
export function makeAssetsHistoryApi(client: AxiosInstance): {
  listChanges(params: ChangeListParams): Promise<ChangeListResponse>
  getTimeline(family: TimelineFamily, key: AssetKey | number, params?: { cursor?: string; direction?: 'older' | 'newer'; size?: number }): Promise<TimelineResponse>
}
// resource.ts
getSubnet(key: AssetKey | number, params?: ResourceDetailParams): Promise<SubnetDetail>
listStandaloneSubnets(params?: ResourceListParams & TagFilterParams): Promise<ListResponse<SubnetSummary>>
// HistoryFacts.vue props
{ history: HistoryFacts; coverage?: UnitCoverage | null; earliestRetainedAt?: string | null; mode: 'list' | 'timeline' }
// ChangeDiff.vue props
{ item: ChangeItem }
```
- **i18n keys and fixed en-US copy.** The spec's wording is verbatim.
  zh-CN gets equivalents under the same keys. Times render in local 24-hour
  form through `utils/date-time.ts`; `{date}` is rendered as given.

  | Key | en-US copy |
  |---|---|
  | `menu.assets.changes` | "Changes" |
  | `assets.changes.coverage.schema_installed` | "Change-record schema installed on {date} (database server time)" |
  | `assets.changes.coverage.schema_unknown` | "Change-record schema installation date unknown" |
  | `assets.changes.coverage.recording_note` | "Recording begins with eligible writes — sync publishes and account cascades — of a release containing it; see the release record for this environment's deployment date" |
  | `assets.changes.coverage.recording_disabled` | "Recording is disabled" |
  | `assets.changes.coverage.baseline` | "Coverage start: {time}" |
  | `assets.changes.coverage.baseline_pending` | "Coverage not yet established" |
  | `assets.changes.coverage.unit_unknown` | "No sync of this unit recorded yet" |
  | `assets.changes.coverage.gap_open` | "Open gap since {time}" |
  | `assets.changes.coverage.gap_ended` | "Previous gap ended {time}; entries before this may be incomplete" |
  | `assets.changes.coverage.retention` | "Retention horizon: {time} (rows older than this are pruned daily)" |
  | `assets.changes.coverage.retention_disabled` | "Retention disabled: rows are kept indefinitely" |
  | `assets.changes.coverage.oldest` | "Oldest retained entry: {time}" |
  | `assets.changes.coverage.hidden` | "Coverage details need sync history access" |
  | `assets.changes.coverage.caveat` | "Entries are at most complete between the later of the coverage start and the previous gap end, and the open gap start; earlier resets and gaps are not visible." |
  | `assets.changes.empty.since` | "No recorded changes since {time}" |
  | `assets.changes.empty.no_baseline` | "Coverage not yet established for this unit" |
  | `assets.changes.empty.hidden` | "No coverage details visible" |
  | `assets.changes.empty.list` | "No recorded changes match these filters in this window" |
  | `assets.changes.run_pruned` | "This run is not available" |
  | `assets.changes.deleted` | "Deleted" |
  | `assets.subnet.parent_unavailable` | "Parent network unavailable" |

  These keys get translated values in both locales, with no copy fixed by
  the spec:
  - `assets.changes.kind.{first_seen,updated,missing_sweep,reappeared,scope_removed,account_deleted}`
  - `assets.changes.evidence.{sweep,local_scope}`
  - `assets.changes.source.{sync,scope_change,account_delete}`
  - `assets.changes.field.{status,addresses,publicly_accessible,engine_version}`
  - `assets.changes.window.{24h,7d,31d,custom,too_long}`
  - `assets.changes.paging.{newer,older}`
  - `assets.changes.columns.*`
  - `assets.subnet.{detail,parent}`
  - `assets.detail.tabs.{details,history}`
  - `assets.detail.sections.subnet`
  - `assets.sync_runs.focused`

- [ ] **Step 1: Write failing tests.** Mount each component once per
  locale and assert the **rendered text**.
  - `HistoryFacts.test.ts`:
    - A full fact set renders `schema_installed` with `2026-12-30`,
      `recording_note`, `retention` and `oldest`. In timeline mode it also
      renders `baseline`, `gap_open`, `gap_ended` and `caveat`, all
      together.
    - `retention_days: 0` renders `retention_disabled` with no horizon.
    - `schema_installed_on: null` renders `schema_unknown`.
    - `recording_enabled: false` with no open gap renders
      `recording_disabled` and no `gap_open` line.
    - `coverage: null` renders `hidden`.
    - `unit_known: false` renders `unit_unknown`.
    - `baseline_at: null` renders `baseline_pending`.
  - `ChangeDiff.test.ts`:
    - `updated` status `running → stopped` shows the localized label and
      both values.
    - `addresses` lists before and after.
    - `publicly_accessible: null → true` renders the localized
      "Unknown → Yes".
    - `engine_version` `15.4 → 16.1`.
    - `first_seen` and `reappeared` render the after projection.
    - `missing_sweep` renders the before-only projection.
    - Lifecycle families and cascade exits (both sides null) render the
      kind label only.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets/components/__tests__/HistoryFacts.test.ts src/views/assets/components/__tests__/ChangeDiff.test.ts` → FAIL.
- [ ] **Step 3: Implement** the types, clients, the `main.ts` provider, both components and all keys.
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(web): history types, clients, facts and diff`

### Task 8: Web subnet detail route, then subnet links

**Files:**
- Modify:
  - `web/src/views/assets/components/detail-fields.ts`: `DetailFamily` gains
    `'subnet'`; `DetailRecord` gains `{ family: 'subnet'; data: SubnetDetail }`;
    add a subnet section with `network_ref`, `cidr_blocks`,
    `availability_zone` and native details.
  - `web/src/views/assets/components/AssetDetail.vue`: subnet load; a
    parent row that links to `/assets/vpcs/<key>` or shows
    `parent_unavailable`; `listPathByFamily.subnet = '/assets/inventory/vpcs'`.
  - `web/src/router/static-routes.ts`: `assets/subnets/:id` routes to
    `AssetDetail` with family `subnet`, `permission: assets:resource:read`.
  - `web/src/views/assets/sections.ts`: `detailFamilies` gains `subnets`.
  - `web/src/hooks/useSectionNav.ts`: `assetDetail` matches `subnets`, and
    that maps to section `vpcs`.
  - `internal/infra/webui/webui.go`: `subnets` maps to family `subnet`.
  - Then, for linking: `web/src/views/assets/components/VPCSubnets.vue`
    and `web/src/views/assets/search/List.vue`.
- Test: `AssetDetail.test.ts`, `detail-fields.test.ts`, `VPCSubnets.test.ts`, `search/__tests__/List.test.ts`, `router/static-routes.test.ts`, `components/AppHeader.test.ts` (active tab), `internal/infra/webui/webui_test.go`

- [ ] **Step 1: Write failing tests (route and detail first)**
  - `static-routes.test.ts`: `/assets/subnets/aws:subnet:5` resolves to
    `assets.subnets.detail` with props `{ family: 'subnet', assetKey: 'aws:subnet:5' }`
    and `meta.permission 'assets:resource:read'`.
  - `AssetDetail.test.ts`:
    - It calls `getSubnet` with `include_deleted: true`.
    - A parent key renders a link to `/assets/vpcs/aws:vpc:2`.
    - `status: 'unavailable'` renders "Parent network unavailable" in
      en-US and the zh-CN text, with no link.
    - Revoking `assets:resource:read` shows the forbidden state without a
      request.
  - `AppHeader.test.ts`: in the real shell, a subnet detail highlights the
    Inventory `vpcs` tab.
  - `webui_test.go`: `/assets/subnets/aws:subnet:5` and
    `/assets/subnets/5` are known pages. `/assets/subnets/aws:vpc:5`,
    `/assets/subnets` and `/assets/subnets/5/x` return `404`.
  - Then the link tests: `VPCSubnets.test.ts` and the search
    `List.test.ts` link subnet rows to `assets.subnets.detail`, and search
    records `assetsSearchFrom`.
- [ ] **Step 2: Run** the listed Vitest files and `go test -race -count=1 ./internal/infra/webui` → FAIL.
- [ ] **Step 3: Implement** the route and detail first, then the links.
- [ ] **Step 4: Run** the Step 2 commands and the per-task gate (web and backend) → PASS.
- [ ] **Step 5: Commit** `feat(web): subnet detail and subnet links`

### Task 9: Web Changes section (URL state, frozen window, return path)

**Files:**
- Create: `web/src/views/assets/changes/List.vue`, `web/src/views/assets/changes/url-state.ts`, `web/src/views/assets/changes/__tests__/List.test.ts`, `web/src/views/assets/changes/__tests__/url-state.test.ts`
- Modify:
  - `web/src/views/assets/sections.ts`: append `{ key: 'changes', label: 'menu.assets.changes', permissions: ['assets:resource:read'] }`
    after `search`. Do not add an entry to `sectionFamilies`.
  - `web/src/views/assets/Inventory.vue`
  - `web/src/views/assets/components/detail-back.ts`
  - `web/src/views/assets/components/AssetDetail.vue` (Back)
  - `internal/infra/webui/webui.go` (`"changes"` in the inventory list)
  - `internal/infra/webui/webui_test.go`
  - The three tests that expect five tabs, which now expect six with
    `menu.assets.changes` last and `vpcs` still the default:
    `web/src/views/assets/Inventory.test.ts:39-47`,
    `web/src/components/AppHeader.test.ts:63-72` and
    `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts:133-143,185-205`.
  - `web/src/router/static-routes.test.ts`

**Interfaces:**
```ts
// url-state.ts
export const windowPresets = ['24h', '7d', '31d'] as const
export function readChangesQuery(query: LocationQuery): ChangeListParams         // UI drops account_deleted, unknown kinds
export function writeFilters(current: LocationQuery, patch: Partial<ChangeListParams>): LocationQuery // drops cursor+direction; family change also drops field
export function presetWindow(preset: typeof windowPresets[number], at: string): { since: string; until: string } // fixed instant `at`
// Returns the replacement query when the URL bounds differ from the echoed window, else undefined (no loop).
export function canonicalWindowQuery(current: LocationQuery, echoed: { since: string; until: string }): LocationQuery | undefined
// detail-back.ts
export function detailReturnPath(state: unknown): string | undefined // only /assets/inventory/search and /assets/inventory/changes
```

- [ ] **Step 1: Write failing tests**
  - `url-state.test.ts`:
    - `writeFilters` with any filter, window or size patch removes
      `cursor` and `direction`, and a `family` change also removes
      `field`.
    - `presetWindow('7d', at)` gives `since = at − 7 d` and `until = at`.
    - `canonicalWindowQuery` returns `undefined` when the URL already
      holds the echoed strings, and keeps the cursor fields.
  - `List.test.ts`, with a mocked API:
    - **Frozen first window.** These URLs are each replaced (`replace`)
      with the echoed `since` and `until` strings on the first current
      response, microseconds included:
      - no bounds;
      - only `since`;
      - `until` with a `+02:00` offset.
      The view then makes exactly one replacement and no further request
      loop.
    - **Stale normalization.** A stale response that arrives during
      normalization is ignored.
    - **Reload and history.** Older, then a detail, then Back restores the
      same `since`, `until` and `cursor`. Forward works. Reloading after
      time has advanced, with a fake clock, requests the same absolute
      bounds.
    - **Custom range.** A range longer than 31 days is rejected
      client-side with `window.too_long`, and no request is made.
    - **Paging.** Older and Newer push the returned cursor and
      `direction`. A filter change drops both cursor fields, by
      replacement.
    - **Late responses.** A late response after a filter change is
      ignored.
    - **Options.** Family options follow the scope summary families
      (`network` gives vpc and subnet). Kind options never include
      `account_deleted`.
    - **Account filter.** A resource-only reader without
      `assets:account:read` gets the numeric account-ID input and no
      accounts request, as in `search/List.vue:23-29,267-269`.
    - **Recording off.** `recording_enabled: false` shows "Recording is
      disabled", and the `HistoryFacts` panel renders.
    - **Rows.** A deleted asset shows "Deleted" and still links. The link
      records `assetsSearchFrom = fullPath`. The Run cell links to
      `/assets/sync/runs?round_id=990&focus_run=991` only when `sync` is
      non-null.
    - **Empty.** An empty page shows `empty.list`.
  - `AssetDetail.test.ts`: Back with state
    `assetsSearchFrom='/assets/inventory/changes?kind=updated'` returns
    there. `'//evil/assets/inventory/changes'` falls back to the family
    list.
  - `static-routes.test.ts`: `/assets/inventory/changes` resolves to
    `assets.inventory.changes` with `permissionsAny ['assets:resource:read']`
    and `assetsSection 'changes'`, and `/assets/inventory` still lands on
    `vpcs`.
  - `webui_test.go`: `/assets/inventory/changes` is known, and
    `/assets/inventory/changes/extra` returns `404`.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets src/components src/router` (from `web/`) and `go test -race -count=1 ./internal/infra/webui` → FAIL.
- [ ] **Step 3: Implement.**
  - The filter row holds: window preset or custom range, provider,
    account, family, kinds (multi-select), source, region, and field
    (enabled only for a family that has fields).
  - The columns are: Observed at, Kind, Asset, Family, Provider, Account,
    Region, Change (`ChangeDiff`), Evidence/Source, and Run.
  - `Inventory.vue` renders `<Changes v-else-if="active === 'changes'" />`.
- [ ] **Step 4: Run** the Step 2 commands and the per-task gate (web and backend) → PASS. `menu-contract.json` stays unchanged.
- [ ] **Step 5: Commit** `feat(web): inventory changes section`

### Task 10: History tab on the five details

**Files:**
- Create: `web/src/views/assets/components/AssetHistory.vue`, `web/src/views/assets/components/__tests__/AssetHistory.test.ts`
- Modify: `web/src/views/assets/components/AssetDetail.vue` (tabs `details` | `history`, `?tab=history` by replace, keeping `history.state` so the return target survives), `AssetDetail.test.ts`

**Interfaces:**
```ts
// AssetHistory.vue props; loads lazily on first activation; own generation token;
// each Older/Newer REPLACES the visible page (no append), so visible IDs are always one server page.
{ family: TimelineFamily; assetKey: AssetKey | number }
```

- [ ] **Step 1: Write failing tests**
  - `AssetHistory.test.ts`:
    - The first page shows IDs `[45..26]`. After Older it shows exactly
      page 2's IDs. After Newer it shows exactly page 1's IDs again.
      Repeated clicks never duplicate or append rows.
    - A late response after `assetKey` changes is ignored.
    - The page and cursors reset when the key, the family or the
      permissions change.
    - Empty-state texts in both locales:
      - with a baseline: "No recorded changes since {time}";
      - with `baseline_at` null: `empty.no_baseline`;
      - with `coverage` null: `empty.hidden`.
      The text "no changes happened" never appears.
    - When rows older than `baseline_at` are shown, the `caveat` line
      renders next to them.
  - `AssetDetail.test.ts`:
    - For each of the five families, no timeline request is made until
      the History tab is activated. Activation requests
      `getTimeline('<family plural>', …)`.
    - Activating the tab writes `?tab=history` by replace, and
      `assetsSearchFrom` survives.
    - Reloading `/assets/instances/aws:instance:1?tab=history` through the
      app-provided client opens History directly.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets/components` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(web): asset history tab`

### Task 11: Web run focus on Sync Runs

**Files:**
- Modify: `web/src/api/assets/sync.ts` (`focus_run` param; `SyncRunsPage` + `page: number; focused?: boolean`), `web/src/views/assets/components/use-asset-list.ts` (the current-request success callback receives the full response), `web/src/views/assets/sync-runs/Runs.vue`, `web/src/views/assets/sync-runs/__tests__/List.test.ts`

**Interfaces:**
```ts
// use-asset-list.ts: useListData gains an optional onResult(result) called only for the current request,
// after the generation check and before afterLoad.
export function useListData<T, R extends ListResponse<T> = ListResponse<T>>(controller, request: () => Promise<R>, afterLoad?, ready?, onResult?: (result: R) => void)
```
- Rule:
  - `Runs.vue` watches both `round_id` and `focus_run` from the route.
    A change to `focus_run` alone, within the same round, also reloads.
  - `focus_run` is never stored in `sync-filters` page state.
  - Once the response is current, the view sets the controller page to
    `result.page` and the highlighted ID (`data-testid="focused-run"`).
    It scrolls in `nextTick`, after render.
  - `focused: false` shows `assets.changes.run_pruned`.
  - Changing the round chip, any filter, the page or the size removes
    `focus_run` from the URL by replacement.

- [ ] **Step 1: Write failing tests** (`sync-runs/__tests__/List.test.ts`):
  - `?round_id=990&focus_run=991` sends both parameters, moves to the
    returned page 2, then highlights and scrolls to row 991.
  - With `focused: false`, page 1 shows "This run is not available" in
    both locales.
  - Each of these removes `focus_run`: a round chip change, a filter
    change, a page change and a size change.
  - A late focused response that arrives after `focus_run` was cleared
    neither changes the page nor highlights a row.
  - Back to a URL focusing a different child of the same round reloads
    and highlights that child.
  - The restored `sync-filters` state never contains `focus_run`.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets/sync-runs src/views/assets/components/use-asset-list.test.ts` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(web): run focus on sync runs`

### Task 12: PR 1 change-read measurements (spec §Performance budgets, PR 1 rows)

**Files:**
- Create: `tests/perf/history_perf_dbtest_test.go` (`//go:build dbtest`, skipped unless `OPTIMUS_PERF=1`)
- Modify: `tests/perf/harness.go` (+ `explainTx`), `docs/architecture/inventory.md` (a "Phase 2 PR 1 measurements" table)

**Interfaces:**
- Consumes: `history.NewService` and `Repo.AssetFactsTx` (Tasks 3–4), and
  the harness helpers `requirePerf`, `startDB`, `timeIt`, `newReport` and
  `timingBudgetsEnforced`.
- Produces: `func explainTx(t *testing.T, tx *gorm.DB, sql string, args ...any) string`.
  It runs `EXPLAIN (ANALYZE, BUFFERS)` **on the supplied transaction**,
  which must be the actual `ReadTx` with JIT off and `as_of` bound.

- [ ] **Step 1: Seed the history model** (outside timing):
  - 20 AWS accounts × 5 regions.
  - 50,000 **live** rows per AWS family table, counted after tombstones.
  - 1,125,000 churn rows over 180 days at 6,250 per day:
    - instance `updated`: 1,000 for status and 250 for addresses;
    - 2,500 `first_seen`;
    - 2,500 `missing_sweep`, whose assets stay soft-deleted.
  - Plus 1,000 `scope_removed` exits on one account.
  - Account A1, region R1: instances tagged `env=prod`. At least 1,100
    instance `updated` rows fall there within the last 31 days, without
    changing the per-day totals.
  - The 500-change instance is a **live A1/R1 `env=prod`** row.
  - Its unit is seeded with exact facts: baseline time and run ID, gap
    end.
  - Then `VACUUM ANALYZE` and `CHECKPOINT`.
  - Assert before timing:
    - the live counts per family;
    - 1,125,000 churn rows plus 1,000 exits, by kind;
    - 500 rows on the timeline asset;
    - a known positive unit.
- [ ] **Step 2: Prepare cursors and expected IDs** (outside timing). Use a
  plain SQL oracle that applies the read rule by hand for each scope. From
  it, compute:
  - the exact expected IDs of page 20 and of its `newer` neighbour (page
    19), for `kind=missing_sweep` (whole-account reader) and
    `kind=updated` (conditional reader);
  - the deep cursors.
  Warm each read once.
- [ ] **Step 3: Time the production operations.** Each case runs 30
  iterations. The timed unit is the client time of the full `Service.List`
  or `Service.Timeline` call: transaction, facts, asset resolution and
  probes. There are three scopes:
  - `System()` with both codes;
  - an all-accounts unconditional grant, timed twice: with both codes, and
    without `assets:sync:read`;
  - a one-account conditional instance grant (R1 + `env=prod`) plus a
    one-account `network` grant. This scope sees coverage hidden.

  Assert before timing that each case is populated: 50 rows on list pages,
  page 20 and its newer neighbour equal to the expected IDs, and 20
  timeline rows. Budgets (p95, plain run):

  | Case | Budget |
  |---|---|
  | 7-day first page (50), each scope | ≤ 300 ms |
  | 31-day `kind=missing_sweep` page 20, whole-account reader; 31-day `kind=updated` page 20, conditional reader | ≤ 500 ms |
  | `direction=newer` from each page-20 cursor | ≤ 500 ms |
  | Timeline first page (20) of the 500-row asset, each scope | ≤ 50 ms |
  | `AssetFactsTx` (oldest + coverage), sync reader (coverage non-nil) and resource-only reader (coverage nil, oldest non-nil) | ≤ 20 ms |

  Report the denied cases (zero grants) and the empty cases separately.
  They never count as positive results.
- [ ] **Step 4: Capture actual plans.**
  - Register GORM callbacks after `Callback().Raw()`, `Query()` and
    `Row().After("gorm:row")`. The last covers the raw `Scan` path. Each
    callback copies `stmt.SQL.String()` and the **typed** `stmt.Vars`
    before GORM resets the statement. Never use the logger's rendered SQL,
    which formats `time.Time` to milliseconds.
  - Disable capture during replay.
  - Before checking IDs or the index, require that the expected page,
    probe and asset-lookup statements were all captured.
  - Keep only data statements that start with `SELECT` or `WITH`, following
    `dataStatements` (`tests/perf/rounds_perf_dbtest_test.go:224-235`).
    Drop `SELECT clock_timestamp()`, `SET LOCAL`, `SAVEPOINT` and
    `RELEASE`.
  - Replay each kept statement with its original typed arguments (window,
    cursor tuple, `as_of`) inside `repo.ReadTx`, so the settings are
    `REPEATABLE READ`, read-only and JIT off. Pass the bound SQL and
    arguments directly to `tx.Statement.ConnPool.QueryContext`, for both
    the plain run and the `EXPLAIN` run. Do not go through GORM `Raw`: the
    `@>` operator breaks its `$n` rebinding.
  - Before taking the plan, run the replayed page statement plainly in
    that transaction. Its IDs must equal the service result for a cursor
    with a non-millisecond microsecond part (for example `.123456`).
  - Then run `explainTx`, which takes the same direct `QueryContext`
    path. Assert that the timeline statement uses
    `idx_assets_changes_asset` on this analyzed data.
  - The timing budgets are unchanged.
- [ ] **Step 5: Run both variants.** They write to distinct output
  directories:
  - `OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr1-plain go test -tags dbtest -count=1 -timeout 2h ./tests/perf/ -run TestPerfHistory -v`. This run enforces the budgets.
  - `OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr1-race go test -tags dbtest -race -count=1 -timeout 3h ./tests/perf/ -run TestPerfHistory -v`. This run only reports.

  Keep both results and both plan sets. The evidence must show `--- PASS`,
  not `--- SKIP`. On a breach, change the SQL within the bound merge
  strategy and rerun Tasks 2–4 unchanged. Never relax a budget. If the
  breach persists, **stop and report to the operator**.
- [ ] **Step 6: Record** in `docs/architecture/inventory.md`: p50/p95 per
  case and scope, the environment (PostgreSQL 17-alpine defaults, 4 CPU /
  6 GiB Colima, warm buffers, 30 iterations, p50 = 16th and p95 = 29th
  sample), and notes on the plans.
- [ ] **Step 7: Run** the per-task gate → PASS.
- [ ] **Step 8: Commit** `test(assets): phase 2 PR 1 change-read measurements`

### Task 13: Docs and final gates

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/workspace-tabs.md`, `docs/testing/inventory.md`
- **Do not delete** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`.
  It stays until PR 8 merges. This plan is deleted only when the operator
  folds its PR.

- [ ] **Step 1: Architecture** (`inventory.md`):
  - In the "Change records" section, replace "write-only in 1B" with a
    **Reads** subsection that covers:
    - the routes and the read rule as implemented;
    - account and provider applied before the per-account limits;
    - keyset, window and presence rules;
    - the `sync`/`coverage` gate, where the unit-facts test is
      whole-account read for legacy units;
    - `HistoryFacts`;
    - the timeline key ruling (`40002` malformed, uniform `40401`
      otherwise);
    - "no audit rows".
  - Rewrite the "Phase 2 read rule" bullet in the present tense.
  - Under Permissions: `assets:resource:read` covers every inventory
    family, change history and the subnet surface. Data policies decide
    the families.
  - Under Data scope: add the standalone subnet list and detail (the
    parent identity rule and its single unavailable state), the change
    list and timeline, and `focus_run` on Sync runs.
  - Under Decisions: add D5 and D10.
- [ ] **Step 2: Workspace state** (`docs/workspace-tabs.md`):
  - Changes URL state, the frozen first window, cursors, Back and the
    return path.
  - Search subnets now link to their detail.
  - `/assets/subnets/:id` keeps the VPCs tab highlighted.
  - The History tab: `?tab=history` and replace-style paging.
  - Sync Runs `focus_run`, and when it is dropped.
- [ ] **Step 3: Manual checklist** (`docs/testing/inventory.md`). Add
  "History reads" items, each with its expected outcome, for the PR 1
  acceptance rows:
  - region-limited reader;
  - whole-account reader with focused run links and coverage;
  - deleted account;
  - tag change after the change happened;
  - kill switch off;
  - fresh-install date wording;
  - subnet parent states.
  Record these separately from CI evidence.
- [ ] **Step 4: Final gates** (all must pass):
  - `make swag && make swagger-diff` and the schema test;
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`,
    `make test-release` (41 tables, head 28);
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run i18n:check`,
    `bun run test`, `bun run build`;
  - the scope gate.
  - Before committing, `git status --porcelain` lists only the three docs
    above. If Task 12 left its table uncommitted, `inventory.md` counts as
    one of them.
- [ ] **Step 5: Commit** `docs(assets): phase 2 PR 1 history reads`. Afterwards `git status --porcelain` is empty.
- [ ] Out of plan scope, recorded separately in an acceptance record: Dev
  acceptance against real providers with the Step 3 checklist. Fixture and
  CI evidence never substitute for it.
