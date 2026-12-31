//go:build dbtest

package perf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// Rounds and storage model (spec §Performance validation): 20 accounts × 5
// regions × 4 AWS types (20 units per round), 96 rounds/day over 90 days.
const (
	roundAccounts  = 20
	roundsPerAcct  = 96 * 90 // 8,640 heads per account, 172,800 in all
	roundBudget    = 100 * time.Millisecond
	writeBudget    = time.Millisecond
	plannedBudgetB = 200 * 1000 * 1000 // 200 MB
)

// roundsFixture is shared by the rounds tests: seeding 3.46 M children once
// keeps the harness within its time budget. TestMain tears it down.
var roundsFixture struct {
	once     gosync.Once
	gdb      *gorm.DB
	teardown func()
	accounts []models.CloudAccount
	err      error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if roundsFixture.teardown != nil {
		roundsFixture.teardown()
	}
	os.Exit(code)
}

// roundsDB returns the shared rounds dataset, seeding it on first use.
func roundsDB(t *testing.T) (*gorm.DB, []models.CloudAccount) {
	t.Helper()
	roundsFixture.once.Do(func() {
		gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
		roundsFixture.teardown = teardown
		roundsFixture.gdb = gdb.Session(&gorm.Session{Logger: logger.Discard})
		start := time.Now()
		roundsFixture.accounts = seedRounds(t, roundsFixture.gdb)
		t.Logf("rounds fixture seeded in %s", time.Since(start).Round(time.Second))
	})
	if roundsFixture.gdb == nil || len(roundsFixture.accounts) == 0 {
		t.Fatal("rounds fixture unavailable")
	}
	return roundsFixture.gdb, roundsFixture.accounts
}

// plannedElements is every account's sorted 20-element plan.
func plannedElements() []string {
	var out []string
	for _, rt := range resourceTypes {
		for _, r := range regions {
			out = append(out, unitspec.Element(unitspec.Unit{Provider: "aws", ResourceType: rt, LocationType: "region", Location: r, Region: r}))
		}
	}
	sort.Strings(out)
	return out
}

// seedRounds writes 172,800 planning heads (every 15 minutes over 90 days,
// admission order = age) and their children. Ids are explicit so each head is
// followed by its own children (head id k*21+1, child ids after it), as the
// engine's admission order interleaves them; seeding all heads before all
// children would put 3.4 M children ahead of every head in id order. Heads: about 1 in 53 failed
// planning (no plan, no children); the newest head of every fourth account
// is still running (10 children succeeded, one running, 9 pending, expiry 6 h
// ahead so the fixture stays stable for the whole run); every other head is
// closed 'completed'. Children fail where (head id + unit) % 97 = 1 and are
// interrupted (failed 43211) where, otherwise, (head id + unit) % 89 = 3,
// which leaves about two rounds in five partial; 1 in 5 successes is empty. Closed
// heads carry the final counts their closure would store (zero for failed
// planning), computed from the same child rule.
func seedRounds(t *testing.T, gdb *gorm.DB) []models.CloudAccount {
	key := dbtest.SeedCloudKey(t, gdb, "perf-key")
	accounts := make([]models.CloudAccount, 0, roundAccounts)
	ids := make([]uint64, 0, roundAccounts)
	for i := 0; i < roundAccounts; i++ {
		accounts = append(accounts, *dbtest.SeedCloudAccount(t, gdb, key.ID, fmt.Sprintf("perf-account-%02d", i), regions...))
		ids = append(ids, accounts[i].ID)
	}
	insertRounds(t, gdb, ids)
	return accounts
}

// insertRounds writes the rounds model described at seedRounds for the
// given existing accounts into an empty assets_sync_runs, then self-checks,
// vacuums, analyses and checkpoints it. The account IDs are bound as one
// bigint[] array value.
func insertRounds(t *testing.T, gdb *gorm.DB, accountIDs []uint64) {
	require.NotEmpty(t, accountIDs)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (id, cloud_account_id, provider, location_type, location, region, scope_revision, resource_type,
  started_at, finished_at, status, error_code, error, trigger, expires_at, closed_at, close_reason, round_version, planned_units,
  final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted)
SELECT x.*,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN x.planned_units IS NULL THEN 0 ELSE 20 END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN x.planned_units IS NULL THEN 0 ELSE 20 - fc.failed - fc.interrupted END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN x.planned_units IS NULL THEN 0 ELSE fc.empty END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN x.planned_units IS NULL THEN 0 ELSE fc.failed END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN x.planned_units IS NULL THEN 0 ELSE fc.interrupted END,
  CASE WHEN x.closed_at IS NULL THEN NULL ELSE 0 END
FROM (
SELECT (row_number() OVER (ORDER BY g DESC, a.id) - 1) * 21 + 1 AS id, a.id AS cloud_account_id, 'aws', 'global', 'global', '', a.scope_revision, 'planning',
  s.t, s.t + interval '5 seconds',
  CASE WHEN k.kind = 'fail' THEN 'failed' ELSE 'success' END,
  CASE WHEN k.kind = 'fail' THEN 43204 ELSE 0 END,
  CASE WHEN k.kind = 'fail' THEN 'planning failed' ELSE '' END,
  'cron',
  CASE WHEN k.kind = 'run' THEN now() + interval '6 hours' ELSE s.t + interval '16 minutes' END,
  CASE k.kind WHEN 'run' THEN NULL WHEN 'fail' THEN s.t + interval '5 seconds' ELSE s.t + interval '3 minutes' END AS closed_at,
  CASE k.kind WHEN 'run' THEN NULL WHEN 'fail' THEN 'planning_failed' ELSE 'completed' END,
  1,
  CASE WHEN k.kind = 'fail' THEN NULL ELSE ?::text[] END AS planned_units
FROM generate_series(?, 0, -1) g
CROSS JOIN (SELECT * FROM cloud_accounts WHERE id = ANY(?::bigint[])) a
CROSS JOIN LATERAL (SELECT CASE WHEN g = 0 THEN now() - interval '1 minute'
                                ELSE date_trunc('minute', now()) - g * interval '15 minutes' END AS t) s
CROSS JOIN LATERAL (SELECT CASE WHEN g = 0 AND a.id % 4 = 0 THEN 'run'
                                WHEN (g + a.id) % 53 = 7 THEN 'fail' ELSE 'done' END AS kind) k
) x
-- Final counts as the closure stores them, from the children rule below.
CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE (x.id + u) % 97 = 1) AS failed,
                           count(*) FILTER (WHERE (x.id + u) % 97 <> 1 AND (x.id + u) % 89 = 3) AS interrupted,
                           count(*) FILTER (WHERE (x.id + u) % 97 <> 1 AND (x.id + u) % 89 <> 3 AND u % 5 = 1) AS empty
                    FROM generate_series(0, 19) u) fc
ORDER BY x.id`, pgArray(plannedElements()), roundsPerAcct-1, "{"+joinIDs(accountIDs)+"}").Error)
	// Statistics on the heads keep the child insert's plan stable.
	require.NoError(t, gdb.Exec("ANALYZE assets_sync_runs").Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (id, cloud_account_id, provider, location_type, location, region, scope_revision, resource_type,
  started_at, finished_at, status, items_seen, error_code, error, trigger, parent_run_id, attempt, expires_at, round_version)
SELECT h.id + 1 + u.u, h.cloud_account_id, 'aws', 'region', r.region, r.region, h.scope_revision, rt.rt,
  h.started_at + make_interval(secs => 10 + u.u),
  CASE WHEN st.s = 'running' THEN NULL ELSE h.started_at + make_interval(secs => 12 + u.u) END,
  CASE WHEN st.s = 'interrupted' THEN 'failed' ELSE st.s END,
  CASE WHEN st.s = 'success' AND u.u % 5 <> 1 THEN 10 ELSE 0 END,
  CASE st.s WHEN 'failed' THEN 43204 WHEN 'interrupted' THEN 43211 ELSE 0 END,
  CASE st.s WHEN 'failed' THEN 'fetch failed' WHEN 'interrupted' THEN 'sync run interrupted' ELSE '' END,
  'cron', h.id, nextval('assets_sync_attempt_seq'), h.expires_at, 1
FROM assets_sync_runs h
CROSS JOIN unnest(?::text[]) WITH ORDINALITY r(region, ri)
CROSS JOIN unnest(?::text[]) WITH ORDINALITY rt(rt, ti)
CROSS JOIN LATERAL (SELECT ((rt.ti - 1) * 5 + r.ri - 1)::int AS u) u
CROSS JOIN LATERAL (SELECT CASE WHEN h.closed_at IS NULL THEN CASE WHEN u.u < 10 THEN 'success' WHEN u.u = 10 THEN 'running' END
                               WHEN (h.id + u.u) % 97 = 1 THEN 'failed'
                               WHEN (h.id + u.u) % 89 = 3 THEN 'interrupted' ELSE 'success' END AS s) st
WHERE h.resource_type = 'planning' AND h.planned_units IS NOT NULL AND st.s IS NOT NULL
ORDER BY h.id, u.u`, pgArray(regions), pgArray(resourceTypes)).Error)
	// The stored counts must agree with the children (fixture self-check).
	var mismatched int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE c.status = 'success') AS succeeded,
    count(*) FILTER (WHERE c.status = 'success' AND c.items_seen = 0) AS empty,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code <> 43211) AS failed,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code = 43211) AS interrupted, count(*) AS children
  FROM assets_sync_runs c WHERE c.parent_run_id = h.id) n ON true
WHERE h.resource_type = 'planning' AND h.closed_at IS NOT NULL
  AND (h.final_planned, h.final_succeeded, h.final_empty, h.final_failed, h.final_interrupted, h.final_omitted)
      IS DISTINCT FROM (COALESCE(cardinality(h.planned_units), 0)::int, n.succeeded::int, n.empty::int, n.failed::int,
                        n.interrupted::int, (COALESCE(cardinality(h.planned_units), 0) - n.children)::int)`).Scan(&mismatched).Error)
	require.Zero(t, mismatched, "fixture final counts disagree with children")
	require.NoError(t, gdb.Exec(`SELECT setval('assets_sync_runs_id_seq', (SELECT max(id) FROM assets_sync_runs))`).Error)
	require.NoError(t, gdb.Exec("VACUUM ANALYZE assets_sync_runs").Error)
	require.NoError(t, gdb.Exec("ANALYZE cloud_accounts").Error)
	// Flush the seed load so its checkpoint does not land inside timings.
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
}

type relSizes struct {
	Heap, Toast, Indexes, Planned, Rows, Heads, Children int64
}

func runSizes(t *testing.T, gdb *gorm.DB) relSizes {
	t.Helper()
	var s relSizes
	require.NoError(t, gdb.Raw(`SELECT pg_relation_size('assets_sync_runs') AS heap,
  COALESCE((SELECT pg_total_relation_size(reltoastrelid) FROM pg_class WHERE oid = 'assets_sync_runs'::regclass AND reltoastrelid <> 0), 0) AS toast,
  pg_indexes_size('assets_sync_runs') AS indexes,
  (SELECT COALESCE(sum(pg_column_size(planned_units)), 0) FROM assets_sync_runs) AS planned,
  (SELECT count(*) FROM assets_sync_runs) AS rows,
  (SELECT count(*) FROM assets_sync_runs WHERE resource_type = 'planning') AS heads,
  (SELECT count(*) FROM assets_sync_runs WHERE parent_run_id IS NOT NULL) AS children`).Scan(&s).Error)
	return s
}

// captureLogger keeps the interpolated SQL of every statement.
type captureLogger struct {
	logger.Interface
	mu   gosync.Mutex
	sqls []string
}

func (c *captureLogger) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}
func (c *captureLogger) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

// dataStatements keeps the SELECT/WITH statements of a captured call,
// dropping the as_of clock read.
func dataStatements(sqls []string) []string {
	var out []string
	for _, s := range sqls {
		head := strings.ToUpper(strings.TrimSpace(s))
		if (strings.HasPrefix(head, "SELECT") || strings.HasPrefix(head, "WITH")) && !strings.Contains(head, "SELECT CLOCK_TIMESTAMP()") {
			out = append(out, s)
		}
	}
	return out
}

func TestPerfRoundsStorage(t *testing.T) {
	requirePerf(t)
	gdb, _ := roundsDB(t)
	rep := newReport(t, "rounds-storage")

	s := runSizes(t, gdb)
	rep.printf("## Rounds storage (planned_units layout)\n")
	rep.printf("rows %d (heads %d, children %d)", s.Rows, s.Heads, s.Children)
	rep.printf("assets_sync_runs: heap %s, TOAST %s, indexes %s, total %s", mib(s.Heap), mib(s.Toast), mib(s.Indexes), mib(s.Heap+s.Toast+s.Indexes))
	rep.printf("planned_units: sum(pg_column_size) %s (%.1f%% of heap+TOAST), %.0f B per head with a plan", mib(s.Planned),
		100*float64(s.Planned)/float64(s.Heap+s.Toast), float64(s.Planned)/float64(max(1, s.Heads)))
	var idx []struct {
		Name string
		Size int64
	}
	require.NoError(t, gdb.Raw(`SELECT indexrelid::regclass::text AS name, pg_relation_size(indexrelid) AS size
FROM pg_index WHERE indrelid = 'assets_sync_runs'::regclass ORDER BY 2 DESC`).Scan(&idx).Error)
	for _, i := range idx {
		rep.printf("- index %s: %s", i.Name, mib(i.Size))
	}
	require.Equal(t, int64(roundAccounts*roundsPerAcct), s.Heads)
	if s.Planned > plannedBudgetB {
		t.Errorf("planned_units storage %s exceeds 200 MB: the spec requires the deduplicated assets_sync_plans layout", mib(s.Planned))
		rep.printf("decision: planned_units exceeds 200 MB → switch to assets_sync_plans")
	} else {
		rep.printf("decision: planned_units %s ≤ 200 MB → keep planned_units (no assets_sync_plans table)", mib(s.Planned))
	}

	capture := &captureLogger{Interface: logger.Discard}
	repo := runs.NewRepo(gdb.Session(&gorm.Session{Logger: capture}))
	ctx := context.Background()
	rounds := func(f runs.RoundsFilter) func() (int64, int) {
		f.Page, f.Size = 1, 20
		return func() (int64, int) {
			page, err := repo.Rounds(ctx, scope.System(), f)
			require.NoError(t, err)
			return page.Total, len(page.Items)
		}
	}
	cases := []struct {
		name string
		call func() (int64, int)
	}{
		{"GET /sync-rounds (all)", rounds(runs.RoundsFilter{})},
		{"GET /sync-rounds?latest=true", rounds(runs.RoundsFilter{Latest: true})},
		{"GET /sync-rounds?state=partial", rounds(runs.RoundsFilter{State: runs.RoundStatePartial})},
		{"GET /sync-rounds?latest=true&state=complete", rounds(runs.RoundsFilter{Latest: true, State: runs.RoundStateComplete})},
		{"GET /sync-rounds/summary", func() (int64, int) {
			sum, err := repo.RoundSummary(ctx, scope.System(), "")
			require.NoError(t, err)
			return sum.Accounts, int(sum.Complete)
		}},
	}
	rep.printf("\n## Rounds reads (repository call, %d iterations, page size 20)\n", iterations)
	for _, c := range cases {
		total, n := c.call() // warm-up; captures the statements
		require.Positive(t, total, c.name)
		statements := dataStatements(capture.take())
		p50, p95 := timeIt(t, iterations, func() { c.call() })
		capture.take()
		verdict := "within"
		if p95 > roundBudget {
			verdict = "OVER"
			t.Errorf("%s: p95 %s exceeds the %s budget", c.name, ms(p95), ms(roundBudget))
		}
		rep.printf("- %s: total %d, page/value %d — p50 %s, p95 %s (%s budget %s)", c.name, total, n, ms(p50), ms(p95), verdict, ms(roundBudget))
		for i, sql := range statements {
			rep.plan(fmt.Sprintf("%s — statement %d", c.name, i+1), explain(t, gdb, sql))
		}
	}
}

// writePath measures the 1B-1 write overhead on account acc: planning
// insert, child insert (admission guard), settlement (guarded unit success
// inside a transaction, statement time only), a fenced empty publish and the
// closure, over n iterations. Each iteration opens a fresh round with a
// two-unit plan.
type writeTimings struct {
	Planning, Child, Settle, Publish, Closure [2]time.Duration // p50, p95
	// RoundTrip is one "SELECT 1" per iteration: the transport floor every
	// statement pays (dockertest port forwarding through the Colima VM).
	RoundTrip [2]time.Duration
}

func writePath(t *testing.T, gdb *gorm.DB, acc models.CloudAccount, n int) writeTimings {
	t.Helper()
	ctx := context.Background()
	repo := runs.NewRepo(gdb)
	sc := account.CaptureScope(acc)
	region := acc.EnabledRegions[0]
	unitA := unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: region, Region: region}
	unitB := unitspec.Unit{Provider: "aws", ResourceType: "database", LocationType: "region", Location: region, Region: region}
	plan := []string{unitspec.Element(unitB), unitspec.Element(unitA)}
	sort.Strings(plan)
	var planning, child, settle, publish, closure, roundTrip []time.Duration
	for i := 0; i < n; i++ {
		start := time.Now()
		require.NoError(t, gdb.Exec(`SELECT 1`).Error)
		roundTrip = append(roundTrip, time.Since(start))

		start = time.Now()
		head, err := repo.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: acc.ID, Provider: "aws", ScopeRevision: acc.ScopeRevision, Trigger: "manual", Timeout: 15 * time.Minute})
		planning = append(planning, time.Since(start))
		require.NoError(t, err)
		require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error { return repo.FinishPlanningSuccessTx(ctx, tx, head.ID, plan) }))

		req := runs.UnitRequest{ParentRunID: head.ID, CloudAccountID: acc.ID, Provider: "aws", ScopeRevision: acc.ScopeRevision, ResourceType: "instance", LocationType: "region", Location: region, Region: region, Trigger: "manual"}
		start = time.Now()
		runA, err := repo.InsertUnit(ctx, req)
		child = append(child, time.Since(start))
		require.NoError(t, err)

		tx := gdb.Begin()
		require.NoError(t, tx.Error)
		start = time.Now()
		err = repo.FinishUnitSuccessTx(ctx, tx, runA.ID, runA.Attempt, 0, 0)
		settle = append(settle, time.Since(start))
		require.NoError(t, err)
		require.NoError(t, tx.Commit().Error)

		req.ResourceType = "database"
		runB, err := repo.InsertUnit(ctx, req)
		require.NoError(t, err)
		unit := assetsync.Unit{Key: "database/" + region, ResourceType: "database", LocationType: "region", Location: region, Region: region, Scope: sc, Attempt: runB.Attempt, SweepAt: runB.StartedAt}
		snap := assetsync.Snapshot{Complete: true, Attempt: runB.Attempt, SweepAt: runB.StartedAt, Publish: func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
			deleted, err := assetsync.UpsertDatabasesTx(ctx, tx, acc.ID, region, runB.StartedAt, nil)
			return assetsync.Stats{SoftDeleted: deleted}, err
		}}
		start = time.Now()
		_, err = assetsync.PublishSnapshot(ctx, gdb, assetsync.PublishDeps{Runs: repo}, unit, snap, assetsync.Settlement{RunID: runB.ID, Attempt: runB.Attempt, SweepAt: runB.StartedAt})
		publish = append(publish, time.Since(start))
		require.NoError(t, err)

		start = time.Now()
		outcome, err := repo.CloseRound(ctx, head.ID, runs.StopNone)
		closure = append(closure, time.Since(start))
		require.NoError(t, err)
		require.Equal(t, runs.OutcomeApplied, outcome)
	}
	var w writeTimings
	w.Planning[0], w.Planning[1] = quantiles(planning)
	w.Child[0], w.Child[1] = quantiles(child)
	w.Settle[0], w.Settle[1] = quantiles(settle)
	w.Publish[0], w.Publish[1] = quantiles(publish)
	w.Closure[0], w.Closure[1] = quantiles(closure)
	w.RoundTrip[0], w.RoundTrip[1] = quantiles(roundTrip)
	return w
}

// writeBudgetEnforced: the < 1 ms write budgets are a few database round
// trips each, so the race detector's instrumentation of the driver is a
// visible share of them. They fail the test only in instrumentation-free
// builds (the published run), and only on p50: p95 tails track the
// client-to-database transport (dockertest through the Colima VM) and are
// reported, never enforced. -race runs report both.
const writeBudgetEnforced = !raceEnabled

// reportWritePath logs the timings and, when enforceBudget is set, fails
// when the p50 of planning insert, child insert or settlement is not below
// the < 1 ms spec budget; p95 is reported only. The closure is reported
// against the plan's own < 1 ms target and the fenced empty publish for
// reference; neither fails the test.
func reportWritePath(t *testing.T, rep *report, label string, w writeTimings, enforceBudget bool) {
	t.Helper()
	gate := func(name string, q [2]time.Duration, enforce bool) {
		verdict := "within"
		if q[0] >= writeBudget {
			verdict = "OVER"
			if enforce && enforceBudget {
				t.Errorf("%s %s: p50 %s is not below %s", label, name, ms(q[0]), ms(writeBudget))
			}
		}
		tail := "within"
		if q[1] >= writeBudget {
			tail = "over"
		}
		rep.printf("- %s: p50 %s (%s < 1 ms), p95 %s (%s, reported only)", name, ms(q[0]), verdict, ms(q[1]), tail)
	}
	rep.printf("\n## Write path: %s (%d iterations, race detector %v)\n", label, iterations, raceEnabled)
	rep.printf("- transport floor, one SELECT 1 round trip (reference): p50 %s, p95 %s", ms(w.RoundTrip[0]), ms(w.RoundTrip[1]))
	gate("planning insert", w.Planning, true)
	gate("child insert (admission guard)", w.Child, true)
	gate("settlement (guarded unit success, in transaction)", w.Settle, true)
	gate("closure (plan target, not a spec budget)", w.Closure, false)
	rep.printf("- fenced empty publish (scope lock, fence, verify, advance, settlement, commit; reference): p50 %s, p95 %s", ms(w.Publish[0]), ms(w.Publish[1]))
}

func TestPerfFenceAdmissionSettlement(t *testing.T) {
	requirePerf(t)
	gdb, accounts := roundsDB(t)
	rep := newReport(t, "fence-admission-settlement")
	writePath(t, gdb, accounts[1], 5) // warm-up
	reportWritePath(t, rep, "final 00027, rounds dataset (3.46 M children)", writePath(t, gdb, accounts[1], iterations), writeBudgetEnforced)
}

// timeReap runs one ReapExpired call and returns its duration and counts.
func timeReap(t *testing.T, repo *runs.Repo) (time.Duration, runs.ReapResult) {
	t.Helper()
	start := time.Now()
	res, err := repo.ReapExpired(context.Background())
	d := time.Since(start)
	require.NoError(t, err)
	return d, res
}

func TestPerfReapAndPrune(t *testing.T) {
	requirePerf(t)
	gdb, _ := roundsDB(t)
	rep := newReport(t, "reap-and-prune")
	repo := runs.NewRepo(gdb)
	ctx := context.Background()

	// Probe: nothing to reap. Both passes run one empty batch each.
	var probe []time.Duration
	for i := 0; i < iterations; i++ {
		d, res := timeReap(t, repo)
		require.Zero(t, res.Runs+res.Heads, "the fixture has nothing to reap")
		probe = append(probe, d)
	}
	pp50, pp95 := quantiles(probe)
	rep.printf("## Reaper (%d iterations)\n", iterations)
	rep.printf("- probe, nothing to reap (pass 1 + pass 2 empty batches): p50 %s, p95 %s", ms(pp50), ms(pp95))

	// Pass 1: 500 expired running children of closed rounds (stragglers).
	var stragglers []uint64
	require.NoError(t, gdb.Raw(`SELECT c.id FROM assets_sync_runs c JOIN assets_sync_runs h ON h.id = c.parent_run_id
WHERE h.closed_at IS NOT NULL AND c.status = 'success' AND c.expires_at < now() - interval '1 hour' ORDER BY c.id DESC LIMIT ?`, runs.ReapBatch).Scan(&stragglers).Error)
	require.Len(t, stragglers, runs.ReapBatch)
	var pass1 []time.Duration
	for i := 0; i < iterations; i++ {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET status = 'running', finished_at = NULL, error_code = 0, error = '' WHERE id IN ?`, stragglers).Error)
		d, res := timeReap(t, repo)
		require.Equal(t, runs.ReapResult{Runs: runs.ReapBatch}, res)
		pass1 = append(pass1, d)
	}
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET status = 'success', finished_at = started_at + interval '2 seconds', error_code = 0, error = '' WHERE id IN ?`, stragglers).Error)
	p50, p95 := quantiles(pass1)
	rep.printf("- pass 1, one batch of %d expired running rows (+ empty probes): p50 %s, p95 %s; batch (lock hold) ≈ p50 %s", runs.ReapBatch, ms(p50), ms(p95), ms(p50-pp50))

	// Pass 2: 500 expired open successful heads without running children,
	// taken from the newest closed rounds so the id-ordered scan is longest.
	var openHeads []uint64
	require.NoError(t, gdb.Raw(`SELECT id FROM assets_sync_runs WHERE resource_type = 'planning' AND status = 'success' AND closed_at IS NOT NULL
  AND expires_at < now() - interval '1 hour' ORDER BY id DESC LIMIT ?`, runs.ReapBatch).Scan(&openHeads).Error)
	require.Len(t, openHeads, runs.ReapBatch)
	// Reopening clears the stored final counts too (a closed head stores
	// all of them or none, ck_assets_sync_run_final); the reaper's closure
	// stores them again.
	const reopenHeads = `UPDATE assets_sync_runs SET closed_at = NULL, close_reason = NULL,
  final_planned = NULL, final_succeeded = NULL, final_empty = NULL, final_failed = NULL, final_interrupted = NULL, final_omitted = NULL
WHERE id IN ?`
	var pass2 []time.Duration
	for i := 0; i < iterations; i++ {
		require.NoError(t, gdb.Exec(reopenHeads, openHeads).Error)
		d, res := timeReap(t, repo)
		require.Equal(t, runs.ReapResult{Heads: runs.ReapBatch}, res)
		pass2 = append(pass2, d)
	}
	p50, p95 = quantiles(pass2)
	rep.printf("- pass 2, one batch of %d expired open heads (+ empty probes): p50 %s, p95 %s; batch (lock hold) ≈ p50 %s", runs.ReapBatch, ms(p50), ms(p95), ms(p50-pp50))
	require.NoError(t, gdb.Exec(reopenHeads, openHeads).Error)
	expired, expiredArgs := "COALESCE(r.expires_at, r.started_at + make_interval(secs => ?)) <= clock_timestamp()", []any{runs.DefaultLegacyBound.Seconds()}
	rep.plan("reaper pass 1 select (500 eligible)", explain(t, gdb, `SELECT r.id FROM assets_sync_runs r
WHERE r.status = 'running' AND (`+expired+`) ORDER BY r.id LIMIT 500 FOR UPDATE OF r SKIP LOCKED`, expiredArgs...))
	pass2SQL := `SELECT r.id FROM assets_sync_runs r
WHERE r.resource_type = 'planning' AND r.status = 'success' AND r.planned_units IS NOT NULL AND r.closed_at IS NULL AND (` + expired + `)
  AND NOT EXISTS (SELECT 1 FROM assets_sync_runs c WHERE c.parent_run_id = r.id AND c.status = 'running')
ORDER BY r.id LIMIT 500 FOR UPDATE OF r SKIP LOCKED`
	rep.plan("reaper pass 2 select (500 eligible)", explain(t, gdb, pass2SQL, expiredArgs...))
	// Close them again through the reaper (storing the final counts), then
	// restore the fixture's closure time and reason.
	_, res := timeReap(t, repo)
	require.Equal(t, runs.ReapResult{Heads: runs.ReapBatch}, res)
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET closed_at = started_at + interval '3 minutes', close_reason = 'completed' WHERE id IN ?`, openHeads).Error)
	rep.plan("reaper pass 2 select (probe, none eligible)", explain(t, gdb, pass2SQL, expiredArgs...))

	// Prune: 500 closed rounds made 100 days old (heads and children), staged
	// so every iteration restores them outside the timing. Retention 91 days
	// keeps the rest of the 90-day fixture out of reach for the whole run.
	const retention = 91
	var oldRoots []uint64
	require.NoError(t, gdb.Raw(`SELECT id FROM assets_sync_runs WHERE resource_type = 'planning' AND closed_at IS NOT NULL ORDER BY id LIMIT ?`, runs.PruneBatch).Scan(&oldRoots).Error)
	require.Len(t, oldRoots, runs.PruneBatch)
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET started_at = started_at - interval '100 days', finished_at = finished_at - interval '100 days',
  closed_at = closed_at - interval '100 days', expires_at = expires_at - interval '100 days'
WHERE id IN ? OR parent_run_id IN ?`, oldRoots, oldRoots).Error)
	require.NoError(t, gdb.Exec(`DROP TABLE IF EXISTS perf_prune_stage`).Error)
	require.NoError(t, gdb.Exec(`CREATE TABLE perf_prune_stage AS SELECT * FROM assets_sync_runs WHERE id IN ? OR parent_run_id IN ?`, oldRoots, oldRoots).Error)
	var staged int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM perf_prune_stage`).Scan(&staged).Error)
	pruneProbe := func() time.Duration {
		start := time.Now()
		n, err := repo.Prune(ctx, retention)
		d := time.Since(start)
		require.NoError(t, err)
		require.Zero(t, n)
		return d
	}
	var prune []time.Duration
	for i := 0; i < iterations; i++ {
		start := time.Now()
		n, err := repo.Prune(ctx, retention)
		prune = append(prune, time.Since(start))
		require.NoError(t, err)
		require.Equal(t, int64(runs.PruneBatch), n)
		require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_runs SELECT * FROM perf_prune_stage`).Error)
	}
	p50, p95 = quantiles(prune)
	rep.printf("\n## Prune (%d iterations, retention %d days)\n", iterations, retention)
	rep.printf("- one batch of %d roots (%d rows with children; + empty rounds and legacy probes): p50 %s, p95 %s", runs.PruneBatch, staged, ms(p50), ms(p95))
	rounds := `WITH roots AS (
  SELECT h.id FROM assets_sync_runs h
  WHERE h.resource_type = 'planning' AND h.parent_run_id IS NULL AND h.closed_at IS NOT NULL AND h.round_version IS NOT NULL
    AND h.started_at < clock_timestamp() - make_interval(days => ?)
    AND NOT EXISTS (SELECT 1 FROM assets_sync_runs c WHERE c.parent_run_id = h.id AND c.status = 'running')
    AND GREATEST(h.started_at, (SELECT max(c.started_at) FROM assets_sync_runs c WHERE c.parent_run_id = h.id))
        < clock_timestamp() - make_interval(days => ?)
    AND (h.status = 'skipped' OR EXISTS (SELECT 1 FROM assets_sync_runs n
      WHERE n.cloud_account_id = h.cloud_account_id AND n.resource_type = 'planning' AND n.parent_run_id IS NULL
        AND n.status <> 'skipped' AND n.round_version IS NOT NULL AND n.id > h.id))
  ORDER BY h.id LIMIT ? FOR UPDATE OF h SKIP LOCKED)
DELETE FROM assets_sync_runs d USING roots WHERE d.id = roots.id`
	legacy := `WITH old AS (
  SELECT l.id FROM assets_sync_runs l
  WHERE l.round_version IS NULL AND l.status <> 'running'
    AND l.started_at < clock_timestamp() - make_interval(days => ?)
    AND NOT (l.resource_type = 'planning' AND l.parent_run_id IS NULL AND l.status <> 'skipped'
      AND NOT EXISTS (SELECT 1 FROM assets_sync_runs n
      WHERE n.cloud_account_id = l.cloud_account_id AND n.resource_type = 'planning' AND n.parent_run_id IS NULL
        AND n.status <> 'skipped' AND (n.round_version IS NOT NULL OR n.id > l.id)))
  ORDER BY l.id LIMIT ? FOR UPDATE OF l SKIP LOCKED)
DELETE FROM assets_sync_runs d USING old WHERE d.id = old.id`
	rep.plan("prune rounds branch (500 eligible; rolled back)", explain(t, gdb, rounds, retention, retention, runs.PruneBatch))
	start := time.Now()
	batchTx := gdb.Exec(rounds, retention, retention, runs.PruneBatch)
	batch := time.Since(start)
	require.NoError(t, batchTx.Error)
	require.Equal(t, int64(runs.PruneBatch), batchTx.RowsAffected)
	rep.printf("- rounds branch batch statement alone (lock hold of one batch): %s", ms(batch))
	var probes []time.Duration
	for i := 0; i < iterations; i++ {
		probes = append(probes, pruneProbe())
	}
	p50, p95 = quantiles(probes)
	rep.printf("- probe, nothing eligible (rounds + legacy branches): p50 %s, p95 %s", ms(p50), ms(p95))
	rep.plan("prune rounds branch (probe, none eligible)", explain(t, gdb, rounds, retention, retention, runs.PruneBatch))
	rep.plan("prune legacy branch (probe, none eligible)", explain(t, gdb, legacy, retention, runs.PruneBatch))
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_runs SELECT * FROM perf_prune_stage`).Error)
	require.NoError(t, gdb.Exec(`DROP TABLE perf_prune_stage`).Error)
}
