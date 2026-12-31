//go:build dbtest

package perf

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// candidateHealthIndex is the spec's candidate (§Health index decision).
const candidateHealthIndex = `CREATE INDEX idx_assets_sync_runs_health ON assets_sync_runs(cloud_account_id, scope_revision, resource_type, location_type, location, started_at DESC, id DESC) WHERE status <> 'skipped' AND resource_type <> 'planning'`

// seedHealth reproduces the Phase 1A explain model (tests/explain): 20
// accounts × 5 regions × 4 types, about rows unit runs plus one planning run
// per account per 15-minute cycle, 1 in 17 failed and 1 in 5 empty.
func seedHealth(t *testing.T, gdb *gorm.DB, rows int) []models.CloudAccount {
	key := dbtest.SeedCloudKey(t, gdb, "perf-health-key")
	accounts := make([]models.CloudAccount, 0, roundAccounts)
	for i := 0; i < roundAccounts; i++ {
		accounts = append(accounts, *dbtest.SeedCloudAccount(t, gdb, key.ID, fmt.Sprintf("perf-health-%02d", i), regions...))
	}
	perUnit := rows / (roundAccounts*len(regions)*len(resourceTypes) + roundAccounts)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (cloud_account_id, provider, location_type, location, region, scope_revision, resource_type, started_at, finished_at, status, items_seen, error_code, trigger)
SELECT a.id, 'aws', 'region', r.region, r.region, a.scope_revision, rt.rt,
       now() - g * interval '15 minutes', now() - g * interval '15 minutes' + interval '2 seconds',
       CASE WHEN (g + u) % 17 = 1 THEN 'failed' ELSE 'success' END,
       CASE WHEN (g + u) % 5 = 1 THEN 0 ELSE 10 END,
       CASE WHEN (g + u) % 17 = 1 THEN 43204 ELSE 0 END, 'cron'
FROM cloud_accounts a
CROSS JOIN unnest(?::text[]) WITH ORDINALITY r(region, ri)
CROSS JOIN unnest(?::text[]) WITH ORDINALITY rt(rt, ti)
CROSS JOIN LATERAL (SELECT ((a.id - (SELECT min(id) FROM cloud_accounts)) * ? + (r.ri - 1) * ? + (rt.ti - 1))::int AS u) unit
CROSS JOIN generate_series(1, ?) g`, pgArray(regions), pgArray(resourceTypes), len(regions)*len(resourceTypes), len(resourceTypes), perUnit).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (cloud_account_id, provider, location_type, location, region, scope_revision, resource_type, started_at, finished_at, status, trigger)
SELECT a.id, 'aws', 'global', '', '', a.scope_revision, 'planning',
       now() - g * interval '15 minutes' - interval '5 seconds', now() - g * interval '15 minutes', 'success', 'cron'
FROM cloud_accounts a CROSS JOIN generate_series(1, ?) g`, perUnit).Error)
	require.NoError(t, gdb.Exec("VACUUM ANALYZE assets_sync_runs").Error)
	require.NoError(t, gdb.Exec("ANALYZE cloud_accounts").Error)
	// Flush the seed load so its checkpoint does not land inside timings.
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
	return accounts
}

// healthVariant times the captured "Health, all accounts" unit statements
// (count, then page) executed together, and records their plans.
type healthVariant struct {
	p50, p95 time.Duration
	spill    bool
	plans    []string
}

func measureHealthStatements(t *testing.T, gdb *gorm.DB, statements []string) healthVariant {
	t.Helper()
	run := func() {
		for _, sql := range statements {
			var sink []map[string]any
			require.NoError(t, gdb.Raw(sql).Scan(&sink).Error)
		}
	}
	run() // warm-up
	var v healthVariant
	v.p50, v.p95 = timeIt(t, iterations, run)
	for _, sql := range statements {
		plan := explain(t, gdb, sql)
		v.plans = append(v.plans, plan)
		if strings.Contains(plan, "temp read=") || strings.Contains(plan, "temp written=") || strings.Contains(plan, "Disk:") {
			v.spill = true
		}
	}
	return v
}

func TestPerfHealthIndex(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "health-index")
	rep.printf("## Health index decision (\"Health, all accounts\", page 1 size 20; count + page statements, %d iterations)\n", iterations)
	var improvement50k float64
	var spill50k bool
	var write50k writeTimings
	for _, rows := range []int{5_000, 50_000} {
		t.Run(fmt.Sprintf("rows=%d", rows), func(t *testing.T) {
			gdb := startDB(t)
			accounts := seedHealth(t, gdb, rows)
			capture := &captureLogger{Interface: logger.Discard}
			repo := runs.NewRepo(gdb.Session(&gorm.Session{Logger: capture})).WithLegacyBound(20 * time.Minute)
			_, err := repo.Health(context.Background(), scope.System(), runs.HealthFilter{Page: 1, Size: 20})
			require.NoError(t, err)
			var units []string
			for _, s := range dataStatements(capture.take()) {
				if strings.Contains(s, "WITH cur AS (") {
					units = append(units, s)
				}
			}
			require.Len(t, units, 2, "count and page statements")

			current := measureHealthStatements(t, gdb, units)
			require.NoError(t, gdb.Exec(candidateHealthIndex).Error)
			require.NoError(t, gdb.Exec("ANALYZE assets_sync_runs").Error)
			rewritten := make([]string, len(units))
			for i, s := range units {
				rewritten[i] = strings.Replace(s, "WITH cur AS (", "WITH cur AS NOT MATERIALIZED (", 1)
			}
			candidate := measureHealthStatements(t, gdb, rewritten)
			improvement := 1 - float64(candidate.p95)/float64(current.p95)
			rep.printf("\n### rows=%d (assets_sync_runs %d)\n", rows, countRows(t, gdb))
			rep.printf("- (a) current query: p50 %s, p95 %s, temp spill %v", ms(current.p50), ms(current.p95), current.spill)
			rep.printf("- (b) candidate index + cur NOT MATERIALIZED: p50 %s, p95 %s, temp spill %v; p95 change %+.1f%%", ms(candidate.p50), ms(candidate.p95), candidate.spill, -100*improvement)
			for i, p := range current.plans {
				rep.plan(fmt.Sprintf("(a) current, statement %d (%s)", i+1, []string{"count", "page"}[i]), p)
			}
			for i, p := range candidate.plans {
				rep.plan(fmt.Sprintf("(b) candidate, statement %d (%s)", i+1, []string{"count", "page"}[i]), p)
			}
			writePathTwoUnit(t, gdb, accounts[1], 5) // warm-up
			w := writePathTwoUnit(t, gdb, accounts[1], iterations)
			// A decision input, not the final gate: the budget feeds the decision below.
			reportWritePath(t, rep, fmt.Sprintf("with the candidate index, rows=%d", rows), w, false)
			if rows == 50_000 {
				improvement50k, spill50k, write50k = improvement, candidate.spill, w
			}
		})
	}
	writesOK := write50k.Planning[1] < writeBudget && write50k.Child[1] < writeBudget && write50k.Settle[1] < writeBudget
	keep := improvement50k >= 0.30 && !spill50k && writesOK
	rep.printf("\n### Decision\n")
	rep.printf("50k p95 improvement %.1f%% (gate ≥ 30%%), candidate temp spill %v, write path < 1 ms with index %v → keep index: %v",
		100*improvement50k, spill50k, writesOK, keep)
}

func countRows(t *testing.T, gdb *gorm.DB) int64 {
	var n int64
	require.NoError(t, gdb.Raw("SELECT count(*) FROM assets_sync_runs").Scan(&n).Error)
	return n
}
