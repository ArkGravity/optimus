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

- **Decision first.** Task 1 parameterises `TestPerfRoundsStorage` to the
  25-unit model and measures `sum(pg_column_size(planned_units))` against
  the decimal threshold **200,000,000 bytes**. The result picks the branch:
  - **not triggered**: Tasks 1, 2, 7 and 9 only, and 00030 carries only the
    CHECKs;
  - **triggered** (the spec's estimate): every task.
- **Storage (triggered).** `assets_sync_plans(id, plan_hash UNIQUE, units)`
  holds immutable plans. A planning head references one through
  `assets_sync_runs.plan_id` (FK `ON DELETE RESTRICT`). `planned_units` and
  `plan_id` are mutually exclusive. The 00030 backfill converts every
  existing head.
- **Effective plan.** `COALESCE(p.units, h.planned_units)`, rendered by one
  repository fragment in `sync/runs/plan.go`. Admission, closure, final
  counts, unplanned-run detection, expiry, the reaper, the rounds, summary
  and detail reads, and pruning use it. The 00030 Down checks repeat the
  same expression in SQL. Inline heads stay valid.
- **Writer.** Inside the existing pin transaction
  (`sync/scoped_engine.go`), `FinishPlanningSuccessTx` canonicalizes the
  plan, hashes it, and get-or-creates the plan row. It works under a
  planner savepoint, with `FOR KEY SHARE` and a bounded retry, then
  attaches `plan_id` under the unchanged head-status and expiry guard.
- **Prune.** After the rounds and legacy branches, a third branch sweeps
  unreferenced plans in bounded batches, each under a savepoint.

**Tech Stack:** Go 1.25, GORM, pgx, PostgreSQL 17, Goose v3.22.1,
dockertest on Colima, the opt-in `tests/perf` harness.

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
   - The decision is taken against variant B, and it triggers only when B
     is **strictly greater** than 200,000,000 B ("exceeds", §Resolved
     decisions).
   - B is measured on the isolated fixture by temporarily giving the
     failed-planning heads the same plan (an `UPDATE`, reverted at once).
     That is the spec's "plan-only size probe" for the extra heads.
   - The 20-unit layout is re-measured in the same run as the 1B
     reference.
2. **The fifth unit type of the 25-unit model is `network_edge`** (one per
   region; D2). The pre-00030 run CHECK rejects it. The fixture database
   therefore widens `ck_assets_sync_run_resource_type` itself, only when
   the installed definition lacks `network_edge`. No provider or `unitspec`
   registration moves into PR 4.
3. **The admission lock stays `FOR SHARE`.** The spec text says "after the
   head's `FOR UPDATE` lock". Its requirement is ordering: membership must
   be evaluated against the head row as it stands after the lock wait.
   `InsertUnit` keeps the 1B `FOR SHARE` lock, which conflicts with
   closure's `FOR UPDATE` and with the attach `UPDATE`, so concurrent
   admissions of one head do not serialize. It keeps one statement, as 1B
   did.
   - Under `READ COMMITTED`, a statement that waited on the lock sees the
     head's new `plan_id` but not a plan row inserted by the same
     transaction. The statement therefore also returns `stale_plan`
     (`plan_id IS NOT NULL` and the effective plan is `NULL`).
   - A stale result is re-run once in a fresh statement. Its snapshot
     includes the committed plan, and FK `RESTRICT` plus immutability keep
     the plan in place.
   - A second stale result is an internal error.
4. **The plan hash is defined in both Go and SQL.** `plan_hash` is SHA-256
   over the elements in canonical order. Each element is encoded as its
   UTF-8 byte length in decimal, `:`, then its bytes, with no separator
   between elements. `runs.PlanHash` and the 00030 backfill expression
   compute the same bytes. Canonical order is Go byte order
   (`slices.Sort`, the order `unitspec.SortedElements` already writes). SQL
   never re-sorts: the backfill hashes stored arrays as written.
5. **A plan-ID index.**
   - `idx_assets_sync_runs_plan ON assets_sync_runs(plan_id) WHERE plan_id
     IS NOT NULL` is added. Without it, every `RESTRICT` check and every
     sweep probe scans about 3.5 M runs.
   - The spec's "index replacement" is the open-head index. This one is
     additional, and it is measured with the rest (Task 8).
6. **The plan sweep is Prune's third branch.** After the `rounds` and
   `legacy` branches, Prune runs a `plans` branch. Each batch runs in its
   own transaction with `lock_timeout = '2s'` and a savepoint, and selects
   candidates `FOR UPDATE SKIP LOCKED`, so plans a planner holds
   `FOR KEY SHARE` are skipped, never waited on.
   - A `23503` or `55P03` rolls back to the savepoint and ends this call's
     sweep. The next prune revisits the batch.
   - The deleted plans are not counted in Prune's return value, which
     stays roots plus legacy rows.
   - The 1B round batch transaction and its measured lock hold are
     unchanged.
7. **00030 Down also refuses on change rows of the new families.** The
   restored `ck_assets_changes_family` would reject such rows anyway; with
   this condition they get the documented message instead of a constraint
   error. The message is exactly `populated edge schema: restore from
   backup`.
8. **Hash mismatch.** A stored row whose `units` differ from the canonical
   array returns `runs.ErrPlanHashMismatch`. The plan is never reused.
   `persistenceError` maps the error to `10002` (`CodeDBError`), and the
   planning head fails with that code. The units are not logged.
9. **Immutability ("a dbtest asserts it").** Two checks:
   - a source-scan unit test: plan columns appear in Go string literals
     only in `sync/runs/plan.go`, and no literal updates
     `assets_sync_plans`;
   - a dbtest: every plan row's `xmin` is unchanged after reuse, closure,
     reaping and pruning of its heads. `FOR KEY SHARE` does not change
     `xmin`.
10. **Budgets enforced in Task 8.** Only the 1B budgets are enforced: write
    p50 < 1 ms (planning insert, child insert, settlement) and rounds reads
    p95 ≤ 100 ms.
    - Closure, plan attach, reaper and prune have no 1B budget. They are
      reported beside the same-run inline layout and the recorded 1B
      numbers.
    - A plan-ID p95 above the inline p95 by more than 20 % is explained in
      the architecture document. It is not a failure.
11. **00030 timing is one sample per arm.** A migration runs once per
    database, so the 30-sample method does not apply.
    - Task 7 times the whole Goose transaction once.
    - It also times the four CHECK-swap statements alone, in a rolled-back
      transaction on the same arm before Goose runs, and reports the
      backfill share as the difference.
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

The head moves from 29 to 30 in Task 2, in all of these:
`scripts/release/smoke.py`, `scripts/release/test_release.py`,
`cmd/optimus/migrate_test.go`, `migrations/embed_test.go` (30 files) and
`cmd/optimus/migrate_multicloud_acceptance_test.go`. Task 3 moves the table
counts to 42 / 41.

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
- **Effective plan** of head alias `h`:
  `COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = h.plan_id), h.planned_units)`.
  This is the spec's `COALESCE(p.units, h.planned_units)` written as a
  correlated primary-key lookup, so it fits every existing statement shape
  (`unnest`, `ANY`, `UPDATE … FROM`) without changing its `FROM` clause.
- **Has plan** of alias `h`: `(h.planned_units IS NOT NULL OR h.plan_id IS NOT NULL)`.
- **Get-or-create:** at most **3** attempts. `INSERT … ON CONFLICT
  (plan_hash) DO NOTHING RETURNING id`; on conflict, `SELECT id, units …
  WHERE plan_hash = $1 FOR KEY SHARE`; a missing row loops back. The lock
  is held through attachment.
- **Down message:** `populated edge schema: restore from backup`.

### Environment

1. Check that `colima status`, `docker info` and `kubectl cluster-info` all
   succeed.
2. `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
3. Before **every** direct Go command:
   `export TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache GOLANGCI_LINT_CACHE=$PWD/tmp/lint-cache`.

### Per-task gate

- `make test`;
- `go vet -tags dbtest ./...`;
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
- Fixture and CI evidence never substitutes for real-provider or operator
  acceptance; record them separately.

## Review Focus

1. **Upgrading with a round in flight.** An open head with two successful,
   one running and two pending children at head 29 is backfilled to a
   plan ID. After restart, a pending unit is still admitted if the head
   has not expired. The reaper then closes the head `expired` with final
   counts equal to the inline derivation.
   - Test: Task 4 `TestEffectivePlanInFlightUpgrade`.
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
   many zones can produce one. A 300-element plan is created, reused and
   verified by array equality. The UNIQUE index is on the hash, never on
   `units`: a btree on a TOASTed array over 2,704 bytes would fail.
   - Test: Task 5 `TestPlanLargeArray`.
5. **A stray child under a plan-ID head.** A child whose identity is not in
   the plan is listed in `unplanned_runs` and is not counted. Every other
   field of the detail is identical to the inline twin.
   - Test: Task 4 `TestEffectivePlanParity` (the `stray` shape).

---

### Task 1: Rounds-storage decision measurement

**Files:**
- Modify: `tests/perf/rounds_perf_dbtest_test.go`.
- Modify: `docs/architecture/inventory.md` ("Phase 2 PR 4 measurements",
  decision paragraph only).

**Interfaces:**
- Produces (test-only, package `perf`):

  ```go
  // roundModel parameterises the 1B rounds fixture.
  type roundModel struct {
      Types []string // resource types per region, in plan order
      Layout string  // "inline" | "plan_id" (plan_id only after Task 3)
  }
  func (m roundModel) units() int  // len(Types) * len(regions)
  func (m roundModel) stride() int // units() + 1: head-ID stride
  var model20 = roundModel{Types: resourceTypes, Layout: "inline"}
  var model25 = roundModel{Types: append(slices.Clone(resourceTypes), "network_edge"), Layout: "inline"}
  // roundsDB returns the shared fixture of model m, seeding it on first use;
  // fixtures are keyed by model and torn down in TestMain.
  func roundsDB(t *testing.T, m roundModel) (*gorm.DB, []models.CloudAccount)
  func plannedElements(m roundModel) []string
  func insertRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64)
  // widenRunCheckForProbe re-creates ck_assets_sync_run_resource_type with
  // the 00030 list on this fixture database only, when the installed
  // definition lacks 'network_edge'.
  func widenRunCheckForProbe(t *testing.T, gdb *gorm.DB)
  ```

  Existing callers (`TestPerfFenceAdmissionSettlement`,
  `TestPerfReapAndPrune`) pass `model20`.

- [ ] **Step 1: Parameterise the fixture.**
  - IDs: `(row_number - 1) * stride + 1`, with children at `h.id + 1 + u`
    for `u` in `0 … units-1`.
  - The stored final counts use `generate_series(0, units-1)` and
    `final_planned = units`.
  - The child generator unnests `m.Types`.
  - Keep every other rule (fail and interrupt moduli, empty rule, running
    head) as it is.
  - The self-check in `insertRounds` stays.
  - Add a second self-check. It returns 0 rows: every planned head has
    `cardinality(planned_units) = units`, and exactly `units` distinct
    identities `split_part(e,'/',1..3)`.
- [ ] **Step 2: Rewrite `TestPerfRoundsStorage` as the decision test.** The
  test stops calling `t.Errorf` on size.
  - For each of `model20` and `model25`, report rows, heads and children,
    heap, TOAST, index sizes and `sum(pg_column_size(planned_units))`.
    These are variant A.
  - On `model25` only, after the reads, measure variant B. In one
    transaction:
    1. `UPDATE assets_sync_runs SET planned_units = $plan WHERE
       resource_type = 'planning' AND planned_units IS NULL AND status =
       'failed'`;
    2. read the sum;
    3. roll back.

    Assert that the number of updated heads equals the fixture's
    failed-planning count, which is greater than zero.
  - Print bytes as decimal integers and MiB, B per planned head for each
    variant, and the decision line, exactly one of:
    - `decision: variant B <n> B > 200000000 B → assets_sync_plans (triggered)`;
    - `decision: variant B <n> B ≤ 200000000 B → planned_units stays (not triggered)`.
  - Run the five 1B rounds reads (budget p95 ≤ 100 ms) on both models.
    `model25` reads run after `widenRunCheckForProbe`.
- [ ] **Step 3: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-storage go test -tags dbtest -count=1 -timeout 3h ./tests/perf -run 'TestPerfRoundsStorage' -v
  ```

  Expected: PASS, with both models seeded, the 25-identity self-check at 0
  and both variants printed. The spec estimates A ≈ 198.0 MB and
  B ≈ 201.8 MB.
- [ ] **Step 4: Decision record.** Add a "Phase 2 PR 4 measurements"
  subsection to `docs/architecture/inventory.md` with:
  - the environment line;
  - both models' storage tables;
  - variants A and B in bytes;
  - the threshold and the decision.

  Also run `go test -tags dbtest -count=1 ./tests/perf -run
  'TestPerfFenceAdmissionSettlement|TestPerfReapAndPrune'` without
  `OPTIMUS_PERF`. Expected: SKIP, because the callers compile with
  `model20`.
- [ ] **Step 5: Branch.** Report the decision line to the controller, then
  take the branch it names:
  - **triggered**: execute Tasks 2–9;
  - **not triggered**: execute Tasks 2, 7 and 9, and skip Tasks 3, 4, 5, 6
    and 8. Under "If not triggered" each of those tasks lists what is
    dropped and what replaces it.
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
  - `migrations/embed_test.go`: `require.Len(t, collected, 30)`.
  - New `TestMigration00030Checks` (raw Postgres, from head 29):
    - after `up` to 30, these succeed: a `network_edge` child and a
      `route` child under a planning head, and `assets_changes` rows with
      family `eip`, `nat_gateway` and `route_table`;
    - `resource_type = 'bogus'` and `family = 'bogus'` fail with
      `23514`.
  - New `TestMigration00030DownRefused`, one subtest per condition. Each
    starts from a fresh head-30 database. Conditions:
    1. a successful round with a `network_edge` child;
    2. a round whose `network_edge` child failed;
    3. an open head whose inline plan holds
       `network_edge/region/region-a/region-a`, with no child yet ("open
       heads before first admission");
    4. an `assets_sync_units` row of type `route`;
    5. an `eip` change row.

    Each subtest asserts that `goose.DownTo(…, 29)` fails with a message
    containing `populated edge schema: restore from backup`, that
    `GetDBVersion` is still 30, that the `row_to_json` snapshots of
    `assets_sync_runs`, `assets_sync_units` and `assets_changes` are
    unchanged, and that `up` is a no-op (version 30, snapshots unchanged).
  - New `TestMigration00030EmptyEdgeRollback`. With legacy-family rounds
    and change rows present, Down to 29 succeeds. Afterwards a
    `network_edge` run and an `eip` change fail with `23514`, and the
    original rows are intact. `up` succeeds again.
  - Multicloud acceptance (`TestFreshBaselinePopulatedDownAndReinitialize`):
    - expect version 30 everywhere;
    - after populating, insert one `network_edge` child under the
      completed head;
    - assert that `goose.DownTo(…, 0)` fails with the Down message;
    - delete that child in the test (outside Down), then run the existing
      Down-to-zero path and re-initialization unchanged.
  - New `TestEdgeChildAdmissionAtHead30` (`runs` dbtest). This is the
    spec's "real child writes after widening". Under a head whose plan
    holds a `network_edge` identity (written through
    `FinishPlanningSuccessTx`), `Repo.InsertUnit` with `ResourceType:
    "network_edge"` is admitted, and `FinishUnitSuccessTx` settles it. An
    unplanned `route` identity is refused with `ErrAdmissionRefused`. No
    `unitspec` registration is needed: `InsertUnit` only renders the
    element.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test ./migrations -run TestEmbed -count=1
  go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestRunGoose_UpAppliesAllMigrations|TestMigration00030|TestFreshBaselinePopulatedDownAndReinitialize'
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
  - The `test_release.py` stub prints `30`.
- [ ] **Step 5: Run** the Step 2 commands, then `make test-release` and the
  per-task gate. Expected: PASS (41 tables, head 30).
- [ ] **Step 6: Commit** `feat(assets): migration 00030 shared edge CHECKs`

### Task 3: Plan storage in 00030: table, backfill, Down re-inline (triggered)

**Files:**
- Modify: `migrations/00030_prepare_edge_rounds.sql`.
- Create: `internal/modules/assets/sync/runs/plan.go`.
- Create: `internal/modules/assets/sync/runs/plan_test.go`.
- Modify:
  - `internal/models/assets.go` (`AssetsSyncRun.PlanID`, new
    `AssetsSyncPlan`);
  - `cmd/optimus/migrate_edge_rounds_test.go`;
  - `cmd/optimus/migrate_test.go` (table list);
  - `cmd/optimus/migrate_sync_rounds_test.go` (`TestSyncRunModelWritesNulls`
    covers `plan_id`);
  - `cmd/optimus/migrate_multicloud_acceptance_test.go`;
  - `scripts/release/smoke.py`.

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
  func (AssetsSyncPlan) TableName() string // "assets_sync_plans"

  // runs/plan.go
  // CanonicalPlan returns a sorted (byte order) copy of units. It fails on
  // an empty list, an empty element or a duplicate.
  func CanonicalPlan(units []string) ([]string, error)
  // PlanHash is SHA-256 over, per element in order: decimal byte length,
  // ':', the element bytes (ruling 4). The 00030 backfill computes the same.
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
  - `TestMigration00030PlanBackfill` (raw Postgres). At head 29, insert:
    - two accounts' closed heads with an identical plan;
    - one closed head with a different plan;
    - one open head with children: two successful, one running, none for
      two pending identities;
    - one failed-planning head with no plan;
    - one head with the crafted elements `{"1:a/x/y/z", "a/é/y/z"}`;
    - legacy rows.

    `up` to 30, then assert:
    - `assets_sync_plans` has exactly three rows;
    - every formerly planned head has `planned_units IS NULL` and a
      `plan_id` whose `units` equal the original array;
    - each `plan_hash` equals `runs.PlanHash(units)` computed in Go
      (ruling 4 parity);
    - the failed head has both columns NULL;
    - `idx_assets_sync_runs_open_heads` has the spec's predicate (from
      `pg_get_indexdef`), and `idx_assets_sync_runs_plan` exists;
    - the transaction was atomic: no head has both columns set.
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
      `route/global/global/` is refused with the Down message, rows
      intact.
  - Multicloud acceptance:
    - `require.Len(t, tables, 41)`;
    - the populated statements add one `assets_sync_plans` row and one
      closed head referencing it by `plan_id`, so every table is non-empty;
    - the refusal and Down-to-zero path from Task 2 still pass.
  - `TestRunGoose_UpAppliesAllMigrations`: the expected table list gains
    `assets_sync_plans`.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test ./internal/modules/assets/sync/runs -run 'TestCanonicalPlan|TestPlanHash' -count=1
  go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestMigration00030|TestRunGoose_UpAppliesAllMigrations|TestFreshBaselinePopulatedDownAndReinitialize|TestSyncRunModelWritesNulls'
  ```

- [ ] **Step 3: Implement `CanonicalPlan` and `PlanHash`** in `runs/plan.go`.
  Use `crypto/sha256`, `strconv.Itoa(len(e))`, `slices.Clone` and
  `slices.Sort`.
- [ ] **Step 4: Extend the migration.**
  - Up, after the CHECK swaps, in this order:

    ```sql
    -- Deduplicated, immutable round plans (Phase 2 PR 4 rounds-storage
    -- decision). The UNIQUE index is on the hash: a plan array can exceed
    -- the btree row limit. plan_hash = sha256 over, per element in order,
    -- decimal byte length || ':' || element (runs.PlanHash).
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
    SELECT (SELECT sha256(convert_to(string_agg(octet_length(x.e)::text || ':' || x.e, '' ORDER BY x.o), 'UTF8'))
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
- [ ] **Step 5: Model fields and release checks.** `smoke.py` asserts
  `"42"` and head `"30"`, with the message `fresh baseline must contain 41
  business tables and Goose head 30`.
- [ ] **Step 6: Run** the Step 2 commands, then `make test-release` and the
  per-task gate. Expected: PASS (42 tables, head 30). Also run
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/...`.
  Expected: PASS unchanged. Until Task 5 nothing writes `plan_id` outside
  the migration, and the readers become effective-plan aware in Task 4.
- [ ] **Step 7: Commit** `feat(assets): 00030 deduplicated round plans`
- **If not triggered:** this task is dropped. 00030 stays the Task 2 file,
  with no `plan.go`, no model fields, and table counts at 41 / 40.

### Task 4: Effective-plan fragment in every reader (triggered)

**Files:**
- Modify:
  - `internal/modules/assets/sync/runs/plan.go`;
  - `internal/modules/assets/sync/runs/repo.go` (`InsertUnit`);
  - `internal/modules/assets/sync/runs/rounds.go` (`unitsSQL`,
    `finalZeroSQL`, the unplanned-runs statement in the detail);
  - `internal/modules/assets/sync/runs/rounds_write.go` (`CloseRound`);
  - `internal/modules/assets/sync/runs/reap.go` (`openHead`);
  - `internal/modules/assets/sync/runs/expiry.go` (users of
    `finalZeroSQL`, unchanged text);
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
  ```

- [ ] **Step 1: Write the failing tests.**
  - `runs.TestPlanColumnsOnlyThroughFragment` (unit). It parses every
    non-test `.go` file under `internal/` with `go/parser` and inspects
    string literals only. It fails when a literal outside
    `sync/runs/plan.go` contains `planned_units`, `plan_id` or
    `assets_sync_plans`. It also fails when any literal contains
    `UPDATE assets_sync_plans`. The `models` struct tags are not string
    literals in the AST sense (`ast.Field.Tag` is skipped explicitly).
  - `TestEffectivePlanParity` (dbtest). For each head shape, build an
    inline twin (plan written by raw SQL, the preserved inline regression
    fixture) and a plan-ID twin (shared plan row), on two accounts with
    identical children. Shapes:
    - `open` (children ok, empty, failed, running, pending);
    - `closed_completed` with stored finals;
    - `closed_running_child` (finals NULL);
    - `expired_open` with settled children;
    - `planning_failed`;
    - `skipped`;
    - `stray` (a child outside the plan).

    For each pair, assert equality modulo IDs and account names of:
    - `RoundDetail`: units in plan order with states, counts, state, and
      `unplanned_runs` (the stray child is listed and not counted);
    - the `Rounds` items, filtered by `state` for each state;
    - `RoundSummary` progress for the running shapes;
    - `CloseRound(StopNone)` outcome and stored finals;
    - `ReapExpired` closing both expired twins with equal finals;
    - `InsertUnit`: admission of a pending planned identity and refusal of
      an unplanned one (`ErrAdmissionRefused`) on both twins.
  - `TestEffectivePlanInFlightUpgrade` (dbtest, raw Postgres from head 29;
    Review Focus 1):
    - build the open head of Review Focus 1, `up` to 30, and wrap the
      database in `runs.NewRepo`;
    - `InsertUnit` admits one pending identity;
    - after expiry (move `expires_at` into the past for the head and its
      children) and settling the running child, `ReapExpired` closes the
      head `expired`. Its stored finals equal those that a twin inline
      head, built at head 30 from the same children, receives.
  - `TestInsertUnitAfterConcurrentAttach` (dbtest, two sessions; ruling 3):
    1. session P begins, inserts a new plan, and updates the running head
       to `status = 'success'` with `plan_id` (holding the row lock);
    2. `InsertUnit` starts in a goroutine and blocks. Wait until
       `pg_stat_activity` shows it with `wait_event_type = 'Lock'`;
    3. P commits;
    4. assert that `InsertUnit` is admitted (not `ErrAdmissionRefused`),
       through exactly one internal re-run. Count the re-runs with the seam
       `insertUnitStale func()`, nil in production.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test ./internal/modules/assets/sync/runs -run TestPlanColumnsOnlyThroughFragment -count=1
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestEffectivePlan|TestInsertUnitAfterConcurrentAttach'
  ```

- [ ] **Step 3: Implement the fragments and rewrite each reader.**
  - `unitsSQL`: the plan re-read by ID becomes
    `(SELECT <effectivePlanSQL("hp")> AS units FROM assets_sync_runs hp WHERE hp.id = h.id) hp`
    with `unnest(COALESCE(hp.units, '{}'::text[]))`.
  - The detail's unplanned-run statement uses
    `unnest(COALESCE(<effectivePlanSQL("h")>, '{}'::text[]))`.
  - `finalZeroSQL`: `planned_units IS NULL` becomes `NOT <hasPlanSQL("")>`.
    It changes from a `const` to a package `var` built once from the
    fragment.
  - Health (`health.go`) and coverage (`history/timeline.go`) read no plan
    today (verified at `084bbba`). The source-scan test keeps it that way.
  - `CloseRound`: `has_plan` uses `hasPlanSQL("h")`, `complete` uses
    `effectivePlanSQL("h")`, and the update guard uses
    `hasPlanSQL("h")`.
  - `reap.go`: `openHead` uses `hasPlanSQL("r")`. This keeps the re-created
    open-head index usable; the perf plan in Task 8 shows it.
  - `InsertUnit` becomes one statement with a stale flag:

    ```sql
    WITH h AS MATERIALIZED (
      SELECT id, resource_type, status, closed_at, expires_at, started_at, cloud_account_id, provider, scope_revision, <planColumnsSQL>
      FROM assets_sync_runs WHERE id = ? FOR SHARE),
    e AS MATERIALIZED (SELECT h.*, <effectivePlanSQL("h")> AS plan FROM h),
    ins AS (INSERT INTO assets_sync_runs (… unchanged …)
      SELECT … FROM e
      WHERE … unchanged guards … AND ?::text = ANY(e.plan) AND NOT (<expired on e>)
      RETURNING id, attempt, started_at, expires_at)
    SELECT ins.id, ins.attempt, ins.started_at, ins.expires_at,
           (SELECT e.plan_id IS NOT NULL AND e.plan IS NULL FROM e) AS stale_plan
    FROM (SELECT 1) one LEFT JOIN ins ON TRUE
    ```

    The results:
    - no `ins` row and `stale_plan` → call `insertUnitStale` and re-run
      once;
    - a second stale result → `errors.New("round plan not visible after head lock")`;
    - otherwise the 1B semantics: no row → `ErrAdmissionRefused`, and
      `23505` → `ErrAdmissionRefused`.

    Update the `InsertUnit` doc comment: membership is evaluated on the
    locked head row, through the effective plan.
- [ ] **Step 4: Run** the Step 2 commands, then
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... ./internal/modules/assets/history/...`
  and the per-task gate. Expected: PASS. The existing inline-writing
  dbtests are the preserved inline regression fixture, and they pass
  unchanged.
- [ ] **Step 5: Commit** `feat(assets): effective round plan in every reader`
- **If not triggered:** this task is dropped. The readers keep
  `planned_units`, and there is no fragment, source-scan test or stale
  flag.

### Task 5: Plan writer: get-or-create inside the pin transaction (triggered)

**Files:**
- Modify:
  - `internal/modules/assets/sync/runs/plan.go`;
  - `internal/modules/assets/sync/runs/repo.go` (`FinishPlanningSuccessTx`);
  - `internal/modules/assets/sync/scoped_engine.go` (the `after_plan`
    failpoint, comment);
  - `internal/modules/assets/sync/fence.go` (no change expected: verify
    that `ErrPlanHashMismatch` and `ErrPlanUnavailable` are **not** in
    `typedOutcomes`, so they map to `10002`).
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
  // SHARE row read) and "before_attach" (just before the head UPDATE).
  var planStage func(stage string, db *gorm.DB)
  // getOrCreatePlanTx returns the plan ID for canonical, created or reused
  // and locked FOR KEY SHARE in db's transaction.
  func getOrCreatePlanTx(db *gorm.DB, canonical []string, hash []byte) (uint64, error)
  // attachPlanTx is the guarded head update: status success, finished_at,
  // plan_id; rows affected 1 or ErrRunInterrupted.
  func (r *Repo) attachPlanTx(db *gorm.DB, headID, planID uint64) error
  ```

  `FinishPlanningSuccessTx(ctx, tx, headID, planned)` keeps its signature.
  Its new flow:
  1. canonicalize, hash;
  2. `lockRunTx` (unchanged checks);
  3. `tx.SavePoint("round_plan")`;
  4. loop for at most `planAttempts`: `getOrCreatePlanTx`, then
     `attachPlanTx`. On a `23503` from either step,
     `tx.RollbackTo("round_plan")` and continue. Any other error returns
     at once.
  5. Exhaustion returns `ErrPlanUnavailable`.

  The stale-attempt guard order is unchanged: an expired head returns
  `ErrRunInterrupted` and attaches nothing.

- [ ] **Step 1: Write the failing tests.** Each runs inside a transaction
  that first performs a **pin marker**,
  `UPDATE cloud_accounts SET external_account_id = 'pinned-<n>'`, so that
  "no partial pin" is observable.
  - `TestPlanGetOrCreate`:
    - account A's planning creates a plan;
    - account B's planning, with the same units in a different input
      order, reuses the **same** ID;
    - a third, different plan creates a second row;
    - `units` are stored canonical;
    - each head has `plan_id` set and `planned_units` NULL.
  - `TestPlanRowsImmutable` (ruling 9): record `xmin` of each plan row,
    then run, on heads of that plan, reuse by another planning, admission,
    `CloseRound`, `ReapExpired` and a `Prune` that keeps the plan
    referenced. Every `xmin` is unchanged.
  - `TestPlanHashMismatchGuard`: insert a forged row
    `(PlanHash(X), units = Y)`, then call `FinishPlanningSuccessTx` with
    X:
    - it returns `ErrPlanHashMismatch`;
    - after the caller's rollback, the head is `running` with `plan_id`
      NULL, the pin marker is unchanged and the plan count is unchanged.
  - `TestPlanAttachForeignKeySavepoint`: the `before_attach` seam deletes
    the locked plan **in the same transaction**, once, so the attach
    raises `23503`.
    - the call succeeds on attempt 2 and attaches a plan with the
      canonical units;
    - a following `SELECT 1` on the same transaction succeeds, because no
      SQL ran in an aborted state;
    - the commit keeps the pin marker.
  - `TestPlanAttemptsBounded`: the seam deletes on every attempt. The call
    returns `ErrPlanUnavailable` after exactly 3 `before_attach` calls,
    and nothing is attached.
  - `TestPlanAttachExpiredHead`: the head's `expires_at` is in the past.
    The call returns `ErrRunInterrupted`; after rollback no new plan row
    exists, the head has no `plan_id` and the pin marker is unchanged.
  - `TestPlanLargeArray` (Review Focus 4): a 300-element plan with elements
    of about 40 bytes. Assert that `pg_column_size(units) > 2048` (stored
    compressed or out of line); reuse by a second head returns the same
    ID; a forged mismatch on that hash is still detected.
  - Engine (`sync` package, real pin):
    - `TestRoundPlanRollback`: `roundFailpoint("after_plan")` returns an
      error after `FinishPlanningSuccessTx`. Afterwards the head is
      `failed` with `10002`, `assets_sync_plans` is empty, and the
      account's pinned identity is unchanged.
    - `TestRoundPlanReusedAcrossRounds`: two successful engine rounds of
      one account share one `plan_id`, and their details match.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestPlan'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync -run 'TestRoundPlan'
  ```

- [ ] **Step 3: Implement** `getOrCreatePlanTx`, `attachPlanTx` and the new
  `FinishPlanningSuccessTx` flow (Interfaces).
  - Verification compares the locked row's `units` to `canonical` in Go
    (`slices.Equal`).
  - The conflict lookup is
    `SELECT id, units FROM assets_sync_plans WHERE plan_hash = ? FOR KEY SHARE`.
    A zero-row result counts as one attempt.
  - Add the `after_plan` failpoint in `scoped_engine.go`, right after
    `FinishPlanningSuccessTx` returns nil.
  - Update the doc comment of `FinishPlanningSuccessTx`: get-or-create,
    the lock held through attachment, the savepoint, and "planning never
    waits on prune's head locks" (prune locks only closed heads).
- [ ] **Step 4: Run** the Step 2 commands, then
  `go test -tags dbtest -race -count=1 ./internal/modules/assets/...` and the
  per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): deduplicated plan write in the pin transaction`
- **If not triggered:** this task is dropped. `FinishPlanningSuccessTx`
  keeps writing `planned_units`.

### Task 6: Prune sweep and the reuse-race gate (triggered)

**Files:**
- Modify: `internal/modules/assets/sync/runs/repo.go` (`Prune`, its doc
  comment).
- Modify: `internal/modules/assets/sync/runs/plan.go` (`planSweepSQL`; the
  Task 4 source-scan test allows plan table names only in this file).
- Create: `internal/modules/assets/sync/runs/plan_prune_dbtest_test.go`.

**Interfaces:**
- Consumes: `planStage`, `getOrCreatePlanTx`, `FinishPlanningSuccessTx`
  (Task 5); `pruneBatchDeleted` (existing; the new branch name is
  `"plans"`).
- Produces: `Prune` keeps its signature `Prune(ctx, retentionDays int)
  (int64, error)` and its count (roots plus legacy rows; ruling 6). The
  new branch statement is `const planSweepSQL` in `plan.go`, run per batch
  after `SET LOCAL lock_timeout =
  '2s'` and `SAVEPOINT plan_sweep`:

  ```sql
  WITH dead AS (
    SELECT p.id FROM assets_sync_plans p
    WHERE NOT EXISTS (SELECT 1 FROM assets_sync_runs h WHERE h.plan_id = p.id)
    ORDER BY p.id LIMIT ? FOR UPDATE OF p SKIP LOCKED)
  DELETE FROM assets_sync_plans d USING dead WHERE d.id = dead.id
  ```

  If the statement fails with `23503` or `55P03`, `ROLLBACK TO SAVEPOINT
  plan_sweep`, commit, and end the sweep for this call. If it deletes 0
  rows, end the sweep. Otherwise continue with the next batch.

- [ ] **Step 1: Write the failing tests.**
  - `TestPruneSweepsUnreferencedPlans`:
    - old closed rounds of account A, all on plan X, plus a newer head;
    - after `Prune(91)`, the old heads are gone, and X is deleted only if
      no remaining head references it;
    - a plan never referenced (inserted directly) is deleted by the same
      call;
    - `pruneBatchDeleted` reports `"plans"` with the counts;
    - the return value excludes plans.
  - `TestPruneKeepsSharedPlan` (Review Focus 2):
    1. accounts A and B share X, and only A's rounds are prunable;
    2. after `Prune`, X exists and B's head still resolves its detail;
    3. age B's rounds and add newer B heads with plan Z;
    4. the next `Prune` deletes X.
  - `TestPruneSweepSkipsLockedPlan`: session L holds `FOR KEY SHARE` on an
    unreferenced plan U.
    - `Prune` returns in < 2 s, with U present;
    - after L commits, the next `Prune` deletes U.
  - `TestPlanReusePruneRace`, the spec's reuse-race gate. It uses two
    database sessions with barrier channels driven by `planStage`. It
    starts from an unreferenced plan X (its heads already pruned), and the
    planner P's head is eligible unless the subtest says otherwise.
    - **`prune_after_conflict`:**
      1. P blocks at `after_conflict`;
      2. `Prune` runs to completion and commits (X deleted);
      3. release P.

      Assert:
      - P's head references a **new** plan row with the canonical units;
      - X is absent;
      - `SELECT count(*) FROM assets_sync_runs r WHERE r.plan_id IS NOT
        NULL AND NOT EXISTS (SELECT 1 FROM assets_sync_plans p WHERE p.id
        = r.plan_id)` is 0;
      - the pin marker committed;
      - exactly 2 get-or-create attempts were used.
    - **`reuse_locks_first`:**
      1. P blocks at `after_lock` (holding `FOR KEY SHARE` on X);
      2. `Prune` returns with X present (skipped, no wait beyond 2 s);
      3. release P, and P commits.

      Assert that P's head references **exactly X**. A further `Prune`
      keeps X. Then make P's round prunable (closed, aged, a newer head),
      `Prune` again, and assert that X is gone (eventual cleanup once the
      final reference disappears).
    - **`expired_after_conflict`** and **`expired_after_lock`:** as above,
      but the barrier also moves P's head `expires_at` into the past from
      the other session before P is released. Assert that P returns
      `ErrRunInterrupted`; after rollback the head has no `plan_id`, the
      pin marker is unchanged and no plan row was left by P. In the lock
      ordering, X is unreferenced again, and the next `Prune` deletes it.
- [ ] **Step 2: Run** them and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/runs -run 'TestPrune|TestPlanReusePruneRace'
  ```

- [ ] **Step 3: Implement the `plans` branch** (Interfaces) and update the
  `Prune` doc comment. The comment covers the third branch, `SKIP LOCKED`,
  the savepoint, the sweep that is never derived from the deleted heads,
  and why planning and prune cannot deadlock.
- [ ] **Step 4: Run** the Step 2 command 10 times
  (`-count=10 -run TestPlanReusePruneRace`), then the per-task gate.
  Expected: PASS every time.
- [ ] **Step 5: Commit** `feat(assets): prune sweeps unreferenced round plans`
- **If not triggered:** this task is dropped, and Prune is unchanged.

### Task 7: 00030 migration timing (CHECK swap and backfill)

**Files:**
- Create: `tests/perf/migration_perf_dbtest_test.go`.

**Interfaces:**
- Consumes:
  - `armDB(t, base, label, version)` (`refs_publish_perf_dbtest_test.go`);
  - `insertRounds(t, gdb, model20, ids)` (Task 1);
  - `seedHistory(t, gdb)` (`history_perf_dbtest_test.go`; 1,125,000
    change rows on 20 accounts);
  - `report`, `mib`, `ms`.

- [ ] **Step 1: Write `TestPerfMigration00030`.**
  1. Create `armDB(…, "m30", 29)`.
  2. Seed the history model, then the 1B rounds model (`model20`, inline)
     on the history model's 20 account IDs.
  3. Assert the totals: about 3.56 M runs and 1,125,000 change rows.
  4. Run `VACUUM ANALYZE` and `CHECKPOINT`.
  5. **CHECK-swap share:** time the four Task 2 `ALTER` statements (a test
     constant identical to the migration text) in one transaction, then
     roll back.
  6. **Whole transaction:** time `goose.UpTo(sqlDB, migrationsDir, 30)`.
  7. Assert the post-state:
     - triggered: one `assets_sync_plans` row per distinct account plan,
       and zero heads with `planned_units` set;
     - not triggered: version 30 only.

  Report:
  - both durations and, when triggered, the backfill share (whole minus
    swap);
  - the runs and change row counts;
  - the 10 s reporting threshold, as `within` or `OVER (sets the
    published maintenance window)`.

  The test never fails on duration.
- [ ] **Step 2: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-migration go test -tags dbtest -count=1 -timeout 2h ./tests/perf -run TestPerfMigration00030 -v
  ```

  Expected: PASS, with both durations recorded for Task 9.
- [ ] **Step 3: Commit** `test(assets): 00030 migration timing`
- **If not triggered:** Step 1 reports the whole transaction only. It has
  no backfill share and no plan assertion.

### Task 8: Admission, closure, reaper and prune costs with plan IDs (triggered)

**Files:**
- Modify: `tests/perf/rounds_perf_dbtest_test.go`.

**Interfaces:**
- Consumes:
  - `roundModel.Layout = "plan_id"`: `insertRounds` first inserts one plan
    per distinct account plan (hash via `runs.PlanHash`), then heads with
    `plan_id` and no `planned_units`;
  - `FinishPlanningSuccessTx` (Task 5);
  - `Prune` (Task 6).
- Produces (test-only):

  ```go
  var model25PlanID = roundModel{Types: model25.Types, Layout: "plan_id"}
  // writeTimings gains PlanAttach: FinishPlanningSuccessTx inside its own
  // transaction (plan_id layout: reuse path after the first iteration;
  // inline layout: raw UPDATE of planned_units, the 1B write).
  PlanAttach [2]time.Duration
  ```

  `writePath`, `TestPerfFenceAdmissionSettlement` and `TestPerfReapAndPrune`
  take a `roundModel`.

- [ ] **Step 1: Parameterise the cost tests** over `model25` (inline,
  same-run reference) and `model25PlanID` (gated).
  - In `TestPerfRoundsStorage`, `model25PlanID` reports the plan table's
    total size and `idx_assets_sync_runs_plan`, beside the inline
    `planned_units` sum.
  - Its five rounds reads keep the p95 ≤ 100 ms gate.
  - `TestPerfReapAndPrune` on `model25PlanID`:
    - `reopenHeads` and the prune staging copy `plan_id`;
    - the prune iteration also restores the plan rows from a staged copy
      (`perf_plan_stage`), so the sweep has real work every iteration;
    - report the `plans` branch batch alone, using the Task 6 statement
      text with `EXPLAIN (ANALYZE, BUFFERS)`, rolled back.
- [ ] **Step 2: Gates** (ruling 10).
  - Enforced on `model25PlanID` with `writeBudgetEnforced`: p50 < 1 ms for
    planning insert, child insert and settlement; rounds reads p95 ≤
    100 ms.
  - Reported: closure, plan attach, reaper pass 2, the prune call, the
    plans branch batch and the reaper probe, each as `plan_id p50/p95 vs
    inline p50/p95 vs 1B recorded`.
  - The pass 2 select plan must use `idx_assets_sync_runs_open_heads`. Fail
    if the `EXPLAIN` text lacks it.
- [ ] **Step 3: Run** (instrumentation-free):

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr4-costs go test -tags dbtest -count=1 -timeout 4h ./tests/perf -run 'TestPerfRoundsStorage|TestPerfFenceAdmissionSettlement|TestPerfReapAndPrune' -v
  ```

  Expected: PASS within the enforced gates.
  - A miss means tuning the fragment or the statement shape (for example,
    a `LEFT JOIN` instead of the scalar subquery in one statement), never
    a new migration or a relaxed budget.
  - A plan-ID p95 more than 20 % above inline gets its cause recorded in
    Task 9.
- [ ] **Step 4: Commit** `test(assets): plan-ID admission, closure, reaper and prune costs`
- **If not triggered:** this task is dropped. The 1B inline numbers stand,
  and Task 1's `model25` reads are the only new rounds evidence.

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
    - plan storage (table, hash encoding, immutability, `RESTRICT`);
    - the effective plan and its single fragment, with the list of users;
    - mutual exclusion with inline heads;
    - admission evaluated on the locked head, with the stale re-run;
    - get-or-create under `FOR KEY SHARE` with the savepoint and three
      attempts;
    - the `plans` prune branch;
    - the backfill of open heads.
  - "Reaper and retention": the third prune branch (triggered).
  - "Phase 2 PR 4 measurements", complete:
    - the Task 1 decision (already present);
    - Task 7 timings, with the maintenance-window statement when over
      10 s;
    - Task 8 cost tables against inline and 1B, with explanations;
    - the plan table and index sizes.
  - Replace the 1B sentence "`planned_units` stays; no deduplicated plan
    table" with a pointer to the PR 4 decision.
  - Decisions: rulings 3–7 and 10 as implemented.
- [ ] **Step 2: Upgrade** (`recovery.md`).
  - Upgrading to head 30 is a drained-writer upgrade: stop every `optimus`
    process, run `migrate`, then start the new binary.
  - State the measured window from Task 7.
  - There is no user-visible change and no IAM change.
  - Down is refused with `populated edge schema: restore from backup` once
    any edge run, unit, effective-plan element or edge-family change row
    exists. The rollback for a populated system is the pre-upgrade backup.
  - Per `docs/development/releases.md`, the next release-preparation PR
    copies this into its `docs/releases/vX.Y.Z.md`. No published release
    document is edited here.
- [ ] **Step 3: Manual checklist** (`testing/inventory.md`). Add a "Plan
  storage (00030)" section, each item with its expected outcome:
  - a drained upgrade on a copy of a populated database, where the rounds
    list and one round detail are identical before and after;
  - an open round at upgrade time closes after restart;
  - Sync now and the next cron round reuse one plan;
  - `migrate down` on a database without edge data succeeds and
    re-upgrades.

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
  - storage, FK, CHECK and index replacement, backfill, Down refusal and
    re-inline → Task 3;
  - the effective plan in admission (after the lock), closure, finals,
    unplanned detection, expiry, the reaper and the reads → Task 4;
    pruning → Task 6; the Down checks → Task 3;
  - the R3-1 write protocol → Task 5;
  - prune with the revisitable sweep → Task 6;
  - the tests: mixed heads and the inline regression (Task 4), the
    in-flight upgrade (Task 4), rollback (Task 5), final-reference cleanup
    and the reuse-race gate in both orderings (Task 6), the hash-collision
    guard (Task 5);
  - "real child writes after widening" → Task 2
    `TestEdgeChildAdmissionAtHead30`;
  - CHECK-swap and backfill timing → Task 7;
  - costs against 1B → Task 8;
  - head-30 release checks → Tasks 2 and 3;
  - docs → Task 9.
- **Branch hygiene:** each triggered-only task ends with "If not triggered",
  naming what is dropped. Tasks 2, 7 and 9 name their non-triggered
  outputs. Numbering and the migration file name never change.
- **Names:**
  - `effectivePlanSQL`, `hasPlanSQL` and `planColumnsSQL` (Task 4);
  - `CanonicalPlan` and `PlanHash` (Task 3);
  - `getOrCreatePlanTx`, `attachPlanTx`, `planStage`, `planAttempts`,
    `ErrPlanHashMismatch` and `ErrPlanUnavailable` (Task 5);
  - `insertUnitStale` (Task 4);
  - the `"plans"` prune branch (Task 6);
  - `roundModel`, `model20`, `model25` and `model25PlanID` (Tasks 1 and 8).

  Every later task uses these names unchanged.
