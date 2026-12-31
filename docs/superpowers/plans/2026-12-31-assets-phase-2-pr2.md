# Assets Phase 2 PR 2 (Overview and Inventory restructure) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every reader a scoped `/assets/overview` page backed by one
snapshot read, `GET /assets/overview`. Restructure Inventory into
`search | compute | network | databases | changes`, with a network type
switch (`vpcs`, `subnets`, `firewalls`), one-hop legacy redirects and
Dashboard links. No migration; seed only.

**Architecture:** A new package `internal/modules/assets/overview`
(`dto.go` → `repo.go` → `service.go` → `handler.go`) runs one read-only
`REPEATABLE READ` transaction through `history.Repo.ReadTx` (first statement
`clock_timestamp()`, then `SET LOCAL jit = off`). Every tile is read on that
transaction with the bound `as_of`:

- counts and tag gaps come from a new `query.Repo.OverviewCountsTx`, one
  grouped scan per public family under that family's own policy predicate;
- accounts in read scope come from `overview.Repo.ReadAccountsTx`;
- sync comes from a new `runs.Repo.RoundSummaryTx`;
- recent changes and per-kind counts come from a new `history.Repo.RecentTx`;
- facts come from the PR 1 `history.Repo.FactsTx`.

The web side adds the Overview page (seed menu `assets.overview`, the first
Assets child) and replaces the six Inventory tabs with five. The network
section gets an in-page `a-segmented` type switch and a standalone subnet
list. Legacy URLs redirect in one hop, and the resource-backed Dashboard
nodes point at the Overview.

If the 50k budget fails after SQL tuning, the spec's per-family fallback is
built (conditional Task 8). Otherwise it is not built.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, swag. Vue 3, Ant Design
Vue, Vitest, Bun.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`
(approved `41e68ff`), with the rulings in
`.superpowers/sdd/2026-12-29-assets-phase-2/decisions.md`. This plan covers
**PR 2 only**:

- §PR 2 design;
- the PR 2 parts of §Delivery, §Scope rules, §Permissions, menus and i18n,
  §Performance budgets, §Rollout, §Test strategy, §Acceptance criteria and
  §Constraints kept.

The format model is `docs/superpowers/plans/2026-12-30-assets-phase-2-pr1.md`.

**Review.** Revised after the Codex review
`tmp/specs/codex-p2-pr2-plan-review.md`; see [Review resolution](#review-resolution).

**Branching.** Work continues on `feature/assets-phase-2-pr2`, based on the
PR 1 head `ad1e82b` (PR #49, merging to `main` unchanged). This plan is
already committed there; no task commits it again.

**Spec versus current code (verified at `ad1e82b`; resolutions are binding):**

1. **Inventory tabs.** Today there are six tabs, because PR 1 appended
   `changes`, and three tests assert six. PR 2 replaces them with the five
   spec sections.
2. **The inventory root redirect.** `/assets/inventory` does not redirect
   today; it renders the first accessible section in place (`resolveSections`,
   `web/src/hooks/useSectionNav.ts:73-88`). `SectionGroup` gains
   `defaultSection`, and the router guard replaces the base path with
   `/assets/inventory/compute`, keeping query and hash. Other groups are
   unchanged.
3. **The reserved code `assets.overview`.** The generic seed upsert would
   adopt any live row with that code (`internal/seed/seed.go:330-363`).
   That conflicts with the reserved-code rule (spec §Menus).
   - A preflight inside the seed transaction accepts only an identifiable
     built-in row: parent `assets`, path `/assets/overview`, component
     `assets/Overview` and no children.
   - Any other live or soft-deleted (`Unscoped`) `assets.overview` row
     fails with `assets overview menu collision: reconcile reserved menu
     codes before seeding`. The seed transaction rolls back.
   - This follows the precedent of `renameMenuCode`.
4. **The "All changes" link.** It needs microsecond window bounds, which
   the browser cannot rebuild from `as_of`. Add `recent_changes.window
   {since, until}` (`history.Window`). This is additive.
5. **Families outside the scope.** `counts` omits both out-of-scope and
   zero-row families. The Overview reads the current, successful
   `/assets/scope` summary to tell "Outside your data scope" from zero.
   While the summary is pending or failed, no family is labelled either
   way.
6. **"Cells link to the family list filtered by provider".** Family lists
   keep filters in memory. An Overview cell links to the canonical list path
   with a dedicated one-shot URL field `overview_provider=<p>`, so the href
   works in a new tab too.
   - The target list validates and consumes the field once: after
     page-state restoration, and before the account-choice watcher and the
     first list load.
   - It then removes **only** that field by `router.replace`.
   - A public `provider`, other query keys and the hash are never stripped,
     legacy arrivals included.
   - A history-state marker was rejected: Vue Router reports a same-location
     replace as a navigation failure (16) without committing the state, and
     the href omits the marker (Codex r2 reproduction).
7. **The network landing.** It needs the asynchronous scope summary, so the
   network section decides in the component, using the scope owner's
   explicit status (Task 6).
8. **The subnet detail.** It now highlights Network and returns to
   `/assets/inventory/network/subnets`. Validated Search and Changes return
   paths still win.
9. **i18n.** Add `menu.assets.subnets`. `assets.overview.read_separately`
   ships only with the fallback (Task 8).
10. **Breach fallback** (coordinator ruling, `decisions.md`). If the 50k
    gate still fails after SQL tuning, conditional Task 8 builds the spec's
    per-family variant. There is no approval pause, no migration and no
    relaxed budget. A 5k miss is a failed gate.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

### Scope gate

The scope gate applies to every task and includes untracked files.

- PR 2 adds no migration and no permission code.
- The schema head stays `00028`: 41 tables including Goose.
- `codes.go`, `make dump-perms` and `make perm-check` are unchanged.
- The seed and `web/src/test/fixtures/menu-contract.json` change only in
  Task 7.
- Both commands below must succeed with no output:

```bash
git diff --exit-code ad1e82b -- migrations internal/infra/permissions docs/permissions.md scripts/release \
  && test -z "$(git status --porcelain -- migrations internal/infra/permissions docs/permissions.md scripts/release)"
```

### Route and errors

- `GET /api/v1/assets/overview` sits behind `scope.Middleware`, in a nested
  `Group("", requirePermission(permissions.PermAssetsResourceRead))`.
- It writes no audit rows and uses the envelope.
- Validation errors are `40002`. There are no new error codes.

### Parameters

`provider` binds as `*string`:

- absent means every provider;
- `aws`, `aliyun` or `gcp` narrows **every** tile;
- an explicit empty value or any other value is `40002`, before the
  transaction opens.

### Response

JSON names are exact (spec §PR 2 API plus resolution 4).

- **`as_of`** is `history.Instant` (UTC, six fractional digits).
- **`counts_mode`** is `"inline"`. It is `"separate"` only after Task 8.
- **`accounts.in_read_scope`** counts live, provider-narrowed accounts
  covered by at least one **read** grant (`ReadAccountPredicate`).
  - Action-only accounts are not counted.
  - Zero grants give 0 with no SQL.
- **`counts[]`** is `{family, provider, region, live}`.
  - It holds live rows of live accounts, ordered by `query.PublicFamilies`,
    then provider (`aws, aliyun, gcp`, by explicit rank), then region
    ascending.
  - Global rows have `region: ""`.
  - Each family is filtered by its own policy predicate (`network` covers
    `vpc` and `subnet`).
  - A family whose predicate is `FALSE` runs no statement. That family and
    zero-row groups are absent.
  - With `counts_mode: "separate"`, `counts` and `tag_gaps` are `null`
    (omitted), never `[]`.
- **`tag_gaps[]`** is
  `{family, provider, capability, live, unknown?, untagged?}`, one row per
  (family, provider) present in `counts`, summed over regions.
  - `capability` is `string(resource.Capability(provider, family))`.
  - For `supported` pairs, `unknown` counts live rows with
    `tags_observed_at IS NULL`, and `untagged` counts observed rows with
    `tags = '{}'::jsonb`. Both are always present, zeros included.
  - Other capabilities omit both fields.
- **`sync`** is `null` unless the caller holds both `assets:sync:read` and
  `assets:resource:read`, resolved once per request through the shared
  permission cache.
  - Summary SQL runs only with both codes **and** a whole-account predicate
    other than `FALSE`.
  - Otherwise it is `{whole_account_accounts, summary}`, with
    `whole_account_accounts = summary.accounts`.
  - Zero whole-read accounts give `{0, null}`.
- **`recent_changes`** is
  `{window_hours: 24, window: {since, until}, by_kind, items}`.
  - The window is `until = as_of` and `since = as_of − 24 h`, inclusive.
  - `items` holds the newest 10 readable rows, mapped by the PR 1 `toItems`,
    so item `sync` follows the PR 1 gate.
  - `by_kind` counts the **whole** matching relation in the window, with
    no page limit. It has exactly the five offered kinds (`first_seen`,
    `updated`, `missing_sweep`, `reappeared`, `scope_removed`), zeros
    included.
- **`history`** is the PR 1 `HistoryFacts`.

### Zero grants and deleted accounts

- Zero grants run no data statement in the service. Only the clock,
  `SET LOCAL` and the Goose read remain.
- Middleware policy resolution is separate and is not counted.
- Deleted accounts are hidden for everyone, `System()` included.

### Menus and routes

- **Assets children** are, in order:
  - `assets.overview` (`menu.assets.overview`, `/assets/overview`,
    `assets/Overview`, `assets:resource:read`, sort 1);
  - `assets.inventory` (sort 2);
  - `assets.sync` (sort 3).
  Existing rows keep their IDs.
- **Inventory sections** are `search, compute, network, databases, changes`,
  each needing `assets:resource:read`. `/assets/inventory` is replaced by
  `/assets/inventory/compute`.
- **Network types** are `vpcs` and `subnets` (family `network`) and
  `firewalls` (family `firewall`), at
  `/assets/inventory/network/:type(vpcs|subnets|firewalls)`.
- **Legacy URLs** use guarded `beforeEnter` with the target section's meta,
  keep query and hash, and take one hop:

  | From | To |
  |---|---|
  | `/assets/inventory/instances`, `/assets/instances` | `/assets/inventory/compute` |
  | `/assets/inventory/vpcs`, `/assets/vpcs` | `/assets/inventory/network/vpcs` |
  | `/assets/inventory/firewalls`, `/assets/firewalls`, `/assets/security-groups` | `/assets/inventory/network/firewalls` |
  | `/assets/databases` | `/assets/inventory/databases` |
- **Detail URLs** are unchanged. Back goes to the new list paths, unless a
  validated Search or Changes return path is present.
- **The header search box** keeps opening `/assets/inventory/search`.

### Web rules

These carry over the PR 1 lessons and are binding.

- **Requests:**
  - One generation token per async view.
  - Apply a result only while its token, `auth.user?.id`, permission set
    and parameters are still current.
  - Losing `assets:resource:read` clears data at once, with no request.
  - The calling code checks the auth store first; hiding a control is not
    enough.
- **URL:**
  - URL state uses `router.replace`; Overview has no paging.
  - Empty or default values are never written to the URL or sent.
- **Locales:**
  - Locale tests mount with real `en-US` and `zh-CN` messages and a reactive
    locale ref.
  - They assert the rendered, interpolated text.
- **Retained list state:**
  - Only approved in-memory filters and page are retained.
  - `PageSession` is keyed by `route.path`, so each network type keeps its
    own state.

### Environment

1. Check that `colima status`, `docker info` and `kubectl cluster-info` all
   succeed.
2. `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
3. Before **every** direct Go command:
   `export TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache GOLANGCI_LINT_CACHE=$PWD/tmp/lint-cache`.

### Per-task gate

- **Backend:**
  - `make test`;
  - `go vet -tags dbtest ./...`;
  - the full `make test-int`;
  - `GOTOOLCHAIN=go1.25.0 make lint` when the local Go is newer than 1.25.
- **Web**, from `web/`:
  - `bun run lint`;
  - `bun run typecheck`;
  - `bun run i18n:check`;
  - `bun run test`.
- **Route and DTO tasks:** run `make swag` **before** the schema test, then
  `make swagger-diff`.
- **Every task:** the scope gate.

### Test files

- dbtests use `//go:build dbtest`.
- Tests that import `assetstest/historyworld` live in external packages:
  `history_test`, `query_test` and `overview_test`. historyworld imports
  `history` and `query`.
- Real-mount tests (`module.Wire` plus `MountRoutes`) live in `overview_test`.

### Conventions

- Commit only with operator authorization.
- Code comments are in English.

## Review Focus

1. **Stale and unknown network URLs.**
   - `/assets/inventory/network/eips` resolves to the catch-all in the SPA
     and returns 404 from `knownAssetsPage`.
   - `/assets/inventory/vpcs?provider=aws#x` settles on
     `/assets/inventory/network/vpcs?provider=aws#x` after exactly one
     compatibility transition.
   - Tests: Task 6 `legacy URLs take one hop with query and hash` and
     `TestKnownAssetsPageNetworkTypes`.
2. **Scope summary slow, failed or replaced on `/assets/inventory/network`.**
   - No list request is sent before the landing.
   - A failure shows the scope retry and still lands on `vpcs`.
   - A landing from an earlier identity, or from a route already left, is
     dropped.
   - Test: Task 6 `NetworkSection.test.ts` "landing waits, falls back and
     drops stale landings".
3. **Global versus zonal rows.**
   - GCP global rows go under `""`, which renders as "Global".
   - Zonal instances go under their region.
   - Ties at the top-10 cut are ordered by live count descending, then
     region ascending.
   - Tests: Task 2 `TestOverviewCountsRegions` and Task 7 `regionBreakdown`.
4. **Tag evidence edge rows.**
   - An observed `{}` row counts as `untagged`.
   - An unobserved row with stale tags counts as `unknown`.
   - Deleted rows and rows of deleted accounts are never counted.
   - Test: Task 2 `TestOverviewCountsTagEvidence`.
5. **Garbage `provider` on the Overview URL.**
   - The UI removes it by replace and requests without it.
   - The server returns `40002`.
   - Tests: Task 3 `TestOverviewProviderParam` and
     `TestOverviewRouteProviderBinding`, and Task 7 "drops an invalid
     provider".

---

### Task 1: Snapshot helpers: `RoundSummaryTx` and `history.RecentTx`

**Files:**
- Modify: `sync/runs/summary.go`, `sync/runs/summary_dbtest_test.go`, `history/repo.go` (+ unlimited count statement on `changeRelation`)
- Create: `history/recent.go`, `history/recent_dbtest_test.go` (`package history_test`)

**Interfaces:**
- Produces (`runs`):

  ```go
  // RoundSummaryTx derives at atValue(asOf) on tx. Without a whole-account read it returns
  // &RoundSummary{AsOf: asOf} and runs no SQL.
  func (r *Repo) RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*RoundSummary, error)
  ```

  `RoundSummary` keeps its outer `Now` fast path (`summary.go:87-94`, one
  clock statement). Only the populated path opens `roundsReadTx` and
  delegates to `RoundSummaryTx`.
- Produces (`history`):

  ```go
  const RecentWindow = 24 * time.Hour
  const RecentSize = 10
  var OfferedKinds = []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed"}
  type RecentChanges struct {
      WindowHours int `json:"window_hours"`; Window Window `json:"window"`
      ByKind map[string]int64 `json:"by_kind"`; Items []ChangeItem `json:"items"` // never null
  }
  func (r *Repo) RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, provider string) (RecentChanges, error)
  ```

  `RecentTx` builds `f := ListFilter{SinceRaw: &since, UntilRaw: &until,
  Provider: provider, Direction: DirectionOlder, Size: RecentSize}`. The
  bounds are UTC microseconds. It calls `NormalizeWindow(&f, asOf)` on the
  caller's copy, as `history/service.go:44-59` does, before both reads:
  `ListChangesTx(…, f)` and the count. The count uses the same
  `newChangeRelation(g, f)` without per-branch or merge limits, grouped by
  kind. If `newChangeRelation` returns `ok == false`, it returns zeros and
  runs no statement.

- [ ] **Step 1: Write the failing round-summary dbtests** (`summary_dbtest_test.go`)
  - `TestRoundSummaryTxExpiryBoundary` covers an open successful head with
    one unfinished unit. Each case runs inside its own `db.SnapshotTx`
    with an explicit `asOf`:
    - `RoundSummaryTx` at `expiry − 1µs` is in the `running` bucket;
    - at `asOf == expiry` it is in `partial`;
    - a separate interrupted planning head at its expiry is in `failed`
      (`sync/runs/expiry.go:69-70`, `rounds.go:310-317`).
  - `TestRoundSummaryTxScopes` uses fixed expected buckets, not a
    comparison with `RoundSummary`:
    - `System()`;
    - a two-account whole grant;
    - split grants on one account, giving zero whole accounts;
    - `provider=aliyun`.
    For zero whole accounts, the result is `AsOf` equal to the bound value,
    with zero counts, and no captured statement at all.
  - `TestRoundSummaryScope` stays as is (one clock statement on the outer
    zero path).
- [ ] **Step 2: Write the failing recent-changes dbtests** (`recent_dbtest_test.go`)
  The snapshot only learns its clock inside the read-only transaction, so
  the test fixes its own instant first:
  - Capture a fixed microsecond instant `T`: the database clock read
    beforehand, truncated to µs.
  - Then seed and commit, through `w.InsertChange` (recorded in
    `w.Changes`):
    - 14 rows in `(T − 24h, T)` on A, L and G, covering every offered kind;
    - three rows sharing one `observed_at`;
    - on A with a whole grant, rows at exactly `T − 24h` and exactly `T`
      (both inclusive), and at `T − 24h − 1µs` and `T + 1µs` (both
      outside);
    - one `account_deleted` row on C.
  - Then call `RecentTx(…, asOf = T, …)` inside a **subsequent**
    `history.Repo.ReadTx`, passing `T` rather than the transaction clock.
  - Rows beyond the top ten are checked through histogram deltas against a
    second fixture without the four boundary rows.
  - Production clock propagation (`asOf` equal to the transaction clock)
    is tested separately in Task 3.

  The tests:
  - `TestRecentMatchesOracle`, for every `w.Matrix()` case:
    - `Items` IDs equal the first 10 of `historyworld.Oracle(t, w, g, f, asOf)`,
      called with the same `SinceRaw`/`UntilRaw`, `DirectionOlder` and
      provider;
    - `ByKind` equals the per-kind tally of the **full** oracle list;
    - the System() case has more than 10 visible rows;
    - both inclusive endpoint rows are counted and both outside rows are
      not, read from the histogram delta for the whole-grant case;
    - the ties are ordered as in PR 1;
    - `ByKind` has exactly the five keys.
  - `TestRecentProviderNarrows`: with `provider=aliyun`, items and counts
    are Aliyun-only.
  - `TestRecentZeroGrantsNoStatement`: no `assets_changes` or
    `cloud_accounts` statement is captured.
  - `TestRecentWindowEcho`: `Window.Until == T`, `Window.Since == T − 24h`
    and `WindowHours == 24`.
- [ ] **Step 3: Run** the new tests and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestRoundSummary'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/history -run 'TestRecent'
  ```

  Expected: FAIL.
- [ ] **Step 4: Implement** both helpers.
- [ ] **Step 5: Run** the Step 3 commands, the full history and runs
  suites, and the per-task gate. Expected: PASS.
- [ ] **Step 6: Commit** `feat(assets): snapshot round summary and recent changes`

### Task 2: Overview counts and tag gaps in `query`

**Files:**
- Create: `query/overview.go`, `query/overview_dbtest_test.go` (`package query_test`)

**Interfaces:**

```go
type FamilyRegionCount struct {
    Family, Provider, Region string
    Live, Unknown, Untagged  int64
}
func (r *Repo) OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]FamilyRegionCount, error)
// One family, for the fallback (Task 8) and for the per-family statements themselves.
func (r *Repo) OverviewFamilyCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, provider string) ([]FamilyRegionCount, error)
```

**Statement:** one statement per family, shaped as

```sql
SELECT provider, region, count(*) AS live,
       count(*) FILTER (…) AS unknown,
       count(*) FILTER (…) AS untagged
FROM (<family union>) assets
WHERE deleted_at IS NULL AND <g.Predicate(fam)>
GROUP BY provider, region
```

The aliases are required so that GORM maps the columns. Sort with
`array_position(ARRAY['aws','aliyun','gcp'], provider), region`.
`OverviewCountsTx` loops over `PublicFamilies` and skips any family whose
predicate is `FALSE`.

- [ ] **Step 1: Write failing dbtests** (on `historyworld.Build`).
  - `TestOverviewCountsEqualListTotals`: for every `w.Matrix()` case and
    every provider in `{"", aws, aliyun, gcp}`, the per-family sum of
    `Live` equals the `total` of the matching list call with
    `Filter{Provider, Page:1, Size:1}`. The list calls are
    `ListInstances`, `ListVPCs`, `ListSubnets` (standalone, orphaned rows
    included), `ListFirewalls` and `ListDatabases`. A `FALSE` family is
    absent.
  - `TestOverviewCountsRegions`:
    - GCP VPCs and firewalls fall under `Region ""`;
    - GCP zonal instances fall under their region;
    - two AWS regions give two rows.
  - `TestOverviewCountsTagEvidence` seeds through `SeedFor`:
    - one supported pair with an observed `{}` row, an unobserved row with
      `{"a":"b"}` and an observed tagged row gives `Unknown = 1`,
      `Untagged = 1`;
    - a soft-deleted row and a row of C are absent under `System()`.
  - `TestOverviewCountsZeroGrants`: an empty result and no captured
    statement.
- [ ] **Step 2: Run** the tests and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run TestOverviewCounts
  ```

  Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped overview counts and tag gaps`

### Task 3: Overview API: package, wiring, Swagger, snapshot and route gates

**Files:**
- Create in `overview/`:
  - `dto.go`, `repo.go`, `service.go`, `handler.go`;
  - `service_test.go`, `handler_test.go` (`package overview`);
  - `snapshot_dbtest_test.go`, `routes_dbtest_test.go` (`package overview_test`).
- Create: `api/docs/overview_schema_test.go`.
- Modify: `module/wire.go` and the generated Swagger files.

**Interfaces:**
- Consumes:
  - from Task 1: `runs.Repo.RoundSummaryTx` and `history.Repo.RecentTx`;
  - from Task 2: `query.Repo.OverviewCountsTx`;
  - from PR 1: `history.Repo.ReadTx` and `FactsTx`, and the types
    `CallerCodes`, `PermissionLookup`, `Instant` and `FactsConfig`.
- Produces (`dto.go`; every `Instant` field carries
  `swaggertype:"string" format:"date-time"`):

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
      AsOf history.Instant `json:"as_of"`; CountsMode string `json:"counts_mode" enums:"inline,separate"`
      Accounts AccountsTile `json:"accounts"`
      Counts []CountRow `json:"counts" extensions:"x-nullable"`; TagGaps []TagGapRow `json:"tag_gaps" extensions:"x-nullable"` // [] inline, null separate
      Sync *SyncTile `json:"sync" extensions:"x-nullable"`
      RecentChanges history.RecentChanges `json:"recent_changes"`; History history.HistoryFacts `json:"history"`
  }
  ```

- Produces (`repo.go`, `service.go`, `handler.go`):

  ```go
  func NewRepo(db *gorm.DB) *Repo
  func (r *Repo) ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error) // FALSE → 0, no SQL
  type Deps struct {
      Snapshot interface{ ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error }
      Counts   interface {
          OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]query.FamilyRegionCount, error)
          OverviewFamilyCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, provider string) ([]query.FamilyRegionCount, error) // Task 8
      }
      Accounts interface{ ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error) }
      Rounds   interface{ RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*runs.RoundSummary, error) }
      History  interface {
          RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes history.CallerCodes, asOf time.Time, provider string) (history.RecentChanges, error)
          FactsTx(ctx context.Context, tx *gorm.DB, cfg history.FactsConfig, asOf time.Time) (history.HistoryFacts, error)
      }
      Facts history.FactsConfig
  }
  func NewService(d Deps) *Service
  func (s *Service) Get(ctx context.Context, q Query, codes history.CallerCodes) (*Response, error) // g read once from ctx
  func toTiles(rows []query.FamilyRegionCount) ([]CountRow, []TagGapRow) // pure
  // The handler depends on this interface (the real *Service implements it), so handler tests use a recording fake.
  type overviewService interface { Get(ctx context.Context, q Query, codes history.CallerCodes) (*Response, error) }
  func NewHandler(svc overviewService) *Handler
  func (h *Handler) SetPermissionLookup(lookup history.PermissionLookup)
  func (h *Handler) SetLogger(logger *slog.Logger)
  func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc) // GET /overview
  ```

- **Wiring** (`module/wire.go`):
  - One `historyRepo` is shared by the history service and the overview
    service.
  - `Counts` is `query.NewRepo(in.DB)`, `Accounts` is
    `overview.NewRepo(in.DB)` and `Rounds` is the configured `runsRepo`.
  - The handler gets `SetLogger(in.Logger)` in `Wire`, and
    `SetPermissionLookup(cache.Get)` in `MountRoutes` before `Mount`.
  - Codes resolve like `history.Handler.callerCodes`. On lookup failure the
    caller has neither code, and the handler logs
    `assets.overview.permission_lookup_failed` without the error text.

- [ ] **Step 1: Write failing unit tests**
  - `service_test.go`, using fakes:
    - `TestToTiles`:
      - two regions of one pair give one gap row with summed values;
      - supported pairs with zeros keep `Unknown` and `Untagged` non-nil;
      - GCP non-applicable pairs leave them nil, and the marshalled JSON has
        no `unknown`/`untagged` keys.
    - `TestSyncTileGate`:
      - with `SyncRead` absent, `Sync` is nil and `Rounds` is never called;
      - with both codes, 0 accounts give `{0, nil}` and 5 give `{5, summary}`.
    - `TestOverviewProviderParam`:
      - an absent provider is OK;
      - `""`, `"azure"` and `"AWS"` are `40002` before `ReadTx`;
      - every dependency receives the same provider.
    - `TestOverviewSameTxAndInstant` uses the real `Service` with recording
      dependencies:
      - every dependency receives the identical `tx` that `ReadTx` yielded,
        `FactsTx` and the zero-grant branches included;
      - methods that take `asOf` receive that `asOf`;
      - `Rounds` is called only with both codes and a whole-account
        predicate other than `FALSE`.
  - `handler_test.go`, `TestOverviewHandlerCodes`. Each combination is
    checked through a fake service that records the codes it received:
    - only `assets:resource:read` gives no `SyncRead`;
    - only `assets:sync:read` is impossible here (403 on the route);
    - both codes give both;
    - a failed lookup gives neither code and logs no error text.
- [ ] **Step 2: Write the failing snapshot dbtest** (`snapshot_dbtest_test.go`)
  `TestOverviewSnapshot` wraps `Deps.Accounts` with a test-local decorator.
  That read runs in both variants. After the inner call, the decorator
  commits the following from another connection:
  - a live instance on A;
  - a change row **backdated** to `asOf − 1h` on A;
  - a closed complete round head that moves A from `partial` to `complete`;
  - a new live AWS account covered by the existing all-account grant, with
    one instance, which changes `in_read_scope`, the summary denominator and
    its `missing` bucket. A policy insert would not do this, because the
    service uses grants already resolved in `ctx`.

  The first response equals pre-written expected values exactly: counts,
  `in_read_scope`, the summary buckets, the recent IDs and `by_kind`. A
  second call with the same `ctx` equals the updated expected values.
  Grant re-resolution after a policy change is tested over separate HTTP
  requests in Step 3.

  On the populated path, the statements captured for one `Get` start with
  exactly one `clock_timestamp()` and one `SET LOCAL jit = off`. The
  transaction is read-only `REPEATABLE READ`: assert
  `current_setting('transaction_isolation')` and `transaction_read_only`
  through the decorator.
- [ ] **Step 3: Write the failing real-mount dbtests** (`routes_dbtest_test.go`)
  `newRouteEnv` follows `history/routes_dbtest_test.go:53-66`, with
  `module.Wire` and `MountRoutes`. The world is `historyworld.Build` plus:
  - a second live Aliyun account M with positive and hidden rows (tagged
    `env=prod` against `env=dev`);
  - rounds on A and B, using closed heads as in
    `sync/runs/rounds_dbtest_test.go`;
  - extra last-24-hour change rows, including sync-sourced rows on A.

  Every assertion compares exact values computed in the test from plain
  SQL and the oracle, never just "non-empty".
  - `TestOverviewRouteEqualities`, for these users and providers:
    - users: whole on A; split grants on A; a conditional instance grant
      on M; action-only on L with read on A; zero grants;
    - providers: absent and `aliyun`;
    - each user is checked with resource only and with both codes;
    - assert the counts, tag gaps, `in_read_scope`, `sync`, the 10 newest
      IDs and `by_kind`.
  - `TestOverviewRouteHiddenRowsInvisible`: delete M's hidden rows, then call
    again.
    - First, check every clock-derived field against its own response
      instant: `as_of`, the `recent_changes.window`,
      `history.retention_horizon` (180-day retention) and the nested
      `sync.summary.as_of`.
    - Then compare the stable fields, which must be unchanged.
    - HTTP users are real principals: the all-account user is a real
      all-account policy. `System()` is exercised at the service boundary
      only.
  - `TestOverviewRouteGrantReResolution`: add a read policy for L between
    two HTTP requests. The second request's `in_read_scope` and counts
    include L.
  - `TestOverviewRouteItemSync`: `items[].sync` is present exactly on
    sync-sourced rows for a user who holds both codes and a single
    whole-account grant on that row's account. It is absent for every
    other user.
  - `TestOverviewRouteZeroGrants`: the service-captured statements are
    only the clock, `SET LOCAL` and the Goose read. The middleware's policy
    resolution is excluded by capture timing.
  - `TestOverviewRouteDeletedAccountHidden`: nothing of C appears for the
    real all-account user. The `System()` case belongs in the service-level
    test (`TestOverviewSameTxAndInstant` fixture), not over HTTP.
  - `TestOverviewRouteProviderBinding`:
    - `?provider=` and `?provider=azure` give `400` with `40002`;
    - absent and `gcp` give `200`;
    - a user without `assets:resource:read` gets `403`.
- [ ] **Step 4: Write the failing schema test**
  `api/docs/overview_schema_test.go` `TestSwaggerOverviewSchema` checks:
  - `/assets/overview` has a `provider` parameter with enum
    `aws,aliyun,gcp`;
  - `counts_mode` has enum `inline,separate`;
  - `counts`, `tag_gaps`, `sync` and `sync.summary` are `x-nullable`;
  - `unknown` and `untagged` are not required;
  - `recent_changes.window.since` has format `date-time`.
- [ ] **Step 5: Run** the tests and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/overview
  go test -tags dbtest -race -count=1 ./internal/modules/assets/overview
  ```

  Expected: FAIL.
- [ ] **Step 6: Implement** the package and its annotations.
- [ ] **Step 7: Generate Swagger**, then run the schema test and the diff:

  ```bash
  make swag
  go test -count=1 ./api/docs -run TestSwaggerOverviewSchema
  make swagger-diff
  ```

- [ ] **Step 8: Run** the Step 5 commands and the per-task gate. Expected: PASS.
- [ ] **Step 9: Commit** `feat(assets): overview read in one snapshot`

### Task 4: PR 2 overview measurements and the variant decision

**Files:**
- Create:
  - `tests/perf/overview_perf_dbtest_test.go` (`//go:build dbtest`, skipped
    unless `OPTIMUS_PERF=1`);
  - `tests/perf/overview_decision.go` and `tests/perf/overview_decision_test.go`
    (no build tag).
- Modify:
  - `tests/perf/history_perf_dbtest_test.go`: `seedHistory` becomes
    `seedHistoryN(t, gdb, live int)`, and `seedHistory` calls it with
    50,000;
  - `tests/perf/rounds_perf_dbtest_test.go`: extract
    `insertRounds(t, gdb, accountIDs []uint64)`, binding the IDs as one
    `pq`-style `?::bigint[]` array value, not a GORM-expanded slice;
    `seedRounds` keeps its behaviour;
  - `docs/architecture/inventory.md`: add a "Phase 2 PR 2 measurements"
    table.

**Interfaces:**

```go
// overview_decision.go (pure)
type OverviewVariant string // "inline" | "separate"
// Decide: any 5k p95 > 300ms → error (failed gate); 50k p95 > 1.5s (max over scopes, after tuning) → "separate"; else "inline".
func DecideOverviewVariant(p95By5k, p95By50k map[string]time.Duration) (OverviewVariant, error)
```

- [ ] **Step 1: Write the decision test.** `overview_decision_test.go`
  `TestDecideOverviewVariant` uses synthetic values:
  - every scope within budget at both sizes gives `inline`;
  - one 50k scope at 1.5 s + 1 ms gives `separate`;
  - exactly 1.5 s gives `inline`;
  - one 5k scope at 301 ms gives an error.

  Run it with `go test -count=1 ./tests/perf -run TestDecideOverviewVariant`
  and confirm it fails, implement `DecideOverviewVariant`, then rerun it and
  confirm it passes.
- [ ] **Step 2: Parameterize the history model.** `seedHistoryN` derives
  these from `live` together:
  - the live/deleted ID boundary, which replaces the hard-coded `499`
    and `49999`;
  - the cascade IDs;
  - the concentrated A1/R1 updates;
  - the general update modulus.

  `updated` rows reference live IDs only. The `first_seen` modulus stays
  PR 1's rule, written as `live + histDeleted − 1`, which is `139999` at
  50k. Some first sightings therefore keep pointing at now-deleted assets,
  exactly as in PR 1 (for example day 179, group 0, slot 5 → ID 89,502).

  `seedHistoryN(50000)` must reproduce PR 1's model exactly: the
  `assertModel` checks are unchanged and `TestPerfHistory` gives identical
  oracle IDs. At both sizes, assert that every change row joins a current
  (live or soft-deleted) asset row and that the A1/R1 concentration holds.
- [ ] **Step 3: Seed the combined model.** For each N in {5,000, 50,000},
  on its own database and outside timing:
  - run `seedHistoryN(N)` on 20 AWS accounts × 5 regions;
  - run `insertRounds` on the same 20 accounts;
  - run `VACUUM ANALYZE` and `CHECKPOINT`.
- [ ] **Step 4: Time `Service.Get`.** Each case calls
  `Get(scope.WithGrants(ctx, sc.g), overview.Query{}, sc.codes)` 30 times,
  for each scope in `historyModel.scopes()`. Before timing, assert the
  exact expected values for that scope:
  - **System() and all accounts with both codes:**
    - 20 read accounts and 5N live rows;
    - `sync.summary.accounts = 20`.
  - **All accounts, resource only:**
    - 20 read accounts and 5N live rows;
    - `sync == nil`;
    - no item carries `sync`.
  - **A1 conditional:**
    - one read account;
    - exactly N/100 instances, N/20 VPCs and N/20 subnets, with no other
      family present;
    - `sync == {0, null}` with both codes.
  - **Every positive scope:** the tag-gap sums, the 10 newest IDs and
    `by_kind` equal a plain-SQL oracle evaluated at **that response's**
    window.

  Zero grants are timed and reported separately, never as a positive case.

  | Case | Budget (p95, plain run) |
  |---|---|
  | `GET /overview`, combined model N = 5,000, each scope | ≤ 300 ms |
  | `GET /overview`, combined model N = 50,000, each scope | ≤ 1.5 s (gate) |
- [ ] **Step 5: Capture actual plans.**
  - Install the PR 1 capture with typed `Vars`. Classify statements by a
    new role function into: one family scan per in-scope family, account
    count, summary (only with both codes), recent page, histogram and
    facts.
  - Require that inventory before any replay, failing on a missing or
    unknown statement.
  - Replay each statement with its captured variables, including the
    original clock, through `ConnPool.QueryContext` inside
    `history.Repo.ReadTx`. Compare the decoded results with the service
    response.
  - Run `explainTx` on every expected statement outside timing.
  - Name the slowest statement per scope.
- [ ] **Step 6: Run both variants.**

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr2-plain go test -tags dbtest -count=1 -timeout 3h ./tests/perf/ -run TestPerfOverview -v
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr2-race go test -tags dbtest -race -count=1 -timeout 4h ./tests/perf/ -run TestPerfOverview -v
  ```

  The plain run enforces the budgets; the race run only reports. The
  evidence must show `--- PASS`.
- [ ] **Step 7: Apply the decision.** Call `DecideOverviewVariant` on the
  plain results:
  - On a breach, first change only the SQL shape (Tasks 1–3 tests
    unchanged; no index, no relaxed budget) and rerun the plain gate.
  - `inline`: Task 8 is skipped.
  - `separate`: a tuned inline 50k miss is itself the recorded decision.
    Task 8 runs after Task 7, and its final plain PASS on the separate
    variant is the gate. Both original budgets and the 5k gate still apply.
  - Error (a 5k miss): the gate failed. Fix the SQL; there is no fallback.
- [ ] **Step 8: Record** in `inventory.md`:
  - p50 and p95 per N and scope;
  - the environment: PostgreSQL 17-alpine defaults, 4 CPU / 6 GiB Colima,
    warm buffers, 30 iterations, p50 = 16th sample, p95 = 29th sample;
  - the plan notes and the chosen variant.
- [ ] **Step 9: Run** the per-task gate. Expected: PASS.
- [ ] **Step 10: Commit** `test(assets): phase 2 PR 2 overview measurements`

### Task 5: List seams and the standalone subnet list

**Files:**
- Create: `web/src/views/assets/subnets/List.vue`, `web/src/views/assets/subnets/__tests__/List.test.ts`
- Modify:
  - `web/src/hooks/use-asset-filters.ts`, `web/src/hooks/use-asset-filters.test.ts`
  - `web/src/views/assets/components/AssetFilters.vue`
  - `web/src/views/assets/components/use-asset-list.ts`, `web/src/views/assets/components/use-asset-list.test.ts`

**Interfaces:**

```ts
// use-asset-filters.ts
export interface AssetFiltersOptions { /* existing */; tagFilters?: boolean; seedProvider?: () => Provider | undefined } // tagFilters default family !== 'subnet'
// seedProvider is read once, right after usePageState restores the filters and before the immediate account-choice
// watcher (use-asset-filters.ts:145-166); a value resets filters to { provider } and page to 1.
// controller gains readonly tagFilters: boolean; AssetFilters.vue uses it instead of family !== 'subnet'
// use-asset-list.ts
export const overviewProviderParam = 'overview_provider'
// Valid value (aws|aliyun|gcp) of the one-shot field; anything else → undefined.
export function readOverviewProvider(query: LocationQuery): Provider | undefined
// The query without overview_provider, or undefined when the field is absent (no replace).
export function withoutOverviewProvider(query: LocationQuery): LocationQuery | undefined
export function useResourceList<T>(family: AssetFamily, fetcher, extraFields?) // passes tagFilters: true
```

**Handoff rule** (preamble 6).
- `useResourceList` passes `seedProvider: () => readOverviewProvider(route.query)`
  to `useAssetFilters`, so the value is applied before the account watcher
  and the first list load.
- Afterwards `router.replace({ path, query: withoutOverviewProvider(query), hash })`
  removes only that field. An invalid value is removed without seeding.
- A same-path navigation that adds the field applies it the same way: a
  watcher on `route.query.overview_provider` resets filters and page,
  reloads once, then replaces.
- The consumed history entry no longer carries the field, so Back and
  Forward never re-seed. A reload starts a fresh workspace with default
  filters (`docs/workspace-tabs.md`).

**List access.** `useListData` sends no request and clears its rows when
the caller lacks `assets:resource:read`. It drops results when
`auth.user?.id` or the permission set changes.

**`subnets/List.vue`.**
- It calls `useResourceList<SubnetSummary>('subnet', p => api.listStandaloneSubnets(p))`.
- The columns are provider, account, project, location, region, one
  localized **Zone** column (`zone`, falling back to `availability_zone`),
  native ID (linked to `assets.subnets.detail`), name, network ref, CIDR
  blocks, tags, last seen and deleted.

- [ ] **Step 1: Write failing tests**
  - `use-asset-filters.test.ts`: `tagFilters` defaults to false for
    `subnet` and true elsewhere; an explicit true wins.
  - `use-asset-list.test.ts`:
    - `readOverviewProvider`: `{overview_provider:'gcp'}` gives `'gcp'`;
      `'azure'`, `''` and an array give `undefined`.
    - `withoutOverviewProvider({overview_provider:'gcp', provider:'aws', x:'1'})`
      gives `{provider:'aws', x:'1'}`; `{}` gives `undefined`.
    - A mounted list (router with web-style memory history) at
      `/assets/inventory/compute?overview_provider=aws&x=1#h`, with restored
      `{region:'r1'}` and page 3:
      - the first list request is exactly `{provider:'aws', page:1, size:20}`;
      - the first account request uses `provider: 'aws'` and no earlier
        account request was sent;
      - the settled URL is `/assets/inventory/compute?x=1#h`.
    - A fresh tab is a new small test router and Pinia opened at the
      literal canonical href `/assets/inventory/compute?overview_provider=gcp`.
      It requests `provider:'gcp'`. This test does not import
      `familyListLink`, which does not exist until Task 7.
    - A same-path navigation adding `overview_provider=aliyun` applies it
      once.
    - Edit a filter and the page after consumption, navigate away, then
      Back and Forward: the edited filter and page are kept and nothing is
      re-seeded.
    - A reload after consumption starts with default filters.
    - A public `?provider=aws` is ignored by the list and kept in the URL.
    - Without `assets:resource:read`, nothing is requested.
    - An identity swap with the same codes drops a late result.
  - `subnets/__tests__/List.test.ts`:
    - the first request is `{page:1,size:20}`;
    - the tag trio is sent;
    - rows link to `/assets/subnets/aws:subnet:5`;
    - an orphaned subnet shows "—" for its network;
    - one Zone heading appears per locale, in en-US and zh-CN;
    - a late response after a filter change is dropped;
    - revoking the permission clears rows without a request.
  - The nested `VPCSubnets.test.ts` is unchanged: it still has no tag
    filters.
- [ ] **Step 2: Run** the tests and confirm they fail.

  ```bash
  bun x vitest run src/hooks src/views/assets/components src/views/assets/subnets
  ```

  Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): standalone subnet list and provider handoff seam`

### Task 6: Inventory restructure: sections, network types, redirects, landing, allowlist

**Files:**
- Create: `web/src/views/assets/NetworkSection.vue`, `web/src/views/assets/__tests__/NetworkSection.test.ts`
- Modify:
  - `web/src/views/assets/scope.ts`
  - `web/src/views/assets/sections.ts`
  - `web/src/views/assets/Inventory.vue`
  - `web/src/hooks/useSectionNav.ts`
  - `web/src/router/guards.ts`
  - `web/src/router/static-routes.ts`
  - `web/src/views/assets/components/AssetDetail.vue`
  - `web/src/locales/{en-US,zh-CN}.json` (adds `menu.assets.compute` "Compute",
    `menu.assets.network` "Network" and `menu.assets.subnets` "Subnets")
  - `internal/infra/webui/webui.go`, `internal/infra/webui/webui_test.go`
  - the tests asserting six tabs or old paths: `Inventory.test.ts`,
    `AppHeader.test.ts`, `AppHeader.reveal.test.ts`, `static-routes.test.ts`,
    `guards.test.ts`, `AssetDetail.test.ts`, and the tab and landing
    expectations in `AppSidebar.menu-matrix.test.ts`

**Interfaces:**

```ts
// scope.ts: the owner gets the status it provides.
export function provideAssetsScopeState(): { scope: Readonly<Ref<AssetsScopeSummary | null>>; status: AssetsScopeStatus }
export function provideAssetsScope() // unchanged signature: provideAssetsScopeState().scope
// status.retry() and a new status.refresh() reload the summary under a new generation.
// sections.ts
export const inventorySections = [search, compute, network, databases, changes] // each { key, label: 'menu.assets.<key>', permissions: ['assets:resource:read'] }
export const networkTypes = [
  { key: 'vpcs', label: 'menu.assets.vpcs', family: 'network' },
  { key: 'subnets', label: 'menu.assets.subnets', family: 'network' },
  { key: 'firewalls', label: 'menu.assets.firewalls', family: 'firewall' },
] as const
export type NetworkType = typeof networkTypes[number]['key']
export const sectionFamilies: Partial<Record<string, string>> = { compute: 'instance', databases: 'database' }
export function networkLanding(families: readonly string[] | null): NetworkType // first in-scope type, else 'vpcs'
// useSectionNav.ts
export interface SectionGroup { /* existing */; defaultSection?: string } // inventory: 'compute'
// detailSection: { instances: 'compute', vpcs: 'network', subnets: 'network', firewalls: 'network' }
// AssetDetail listPathByFamily: instance → /assets/inventory/compute; vpc|subnet|firewall → /assets/inventory/network/<type>;
// database → /assets/inventory/databases. A validated detailReturnPath still wins.
```

**Routes** (`static-routes.ts`):
- The sections map produces `assets/inventory/{search,compute,network,databases,changes}`.
- Add `assets/inventory/network/:type(vpcs|subnets|firewalls)`, named
  `assets.inventory.network.type`, rendering `Inventory.vue` with meta
  `{ ...sectionRouteMeta(network), assetsSection: 'network' }`.
- Legacy records follow the Global table. Each uses
  `sectionRouteMeta(<target>)` and a `beforeEnter` returning
  `{ path, query, hash, replace: true }`.
- Legacy names are `assets.inventory.{instances,vpcs,firewalls}.compatibility`
  and the existing `assets.<legacy>.compatibility`.

**Guard.** After the `sectionGroup` check: if `to.path`, without a trailing
slash, equals `base`, and `defaultSection` can open, return
`{ path: base + '/' + defaultSection, query, hash, replace: true }`.

**`Inventory.vue`.**
- `compute` renders `Instances`.
- `network` always renders `<NetworkSection>`, which owns its own no-scope
  state.
- `familyOutOfScope` uses `sectionFamilies`.

**`NetworkSection.vue`.**
- **Type switch:**
  - An `a-segmented` with the three types is always rendered, including in
    the excluded and no-grant states.
  - Selecting a type pushes `/assets/inventory/network/<type>`.
- **Landing, when `type` is absent:**
  - While the scope is pending, show a spinner and send no list request.
  - On success, `router.replace` to `networkLanding(families)`. With no
    eligible family, `has_read_grant === false` included, that is `vpcs`
    (spec §Menus: "else the first type"). The excluded or no-scope state
    then renders below the switch, with the scope hint and no list call.
  - On failure, show the `assets.search.scope_failed` alert with retry,
    then `router.replace` to `vpcs`.
  - A landing whose generation, identity, permission set or route changed
    is dropped.
- **A direct type URL:**
  - While the scope is pending, the list is not mounted.
  - If the fetched summary excludes the type's family, show
    `assets.scope.family_none` and the link, with no list and no request.
  - If the summary failed, show the retry alert above the mounted list;
    the server still scopes the rows.
  - Otherwise mount `VPCs`, `Subnets` or `Firewalls`.

**`knownAssetsPage`.** Add these paths:
- `/assets/overview` (3 parts);
- `/assets/inventory/{compute,network}` (4 parts);
- `/assets/inventory/network/{vpcs,subnets,firewalls}` (5 parts).

Keep every legacy shape.

- [ ] **Step 1: Write failing route and landing tests**
  - `static-routes.test.ts`, "legacy URLs take one hop with query and hash":
    - For each table row, push `from + '?provider=aws#h'` through
      `installGuards` after bootstrap, with real dynamic routes from the
      contract.
    - The settled URL is `to + '?provider=aws#h'`.
    - A global `beforeEach`, installed after bootstrap, records matched
      legacy records (`to.name` ending in `.compatibility`). Exactly one is
      recorded, and the settled URL is the target. The rendered target
      section is checked in the unmocked mounted workspace (Task 6 Step 5)
      and in the Task 9 matrix, because this suite mocks `Inventory.vue`.
      `afterEach` is not used: chained `beforeEnter` redirects fire it once.
    - Without `assets:resource:read` the result is `forbidden`.
  - `static-routes.test.ts`, route resolution:
    - `/assets/inventory/network/subnets` resolves to
      `assets.inventory.network.type`;
    - "unknown network type is the catch-all": `/assets/inventory/network/eips`
      resolves to `catchall`.
  - `guards.test.ts`:
    - `/assets/inventory?x=1#h` becomes `/assets/inventory/compute?x=1#h`
      by replace;
    - `/assets/sync` behaviour is unchanged.
  - `NetworkSection.test.ts`, "landing waits, falls back and drops stale
    landings":
    - while pending, no list API call is made;
    - families `['firewall']` land on firewalls;
    - all families land on vpcs;
    - `['instance']` lands on vpcs, rendering the `family_none` text in
      both locales, with no request and the switch still clickable;
    - `has_read_grant: false` lands on vpcs and shows the no-scope text,
      with the switch kept and no list call;
    - a failure shows a retry and lands on vpcs;
    - a delayed success or error after the user pushed compute does not
      replace;
    - an identity swap with the same codes discards the old summary;
    - revocation while pending sends nothing;
    - unmount while pending applies nothing.
  - `NetworkSection.test.ts`, direct type URLs:
    - `/network/firewalls` with a pending scope issues no request until it
      resolves;
    - the scope excluding `firewall` gives no request at all.
  - `webui_test.go`, `TestKnownAssetsPageNetworkTypes`:
    - the new paths and the legacy `/assets/inventory/{vpcs,firewalls,instances}`
      are known;
    - these return 404: `/assets/inventory/network/eips`,
      `/assets/inventory/network/vpcs/x`, `/assets/overview/x` and
      `/assets/inventory/compute/x`.
  - `TestAssetsPagesServeSPAShell` gains every new path.
- [ ] **Step 2: Run** the route and landing tests and confirm they fail.

  ```bash
  bun x vitest run src/router src/views/assets/__tests__/NetworkSection.test.ts
  go test -race -count=1 ./internal/infra/webui
  ```

  Expected: FAIL.
- [ ] **Step 3: Implement** the sections, scope state, routes, guard,
  `NetworkSection.vue`, the allowlist and the locale keys.
- [ ] **Step 4: Run** the Step 2 commands. Expected: PASS. This is the
  route/landing green boundary.
- [ ] **Step 5: Write failing mounted-workspace tests**
  - `Inventory.test.ts`:
    - five tabs, in the order search, compute, network, databases, changes;
    - compute renders the instance list;
    - a database-only scope on compute shows `family_none`.
  - `NetworkSection.test.ts`, inside a real `WorkspaceView` with
    `PageSession`:
    - set a filter on vpcs, switch to subnets, then back: the vpcs filter
      is restored and subnets starts clean;
    - the type labels render in both locales.
  - `AppHeader.test.ts`, with the real route table:
    - five tabs;
    - `/assets/instances/i-1` makes `compute` active;
    - `/assets/subnets/aws:subnet:5` and `/assets/vpcs/aws:vpc:1` make
      `network` active;
    - the header search pushes `/assets/inventory/search?q=x`.
  - `AppHeader.reveal.test.ts`:
    - keep the synthetic minimum-delta checks on Changes (now the fifth
      tab);
    - add synthetic header content widths of 600 (below the 640 px search
      collapse), 800, 1000 and 1440 px in both locales;
    - cover a sidebar toggle, search expansion and a manual scroll;
    - assert that the active tab's bounds lie inside the strip and its link
      receives the click.
  - Mounted legacy arrival, in an unmocked `WorkspaceView`: each legacy
    mapping renders its target section's list.
  - `AssetDetail.test.ts`:
    - Back goes to the new list paths;
    - Search and Changes return states still win.
  - The menu matrix's tab and landing expectations are updated to stay
    green. Its rewrite is in Task 9.
- [ ] **Step 6: Run** the mounted-workspace tests and confirm they fail,
  then run them again after Step 7.

  ```bash
  bun x vitest run src/views/assets src/components
  ```

- [ ] **Step 7: Implement** the remaining wiring, then run the per-task
  gate (web and backend). Expected: PASS.
- [ ] **Step 8: Commit** `feat(web): inventory sections compute and network with type switch`

### Task 7: Overview menu and page

**Files:**
- Backend: `internal/seed/seed.go`, `internal/seed/seed_test.go`
- Web fixtures and wiring: `web/src/test/fixtures/menu-contract.json`,
  `web/src/router/dynamic-routes.test.ts`, `web/src/types/assets.ts`,
  `web/src/main.ts`, `web/src/locales/{en-US,zh-CN}.json`
- Create:
  - `web/src/api/assets/overview.ts`
  - `web/src/views/assets/Overview.vue`
  - `web/src/views/assets/overview/model.ts`
  - `web/src/views/assets/overview/__tests__/{model,Overview}.test.ts`

**Interfaces:**
- **Seed.**
  - Add `{Code: "assets.overview", Name: "menu.assets.overview",
    Path: "/assets/overview", Component: "assets/Overview",
    PermissionCode: sp("assets:resource:read")}` as the first Assets child.
    Sort orders become 1, 2 and 3.
  - Add `preflightReservedMenu(ctx, tx, code, parentCode, path, component) error`
    (resolution 3), called before `insert`.
- **Fixture.** Add `{component: "assets/Overview", path: "/assets/overview",
  permission: "assets:resource:read"}` before Inventory.

```ts
// types/assets.ts mirrors Task 3; OfferedKind = Exclude<ChangeKind, 'account_deleted'>
// AssetsOverview { as_of; counts_mode: 'inline' | 'separate'; accounts: { in_read_scope };
//   counts: OverviewCount[] | null; tag_gaps: OverviewTagGap[] | null;
//   sync: { whole_account_accounts: number; summary: SyncRoundSummary | null } | null;
//   recent_changes: { window_hours: number; window: { since: string; until: string }; by_kind: Record<OfferedKind, number>; items: ChangeItem[] };
//   history: HistoryFacts }
export function makeAssetsOverviewApi(client: AxiosInstance): { get(params?: { provider?: Provider }): Promise<AssetsOverview> }
// main.ts provides 'assetsOverviewApi'.
// overview/model.ts (pure)
export type OverviewFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
export const policyFamilyOf: Record<OverviewFamily, string> // vpc, subnet → 'network'
export const installedProviders: Record<OverviewFamily, Provider[]> // PR 2: all three everywhere
export type GridCell = { state: 'count'; live: number; to: RouteLocationRaw } | { state: 'outside_scope' } | { state: 'not_collected' } | { state: 'unknown' }
// providers = [selected] when a provider is selected, else all three; scopeFamilies null (pending/failed) → 'unknown'.
export function familyGrid(counts: OverviewCount[], scopeFamilies: readonly string[] | null, providers: Provider[], installed?: typeof installedProviders): Record<OverviewFamily, Partial<Record<Provider, GridCell>>>
// { path: list path, query: { overview_provider: provider } }: compute, network/<type>, databases
export function familyListLink(family: OverviewFamily, provider: Provider): RouteLocationRaw
// '' → 'global' (own row); live DESC, region ASC; rest beyond top (10) → 'other'
export function regionBreakdown(counts: OverviewCount[], top?: number): Array<{ region: string; live: number }>
// roundsComplete undefined when sync is null or summary null (never 0/0)
export function kpis(o: AssetsOverview, showSync: boolean): { visible: number; accounts: number; roundsComplete?: { complete: number; of: number }; changes24h: number; tagUnknown: number }
export function allChangesLink(o: AssetsOverview, provider?: Provider): RouteLocationRaw // since/until verbatim [+ provider]
```

**`Overview.vue`.**
- **Scope state.** It uses `provideAssetsScopeState()`.
  - A pending scope shows a spinner and sends no overview request.
  - `has_read_grant === false` shows `assets.scope.none` with the
    data-policy link and sends no overview request.
  - A failed scope shows one error with a single retry. Retry refreshes the
    summary, then the overview.
  - A provider change and an overview retry also call `status.refresh()`,
    so a data-policy change without an RBAC change is picked up.
- **Requests.** Requests are sent only with `assets:resource:read` and a
  valid provider. The generation is keyed by identity, permission set,
  scope generation and provider. On any change, both the summary and the
  result are cleared at once.
- **Layout** (spec §Overview UI items 1–5, `AppTheme` tokens):
  1. The KPI row.
  2. The grid, restricted to the selected provider, and the region
     breakdown.
  3. The sync card.
     - It appears only with both codes **and** `sync !== null`.
     - It uses `summaryTone` and the denominator line.
     - `summary === null` shows `whole_account_none`.
  4. Recent changes.
     - Asset links go to the details.
     - A Run link appears only when an item has `sync`.
     - `history.recording_enabled === false` shows the
       `assets.changes.coverage.recording_disabled` text beside the list.
     - Show "All changes".
  5. Tag gaps.
- **Provider.** `?provider=` is replaced in the URL. "All providers" removes
  it, and an invalid value is removed.

**i18n.** The spec fixes this en-US copy verbatim; zh-CN has equivalents.
Plural forms use the pipe syntax.

| Key | en-US |
|---|---|
| `menu.assets.overview` | "Overview" |
| `assets.overview.accounts_in_scope` | "Accounts in your data scope" |
| `assets.overview.sync.denominator` | "{n} account you read whole \| {n} accounts you read whole" |
| `assets.overview.whole_account_none` | "No account is in your whole-account scope" |
| `assets.overview.outside_scope` | "Outside your data scope" |
| `assets.overview.provider_not_collected` | "Not collected for {provider} yet" |

These keys get translated values in both locales:
- `assets.overview.kpi.{visible_assets,rounds_complete,changes_24h,tag_unknown}`
- `assets.overview.{by_family,by_region,region_other,region_global,provider_all,error}`
- `assets.overview.sync.title`
- `assets.overview.recent.{title,all,empty}`
- `assets.overview.tag_gaps.{title,live,unknown,untagged}`
- `assets.overview.tag_gaps.capability.{not_collected,not_applicable}`

- [ ] **Step 1: Write failing seed and route tests**
  - `seed_test.go`:
    - `TestRun_SeedsInitialMenuTree`: `wantCodes` gains `assets.overview`,
      and the ordered children are
      `[assets.overview, assets.inventory, assets.sync]`;
    - `TestSeedAssetsMenus`: four rows with sorts 1, 2 and 3;
    - `TestRun_AssetsMenusRemainIdempotent`: count 4.
    - `TestRun_AssetsOverviewUpgradeKeepsIDs`:
      - a pre-PR 2 tree (hard-delete overview, then record the IDs and
        grants) gains overview at sort 1, with the IDs and grants unchanged;
      - a second run is a no-op.
    - `TestRun_AssetsOverviewCollisionRollsBack`, for each of:
      - a live custom `assets.overview` with another path and a child;
      - a soft-deleted `assets.overview`.
      Each case errors with the collision message, and every menu row,
      descendant, ID and grant is unchanged.
  - `dynamic-routes.test.ts`: the contract's asset paths are
    `['/assets/overview', '/assets/inventory', '/assets/sync']`;
    `/assets/overview` has `meta.permission 'assets:resource:read'` and no
    `sectionGroup`.
- [ ] **Step 2: Write failing model and controller tests**
  - `model.test.ts`:
    - `familyGrid`:
      - `['instance']` gives instance counts and `outside_scope` elsewhere;
      - a null scope gives `unknown`;
      - an `installed` map without Aliyun for vpc gives `not_collected`;
      - `providers: ['gcp']` has no aws or aliyun keys.
    - `familyListLink`, for every family: the path and
      `query.overview_provider` are set, and the resolved href contains
      `overview_provider=<p>`.
    - `regionBreakdown`: 12 regions plus global give 10 rows, `other` and
      `global`, with deterministic ties.
    - `kpis`:
      - with no sync, or a null summary, there is no `roundsComplete`;
      - `changes24h` equals the sum of `by_kind`.
    - `allChangesLink` keeps the microsecond strings and the provider.
- [ ] **Step 3: Run** the tests and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/seed
  bun x vitest run src/router src/views/assets/overview/__tests__/model.test.ts
  ```

  Expected: FAIL.
- [ ] **Step 4: Implement** the seed, fixture, types, client, `main.ts` and
  model, plus a minimal resolvable `Overview.vue` (an empty card), so that
  the router test's real view glob keeps the `/assets/overview` route
  (`dynamic-routes.ts:17-22`). Run the Step 3 commands. Expected: PASS.
  This is the model/menu green boundary.
- [ ] **Step 5: Write failing page tests** (`Overview.test.ts`, mocked API
  and scope, real messages, each locale). Every case asserts the rendered
  text.
  - **Resource only:** there is no sync card, and the labels render.
  - **Both codes:**
    - `n=1` uses the singular denominator and `n=5` the plural;
    - "Synced …" appears only when complete equals accounts.
  - **Null summary:** shows `whole_account_none` and no rounds KPI.
  - **Invalid provider:** "drops an invalid provider" — `?provider=azure`
    is replaced away and the API is called with `{}`.
  - **Provider change:**
    - tiles clear before the response arrives;
    - a late old response is dropped;
    - the scope is refreshed.
  - **Permission loss:**
    - revoking resource read clears the page with no request;
    - revoking sync read hides the card and the Run links.
  - **Scope states:**
    - a pending scope sends no request;
    - a scope error shows one retry, which refreshes the scope, then
      requests the overview;
    - after a successful scope lookup, a rejected base request shows one
      error with one retry and no tiles from earlier data; the retry
      refreshes the scope once and fetches the overview once, successfully;
    - `has_read_grant: false` gives the no-scope state with no request;
    - an identity swap with the same codes drops results.
  - **Content:**
    - **Grid and zeros:** a GCP-only grid; zero versus outside-scope
      cells; and `not_collected` from an injected `installed` map.
    - **Tag gaps:** the table renders.
    - **Recording off:** the recording-disabled notice appears for a
      resource-only reader too, independently of the sync card.
    - **Links:**
      - "All changes" has the exact window and provider;
      - Run cells appear only with `sync`;
      - cell links carry `overview_provider`.
    - **Fresh tab:** open the real resolved href
      (`router.resolve(familyListLink('instance','gcp')).href`) in a fresh
      router and Pinia with the real routes. Assert that the first requests
      are the instance list with `provider:'gcp'`, page 1, and the account
      choices with `provider:'gcp'`, and that the settled URL has no
      `overview_provider`.
- [ ] **Step 6: Implement** `Overview.vue` and the keys, then run
  `bun x vitest run src/views/assets/overview` and the per-task gate (web
  and backend). Expected: PASS.
- [ ] **Step 7: Commit** `feat(assets): overview menu and page`

### Task 8 (conditional: only when Task 4 decided `separate`): per-family fallback

Skip this task when Task 4 recorded `inline`. When it runs, the spec's
fallback holds: separate per-family reads, each with its own `as_of`,
failure and retry, all cancelled on scope, provider or identity change, and
the "figures are read separately" notice.

**Files:**
- Modify: `overview/{dto,service,handler}.go` and their tests; `module/wire.go`; `api/docs/overview_schema_test.go`; generated Swagger.
- Modify: `web/src/api/assets/overview.ts`, `web/src/types/assets.ts`, `web/src/views/assets/Overview.vue`, `web/src/views/assets/overview/model.ts` and their tests; both locales (`assets.overview.read_separately`, `assets.overview.family_retry`); `AppSidebar.menu-matrix.test.ts` (`permitted()` and request sets).
- Modify: `tests/perf/overview_perf_dbtest_test.go`.

**Interfaces:**
- **Backend:**
  - The base `GET /assets/overview` returns `counts_mode: "separate"` with
    `counts: null` and `tag_gaps: null`. Its other tiles are unchanged.
  - New route: `GET /assets/overview/families/:family`, with `family` one
    of `instance|vpc|subnet|firewall|database` and an optional `provider`.
    Both are validated with `40002`.
  - It uses the same nested `assets:resource:read` group and its own
    `history.Repo.ReadTx` snapshot (clock and JIT off).
  - It calls `query.Repo.OverviewFamilyCountsTx`.
  - It returns `FamilyResponse{AsOf history.Instant; Family string;
    Counts []CountRow; TagGaps []TagGapRow}`. Its arrays are never null; a
    family with predicate `FALSE` gives `[]` with no SQL.
  - New method:
    `func (s *Service) Family(ctx context.Context, family string, q Query) (*FamilyResponse, error)`.
    It is added to the `overviewService` interface and to the handler
    tests' recording fake, so the handler dispatches it. Task 3 stays free
    of fallback DTOs.
  - A constant `countsMode = "inline"` is set to `"separate"` by this task.
  - In separate mode, the base `Get` never calls `OverviewCountsTx` or
    `OverviewFamilyCountsTx`.
- **Web:**
  - Add the client method `getFamily(family, params, signal?: AbortSignal)`.
    The signal is passed to axios (`{ signal }`), so an abort cancels the
    transport, not only the result.
  - When `counts_mode === 'separate'`, `Overview.vue` requests every
    installed family whose policy family is in scope, in parallel.
  - Each family has its own state (`as_of`, error, retry) and an
    `AbortController` linked to the page generation.
  - On a scope, provider, identity or permission change, or unmount, every
    controller is aborted and late completions are ignored.
  - Retry re-requests only that family.
  - KPI "visible assets", the tag-unknown total and the region breakdown
    render "—" until every requested family has succeeded. A partial sum is
    never shown.
  - Grid cells of pending or failed families have their own states
    (`loading`, `failed`), distinct from a successful zero.
  - The page shows `assets.overview.read_separately`.

- [ ] **Step 1: Write failing backend tests**
  - `TestOverviewFamilyEqualities` (dbtest, `overview_test`): for every
    matrix case, family and provider:
    - the family response's counts and gaps equal independent plain-SQL
      expected rows;
    - on a stable fixture, the union of the family responses equals the
      inline `OverviewCountsTx` result.
  - `TestOverviewSeparateBase`:
    - the base response has `counts_mode` `separate` and null arrays;
    - a recording `Deps.Counts` sees zero calls;
    - by the Task 4 statement roles, zero dedicated counts or tag-gap
      aggregation statements are captured. The recent page and histogram
      still join current asset rows (`history/repo.go:103-114,166-175`),
      so they are not counted;
    - the Task 3 snapshot barrier (on `Deps.Accounts`) still fires.
  - Task 3's route and request-set assertions branch on `counts_mode`.
  - Validation: `40002` for `family=eip`, `provider=`, and `provider=azure`.
  - Access: `403` without resource read.
  - The schema test covers the new path, enums and `x-nullable` arrays.
- [ ] **Step 2: Write failing web tests**
  - Fake deferred requests prove that all families are requested before
    any resolves.
  - Different `as_of` values are shown per family.
  - One failing family shows its retry while the others render.
  - Retry calls only that family.
  - A provider, identity or permission change, or a scope-only refresh,
    aborts every controller; the fake transport observes `signal.aborted`,
    and late resolutions are ignored.
  - Pending, failed and successful-zero cells render distinct states.
  - Unmount aborts.
  - The `read_separately` text renders in both locales.
  - The totals show "—" until all requested families succeed.
- [ ] **Step 3: Implement**, then run `make swag`, the schema test and
  `make swagger-diff`.
- [ ] **Step 4: Measure.** Extend Task 4's harness:
  - time from base dispatch to the last concurrent family completion,
    through the production services;
  - use 30 samples, the same scopes, populated assertions and both original
    budgets (5k ≤ 300 ms, 50k ≤ 1.5 s);
  - the final plain run must PASS on this variant;
  - record per-family plans.

  Record the results in `inventory.md` as the measured variant.
- [ ] **Step 5: Run** the per-task gate. Expected: PASS.
- [ ] **Step 6: Commit** `feat(assets): per-family overview reads (measured fallback)`

### Task 9: Dashboard links and the menu-matrix gate in both locales

**Files:**
- Modify: `web/src/views/dashboard/estate.ts`, `web/src/views/dashboard/__tests__/{estate,Index}.test.ts`, `web/src/components/__tests__/AppSidebar.menu-matrix.test.ts`

**Interfaces:**
- **Dashboard.** The `instance` and `database` nodes route to
  `/assets/overview`. `cloud_account` keeps `/assets/sync/accounts`.
- **Matrix setup.**
  - The matrix runs the seven spec roles × `['en-US', 'zh-CN']`.
  - A reactive locale ref is kept.
  - `t`/`$t` interpolate and pluralize real messages through vue-i18n
    `createI18n` with the locale JSON.
  - Each role has its own **independent** expected record: sidebar items,
    the landing path per base, the active tab, the selected menu, visible
    cards and the exact endpoint set.
- **Fake client.** It returns populated data:
  - non-empty instance pages, so the empty-list sync-runs probe
    (`use-asset-list.ts:87-95`) does not fire; where a case keeps the list
    empty, its expected set includes that probe exactly when
    `canOpenSection(syncRunsSection)` holds;
  - an overview with a sync summary and items, with and without `sync`;
  - changes with run-linked rows;
  - a timeline with coverage.

  Its `/assets/scope` families are configurable. Every call is recorded,
  including the scope wait. `permitted()` maps `/assets/overview` to
  `RESOURCE`.

- [ ] **Step 1: Write failing tests**
  - `estate.test.ts` and `Index.test.ts`:
    - a resource reader's instance and database nodes link to
      `/assets/overview`;
    - an account-only user sees Cloud Accounts linking to
      `/assets/sync/accounts`, and nothing links to `/assets/overview`.
  - Matrix, for each role and locale:
    - **Sidebar:** Overview, Inventory and Sync Center appear in that order
      where readable.
    - **Non-resource roles:** they have no dynamic Overview or Inventory
      route, so both are the catch-all. Sync Center keeps its own 403 and
      default rules.
    - **`/assets/overview`:**
      - the menu is selected;
      - the request set is exactly `/assets/scope` and `/assets/overview`
        (inline), or those plus the eligible
        `/assets/overview/families/<f>` calls (separate); on a scope with
        `has_read_grant: false`, only `/assets/scope`;
      - the sync card and eligible Run links are present exactly for the
        roles that hold both codes;
      - the recording-disabled copy is present whenever recording is off,
        for every role that opens the page, resource-only included.
    - **`/assets/inventory`:**
      - it settles on `/compute`, with five tabs and Compute active (not
        the first tab);
      - the request set is `/assets/scope` and `/assets/instances`, plus
        `/assets/cloud-accounts` for roles that hold `assets:account:read`
        (account choices, `use-asset-filters.ts:148-166`).
    - **Network landing per configured scope:**
      - `['firewall']` lands on firewalls;
      - all families land on vpcs;
      - `['instance']` lands on vpcs with no `/assets/vpcs` request;
      - `has_read_grant: false` lands on `/network/vpcs` with the no-scope
        hint and no list call.
    - **Every network type URL and every legacy mapping:** each settles on
      its target with query and hash kept.
    - **Changes and a detail History tab:**
      - with a whole grant and both codes, Run links and coverage are shown;
      - with a partial grant, or resource read only, both are absent;
      - recording off shows the recording-disabled copy for resource-only
        readers too;
      - a missing scope shows the no-scope state.
    - **Saved page state:** a filter and an explicit non-first page set on
      `/network/vpcs` both survive a visit to `/compute` and back.
    - **No unauthorised request:** every recorded request satisfies
      `permitted(url, codes)`.
- [ ] **Step 2: Run** the tests and confirm they fail.

  ```bash
  bun x vitest run src/components src/views/dashboard
  ```

  Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the Step 2 command and the web gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): dashboard overview links and menu matrix in both locales`

### Task 10: Docs and final gates

**Files:**
- Modify: `docs/architecture/inventory.md`, `docs/architecture/platform.md`, `docs/workspace-tabs.md`, `docs/testing/inventory.md`
- **Do not delete** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`.
  It stays until PR 8 merges. This plan is deleted only when the operator
  folds its PR.

- [ ] **Step 1: Architecture** (`inventory.md`).
  - Add an "Overview" subsection under Data scope covering:
    - the route;
    - the single snapshot and each tile's denominator (`in_read_scope`
      counts read grants only; `whole_account_accounts`);
    - provider narrowing;
    - per-family predicates (an absent family means outside scope **or**
      zero rows, and the scope summary distinguishes them);
    - the tag-gap rules;
    - the sync and Run-link gate;
    - zero grants;
    - `counts_mode` and the chosen variant.
  - Permissions: the overview needs `assets:resource:read`.
  - Decisions: the I4 one-snapshot rule and the measured variant.
- [ ] **Step 2: Platform** (`platform.md`).
  - Menus and seed:
    - the Assets children are now Overview, Inventory and Sync Center;
    - `assets.overview` is a reserved code with a preflight and rollback.
  - Application shell:
    - Compute is the default via `defaultSection` and a guard redirect;
    - the network type switch;
    - the new legacy redirects.
- [ ] **Step 3: Workspace state** (`workspace-tabs.md`).
  - **Inventory:**
    - five tabs, with Compute as the redirect default;
    - network types and landing per scope, including pending, failed and
      no-grant states;
    - each type keeps its own state;
    - the subnet list;
    - the one-shot `overview_provider` handoff from Overview (consumed
      before the first load, removed by replace, never re-applied on Back,
      and works in a new tab).
  - **Overview:**
    - `?provider` lives in the URL and nothing is retained;
    - the page clears on scope, identity or provider change, and those
      changes refresh the scope.
  - **Detail highlighting and Back:** detail pages highlight their new
    section and Back returns to the new list paths.
  - **Legacy table:** the legacy URL redirects.
  - **Existing installations:** run `optimus seed` (adds `assets.overview`
    and fails atomically on a reserved-code collision).
- [ ] **Step 4: Manual checklist** (`testing/inventory.md`).
  - Add an "Overview and Inventory restructure" section, each item with its
    expected outcome:
    - the seven-role matrix in both languages;
    - Overview with resource read only (no sync tile; counts equal list
      totals; accounts counted only with read grants);
    - a conditional reader;
    - provider narrowing;
    - the firewall-only network landing;
    - legacy bookmarks;
    - direct reload of every new path on the embedded server;
    - a real browser at **viewport** widths of 800, 1000 and 1440 px, in
      both languages:
      - toggle the sidebar, resize the window, switch language, expand the
        search box and change the Network type;
      - after each step, the settled active tab lies fully inside the strip,
        and the element at its centre (`document.elementFromPoint`) is that
        tab's link before it is clicked;
      - scroll the strip manually and check it stays put until the next
        layout change;
    - `optimus seed` on an upgraded database, and the collision refusal.
  - Record these separately from CI evidence.
- [ ] **Step 5: Final gates.** All must pass:
  - `make swag && make swagger-diff` and `go test ./api/docs`;
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, `make test-int`, and
    `make test-release` (41 tables, head 28);
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run i18n:check`,
    `bun run test`, `bun run build`;
  - the scope gate.

  Before committing, `git status --porcelain` lists only the four docs.
- [ ] **Step 6: Commit** `docs(assets): phase 2 PR 2 overview and inventory restructure`.
  Afterwards `git status --porcelain` is empty.
- [ ] Out of plan scope: Dev acceptance with the Step 4 checklist after
  `optimus seed`, recorded separately. Fixture and CI evidence never
  substitute for it.

## Review resolution

Codex review `tmp/specs/codex-p2-pr2-plan-review.md` (r1):

| Item | Resolution |
|---|---|
| I1 | Adopted: Task 4 decision function plus conditional Task 8 with wire contract (`counts_mode`, `/overview/families/:family`), UI concurrency, cancellation and tests; per the coordinator ruling |
| I2 | Adopted: reserved-code preflight with rollback tests (resolution 3); no adoption |
| I3 | Adopted: raw µs bounds, caller-side normalization, unlimited histogram, boundary, tie and >10 tests |
| I4 | Adopted: outer fast path kept; expiry boundary with fixed buckets; injected decorator instead of a global seam; backdated cross-connection writes; same-tx and isolation assertions |
| I5 | Adopted: real-mount route suite with exact values, hidden-row invariance, item-sync gate, binding and logger wiring |
| I6 | Adopted: corrected per-scope expectations, parameterized seed preserving PR 1, statement inventory and typed replay |
| I7 | Adopted: `provideAssetsScopeState` with status, retry and refresh; explicit pending, failed, no-grant and excluded states; list-seam access checks |
| I8 | Adopted-modified in r1 (history-state marker); superseded by R2-1 below |
| I9 | Adopted: independent per-role expectations × two real locales with populated fixtures and endpoint sets; shell tests gain the new URLs |
| I10 | Adopted: labels in Task 6; both seed assertions; external test packages; swag before the schema test; green boundaries inside Tasks 6 and 7 |
| M1 | Adopted: aliases, explicit provider rank, string capability, `OfferedKind`, gap aggregation and JSON tests |
| M2 | Adopted: one Zone column with fallback |
| M3 | Adopted: provider-restricted grid, `unknown` cell state, singular wording, no 0/0, recording notice |
| M4 | Adopted-modified: synthetic geometry at 800/1000/1440 px in Vitest plus a manual real-browser checklist item; the repo has no browser test runner (Vitest/jsdom only) |
| M5 | Adopted: literal pathspecs; cache and temp exports before every Go command |

Codex review `tmp/specs/codex-p2-pr2-plan-review-r2.md` (r2):

| Item | Resolution |
|---|---|
| R2-1 | Adopted (reverses the r1 I8 modification): a dedicated one-shot `overview_provider` URL field, consumed through `useAssetFilters({ seedProvider })` before the account watcher and first load, removing only that field; new-tab, same-path, Back/Forward and reload tests; hop counting through `beforeEach` legacy-record matches instead of `afterEach` |
| R2-2 | Adopted: `Deps.Counts` gains the single-family method; the separate base makes zero counts calls; the snapshot barrier moves to `Deps.Accounts`; independent per-family expectations; variant-branched request sets; summary SQL only with both codes and a non-FALSE whole predicate; tuned inline miss = recorded decision; final PASS on the chosen variant, measured to the last family completion; `AbortSignal` passed to axios, plus scope-only refresh; pending/failed cells and withheld regional totals |
| R2-3 | Adopted: a fixed instant `T` is seeded and committed before a subsequent snapshot; both endpoints and both outside rows; histogram deltas; the denominator change comes from a new account under an existing all-account grant; re-resolution tested over HTTP; same `tx` everywhere and `asOf` only where taken; the handler depends on an interface |
| R2-4 | Adopted: clock-derived fields (`as_of`, window, `retention_horizon`, `summary.as_of`) are checked per response before stable fields are compared; real all-account principal over HTTP, `System()` at the service only |
| R2-5 | Adopted: the `first_seen` modulus stays `live + histDeleted − 1` (139,999 at 50k); updated rows use live IDs only; joins checked at both sizes |
| R2-6 | Adopted: no-eligible-family and no-grant land on `/network/vpcs` per spec; recording-disabled shown for resource-only readers; `/assets/cloud-accounts` and the runs probe accounted for; denial and separate-mode endpoint sets; non-first page restored |
| R2-7 | Adopted: a minimal resolvable `Overview.vue` in Task 7 Step 4 |
| m1 | Adopted: a synthetic 600 px case below the search collapse; the manual check uses viewport widths, interactions, settled bounds and an `elementFromPoint` hit test |
| m2 | Adopted: base-request failure and retry test after a successful scope lookup |

Codex review `tmp/specs/codex-p2-pr2-plan-review-r3.md` (r3):

| Item | Resolution |
|---|---|
| R3-1 | Adopted: Task 5 uses a literal canonical href with a small test router; Task 7 opens the real resolved `familyListLink` href in a fresh router and Pinia and asserts the first requests; the route suite keeps the compatibility-record count and settled URL, while the rendered target is checked in the unmocked mounted workspace (Task 6 Step 5) and the Task 9 matrix |
| Minor (handler interface) | Adopted: Task 8 adds `Family` to `overviewService` and its recording fake |
| Minor (separate-base SQL) | Adopted: "no family scan" is defined by statement roles as zero counts and tag-gap aggregation statements |
| Minor (HTTP wording) | Adopted: the real all-account user over HTTP; `System()` only in the service test |
