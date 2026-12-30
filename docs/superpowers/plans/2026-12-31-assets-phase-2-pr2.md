# Assets Phase 2 PR 2 (Overview and Inventory restructure) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every reader a scoped `/assets/overview` page backed by one
snapshot read, `GET /assets/overview`, and restructure Inventory into the
sections `search | compute | network | databases | changes`, with a network
type switch (`vpcs`, `subnets`, `firewalls`), one-hop legacy redirects and
Dashboard links. No migration; seed only.

**Architecture:** A new package `internal/modules/assets/overview`
(`dto.go` → `repo.go` → `service.go` → `handler.go`) runs one read-only
`REPEATABLE READ` transaction through `history.Repo.ReadTx` (first
statement `clock_timestamp()`, then `SET LOCAL jit = off`). Every tile is
read on that transaction with the bound `as_of`:

- counts and tag gaps: a new `query.Repo.OverviewCountsTx`, one grouped
  scan per public family under that family's own policy predicate;
- accounts in read scope: `overview.Repo.ReadAccountsTx`
  (`Grants.ReadAccountPredicate`);
- sync: a new `runs.Repo.RoundSummaryTx` (the existing `RoundSummary`
  becomes a wrapper);
- recent changes and per-kind counts: a new `history.Repo.RecentTx` over the
  PR 1 change relation;
- history facts: the PR 1 `history.Repo.FactsTx`.

The web side adds the Overview page (seed menu `assets.overview`, first
Assets child), replaces the six Inventory tabs with five, adds a network
section with an in-page `a-segmented` type switch and a standalone subnet
list, redirects legacy URLs in one hop, and points the resource-backed
Dashboard nodes at the Overview.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, swag. Vue 3, Ant Design
Vue, Vitest, Bun.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`,
approved at `41e68ff`, with the rulings in
`.superpowers/sdd/2026-12-29-assets-phase-2/decisions.md`. "Spec §X" refers to
its sections. This plan covers **PR 2 only**: §PR 2 design and the PR 2 parts
of §Delivery, §Scope rules, §Permissions, menus and i18n, §Performance budgets,
§Rollout, §Test strategy, §Acceptance criteria and §Constraints kept. The
format model is `docs/superpowers/plans/2026-12-30-assets-phase-2-pr1.md`.

**Branching.** Work continues on `feature/assets-phase-2-pr2`, based on the
PR 1 head `ad1e82b` (PR #49, merging to `main` unchanged). This plan is
already committed there. No task commits it again.

**Spec versus current code (verified at `ad1e82b`; resolutions binding for
this plan):**

1. *Inventory tabs.* Spec §Current state lists five sections; PR 1 appended
   `changes`, so today there are six (`vpcs, firewalls, instances,
   databases, search, changes`) and three tests assert six tabs. PR 2
   replaces them with the five spec sections.
2. *"The inventory root redirects explicitly to `compute`."* Today
   `/assets/inventory` does not redirect: it renders the first accessible
   section in place (`resolveSections`, `web/src/hooks/useSectionNav.ts:73-88`).
   Resolution: `SectionGroup` gains `defaultSection`, and the router guard
   replaces the base path with `/assets/inventory/compute` (query and hash
   kept). The generic first-accessible fallback is unchanged for other
   groups.
3. *"The reserved-code collision rule applies" to `assets.overview`.* The
   collision rule in `internal/seed/seed.go` guards **renames** only;
   adding a code renames nothing. Resolution: the generic upsert by code
   applies. A live `assets.overview` row is adopted in place (ID and custom
   children kept, fields normalized), as every built-in code is. A
   soft-deleted one is ignored, because `menus_code_uniq` is partial
   (`WHERE deleted_at IS NULL`), and a new row is created. No new error.
4. *"All changes" with the absolute window.* The spec's `recent_changes`
   shape has only `window_hours`. Microsecond bounds cannot be rebuilt from
   `as_of` in the browser, because JS dates have millisecond precision.
   Resolution: add `recent_changes.window {since, until}`, using the PR 1
   `history.Window`. This is additive.
5. *Families outside the scope.* `counts` omits out-of-scope families and
   zero-row families alike. Resolution: the Overview page reads the
   `/assets/scope` summary (`provideAssetsScope`), as Inventory does, to
   tell "Outside your data scope" apart from zero.
6. *Cells link "to the family list filtered by provider".* Family lists
   keep their filters in memory (page state), not in the URL. Resolution: a
   one-shot `?provider=<p>` on a family list route resets that list's
   restored filters to `{provider}` and page 1, then is removed by
   `router.replace`. This follows the Sync Runs `round_id` reset.
7. *Network landing "first type whose family is in scope".* The scope
   summary is asynchronous, so the router cannot decide. Resolution: the
   network section decides in the component after the summary resolves,
   using `router.replace`. No list request is sent before that.
8. *Subnet detail tab.* PR 1 highlights the VPCs tab on `/assets/subnets/:id`
   and returns to `/assets/inventory/vpcs`. PR 2 highlights Network instead,
   and Back returns to `/assets/inventory/network/subnets`.
9. *i18n.* The spec list has no label for the subnets type. Resolution:
   add `menu.assets.subnets`. `assets.overview.read_separately` is added
   only if the fallback is triggered (see Task 4).
10. *Breach fallback.* The fallback is a named variant chosen by
    measurement (spec §Open decisions). Resolution: Task 4 measures before
    any UI task. A persistent 50k breach stops execution. The operator then
    approves a plan amendment for the per-family variant. No index can be
    added, because PR 2 has no migration.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

**Scope gate (every task; includes untracked files).** PR 2 adds no
migration and no permission code. Schema head stays `00028` (41 tables
including Goose). `codes.go`, `make dump-perms` and `make perm-check` are
unchanged. Seed and `web/src/test/fixtures/menu-contract.json` change only in
Task 7. Both commands must succeed with no output:

```bash
P='migrations internal/infra/permissions docs/permissions.md scripts/release'
git diff --exit-code ad1e82b -- $P && test -z "$(git status --porcelain -- $P)"
```

**Route and errors.**

- `GET /api/v1/assets/overview` lives behind `scope.Middleware`, in a nested
  `Group("", requirePermission(permissions.PermAssetsResourceRead))`.
- It writes no audit rows and uses the envelope.
- Validation failures return HTTP 400 with `apperr.CodeValidation` (`40002`).
  There are no new error codes.

**Overview parameters.** `provider` binds as `*string`:

- absent means every provider;
- `aws`, `aliyun` and `gcp` narrow **every** tile: counts, tag gaps,
  accounts, sync and recent changes;
- an explicit empty value or any other value is `40002`.

**Overview response (JSON names exact; spec §PR 2 API plus resolution 4):**

- `as_of`: the transaction clock, `history.Instant` (UTC, six fractional
  digits).
- `accounts.in_read_scope`: live accounts, provider-narrowed, covered by at
  least one **read** grant (`ReadAccountPredicate`). Action-only accounts
  are never counted. Zero grants give 0 and run no SQL.
- `counts[]` `{family, provider, region, live}`:
  - live asset rows of live accounts;
  - per public family in `query.PublicFamilies` order, then provider
    (`aws, aliyun, gcp`), then region ascending;
  - global rows have `region: ""`;
  - each family is filtered by **its own** policy predicate (`network`
    covers `vpc` and `subnet`);
  - a family whose predicate is `FALSE` runs no statement and is absent;
  - zero-row groups are absent; `include_deleted` never applies.
- `tag_gaps[]` `{family, provider, capability, live, unknown?, untagged?}`:
  - one row per (family, provider) present in `counts`;
  - `capability = resource.Capability(provider, family)`;
  - for `supported` pairs, `unknown` counts live rows with
    `tags_observed_at IS NULL`, and `untagged` counts live rows with
    `tags_observed_at IS NOT NULL AND tags = '{}'::jsonb`;
  - other capabilities omit both fields (`omitempty` pointers);
  - computed from the same scan as `counts`.
- `sync`:
  - `null` unless the caller holds both `assets:sync:read` and
    `assets:resource:read` (resolved once per request through the shared
    permission cache);
  - otherwise `{whole_account_accounts, summary}`, where
    `whole_account_accounts = summary.accounts` from `RoundSummaryTx`
    (provider-narrowed);
  - zero gives `{"whole_account_accounts": 0, "summary": null}`.
- `recent_changes` `{window_hours: 24, window: {since, until}, by_kind, items}`:
  - `until = as_of` and `since = as_of − 24 h`;
  - `items` is the newest 10 rows through the PR 1 change relation, mapped
    by the PR 1 item conversion (so `sync` on items follows the PR 1 gate);
  - `by_kind` always holds the five offered kinds (`first_seen`, `updated`,
    `missing_sweep`, `reappeared`, `scope_removed`) with zeros, counted over
    the same scoped, provider-filtered relation and window.
- `history`: the PR 1 `HistoryFacts` (configuration only).

**Zero grants** run no data statement: only the clock, `SET LOCAL` and the
Goose read remain. No `cloud_accounts`, asset-table, `assets_changes` or
`assets_sync_runs` statement runs. Deleted accounts are hidden for everyone,
`System()` included.

**Menus and routes (spec §Menus, sections and routes):**

- Assets children, in order:
  - `assets.overview` (`menu.assets.overview`, `/assets/overview`,
    component `assets/Overview`, `assets:resource:read`, sort 1);
  - `assets.inventory` (sort 2);
  - `assets.sync` (sort 3).
- Existing rows keep their IDs.
- Inventory sections, in order: `search`, `compute`, `network`, `databases`,
  `changes`. Each needs `assets:resource:read`. `/assets/inventory` replaces
  itself with `/assets/inventory/compute`.
- Network types are `vpcs` and `subnets` (family `network`) and `firewalls`
  (family `firewall`), at `/assets/inventory/network/:type(vpcs|subnets|firewalls)`.
- **Legacy URLs** are guarded with the target section's meta, keep query and
  hash, and take one hop:

  | From | To |
  |---|---|
  | `/assets/inventory/instances`, `/assets/instances` | `/assets/inventory/compute` |
  | `/assets/inventory/vpcs`, `/assets/vpcs` | `/assets/inventory/network/vpcs` |
  | `/assets/inventory/firewalls`, `/assets/firewalls`, `/assets/security-groups` | `/assets/inventory/network/firewalls` |
  | `/assets/databases` | `/assets/inventory/databases` |
- Detail URLs are unchanged. Back goes to the new list paths.
  `highlightsInventory` keeps Inventory selected.
- The header search box keeps opening `/assets/inventory/search`.

**Web rules (PR 1 lessons, binding):**

- One generation token per async view. A response is applied only if its
  token, identity (`auth.user?.id`), permission set and parameters are still
  current.
- Losing `assets:resource:read` clears the data at once, with no request.
- The calling code checks the auth store before any request; hidden is not
  enough.
- URL state is written by `router.replace` (paging would push, but the
  Overview has none). Empty or default values are never written to the URL
  or sent.
- Locale tests mount with real `en-US` and `zh-CN` messages and assert the
  **rendered text**, not the keys.
- Retained list state is only the approved in-memory filters and page.
  `PageSession` is keyed by `route.path`, so each network type keeps its own
  state.

**i18n.** zh-CN and en-US key parity (`bun run i18n:check`). en-US copy for
spec-fixed strings is in Task 7.

**Environment.** Before running dbtests, `colima status`, `docker info` and
`kubectl cluster-info` must all succeed, then run
`export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.

**Per-task gate.**

- Backend: `make test`, `go vet -tags dbtest ./...`, the full
  `make test-int`, and `GOTOOLCHAIN=go1.25.0 make lint` when the local Go is
  newer than 1.25.
- Web tasks, from `web/`: `bun run lint`, `bun run typecheck`,
  `bun run i18n:check`, `bun run test`.
- Route or DTO tasks: `make swag`, `make swagger-diff` and the task's schema
  test.
- The scope gate.
- Focused runs:
  `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache go test -tags dbtest -race -count=1 <pkg> -run <re>`.

**Test files.** Database tests use `//go:build dbtest`. Worlds are built
through `assetstest` / `assetstest/historyworld` on one database per world,
never through private `sync` hooks.

**Conventions.** Commit only with operator authorization. Code comments are
in English.

## Review Focus

1. **Stale and unknown network URLs.**
   - `/assets/inventory/network/eips` (a PR 5 type) resolves to the
     catch-all in the SPA and 404 in `knownAssetsPage`, never a blank
     Inventory.
   - `/assets/inventory/vpcs?provider=aws#x` lands, after one guarded hop,
     on `/assets/inventory/network/vpcs?provider=aws#x`.
   - Tests:
     - Task 6 `static-routes.test.ts` "unknown network type is the
       catch-all" and "legacy URLs take one hop with query and hash";
     - Task 6 `webui_test.go` `TestKnownAssetsPageNetworkTypes`.
2. **Scope summary slow, failed or changed on `/assets/inventory/network`.**
   - No list request is sent before the landing.
   - A failed summary lands on `vpcs`, whose list reports its own state.
   - A landing computed for an earlier identity, or after the user has
     already navigated away, is dropped.
   - Test: Task 6 `NetworkSection.test.ts` "landing waits, falls back and
     drops stale landings".
3. **Global versus zonal rows in the region breakdown.**
   - GCP global VPCs and firewalls count under `region ""`, which renders
     as "Global".
   - GCP zonal instances count under their region, never their zone.
   - Ties at the top-10 cut are ordered deterministically: live count
     descending, then region ascending.
   - Tests: Task 2 `TestOverviewCountsRegions` and Task 7 `model.test.ts`
     `regionBreakdown`.
4. **Tag evidence edge rows.**
   - A supported row observed with `{}` is `untagged`, not `unknown`.
   - An unobserved row with stale non-empty tags is `unknown`.
   - A soft-deleted row, or a row of a soft-deleted account, is never
     counted, even under `System()`.
   - Test: Task 2 `TestOverviewCountsTagEvidence`.
5. **Garbage `provider` on the Overview URL.**
   - `?provider=azure` or `?provider=` is removed by `replace`, and the
     request is sent without it. The UI never sends an invalid or empty
     value.
   - The server answers `40002` for both.
   - Tests: Task 3 `TestOverviewProviderParam` and Task 7
     `Overview.test.ts` "drops an invalid provider".

---

### Task 1: Snapshot helpers: `RoundSummaryTx` and `history.RecentTx`

**Files:**
- Modify: `sync/runs/summary.go`, `sync/runs/summary_dbtest_test.go`
- Create: `history/recent.go`, `history/recent_dbtest_test.go`
- Modify: `history/repo.go` (+ a count statement on `changeRelation`)

**Interfaces:**
- Produces (`runs`):
```go
// RoundSummaryTx is RoundSummary on the caller's transaction at asOf (atValue(asOf)).
// A caller who reads no account whole gets &RoundSummary{AsOf: asOf} without any SQL.
func (r *Repo) RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*RoundSummary, error)
```
  `RoundSummary` keeps its signature and behaviour. It opens
  `roundsReadTx` and delegates to `RoundSummaryTx`.
- Produces (`history`):
```go
const RecentWindow = 24 * time.Hour
const RecentSize = 10
// OfferedKinds are the kinds the UI offers, in canonical order (kinds minus account_deleted).
var OfferedKinds = []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed"}
type RecentChanges struct {
    WindowHours int `json:"window_hours"`; Window Window `json:"window"`
    ByKind map[string]int64 `json:"by_kind"`; Items []ChangeItem `json:"items"` // never null
}
// RecentTx reads the newest RecentSize readable rows in [asOf−24h, asOf] (provider "" = all)
// and per-kind counts over the same scoped relation, on tx. Items go through toItems(rows, g, codes).
func (r *Repo) RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, provider string) (RecentChanges, error)
```
  The count runs on `changeRelation`: per branch, rows of readable
  accounts inside the window, joined to the scoped relation through the
  same `LATERAL … LIMIT 1` probe, grouped by kind. `newChangeRelation`
  returning `ok == false` gives zero counts and no statement.

- [ ] **Step 1: Write failing dbtests**
  - `summary_dbtest_test.go` `TestRoundSummaryTxMatchesRoundSummary`. On the
    expiry fixture, inside one `db.SnapshotTx`, `RoundSummaryTx` at that
    transaction's `asOf` equals `RoundSummary` field by field, except
    `AsOf`, which equals the bound value. This holds for `System()`, a
    two-account whole grant, a conditional grant (zero counts, `AsOf`
    bound, and the captured statements contain no `assets_sync_runs`) and
    `provider=aliyun`.
  - `summary_dbtest_test.go` `TestRoundSummaryTxExpiryBoundary`. An open
    head whose `expiry` equals the bound `asOf` is classified exactly as
    `RoundSummary` classifies it at that instant. Pin the instant with
    `atValue`. Never use host time.
  - `recent_dbtest_test.go`, on `historyworld.Build` plus extra rows inside
    the last 24 h, inserted with `w.InsertChange` (A, L and G, every
    offered kind, one `account_deleted` row on the deleted account C):
    - `TestRecentMatchesOracle`. For every `w.Matrix()` case, `Items` IDs
      equal the first 10 IDs of `historyworld.Oracle(t, w, g,
      ListFilter{Since: asOf−24h, Until: asOf, Direction: older}, asOf)`
      (display order).
    - `ByKind` equals per-kind counts of the full oracle over the window.
      It has exactly the five `OfferedKinds` keys, with zeros present and no
      `account_deleted`.
    - `TestRecentProviderNarrows`. With `provider=aliyun`, every item and
      every count is Aliyun only.
    - `TestRecentZeroGrantsNoStatement`. Zero grants give empty items, all
      zeros, and no captured `assets_changes` or `cloud_accounts` statement.
    - `TestRecentWindowEcho`. `Window.Until == asOf`,
      `Window.Since == asOf − 24h`, both with microsecond precision, and
      `WindowHours == 24`.
- [ ] **Step 2: Run**
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestRoundSummaryTx'`
  and `… ./internal/modules/assets/history -run 'TestRecent'` → FAIL.
- [ ] **Step 3: Implement.** `RecentTx` builds a `ListFilter` with explicit
  `SinceRaw`/`UntilRaw` and calls `ListChangesTx`, so the PR 1 normalization
  and rules apply. It then runs the count statement and maps the rows with
  `toItems`.
- [ ] **Step 4: Run** the Step 2 commands and the full PR 1 history and runs
  suites, then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): snapshot round summary and recent changes`

### Task 2: Overview counts and tag gaps in `query`

**Files:**
- Create: `query/overview.go`, `query/overview_dbtest_test.go`

**Interfaces:**
- Produces:
```go
type FamilyRegionCount struct {
    Family, Provider, Region string
    Live, Unknown, Untagged  int64 // Unknown/Untagged meaningful only for supported pairs
}
// OverviewCountsTx groups live rows of live accounts per (public family, provider, region) on tx,
// each family under its own g.Predicate(policy family); FALSE families run no statement.
// provider "" covers every source. Order: PublicFamilies, then aws/aliyun/gcp, then region.
func (r *Repo) OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]FamilyRegionCount, error)
```
  Each family's statement is
  `SELECT provider, region, count(*), count(*) FILTER (…unknown…), count(*) FILTER (…untagged…) FROM (<union of the family's sources>) assets WHERE deleted_at IS NULL AND <predicate> GROUP BY provider, region`,
  with the predicate inside the `WHERE` before grouping. Use the existing
  `union`, `publicSources` and `scope.FamilyOf`.

- [ ] **Step 1: Write failing dbtests** (`overview_dbtest_test.go`, on
  `historyworld.Build`):
  - `TestOverviewCountsEqualListTotals`. For every `w.Matrix()` case and
    for `provider ∈ {"", "aws", "aliyun", "gcp"}`, the sum of `Live` per
    family equals the `total` of `ListInstances`, `ListVPCs`, `ListSubnets`
    (the standalone list, orphaned subnets included), `ListFirewalls` and
    `ListDatabases`, with the same grants and `Filter{Provider, Page: 1, Size: 1}`.
    A family with predicate `FALSE` is absent, not zero.
  - `TestOverviewCountsRegions`. GCP VPC and firewall rows appear under
    `Region ""`, and GCP zonal instances appear under their region.
  - `TestOverviewCountsTagEvidence`. Seed through `SeedFor`:
    - a supported pair with an observed `{}` row, an unobserved row with
      tags `{"a":"b"}`, and an observed tagged row gives `Unknown = 1` and
      `Untagged = 1`;
    - a soft-deleted row and a row of the deleted account C are absent
      under `System()`.
  - `TestOverviewCountsZeroGrants`. Zero grants give an empty result and
    no captured statement.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run TestOverviewCounts` → FAIL.
- [ ] **Step 3: Implement** `OverviewCountsTx`.
- [ ] **Step 4: Run** the Step 2 command and the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped overview counts and tag gaps`

### Task 3: Overview API: package, wiring, Swagger and the snapshot gates

**Files:**
- Create: `overview/dto.go`, `overview/repo.go`, `overview/service.go`, `overview/handler.go`, `overview/service_test.go`, `overview/handler_test.go`, `overview/overview_dbtest_test.go`, `api/docs/overview_schema_test.go`
- Modify: `module/wire.go`, `api/docs/*` and `docs/api/swagger.json` (generated)

**Interfaces:**
- Consumes: `runs.Repo.RoundSummaryTx` and `history.Repo.RecentTx` (Task 1),
  `query.Repo.OverviewCountsTx` (Task 2), and the PR 1
  `history.Repo.ReadTx`, `history.Repo.FactsTx`, `history.CallerCodes`,
  `history.PermissionLookup`, `history.Instant` and `history.FactsConfig`.
- Produces (`overview/dto.go`). `Instant` fields carry
  `swaggertype:"string" format:"date-time"`.
```go
type Query struct { Provider *string `form:"provider"` }
type AccountsTile struct { InReadScope int64 `json:"in_read_scope"` }
type CountRow struct { Family string `json:"family"`; Provider string `json:"provider"`; Region string `json:"region"`; Live int64 `json:"live"` }
type TagGapRow struct {
    Family string `json:"family"`; Provider string `json:"provider"`
    Capability string `json:"capability" enums:"supported,not_collected,not_applicable"`; Live int64 `json:"live"`
    Unknown *int64 `json:"unknown,omitempty"`; Untagged *int64 `json:"untagged,omitempty"`
}
type SyncTile struct { WholeAccountAccounts int64 `json:"whole_account_accounts"`; Summary *runs.RoundSummary `json:"summary" extensions:"x-nullable"` }
type Response struct {
    AsOf history.Instant `json:"as_of"`; Accounts AccountsTile `json:"accounts"`
    Counts []CountRow `json:"counts"`; TagGaps []TagGapRow `json:"tag_gaps"` // never null
    Sync *SyncTile `json:"sync" extensions:"x-nullable"`
    RecentChanges history.RecentChanges `json:"recent_changes"`; History history.HistoryFacts `json:"history"`
}
```
- Produces (`overview/repo.go`, `service.go`, `handler.go`):
```go
type Repo struct{ db *gorm.DB }
func NewRepo(db *gorm.DB) *Repo
// ReadAccountsTx counts live accounts (provider-narrowed) under g.ReadAccountPredicate("a.id"); FALSE → 0, no SQL.
func (r *Repo) ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error)
// Seams (implemented by *history.Repo, *query.Repo, *runs.Repo, *Repo).
type snapshot interface { ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error }
type Deps struct {
    Snapshot snapshot
    Counts interface{ OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]query.FamilyRegionCount, error) }
    Accounts interface{ ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error) }
    Rounds interface{ RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*runs.RoundSummary, error) }
    History interface {
        RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes history.CallerCodes, asOf time.Time, provider string) (history.RecentChanges, error)
        FactsTx(ctx context.Context, tx *gorm.DB, cfg history.FactsConfig, asOf time.Time) (history.HistoryFacts, error)
    }
    Facts history.FactsConfig
}
func NewService(d Deps) *Service
// Get reads g once from scope.FromContext(ctx); validates provider before the transaction.
func (s *Service) Get(ctx context.Context, q Query, codes history.CallerCodes) (*Response, error)
// toTiles is pure: counts → CountRow + TagGapRow (capability via resource.Capability).
func toTiles(rows []query.FamilyRegionCount) ([]CountRow, []TagGapRow)
var afterCounts func(tx *gorm.DB) // test seam, nil in production; runs right after the counts read
func NewHandler(svc *Service) *Handler
func (h *Handler) SetPermissionLookup(lookup history.PermissionLookup)
func (h *Handler) SetLogger(logger *slog.Logger)
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc) // GET /overview
```
- Wiring in `module/wire.go`:
  - `overview.NewService(overview.Deps{Snapshot: historyRepo, Counts: query.NewRepo(in.DB), Accounts: overview.NewRepo(in.DB), Rounds: runsRepo, History: historyRepo, Facts: <the PR 1 FactsConfig>})`.
  - Construct one `historyRepo` and share it with the history service.
  - `MountRoutes` calls `SetPermissionLookup(cache.Get)` before `Mount`.
  - The handler resolves `CallerCodes` the way `history.Handler.callerCodes`
    does: a failed lookup means neither code, and the warning is logged
    without the error text.

- [ ] **Step 1: Write failing tests**
  - `service_test.go`, with fakes:
    - `TestToTiles`: supported pairs carry `Unknown` and `Untagged`, other
      pairs omit them, and the order is preserved.
    - `TestSyncTileGate`: without `SyncRead`, `Sync` is nil and `Rounds`
      is never called. With both codes, `summary.accounts = 0` gives
      `{0, nil}` and `5` gives `{5, summary}`.
    - `TestOverviewProviderParam`: absent is OK. `""`, `"azure"` and
      `"AWS"` are `40002` before `ReadTx` runs. Every dependency receives
      the same provider.
  - `handler_test.go`: `TestOverviewHandlerCodes`. A failed lookup returns
    `sync: null` and logs `assets.overview.permission_lookup_failed`
    without the error text. A missing `assets:resource:read` is `403`.
  - `overview_dbtest_test.go`, on `historyworld.Build`, with rounds seeded
    for A and B (one complete, one partial head, as in
    `sync/runs/rounds_dbtest_test.go` `closedRound`) and extra
    last-24-hour change rows:
    - `TestOverviewEqualities`. For every `w.Matrix()` case and each
      provider value:
      - `counts` per family sums to the list totals (as in Task 2);
      - `accounts.in_read_scope` equals a plain-SQL count of live accounts
        covered by a read grant;
      - with both codes, `sync.summary` equals `runs.Repo.RoundSummary`
        (except `as_of`) and `whole_account_accounts == summary.accounts`;
      - `recent_changes.items` and `by_kind` equal the Task 1 oracle at the
        response's `as_of`.
    - `TestOverviewActionOnlyAccountNotCounted`: a grant set with an
      `ActionGrant` on L and a read grant on A only gives
      `in_read_scope == 1`.
    - `TestOverviewConditionalReaderSync`: a conditional instance grant
      with both codes gives `sync == {0, null}`. A whole-account grant
      without `SyncRead` gives `sync == null`.
    - `TestOverviewSnapshot`: `afterCounts` commits, from another
      connection, a new live instance on A, a change row and a closed round
      head. The response's `counts`, `recent_changes` and `sync` all
      exclude them, and a second call includes them.
    - `TestOverviewZeroGrantsStatements`: zero grants return
      `counts: []`, `tag_gaps: []`, `accounts.in_read_scope: 0` and
      `sync: {0, null}` (with both codes). The captured statements are
      exactly the clock, `SET LOCAL jit = off` and the Goose read.
    - `TestOverviewDeletedAccountHidden`: nothing of account C appears
      under `System()`.
    - `TestOverviewRouteDBTest`: `GET /api/v1/assets/overview?provider=gcp`
      through the real router and `scope.Middleware` returns the envelope
      with GCP-only tiles.
  - `api/docs/overview_schema_test.go` `TestSwaggerOverviewSchema`:
    - the path `/assets/overview` exists, with `provider` enum
      `aws,aliyun,gcp`;
    - `sync` and `sync.summary` are `x-nullable`;
    - `tag_gaps.unknown` and `untagged` are not required;
    - `recent_changes.window.since` is `date-time`.
- [ ] **Step 2: Run**
  `go test -race -count=1 ./internal/modules/assets/overview`,
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/overview`
  and `go test -count=1 ./api/docs -run TestSwaggerOverviewSchema` → FAIL.
- [ ] **Step 3: Implement.** Add the handler annotations (`@Param provider
  query string false … Enums(aws,aliyun,gcp)`, `@Success 200 {object}
  response.Envelope{data=Response}`).
- [ ] **Step 4: Run** the Step 2 commands, `make swag`, `make swagger-diff`,
  then the per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(assets): overview read in one snapshot`

### Task 4: PR 2 overview measurements (spec §Performance budgets, PR 2 rows)

**Files:**
- Create: `tests/perf/overview_perf_dbtest_test.go` (`//go:build dbtest`, skipped unless `OPTIMUS_PERF=1`)
- Modify:
  - `tests/perf/history_perf_dbtest_test.go`: `seedHistory` becomes
    `seedHistoryN(t, gdb, live int)`. `seedHistory(t, gdb)` calls it with
    50,000, and the PR 1 model assertions are unchanged.
  - `tests/perf/rounds_perf_dbtest_test.go`: extract
    `insertRounds(t *testing.T, gdb *gorm.DB, accountIDs []uint64)` from
    `seedRounds`, filtering the account cross join by `a.id = ANY(?)`.
    `seedRounds` keeps its behaviour.
  - `docs/architecture/inventory.md`: a "Phase 2 PR 2 measurements" table
    after the PR 1 table.

**Interfaces:**
- Consumes:
  - `overview.NewService`, `overview.Deps` and `Service.Get` (Task 3);
  - the PR 1 harness: `requirePerf`, `startDB`, `timeIt`, `newReport`,
    `explainTx`, `installCapture`, `replayIDs`-style typed replay;
  - `historyModel.scopes()`.

- [ ] **Step 1: Seed the combined model**, once per N ∈ {5,000, 50,000}, on
  its own database (outside timing):
  - `seedHistoryN(N)`: 20 AWS accounts × 5 regions, N live rows per AWS
    family table, and the PR 1 churn (1,125,000 rows plus 1,000 exits).
    Change rows of live assets map onto IDs 1..N.
  - `insertRounds` on the same 20 accounts: the 1B rounds model.
  - `VACUUM ANALYZE` and `CHECKPOINT`.
  - Assert, before timing:
    - live rows per family equal N;
    - the churn totals per kind;
    - ≥ 10 readable rows in the last 24 h for each scope;
    - 172,800 heads, with the newest head of every account present.
- [ ] **Step 2: Time `Service.Get`** (30 iterations, the full call) for each
  of the four `historyModel.scopes()`, with matching `CallerCodes`, and with
  `provider` absent. Assert before timing that each case is populated:
  - `System()` and whole readers: sum of `counts.live` = 5 × N,
    `sync.summary.accounts = 20`, 10 recent items, and `by_kind` summing to
    the oracle count;
  - the conditional reader: non-empty instance and network counts, and
    `sync == {0, null}`.

  Report zero grants separately; it is never a positive case.

  | Case | Budget (p95, plain run) |
  |---|---|
  | `GET /overview`, combined model N = 5,000, each scope | ≤ 300 ms |
  | `GET /overview`, combined model N = 50,000, each scope | ≤ 1.5 s (gate) |
- [ ] **Step 3: Capture actual plans.**
  - Record every data statement of one `Get`, using the PR 1 capture
    callbacks with typed `Vars`.
  - Replay each with its original arguments inside `history.Repo.ReadTx`
    through `ConnPool.QueryContext`.
  - Check that the replayed counts equal the service result, then take
    `explainTx` plans.
  - Name the slowest statement per scope in the report.
- [ ] **Step 4: Run both variants**, writing to distinct output directories:
  - `OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr2-plain go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -run TestPerfOverview -v`.
    This run enforces the budgets.
  - `OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr2-race go test -tags dbtest -race -count=1 -timeout 4h ./tests/perf/ -run TestPerfOverview -v`.
    This run only reports.

  The evidence must show `--- PASS`, not `--- SKIP`.

  **On a breach:**
  - Change only the SQL shape (Tasks 1–3 tests unchanged). Never add an
    index (no migration) and never relax a budget.
  - If the N = 50,000 gate still fails, **stop and report to the
    operator** with the plans. The per-family fallback (spec §PR 2 API
    "Breach fallback") then needs an operator-approved plan amendment
    before Task 5.
- [ ] **Step 5: Record** p50/p95 per N and scope in `inventory.md`, with the
  environment (PostgreSQL 17-alpine defaults, 4 CPU / 6 GiB Colima, warm
  buffers, 30 iterations, p50 = 16th and p95 = 29th sample) and plan notes.
- [ ] **Step 6: Run** the per-task gate and `go test -tags dbtest -count=1 ./tests/perf/` (skips without `OPTIMUS_PERF`) → PASS.
- [ ] **Step 7: Commit** `test(assets): phase 2 PR 2 overview measurements`

### Task 5: List seams and the standalone subnet list

**Files:**
- Create: `web/src/views/assets/subnets/List.vue`, `web/src/views/assets/subnets/__tests__/List.test.ts`
- Modify:
  - `web/src/hooks/use-asset-filters.ts`: the option and controller field
    `tagFilters`.
  - `web/src/views/assets/components/AssetFilters.vue`: use
    `controller.tagFilters` instead of `family !== 'subnet'`.
  - `web/src/views/assets/components/use-asset-list.ts`: widen the family
    type and add the provider seed.
  - `web/src/hooks/use-asset-filters.test.ts` and
    `web/src/views/assets/components/use-asset-list.test.ts`.

**Interfaces:**
```ts
// use-asset-filters.ts
export interface AssetFiltersOptions { /* existing */; tagFilters?: boolean } // default: family !== 'subnet'
// controller gains: readonly tagFilters: boolean
// use-asset-list.ts
export function useResourceList<T>(family: AssetFamily, fetcher, extraFields?) // passes tagFilters: true
// One-shot provider seed: on setup, a valid route.query.provider (aws|aliyun|gcp) resets the restored
// filters to { provider } and page 1, then router.replace removes `provider` (other query/hash kept).
// Invalid values are removed the same way and seed nothing. Exported for tests:
export function takeProviderSeed(query: LocationQuery): { provider?: Provider; rest: LocationQuery | undefined }
```
- `subnets/List.vue`:
  - Uses `useResourceList<SubnetSummary>('subnet', params => api.listStandaloneSubnets(params))`.
  - Columns follow `vpcs/List.vue`: provider, account, project, location,
    region, zone, native ID (linking to `assets.subnets.detail` by
    `asset_key`), name, network ref, CIDR blocks, availability zone, tags,
    last seen, deleted.

- [ ] **Step 1: Write failing tests**
  - `use-asset-filters.test.ts`: `tagFilters` defaults to `false` for
    `subnet` and `true` for the other families. An explicit `true` wins.
  - `use-asset-list.test.ts`:
    - `takeProviderSeed({provider:'gcp', x:'1'})` gives
      `{provider:'gcp', rest:{x:'1'}}`.
    - `{provider:'azure'}` gives `{provider: undefined, rest: {}}`.
    - `{}` gives `rest: undefined` (no replace).
    - A mounted list with restored state `{region:'r1'}`, page 3 and
      `?provider=aws` requests `{provider:'aws', page:1}` once, and the
      URL loses `provider` by replace.
  - `subnets/__tests__/List.test.ts`:
    - The first request is
      `listStandaloneSubnets({page:1,size:20})`, with no empty params.
    - The tag trio is offered and sent.
    - Rows link to `/assets/subnets/aws:subnet:5`.
    - An orphaned subnet (empty `network_ref`) renders "—" in that column.
    - A late response after a filter change is dropped.
    - Revoking `assets:resource:read` clears rows without a request.
    - The column titles render in en-US and zh-CN.
  - The nested `VPCSubnets.test.ts` still hides tag filters (unchanged).
- [ ] **Step 2: Run** `bun x vitest run src/hooks src/views/assets/components src/views/assets/subnets` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(web): standalone subnet list and provider-seeded lists`

### Task 6: Inventory restructure: sections, network types, redirects, landing, allowlist

**Files:**
- Create: `web/src/views/assets/NetworkSection.vue`, `web/src/views/assets/__tests__/NetworkSection.test.ts`
- Modify:
  - `web/src/views/assets/sections.ts`
  - `web/src/views/assets/Inventory.vue`
  - `web/src/hooks/useSectionNav.ts`
  - `web/src/router/guards.ts`
  - `web/src/router/static-routes.ts`
  - `web/src/views/assets/components/AssetDetail.vue` (`listPathByFamily`)
  - `internal/infra/webui/webui.go` and `internal/infra/webui/webui_test.go`
  - Tests that assert six tabs or old paths:
    `web/src/views/assets/Inventory.test.ts`,
    `web/src/components/AppHeader.test.ts`,
    `web/src/components/__tests__/AppHeader.reveal.test.ts`,
    `web/src/router/static-routes.test.ts`,
    `web/src/router/guards.test.ts`,
    `web/src/views/assets/components/AssetDetail.test.ts`.
    The matrix test is rewritten in Task 8. Keep it green here by updating
    its tab list and landing paths only.

**Interfaces:**
```ts
// sections.ts
export const inventorySections = [
  { key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] },
  { key: 'compute', label: 'menu.assets.compute', permissions: ['assets:resource:read'] },
  { key: 'network', label: 'menu.assets.network', permissions: ['assets:resource:read'] },
  { key: 'databases', label: 'menu.assets.databases', permissions: ['assets:resource:read'] },
  { key: 'changes', label: 'menu.assets.changes', permissions: ['assets:resource:read'] },
] as const
export const networkTypes = [
  { key: 'vpcs', label: 'menu.assets.vpcs', family: 'network' },
  { key: 'subnets', label: 'menu.assets.subnets', family: 'network' },
  { key: 'firewalls', label: 'menu.assets.firewalls', family: 'firewall' },
] as const
export type NetworkType = typeof networkTypes[number]['key']
export const sectionFamilies: Partial<Record<string, string>> = { compute: 'instance', databases: 'database' }
// First type whose family is in the summary's families; 'vpcs' when none is or the summary is unknown.
export function networkLanding(families: readonly string[] | null): NetworkType
// useSectionNav.ts
export interface SectionGroup { /* existing */; defaultSection?: string } // inventory: 'compute'
// detailSection: { instances: 'compute', vpcs: 'network', subnets: 'network', firewalls: 'network' }
// AssetDetail.vue listPathByFamily:
// instance → /assets/inventory/compute, vpc → /assets/inventory/network/vpcs,
// subnet → /assets/inventory/network/subnets, firewall → /assets/inventory/network/firewalls,
// database → /assets/inventory/databases
```
- Routes (`static-routes.ts`):
  - The sections map yields `assets/inventory/{search,compute,network,databases,changes}`.
  - Add `assets/inventory/network/:type(vpcs|subnets|firewalls)`, named
    `assets.inventory.network.type`, with component `Inventory.vue` and meta
    `{ ...sectionRouteMeta(network), assetsSection: 'network' }`.
  - Legacy records follow the Global Constraints table, each with
    `sectionRouteMeta(<target section>)` and a `beforeEnter` that returns
    `{ path, query, hash, replace: true }`. Names are
    `assets.inventory.{instances,vpcs,firewalls}.compatibility` and the
    existing `assets.<legacy>.compatibility`.
- Guard (`guards.ts`): after the `sectionGroup` check, if `to.path` without
  a trailing slash equals the group's `base`, and its `defaultSection` can
  open, return `{ path: \`${base}/${defaultSection}\`, query: to.query, hash: to.hash, replace: true }`.
- `Inventory.vue`:
  - `compute` renders `Instances`.
  - `network` renders `<NetworkSection />`.
  - `familyOutOfScope` uses `sectionFamilies`. The network section handles
    its types itself.
- `NetworkSection.vue`:
  - An `a-segmented` sits above the list, with options from `networkTypes`
    labelled `t(label)`. Selecting a type pushes
    `/assets/inventory/network/<type>`.
  - Without a `type` param it waits for the injected scope summary. It
    renders a spinner and requests nothing until then. It then calls
    `router.replace` to `networkLanding(families)` with query and hash
    kept, once per generation. The replace is dropped if the route,
    identity or permissions changed meanwhile.
  - With a type whose family the fetched summary excludes, it renders
    `assets.scope.family_none` (and the data-policy link under the existing
    `v-permission`), with no list mounted and no request.
  - Otherwise it renders `VPCs`, `Subnets` or `Firewalls`.
- `webui.go` `knownAssetsPage`:
  - add `/assets/overview` (3 parts);
  - add `/assets/inventory/{compute,network}` (4 parts);
  - add `/assets/inventory/network/{vpcs,subnets,firewalls}` (5 parts);
  - keep every legacy shape.

- [ ] **Step 1: Write failing tests**
  - `static-routes.test.ts`:
    - "legacy URLs take one hop with query and hash". For each row of the
      table, `push(from + '?provider=aws#h')` lands on `to + '?provider=aws#h'`
      with `redirectedFrom` set exactly once. Without `assets:resource:read`
      it is `forbidden`.
    - `/assets/inventory/network/subnets` resolves to
      `assets.inventory.network.type` with `assetsSection 'network'`.
    - "unknown network type is the catch-all":
      `/assets/inventory/network/eips` resolves to `catchall`.
  - `guards.test.ts`:
    - `/assets/inventory?x=1#h` (the dynamic route from the contract)
      becomes `/assets/inventory/compute?x=1#h` by replace.
    - `/assets/sync` keeps its first-accessible behaviour.
  - `Inventory.test.ts`:
    - five tabs in the order search, compute, network, databases, changes;
    - `compute` renders the instance list;
    - a database-only scope on `compute` shows `family_none`.
  - `NetworkSection.test.ts`:
    - "landing waits, falls back and drops stale landings":
      - while the scope is pending, no list API is called;
      - `families: ['firewall']` replaces to `/network/firewalls`;
      - `['network','firewall']` replaces to `/network/vpcs`;
      - `['instance']` replaces to `/network/vpcs`, which shows the
        rendered `family_none` text in en-US and zh-CN with no request;
      - a failed summary replaces to `/network/vpcs`, whose list mounts;
      - a summary resolving after the user pushed `/assets/inventory/compute`
        does not replace;
      - an identity change during the wait discards the old summary.
    - The switch pushes the type path. Each type keeps its own restored
      filters: set a filter on vpcs, switch to subnets, switch back, and the
      vpcs filter is restored while subnets has none.
    - The type labels render in both locales.
  - `AppHeader.test.ts`:
    - five tabs;
    - `/assets/instances/i-1` makes `compute` active;
    - `/assets/subnets/aws:subnet:5` and `/assets/vpcs/aws:vpc:1` make
      `network` active (real route table);
    - the header search still pushes `/assets/inventory/search?q=x`.
  - `AppHeader.reveal.test.ts`: retargeted to `/assets/inventory/changes`
    (now the fifth tab), with the same minimum-delta assertions.
  - `AssetDetail.test.ts`: Back without a return state goes to the new list
    path for each family.
  - `webui_test.go` `TestKnownAssetsPageNetworkTypes`:
    - known: the new paths above and the legacy `/assets/inventory/{vpcs,firewalls,instances}`;
    - 404: `/assets/inventory/network/eips`, `/assets/inventory/network/vpcs/x`,
      `/assets/overview/x`, `/assets/inventory/compute/x`.
- [ ] **Step 2: Run** `bun x vitest run src/views/assets src/components src/router` and `go test -race -count=1 ./internal/infra/webui` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 commands and the per-task gate (web and backend) → PASS.
- [ ] **Step 5: Commit** `feat(web): inventory sections compute and network with type switch`

### Task 7: Overview menu and page

**Files:**
- Modify: `internal/seed/seed.go`, `internal/seed/seed_test.go`, `web/src/test/fixtures/menu-contract.json`, `web/src/router/dynamic-routes.test.ts`, `web/src/types/assets.ts`, `web/src/main.ts`, `web/src/locales/en-US.json`, `web/src/locales/zh-CN.json`
- Create: `web/src/api/assets/overview.ts`, `web/src/views/assets/Overview.vue`, `web/src/views/assets/overview/model.ts`, `web/src/views/assets/overview/__tests__/model.test.ts`, `web/src/views/assets/overview/__tests__/Overview.test.ts`

**Interfaces:**
- Seed: insert
  `{Code: "assets.overview", Name: "menu.assets.overview", Path: "/assets/overview", Component: "assets/Overview", PermissionCode: sp("assets:resource:read")}`
  as the first Assets child (`ChildSortStart: 1`, so the sorts are 1, 2
  and 3).
- `menu-contract.json`: add
  `{component: "assets/Overview", path: "/assets/overview", permission: "assets:resource:read"}`
  before Inventory.
```ts
// types/assets.ts mirrors Task 3 exactly:
// AssetsOverview { as_of; accounts: { in_read_scope }; counts: OverviewCount[]; tag_gaps: OverviewTagGap[];
//   sync: { whole_account_accounts: number; summary: SyncRoundSummary | null } | null;
//   recent_changes: { window_hours: number; window: { since: string; until: string }; by_kind: Record<OfferedKind, number>; items: ChangeItem[] };
//   history: HistoryFacts }
export function makeAssetsOverviewApi(client: AxiosInstance): { get(params?: { provider?: Provider }): Promise<AssetsOverview> }
// main.ts provides 'assetsOverviewApi'.
// overview/model.ts (pure)
export type OverviewFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
export const policyFamilyOf: Record<OverviewFamily, string> // vpc, subnet → 'network'
export const installedProviders: Record<OverviewFamily, Provider[]> // PR 2: all three for every family
export type GridCell = { state: 'count'; live: number; to: RouteLocationRaw } | { state: 'outside_scope' } | { state: 'not_collected' }
export function familyGrid(counts: OverviewCount[], scopeFamilies: readonly string[], installed?: typeof installedProviders): Record<OverviewFamily, Record<Provider, GridCell>>
export function familyListLink(family: OverviewFamily, provider: Provider): RouteLocationRaw
//   instance → /assets/inventory/compute, vpc|subnet|firewall → /assets/inventory/network/<type>, database → /assets/inventory/databases; query { provider }
export function regionBreakdown(counts: OverviewCount[], top?: number): Array<{ region: string | 'other' | 'global'; live: number }>
//   '' → 'global' (always its own row); live DESC, region ASC; beyond top (default 10) summed into 'other'
export function kpis(o: AssetsOverview, showSync: boolean): { visible: number; accounts: number; roundsComplete?: { complete: number; of: number }; changes24h: number; tagUnknown: number }
export function allChangesLink(o: AssetsOverview, provider?: Provider): RouteLocationRaw // /assets/inventory/changes?since&until[&provider] verbatim
```
- `Overview.vue`:
  - **Layout**, Ant Design tokens through `AppTheme`, following spec
    §Overview UI items 1–5:
    1. The KPI row.
    2. The family × provider grid (cells link with `familyListLink`) and
       the region breakdown.
    3. The sync card. It is rendered only when the caller holds both sync
       codes **and** `sync !== null`. Its tone and wording come from
       `summaryTone` (`views/dashboard/sync-summary.ts`), with the
       denominator line. With `summary === null` it shows
       `whole_account_none`.
    4. Recent changes: up to 10 rows. Asset cells link to the details, Run
       cells to `/assets/sync/runs?round_id=…&focus_run=…` only when the
       row has `sync`. The card has "All changes".
    5. Tag gaps.
  - **Provider filter:** `?provider=` in the URL, written by replace and
    removed for "All providers".
  - **Requests:**
    - Request only with `assets:resource:read` in the auth store and a
      valid provider. Use one generation token per identity, permission set
      and provider.
    - On any change, clear the data at once, so no tile shows another
      scope's numbers.
    - A failure shows one error with a single retry button.
  - **Empty states:**
    - a fetched scope summary with `has_read_grant === false` shows
      `assets.scope.none`, the data-policy link under the existing
      `v-permission`, and no overview request;
    - a family outside scope shows `outside_scope`;
    - `not_collected` shows `provider_not_collected`.
- **i18n.** The spec fixes this en-US copy verbatim. zh-CN gets equivalents
  under the same keys.

  | Key | en-US |
  |---|---|
  | `menu.assets.overview` | "Overview" |
  | `menu.assets.compute` | "Compute" |
  | `menu.assets.network` | "Network" |
  | `menu.assets.subnets` | "Subnets" |
  | `assets.overview.accounts_in_scope` | "Accounts in your data scope" |
  | `assets.overview.sync.denominator` | "{n} accounts you read whole" |
  | `assets.overview.whole_account_none` | "No account is in your whole-account scope" |
  | `assets.overview.outside_scope` | "Outside your data scope" |
  | `assets.overview.provider_not_collected` | "Not collected for {provider} yet" |

  These keys get translated values in both locales:
  - `assets.overview.kpi.{visible_assets,rounds_complete,changes_24h,tag_unknown}`
  - `assets.overview.{by_family,by_region,region_other,region_global,provider_all}`
  - `assets.overview.sync.title`
  - `assets.overview.recent.{title,all,empty}`
  - `assets.overview.tag_gaps.{title,live,unknown,untagged}`
  - `assets.overview.tag_gaps.capability.{not_collected,not_applicable}`
  - `assets.overview.error`

- [ ] **Step 1: Write failing tests**
  - `seed_test.go`:
    - `TestSeedAssetsMenus`: four rows, sorted 1/2/3 as specified, with
      `assets.overview` carrying the code and component.
    - `TestRun_AssetsMenusRemainIdempotent`: count 4.
    - `TestRun_AssetsOverviewUpgradeKeepsIDs`:
      - run the seed, hard-delete `assets.overview`, record the IDs of
        `assets`, `assets.inventory` and `assets.sync`, rerun: the IDs are
        unchanged and overview is created with sort 1;
      - a live custom `assets.overview` row with another path, plus a
        custom child, is adopted with its ID and child kept and its fields
        normalized;
      - a soft-deleted `assets.overview` row does not block: the seed
        succeeds and creates a new live row.
  - `dynamic-routes.test.ts`: the contract's asset paths are
    `['/assets/overview', '/assets/inventory', '/assets/sync']`, and
    `/assets/overview` has `meta.permission 'assets:resource:read'` and no
    `sectionGroup`.
  - `model.test.ts`:
    - `familyGrid`: a scope of `['instance']` gives `count` cells for
      instance and `outside_scope` for the rest. An `installed` map without
      Aliyun for vpc gives `not_collected`.
    - `familyListLink` for every family.
    - `regionBreakdown`: 12 regions plus global gives 10 rows, `other` and
      `global`. Ties are ordered by region.
    - `kpis`: without sync, `roundsComplete` is undefined.
      `changes24h = Σ by_kind`.
    - `allChangesLink` keeps the window strings verbatim, including
      microseconds.
  - `Overview.test.ts`, with a mocked API and scope, per locale with real
    messages:
    - **Resource only:** no sync card, and the KPI and grid labels render
      in en-US and zh-CN.
    - **Both codes:** the sync card shows the denominator text with `n=5`,
      and "Synced …" only when complete equals accounts.
    - **`sync.summary === null`:** shows the `whole_account_none` text.
    - **"drops an invalid provider":** `?provider=azure` is replaced with
      no `provider` param, and the API is called with `{}`.
    - **Provider change:** the tiles clear before the new response arrives.
      A late response for the old provider is dropped.
    - **Permission loss:** revoking `assets:resource:read` clears
      everything with no request. Revoking `assets:sync:read` hides the sync
      card and the Run links at once.
    - **Errors:** a failed request shows one retry, and retry requests once.
    - **No grant:** `has_read_grant: false` shows the no-scope state and
      makes no overview request.
    - **Links:** the "All changes" link carries the echoed window, and the
      Run cell appears only with `sync`.
- [ ] **Step 2: Run** `go test -tags dbtest -race -count=1 ./internal/seed` and `bun x vitest run src/router src/views/assets/overview` → FAIL.
- [ ] **Step 3: Implement** the seed, fixture, types, client, `main.ts`
  provider, model, page and keys.
- [ ] **Step 4: Run** the Step 2 commands and the per-task gate (web and backend) → PASS.
- [ ] **Step 5: Commit** `feat(assets): overview menu and page`

### Task 8: Dashboard links and the menu-matrix gate in both locales

**Files:**
- Modify: `web/src/views/dashboard/estate.ts`, `web/src/views/dashboard/__tests__/estate.test.ts`, `web/src/views/dashboard/__tests__/Index.test.ts`, `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts`

**Interfaces:**
- `estate.ts`: the `instance` and `database` nodes change `route` to
  `/assets/overview` (both need `assets:resource:read`). `cloud_account`
  keeps `/assets/sync/accounts`.
- The matrix test:
  - The seven spec combinations × `['en-US', 'zh-CN']`.
  - The `useI18n` mock and `$t` read the real locale JSON for the current
    case, through a `label(key)` helper. Expectations compare the rendered
    text.
  - The fake client answers `/assets/overview` and a configurable
    `/assets/scope` families list.
  - `permitted()` maps `/assets/overview` to `RESOURCE`.

- [ ] **Step 1: Write failing tests**
  - `estate.test.ts` and `Index.test.ts`:
    - for a resource reader, the instance and database nodes link to
      `/assets/overview`;
    - an account-only user sees the Cloud Accounts node linking to
      `/assets/sync/accounts`, and no element links to `/assets/overview`.
  - `AppSidebar.menu-matrix.test.ts`. For each case and locale, assert:
    - **Sidebar:** Overview, Inventory and Sync Center in that order where
      readable.
    - **Overview:** `/assets/overview` renders for resource cases, and its
      menu item is selected. It requests `/assets/overview` and
      `/assets/scope` only. The sync card is present only for
      `sync + resource` and `all`. For the others, the route is the
      catch-all (no menu route).
    - **Inventory root:** `/assets/inventory` lands on
      `/assets/inventory/compute`, with the Inventory menu selected, the
      five tabs and Compute active. It requests `/assets/instances`.
    - **Network landing per scope:** the families `['firewall']` land on
      `/network/firewalls`, all families land on `/network/vpcs`, and
      `['instance']` lands on `/network/vpcs` with the family-none text and
      no `/assets/vpcs` request.
    - **Legacy redirects:** `/assets/inventory/instances?q=1#h` lands on
      `/assets/inventory/compute?q=1#h` for resource cases and is forbidden
      otherwise.
    - **Dashboard links:** asserted as above.
    - **No unauthorised request:** every recorded request satisfies
      `permitted(url, codes)`, including the missing-scope state
      (`has_read_grant: false`) and the disabled-recording state on
      Changes.
- [ ] **Step 2: Run** `bun x vitest run src/components src/views/dashboard` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web per-task gate → PASS.
- [ ] **Step 5: Commit** `feat(web): dashboard overview links and menu matrix in both locales`

### Task 9: Docs and final gates

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/architecture/platform.md`, `docs/workspace-tabs.md`, `docs/testing/inventory.md`
- **Do not delete** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`.
  It stays until PR 8 merges. This plan is deleted only when the operator
  folds its PR.

- [ ] **Step 1: Architecture** (`inventory.md`):
  - An "Overview" subsection under Data scope covers:
    - the route;
    - one snapshot with its tiles and their denominators
      (`in_read_scope` counts read grants only; `whole_account_accounts`);
    - provider narrowing;
    - per-family predicates, with absence meaning outside scope;
    - tag gap rules;
    - the sync and Run-link gate;
    - zero grants running no data statement.
  - Under Permissions: `assets:resource:read` also covers the overview.
  - Under Decisions: the I4 one-snapshot ruling, and the fallback not
    triggered (or the amendment, if Task 4 triggered it).
- [ ] **Step 2: Platform** (`platform.md`, Menus and seed and Application
  shell):
  - the Assets children are now Overview, Inventory and Sync Center;
  - the Inventory default `compute` comes from `defaultSection` and the
    guard redirect;
  - the network type switch sits above the toolbar;
  - the new legacy redirects.
- [ ] **Step 3: Workspace state** (`workspace-tabs.md`):
  - Rewrite the Inventory bullet:
    - the five tabs, with Compute as the default via redirect;
    - the network types and their landing per scope;
    - each type's own in-memory state;
    - the subnet list;
    - the one-shot `?provider=` seed on family lists.
  - Overview: `?provider` in the URL, nothing retained, data cleared on
    scope, identity or provider change.
  - Detail highlighting: subnets, VPCs and firewalls highlight Network, and
    instances highlight Compute. Update the Back targets.
  - The legacy URL table.
  - "For existing installations, run `optimus seed`": it adds
    `assets.overview`, idempotently, preserving IDs.
- [ ] **Step 4: Manual checklist** (`testing/inventory.md`). Add an
  "Overview and Inventory restructure" section, each item with its expected
  outcome:
  - the seven-combination menu matrix in both languages;
  - Overview with resource read only (no sync tile, counts equal list
    totals, accounts counted only with read grants);
  - a conditional reader;
  - provider narrowing;
  - network landing for a firewall-only policy;
  - legacy bookmarks;
  - direct reload of every new path on the embedded server;
  - `optimus seed` on an upgraded database.

  Record these separately from CI evidence.
- [ ] **Step 5: Final gates** (all must pass):
  - `make swag && make swagger-diff` and `go test ./api/docs`;
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, and
    `make test-release` (41 tables, head 28, unchanged);
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run i18n:check`,
    `bun run test`, `bun run build`;
  - the scope gate.

  Before committing, `git status --porcelain` lists only the four docs
  above.
- [ ] **Step 6: Commit** `docs(assets): phase 2 PR 2 overview and inventory restructure`.
  Afterwards `git status --porcelain` is empty.
- [ ] Out of plan scope, recorded separately in an acceptance record: Dev
  acceptance with the Step 4 checklist, after `optimus seed`. Fixture and CI
  evidence never substitute for it.
