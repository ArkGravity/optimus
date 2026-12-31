//go:build dbtest

package perf

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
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
	// initial is the run table's sizes as TestPerfRoundsStorage first
	// samples them, before any probe (variant B) touches the fixture.
	initial *relSizes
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

// recordInitialSizes keeps s as model m's pre-probe sizes (first call wins).
func recordInitialSizes(m roundModel, s relSizes) {
	roundsFixtures.mu.Lock()
	defer roundsFixtures.mu.Unlock()
	if f := roundsFixtures.m[m.key()]; f != nil && f.initial == nil {
		f.initial = &s
	}
}

// initialSizes returns model m's pre-probe sizes, if recorded.
func initialSizes(m roundModel) (relSizes, bool) {
	roundsFixtures.mu.Lock()
	defer roundsFixtures.mu.Unlock()
	if f := roundsFixtures.m[m.key()]; f != nil && f.initial != nil {
		return *f.initial, true
	}
	return relSizes{}, false
}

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
//
// Layout "inline" stores each planned head's plan in planned_units (valid at
// every head from 00027 on). Layout "plan_id" (00030) first inserts one
// assets_sync_plans row per distinct account plan (every account plans the
// same units, so one row; hash via runs.PlanHash over the canonical plan),
// then the planned heads reference it through plan_id.
func insertRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64) {
	require.NotEmpty(t, accountIDs)
	units, stride := m.units(), m.stride()
	planCol, planExpr, planArg := "planned_units", "?::text[]", any(pgArray(plannedElements(m)))
	switch m.Layout {
	case "inline":
	case "plan_id":
		planCol, planExpr, planArg = "plan_id", "?::bigint", insertPlan(t, gdb, plannedElements(m))
	default:
		t.Fatalf("unknown plan layout %q", m.Layout)
	}
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (id, cloud_account_id, provider, location_type, location, region, scope_revision, resource_type,
  started_at, finished_at, status, error_code, error, trigger, expires_at, closed_at, close_reason, round_version, `+planCol+`,
  final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted)
SELECT x.id, x.cloud_account_id, x.provider, x.location_type, x.location, x.region, x.scope_revision, x.resource_type,
  x.started_at, x.finished_at, x.status, x.error_code, x.error, x.trigger, x.expires_at, x.closed_at, x.close_reason,
  x.round_version, x.`+planCol+`,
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
  CASE WHEN k.kind = 'fail' THEN NULL ELSE `+planExpr+` END AS `+planCol+`,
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
ORDER BY x.id`, units, units, stride, planArg, roundsPerAcct-1, "{"+joinIDs(accountIDs)+"}", units).Error)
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
// plan. Planned-ness is the stored status (status <> 'failed'). Plans are read
// in m's layout: planned_units, or the referenced assets_sync_plans row (the
// plan_id layout also stores no inline plan and exactly one plan row).
func selfCheckRounds(t *testing.T, gdb *gorm.DB, m roundModel, accountIDs []uint64) {
	t.Helper()
	units := m.units()
	planOf, hasPlan := "h.planned_units", "h.planned_units IS NOT NULL"
	if m.Layout == "plan_id" {
		planOf = "(SELECT p.units FROM assets_sync_plans p WHERE p.id = h.plan_id)"
		hasPlan = "(h.planned_units IS NOT NULL OR h.plan_id IS NOT NULL)"
		var inline, plans, unplanned int64
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs WHERE planned_units IS NOT NULL`).Scan(&inline).Error)
		require.Zero(t, inline, "plan_id layout stores no inline plan")
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_plans`).Scan(&plans).Error)
		require.Equal(t, int64(1), plans, "one plan row per distinct account plan")
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
WHERE h.resource_type = 'planning' AND h.parent_run_id IS NULL AND h.status <> 'failed' AND h.plan_id IS NULL`).Scan(&unplanned).Error)
		require.Zero(t, unplanned, "every planned head references the plan row")
	}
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
       FROM unnest(`+planOf+`) e) <> ?`, units).Scan(&badPlans).Error)
	require.Zero(t, badPlans, "planned heads without exactly %d distinct identities", units)

	var shortRounds int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
LEFT JOIN (SELECT parent_run_id, count(*) AS n FROM assets_sync_runs WHERE parent_run_id IS NOT NULL GROUP BY parent_run_id) c
  ON c.parent_run_id = h.id
WHERE `+heads+` AND h.status <> 'failed' AND h.closed_at IS NOT NULL AND COALESCE(c.n, 0) <> ?`, units).Scan(&shortRounds).Error)
	require.Zero(t, shortRounds, "completed planned heads without %d children", units)

	var failedWithPlan int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs h
WHERE `+heads+` AND h.status = 'failed' AND `+hasPlan+``).Scan(&failedWithPlan).Error)
	require.Zero(t, failedWithPlan, "failed-planning heads store a plan")
}

// insertPlan stores units as one assets_sync_plans row (canonical order,
// runs.PlanHash) and returns its ID. The hash is bound in a SELECT list:
// GORM expands a []byte placeholder that directly follows "(".
func insertPlan(t *testing.T, gdb *gorm.DB, units []string) int64 {
	t.Helper()
	canonical, err := runs.CanonicalPlan(units)
	require.NoError(t, err)
	var id int64
	require.NoError(t, gdb.Raw(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[] RETURNING id`,
		runs.PlanHash(canonical), models.StringArray(canonical)).Row().Scan(&id))
	return id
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

// reportPlanStorage reports the plan_id layout's storage: the plan table
// (heap, TOAST, indexes, units bytes) and the plan_id index on the runs
// table, as a separate table-and-index footprint that excludes the 8-byte
// plan_id values in the runs heap; beside it the inline planned_units sum of
// the model25 fixture (variant A of the same run). The layouts are compared
// on total storage before any probe: runs heap + TOAST + indexes, plus the
// plan relation once on the plan_id arm. Both fixtures are seeded fresh, so
// this is a seeded comparison: an in-place upgrade does not promise to
// reclaim the inline space immediately.
func reportPlanStorage(t *testing.T, gdb *gorm.DB, rep *report, m roundModel, exp roundExpect, s relSizes) {
	t.Helper()
	var p struct {
		Plans, Heads, Units, Total, Heap, Indexes, PlanIndex int64
	}
	require.NoError(t, gdb.Raw(`SELECT (SELECT count(*) FROM assets_sync_plans) AS plans,
  (SELECT count(*) FROM assets_sync_runs WHERE plan_id IS NOT NULL) AS heads,
  (SELECT COALESCE(sum(pg_column_size(units)), 0) FROM assets_sync_plans) AS units,
  pg_total_relation_size('assets_sync_plans') AS total,
  pg_relation_size('assets_sync_plans') AS heap,
  pg_indexes_size('assets_sync_plans') AS indexes,
  pg_relation_size('idx_assets_sync_runs_plan') AS plan_index`).Scan(&p).Error)
	require.Equal(t, int64(1), p.Plans, "one plan row")
	require.Equal(t, exp.PlannedHeads, p.Heads, "every planned head references the plan")
	inline, preProbe := initialSizes(model25)
	if !preProbe {
		inlineDB, _ := roundsDB(t, model25)
		inline = runSizes(t, inlineDB)
	}
	inlineWhen := map[bool]string{true: "pre-probe", false: "sampled now; model25 subtest did not run first"}[preProbe]
	rep.printf("assets_sync_plans: %d plan (%d units), units bytes %d B, heap %d B, indexes %d B, total (heap + TOAST + indexes) %d B (%s)",
		p.Plans, m.units(), p.Units, p.Heap, p.Indexes, p.Total, mib(p.Total))
	rep.printf("heads referencing a plan: %d; idx_assets_sync_runs_plan %d B (%s), %.1f B per planned head",
		p.Heads, p.PlanIndex, mib(p.PlanIndex), float64(p.PlanIndex)/float64(max(1, p.Heads)))
	rep.printf("plan table and plan index footprint (plan table total + idx_assets_sync_runs_plan; excludes the %d non-null 8-byte plan_id values in the runs heap, %d B before alignment) %d B (%s) vs inline model25 sum(pg_column_size(planned_units)) %d B (%s)",
		p.Heads, 8*p.Heads, p.Total+p.PlanIndex, mib(p.Total+p.PlanIndex), inline.Planned, mib(inline.Planned))
	planTotal := s.Heap + s.Toast + s.Indexes + p.Total
	inlineTotal := inline.Heap + inline.Toast + inline.Indexes
	rep.printf("total storage before any probe (seeded comparison): plan_id runs heap + TOAST + indexes + plan table %d B (%s) vs inline model25 (%s) runs heap + TOAST + indexes %d B (%s); difference %d B (%s)",
		planTotal, mib(planTotal), inlineWhen, inlineTotal, mib(inlineTotal), inlineTotal-planTotal, mib(inlineTotal-planTotal))
	rep.printf("assets_sync_runs heap plan_id %d B (%s) vs inline model25 (%s) %d B (%s); indexes (incl. idx_assets_sync_runs_plan) %d B vs %d B",
		s.Heap, mib(s.Heap), inlineWhen, inline.Heap, mib(inline.Heap), s.Indexes, inline.Indexes)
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
// planned_units and assets_sync_plans. model25PlanID is the decided layout:
// its plan table and plan index beside the inline sum, and its rounds reads
// (the gated arm). It never fails on size.
func TestPerfRoundsStorage(t *testing.T) {
	requirePerf(t)
	t.Run("model20", func(t *testing.T) { roundsStorage(t, "model20", model20, false) })
	t.Run("model25", func(t *testing.T) {
		// roundsDB widens the run CHECK before seeding (network_edge units).
		roundsStorage(t, "model25", model25, true)
	})
	t.Run("model25PlanID", func(t *testing.T) { roundsStorage(t, "model25-plan-id", model25PlanID, false) })
}

func roundsStorage(t *testing.T, name string, m roundModel, probeB bool) {
	gdb, accounts := roundsDB(t, m)
	if probeB {
		widenRunCheckForProbe(t, gdb) // no-op: already widened at seed time
	}
	rep := newReport(t, "rounds-storage-"+name)
	exp := expectRounds(m, accountIDsOf(accounts))

	s := runSizes(t, gdb)
	recordInitialSizes(m, s)
	require.Equal(t, exp.Heads, s.Heads)
	require.Equal(t, exp.Children, s.Children)
	layout := map[string]string{"inline": "planned_units layout", "plan_id": "plan_id layout"}[m.Layout]
	rep.printf("## Rounds storage, %s (%d units per round, %s)\n", name, m.units(), layout)
	rep.printf("rows %d (heads %d, children %d; planned heads %d, failed-planning heads %d)", s.Rows, s.Heads, s.Children, exp.PlannedHeads, exp.FailedHeads)
	rep.printf("assets_sync_runs: heap %d B (%s), TOAST %d B (%s), indexes %d B (%s), total %d B (%s)",
		s.Heap, mib(s.Heap), s.Toast, mib(s.Toast), s.Indexes, mib(s.Indexes), s.Heap+s.Toast+s.Indexes, mib(s.Heap+s.Toast+s.Indexes))
	switch m.Layout {
	case "inline":
		require.Equal(t, exp.PlannedHeads, s.PlannedHeads, "variant A: every planned head stores its plan, failed planning none")
		rep.printf("variant A (failed planning stores no plan): sum(pg_column_size(planned_units)) %d B (%s), %.1f%% of heap+TOAST, %.1f B per planned head (%d)",
			s.Planned, mib(s.Planned), 100*float64(s.Planned)/float64(s.Heap+s.Toast), float64(s.Planned)/float64(max(1, s.PlannedHeads)), s.PlannedHeads)
	case "plan_id":
		require.Zero(t, s.PlannedHeads, "plan_id layout: no inline plan")
		reportPlanStorage(t, gdb, rep, m, exp, s)
	}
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
	// The rolled-back UPDATE left 3,261 dead tuples (and their TOAST); the
	// fixture is reused by the later tests, so reclaim them and refresh the
	// visibility map the index-only rounds reads rely on.
	require.NoError(t, gdb.Exec("VACUUM ANALYZE assets_sync_runs").Error)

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
	// Call runs the read on repo: the statement-capturing repository for the
	// warm-up only, the fixture's discard-logger repository for every timed
	// sample.
	Call func(repo *runs.Repo) (total int64, n int)
}

// roundsScope is one reader of the spec method (S 2066–2078).
type roundsScope struct {
	name     string
	g        scope.Grants
	positive bool
}

// assertRoundsReads checks on repo, outside any timing, the five reads under
// every spec scope, then returns the timed cases per scope. Totals come from
// the Go oracle exp, never from storage.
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
			call := func(repo *runs.Repo) (int64, int) {
				page, err := repo.Rounds(ctx, sc.g, f)
				require.NoError(t, err)
				return page.Total, len(page.Items)
			}
			total, n := call(repo)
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
					require.Equal(t, exp.Accounts[star].Partial, total, label)
					require.Equal(t, int(min(20, total)), n, label)
				}
			default:
				require.Equal(t, whole(i), total, label)
				require.Equal(t, int(min(20, total)), n, label)
			}
			cases = append(cases, roundsCase{Scope: sc.name, Name: r.name, Positive: sc.positive, Call: call})
		}
		summary := func(repo *runs.Repo) (int64, int) {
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
// each under each scope. Only the untimed warm-up call runs on the
// statement-capturing repository; every timed sample runs on plain, the
// fixture's discard-logger repository, so no SQL interpolation or capture
// work lands inside the timer, and the capture buffer must stay empty
// through timing. EXPLAIN also stays outside the timed calls. Positive
// reads are gated at p95 ≤ 100 ms in instrumentation-free runs; under
// -race the figures are informational. The denial is reported only.
func timeRoundsReads(t *testing.T, gdb *gorm.DB, rep *report, m roundModel, accounts []models.CloudAccount, exp roundExpect) {
	t.Helper()
	plain := runs.NewRepo(gdb)
	capture := &captureLogger{Interface: logger.Discard}
	captured := runs.NewRepo(gdb.Session(&gorm.Session{Logger: capture}))
	cases := assertRoundsReads(t, plain, m, accounts, exp)
	require.Empty(t, capture.take(), "assertions run on the discard-logger repository")
	mode := "instrumentation-free; positive reads gated"
	if raceEnabled {
		mode = "race detector on; informational, not gated"
	}
	rep.printf("\n## Rounds reads, %d units (repository call, %d iterations, page size 20, race detector %v: %s; timed samples on the discard-logger repository, statement capture in the warm-up only)\n",
		m.units(), iterations, raceEnabled, mode)
	scopeName := ""
	for _, c := range cases {
		if c.Scope != scopeName {
			scopeName = c.Scope
			rep.printf("\n### %s\n", scopeName)
		}
		total, n := c.Call(captured) // untimed warm-up; captures the statements
		all := capture.take()
		statements := dataStatements(all)
		if c.Positive {
			require.NotEmpty(t, statements, "%s / %s: the warm-up captures the data SQL", c.Scope, c.Name)
		} else {
			require.NotEmpty(t, all, "%s / %s: the denial's warm-up reaches the capture logger", c.Scope, c.Name)
			require.Empty(t, statements, "%s / %s: the denial sends no data query", c.Scope, c.Name)
			for _, sql := range all {
				require.NotContains(t, sql, "assets_", "%s / %s: the denial sends no asset SQL", c.Scope, c.Name)
				require.NotContains(t, sql, "cloud_accounts", "%s / %s: the denial sends no asset SQL", c.Scope, c.Name)
			}
		}
		p50, p95 := timeIt(t, iterations, func() { c.Call(plain) })
		require.Empty(t, capture.take(), "%s / %s: the capture buffer stays empty through timing", c.Scope, c.Name)
		verdict := "within"
		if p95 > roundBudget {
			verdict = "OVER"
			if c.Positive && !raceEnabled {
				t.Errorf("%s / %s: p95 %s exceeds the %s budget", c.Scope, c.Name, ms(p95), ms(roundBudget))
			}
		}
		switch {
		case !c.Positive:
			verdict = "denial, reported only; " + verdict
		case raceEnabled:
			verdict = "race run, informational; " + verdict
		}
		rep.printf("- %s: total/accounts %d, page/value %d — p50 %s, p95 %s (%s budget %s)", c.Name, total, n, ms(p50), ms(p95), verdict, ms(roundBudget))
		if c.Positive {
			for i, sql := range statements {
				rep.plan(fmt.Sprintf("%s — %s — statement %d", c.Scope, c.Name, i+1), explain(t, gdb, sql))
			}
		}
	}
}

// writeTimings are the write-path quantiles of one arm.
type writeTimings struct {
	Planning, Child, Settle, Publish, Closure [2]time.Duration // p50, p95
	// PlanAttach is the planning success with the plan (head lock, status
	// check, expiry guard, plan write), timed inside its own transaction.
	// Only writePathModel times it (PlanAttachTimed); two-unit rows report
	// N/A, never a zero value.
	PlanAttach      [2]time.Duration
	PlanAttachTimed bool
	// RoundTrip is one "SELECT 1" per iteration: the transport floor every
	// statement pays (dockertest port forwarding through the Colima VM).
	RoundTrip [2]time.Duration
}

// writePathTwoUnit is the 084bbba writePath, unchanged (health index and
// the 1B-comparable two-unit row). It measures the 1B-1 write overhead on
// account acc: planning insert, child insert (admission guard), settlement
// (guarded unit success inside a transaction, statement time only), a
// fenced empty publish and the closure, over n iterations. Each iteration
// opens a fresh round with a two-unit plan.
func writePathTwoUnit(t *testing.T, gdb *gorm.DB, acc models.CloudAccount, n int) writeTimings {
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

// writePathModel opens rounds with m's full plan (20 or 25 units). Per
// iteration it times planning insert, plan attach, one child insert, its
// settlement, the fenced empty publish of the region's database unit (as in
// 084bbba, so Publish stays populated), and closure. The other units are
// admitted and settled outside the timer, edge children included.
//
// Plan attach is FinishPlanningSuccessTx on the plan_id layout and the
// frozen 084bbba inline writer (inlinePlanningSuccessTx) on the inline
// layout, each timed as the call inside its own transaction (statement
// time, like settlement). The closure must apply and store the finals the
// settled children give.
func writePathModel(t *testing.T, gdb *gorm.DB, m roundModel, acc models.CloudAccount, n int) writeTimings {
	t.Helper()
	ctx := context.Background()
	repo := runs.NewRepo(gdb)
	sc := account.CaptureScope(acc)
	for _, r := range regions {
		require.Contains(t, []string(acc.EnabledRegions), r, "the account enables every model region")
	}
	region := acc.EnabledRegions[0]
	plan := plannedElements(m)
	attach := func(tx *gorm.DB, headID uint64) error {
		switch m.Layout {
		case "plan_id":
			return repo.FinishPlanningSuccessTx(ctx, tx, headID, plan)
		case "inline":
			return inlinePlanningSuccessTx(tx, headID, plan)
		}
		return fmt.Errorf("unknown plan layout %q", m.Layout)
	}
	request := func(headID uint64, rt, r string) runs.UnitRequest {
		return runs.UnitRequest{ParentRunID: headID, CloudAccountID: acc.ID, Provider: "aws", ScopeRevision: acc.ScopeRevision,
			ResourceType: rt, LocationType: "region", Location: r, Region: r, Trigger: "manual"}
	}
	settle := func(run runs.UnitRun) time.Duration {
		tx := gdb.Begin()
		require.NoError(t, tx.Error)
		start := time.Now()
		err := repo.FinishUnitSuccessTx(ctx, tx, run.ID, run.Attempt, 0, 0)
		d := time.Since(start)
		if err != nil {
			tx.Rollback()
			require.NoError(t, err)
		}
		require.NoError(t, tx.Commit().Error)
		return d
	}
	var planning, planAttach, child, settleD, publish, closure, roundTrip []time.Duration
	for i := 0; i < n; i++ {
		start := time.Now()
		require.NoError(t, gdb.Exec(`SELECT 1`).Error)
		roundTrip = append(roundTrip, time.Since(start))

		start = time.Now()
		head, err := repo.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: acc.ID, Provider: "aws", ScopeRevision: acc.ScopeRevision, Trigger: "manual", Timeout: 15 * time.Minute})
		planning = append(planning, time.Since(start))
		require.NoError(t, err)

		tx := gdb.Begin()
		require.NoError(t, tx.Error)
		start = time.Now()
		err = attach(tx, head.ID)
		planAttach = append(planAttach, time.Since(start))
		if err != nil {
			tx.Rollback()
			require.NoError(t, err)
		}
		require.NoError(t, tx.Commit().Error)

		start = time.Now()
		timed, err := repo.InsertUnit(ctx, request(head.ID, "instance", region))
		child = append(child, time.Since(start))
		require.NoError(t, err)

		// The other units, admitted outside the timer: the database unit
		// is settled by the timed publish, the rest before the closure.
		var others []runs.UnitRun
		var dbRun runs.UnitRun
		for _, rt := range m.Types {
			for _, r := range regions {
				if r == region && rt == "instance" {
					continue
				}
				run, err := repo.InsertUnit(ctx, request(head.ID, rt, r))
				require.NoError(t, err, "admit %s/%s", rt, r)
				if r == region && rt == "database" {
					dbRun = run
					continue
				}
				others = append(others, run)
			}
		}
		require.Len(t, others, m.units()-2)
		require.NotZero(t, dbRun.ID)

		settleD = append(settleD, settle(timed))

		unit := assetsync.Unit{Key: "database/" + region, ResourceType: "database", LocationType: "region", Location: region, Region: region, Scope: sc, Attempt: dbRun.Attempt, SweepAt: dbRun.StartedAt}
		snap := assetsync.Snapshot{Complete: true, Attempt: dbRun.Attempt, SweepAt: dbRun.StartedAt, Publish: func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
			deleted, err := assetsync.UpsertDatabasesTx(ctx, tx, acc.ID, region, dbRun.StartedAt, nil)
			return assetsync.Stats{SoftDeleted: deleted}, err
		}}
		start = time.Now()
		_, err = assetsync.PublishSnapshot(ctx, gdb, assetsync.PublishDeps{Runs: repo}, unit, snap, assetsync.Settlement{RunID: dbRun.ID, Attempt: dbRun.Attempt, SweepAt: dbRun.StartedAt})
		publish = append(publish, time.Since(start))
		require.NoError(t, err)

		for _, run := range others {
			settle(run)
		}

		start = time.Now()
		outcome, err := repo.CloseRound(ctx, head.ID, runs.StopNone)
		closure = append(closure, time.Since(start))
		require.NoError(t, err)
		require.Equal(t, runs.OutcomeApplied, outcome)
		requireStoredFinals(t, gdb, head.ID, m.units())
	}
	var w writeTimings
	w.Planning[0], w.Planning[1] = quantiles(planning)
	w.PlanAttach[0], w.PlanAttach[1] = quantiles(planAttach)
	w.PlanAttachTimed = true
	w.Child[0], w.Child[1] = quantiles(child)
	w.Settle[0], w.Settle[1] = quantiles(settleD)
	w.Publish[0], w.Publish[1] = quantiles(publish)
	w.Closure[0], w.Closure[1] = quantiles(closure)
	w.RoundTrip[0], w.RoundTrip[1] = quantiles(roundTrip)
	return w
}

// requireStoredFinals checks a closed head's stored final counts against
// its settled children: every planned unit has a successful child, and the
// finals equal the children's aggregate.
func requireStoredFinals(t *testing.T, gdb *gorm.DB, headID uint64, units int) {
	t.Helper()
	var r struct {
		Closed                                                  bool
		Planned, Succeeded, Empty, Failed, Interrupted, Omitted *int64
		Children, ChildSucceeded, ChildEmpty, ChildFailed       int64
		ChildInterrupted                                        int64
	}
	require.NoError(t, gdb.Raw(`SELECT h.closed_at IS NOT NULL AS closed, h.final_planned AS planned, h.final_succeeded AS succeeded,
  h.final_empty AS empty, h.final_failed AS failed, h.final_interrupted AS interrupted, h.final_omitted AS omitted,
  n.children, n.succeeded AS child_succeeded, n.empty AS child_empty, n.failed AS child_failed, n.interrupted AS child_interrupted
FROM assets_sync_runs h
CROSS JOIN LATERAL (SELECT count(*) AS children,
    count(*) FILTER (WHERE c.status = 'success') AS succeeded,
    count(*) FILTER (WHERE c.status = 'success' AND c.items_seen = 0) AS empty,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code <> 43211) AS failed,
    count(*) FILTER (WHERE c.status = 'failed' AND c.error_code = 43211) AS interrupted
  FROM assets_sync_runs c WHERE c.parent_run_id = h.id) n
WHERE h.id = ?`, headID).Scan(&r).Error)
	require.True(t, r.Closed, "head %d closed", headID)
	require.EqualValues(t, units, r.Children, "one child per planned unit")
	require.EqualValues(t, units, r.ChildSucceeded, "every child settled successfully")
	for name, v := range map[string]*int64{"planned": r.Planned, "succeeded": r.Succeeded, "empty": r.Empty, "failed": r.Failed, "interrupted": r.Interrupted, "omitted": r.Omitted} {
		require.NotNil(t, v, "final %s stored", name)
	}
	require.Equal(t, []int64{int64(units), r.ChildSucceeded, r.ChildEmpty, r.ChildFailed, r.ChildInterrupted, int64(units) - r.Children},
		[]int64{*r.Planned, *r.Succeeded, *r.Empty, *r.Failed, *r.Interrupted, *r.Omitted}, "stored finals equal the settled children")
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
	if w.PlanAttachTimed {
		rep.printf("- plan attach (planning success with the plan, in its own transaction; reported): p50 %s, p95 %s", ms(w.PlanAttach[0]), ms(w.PlanAttach[1]))
	} else {
		rep.printf("- plan attach: N/A (two-unit row, not timed)")
	}
	gate("closure (plan target, not a spec budget)", w.Closure, false)
	rep.printf("- fenced empty publish (scope lock, fence, verify, advance, settlement, commit; reference): p50 %s, p95 %s", ms(w.Publish[0]), ms(w.Publish[1]))
}

// TestPerfFenceAdmissionSettlement measures the write path at head 30 on
// three rounds fixtures: model20 with the two-unit workload (the
// 1B-comparable row), and model25 inline against model25PlanID with real
// 25-unit plans. The plan_id arm is gated (ruling 10: planning insert,
// child insert and settlement p50 < 1 ms in instrumentation-free runs), as
// is the 1B-comparable row (its 1B budget); the inline arm is the same-run
// comparison and reported only.
func TestPerfFenceAdmissionSettlement(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "fence-admission-settlement")

	gdb20, acc20 := roundsDB(t, model20)
	writePathTwoUnit(t, gdb20, acc20[1], 5) // warm-up
	two := writePathTwoUnit(t, gdb20, acc20[1], iterations)
	reportWritePath(t, rep, "model20, two-unit plan (1B-comparable row), head 30, rounds dataset (3.39 M children)", two, writeBudgetEnforced)

	gdbInline, accInline := roundsDB(t, model25)
	writePathModel(t, gdbInline, model25, accInline[1], 5) // warm-up
	inline := writePathModel(t, gdbInline, model25, accInline[1], iterations)
	reportWritePath(t, rep, "model25 inline (planned_units), 25-unit plan, head 30, rounds dataset (4.24 M children)", inline, false)

	gdbPlan, accPlan := roundsDB(t, model25PlanID)
	writePathModel(t, gdbPlan, model25PlanID, accPlan[1], 5) // warm-up
	planID := writePathModel(t, gdbPlan, model25PlanID, accPlan[1], iterations)
	reportWritePath(t, rep, "model25PlanID (plan_id, gated arm), 25-unit plan, head 30, rounds dataset (4.24 M children)", planID, writeBudgetEnforced)

	rep.printf("\n## plan_id vs inline (p50 / p95; 1B recorded on the two-unit workload)\n")
	row := func(name string, p, i, two [2]time.Duration, oneB string) {
		rep.printf("- %s: plan_id %s / %s vs inline %s / %s (two-unit row %s / %s; 1B %s)", name,
			ms(p[0]), ms(p[1]), ms(i[0]), ms(i[1]), ms(two[0]), ms(two[1]), oneB)
	}
	row("planning insert", planID.Planning, inline.Planning, two.Planning, "0.73 / 0.89 ms")
	rep.printf("- plan attach: plan_id %s / %s vs inline %s / %s (two-unit row N/A; 1B N/A)",
		ms(planID.PlanAttach[0]), ms(planID.PlanAttach[1]), ms(inline.PlanAttach[0]), ms(inline.PlanAttach[1]))
	row("child insert", planID.Child, inline.Child, two.Child, "0.62 / 0.93 ms")
	row("settlement", planID.Settle, inline.Settle, two.Settle, "0.76 / 1.14 ms")
	row("closure", planID.Closure, inline.Closure, two.Closure, "2.04 / 3.04 ms")
	row("fenced empty publish", planID.Publish, inline.Publish, two.Publish, "3.69 / 4.77 ms")
	row("transport floor", planID.RoundTrip, inline.RoundTrip, two.RoundTrip, "0.33 ms p50")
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

// TestPerfReapAndPrune measures the reaper and prune on three arms of the
// same run: model20 (the 1B-comparable arm, 084bbba prune root selection),
// model25 inline and model25PlanID (like-for-like roots: successful planned
// closed heads). The plan_id arm also prunes real exclusive plans and times
// the plan sweep; those rows are N/A on the other arms. It reports; only
// the pass 2 index use is asserted.
func TestPerfReapAndPrune(t *testing.T) {
	requirePerf(t)
	t.Run("model20", func(t *testing.T) { reapAndPrune(t, "model20", model20) })
	t.Run("model25", func(t *testing.T) { reapAndPrune(t, "model25", model25) })
	t.Run("model25PlanID", func(t *testing.T) { reapAndPrune(t, "model25-plan-id", model25PlanID) })
}

// planSweepCopy is the text of runs.planSweepSQL (Task 6), which package
// perf cannot see; reapAndPrune asserts that production Prune sends exactly
// this statement before timing it.
const planSweepCopy = `WITH dead AS (
  SELECT p.id FROM assets_sync_plans p
  WHERE NOT EXISTS (SELECT 1 FROM assets_sync_runs h WHERE h.plan_id = p.id)
  ORDER BY p.id LIMIT ? FOR UPDATE OF p SKIP LOCKED)
DELETE FROM assets_sync_plans d USING dead WHERE d.id = dead.id`

// explainRootRows returns the actual output rows of an EXPLAIN ANALYZE
// plan's root node (its first line).
func explainRootRows(t *testing.T, plan string) int64 {
	t.Helper()
	first, _, _ := strings.Cut(plan, "\n")
	m := explainActualRows.FindStringSubmatch(first)
	require.Len(t, m, 2, "no actual rows in the plan's root line: %s", first)
	n, err := strconv.ParseInt(m[1], 10, 64)
	require.NoError(t, err)
	return n
}

var explainActualRows = regexp.MustCompile(`\(actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=`)

func idArray(ids []uint64) string { return "{" + joinIDs(ids) + "}" }

func countSQL(t *testing.T, gdb *gorm.DB, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, gdb.Raw(sql, args...).Scan(&n).Error)
	return n
}

func reapAndPrune(t *testing.T, name string, m roundModel) {
	gdb, _ := roundsDB(t, m)
	rep := newReport(t, "reap-and-prune-"+name)
	repo := runs.NewRepo(gdb)
	ctx := context.Background()
	planID := m.Layout == "plan_id"
	rep.printf("# Reaper and prune, %s (%d units per round, %s layout)\n", name, m.units(), m.Layout)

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
	expired, expiredArgs := "COALESCE(r.expires_at, r.started_at + make_interval(secs => ?)) <= clock_timestamp()", []any{runs.DefaultLegacyBound.Seconds()}
	pass1SQL := `SELECT r.id FROM assets_sync_runs r
WHERE r.status = 'running' AND (` + expired + `) ORDER BY r.id LIMIT 500 FOR UPDATE OF r SKIP LOCKED`
	var pass1 []time.Duration
	for i := 0; i < iterations; i++ {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET status = 'running', finished_at = NULL, error_code = 0, error = '' WHERE id IN ?`, stragglers).Error)
		if i == 0 {
			// The first populated setup, outside the timer: the rolled-back
			// EXPLAIN locks and returns the 500 expired running rows.
			pass1Plan := explain(t, gdb, pass1SQL, expiredArgs...)
			require.Equal(t, int64(runs.ReapBatch), explainRootRows(t, pass1Plan), "pass 1 EXPLAIN returns the %d eligible rows", runs.ReapBatch)
			rep.plan("reaper pass 1 select (500 eligible; first populated setup, rolled back)", pass1Plan)
		}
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
	// stores them again. It keeps the plan reference (plan_id or
	// planned_units) untouched.
	const reopenHeads = `UPDATE assets_sync_runs SET closed_at = NULL, close_reason = NULL,
  final_planned = NULL, final_succeeded = NULL, final_empty = NULL, final_failed = NULL, final_interrupted = NULL, final_omitted = NULL
WHERE id IN ?`
	planCol := map[bool]string{false: "planned_units", true: "plan_id"}[planID]
	var pass2 []time.Duration
	for i := 0; i < iterations; i++ {
		require.NoError(t, gdb.Exec(reopenHeads, openHeads).Error)
		if i == 0 {
			require.Equal(t, int64(runs.ReapBatch), countSQL(t, gdb, `SELECT count(*) FROM assets_sync_runs WHERE id IN ? AND closed_at IS NULL AND `+planCol+` IS NOT NULL`, openHeads),
				"reopened heads keep their %s", planCol)
		}
		d, res := timeReap(t, repo)
		require.Equal(t, runs.ReapResult{Heads: runs.ReapBatch}, res)
		pass2 = append(pass2, d)
	}
	p50, p95 = quantiles(pass2)
	rep.printf("- pass 2, one batch of %d expired open heads (+ empty probes): p50 %s, p95 %s; batch (lock hold) ≈ p50 %s", runs.ReapBatch, ms(p50), ms(p95), ms(p50-pp50))
	require.NoError(t, gdb.Exec(reopenHeads, openHeads).Error)
	pass2SQL := `SELECT r.id FROM assets_sync_runs r
WHERE r.resource_type = 'planning' AND r.status = 'success' AND (r.planned_units IS NOT NULL OR r.plan_id IS NOT NULL) AND r.closed_at IS NULL AND (` + expired + `)
  AND NOT EXISTS (SELECT 1 FROM assets_sync_runs c WHERE c.parent_run_id = r.id AND c.status = 'running')
ORDER BY r.id LIMIT 500 FOR UPDATE OF r SKIP LOCKED`
	pass2Plan := explain(t, gdb, pass2SQL, expiredArgs...)
	rep.plan("reaper pass 2 select (500 eligible)", pass2Plan)
	require.Contains(t, pass2Plan, "idx_assets_sync_runs_open_heads", "pass 2 (500 eligible) must read the open-head index")
	// Close them again through the reaper (storing the final counts), then
	// restore the fixture's closure time and reason.
	_, res := timeReap(t, repo)
	require.Equal(t, runs.ReapResult{Heads: runs.ReapBatch}, res)
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET closed_at = started_at + interval '3 minutes', close_reason = 'completed' WHERE id IN ?`, openHeads).Error)
	pass2Probe := explain(t, gdb, pass2SQL, expiredArgs...)
	rep.plan("reaper pass 2 select (probe, none eligible)", pass2Probe)
	require.Contains(t, pass2Probe, "idx_assets_sync_runs_open_heads", "pass 2 (probe) must read the open-head index")

	// Prune: 500 closed rounds made 100 days old (heads and children), staged
	// so every iteration restores them outside the timing. Retention 91 days
	// keeps the rest of the 90-day fixture out of reach for the whole run.
	// model20 keeps the 084bbba root selection (comparable with 1B); the
	// 25-unit arms take successful planned heads only (like for like, and
	// failed planning keeps no plan).
	const retention = 91
	rootSel := `SELECT id FROM assets_sync_runs WHERE resource_type = 'planning' AND closed_at IS NOT NULL ORDER BY id LIMIT ?`
	selection := "oldest closed planning heads (084bbba selection)"
	if m.units() == model25.units() {
		rootSel = `SELECT id FROM assets_sync_runs WHERE resource_type = 'planning' AND parent_run_id IS NULL AND status = 'success'
  AND ` + planCol + ` IS NOT NULL AND closed_at IS NOT NULL ORDER BY id LIMIT ?`
		selection = "oldest successful planned closed heads (" + planCol + " IS NOT NULL)"
	}
	var oldRoots []uint64
	require.NoError(t, gdb.Raw(rootSel, runs.PruneBatch).Scan(&oldRoots).Error)
	require.Len(t, oldRoots, runs.PruneBatch)

	// Plan-ID arm: 50 exclusive plans E1…E50, each the base plan with one
	// element's region field marked (~e<k>; fixture markers, never read
	// through Round or admission). Identities and stored finals are
	// unchanged. Root i references E(i mod 50 + 1).
	var basePlan int64
	var exclusive []uint64
	if planID {
		canonical, err := runs.CanonicalPlan(plannedElements(m))
		require.NoError(t, err)
		require.NoError(t, gdb.Raw(`SELECT id FROM assets_sync_plans WHERE plan_hash = ?::bytea`, runs.PlanHash(canonical)).Row().Scan(&basePlan))
		for k := 1; k <= 50; k++ {
			units := slices.Clone(canonical)
			units[(k-1)%len(units)] += fmt.Sprintf("~e%d", k)
			exclusive = append(exclusive, uint64(insertPlan(t, gdb, units)))
		}
		targets := make([]uint64, len(oldRoots))
		for i := range oldRoots {
			targets[i] = exclusive[i%50]
		}
		res := gdb.Exec(`UPDATE assets_sync_runs r SET plan_id = x.p FROM unnest(?::bigint[], ?::bigint[]) AS x(id, p) WHERE r.id = x.id`,
			idArray(oldRoots), idArray(targets))
		require.NoError(t, res.Error)
		require.EqualValues(t, runs.PruneBatch, res.RowsAffected)
		require.Zero(t, countSQL(t, gdb, `SELECT count(*) FROM assets_sync_runs WHERE plan_id = ANY(?::bigint[]) AND NOT (id = ANY(?::bigint[]))`,
			idArray(exclusive), idArray(oldRoots)), "no other head references an exclusive plan")
		require.Equal(t, int64(runs.PruneBatch), countSQL(t, gdb, `SELECT count(*) FROM assets_sync_runs WHERE plan_id = ANY(?::bigint[])`, idArray(exclusive)))
	}

	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET started_at = started_at - interval '100 days', finished_at = finished_at - interval '100 days',
  closed_at = closed_at - interval '100 days', expires_at = expires_at - interval '100 days'
WHERE id IN ? OR parent_run_id IN ?`, oldRoots, oldRoots).Error)
	require.NoError(t, gdb.Exec(`DROP TABLE IF EXISTS perf_prune_stage`).Error)
	require.NoError(t, gdb.Exec(`DROP TABLE IF EXISTS perf_plan_stage`).Error)
	if planID {
		require.NoError(t, gdb.Exec(`CREATE TABLE perf_plan_stage AS SELECT * FROM assets_sync_plans WHERE id = ANY(?::bigint[])`, idArray(exclusive)).Error)
		require.Equal(t, int64(50), countSQL(t, gdb, `SELECT count(*) FROM perf_plan_stage`))
	}
	require.NoError(t, gdb.Exec(`CREATE TABLE perf_prune_stage AS SELECT * FROM assets_sync_runs WHERE id IN ? OR parent_run_id IN ?`, oldRoots, oldRoots).Error)
	staged := countSQL(t, gdb, `SELECT count(*) FROM perf_prune_stage`)
	stagedPlans := countSQL(t, gdb, `SELECT count(*) FROM perf_prune_stage WHERE id IN ? AND `+planCol+` IS NOT NULL`, oldRoots)
	if m.units() == model25.units() {
		require.Equal(t, int64(runs.PruneBatch), stagedPlans, "the staged roots keep their %s", planCol)
	}
	restore := func() {
		if planID {
			require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_plans SELECT * FROM perf_plan_stage`).Error)
		}
		require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_runs SELECT * FROM perf_prune_stage`).Error)
	}
	exclusiveLeft := func() int64 {
		return countSQL(t, gdb, `SELECT count(*) FROM assets_sync_plans WHERE id = ANY(?::bigint[])`, idArray(exclusive))
	}
	rootsLeft := func() int64 { return countSQL(t, gdb, `SELECT count(*) FROM assets_sync_runs WHERE id IN ?`, oldRoots) }
	planCount := func() int64 { return countSQL(t, gdb, `SELECT count(*) FROM assets_sync_plans`) }
	pruneProbe := func() time.Duration {
		before := planCount()
		start := time.Now()
		n, err := repo.Prune(ctx, retention)
		d := time.Since(start)
		require.NoError(t, err)
		require.Zero(t, n)
		require.Equal(t, before, planCount(), "an empty prune deletes no plan")
		return d
	}
	var prune []time.Duration
	for i := 0; i < iterations; i++ {
		require.Equal(t, int64(runs.PruneBatch), rootsLeft())
		if planID {
			require.Equal(t, int64(50), exclusiveLeft())
		}
		start := time.Now()
		n, err := repo.Prune(ctx, retention)
		prune = append(prune, time.Since(start))
		require.NoError(t, err)
		require.Equal(t, int64(runs.PruneBatch), n)
		require.Zero(t, rootsLeft())
		if planID {
			require.Zero(t, exclusiveLeft(), "the sweep deleted every exclusive plan")
			require.Equal(t, int64(1), countSQL(t, gdb, `SELECT count(*) FROM assets_sync_plans WHERE id = ?`, basePlan), "the base plan survives")
			require.Equal(t, int64(1), countSQL(t, gdb, `SELECT count(*) FROM (SELECT 1 FROM assets_sync_runs WHERE plan_id = ? LIMIT 1) x`, basePlan), "the base plan is still referenced")
		}
		restore()
	}
	p50, p95 = quantiles(prune)
	rep.printf("\n## Prune (%d iterations, retention %d days)\n", iterations, retention)
	rep.printf("- roots: %s", selection)
	if planID {
		rep.printf("- one call: one rounds batch of %d roots (%d rows with children) + the plans branch sweeping their 50 exclusive plans (+ empty rounds, legacy and plans probes): p50 %s, p95 %s", runs.PruneBatch, staged, ms(p50), ms(p95))
	} else {
		rep.printf("- one call: one rounds batch of %d roots (%d rows with children; + empty rounds and legacy probes and an empty plans sweep): p50 %s, p95 %s", runs.PruneBatch, staged, ms(p50), ms(p95))
	}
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
	// The standalone rounds-branch batch (the 1B lock-hold measurement)
	// commits the deletion of the 500 roots; on the plan-ID arm it leaves
	// the 50 exclusive plans orphaned, so they are deleted by ID before the
	// empty probes (whose sweep would otherwise collect them).
	start := time.Now()
	batchTx := gdb.Exec(rounds, retention, retention, runs.PruneBatch)
	batch := time.Since(start)
	require.NoError(t, batchTx.Error)
	require.Equal(t, int64(runs.PruneBatch), batchTx.RowsAffected)
	rep.printf("- rounds branch batch statement alone (lock hold of one batch): %s", ms(batch))
	if planID {
		require.Equal(t, int64(50), exclusiveLeft(), "the rounds branch leaves the exclusive plans")
		del := gdb.Exec(`DELETE FROM assets_sync_plans WHERE id = ANY(?::bigint[])`, idArray(exclusive))
		require.NoError(t, del.Error)
		require.EqualValues(t, 50, del.RowsAffected)
		require.Zero(t, exclusiveLeft())
	}
	var probes []time.Duration
	for i := 0; i < iterations; i++ {
		probes = append(probes, pruneProbe())
	}
	p50, p95 = quantiles(probes)
	rep.printf("- probe, nothing eligible (rounds + legacy branches + plans sweep): p50 %s, p95 %s", ms(p50), ms(p95))
	rep.plan("prune rounds branch (probe, none eligible)", explain(t, gdb, rounds, retention, retention, runs.PruneBatch))
	rep.plan("prune legacy branch (probe, none eligible)", explain(t, gdb, legacy, retention, runs.PruneBatch))
	if planID {
		rep.plan("prune plans branch (probe, none unreferenced; rolled back)", explain(t, gdb, planSweepCopy, runs.PruneBatch))
		// Production Prune sends exactly the copied sweep statement (drift
		// guard for the sweep samples), checked on one more empty call.
		capture := &captureLogger{Interface: logger.Discard}
		n, err := runs.NewRepo(gdb.Session(&gorm.Session{Logger: capture})).Prune(ctx, retention)
		require.NoError(t, err)
		require.Zero(t, n)
		want := strings.Replace(planSweepCopy, "LIMIT ?", fmt.Sprintf("LIMIT %d", runs.PruneBatch), 1)
		require.True(t, slices.Contains(capture.take(), want), "Prune's sweep statement differs from planSweepCopy")
	}
	restore()
	require.Equal(t, int64(runs.PruneBatch), rootsLeft())
	if planID {
		require.Equal(t, int64(50), exclusiveLeft())
	}
	require.NoError(t, gdb.Exec(`DROP TABLE perf_prune_stage`).Error)
	require.NoError(t, gdb.Exec(`DROP TABLE IF EXISTS perf_plan_stage`).Error)

	if !planID {
		rep.printf("\n## Plan sweep\n")
		rep.printf("- plans branch batch and sweep: N/A (%s layout)", m.Layout)
		return
	}
	sweepSamples(t, gdb, rep)
}

// sweepSamples times the plans branch on its own (independent of the prune
// fixture): each sample inserts 500 fresh unreferenced single-element plans
// (route/global/global/o<sample>-<k>, distinct hashes) untimed, then runs
// the Task 6 statement in its own transaction with SET LOCAL lock_timeout
// and the savepoint, and asserts 500 deleted and no orphan left.
func sweepSamples(t *testing.T, gdb *gorm.DB, rep *report) {
	t.Helper()
	orphans := func() int64 {
		return countSQL(t, gdb, `SELECT count(*) FROM assets_sync_plans p WHERE NOT EXISTS (SELECT 1 FROM assets_sync_runs h WHERE h.plan_id = p.id)`)
	}
	seed := func(sample string) {
		hexes := make([]string, 0, runs.PruneBatch)
		elems := make([]string, 0, runs.PruneBatch)
		for k := 0; k < runs.PruneBatch; k++ {
			e := fmt.Sprintf("route/global/global/o%s-%d", sample, k)
			elems = append(elems, e)
			hexes = append(hexes, hex.EncodeToString(runs.PlanHash([]string{e})))
		}
		res := gdb.Exec(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT decode(x.h, 'hex'), ARRAY[x.u] FROM unnest(?::text[], ?::text[]) AS x(h, u)`,
			pgArray(hexes), pgArray(elems))
		require.NoError(t, res.Error)
		require.EqualValues(t, runs.PruneBatch, res.RowsAffected)
		require.Equal(t, int64(runs.PruneBatch), orphans())
	}
	type sweepTiming struct{ stmt, batch time.Duration }
	sweep := func() sweepTiming {
		start := time.Now()
		tx := gdb.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		require.NoError(t, tx.Exec(`SET LOCAL lock_timeout = '2s'`).Error)
		require.NoError(t, tx.Exec(`SAVEPOINT plan_sweep`).Error)
		s0 := time.Now()
		res := tx.Exec(planSweepCopy, runs.PruneBatch)
		stmt := time.Since(s0)
		require.NoError(t, res.Error)
		require.EqualValues(t, runs.PruneBatch, res.RowsAffected)
		require.NoError(t, tx.Commit().Error)
		b := time.Since(start)
		require.Zero(t, orphans())
		return sweepTiming{stmt, b}
	}

	// One rolled-back EXPLAIN on a seeded batch, then an untimed warm-up.
	seed("explain")
	rep.printf("\n## Plan sweep (%d samples of %d fresh unreferenced plans)\n", iterations, runs.PruneBatch)
	rep.plan("plans branch sweep (500 unreferenced; rolled back)", explain(t, gdb, planSweepCopy, runs.PruneBatch))
	sweep()

	var stmts, batches []time.Duration
	for i := 0; i < iterations; i++ {
		seed(fmt.Sprint(i))
		s := sweep()
		stmts = append(stmts, s.stmt)
		batches = append(batches, s.batch)
	}
	p50, p95 := quantiles(stmts)
	rep.printf("- sweep statement alone (one batch of %d): p50 %s, p95 %s", runs.PruneBatch, ms(p50), ms(p95))
	p50, p95 = quantiles(batches)
	rep.printf("- plans branch batch (BEGIN, SET LOCAL lock_timeout, SAVEPOINT, sweep, COMMIT and client work; an upper bound on the batch's plan-lock duration, which starts at the DELETE): p50 %s, p95 %s", ms(p50), ms(p95))
}
