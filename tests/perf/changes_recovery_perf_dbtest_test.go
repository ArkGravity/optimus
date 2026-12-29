//go:build dbtest

package perf

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
)

// seedRecoveryHistory writes an update-heavy change history for the n live
// instances (ids 1..n) and n tombstones (n+1..2n) of seedInstances: every
// live row has an old missing_sweep and reappeared cycle followed by eight
// newer updated rows (so the newest-exit probe walks past them), and every
// tombstone has two updated rows and the missing_sweep of its stored
// deletion time.
func seedRecoveryHistory(t *testing.T, gdb *gorm.DB, accountID uint64, n int) {
	t.Helper()
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence, changed_fields,
  before, after, projection_version, previous_observed_at, observed_at, asset_deleted_at, source, scope_revision, run_id, round_id)
SELECT @acc, 'aws', 'instance', g, 'i-' || lpad(to_hex(g), 12, '0'), @region, k.kind, 'sweep',
  CASE WHEN k.kind = 'updated' THEN '{status}'::text[] ELSE '{}'::text[] END,
  CASE WHEN k.kind = 'updated' THEN '{"status":"stopped"}'::jsonb END,
  CASE WHEN k.kind = 'updated' THEN '{"status":"running"}'::jsonb END,
  1, now() - make_interval(hours => k.age + 1), now() - make_interval(hours => k.age),
  CASE WHEN k.kind = 'missing_sweep' THEN now() - make_interval(hours => k.age) END,
  'sync', 1, 900001, 900000
FROM generate_series(1, @n) g
CROSS JOIN (VALUES ('missing_sweep', 40), ('reappeared', 39), ('updated', 30), ('updated', 28), ('updated', 26), ('updated', 24),
  ('updated', 22), ('updated', 20), ('updated', 18), ('updated', 16)) AS k(kind, age)`,
		map[string]any{"acc": accountID, "region": publishRegion, "n": n}).Error)
	// Tombstones: two updates, then the missing_sweep of the stored deleted_at.
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence, changed_fields,
  before, after, projection_version, previous_observed_at, observed_at, asset_deleted_at, source, scope_revision, run_id, round_id)
SELECT @acc, 'aws', 'instance', i.id, i.instance_id, @region, k.kind, 'sweep',
  CASE WHEN k.kind = 'updated' THEN '{status}'::text[] ELSE '{}'::text[] END,
  CASE WHEN k.kind = 'updated' THEN '{"status":"stopped"}'::jsonb END,
  CASE WHEN k.kind = 'updated' THEN '{"status":"running"}'::jsonb END,
  1, i.deleted_at - make_interval(hours => k.age + 1),
  CASE WHEN k.kind = 'missing_sweep' THEN i.deleted_at ELSE i.deleted_at - make_interval(hours => k.age) END,
  CASE WHEN k.kind = 'missing_sweep' THEN i.deleted_at END,
  'sync', 1, 900001, 900000
FROM aws_instances i
CROSS JOIN (VALUES ('updated', 6), ('updated', 3), ('missing_sweep', 0)) AS k(kind, age)
WHERE i.cloud_account_id = @acc AND i.deleted_at IS NOT NULL`,
		map[string]any{"acc": accountID, "region": publishRegion}).Error)
	require.NoError(t, gdb.Exec("VACUUM ANALYZE assets_changes").Error)
}

// sqlCapture records the SQL text (values inlined) of statements that
// contain a marker.
type sqlCapture struct {
	logger.Interface
	marker string
	mu     gosync.Mutex
	sqls   []string
}

func (c *sqlCapture) LogMode(logger.LogLevel) logger.Interface { return c }

func (c *sqlCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	if strings.Contains(sql, c.marker) {
		c.mu.Lock()
		c.sqls = append(c.sqls, sql)
		c.mu.Unlock()
	}
}

// explainBuffers runs EXPLAIN (ANALYZE, BUFFERS) of one captured query and
// returns its execution time and shared buffer hits and reads.
func explainBuffers(t *testing.T, gdb *gorm.DB, sql string) (exec time.Duration, hit, read int64) {
	t.Helper()
	var plan string
	require.NoError(t, gdb.Raw("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+sql).Row().Scan(&plan))
	var out []struct {
		Plan struct {
			SharedHitBlocks  int64 `json:"Shared Hit Blocks"`
			SharedReadBlocks int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
		ExecutionTime float64 `json:"Execution Time"`
	}
	require.NoError(t, json.Unmarshal([]byte(plan), &out))
	require.Len(t, out, 1)
	return time.Duration(out[0].ExecutionTime * float64(time.Millisecond)), out[0].Plan.SharedHitBlocks, out[0].Plan.SharedReadBlocks
}

// TestPerfChangesRecovery measures the recovery publish, whose gap-end
// lookup scans the account's exits recorded after the sweep once and
// applies a scoped existence check, under the publish locks, rather than
// probing each asset, against a steady recording publish (no
// gap, no lookup) and the PR 1 path, on one AWS instance unit with n live
// rows, n tombstones and an update-heavy history (13 change rows per asset
// pair). Every variant is a zero-change publish, so assets_changes is not
// restored between samples.
func TestPerfChangesRecovery(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "changes-recovery")
	rep.printf("## Recovery publish gap-end lookup (%d iterations each, interleaved, restored outside timing; race detector %v)\n", iterations, raceEnabled)
	rep.printf("| N | variant | tx p50 / p95 | lock wait p50 / p95 | heap high-water (max) | allocations (p50) | budgets |\n|---|---|---|---|---|---|---|")
	for _, n := range []int{5_000, 50_000} {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedInstances(t, e.gdb, e.acc.ID, n)
			e.seedBaselineUnit("instance")
			seedRecoveryHistory(t, e.gdb, e.acc.ID, n)
			history := changeKinds(t, e.gdb)
			require.EqualValues(t, int64(n)*13, history[changes.KindUpdated]+history[changes.KindMissingSweep]+history[changes.KindReappeared])
			staged := []string{stageTable(t, e.gdb, "aws_instances"), stageTable(t, e.gdb, "assets_sync_units")}
			publish := instancePublisher(instanceZeroChange(n))
			type variant struct {
				name     string
				observer bool
				gap      bool
			}
			variants := []variant{{"off (PR 1 path)", false, false}, {"on, steady (no gap)", true, false}, {"on, recovery (gap open)", true, true}}
			sample := func(v variant) publishSample {
				e.beforeAdmit = func() {
					if v.gap {
						require.NoError(t, e.gdb.Exec(`UPDATE assets_sync_units SET change_gap_started_at = now() - interval '30 minutes', change_gap_ended_at = NULL
WHERE cloud_account_id = ? AND resource_type = 'instance'`, e.acc.ID).Error)
					}
				}
				defer func() { e.beforeAdmit = nil }()
				s := e.measurePublish("instance", staged, v.observer, publish)
				require.Equal(t, history, changeKinds(t, e.gdb), "%s: a zero-change publish records nothing", v.name)
				if v.gap {
					var open bool
					require.NoError(t, e.gdb.Raw(`SELECT change_gap_started_at IS NOT NULL FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = 'instance'`, e.acc.ID).Scan(&open).Error)
					require.False(t, open, "the recovery publish closes the gap")
				}
				return s
			}
			for _, v := range variants {
				sample(v) // warm-up
			}
			got := make([][]publishSample, len(variants))
			for i := 0; i < iterations; i++ {
				for j := range variants {
					k := (i + j) % len(variants)
					got[k] = append(got[k], sample(variants[k]))
				}
			}
			stats := make([]variantStats, len(variants))
			for k, v := range variants {
				stats[k] = aggregate(got[k])
				verdict := &verdicts{t: t, rep: rep}
				verdict.lockGate(v.name, n, stats[k])
				rep.printf("| %d | %s | %s / %s | %s / %s | %s | %s | %s |", n, v.name, ms(stats[k].tx50), ms(stats[k].tx95), ms(stats[k].w50), ms(stats[k].w95),
					mib(int64(stats[k].peak)), mib(stats[k].alloc50), verdict.String())
			}
			rep.printf("| %d | recovery − steady | %s / %s | | | | |", n, ms(stats[2].tx50-stats[1].tx50), ms(stats[2].tx95-stats[1].tx95))

			// The lookup itself, captured from one more recovery publish and
			// explained with buffers on the restored state.
			capture := &sqlCapture{Interface: logger.Discard, marker: "observed_at) AS at FROM"}
			quiet := e.gdb
			e.gdb = quiet.Session(&gorm.Session{Logger: capture})
			sample(variants[2])
			e.gdb = quiet
			require.Len(t, capture.sqls, 1, "one gap-end lookup per unit table")
			for _, s := range staged {
				restore(t, e.gdb, s)
			}
			exec, hit, read := explainBuffers(t, e.gdb, capture.sqls[0])
			rep.printf("\nN=%d gap-end lookup (EXPLAIN ANALYZE, warm): execution %s, shared buffers hit %d / read %d (%s).", n, ms(exec), hit, read, mib((hit+read)*8192))
		})
	}
}
