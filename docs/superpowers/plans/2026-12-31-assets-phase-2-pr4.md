# Assets Phase 2 PR 4 (Plan storage and shared edge CHECKs) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prepare sync-run storage for the Phase 2 edge units before any edge
row can exist. Migration 00030 widens the shared run and change CHECKs for
all three providers. If the rounds-storage measurement triggers, it also
moves round plans into a deduplicated `assets_sync_plans` table, and every
reader and writer of a round's plan goes through one effective-plan
contract.

**Architecture:**

- **Decision first.** Task 1 parameterises the rounds fixture to the 25-unit
  model and measures `sum(pg_column_size(planned_units))` against the
  decimal threshold **200,000,000 bytes**. The result picks the branch:
  - **not triggered**: Tasks 1, 2, 7 and 9;
  - **triggered** (the spec's estimate): every task. Tasks 3–6 are one
    deployable unit (see the Task 3 deployment note).
- **Storage (triggered).** `assets_sync_plans(id, plan_hash UNIQUE, units)`
  holds immutable plans. A planning head references one through
  `assets_sync_runs.plan_id` (FK `ON DELETE RESTRICT`). `planned_units` and
  `plan_id` are mutually exclusive. The 00030 backfill converts every
  existing head.
- **Effective plan.** `COALESCE(p.units, h.planned_units)`, rendered by one
  repository fragment in `sync/runs/plan.go`. Admission, closure, final
  counts, unplanned-run detection, expiry, the reaper, the rounds, summary
  and detail reads (and through them the account `last_round` and the
  overview), and pruning use it. The 00030 Down checks repeat the same
  expression in SQL. Inline heads stay valid.
- **Writer.** Inside the existing pin transaction
  (`sync/scoped_engine.go`; it locks the account, then the running head,
  then the plan), `FinishPlanningSuccessTx` canonicalizes the plan, hashes
  it, and get-or-creates the plan row. It works under a checked planner
  savepoint, with `FOR KEY SHARE` and one shared three-attempt bound, then
  attaches `plan_id` under the unchanged head-status and expiry guard.
- **Prune.** After the rounds and legacy branches, a third branch sweeps
  unreferenced plans in bounded batches, each under a checked savepoint.

**Tech Stack:** Go 1.25, GORM (`gorm.io/driver/postgres` v1.6.0), pgx,
PostgreSQL 17, Goose v3.22.1, dockertest on Colima, the opt-in `tests/perf`
harness.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`
(Revision 4, approved). This plan covers **PR 4 only**:

- §PR 4 design (Migration 00030, Rounds storage decision, Effective-plan
  contract);
- the PR 4 rows of §Delivery, §Migration safety (00030), §Performance
  budgets (PR 4 rows), §Rollout (PR 4, head 30), §Test strategy
  ("effective-plan contract (mixed heads, in-flight upgrade, reuse vs
  prune)", "Migration safety refusals and empty-edge rollback"),
  §Acceptance criteria ("Populated edge schema … `migrate down`" for the
  00030 conditions), §Constraints kept, and §Review resolution N4, N6, I15,
  R3-1 and the round 3 PR 4 note.

The format model is `docs/superpowers/plans/2026-12-31-assets-phase-2-pr3.md`.

**Branching.** Work continues on `feature/assets-phase-2-pr4`, based on
`main` `084bbba` (PR #51 merged). This plan is committed there; no task
commits it again.

**Spec versus current code (verified at `084bbba`; the rulings below are binding):**

1. **"Both variants" are the two 25-unit plan layouts.** Variant A leaves
   failed-planning heads without a plan, as production writes them (spec
   estimate 198,021,552 B). Variant B plans every head (estimate
   201,830,400 B).
   - The decision is taken against variant B, from its measured decimal
     bytes. It triggers only when B is **strictly greater** than
     200,000,000 B ("exceeds", §Resolved decisions).
   - B is measured on the isolated fixture by temporarily giving the
     failed-planning heads the same plan, in a transaction that is rolled
     back. That is the spec's "plan-only size probe" for the extra heads.
   - The 20-unit layout is re-measured in the same run as the 1B
     reference.
2. **The fifth unit type of the 25-unit model is `network_edge`** (one per
   region; D2). The pre-00030 run CHECK rejects it. The fixture database
   therefore widens `ck_assets_sync_run_resource_type` itself, only when
   the installed definition lacks `network_edge`. No provider or `unitspec`
   registration moves into PR 4. Real child writes are exercised after the
   migration (Task 2 `TestEdgeChildAdmissionAtHead30`).
3. **Spec clarification (recorded; operator sign-off at PR review): the
   admission lock stays `FOR SHARE`.** S 1067–1068 says membership is
   "checked after the head's `FOR UPDATE` lock". What it requires is
   ordering: membership is evaluated against the head row as it stands
   after the lock wait. This plan substitutes the 1B `FOR SHARE` lock in a
   materialized CTE.
   - That lock conflicts with the closure's `FOR UPDATE`
     (`runs/rounds_write.go:67–81`) and with the attach `UPDATE`, so
     concurrent admissions of one head do not serialize.
   - Under `READ COMMITTED`, a statement that waited on the lock sees the
     head's new `plan_id`. It does not see a plan row inserted by the same
     transaction, and `ANY(NULL)` admits nothing. The statement therefore
     also reports `stale_plan`.
   - A stale result re-runs the **whole locking statement** once. The
     fresh snapshot sees the immutable FK target and rechecks every guard.
     A concurrent closure or expiry therefore wins over admission.
   - Implementation and tests: Task 4 (I3 resolution).
4. **The plan hash is defined in both Go and SQL.** `plan_hash` is SHA-256
   over the elements in canonical order. Each element is encoded as its
   UTF-8 byte length in decimal, `:`, then its UTF-8 bytes, with no
   separator between elements. `runs.PlanHash` and the 00030 backfill
   expression compute the same bytes.
   - The SQL encodes explicitly with `convert_to(…, 'UTF8')` and
     `octet_length(convert_to(…, 'UTF8'))`, and keeps the array order
     through `WITH ORDINALITY`.
   - Canonical order is Go byte order (`slices.Sort`, the order
     `unitspec.SortedElements` already writes). SQL never re-sorts: the
     backfill hashes stored arrays as written.
   - Reuse always compares the locked row's actual `units` with the
     canonical array.
5. **A plan-ID index.**
   - `idx_assets_sync_runs_plan ON assets_sync_runs(plan_id) WHERE plan_id
     IS NOT NULL` is added. It backs the `RESTRICT` checks and the sweep
     probe.
   - The spec's "index replacement" is the open-head index. This index is
     additional, and its size and write cost are measured with the plan-ID
     arm (Task 8).
6. **The plan sweep is Prune's third branch.** After the `rounds` and
   `legacy` branches, Prune runs a `plans` branch. Each batch runs in its
   own transaction with `lock_timeout = '2s'` and a savepoint, and selects
   candidates `FOR UPDATE SKIP LOCKED`, so plans a planner holds
   `FOR KEY SHARE` are skipped, never waited on.
   - A `23503` or `55P03` rolls back to the savepoint and ends this call's
     sweep. The next prune revisits the batch.
   - Any other error, or a failed `ROLLBACK TO`, returns an error.
   - The deleted plans are not counted in Prune's return value, which
     stays roots plus legacy rows. Disabled retention
     (`retentionDays <= 0`) still returns before any branch, and the
     latest-head protection is untouched.
7. **00030 Down also refuses on change rows of the new families.** The
   restored `ck_assets_changes_family` would reject such rows anyway; with
   this condition they get the documented message instead of a constraint
   error. The message is exactly `populated edge schema: restore from
   backup`.
8. **Hash mismatch.** A stored row whose `units` differ from the canonical
   array returns `runs.ErrPlanHashMismatch`. The plan is never reused.
   `persistenceError` maps the error to `10002` (`CodeDBError`), and the
   planning head fails with that code. The units are never logged or
   stored in the error.
9. **Immutability ("a dbtest asserts it").** Two checks:
   - **dbtest (the evidence):** before the paths run, record the non-empty
     expected set of plan IDs, units and `xmin`. After reuse, admission,
     closure, reaping and a prune that keeps them referenced, the surviving
     set must equal it exactly. `FOR KEY SHARE` does not change `xmin`, so
     a replaced, updated or vanished row fails.
   - **Source scan (a maintenance check only):** plan columns appear in Go
     string literals only in `sync/runs/plan.go`. Its coverage of SQL
     built at run time is limited.
10. **Budgets.** Enforced in instrumentation-free runs on the plan-ID
    25-unit arm:
    - planning insert, child insert (admission) and settlement, each
      p50 < 1 ms;
    - the five rounds reads, each p95 ≤ 100 ms.

    Closure, plan attach, reaping, pruning and the plan sweep are reported
    against comparable arms: the inline 25-unit arm of the same run, and
    the recorded 1B numbers where the workload matches. Every plan-ID p95
    above the inline arm gets its cause recorded. None of these fails the
    run.
11. **00030 timing is one sample per arm.** A migration runs once per
    database, so the 30-sample method does not apply.
    - Task 7 times the whole Goose transaction once. That duration sets
      the maintenance window.
    - It also times the four CHECK-swap statements alone, in an earlier,
      rolled-back transaction on the same arm. The difference between the
      two raw times is labelled an **estimated** incremental backfill
      duration: it also includes schema, index and FK work and cache
      effects.
    - 10 s is a reporting threshold, not a gate (§Migration safety).

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted. Every task
also applies the Environment, Per-task gate and Conventions below.

### Scope gate

The scope gate applies to every task and includes untracked files.

- PR 4 adds exactly one migration. It changes no permission code, seed,
  menu, `menu-contract.json`, API contract or web file.
- It registers no provider, unit-matrix entry, descriptor, edge table or
  policy family. `unitspec`, `scope`, `providers/` and `resource/` are
  unchanged.
- No published migration changes.
- The block below must exit 0. Every Git result is captured in its own
  standalone assignment, so under `set -e` a failing Git command aborts the
  gate.

```bash
set -euo pipefail
P='internal/infra/permissions docs/permissions.md internal/seed web api/docs docs/api internal/modules/assets/unitspec internal/modules/assets/scope internal/modules/assets/providers internal/modules/assets/resource'
git diff --exit-code 084bbba -- $P
status=$(git status --porcelain -- $P)
test -z "$status"
tracked=$(git diff --name-only 084bbba -- migrations)
untracked=$(git ls-files --others --exclude-standard -- migrations)
extra=$(printf '%s\n%s\n' "$tracked" "$untracked" | awk 'NF && $0 != "migrations/00030_prepare_edge_rounds.sql" && $0 != "migrations/embed_test.go"')
test -z "$extra"
sqls=$(ls migrations/*.sql)
test "$(printf '%s\n' "$sqls" | wc -l | tr -d ' ')" = 30
test "$(printf '%s\n' "$sqls" | tail -1)" = migrations/00030_prepare_edge_rounds.sql
```

The last two checks apply from Task 2 onward.

### Schema and release arithmetic

| Branch | Head | Tables incl. Goose / business |
|---|---|---|
| not triggered | 30 | **41 / 40** |
| triggered | 30 | **42 / 41** |

- **Head 29 → 30** (Task 2):
  - `scripts/release/smoke.py` and the `max(version_id)` stub in
    `scripts/release/test_release.py:261`;
  - `cmd/optimus/migrate_test.go`;
  - `migrations/embed_test.go`: append `"prepare_edge_rounds"` to the
    ordered `names` list and expect 30 collected;
  - all three version checks in
    `cmd/optimus/migrate_multicloud_acceptance_test.go` (lines 83, 149 and
    256).
- **41 → 42 tables** (Task 3, triggered): the `smoke.py` count, the
  `information_schema` stub in `test_release.py:260`, the multicloud
  business-table length, and the `migrate_test.go` table list.
- **Unchanged:** historical migration tests (`UpTo` 26, 27, 28 or 29)
  stay pinned to their heads.

### Effective-plan contract (triggered; binding values)

- **Table:** `assets_sync_plans(id BIGSERIAL PRIMARY KEY, plan_hash BYTEA
  NOT NULL UNIQUE, units TEXT[] NOT NULL CHECK (cardinality(units) > 0))`.
- **Column:** `assets_sync_runs.plan_id BIGINT NULL REFERENCES
  assets_sync_plans(id) ON DELETE RESTRICT`.
- **`ck_assets_sync_run_planned`:** plan storage only on `planning` rows;
  `plan_id` and `planned_units` mutually exclusive; an inline plan is
  non-empty.
- **`idx_assets_sync_runs_open_heads`:** re-created with
  `(planned_units IS NOT NULL OR plan_id IS NOT NULL)`, in that order.
- **`idx_assets_sync_runs_live_heads`** (perf fix after f2f4bea):
  re-created with its 00027 keys and predicate plus `INCLUDE (status,
  error_code, round_version, started_at, expires_at, closed_at)`, so the
  live branch of the round derivation is index-only; Down restores the
  00027 definition verbatim.
- **Effective plan** of head alias `h`:
  `COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = h.plan_id), h.planned_units)`.
  This is the spec's `COALESCE(p.units, h.planned_units)` written as a
  correlated primary-key lookup, so it fits every existing statement shape
  (`unnest`, `ANY`, `UPDATE … FROM`) without changing its `FROM` clause.
- **Has plan** of alias `h`: `(h.planned_units IS NOT NULL OR h.plan_id IS NOT NULL)`.
- **Get-or-create:** at most **3** attempts in total, shared by
  missing-row lookups and FK errors.
  - Each attempt first tries `INSERT … ON CONFLICT (plan_hash) DO NOTHING
    RETURNING id`.
  - On conflict it runs `SELECT id, units … WHERE plan_hash = $1 FOR KEY
    SHARE`. A missing row (pruned in between) starts the next attempt.
  - The lock is held through attachment.
  - Savepoints use checked `Exec(…).Error` on the original transaction
    (`SAVEPOINT round_plan`, `ROLLBACK TO SAVEPOINT round_plan`). The
    pinned GORM driver's `SavePoint`/`RollbackTo` discard errors
    (`gorm.io/driver/postgres@v1.6.0/postgres.go:284–292`), so they are not
    used.
- **Down message:** `populated edge schema: restore from backup`.

### Environment

1. Check that `colima status`, `docker info` and `kubectl cluster-info` all
   succeed.
2. `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
3. Before **every** direct Go command:
   `export TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache GOLANGCI_LINT_CACHE=$PWD/tmp/lint-cache`.

### Per-task gate

- `make test`;
- `go vet -tags dbtest ./...` (this compiles `tests/perf`, so every
  changed perf helper's callers compile);
- the focused dbtests of the task;
- `GOTOOLCHAIN=go1.25.0 make lint` when the local Go is newer than 1.25;
- the scope gate.

The full `make test-int` runs once, before the final review (Task 9). The CI
`Database tests` step is the merge gate. Perf runs (`OPTIMUS_PERF=1`) are
instrumentation-free (no `-race`) and decide every number; their Markdown
goes to `tmp/perf/pr4-*`.

### Conventions

- Commit only with operator authorization.
- Code comments are in English.
- dbtests use `//go:build dbtest` and one database per world.
- Test seams are package variables, nil in production, like the existing
  `beforeGuardedLock`, `afterGuardedUpdate`, `pruneBatchDeleted` and
  `roundFailpoint`.
- Every cross-session barrier in a test:
  - runs its sessions on distinct connections, asserting distinct
    `pg_backend_pid()` values;
  - waits on bounded channels (10 s, `select` with `time.After`);
  - releases the worker and joins it with `t.Cleanup` on any failure.

  `pg_blocking_pids` is used only where a session really waits on a row
  lock: Task 4 `concurrent_attach` and its siblings, where the admission
  worker's PID must list the holder's PID. The planner/prune races in
  Task 6 synchronize through `planStage` channels and must show no
  database blocker.
- Pin markers are `UPDATE cloud_accounts SET external_account_id = …
  WHERE id = <test account>`.
- Go test entry points keep `func TestX(t *testing.T)`; models and options
  go to helpers and subtests.
- Fixture and CI evidence never substitutes for real-provider or operator
  acceptance; record them separately.

## Review Focus

1. **Upgrading with a round in flight.** At head 29, an open five-unit head
   has two successful children, one running child and two pending
   identities. After the upgrade:
   - one pending unit is admitted, so two children are running;
   - when the head and both running children expire, reaper pass 1
     interrupts both;
   - pass 2 closes the head `expired` with exactly 5 planned, 2 succeeded,
     2 interrupted and 1 omitted.

   Test: Task 4 `TestEffectivePlanInFlightUpgrade`.
2. **Two accounts sharing one plan row.** Two AWS accounts with the same
   regions produce one plan. Pruning every round of account A must not
   delete the plan that account B's retained head still references. The
   plan goes only after B's last referencing head is pruned.
   - Test: Task 6 `TestPruneKeepsSharedPlan`.
3. **Element text that could alias under a naive encoding.**
   `{"ab","c"}` and `{"a","bc"}`, an element containing `:` and digits, and
   a multi-byte UTF-8 element must hash differently. Go and the migration
   backfill must agree byte for byte.
   - Test: Task 3 `TestMigration00030PlanBackfill` (Go hash equals stored
     hash) and `runs.TestPlanHash`.
4. **A plan larger than the 2 KB TOAST threshold.** A GCP account with
   many zones can produce one. A 300-element plan of deterministic, varied
   elements is created, reused and verified by array equality. The UNIQUE
   index is on the hash, never on `units`.
   - Test: Task 5 `TestPlanLargeArray`.
5. **A stray child under a plan-ID head.** A child whose identity is not in
   the plan is listed in `unplanned_runs` and is not counted. The detail
   equals its explicit expectation and its inline twin.
   - Test: Task 4 `TestEffectivePlanParity` (the `stray` shape).

---

### Task 1: Rounds-storage decision measurement

**Files:**
- Modify:
  - `tests/perf/rounds_perf_dbtest_test.go`;
  - `tests/perf/overview_perf_dbtest_test.go` (its `insertRounds` call at
    line 448 passes `model20`).
- Create:
  - `tests/perf/rounds_expect.go` (no build tag; pure Go). It holds
    `roundModel`, `model20`, `model25`, `roundExpect`, `accountExpect` and
    `expectRounds`, and `regions`/`resourceTypes` move here from the tagged
    `tests/perf/harness.go` (modified), so the untagged test compiles;
  - `tests/perf/rounds_expect_test.go` (no build tag; runs in `make test`
    like `overview_decision_test.go`).
- Modify: `docs/architecture/inventory.md` ("Phase 2 PR 4 measurements",
  decision paragraph only).

**Interfaces:**
- Produces (test-only, package `perf`):

  ```go
  // roundModel parameterises the 1B rounds fixture.
  type roundModel struct {
      Types  []string // resource types per region, in plan order
      Layout string   // "inline" | "plan_id" (plan_id only from Task 8)
  }
  func (m roundModel) units() int   // len(Types) * len(regions)
  func (m roundModel) stride() int  // units() + 1: head-ID stride
  func (m roundModel) key() string  // Layout + "|" + strings.Join(Types, ","): fixture map key
  var model20 = roundModel{Types: resourceTypes, Layout: "inline"}
  var model25 = roundModel{Types: append(slices.Clone(resourceTypes), "network_edge"), Layout: "inline"}
  // roundsDB returns the shared fixture of model m, seeding it on first use;
  // fixtures live in a map keyed by m.key() and are torn down in TestMain.
  func roundsDB(t *testing.T, m roundModel) (*gorm.DB, []models.CloudAccount)
  func plannedElements(m roundModel) []string
  func insertRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64)
  // roundExpect is the fixture's expected population and read results,
  // computed in Go (rounds_expect.go) from the generator rules: the head
  // kind per (g, account ID), the head ID from the stride, and each child's
  // outcome from the moduli on (head ID + unit). Never read back from storage.
  type roundExpect struct {
      Heads, PlannedHeads, FailedHeads, OpenHeads, Children, CompletedPlanned int64
      // Filtered totals of the five reads (RoundsFilter semantics of
      // runs/rounds.go: latest picks one head per account before the state
      // filter).
      All, Latest, Partial, LatestComplete int64
      // Latest-head buckets and running progress of RoundSummary.
      Summary struct{ Complete, Partial, Running, Failed int64 }
      Progress struct{ Succeeded, Planned int64 }
      // Per account: Heads (8,640) and the state of its latest head.
      Accounts map[uint64]accountExpect
  }
  type accountExpect struct {
      Heads       int64
      LatestState string // complete | partial | running | planning_failed
  }
  func expectRounds(m roundModel, accountIDs []uint64) roundExpect
  // assertRoundsReads checks, outside any timing, the five reads under every
  // spec scope (Step 2), then returns the timed cases per scope.
  func assertRoundsReads(t *testing.T, repo *runs.Repo, m roundModel, accounts []models.CloudAccount, exp roundExpect) []roundsCase
  // widenRunCheckForProbe re-creates ck_assets_sync_run_resource_type with
  // the 00030 list on this fixture database only, when the installed
  // definition lacks 'network_edge'.
  func widenRunCheckForProbe(t *testing.T, gdb *gorm.DB)
  ```

  Existing callers (`TestPerfFenceAdmissionSettlement`,
  `TestPerfReapAndPrune` and overview) pass `model20`, so their workloads
  are unchanged.

- [ ] **Step 0: Pin the oracle** (`rounds_expect_test.go`,
  `TestExpectRounds`). For account IDs 1–20, `expectRounds` must give:

  | Model | All | Latest | Partial | Latest complete | Summary complete / partial / running / failed |
  |---|---:|---:|---:|---:|---|
  | `model20` | 172,800 | 20 | 65,195 | 10 | 10 / 4 / 5 / 1 |
  | `model25` | 172,800 | 20 | 79,031 | 9 | 9 / 5 / 5 / 1 |

  These are the reviewer's independent recalculation from the generator
  rules. The 20-unit partial total also equals the recorded 1B measurement
  (65,195). Also assert that every account has 8,640 heads, and that the
  latest states sum to 20. Run it with `go test ./tests/perf -run
  TestExpectRounds`. Expected: FAIL before the oracle exists, PASS after.

- [ ] **Step 1: Parameterise the fixture.**
  - IDs: `(row_number - 1) * stride + 1`, with children at `h.id + 1 + u`
    for `u` in `0 … units-1`.
  - The head row carries a storage-independent `planned` flag (`k.kind <>
    'fail'`). Finals, child eligibility and the self-check derive from that
    flag, never from `planned_units IS NULL`, so Task 8's plan-ID layout
    cannot zero them all together.
  - The finals use `generate_series(0, units-1)` and `final_planned =
    units`.
  - Children unnest `m.Types`.
  - Keep every other rule: the fail and interrupt moduli, the empty rule,
    and the open head with 10 successful children, one running and the
    rest pending.
  - Self-checks, each run before `VACUUM`:
    - the existing finals-versus-children check;
    - `expectRounds` totals equal the stored counts (heads, planned heads,
      failed heads, open heads, children);
    - every planned head has exactly `units` distinct identities
      (`split_part(e,'/',1..3)`);
    - every completed planned head has `units` children;
    - failed-planning heads store no plan.
- [ ] **Step 2: Rewrite `TestPerfRoundsStorage` as the decision test.** The
  test stops calling `t.Errorf` on size. It runs subtests `model20` and
  `model25`. `model25` calls `widenRunCheckForProbe` before seeding.
  - Per model, report rows, heads and children, heap, TOAST, index sizes,
    `sum(pg_column_size(planned_units))` (variant A) and B per planned
    head (divided by planned heads only).
  - On `model25`, after the reads, measure variant B in one transaction:
    1. `UPDATE assets_sync_runs SET planned_units = $plan WHERE
       resource_type = 'planning' AND parent_run_id IS NULL AND
       planned_units IS NULL AND status = 'failed'`;
    2. assert that the rows affected equal `FailedHeads` (> 0), and that
       the planned-head count is now 172,800;
    3. read the sum (B) and assert B ≥ A;
    4. roll back, then assert that A's planned-head count and byte sum
       are back.
  - Print bytes as decimal integers and MiB, and exactly one decision line:
    - `decision: variant B <n> B > 200000000 B → assets_sync_plans (triggered)`;
    - `decision: variant B <n> B ≤ 200000000 B → planned_units stays (not triggered)`.
  - **Rounds reads**, with the spec method (S 2066–2078), on both models.
    The fixture's real account IDs go into `expectRounds`.
    `assertRoundsReads` checks, before any timing:
    - under `System()` and an all-accounts unconditional four-family grant,
      each of the four list reads has total = the matching `roundExpect`
      filtered total (`All`, `Latest`, `Partial`, `LatestComplete`) and
      first-page occupancy `min(20, total)`. The summary's four buckets and
      `Progress` equal `Summary` and `Progress`;
    - **positive control**: a one-account whole-account grant (all four
      families, unconditional) on an account `A*` whose expected latest
      state is `complete`, chosen from `exp.Accounts`. Unfiltered gives
      8,640 with 20 items; `latest=true` gives 1; `latest=true&state=complete`
      gives 1; the summary has `Accounts = 1, Complete = 1`;
    - **denial**: the one-account conditional combination (instance grant
      with region and `env=prod`, plus a network grant) reads no whole
      account. Every list is an empty page with total 0, and the summary
      has `Accounts = 0`.

    Then each read is timed under each scope. The denial is timed
    separately, and it never stands in for a positive case. Gate: the
    positive p95 ≤ 100 ms. Statement capture and `EXPLAIN` stay outside
    the timed calls. Task 8 reuses `assertRoundsReads` unchanged for
    `model25PlanID`.
- [ ] **Step 3: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-storage go test -tags dbtest -count=1 -timeout 3h ./tests/perf -run 'TestPerfRoundsStorage' -v
  ```

  Expected: PASS, with both models seeded, every self-check passing and
  both variants printed. The spec estimates A ≈ 198.0 MB and
  B ≈ 201.8 MB.
- [ ] **Step 4: Decision record and caller check.**
  - Add a "Phase 2 PR 4 measurements" subsection to
    `docs/architecture/inventory.md`. It holds the environment line, both
    models' storage tables, variants A and B in bytes, the threshold and
    the decision.
  - Run `go vet -tags dbtest ./tests/perf`, then `go test -tags dbtest
    -count=1 ./tests/perf` without `OPTIMUS_PERF`. Expected: everything
    compiles, the opt-in measurements SKIP, and the ordinary tests
    (`TestDecideOverviewVariant`, `TestExpectRounds`) PASS.
- [ ] **Step 5: Branch.** Report the decision line to the controller, then
  take the branch it names:
  - **triggered**: execute Tasks 2–9;
  - **not triggered**: execute Tasks 2, 7 and 9, skipping Tasks 3, 4, 5, 6
    and 8. Under "If not triggered" each task lists what is dropped and
    what replaces it.
- [ ] **Step 6: Commit** `test(assets): PR 4 rounds-storage decision at 25 units`

### Task 2: Migration 00030 shared CHECKs, Down refusal and head-30 release checks

**Files:**
- Create: `migrations/00030_prepare_edge_rounds.sql`.
- Create: `cmd/optimus/migrate_edge_rounds_test.go`.
- Create: `internal/modules/assets/sync/runs/edge_admission_dbtest_test.go`.
- Modify:
  - `migrations/embed_test.go`;
  - `cmd/optimus/migrate_test.go`;
  - `cmd/optimus/migrate_multicloud_acceptance_test.go`;
  - `scripts/release/smoke.py`;
  - `scripts/release/test_release.py`.

**Interfaces:**
- Produces: schema head 30 with the widened value lists. No Go API change.

- [ ] **Step 1: Write the failing tests.**
  - `TestRunGoose_UpAppliesAllMigrations`:
    `require.Equal(t, int64(30), maxVersion, "current schema must end at 00030")`.
  - `migrations/embed_test.go`: `names` gains `"prepare_edge_rounds"`, and
    `require.Len(t, collected, 30)`.
  - Multicloud acceptance:
    - all three version checks expect 30;
    - in `TestFreshBaselinePopulatedDownAndReinitialize`, after
      populating, insert one `network_edge` child under the completed
      head, whose plan holds only legacy elements;
    - assert that `goose.DownTo(…, 0)` fails with the Down message;
    - delete that child in the test (outside Down), then run the existing
      Down-to-zero path and re-initialization unchanged.
  - New `TestMigration00030Checks` (raw Postgres, from head 29):
    - after `up` to 30, these succeed: a `network_edge` child and a
      `route` child under a planning head, and `assets_changes` rows with
      family `eip`, `nat_gateway` and `route_table`;
    - `resource_type = 'bogus'` and `family = 'bogus'` fail with
      `23514`.
  - New `TestMigration00030DownRefused`, one subtest per condition, each
    from a fresh head-30 database. Each condition is isolated: the edge
    run or unit sits under a head whose plan holds only legacy elements,
    so no other guard can mask a missing one. Conditions:
    1. a successful round with a `network_edge` child;
    2. a round whose `network_edge` child failed;
    3. an open head whose inline plan holds
       `network_edge/region/region-a/region-a`, with no child yet ("open
       heads before first admission");
    4. an `assets_sync_units` row of type `route`;
    5. an `eip` change row.

    Each subtest asserts:
    - `goose.DownTo(…, 29)` fails with a message containing `populated
      edge schema: restore from backup`;
    - `GetDBVersion` is still 30;
    - the `row_to_json` snapshots of `assets_sync_runs`,
      `assets_sync_units` and `assets_changes` are unchanged;
    - `up` is a no-op (version 30, snapshots unchanged).
  - New `TestMigration00030EmptyEdgeRollback`. With legacy-family rounds
    and change rows present, Down to 29 succeeds. Afterwards a
    `network_edge` run and an `eip` change fail with `23514`, and the
    original rows are intact. `up` succeeds again.
  - New `TestEdgeChildAdmissionAtHead30` (`runs` dbtest). This is the
    spec's "real child writes after widening". Under a head whose plan
    holds a `network_edge` identity (written through
    `FinishPlanningSuccessTx`), `Repo.InsertUnit` with `ResourceType:
    "network_edge"` is admitted, and `FinishUnitSuccessTx` settles it. An
    unplanned `route` identity is refused with `ErrAdmissionRefused`.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test ./migrations -run TestEmbed -count=1
  go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestRunGoose_UpAppliesAllMigrations|TestMigration00030|TestMulticloud|TestFreshBaselinePopulatedDownAndReinitialize'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run TestEdgeChildAdmissionAtHead30
  ```

  Expected: FAIL (29 files; version 29; `23514` on `network_edge`).
- [ ] **Step 3: Create the migration** with this content:

  ```sql
  -- +goose Up
  -- Shared value lists for the Phase 2 edge units and families of all three
  -- providers; 00031–00033 only add tables. Applied with every writer
  -- drained: each swap holds ACCESS EXCLUSIVE until commit, including its
  -- validation scan (duration measured, docs/architecture/inventory.md).
  ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
  ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
    ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route'));
  ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
  ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
    ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table'));

  -- +goose Down
  -- A populated edge schema is never downgraded: deleting rows would leave
  -- final counts, coverage, fences and baselines inconsistent. Restore the
  -- pre-upgrade backup instead.
  -- +goose StatementBegin
  DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM assets_sync_runs WHERE resource_type IN ('network_edge','route'))
       OR EXISTS (SELECT 1 FROM assets_sync_units WHERE resource_type IN ('network_edge','route'))
       OR EXISTS (SELECT 1 FROM assets_sync_runs h CROSS JOIN LATERAL unnest(h.planned_units) AS e(u)
                  WHERE h.planned_units IS NOT NULL AND split_part(e.u, '/', 1) IN ('network_edge','route'))
       OR EXISTS (SELECT 1 FROM assets_changes WHERE family IN ('eip','nat_gateway','route_table')) THEN
      RAISE EXCEPTION 'populated edge schema: restore from backup';
    END IF;
  END $$;
  -- +goose StatementEnd
  ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
  ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
    ('instance','vpc','subnet','firewall','database'));
  ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
  ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
    ('instance','network','database','security_group','subnet','firewall','planning'));
  ```

  `split_part` is used instead of `LIKE 'network_edge/%'`, because `_` is a
  `LIKE` wildcard.
- [ ] **Step 4: Release checks.**
  - `smoke.py` asserts `"41"` tables and head `"30"`, with the message
    `fresh baseline must contain 40 business tables and Goose head 30`.
  - The `test_release.py` `max(version_id)` stub prints `30`.
- [ ] **Step 5: Run** the Step 2 commands, then `make test-release` and the
  per-task gate. Expected: PASS (41 tables, head 30).
- [ ] **Step 6: Commit** `feat(assets): migration 00030 shared edge CHECKs`

### Task 3: Plan storage in 00030: table, backfill, Down re-inline (triggered)

**Deployment note.** Do not deploy a build or upgrade Dev from this task's
boundary. A binary at this boundary reads backfilled heads as planless.
Tasks 3–6 ship together, and the drained upgrade restarts only the complete
binary.

**Files:**
- Modify: `migrations/00030_prepare_edge_rounds.sql`.
- Create: `internal/modules/assets/sync/runs/plan.go`.
- Create: `internal/modules/assets/sync/runs/plan_test.go`.
- Modify:
  - `internal/models/assets.go` (`AssetsSyncRun.PlanID`, new
    `AssetsSyncPlan`);
  - `cmd/optimus/migrate_edge_rounds_test.go`;
  - `cmd/optimus/migrate_test.go` (table list);
  - `cmd/optimus/migrate_sync_rounds_test.go`: only
    `TestSyncRunModelWritesNulls` moves to a head-30 database, because
    GORM now inserts `plan_id`. It asserts `plan_id IS NULL` too. The other
    tests there stay pinned at 26/27;
  - `cmd/optimus/migrate_multicloud_acceptance_test.go`;
  - `scripts/release/smoke.py`;
  - `scripts/release/test_release.py` (`information_schema` stub `42`).

**Interfaces:**
- Produces:

  ```go
  // models
  PlanID *uint64 `gorm:"column:plan_id"` // on AssetsSyncRun
  type AssetsSyncPlan struct {
      ID       uint64      `gorm:"column:id;primaryKey"`
      PlanHash []byte      `gorm:"column:plan_hash"`
      Units    StringArray `gorm:"column:units;type:text[]"`
  }
  func (AssetsSyncPlan) TableName() string { return "assets_sync_plans" }

  // runs/plan.go
  // CanonicalPlan returns a sorted (byte order) copy of units. It fails on
  // an empty list, an empty element or a duplicate.
  func CanonicalPlan(units []string) ([]string, error)
  // PlanHash is SHA-256 over, per element in order: decimal UTF-8 byte
  // length, ':', the element bytes (ruling 4). The 00030 backfill computes
  // the same.
  func PlanHash(canonical []string) []byte
  ```

- [ ] **Step 1: Write the failing tests.**
  - `runs.TestCanonicalPlan`:
    - `{"b","a"}` → `{"a","b"}`;
    - `{}`, `{""}` and `{"a","a"}` return an error;
    - the input slice is not modified.
  - `runs.TestPlanHash`:
    - the hash of `{"ab","c"}` differs from `{"a","bc"}`;
    - `{"1:a"}` differs from `{"a"}`;
    - a fixed vector: `PlanHash([]string{"a","bc"})` equals
      `sha256("1:a2:bc")`;
    - a multi-byte element (`"é"`) is length-prefixed `2:`.
  - `TestMigration00030PlanBackfill` (raw Postgres, UTF-8 test database).
    At head 29, insert these plans:
    - **P1** = `{instance/region/region-a/region-a, network/region/region-a/region-a}`,
      on one closed head each of accounts A and B;
    - **P2** = the Review Focus 1 five-element plan, on one open head of A
      with two successful children, one running child and no child for
      two pending identities;
    - **P3** = `{"1:a/x/y/z", "a/é/y/z"}` on one closed head of B.

    Also insert one failed-planning head with no plan, and legacy rows.
    Record, before `up`: head, child, planned, open and distinct-plan
    counts, and `row_to_json` of every run with its effective plan. Then
    `up` to 30 and assert:
    - `assets_sync_plans` has exactly three rows, with `units` equal to
      P1, P2 and P3;
    - every formerly planned head has `planned_units IS NULL` and a
      `plan_id` whose `units` equal its original array;
    - each `plan_hash` equals `runs.PlanHash(units)` computed in Go
      (ruling 4 parity);
    - the failed head has both columns NULL;
    - all recorded counts and the non-plan columns are preserved;
    - `idx_assets_sync_runs_open_heads` has the spec's predicate (from
      `pg_get_indexdef`), and `idx_assets_sync_runs_plan` exists.
  - `TestMigration00030Atomic`. This is an independent oracle for
    single-transaction Up. At head 29:
    1. reserve the final relation name with `CREATE INDEX
       idx_assets_sync_runs_plan ON cloud_accounts(id)` and record the
       snapshots;
    2. `up` fails;
    3. Goose is still 29, the snapshots and the 00027 CHECK and open-head
       index definitions survive, the value CHECKs are the 00019/00028
       ones, and `assets_sync_plans` and `plan_id` are absent;
    4. drop the collision and `up` again. It succeeds.
  - `TestMigration00030PlanConstraints`. The following fail with `23514`:
    - `plan_id` plus `planned_units` on one head;
    - `plan_id` on a unit child;
    - `units = '{}'` in `assets_sync_plans`.

    In addition:
    - a duplicate `plan_hash` fails with `23505`;
    - deleting a referenced plan fails with `23503`;
    - an inline-only head is still accepted (the inline regression shape).
  - `TestMigration00030PlanDown`:
    - with plan-ID and inline heads and no edge data, Down to 29 succeeds.
      Each head's `planned_units` equals its former effective plan, the
      table, column, FK and plan index are gone, and the 00027 CHECK and
      open-head index definitions are restored (compare to the definitions
      read at head 29 before upgrading);
    - `up` again re-backfills to the same `units`;
    - a refusal subtest: a **plan-ID** head whose plan holds
      `route/global/global/` is refused with the Down message. It has no
      edge run or unit, so only the effective-plan guard can catch it. The
      runs, units, changes **and `assets_sync_plans`** snapshots are
      unchanged.
  - Multicloud acceptance:
    - the business-table length becomes 41;
    - the populated statements add one `assets_sync_plans` row and one
      closed head referencing it by `plan_id`, so every table is non-empty;
    - the refusal and Down-to-zero path from Task 2 still pass.
  - `TestRunGoose_UpAppliesAllMigrations`: the expected table list gains
    `assets_sync_plans`.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test ./internal/modules/assets/sync/runs -run 'TestCanonicalPlan|TestPlanHash' -count=1
  go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestMigration00030|TestRunGoose_UpAppliesAllMigrations|TestMulticloud|TestFreshBaselinePopulatedDownAndReinitialize|TestSyncRunModelWritesNulls'
  ```

- [ ] **Step 3: Implement `CanonicalPlan` and `PlanHash`** in `runs/plan.go`.
  Use `crypto/sha256`, `strconv.Itoa(len(e))`, `slices.Clone` and
  `slices.Sort`.
- [ ] **Step 4: Extend the migration.**
  - Up, after the CHECK swaps, in this order (the plan index is created
    last):

    ```sql
    -- Deduplicated, immutable round plans (Phase 2 PR 4 rounds-storage
    -- decision). The UNIQUE index is on the hash: a plan array can exceed
    -- the btree row limit. plan_hash = sha256 over, per element in order,
    -- decimal UTF-8 byte length || ':' || UTF-8 element (runs.PlanHash).
    CREATE TABLE assets_sync_plans (
      id        BIGSERIAL PRIMARY KEY,
      plan_hash BYTEA  NOT NULL UNIQUE,
      units     TEXT[] NOT NULL CHECK (cardinality(units) > 0)
    );
    ALTER TABLE assets_sync_runs ADD COLUMN plan_id BIGINT NULL REFERENCES assets_sync_plans(id) ON DELETE RESTRICT;
    ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_planned;
    -- Backfill (writers drained): distinct plans, then every planned head,
    -- open heads included; the reaper closes those through the effective plan.
    INSERT INTO assets_sync_plans (plan_hash, units)
    SELECT (SELECT sha256(string_agg(convert_to(octet_length(convert_to(x.e, 'UTF8'))::text || ':', 'UTF8') || convert_to(x.e, 'UTF8'), ''::bytea ORDER BY x.o))
            FROM unnest(d.u) WITH ORDINALITY AS x(e, o)), d.u
    FROM (SELECT DISTINCT planned_units AS u FROM assets_sync_runs WHERE planned_units IS NOT NULL) d;
    UPDATE assets_sync_runs r SET plan_id = p.id, planned_units = NULL
    FROM assets_sync_plans p WHERE r.planned_units = p.units;
    ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_planned CHECK (
         (planned_units IS NULL AND plan_id IS NULL)
      OR (resource_type = 'planning' AND (
           (planned_units IS NOT NULL AND plan_id IS NULL AND cardinality(planned_units) > 0)
        OR (planned_units IS NULL AND plan_id IS NOT NULL))));
    DROP INDEX idx_assets_sync_runs_open_heads;
    CREATE INDEX idx_assets_sync_runs_open_heads ON assets_sync_runs(id)
      WHERE resource_type = 'planning' AND (planned_units IS NOT NULL OR plan_id IS NOT NULL) AND closed_at IS NULL;
    -- RESTRICT checks and the prune sweep probe heads by plan.
    CREATE INDEX idx_assets_sync_runs_plan ON assets_sync_runs(plan_id) WHERE plan_id IS NOT NULL;
    ```

  - Down:
    - In the refusal block, replace the inline-plan condition with the
      effective-plan form:
      `EXISTS (SELECT 1 FROM assets_sync_runs h LEFT JOIN assets_sync_plans p ON p.id = h.plan_id CROSS JOIN LATERAL unnest(COALESCE(p.units, h.planned_units)) AS e(u) WHERE split_part(e.u, '/', 1) IN ('network_edge','route'))`.
    - Then, before restoring the value CHECKs:
      1. `DROP INDEX idx_assets_sync_runs_plan, idx_assets_sync_runs_open_heads`;
      2. drop `ck_assets_sync_run_planned`;
      3. `UPDATE assets_sync_runs r SET planned_units = p.units, plan_id = NULL FROM assets_sync_plans p WHERE r.plan_id = p.id`;
      4. `ALTER TABLE assets_sync_runs DROP COLUMN plan_id` (drops the FK);
      5. `DROP TABLE assets_sync_plans`;
      6. re-add the 00027 `ck_assets_sync_run_planned` and
         `idx_assets_sync_runs_open_heads`, verbatim from
         `00027_add_sync_units_and_rounds.sql`.

      Unreferenced plans are no head's effective plan and are dropped
      with the table.
- [ ] **Step 5: Model fields and release checks.**
  - `smoke.py` asserts `"42"` and head `"30"`, with the message `fresh
    baseline must contain 41 business tables and Goose head 30`.
  - The `test_release.py` `information_schema` stub prints `42`.
- [ ] **Step 6: Run** the Step 2 commands, then `make test-release`,
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/...` and
  the per-task gate. Expected: PASS (42 tables, head 30). Nothing outside
  the migration writes `plan_id` yet.
- [ ] **Step 7: Commit** `feat(assets): 00030 deduplicated round plans`
- **If not triggered:** this task is dropped. 00030 stays the Task 2 file,
  with no `plan.go`, no model fields, no plan index, and table counts at
  41 / 40.

### Task 4: Effective-plan fragment in every reader (triggered)

**Files:**
- Modify:
  - `internal/modules/assets/sync/runs/plan.go`;
  - `internal/modules/assets/sync/runs/repo.go` (`InsertUnit`; the inline
    `planned_units = ?` SET of `FinishPlanningSuccessTx` moves to
    `plan.go` as `inlinePlanSetSQL`);
  - `internal/modules/assets/sync/runs/rounds.go` (`unitsSQL`,
    `finalZeroSQL`, the detail's unplanned-runs statement);
  - `internal/modules/assets/sync/runs/expiry.go` (`interruptSetSQL`
    becomes a `var` with `finalZeroSQL`);
  - `internal/modules/assets/sync/runs/rounds_write.go` (`CloseRound`);
  - `internal/modules/assets/sync/runs/reap.go` (`openHead` becomes a
    package `var`, built once);
  - `tests/perf/rounds_perf_dbtest_test.go` (`pass2SQL` uses the new
    predicate).
- Create: `internal/modules/assets/sync/runs/effective_plan_dbtest_test.go`.
- Modify: `internal/modules/assets/sync/runs/plan_test.go`.

**Interfaces:**
- Consumes: Task 3 schema.
- Produces (unexported, package `runs`):

  ```go
  // effectivePlanSQL renders the effective plan (text[] or NULL) of the head
  // with alias a: COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = a.plan_id), a.planned_units).
  func effectivePlanSQL(a string) string
  // hasPlanSQL renders "(a.planned_units IS NOT NULL OR a.plan_id IS NOT NULL)";
  // a == "" renders unqualified columns (SET lists).
  func hasPlanSQL(a string) string
  // planColumnsSQL is the head column list a locking CTE must carry for the
  // fragments: "plan_id, planned_units".
  const planColumnsSQL = "plan_id, planned_units"
  // stalePlanSQL renders "COALESCE(a.plan_id IS NOT NULL AND a.<planCol> IS NULL, FALSE)".
  func stalePlanSQL(a, planCol string) string
  // inlinePlanSetSQL is the temporary inline plan SET of the writer; Task 5 removes it.
  const inlinePlanSetSQL = "planned_units = ?::text[]"
  // insertUnitAttempt is a test seam, nil in production: called after each
  // InsertUnit attempt that inserted no row, with the observed stale flag;
  // its result replaces the flag (tests force repeated stale results).
  var insertUnitAttempt func(attempt int, stale bool) bool
  ```

- [ ] **Step 1: Write the failing tests.**
  - `runs.TestPlanColumnsOnlyThroughFragment` (unit; a maintenance check,
    ruling 9). It parses every non-test `.go` file under `internal/` with
    `go/parser` and visits `*ast.BasicLit` strings, skipping `ast.Field`
    tags. It fails when a literal contains `planned_units`, `plan_id` or
    `assets_sync_plans`, except in two places:
    - any literal in `sync/runs/plan.go`;
    - the single return literal of `models.AssetsSyncPlan.TableName`.

    It also fails if any literal contains `UPDATE assets_sync_plans`. The
    test stays enabled at every later task boundary.
  - `TestEffectivePlanParity` (dbtest). Operations map to eligible shapes
    only, with a fresh fixture per mutation. Each shape has an inline twin
    (plan written by raw SQL, the preserved inline regression fixture) and
    a plan-ID twin (shared plan row), on two accounts with identical
    children.

    | Shape | Operation | Explicit expectation (both twins) |
    |---|---|---|
    | `closed_completed` (stored finals) | `Round`, `Rounds` (`state=complete`) | state `complete`, finals as stored |
    | `closed_running_child` (finals NULL) | `Round`, `Rounds`, `RoundSummary` | state and live counts as seeded |
    | `open_settled` (all children terminal) | `CloseRound(StopNone)` | `OutcomeApplied`; exact stored finals (planned 3, succeeded 2, empty 1, failed 1, interrupted 0, omitted 0) |
    | `open_incomplete` (one pending) | `CloseRound(StopNone)` | `OutcomeDeferred`; head unchanged |
    | `open_pending` | `InsertUnit` (pending identity, then an unplanned one) | admitted with exactly one new child; then `ErrAdmissionRefused` with no new child |
    | `expired_open` (children settled) | `ReapExpired` | closed `expired` with exact finals |
    | `stray` (a child outside the plan) | `Round` | the child is in `unplanned_runs`, and `planned` excludes it |

    - Each result's stable fields (states, counts, unit identities in
      order, close reasons, finals) are compared with the explicit
      expectation, then with the twin. Twin equality alone is not
      accepted.
    - `planning_failed` and `skipped` heads have no storage twin. One of
      each is asserted to store both columns NULL and zero finals, and to
      read unchanged.
  - `TestEffectivePlanInFlightUpgrade` (dbtest, raw Postgres from head 29;
    Review Focus 1):
    1. build the open head of Review Focus 1 at head 29, with both
       successful children at `items_seen > 0` (so the expected empty count
       is 0). Then `up` to 30, and wrap the database in `runs.NewRepo`;
    2. `InsertUnit` admits one pending identity, so two children are
       running;
    3. move `expires_at` into the past for the head and both running
       children;
    4. `ReapExpired` reports `Runs: 2` (pass 1) and `Heads: 1` (pass 2).

    The head is closed `expired` with finals planned 5, succeeded 2,
    empty 0, failed 0, interrupted 2, omitted 1.
  - `TestInsertUnitAdmissionRetry` (dbtest, two sessions; ruling 3).
    Subtests:
    - `concurrent_attach`:
      1. session P begins, inserts a new plan, and updates the running
         head to `status = 'success'` with `plan_id`, holding the row
         lock;
      2. `InsertUnit` starts in a worker;
      3. the barrier waits until P's PID is in the worker backend's
         `pg_blocking_pids`, then P commits;
      4. assert exactly one re-run (`insertUnitAttempt` called once with
         `stale = true`), admission, and exactly one child for the
         identity.
    - `closed_between`: as `concurrent_attach`, but the seam, at attempt 1,
      closes the head from another session. Assert `ErrAdmissionRefused`
      and zero children.
    - `expired_between`: the seam expires the head instead. Assert
      `ErrAdmissionRefused` and zero children.
    - `repeated_stale`: the seam forces `stale = true` on both attempts.
      Assert an error that is not `ErrAdmissionRefused`, after exactly 2
      attempts, and zero children.
    - `missing_head`: an unknown head ID. Assert `ErrAdmissionRefused`, a
      stale flag observed `false`, and no re-run.
    - `unplanned` and `duplicate` (a second child for one identity):
      assert `ErrAdmissionRefused` and an unchanged child count.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test ./internal/modules/assets/sync/runs -run TestPlanColumnsOnlyThroughFragment -count=1
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestEffectivePlan|TestInsertUnitAdmissionRetry'
  ```

- [ ] **Step 3: Implement the fragments and rewrite each reader.**
  - `unitsSQL`: the plan re-read by ID becomes
    `(SELECT <effectivePlanSQL("hp")> AS units FROM assets_sync_runs hp WHERE hp.id = h.id) hp`
    with `unnest(COALESCE(hp.units, '{}'::text[]))`.
  - The detail's unplanned-run statement uses
    `unnest(COALESCE(<effectivePlanSQL("h")>, '{}'::text[]))`.
  - `finalZeroSQL`: `planned_units IS NULL` becomes `NOT <hasPlanSQL("")>`.
    It and its dependant `interruptSetSQL` change from `const` to package
    `var`, built once at init.
  - `CloseRound`: `has_plan` uses `hasPlanSQL("h")`, `complete` uses
    `effectivePlanSQL("h")`, and the update guard uses
    `hasPlanSQL("h")`.
  - `reap.go`: `openHead` becomes a `var` using `hasPlanSQL("r")`. This
    keeps the re-created open-head index usable; Task 8 asserts it in the
    plan.
  - `FinishPlanningSuccessTx` uses `inlinePlanSetSQL` (behaviour unchanged
    until Task 5).
  - `InsertUnit`: one statement per attempt. Its result DTO is nullable:

    ```go
    type admitRow struct {
        ID        *uint64
        Attempt   *int64
        StartedAt *time.Time
        ExpiresAt *time.Time
        StalePlan bool
    }
    ```

    ```sql
    WITH h AS MATERIALIZED (
      SELECT id, resource_type, status, closed_at, expires_at, started_at, cloud_account_id, provider, scope_revision, <planColumnsSQL>
      FROM assets_sync_runs WHERE id = ? FOR SHARE),
    e AS MATERIALIZED (SELECT h.*, <effectivePlanSQL("h")> AS plan FROM h),
    ins AS (INSERT INTO assets_sync_runs (… unchanged …)
      SELECT … FROM e
      WHERE … unchanged guards on e … AND ?::text = ANY(e.plan) AND NOT (<r.expiredSQL("e", "clock_timestamp()")>)
      RETURNING id, attempt, started_at, expires_at)
    SELECT ins.id, ins.attempt, ins.started_at, ins.expires_at,
           COALESCE((SELECT <stalePlanSQL("e", "plan")> FROM e), FALSE) AS stale_plan
    FROM (SELECT 1) one LEFT JOIN ins ON TRUE
    ```

    The results:
    - success requires exactly one row with a non-NULL `ID`;
    - a NULL `ID` with `stale_plan` re-runs the whole statement once
      (attempt 2), after the `insertUnitAttempt` seam;
    - a NULL `ID` on attempt 2 that is stale again →
      `errors.New("round plan not visible after head lock")`;
    - any other NULL `ID` → `ErrAdmissionRefused`, and `23505` →
      `ErrAdmissionRefused`, as in 1B.

    Update the `InsertUnit` doc comment: membership is evaluated on the
    locked head row through the effective plan, with the ruling 3 retry.
  - Health (`health.go`) and coverage (`history/timeline.go`) read no plan
    (verified at `084bbba`). The account `last_round` and the overview
    read through `LatestRoundsTx`/`RoundSummaryTx` → `roundsDerive`, which
    is covered by `unitsSQL`.
- [ ] **Step 4: Run** the Step 2 commands, then
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/... ./cmd/optimus/...`,
  `go vet -tags dbtest ./...` and the per-task gate. Expected: PASS. The
  existing inline-writing dbtests are the preserved inline regression
  fixture, and they pass unchanged.
- [ ] **Step 5: Commit** `feat(assets): effective round plan in every reader`
- **If not triggered:** this task is dropped. The readers keep
  `planned_units`, and there is no fragment, source-scan test or stale
  flag.

### Task 5: Plan writer: get-or-create inside the pin transaction (triggered)

**Files:**
- Modify:
  - `internal/modules/assets/sync/runs/plan.go` (remove
    `inlinePlanSetSQL`);
  - `internal/modules/assets/sync/runs/repo.go` (`FinishPlanningSuccessTx`);
  - `internal/modules/assets/sync/scoped_engine.go` (the `after_plan`
    failpoint, comment);
  - `internal/modules/assets/sync/fence.go` (no change expected: verify
    that `ErrPlanHashMismatch` and `ErrPlanUnavailable` are **not** in
    `typedOutcomes`, so they map to `10002`).
- Modify the existing tests that follow the production writer (I5):
  - `sync/expiry_engine_dbtest_test.go` (`TestPlanningSuccessWritesPlan`):
    the failpoint callback becomes stage-aware (`after_pin`, then
    `after_plan`). At `after_pin`, both columns are NULL. On success, it
    asserts that `PlanID` is set, the resolved units are exactly the two
    elements, and `PlannedUnits` is nil;
  - `runs/expiry_dbtest_test.go` (lines ~319 and ~351) and
    `runs/rounds_write_dbtest_test.go` (lines ~72–90): replace the
    `*PlannedUnits` dereferences with a helper,
    `effectivePlan(t, gdb, headID) []string`, plus `PlanID` assertions.
    Closure keeps both the plan ID and the units unchanged;
  - `runs/admission_dbtest_test.go` (`TestChildrenShareTheHeadAccount`):
    the plan change after admission switches that fixture to inline in
    one statement (`SET plan_id = NULL, planned_units = ARRAY[?]`);
  - `sync/rounds_engine_dbtest_test.go` ("refused admission", lines
    ~120–124): repoint the head to a distinct plan without the element.
    The test inserts a plan row with `runs.PlanHash`, then `UPDATE … SET
    plan_id`;
  - `sync/persistence_dbtest_test.go` ("planning write"): the trigger
    fires on attachment (`NEW.plan_id IS NOT NULL AND OLD.plan_id IS
    NULL`).

  Separately constructed inline cases stay inline:
  `runs/{rounds,prune,reap,focus}_dbtest_test.go`,
  `account/last_round_dbtest_test.go`,
  `overview/snapshot_dbtest_test.go`, `cmd/optimus/*`, and
  `sync/reaper_engine_dbtest_test.go:111` (a failed head). That last one
  also gains `require.Nil(t, head.PlanID)`.
- Create:
  - `internal/modules/assets/sync/runs/plan_write_dbtest_test.go`;
  - `internal/modules/assets/sync/plan_engine_dbtest_test.go`.

**Interfaces:**
- Consumes: `CanonicalPlan`, `PlanHash` (Task 3); `lockRunTx`,
  `expiredSQL`, `afterGuardedUpdate` (existing).
- Produces:

  ```go
  var ErrPlanHashMismatch = errors.New("stored round plan differs from its hash")
  var ErrPlanUnavailable  = errors.New("round plan could not be created or locked")
  const planAttempts = 3
  // planStage is a test seam, nil in production, called with
  // "after_conflict" (ON CONFLICT returned no row), "after_lock" (FOR KEY
  // SHARE row read) and "before_attach" (just before the head UPDATE). db
  // is the planner's own transaction.
  var planStage func(stage string, db *gorm.DB)
  // getOrCreatePlanTx returns the plan ID for canonical, created or reused
  // and locked FOR KEY SHARE in db's transaction. ok=false means the
  // conflicting row vanished (prune) and the attempt is spent.
  func getOrCreatePlanTx(db *gorm.DB, canonical []string, hash []byte) (id uint64, ok bool, err error)
  // attachPlanTx is the guarded head update: status success, finished_at,
  // plan_id; rows affected 1 or ErrRunInterrupted.
  func (r *Repo) attachPlanTx(db *gorm.DB, headID, planID uint64) error
  ```

  `FinishPlanningSuccessTx(ctx, tx, headID, planned)` keeps its signature.
  Its new flow:
  1. canonicalize, hash;
  2. `lockRunTx` (unchanged checks);
  3. `db.Exec("SAVEPOINT round_plan").Error`, returned at once if it
     fails;
  4. loop `attempt := 1 … planAttempts`, with fresh result variables per
     attempt:
     - `getOrCreatePlanTx`: `ok=false` spends the attempt;
     - `attachPlanTx`;
     - on `23503` from either step, run checked `db.Exec("ROLLBACK TO
       SAVEPOINT round_plan").Error`. If that fails, return its error and
       stop. Otherwise continue;
     - any other error returns at once;
  5. exhaustion returns `ErrPlanUnavailable`.

  An expired head returns `ErrRunInterrupted` from `attachPlanTx` and
  attaches nothing; the caller's rollback undoes the pin.

- [ ] **Step 1: Write the failing tests.** Each runs inside a transaction
  that first performs the pin marker (Conventions).
  - `TestPlanGetOrCreate`:
    - account A's planning creates a plan;
    - account B's planning, with the same units in a different input
      order, reuses the **same** ID;
    - a third, different plan creates a second row;
    - `units` are stored canonical;
    - each head has `plan_id` set and `planned_units` NULL.
  - `TestPlanRowsImmutable` (ruling 9):
    1. record the expected set `{id, units, xmin}` of two plans, each
       referenced by several heads;
    2. run reuse by another planning, admission, `CloseRound`,
       `ReapExpired`, and a `Prune(1)` whose eligible rounds still leave
       both plans referenced;
    3. the surviving set equals the expected set exactly: no plan
       missing, added, rewritten or with a new `xmin`.
  - `TestPlanHashMismatchGuard` (an isolated world: no real plan for
    X):
    1. insert a forged row `(PlanHash(X), units = Y)`;
    2. `FinishPlanningSuccessTx` with X returns `ErrPlanHashMismatch`;
    3. after the caller's rollback, the head is `running` with both
       columns NULL, the pin marker is unchanged and the plan count is 1.
  - `TestPlanAttachForeignKeySavepoint`:
    1. start from an **initially unreferenced** plan U for the same units
       (so the in-transaction `DELETE` cannot hit `RESTRICT`);
    2. the `before_attach` seam, once, runs `DELETE FROM
       assets_sync_plans WHERE id = U` on the planner's own transaction,
       so the attach raises `23503`.

    Assert:
    - the call succeeds on attempt 2 and attaches U (restored by the
      rollback to the savepoint), with the canonical units;
    - a following `SELECT 1` on the same transaction succeeds;
    - the commit keeps the pin marker.
  - `TestPlanAttemptsBounded`. The seam deletes on every attempt; then:
    - the call returns `ErrPlanUnavailable` after exactly 3
      `before_attach` calls, and nothing is attached;
    - a variant that makes the first `after_conflict` lookup miss (the
      seam deletes the conflicting unreferenced row from another session
      and commits) and then FK-fails twice also stops at 3 attempts in
      total.
  - `TestPlanRollbackFailureStops`: the seam runs `RELEASE SAVEPOINT
    round_plan` and then the forcing `DELETE` on the planner's
    transaction. The checked `ROLLBACK TO` fails, the call returns that
    error after 1 attempt, and nothing commits.
  - `TestPlanAttachExpiredHead`: the head's `expires_at` is in the past.
    The call returns `ErrRunInterrupted`; after rollback no new plan row
    exists, the head has no `plan_id` and the pin marker is unchanged.
  - `TestPlanLargeArray` (Review Focus 4):
    - 300 elements of the form `instance/zone/<hex(sha256(i))[:24]>-z/<hex(sha256(i))[24:40]>`,
      deterministic and incompressible;
    - assert that `pg_column_size(units) > 2048` after storage;
    - reuse by a second head returns the same ID;
    - in a separate world, a forged same-hash row for that plan is
      detected.
  - Engine (`sync` package, real pin):
    - `TestRoundPlanRollback`: `roundFailpoint("after_plan")` returns an
      error. Afterwards the head is `failed` with stored `10002`,
      `assets_sync_plans` is empty, and the pinned identity is unchanged.
    - `TestRoundPlanHashMismatch`: forge a row for the account's plan
      hash, then run `RunAccount`. Assert:
      - the head is `failed` with stored `10002` and `asset persistence
        failed`;
      - no stored error, returned error or captured log contains any
        plan element;
      - the head has no `plan_id`, the pinned identity is unchanged, and
        no child exists.
    - `TestRoundPlanReusedAcrossRounds`: two successful engine rounds of
      one account share one `plan_id`, and their details match.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestPlan'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync -run 'TestRoundPlan|TestPlanningSuccessWritesPlan|TestPersistence|TestRounds'
  ```

- [ ] **Step 3: Implement** `getOrCreatePlanTx`, `attachPlanTx` and the new
  `FinishPlanningSuccessTx` flow (Interfaces). All plan SQL lives in
  `plan.go`.
  - Verification compares the locked row's `units` to `canonical` in Go
    (`slices.Equal`).
  - Remove `inlinePlanSetSQL`.
  - Add the `after_plan` failpoint in `scoped_engine.go`, right after
    `FinishPlanningSuccessTx` returns nil.
  - Update the doc comment of `FinishPlanningSuccessTx`: get-or-create,
    the lock held through attachment, the checked savepoint, the shared
    attempt bound, and the lock order (account, running head, plan).
    Prune locks only closed heads and orphan plans, so planning never
    waits on prune's head locks.
  - Update the modified existing tests (Files).
- [ ] **Step 4: Run** the Step 2 commands, then
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/... ./cmd/optimus/...`,
  `go test ./internal/modules/assets/sync/runs -run TestPlanColumnsOnlyThroughFragment`
  and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): deduplicated plan write in the pin transaction`
- **If not triggered:** this task is dropped. `FinishPlanningSuccessTx`
  keeps writing `planned_units`.

### Task 6: Prune sweep and the reuse-race gate (triggered)

**Files:**
- Modify: `internal/modules/assets/sync/runs/repo.go` (`Prune`, its doc
  comment).
- Modify: `internal/modules/assets/sync/runs/plan.go` (`planSweepSQL`,
  `sweepPlansTx`).
- Create: `internal/modules/assets/sync/runs/plan_prune_dbtest_test.go`.

**Interfaces:**
- Consumes: `planStage`, `FinishPlanningSuccessTx` (Task 5);
  `pruneBatchDeleted` (existing; the new branch name is `"plans"`).
- Produces: `Prune` keeps its signature `Prune(ctx, retentionDays int)
  (int64, error)` and its count (roots plus legacy rows; ruling 6). The
  sweep:

  ```sql
  -- planSweepSQL
  WITH dead AS (
    SELECT p.id FROM assets_sync_plans p
    WHERE NOT EXISTS (SELECT 1 FROM assets_sync_runs h WHERE h.plan_id = p.id)
    ORDER BY p.id LIMIT ? FOR UPDATE OF p SKIP LOCKED)
  DELETE FROM assets_sync_plans d USING dead WHERE d.id = dead.id
  ```

  ```go
  // sweepPlansTx runs one batch in tx: SET LOCAL lock_timeout = '2s';
  // checked SAVEPOINT plan_sweep; planSweepSQL. On 23503 or 55P03 it runs
  // a checked ROLLBACK TO SAVEPOINT plan_sweep and returns skipped=true;
  // a failed rollback or any other error is returned.
  func sweepPlansTx(tx *gorm.DB) (deleted int64, skipped bool, err error)
  ```

  Prune loops `sweepPlansTx`, one transaction per batch, until a batch
  deletes 0 rows, is skipped, or errors. It returns the error after
  committing nothing more.

- [ ] **Step 1: Write the failing tests.**
  - `TestPruneSweepsUnreferencedPlans`:
    - old closed rounds of account A, all on plan X, each with a newer
      non-skipped successor head on plan Y;
    - after `Prune(91)`, the old heads are gone, X is deleted, and Y
      survives;
    - a plan never referenced (inserted directly) is deleted by the same
      call;
    - `pruneBatchDeleted` reports `"plans"` with the exact counts;
    - the return value excludes plans;
    - `Prune(0)` touches nothing.
  - `TestPruneKeepsSharedPlan` (Review Focus 2):
    1. accounts A and B share X, and only A's rounds are prunable;
    2. after `Prune`, X exists and B's head still resolves its detail;
    3. age B's rounds and give B newer non-skipped heads on plan Z;
    4. the next `Prune` deletes X and keeps Z.
  - `TestPruneSweepSkipsLockedPlan`: session L holds `FOR KEY SHARE` on an
    unreferenced plan U.
    - `Prune` returns in < 2 s, with U present;
    - after L commits, the next `Prune` deletes U.
  - `TestPruneSweepErrors`. A test trigger `BEFORE DELETE ON
    assets_sync_plans` raises `USING ERRCODE = '<code>'` for marked plan
    IDs. Prunable rounds in the same call are deleted by the earlier
    branches first. Subtests:
    - `23503` and `55P03`: Prune returns nil, the round roots it deleted
      stay committed (count returned), the marked batch is intact, and
      the unmarked plans of later batches are untouched (the sweep ended).
      After the trigger is dropped, the next `Prune` deletes them all;
    - `22012` (unrelated): Prune returns an error, and the earlier
      committed root deletions stay;
    - `rollback_fails`: the seam `planSweepStage` (nil in production,
      called before the `DELETE` with the batch transaction) runs
      `RELEASE SAVEPOINT plan_sweep`. Prune returns the rollback error and
      runs no further batch.
  - `TestPlanReusePruneRace`, the spec's reuse-race gate. It uses two
    database sessions with barrier channels driven by `planStage`, bounded
    as in Conventions. It starts from an unreferenced plan X (its heads
    already pruned), and the planner P's head is eligible unless a subtest
    says otherwise.
    - **`prune_after_conflict`:**
      1. P blocks at `after_conflict`;
      2. `Prune` runs to completion and commits (X deleted);
      3. release P.

      Assert:
      - P's head references a **new** plan row with exactly the
        canonical units;
      - X is absent;
      - `SELECT count(*) FROM assets_sync_runs r WHERE r.plan_id IS NOT
        NULL AND NOT EXISTS (SELECT 1 FROM assets_sync_plans p WHERE p.id
        = r.plan_id)` is 0;
      - the pin marker committed;
      - exactly 2 attempts were used.

      Then the shared **eventual-cleanup** step (both orderings):
      1. close P's round and age it beyond retention;
      2. add a newer non-skipped successor head for the account on a
         different plan S;
      3. `Prune` again.

      Assert that P's head and the **replacement plan ID** are gone, and
      that the successor head and S survive.
    - **`reuse_locks_first`:**
      1. P blocks at `after_lock` (holding `FOR KEY SHARE` on X);
      2. `Prune` returns with X present (skipped, no wait beyond 2 s);
      3. release P, and P commits.

      Assert that P's head references **exactly X** (ID and units), and
      that the dangling-reference count is 0. A further `Prune` keeps X.

      Then run the same eventual-cleanup step. Assert that P's head and X
      are gone, and that the successor head and S survive.
    - **`expired_after_conflict`** and **`expired_after_lock`:** as the two
      orderings above. At the barrier, the seam itself expires P's head on
      **P's own transaction** (`UPDATE assets_sync_runs SET expires_at =
      clock_timestamp() - interval '1 second' WHERE id = <head>`). That
      edit rolls back with P, and nothing waits on P's head lock. Assert:
      - P returns `ErrRunInterrupted`;
      - after P's rollback, the head is `running` with its original
        `expires_at` and no `plan_id`;
      - the original pin marker survives;
      - no plan row committed by P exists;
      - the dangling-reference count is 0.

      In `expired_after_lock`, X is still unreferenced, and the next
      `Prune` deletes it. In `expired_after_conflict`, the concurrent
      `Prune` already deleted X, and P's new row rolled back, so no plan
      remains.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestPrune|TestPlanReusePruneRace'
  ```

- [ ] **Step 3: Implement** the `plans` branch, `sweepPlansTx` and the
  `planSweepStage` seam. Update the `Prune` doc comment to cover:
  - the third branch, `SKIP LOCKED`, and the checked savepoint;
  - a sweep that is never derived from the deleted heads;
  - why planning and prune cannot deadlock.
- [ ] **Step 4: Run** `TestPlanReusePruneRace` with `-count=10`, then the
  Step 2 command and the per-task gate. Expected: PASS every time, with no
  barrier timeout.
- [ ] **Step 5: Commit** `feat(assets): prune sweeps unreferenced round plans`
- **If not triggered:** this task is dropped, and Prune is unchanged.

### Task 7: 00030 migration timing (CHECK swap and backfill)

**Files:**
- Create: `tests/perf/migration_perf_dbtest_test.go`.

**Interfaces:**
- Consumes:
  - `armDB(t, base, label, version)` (`refs_publish_perf_dbtest_test.go`);
  - `insertRounds(t, gdb, model20, ids)` and `expectRounds` (Task 1);
  - `seedHistory(t, gdb)` (`history_perf_dbtest_test.go`: 1,125,000
    `sync` churn rows plus 1,000 `scope_change` cascade exits on 20
    accounts);
  - `report`, `mib`, `ms`.

- [ ] **Step 1: Write `TestPerfMigration00030`.**
  1. Create `armDB(…, "m30", 29)`.
  2. Seed the history model, then the 1B rounds model (`model20`, inline)
     on the history model's 20 account IDs.
  3. Assert the populations before migrating:
     - 1,126,000 change rows, split by `source` into 1,125,000 `sync` and
       1,000 `scope_change`;
     - the rounds population equals `expectRounds` (heads, planned,
       failed, open, children), with exactly one distinct plan.

     Record these counts and the checksum
     `sum(hashtext(row_to_json(r)::text))` over runs without plan
     columns.
  4. Run `VACUUM ANALYZE` and `CHECKPOINT`.
  5. **CHECK swap alone:** time the four Task 2 `ALTER` statements (a test
     constant identical to the migration text) in one transaction, then
     roll back.
  6. **Whole transaction:** time `goose.UpTo(sqlDB, migrationsDir, 30)`.
  7. Assert the post-state:
     - version 30, with the change and run counts and the checksum
       unchanged;
     - triggered: `assets_sync_plans` holds exactly the recorded distinct
       plans, every formerly planned head has `plan_id`, and none keeps
       `planned_units`;
     - not triggered: plan columns as before.

  Report the raw durations of the CHECK swap and of the whole
  transaction, the estimated incremental duration (whole minus swap,
  labelled as an estimate, ruling 11), the row counts, and the 10 s
  threshold against the whole transaction as `within` or `OVER (sets the
  published maintenance window)`. The test never fails on duration.
- [ ] **Step 2: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-migration go test -tags dbtest -count=1 -timeout 2h ./tests/perf -run TestPerfMigration00030 -v
  ```

  Expected: PASS, with both raw durations recorded for Task 9.
- [ ] **Step 3: Commit** `test(assets): 00030 migration timing`
- **If not triggered:** the same test still records the whole transaction,
  the rolled-back CHECK-only time and head 30. It makes no plan
  assertions.

### Task 8: Admission, closure, reaper and prune costs with plan IDs (triggered)

**Files:**
- Modify:
  - `tests/perf/rounds_perf_dbtest_test.go`;
  - `tests/perf/health_index_dbtest_test.go`: its `writePath` calls at
    lines 129–130 switch to `writePathTwoUnit`. The 084bbba two-unit body
    (with the fenced empty database publish) is kept verbatim under that
    name, so the health-index decision workload does not change;
  - `tests/perf/publish_perf_dbtest_test.go` (the `publishEnv.admit`
    mode);
  - `tests/perf/refs_publish_perf_dbtest_test.go` (arms at heads 28/29 use
    the pinned admission).
- Create: `tests/perf/pinned_admission.go` (`//go:build dbtest`).

**Interfaces:**
- Consumes:
  - `roundModel.Layout = "plan_id"`: `insertRounds` first inserts one plan
    per distinct account plan (hash via `runs.PlanHash`), then the heads
    with `plan_id`. The storage-independent `planned` flag drives
    everything else (Task 1);
  - `FinishPlanningSuccessTx` (Task 5);
  - `Prune` (Task 6).
- Produces (test-only):

  ```go
  var model25PlanID = roundModel{Types: model25.Types, Layout: "plan_id"}
  // writePathTwoUnit is the 084bbba writePath, unchanged (health index and
  // the 1B-comparable two-unit row).
  func writePathTwoUnit(t *testing.T, gdb *gorm.DB, acc models.CloudAccount, n int) writeTimings
  // writePathModel opens rounds with m's full plan (20 or 25 units). Per
  // iteration it times planning insert, plan attach, one child insert, its
  // settlement, the fenced empty publish of the region's database unit
  // (as in 084bbba, so Publish stays populated), and closure. The other
  // units are admitted and settled outside the timer, edge children
  // included.
  func writePathModel(t *testing.T, gdb *gorm.DB, m roundModel, acc models.CloudAccount, n int) writeTimings
  // writeTimings gains PlanAttach.
  PlanAttach [2]time.Duration
  // inlinePlanningSuccessTx replicates the 084bbba FinishPlanningSuccessTx
  // (head FOR UPDATE, status check, guarded UPDATE with the expiry
  // predicate, planned_units) for the inline arm at head 30.
  func inlinePlanningSuccessTx(tx *gorm.DB, headID uint64, planned []string) error
  // pinnedAdmit opens a head and admits one unit with SQL valid at heads
  // 28–29 (InsertPlanning; the 084bbba plan UPDATE; the 084bbba InsertUnit
  // statement with the attempt sequence, the head's expiry and the unit
  // identity), returning the same Admitted values as assetstest.Env.Admit.
  func pinnedAdmit(t *testing.T, gdb *gorm.DB, acc models.CloudAccount, u unitspec.Unit, trigger string) assetstest.Admitted
  // publishEnv.admitMode: "production" (default, assetstest.Env.Admit) or
  // "pinned" (pinnedAdmit); the refs arms set "pinned".
  ```

  Production code gains no schema-version detection.

- [ ] **Step 1: Keep historical arms working.**
  - `TestRefsPublishPerf`'s head-28 control and head-29 production arms
    set `admitMode = "pinned"`. Timing, tokens, expiry, unit identity and
    settlement IDs are unchanged and stay outside the timer.
  - Smoke: `OPTIMUS_PERF=1 OPTIMUS_PERF_ITERATIONS=1 go test -tags dbtest
    -count=1 ./tests/perf -run 'TestRefsPublishPerf|TestPerfHealthIndex'
    -v`. Expected: PASS on each old arm (one sample).
- [ ] **Step 2: Parameterise the cost tests** over `model25` (inline,
  comparable arm) and `model25PlanID` (gated). Run `model20` too, as the
  1B-comparable arm.
  - **Write path** (`writePathModel`): both arms use a real 25-unit plan,
    and `model20` reports `writePathTwoUnit` as the 1B-comparable row.
    - Each iteration admits all 25 units; it settles the 23 units other
      than the database unit and the timed one (including the five
      `network_edge` children) before the timed closure, and the database
      unit is settled only by the timed publish, then
      requires `OutcomeApplied` and verifies the stored finals against the
      settled children.
    - Plan attach is timed as `FinishPlanningSuccessTx` (plan-ID arm)
      against `inlinePlanningSuccessTx` (inline arm), each including the
      head lock, status check and expiry guard, inside its own
      transaction.
  - **Rounds reads:** `assertRoundsReads` (Task 1) on `model25PlanID`,
    with the same `roundExpect`. The filtered totals do not depend on the
    storage layout, so they equal the `model25` values: 172,800, 20, 79,031
    and 9 for account IDs 1–20, and the fixture's real IDs in general.
  - **Storage:** `model25PlanID` reports the plan table size and the
    `idx_assets_sync_runs_plan` size beside the inline `planned_units`
    sum.
  - **Reaper:** `reopenHeads` and the prune staging copy `plan_id`. The
    pass 2 select plan must use `idx_assets_sync_runs_open_heads`; the test
    fails if the `EXPLAIN` text lacks it.
  - **Prune with real orphan plans (plan-ID arm).** One consistent
    fixture state, with every count observed by SQL outside timing.
    Package `perf` cannot see `pruneBatchDeleted`; callback assertions stay
    in the `runs` dbtests.
    1. **Select** the 500 oldest prunable roots among **successful planned**
       heads only (`status = 'success' AND plan_id IS NOT NULL AND
       closed_at IS NOT NULL`), so failed-planning heads keep no plan.
    2. **Exclusive plans:** create 50 plans `E1…E50`. Each is the base
       25-element plan with one existing element's **fourth field**
       (region) varied, for example `…/us-east-1/us-east-1` →
       `…/us-east-1/us-east-1~e<k>` (intentional fixture markers, not valid
       `unitspec` elements: these pruned heads are never read through `Round`
       or admission, and `CanonicalPlan`/`PlanHash` do not check element
       shape). Identities (fields 1–3) and therefore
       the 25 identities and stored finals are unchanged. Repoint root `i`
       to `E(i mod 50 + 1)`. Assert that no other head references any `E`.
    3. **Age and stage:** age the roots and children as today, then stage
       `perf_plan_stage` (the 50 plans) and `perf_prune_stage` (roots and
       children).
    4. **Each timed iteration:**
       - before (untimed): SQL asserts that all 50 `E` IDs and all 500
         roots exist;
       - timed: `Prune(91)`, which must return 500;
       - after (untimed): SQL asserts that none of the 50 `E` IDs exist,
         and that the base plan exists and is still referenced;
       - restore (untimed): plans from `perf_plan_stage` first, then roots
         and children from `perf_prune_stage`.
    5. **Standalone rounds-branch batch** (the 1B lock-hold measurement): it
       commits the deletion of the 500 roots and leaves the 50 `E` plans
       orphaned. Next, untimed:
       - `DELETE` the 50 `E` plans by ID and verify that 0 remain;
       - run the empty probes (each returns 0, and the plan count is
         unchanged by every probe);
       - restore plans, then roots and children;
       - verify the 50 `E` IDs and 500 roots exist before the staging
         tables are dropped.
    6. **Sweep samples:** independent of the prune fixture.
       - Each of 30 samples inserts 500 fresh unreferenced plans
         (`route/global/global/o<sample>-<k>`, distinct hashes) untimed.
       - It then times the Task 6 statement text in its own transaction
         with `SET LOCAL lock_timeout` and the savepoint.
       - It asserts `RowsAffected = 500` and zero remaining orphans.
       - One rolled-back `EXPLAIN (ANALYZE, BUFFERS)` on a seeded batch
         runs outside timing.
    7. The plans branch and the sweep are reported `N/A` for the inline
       and `model20` arms.
- [ ] **Step 3: Gates** (ruling 10).
  - Enforced on `model25PlanID` with `writeBudgetEnforced`: p50 < 1 ms for
    planning insert, child insert and settlement; rounds reads p95 ≤
    100 ms.
  - Reported as `plan_id p50/p95 vs inline p50/p95 (vs 1B recorded where
    comparable)`: closure, plan attach, reaper probe and pass 2, prune
    call, the plans branch batch and the sweep.
- [ ] **Step 4: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-costs go test -tags dbtest -count=1 -timeout 4h ./tests/perf -run 'TestPerfRoundsStorage|TestPerfFenceAdmissionSettlement|TestPerfReapAndPrune' -v
  ```

  Expected: PASS within the enforced gates.
  - A miss means tuning the fragment or the statement shape, never a new
    migration or a relaxed budget.
  - The cause of every plan-ID p95 above the inline arm is recorded in
    Task 9.
- [ ] **Step 5: Commit** `test(assets): plan-ID admission, closure, reaper and prune costs`
- **If not triggered:** this task is dropped. The 1B inline numbers stand,
  and Task 1's `model25` reads (with `assertRoundsReads`) are the only new
  rounds evidence. Task 1 has already updated the `insertRounds` callers.
  `writePath` stays the 084bbba body and its callers are unchanged.

### Task 9: Docs and final gates

**Files:**
- Modify:
  - `docs/architecture/inventory.md`;
  - `docs/operations/recovery.md` (the upgrade section);
  - `docs/testing/inventory.md`;
  - `AGENTS.md` (Status, Commands).
- **Do not delete** the spec. It stays until PR 8 merges, and this plan is
  deleted only when the operator folds its PR.

- [ ] **Step 1: Architecture** (`inventory.md`).
  - Synchronization, "Rounds, fencing and expiry": state the two shared
    value lists of 00030. When triggered, also describe:
    - plan storage (table, hash encoding, immutability, `RESTRICT`, the
      plan index);
    - the effective plan and its single fragment, with the list of users;
    - mutual exclusion with inline heads;
    - admission evaluated on the locked head, with the stale re-run (the
      ruling 3 spec clarification);
    - get-or-create under `FOR KEY SHARE` with the checked savepoint and
      three shared attempts;
    - the `plans` prune branch;
    - the backfill of open heads.
  - "Reaper and retention": the third prune branch (triggered).
  - "Phase 2 PR 4 measurements", complete:
    - the Task 1 decision (already present);
    - Task 7: both raw times, the labelled estimate, and the
      maintenance-window statement when over 10 s;
    - Task 8 (triggered): cost tables against inline and 1B, with
      explanations, and the plan table and index sizes.
  - Replace the 1B sentence "`planned_units` stays; no deduplicated plan
    table" with a pointer to the PR 4 decision.
  - Decisions: rulings 3–7, 10 and 11 as implemented. If not triggered,
    only 7 and 11.
- [ ] **Step 2: Upgrade** (`recovery.md`).
  - Upgrading to head 30 is a drained-writer upgrade: stop every `optimus`
    process, run `migrate`, then start the **complete** new binary.
  - State the measured window from Task 7.
  - There is no user-visible change and no IAM change.
  - Down is refused with `populated edge schema: restore from backup` once
    any edge run, unit, effective-plan element or edge-family change row
    exists. The rollback for a populated system is the pre-upgrade backup.
  - Per `docs/development/releases.md`, the next release-preparation PR
    copies this into its `docs/releases/vX.Y.Z.md`. No published release
    document is edited here.
- [ ] **Step 3: Manual checklist** (`testing/inventory.md`). Add a "Schema
  00030" section, each item with its expected outcome:
  - a drained upgrade on a copy of a populated database, where the rounds
    list and one round detail are identical before and after;
  - an open round at upgrade time closes after restart;
  - `migrate down` on a database without edge data succeeds and
    re-upgrades;
  - triggered only: Sync now and the next cron round reuse one plan.

  Record these separately from CI evidence.
- [ ] **Step 4: AGENTS.md.**
  - The schema head becomes `00030_prepare_edge_rounds.sql`; the next
    migration is 00031.
  - The unreleased migrations become 00024–00030 ("…, asset relation
    references, edge-round preparation").
  - The `make migrate-new` line: the next migration is 00031.
- [ ] **Step 5: Final gates.** All must pass:
  - `make swag && make swagger-diff`, with no diff;
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, the **full
    `make test-int`** (once, before the final review), and
    `make test-release` (42 / 41 triggered or 41 / 40, head 30);
  - `go vet -tags dbtest ./...`;
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run test`,
    unchanged and green;
  - the scope gate.

  Before committing, `git status --porcelain` lists only the four docs.
- [ ] **Step 6: Commit** `docs(assets): phase 2 PR 4 plan storage and shared CHECKs`.
  Afterwards `git status --porcelain` is empty.
- [ ] **Out of plan scope:**
  - Release handoff: the drained-writer instruction and the measured
    window go into the next release's notes through `recovery.md`.
  - The CI `Database tests` step on the PR is the merge gate.
  - Dev acceptance with the Step 3 checklist is recorded separately.
  - No provider registration, edge table or policy family; those are PR 5–7.

## Self-review

- **Spec coverage:**
  - decision first, with both variants, the threshold, the isolated
    widened fixture and the 25-identity assertion → Task 1;
  - CHECK widening, which always ships → Task 2;
  - storage, FK, CHECK and index replacement, backfill (atomic), Down
    refusal and re-inline → Task 3;
  - the effective plan in admission (after the lock), closure, finals,
    unplanned detection, expiry, the reaper and the reads → Task 4;
    pruning → Task 6; the Down checks → Task 3;
  - the R3-1 write protocol → Task 5;
  - prune with the revisitable sweep → Task 6;
  - the tests: mixed heads and the inline regression (Task 4), the
    in-flight upgrade (Task 4), rollback (Task 5), final-reference cleanup
    and the reuse-race gate in both orderings, with expiry (Task 6), the
    hash-collision guard (Task 5);
  - "real child writes after widening" → Task 2
    `TestEdgeChildAdmissionAtHead30`;
  - CHECK-swap and backfill timing → Task 7;
  - costs against 1B → Task 8;
  - head-30 release checks → Tasks 2 and 3;
  - docs → Task 9.
- **Branch hygiene:** each triggered-only task ends with "If not triggered",
  naming what is dropped. Tasks 2, 7 and 9 name their non-triggered
  outputs. Numbering and the migration file name never change. The Task 3
  deployment note keeps Tasks 3–6 together.
- **Names:**
  - `effectivePlanSQL`, `hasPlanSQL`, `planColumnsSQL`, `stalePlanSQL`,
    `inlinePlanSetSQL` and `insertUnitAttempt` (Task 4);
  - `CanonicalPlan` and `PlanHash` (Task 3);
  - `getOrCreatePlanTx`, `attachPlanTx`, `planStage`, `planAttempts`,
    `ErrPlanHashMismatch` and `ErrPlanUnavailable` (Task 5);
  - `planSweepSQL`, `sweepPlansTx` and `planSweepStage` (Task 6);
  - `roundModel`, `model20`, `model25`, `expectRounds`,
    `assertRoundsReads` (Task 1);
  - `model25PlanID`, `writePathTwoUnit`, `writePathModel`, `pinnedAdmit`
    and `inlinePlanningSuccessTx` (Task 8).

  Every later task uses these names unchanged.

## Review resolutions

Codex review `tmp/specs/codex-p2-pr4-plan-review.md` (r1, against
`715c12a`). Every finding is adopted. The ruling adjustments in its table
are applied.

| Finding | Resolution (plan location) |
|---|---|
| I1 | Task 6 `TestPlanReusePruneRace`: the expired variants expire P's head on P's own transaction at the seam, so nothing waits on P's head lock and the edit rolls back with P. Both orderings assert exact ID and units, zero dangling references, the original pin and head surviving, and last-reference cleanup after a newer non-skipped successor. The Conventions add bounded, PID-identified barriers with a joined worker and a pin marker scoped to the test account. |
| I2 | Global Constraints "Get-or-create" and Task 5: checked `Exec` for `SAVEPOINT`/`ROLLBACK TO` (the driver helpers discard errors, verified at `postgres.go:284–292`), one shared three-attempt bound, and fresh results per attempt. `TestPlanAttachForeignKeySavepoint` starts from an unreferenced plan; `TestPlanAttemptsBounded` adds a mixed variant; `TestPlanRollbackFailureStops`. Task 6 `sweepPlansTx` and `TestPruneSweepErrors` (trigger-forced `23503`, `55P03`, an unrelated `22012`, a failed rollback). |
| I3 | Task 4 `InsertUnit`: the nullable `admitRow`, a coalesced stale flag, success only with a non-NULL ID, expiry bound to `e`, and the whole locking statement re-run once. `TestInsertUnitAdmissionRetry` covers concurrent attach, closure or expiry between attempts, repeated stale, missing head, unplanned and duplicate, with exact child counts and a PID-identified barrier. |
| I4 | Task 4 Files and Step 3: `interruptSetSQL` and `openHead` become `var`s with `finalZeroSQL`; the inline writer SET (`inlinePlanSetSQL`, removed in Task 5) and the stale predicate live in `plan.go`; the scan allows only `plan.go` literals and the exact `TableName` return, and it stays on at every boundary. |
| I5 | Task 5 Files lists every existing test that follows the production writer (verified) and how each changes: stage-aware failpoints, ID plus resolved-unit assertions, an atomic inline switch or repointing to a distinct plan, and the attachment trigger. Inline-constructed tests are listed as preserved. `TestRoundPlanHashMismatch` runs through the engine. |
| I6 | Global Constraints "Schema and release arithmetic": the `embed_test.go` names list, all three multicloud version checks (focused pattern `TestMulticloud\|TestFreshBaseline…`), the `test_release.py` table stub in Task 3, and `TestSyncRunModelWritesNulls` moved to head 30 with the historical tests left pinned. |
| I7 | Task 1 updates the `overview` `insertRounds` caller, and Task 8 the `health_index` `writePath` callers. Fixtures are keyed by `roundModel.key()`, and helpers take models with `TestX(t)` entry points. Task 8 `pinnedAdmit` and `publishEnv.admitMode` keep the head-28/29 refs arms on head-valid SQL, with a one-sample smoke and no version detection in production. |
| I8 | Task 3 `TestMigration00030Atomic` (a reserved final index name forces a late Up failure), deterministic P1–P3 backfill plans, isolated Down conditions with legacy-only plans, and plan snapshots in the refusal. Task 4 `TestEffectivePlanParity` maps operations to eligible shapes with fresh fixtures and explicit expectations, plus the settled/deferred pair. Review Focus 1 and `TestEffectivePlanInFlightUpgrade` give the exact 5/2/2/1 outcome after pass 1 and pass 2. |
| I9 | Task 7: 1,126,000 change rows split by `source`; recorded and verified head, child, planned, open and distinct-plan counts and a row checksum; both raw times published, the difference labelled an estimate, and the whole transaction used for the window (ruling 11). |
| I10 | Task 1: a storage-independent `planned` flag, `expectRounds` as an independent oracle, 25 identities, 25 children per completed head, open population and plan-free failed heads. Task 8: full 25-unit plans with the untimed units settled and `OutcomeApplied` with verified finals, attach compared with a replica of the prior guarded inline transaction, and rounds reads under the spec scopes with the conditional denial and a positive control. |
| I11 | Task 8 "Prune with real orphan plans": 50 exclusive plans on the staged roots, restored plans-first each iteration, an exact deletion count, the shared plan surviving, 30 independent sweep timings with a separate rolled-back `EXPLAIN`, and `N/A` for the inline and historical arms. |
| M1 | Task 1 Step 2: B per planned head, 172,800 planned heads in B, B ≥ A, and A restored after rollback; the decision taken from measured decimal bytes (ruling 1). |
| M2 | Ruling 4 and the Task 3 SQL: explicit `convert_to(…, 'UTF8')` and `octet_length(convert_to(…))`, with ordinality preserved. Task 5 `TestPlanLargeArray` uses deterministic, incompressible elements, and the forged same-hash cases run in isolated worlds. |
| M3 | Task 1 Step 5, the "If not triggered" lines (Task 8, the plan reuse checklist item, the plan index and the storage rulings dropped; whole and CHECK-only timing and head 30 at 41/40 kept), and the Task 3 deployment note (Tasks 3–6 together; restart only the complete binary). |
| M4 | Ruling 9 and Task 5 `TestPlanRowsImmutable`: a non-empty expected `{id, units, xmin}` set must survive exactly; the literal scan is labelled a maintenance check. |
| Ruling 2 | Recorded as an explicit spec clarification (ruling 3), implemented per I3. |
| Ruling 7 | Ruling 10: enforced plain-run planning, admission and settlement p50 < 1 ms and rounds p95 ≤ 100 ms; the rest reported against comparable arms (inline 25-unit, `model20`/1B); the earlier 20 % rule removed. |

### Round 2

Codex re-review `tmp/specs/codex-p2-pr4-plan-rereview.md` (against
`f6b5c33`). I2–I9 and M1–M4 were marked resolved. The rows below resolve
the partial and new findings.

| Finding | Resolution (plan location) |
|---|---|
| I1 (partial) | Task 6 `TestPlanReusePruneRace`: a shared eventual-cleanup step for both orderings (close and age P's round, a newer non-skipped successor on plan S, prune). It asserts removal of the replacement ID (`prune_after_conflict`) or X (`reuse_locks_first`), with the successor and S surviving. |
| I10 / R2-1 | Task 1: `roundExpect` carries the filtered totals (`All`, `Latest`, `Partial`, `LatestComplete`), the latest buckets, `Progress` and the per-account latest states, all computed from the actual IDs, stride and unit outcomes. Latest picks one head per account before the state filter (verified at `runs/rounds.go:138–155`). `TestExpectRounds` pins the reviewer's table for IDs 1–20. `assertRoundsReads` asserts total and `min(20, total)` occupancy per read, the summary buckets and progress separately, a positive control on an account whose latest head is complete (8,640 / 1 / 1), and the conditional denial. It runs in Task 1 and is reused in Task 8, so the checks apply even when Task 8 is skipped. |
| I11 / R2-2 | Task 8 "Prune with real orphan plans": SQL-observed counts only (`pruneBatchDeleted` stays in the `runs` dbtests); roots limited to successful planned heads; 50 exclusive plans that vary an existing element's fourth field, keeping 25 identities and the finals; a per-iteration pre-check, a post-check and a plans-first restore; an explicit cleanup and restore around the standalone batch and the empty probes; independently seeded 500-orphan sweep samples asserting 500 deletions. |
| Minor: barriers | Conventions: distinct session PIDs, bounded channels and a joined worker everywhere; `pg_blocking_pids` only for the Task 4 admission lock waits; no database blocker in the Task 6 races. |
| Minor: historical workload | Task 8: `writePathTwoUnit` keeps the 084bbba two-unit body with its fenced publish for the health index (`tests/perf/health_index_dbtest_test.go:129–132`) and the 1B-comparable row; `writePathModel` keeps a real publish sample, so no zero-value field is reported. |
| Minor: skip wording | Task 1 Step 4: the opt-in measurements SKIP; `TestDecideOverviewVariant` and `TestExpectRounds` PASS. |
| I8 note | Task 4 `TestEffectivePlanInFlightUpgrade`: both successful children have `items_seen > 0`. |
