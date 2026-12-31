//go:build dbtest

package perf

import (
	"bytes"
	"database/sql"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/migrations"
)

// Migration 00030 timing (spec §Migration safety and the effective-plan
// "Measured" bullet; plan Task 7, preflight rulings Z3, Z5, Z21). Each arm
// is a head-29 database holding the history model (1,126,000 change rows on
// 20 accounts) plus the 1B rounds model on the same accounts. model25 is
// the window-setting arm (its fixture needs the run CHECK widened at head
// 29); model20 is the 1B reference. The test never fails on duration.
const (
	m30FromHead   = 29
	m30ToHead     = 30
	m30Window     = 10 * time.Second
	m30Migration  = "00030_prepare_edge_rounds.sql"
	m30DownMarker = "-- +goose Down"
)

// m30CheckSwap is the four value-CHECK ALTER statements of 00030, verbatim;
// TestMigration00030CheckSwapText fails when the migration drifts from it.
const m30CheckSwap = `ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route'));
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table'));
`

// m30RunChecksum hashes every run row without its plan columns (excluded
// by key, so the sum is comparable across heads 29 and 30).
const m30RunChecksum = `SELECT COALESCE(sum(hashtext((to_jsonb(r) - 'planned_units' - 'plan_id')::text)), 0) FROM assets_sync_runs r`

// assertCheckSwapText requires m30CheckSwap to appear verbatim in the Up
// section of the embedded 00030 migration.
func assertCheckSwapText(t *testing.T) {
	t.Helper()
	body, err := fs.ReadFile(migrations.FS, m30Migration)
	require.NoError(t, err)
	up, _, found := strings.Cut(string(body), m30DownMarker)
	require.True(t, found, "00030 has a Down section")
	require.Contains(t, up, m30CheckSwap, "the CHECK-swap constant drifted from the 00030 Up section")
	require.Len(t, m30Statements(), 4)
}

// m30Statements splits m30CheckSwap into its four statements.
func m30Statements() []string {
	var out []string
	for _, s := range strings.Split(m30CheckSwap, ";\n") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func TestMigration00030CheckSwapText(t *testing.T) { assertCheckSwapText(t) }

// m30Population is the state compared before and after the migration.
type m30Population struct {
	Changes, SyncChanges, ScopeChanges                int64
	Runs, Heads, PlannedHeads, FailedHeads, OpenHeads int64
	Children, InlinePlans, DistinctPlans, Checksum    int64
	PlanIDHeads, Plans, PlannedHeadsWithoutPlanID     int64
}

func m30Read(t *testing.T, gdb *gorm.DB, triggered bool) m30Population {
	t.Helper()
	var p m30Population
	require.NoError(t, gdb.Raw(`SELECT count(*) AS changes,
  count(*) FILTER (WHERE source = 'sync') AS sync_changes,
  count(*) FILTER (WHERE source = 'scope_change') AS scope_changes
FROM assets_changes`).Scan(&p).Error)
	const heads = `resource_type = 'planning' AND parent_run_id IS NULL`
	var r struct{ Runs, Heads, PlannedHeads, FailedHeads, OpenHeads, Children, InlinePlans, DistinctPlans int64 }
	require.NoError(t, gdb.Raw(`SELECT count(*) AS runs,
  count(*) FILTER (WHERE `+heads+`) AS heads,
  count(*) FILTER (WHERE `+heads+` AND status <> 'failed') AS planned_heads,
  count(*) FILTER (WHERE `+heads+` AND status = 'failed') AS failed_heads,
  count(*) FILTER (WHERE `+heads+` AND closed_at IS NULL) AS open_heads,
  count(*) FILTER (WHERE parent_run_id IS NOT NULL) AS children,
  count(*) FILTER (WHERE planned_units IS NOT NULL) AS inline_plans,
  count(DISTINCT planned_units) AS distinct_plans
FROM assets_sync_runs`).Scan(&r).Error)
	p.Runs, p.Heads, p.PlannedHeads, p.FailedHeads, p.OpenHeads = r.Runs, r.Heads, r.PlannedHeads, r.FailedHeads, r.OpenHeads
	p.Children, p.InlinePlans, p.DistinctPlans = r.Children, r.InlinePlans, r.DistinctPlans
	require.NoError(t, gdb.Raw(m30RunChecksum).Scan(&p.Checksum).Error)
	if triggered {
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs WHERE plan_id IS NOT NULL`).Scan(&p.PlanIDHeads).Error)
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_plans`).Scan(&p.Plans).Error)
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs WHERE `+heads+` AND status <> 'failed' AND plan_id IS NULL`).
			Scan(&p.PlannedHeadsWithoutPlanID).Error)
	}
	return p
}

// m30DistinctPlans returns the distinct inline plans (head 29) or the
// stored plans (head 30).
func m30DistinctPlans(t *testing.T, gdb *gorm.DB, q string) [][]string {
	t.Helper()
	rows, err := gdb.Raw(q).Rows()
	require.NoError(t, err)
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var a pq.StringArray
		require.NoError(t, rows.Scan(&a))
		out = append(out, []string(a))
	}
	require.NoError(t, rows.Err())
	return out
}

func m30Head(t *testing.T, gdb *gorm.DB) int64 {
	t.Helper()
	var head int64
	require.NoError(t, gdb.Raw("SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&head).Error)
	return head
}

func TestPerfMigration00030(t *testing.T) {
	assertCheckSwapText(t)
	requirePerf(t)
	base := startDB(t)
	for _, c := range []struct {
		name string
		m    roundModel
		role string
	}{
		{"model25", model25, "window-setting arm (25-unit edge-era plans)"},
		{"model20", model20, "1B reference (20-unit plans)"},
	} {
		t.Run(c.name, func(t *testing.T) { m30Arm(t, base, c.name, c.m, c.role) })
	}
}

// m30Arm seeds one head-29 world, times the rolled-back CHECK swap and the
// whole 00030 transaction, and asserts the post-state.
func m30Arm(t *testing.T, base *gorm.DB, name string, m roundModel, role string) {
	rep := newReport(t, "migration-00030-"+name)
	rep.printf("## Migration 00030 timing, %s: %s (race detector %v; one sample)\n", name, role, raceEnabled)
	gdb := armDB(t, base, "m30_"+name, m30FromHead)
	sqlDB, err := gdb.DB()
	require.NoError(t, err)

	start := time.Now()
	h := seedHistory(t, gdb)
	if strings.Contains(strings.Join(m.Types, ","), "network_edge") {
		// Head 29 rejects network_edge children; widen the run CHECK on
		// this database only (00030 then drops and re-validates it).
		widenRunCheckForProbe(t, gdb)
	}
	insertRounds(t, gdb, m, h.accounts)
	rep.printf("Seeded (history model, then rounds model %s on its %d accounts) in %s.\n", name, len(h.accounts), time.Since(start).Round(time.Second))

	exp := expectRounds(m, h.accounts)
	before := m30Read(t, gdb, false)
	require.EqualValues(t, histChurn+histExits, before.Changes, "change rows")
	require.EqualValues(t, histChurn, before.SyncChanges, "sync change rows")
	require.EqualValues(t, histExits, before.ScopeChanges, "scope_change change rows")
	require.Equal(t, exp.Heads, before.Heads, "heads")
	require.Equal(t, exp.PlannedHeads, before.PlannedHeads, "planned heads")
	require.Equal(t, exp.FailedHeads, before.FailedHeads, "failed heads")
	require.Equal(t, exp.OpenHeads, before.OpenHeads, "open heads")
	require.Equal(t, exp.Children, before.Children, "children")
	require.Equal(t, exp.Heads+exp.Children, before.Runs, "runs")
	require.Equal(t, exp.PlannedHeads, before.InlinePlans, "every planned head stores its plan inline")
	require.EqualValues(t, 1, before.DistinctPlans, "exactly one distinct plan")
	plansBefore := m30DistinctPlans(t, gdb, `SELECT DISTINCT planned_units FROM assets_sync_runs WHERE planned_units IS NOT NULL`)
	require.Len(t, plansBefore, 1)
	require.Equal(t, plannedElements(m), plansBefore[0], "the seeded plan")

	require.NoError(t, gdb.Exec("VACUUM ANALYZE").Error)
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
	var runBytes, changeBytes int64
	require.NoError(t, gdb.Raw(`SELECT pg_total_relation_size('assets_sync_runs')`).Scan(&runBytes).Error)
	require.NoError(t, gdb.Raw(`SELECT pg_total_relation_size('assets_changes')`).Scan(&changeBytes).Error)

	// CHECK swap alone: the four ALTERs in one transaction, rolled back.
	tx, err := sqlDB.BeginTx(bg, nil)
	require.NoError(t, err)
	swapStart := time.Now()
	for _, s := range m30Statements() {
		if _, err := tx.ExecContext(bg, s); err != nil {
			_ = tx.Rollback()
			require.NoError(t, err, s)
		}
	}
	swap := time.Since(swapStart)
	require.NoError(t, tx.Rollback())
	require.EqualValues(t, m30FromHead, m30Head(t, gdb), "the rolled-back swap leaves head 29")

	// Whole transaction: Goose applies 00030 in one transaction.
	whole := m30Up(t, sqlDB)

	after := m30Read(t, gdb, true)
	require.EqualValues(t, m30ToHead, m30Head(t, gdb), "Goose head")
	require.Equal(t, before.Changes, after.Changes, "change rows")
	require.Equal(t, before.SyncChanges, after.SyncChanges, "sync change rows")
	require.Equal(t, before.ScopeChanges, after.ScopeChanges, "scope_change change rows")
	require.Equal(t, before.Runs, after.Runs, "runs")
	require.Equal(t, before.Heads, after.Heads, "heads")
	require.Equal(t, before.Children, after.Children, "children")
	require.Equal(t, before.Checksum, after.Checksum, "run checksum without plan columns")
	plansAfter := m30DistinctPlans(t, gdb, `SELECT units FROM assets_sync_plans ORDER BY id`)
	require.Equal(t, plansBefore, plansAfter, "assets_sync_plans holds exactly the recorded distinct plans")
	var hash []byte
	require.NoError(t, gdb.Raw(`SELECT plan_hash FROM assets_sync_plans`).Row().Scan(&hash))
	require.True(t, bytes.Equal(runs.PlanHash(plansBefore[0]), hash), "backfilled plan_hash equals runs.PlanHash")
	require.Equal(t, before.PlannedHeads, after.PlanIDHeads, "every formerly planned head has plan_id")
	require.Zero(t, after.PlannedHeadsWithoutPlanID, "planned heads without plan_id")
	require.Zero(t, after.InlinePlans, "no head keeps planned_units")

	verdict := "within"
	if whole > m30Window {
		verdict = "OVER (sets the published maintenance window)"
	}
	rep.printf("\n| Measure | Value |\n|---|---|")
	rep.printf("| change rows (sync / scope_change) | %d (%d / %d) |", after.Changes, after.SyncChanges, after.ScopeChanges)
	rep.printf("| run rows (heads / children) | %d (%d / %d) |", after.Runs, after.Heads, after.Children)
	rep.printf("| planned / failed / open heads | %d / %d / %d |", before.PlannedHeads, before.FailedHeads, before.OpenHeads)
	rep.printf("| distinct plans before / plan rows after | %d / %d |", before.DistinctPlans, after.Plans)
	rep.printf("| heads backfilled to plan_id | %d |", after.PlanIDHeads)
	rep.printf("| run checksum (before = after) | %d |", after.Checksum)
	rep.printf("| assets_sync_runs / assets_changes total size before | %s / %s |", mib(runBytes), mib(changeBytes))
	rep.printf("| CHECK swap alone (four ALTERs, rolled back) | %s |", ms(swap))
	rep.printf("| whole 00030 transaction (goose.UpTo 30) | %s |", ms(whole))
	rep.printf("| incremental (whole minus swap), estimate | %s |", ms(whole-swap))
	rep.printf("| 10 s threshold vs whole transaction | %s |", verdict)
	rep.printf("\nThe CHECK-swap sample runs first on the same vacuumed, checkpointed database, so the whole-transaction sample reads a warmer cache; " +
		"the incremental figure is an estimate (ruling 11), not a separate measurement.")
}

// m30Up applies 00030 with Goose and returns its duration.
func m30Up(t *testing.T, sqlDB *sql.DB) time.Duration {
	t.Helper()
	require.NoError(t, goose.SetDialect("postgres"))
	start := time.Now()
	require.NoError(t, goose.UpTo(sqlDB, filepath.Join("..", "..", "migrations"), m30ToHead))
	return time.Since(start)
}
