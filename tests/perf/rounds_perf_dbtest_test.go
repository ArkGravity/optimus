//go:build dbtest

package perf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
// regions × the model's resource types (20 units per round in model20, 25
// in model25), 96 rounds/day over 90 days (roundsPerAcct).
const (
	roundAccounts  = 20
	roundBudget    = 100 * time.Millisecond
	writeBudget    = time.Millisecond
	plannedBudgetB = 200 * 1000 * 1000 // 200 MB, decimal (spec §Resolved decisions)
)

// roundsFixture is one model's shared rounds dataset: seeding millions of
// children once keeps the harness within its time budget.
type roundsFixture struct {
	once     gosync.Once
	gdb      *gorm.DB
	teardown func()
	accounts []models.CloudAccount
}

// roundsFixtures holds the fixtures by roundModel.key(); TestMain tears
// them down.
var roundsFixtures = struct {
	mu gosync.Mutex
	m  map[string]*roundsFixture
}{m: map[string]*roundsFixture{}}

func TestMain(m *testing.M) {
	code := m.Run()
	roundsFixtures.mu.Lock()
	for _, f := range roundsFixtures.m {
		if f.teardown != nil {
			f.teardown()
		}
	}
	roundsFixtures.mu.Unlock()
	os.Exit(code)
}

// roundsDB returns the shared fixture of model m, seeding it on first use.
// A model with network_edge units first widens the run CHECK on its own
// database (widenRunCheckForProbe; a no-op once 00030 is installed).
func roundsDB(t *testing.T, m roundModel) (*gorm.DB, []models.CloudAccount) {
	t.Helper()
	roundsFixtures.mu.Lock()
	f, ok := roundsFixtures.m[m.key()]
	if !ok {
		f = &roundsFixture{}
		roundsFixtures.m[m.key()] = f
	}
	roundsFixtures.mu.Unlock()
	f.once.Do(func() {
		gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
		f.teardown = teardown
		f.gdb = gdb.Session(&gorm.Session{Logger: logger.Discard})
		if slices.Contains(m.Types, "network_edge") {
			widenRunCheckForProbe(t, f.gdb)
		}
		start := time.Now()
		f.accounts = seedRounds(t, f.gdb, m)
		t.Logf("rounds fixture %s seeded in %s", m.key(), time.Since(start).Round(time.Second))
	})
	if f.gdb == nil || len(f.accounts) == 0 {
		t.Fatalf("rounds fixture %s unavailable", m.key())
	}
	return f.gdb, f.accounts
}

// runResourceTypes00030 is the run CHECK's value list after migration 00030.
const runResourceTypes00030 = `'instance','network','database','security_group','subnet','firewall','planning','network_edge','route'`

// widenRunCheckForProbe re-creates ck_assets_sync_run_resource_type with
// the 00030 list on this fixture database only, when the installed
// definition lacks 'network_edge'. It registers nothing in the application.
func widenRunCheckForProbe(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	var def string
	require.NoError(t, gdb.Raw(`SELECT pg_get_constraintdef(oid) FROM pg_constraint
WHERE conrelid = 'assets_sync_runs'::regclass AND conname = 'ck_assets_sync_run_resource_type'`).Scan(&def).Error)
	require.NotEmpty(t, def, "run resource-type CHECK missing")
	if strings.Contains(def, "'network_edge'") {
		return
	}
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type`).Error; err != nil {
			return err
		}
		return tx.Exec(`ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN (` + runResourceTypes00030 + `))`).Error
	}))
}

// plannedElements is every account's sorted plan of model m.
func plannedElements(m roundModel) []string {
	var out []string
	for _, rt := range m.Types {
		for _, r := range regions {
			out = append(out, unitspec.Element(unitspec.Unit{Provider: "aws", ResourceType: rt, LocationType: "region", Location: r, Region: r}))
		}
	}
	sort.Strings(out)
	return out
}

// seedRounds writes the rounds model of m (see insertRounds) for 20 new
// accounts.
func seedRounds(t *testing.T, gdb *gorm.DB, m roundModel) []models.CloudAccount {
	key := dbtest.SeedCloudKey(t, gdb, "perf-key")
	accounts := make([]models.CloudAccount, 0, roundAccounts)
	for i := 0; i < roundAccounts; i++ {
		accounts = append(accounts, *dbtest.SeedCloudAccount(t, gdb, key.ID, fmt.Sprintf("perf-account-%02d", i), regions...))
	}
	insertRounds(t, gdb, m, accountIDsOf(accounts))
	return accounts
}

func accountIDsOf(accounts []models.CloudAccount) []uint64 {
	ids := make([]uint64, 0, len(accounts))
	for _, a := range accounts {
		ids = append(ids, a.ID)
	}
	return ids
}

// insertRounds writes model m's rounds for the given existing accounts into
// an empty assets_sync_runs, self-checks them against expectRounds, then
// vacuums, analyses and checkpoints. The account IDs are bound as one
// bigint[] array value.
//
// Heads: 172,800 planning heads (every 15 minutes over 90 days, admission
// order = age). IDs are explicit so each head is followed by its own
// children (head id (row_number - 1) * stride + 1, children at head id + 1 +
// unit), as the engine's admission order interleaves them; seeding all heads
// before all children would put millions of children ahead of every head in
// id order. About 1 in 53 heads failed planning (no plan, no children); the
// newest head of every fourth account is still running (10 children
// succeeded, one running, the rest pending, expiry 6 h ahead so the fixture
// stays stable for the whole run); every other head is closed 'completed'.
// Children fail where (head id + unit) % 97 = 1 and are interrupted (failed
// 43211) where, otherwise, (head id + unit) % 89 = 3; 1 in 5 successes is
// empty. Closed heads carry the final counts their closure would store (zero
// for failed planning), computed from the same child rule. Whether a head is
// planned comes from its kind (stored as status <> 'failed'), never from
// planned_units, so the counts do not depend on the plan's storage layout.
func insertRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64) {
	require.NotEmpty(t, accountIDs)
	require.Equal(t, "inline", m.Layout, "only the inline plan layout is seeded here")
	units, stride := m.units(), m.stride()
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (id, cloud_account_id, provider, location_type, location, region, scope_revision, resource_type,
  started_at, finished_at, status, error_code, error, trigger, expires_at, closed_at, close_reason, round_version, planned_units,
  final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted)
SELECT x.id, x.cloud_account_id, x.provider, x.location_type, x.location, x.region, x.scope_revision, x.resource_type,
  x.started_at, x.finished_at, x.status, x.error_code, x.error, x.trigger, x.expires_at, x.closed_at, x.close_reason,
  x.round_version, x.planned_units,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN NOT x.planned THEN 0 ELSE ?::int END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN NOT x.planned THEN 0 ELSE ?::int - fc.failed - fc.interrupted END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN NOT x.planned THEN 0 ELSE fc.empty END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN NOT x.planned THEN 0 ELSE fc.failed END,
  CASE WHEN x.closed_at IS NULL THEN NULL WHEN NOT x.planned THEN 0 ELSE fc.interrupted END,
  CASE WHEN x.closed_at IS NULL THEN NULL ELSE 0 END
FROM (
SELECT (row_number() OVER (ORDER BY g DESC, a.id) - 1) * ?::bigint + 1 AS id, a.id AS cloud_account_id,
  'aws' AS provider, 'global' AS location_type, 'global' AS location, '' AS region, a.scope_revision, 'planning' AS resource_type,
  s.t AS started_at, s.t + interval '5 seconds' AS finished_at,
  CASE WHEN k.kind = 'fail' THEN 'failed' ELSE 'success' END AS status,
  CASE WHEN k.kind = 'fail' THEN 43204 ELSE 0 END AS error_code,
  CASE WHEN k.kind = 'fail' THEN 'planning failed' ELSE '' END AS error,
  'cron' AS trigger,
  CASE WHEN k.kind = 'run' THEN now() + interval '6 hours' ELSE s.t + interval '16 minutes' END AS expires_at,
  CASE k.kind WHEN 'run' THEN NULL WHEN 'fail' THEN s.t + interval '5 seconds' ELSE s.t + interval '3 minutes' END AS closed_at,
  CASE k.kind WHEN 'run' THEN NULL WHEN 'fail' THEN 'planning_failed' ELSE 'completed' END AS close_reason,
  1 AS round_version,
  CASE WHEN k.kind = 'fail' THEN NULL ELSE ?::text[] END AS planned_units,
  k.kind <> 'fail' AS planned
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
                    FROM generate_series(0, ?::int - 1) u) fc
ORDER BY x.id`, units, units, stride, pgArray(plannedElements(m)), roundsPerAcct-1, "{"+joinIDs(accountIDs)+"}", units).Error)
	// Statistics on the heads keep the child insert's plan stable.
	require.NoError(t, gdb.Exec("ANALYZE assets_sync_runs").Error)
	// Children of every planned head (stored status <> 'failed'): unit u is
	// (type index) * regions + (region index), in m.Types order.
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
CROSS JOIN LATERAL (SELECT ((rt.ti - 1) * ?::int + r.ri - 1)::int AS u) u
CROSS JOIN LATERAL (SELECT CASE WHEN h.closed_at IS NULL THEN CASE WHEN u.u < 10 THEN 'success' WHEN u.u = 10 THEN 'running' END
                               WHEN (h.id + u.u) % 97 = 1 THEN 'failed'
                               WHEN (h.id + u.u) % 89 = 3 THEN 'interrupted' ELSE 'success' END AS s) st
WHERE h.resource_type = 'planning' AND h.parent_run_id IS NULL AND h.status <> 'failed' AND st.s IS NOT NULL
ORDER BY h.id, u.u`, pgArray(regions), pgArray(m.Types), len(regions)).Error)
	selfCheckRounds(t, gdb, m, accountIDs)
	require.NoError(t, gdb.Exec(`SELECT setval('assets_sync_runs_id_seq', (SELECT max(id) FROM assets_sync_runs))`).Error)
	require.NoError(t, gdb.Exec("VACUUM ANALYZE assets_sync_runs").Error)
	require.NoError(t, gdb.Exec("ANALYZE cloud_accounts").Error)
	// Flush the seed load so its checkpoint does not land inside timings.
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
}

// selfCheckRounds verifies the seeded rounds before they are vacuumed:
// stored finals agree with the children, the population equals the Go
// oracle, every planned head plans units distinct identities, every
// completed planned head has units children, and failed planning stores no
// plan. Planned-ness is the stored status (status <> 'failed').
func selfCheckRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64) {
	t.Helper()
	units := m.units()
	const heads = `h.resource_type = 'planning' AND h.parent_run_id IS NULL`
	var mismatched int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE c.status = 'success') AS succeeded,
    count(*) FILTER (WHERE c.status = 'success' AND c.items_seen = 0) AS empty,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code <> 43211) AS failed,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code = 43211) AS interrupted, count(*) AS children
  FROM assets_sync_runs c WHERE c.parent_run_id = h.id) n ON true
CROSS JOIN LATERAL (SELECT CASE WHEN h.status <> 'failed' THEN ?::int ELSE 0 END AS planned) p
WHERE `+heads+` AND h.closed_at IS NOT NULL
  AND (h.final_planned, h.final_succeeded, h.final_empty, h.final_failed, h.final_interrupted, h.final_omitted)
      IS DISTINCT FROM (p.planned, n.succeeded::int, n.empty::int, n.failed::int,
                        n.interrupted::int, (p.planned - n.children)::int)`, units).Scan(&mismatched).Error)
	require.Zero(t, mismatched, "fixture final counts disagree with children")

	exp := expectRounds(m, accountIDs)
	var got struct{ Heads, PlannedHeads, FailedHeads, OpenHeads, Children, CompletedPlanned int64 }
	require.NoError(t, gdb.Raw(`SELECT
  count(*) FILTER (WHERE `+heads+`) AS heads,
  count(*) FILTER (WHERE `+heads+` AND h.status <> 'failed') AS planned_heads,
  count(*) FILTER (WHERE `+heads+` AND h.status = 'failed') AS failed_heads,
  count(*) FILTER (WHERE `+heads+` AND h.closed_at IS NULL) AS open_heads,
  count(*) FILTER (WHERE h.parent_run_id IS NOT NULL) AS children,
  count(*) FILTER (WHERE `+heads+` AND h.status <> 'failed' AND h.closed_at IS NOT NULL) AS completed_planned
FROM assets_sync_runs h`).Scan(&got).Error)
	require.Equal(t, exp.Heads, got.Heads, "heads")
	require.Equal(t, exp.PlannedHeads, got.PlannedHeads, "planned heads")
	require.Equal(t, exp.FailedHeads, got.FailedHeads, "failed heads")
	require.Equal(t, exp.OpenHeads, got.OpenHeads, "open heads")
	require.Equal(t, exp.Children, got.Children, "children")
	require.Equal(t, exp.CompletedPlanned, got.CompletedPlanned, "completed planned heads")

	var badPlans int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
WHERE `+heads+` AND h.status <> 'failed'
  AND (SELECT count(DISTINCT split_part(e, '/', 1) || '/' || split_part(e, '/', 2) || '/' || split_part(e, '/', 3))
       FROM unnest(h.planned_units) e) <> ?`, units).Scan(&badPlans).Error)
	require.Zero(t, badPlans, "planned heads without exactly %d distinct identities", units)

	var shortRounds int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
LEFT JOIN (SELECT parent_run_id, count(*) AS n FROM assets_sync_runs WHERE parent_run_id IS NOT NULL GROUP BY parent_run_id) c
  ON c.parent_run_id = h.id
WHERE `+heads+` AND h.status <> 'failed' AND h.closed_at IS NOT NULL AND COALESCE(c.n, 0) <> ?`, units).Scan(&shortRounds).Error)
	require.Zero(t, shortRounds, "completed planned heads without %d children", units)

	var failedWithPlan int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
WHERE `+heads+` AND h.status = 'failed' AND h.planned_units IS NOT NULL`).Scan(&failedWithPlan).Error)
	require.Zero(t, failedWithPlan, "failed-planning heads store a plan")
}

type relSizes struct {
	Heap, Toast, Indexes, Planned, Rows, Heads, Children, PlannedHeads int64
}

// runSizes reads the run table's sizes; Planned is
// sum(pg_column_size(planned_units)) over the PlannedHeads rows that store
// a plan.
func runSizes(t *testing.T, gdb *gorm.DB) relSizes {
	t.Helper()
	var s relSizes
	require.NoError(t, gdb.Raw(`SELECT pg_relation_size('assets_sync_runs') AS heap,
  COALESCE((SELECT pg_total_relation_size(reltoastrelid) FROM pg_class WHERE oid = 'assets_sync_runs'::regclass AND reltoastrelid <> 0), 0) AS toast,
  pg_indexes_size('assets_sync_runs') AS indexes,
  (SELECT COALESCE(sum(pg_column_size(planned_units)), 0) FROM assets_sync_runs) AS planned,
  (SELECT count(*) FROM assets_sync_runs) AS rows,
  (SELECT count(*) FROM assets_sync_runs WHERE resource_type = 'planning') AS heads,
  (SELECT count(*) FROM assets_sync_runs WHERE parent_run_id IS NOT NULL) AS children,
  (SELECT count(*) FROM assets_sync_runs WHERE planned_units IS NOT NULL) AS planned_heads`).Scan(&s).Error)
	return s
}

// planStorage is the plan column's byte sum and the rows that store a plan.
func planStorage(t *testing.T, tx *gorm.DB) (bytes, heads int64) {
	t.Helper()
	var r struct{ Bytes, Heads int64 }
	require.NoError(t, tx.Raw(`SELECT COALESCE(sum(pg_column_size(planned_units)), 0) AS bytes,
  count(*) FILTER (WHERE planned_units IS NOT NULL) AS heads FROM assets_sync_runs`).Scan(&r).Error)
	return r.Bytes, r.Heads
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

// TestPerfRoundsStorage is the PR 4 rounds-storage decision: it measures
// the inline plan storage of the 20-unit (1B reference) and 25-unit models,
// and on model25 the plan-every-head probe (variant B) that decides between
// planned_units and assets_sync_plans. It reports; it never fails on size.
func TestPerfRoundsStorage(t *testing.T) {
	requirePerf(t)
	t.Run("model20", func(t *testing.T) { roundsStorage(t, "model20", model20, false) })
	t.Run("model25", func(t *testing.T) {
		// roundsDB widens the run CHECK before seeding (network_edge units).
		roundsStorage(t, "model25", model25, true)
	})
}

func roundsStorage(t *testing.T, name string, m roundModel, probeB bool) {
	gdb, accounts := roundsDB(t, m)
	if probeB {
		widenRunCheckForProbe(t, gdb) // no-op: already widened at seed time
	}
	rep := newReport(t, "rounds-storage-"+name)
	exp := expectRounds(m, accountIDsOf(accounts))

	s := runSizes(t, gdb)
	require.Equal(t, exp.Heads, s.Heads)
	require.Equal(t, exp.Children, s.Children)
	require.Equal(t, exp.PlannedHeads, s.PlannedHeads, "variant A: every planned head stores its plan, failed planning none")
	rep.printf("## Rounds storage, %s (%d units per round, planned_units layout)\n", name, m.units())
	rep.printf("rows %d (heads %d, children %d; planned heads %d, failed-planning heads %d)", s.Rows, s.Heads, s.Children, s.PlannedHeads, exp.FailedHeads)
	rep.printf("assets_sync_runs: heap %d B (%s), TOAST %d B (%s), indexes %d B (%s), total %d B (%s)",
		s.Heap, mib(s.Heap), s.Toast, mib(s.Toast), s.Indexes, mib(s.Indexes), s.Heap+s.Toast+s.Indexes, mib(s.Heap+s.Toast+s.Indexes))
	rep.printf("variant A (failed planning stores no plan): sum(pg_column_size(planned_units)) %d B (%s), %.1f%% of heap+TOAST, %.1f B per planned head (%d)",
		s.Planned, mib(s.Planned), 100*float64(s.Planned)/float64(s.Heap+s.Toast), float64(s.Planned)/float64(max(1, s.PlannedHeads)), s.PlannedHeads)
	var idx []struct {
		Name string
		Size int64
	}
	require.NoError(t, gdb.Raw(`SELECT indexrelid::regclass::text AS name, pg_relation_size(indexrelid) AS size
FROM pg_index WHERE indrelid = 'assets_sync_runs'::regclass ORDER BY 2 DESC, 1`).Scan(&idx).Error)
	for _, i := range idx {
		rep.printf("- index %s: %d B (%s)", i.Name, i.Size, mib(i.Size))
	}

	timeRoundsReads(t, gdb, rep, m, accounts, exp)

	if probeB {
		variantB(t, gdb, rep, m, exp, s.Planned, s.PlannedHeads)
	}
}

// variantB measures the plan-only size probe: inside one transaction that
// is rolled back, every failed-planning head gets the same plan, so every
// head stores one. B decides the layout (strictly greater than 200,000,000 B
// triggers assets_sync_plans).
func variantB(t *testing.T, gdb *gorm.DB, rep *report, m roundModel, exp roundExpect, a, aHeads int64) {
	t.Helper()
	require.Positive(t, exp.FailedHeads)
	tx := gdb.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	res := tx.Exec(`UPDATE assets_sync_runs SET planned_units = ?::text[]
WHERE resource_type = 'planning' AND parent_run_id IS NULL AND planned_units IS NULL AND status = 'failed'`, pgArray(plannedElements(m)))
	require.NoError(t, res.Error)
	require.Equal(t, exp.FailedHeads, res.RowsAffected, "variant B plans exactly the failed-planning heads")
	b, bHeads := planStorage(t, tx)
	require.Equal(t, int64(roundAccounts*roundsPerAcct), bHeads, "variant B: every head stores a plan")
	require.Equal(t, exp.Heads, bHeads)
	require.GreaterOrEqual(t, b, a, "variant B stores at least variant A")
	require.NoError(t, tx.Rollback().Error)
	backA, backHeads := planStorage(t, gdb)
	require.Equal(t, aHeads, backHeads, "rollback restores variant A's planned heads")
	require.Equal(t, a, backA, "rollback restores variant A's bytes")

	rep.printf("\n## Variant B (plan-only size probe, rolled back)\n")
	rep.printf("variant B (every head stores the plan): sum(pg_column_size(planned_units)) %d B (%s), %.1f B per planned head (%d)",
		b, mib(b), float64(b)/float64(bHeads), bHeads)
	rep.printf("variant A %d B, variant B %d B, threshold %d B (decimal 200 MB, strictly greater triggers)", a, b, plannedBudgetB)
	if b > plannedBudgetB {
		rep.printf("decision: variant B %d B > %d B → assets_sync_plans (triggered)", b, plannedBudgetB)
	} else {
		rep.printf("decision: variant B %d B ≤ %d B → planned_units stays (not triggered)", b, plannedBudgetB)
	}
}

// roundsCase is one timed rounds read under one scope.
type roundsCase struct {
	Scope string
	Name  string
	// Positive is false only for the denial, which is timed apart and never
	// stands in for a positive case.
	Positive bool
	Call     func() (total int64, n int)
}

// roundsScope is one reader of the spec method (S 2066–2078).
type roundsScope struct {
	name     string
	g        scope.Grants
	positive bool
}

// assertRoundsReads checks, outside any timing, the five reads under every
// spec scope, then returns the timed cases per scope. Totals come from the
// Go oracle exp, never from storage.
func assertRoundsReads(t *testing.T, repo *runs.Repo, m roundModel, accounts []models.CloudAccount, exp roundExpect) []roundsCase {
	t.Helper()
	ctx := context.Background()
	all := []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	// A*: the lowest account ID whose latest head is complete.
	var star uint64
	for _, a := range accounts {
		if exp.Accounts[a.ID].LatestState == "complete" && (star == 0 || a.ID < star) {
			star = a.ID
		}
	}
	require.NotZero(t, star, "%s: no account with a complete latest round", m.key())
	scopes := []roundsScope{
		{name: "System()", g: scope.System(), positive: true},
		{name: "all accounts, four families", g: scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: all}}}, positive: true},
		{name: fmt.Sprintf("A* whole account (account %d, four families)", star), g: scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: star, Families: all}}}, positive: true},
		{name: fmt.Sprintf("A* conditional (instance %s + env=prod, network; denial)", regions[0]), g: scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 3, AccountID: star, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{regions[0]}, TagExact: map[string]string{"env": "prod"}},
			{PolicyID: 4, AccountID: star, Families: []scope.Family{scope.FamilyNetwork}},
		}}},
	}
	type read struct {
		name string
		f    runs.RoundsFilter
	}
	reads := []read{
		{"GET /sync-rounds (all)", runs.RoundsFilter{}},
		{"GET /sync-rounds?latest=true", runs.RoundsFilter{Latest: true}},
		{"GET /sync-rounds?state=partial", runs.RoundsFilter{State: runs.RoundStatePartial}},
		{"GET /sync-rounds?latest=true&state=complete", runs.RoundsFilter{Latest: true, State: runs.RoundStateComplete}},
	}
	whole := func(i int) int64 { return []int64{exp.All, exp.Latest, exp.Partial, exp.LatestComplete}[i] }
	var cases []roundsCase
	for _, sc := range scopes {
		sc := sc
		for i, r := range reads {
			f := r.f
			f.Page, f.Size = 1, 20
			call := func() (int64, int) {
				page, err := repo.Rounds(ctx, sc.g, f)
				require.NoError(t, err)
				return page.Total, len(page.Items)
			}
			total, n := call()
			label := sc.name + ": " + r.name
			switch {
			case !sc.positive:
				require.Zero(t, total, label)
				require.Zero(t, n, label)
			case strings.HasPrefix(sc.name, "A*"):
				switch i {
				case 0:
					require.Equal(t, exp.Accounts[star].Heads, total, label)
					require.Equal(t, 20, n, label)
				case 1, 3:
					require.Equal(t, int64(1), total, label)
					require.Equal(t, 1, n, label)
				case 2:
					// The per-account partial count is not part of the
					// oracle; the read must still be populated.
					require.Positive(t, total, label)
					require.Equal(t, int(min(20, total)), n, label)
				}
			default:
				require.Equal(t, whole(i), total, label)
				require.Equal(t, int(min(20, total)), n, label)
			}
			cases = append(cases, roundsCase{Scope: sc.name, Name: r.name, Positive: sc.positive, Call: call})
		}
		summary := func() (int64, int) {
			sum, err := repo.RoundSummary(ctx, sc.g, "")
			require.NoError(t, err)
			return sum.Accounts, int(sum.Complete)
		}
		sum, err := repo.RoundSummary(ctx, sc.g, "")
		require.NoError(t, err)
		label := sc.name + ": GET /sync-rounds/summary"
		switch {
		case !sc.positive:
			require.Zero(t, sum.Accounts, label)
		case strings.HasPrefix(sc.name, "A*"):
			require.Equal(t, int64(1), sum.Accounts, label)
			require.Equal(t, int64(1), sum.Complete, label)
		default:
			require.Equal(t, int64(len(accounts)), sum.Accounts, label)
			require.Equal(t, exp.Summary.Complete, sum.Complete, label)
			require.Equal(t, exp.Summary.Partial, sum.Partial, label)
			require.Equal(t, exp.Summary.Running, sum.Running, label)
			require.Equal(t, exp.Summary.Failed, sum.Failed, label)
			require.Equal(t, exp.Progress.Succeeded, sum.Progress.Succeeded, label)
			require.Equal(t, exp.Progress.Planned, sum.Progress.Planned, label)
		}
		cases = append(cases, roundsCase{Scope: sc.name, Name: "GET /sync-rounds/summary", Positive: sc.positive, Call: summary})
	}
	return cases
}

// timeRoundsReads asserts the rounds reads (assertRoundsReads), then times
// each under each scope. Statement capture (warm-up call) and EXPLAIN stay
// outside the timed calls. Positive reads are gated at p95 ≤ 100 ms; the
// denial is reported only.
func timeRoundsReads(t *testing.T, gdb *gorm.DB, rep *report, m roundModel, accounts []models.CloudAccount, exp roundExpect) {
	t.Helper()
	capture := &captureLogger{Interface: logger.Discard}
	repo := runs.NewRepo(gdb.Session(&gorm.Session{Logger: capture}))
	cases := assertRoundsReads(t, repo, m, accounts, exp)
	capture.take()
	rep.printf("\n## Rounds reads, %d units (repository call, %d iterations, page size 20, race detector %v)\n", m.units(), iterations, raceEnabled)
	scopeName := ""
	for _, c := range cases {
		if c.Scope != scopeName {
			scopeName = c.Scope
			rep.printf("\n### %s\n", scopeName)
		}
		total, n := c.Call() // warm-up; captures the statements
		statements := dataStatements(capture.take())
		p50, p95 := timeIt(t, iterations, func() { c.Call() })
		capture.take()
		verdict := "within"
		if p95 > roundBudget {
			verdict = "OVER"
			if c.Positive {
				t.Errorf("%s / %s: p95 %s exceeds the %s budget", c.Scope, c.Name, ms(p95), ms(roundBudget))
			}
		}
		if !c.Positive {
			verdict = "denial, reported only; " + verdict
		}
		rep.printf("- %s: total/accounts %d, page/value %d — p50 %s, p95 %s (%s budget %s)", c.Name, total, n, ms(p50), ms(p95), verdict, ms(roundBudget))
		if c.Positive {
			for i, sql := range statements {
				rep.plan(fmt.Sprintf("%s — %s — statement %d", c.Scope, c.Name, i+1), explain(t, gdb, sql))
			}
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
	gdb, accounts := roundsDB(t, model20)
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
	gdb, _ := roundsDB(t, model20)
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
WHERE r.resource_type = 'planning' AND r.status = 'success' AND (r.planned_units IS NOT NULL OR r.plan_id IS NOT NULL) AND r.closed_at IS NULL AND (` + expired + `)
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
