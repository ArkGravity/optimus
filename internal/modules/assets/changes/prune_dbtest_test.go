//go:build dbtest

package changes_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
)

// seedChangesAged inserts n sync change rows whose recorded_at and
// observed_at lie the given numbers of days before the database clock.
func seedChangesAged(t *testing.T, db *gorm.DB, accountID uint64, nativeID string, n int, recordedDays, observedDays float64) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, kind, evidence,
  projection_version, observed_at, recorded_at, source, scope_revision, run_id, round_id)
SELECT ?, 'aws', 'instance', g, ?, 'first_seen', 'sweep', 1,
  clock_timestamp() - make_interval(secs => ?), clock_timestamp() - make_interval(secs => ?), 'sync', 1, 900001, 900000
FROM generate_series(1, ?) g`, accountID, nativeID, observedDays*86400, recordedDays*86400, n).Error)
}

func nativeIDs(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var out []string
	require.NoError(t, db.Raw("SELECT native_id FROM assets_changes ORDER BY id").Scan(&out).Error)
	return out
}

// statements returns a copy of the recorded statements.
func (l *sqlLog) statements() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.sqls...)
}

func TestPruneDeletesOnlyOldChangeRows(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	e.SeedUnit(t, u, ptr(pc.SweepAt.Add(-time.Hour)), nil, nil)
	e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-live", Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour)},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-gone", Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour), DeletedAt: ptr(pc.SweepAt.Add(-time.Minute))},
	)
	seedChangesAged(t, e.DB, e.Account.ID, "old", 3, 181, 181)
	seedChangesAged(t, e.DB, e.Account.ID, "new", 2, 179, 179)
	before := e.Snapshot(t, u)
	require.NotEmpty(t, before.Runs)
	require.NotEmpty(t, before.Unit)
	require.NotEmpty(t, before.Assets)

	deleted, err := changes.Prune(context.Background(), e.DB, 180)
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)
	require.Equal(t, []string{"new", "new"}, nativeIDs(t, e.DB))

	after := e.Snapshot(t, u)
	require.Equal(t, before.Runs, after.Runs, "runs untouched")
	require.Equal(t, before.Unit, after.Unit, "unit rows untouched")
	require.Equal(t, before.Assets, after.Assets, "resources untouched")
}

// The cutoff is recorded_at against the database clock: seeding relative to
// DB time alone cannot tell a host cutoff apart, so the statement text and
// the source are checked too.
func TestPruneCutoffUsesRecordedAtAndDBClock(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	seedChangesAged(t, e.DB, e.Account.ID, "A", 1, 181, 1)
	seedChangesAged(t, e.DB, e.Account.ID, "B", 1, 1, 400)

	rec := newSQLLog()
	deleted, err := changes.Prune(context.Background(), e.DB.Session(&gorm.Session{Logger: rec}), 180)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.Equal(t, []string{"B"}, nativeIDs(t, e.DB))

	var deletes []string
	for _, s := range rec.statements() {
		if strings.HasPrefix(strings.TrimSpace(s), "DELETE") {
			deletes = append(deletes, s)
		}
	}
	require.NotEmpty(t, deletes)
	// The rendered statement is the constant text with only the day count
	// substituted: no timestamp is bound.
	const want = `DELETE FROM assets_changes WHERE id IN (SELECT id FROM assets_changes WHERE recorded_at < clock_timestamp() - make_interval(days => 180) ORDER BY recorded_at LIMIT 10000)`
	for _, s := range deletes {
		require.Equal(t, want, strings.Join(strings.Fields(s), " "))
	}

	f, err := parser.ParseFile(token.NewFileSet(), "prune.go", nil, 0)
	require.NoError(t, err)
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" {
				require.NotContains(t, []string{"Now", "Since", "Until"}, sel.Sel.Name, "prune.go must not read the host clock")
			}
		}
		return true
	})
}

func TestPruneBatches10000(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	seedChangesAged(t, e.DB, e.Account.ID, "old", 10001, 200, 200)
	ctx := context.Background()
	sqlDB, err := e.DB.DB()
	require.NoError(t, err)
	// A dedicated session, distinct from every prune transaction.
	conn, err := sqlDB.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()

	var batches []int64
	var remainingAfterFirst int64 = -1
	restore := changes.SetPruneBatchDone(func(n int64) {
		if len(batches) == 0 {
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT count(*) FROM assets_changes WHERE recorded_at < clock_timestamp() - interval '180 days'`).Scan(&remainingAfterFirst))
		}
		batches = append(batches, n)
	})
	defer restore()

	deleted, err := changes.Prune(ctx, e.DB, 180)
	require.NoError(t, err)
	require.EqualValues(t, 10001, deleted)
	require.Equal(t, []int64{10000, 1}, batches)
	require.EqualValues(t, 1, remainingAfterFirst, "the first batch is committed before the second starts")
	require.Zero(t, e.countChanges(t))
}

func TestPruneZeroDisables(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	seedChangesAged(t, e.DB, e.Account.ID, "old", 2, 400, 400)
	rec := newSQLLog()
	calls := 0
	restore := changes.SetPruneBatchDone(func(int64) { calls++ })
	defer restore()
	for _, days := range []int{0, -1} {
		deleted, err := changes.Prune(context.Background(), e.DB.Session(&gorm.Session{Logger: rec}), days)
		require.NoError(t, err)
		require.Zero(t, deleted)
	}
	deleted, err := changes.Prune(context.Background(), nil, 0)
	require.NoError(t, err)
	require.Zero(t, deleted)
	require.Empty(t, rec.statements(), "no SQL issued")
	require.Zero(t, calls)
	require.EqualValues(t, 2, e.countChanges(t))
}

// Acceptance "Change prune": once the exit is pruned, a reactivation still
// records reappeared with a NULL bound, never first_seen.
func TestPrunedHistoryReactivationIsReappearedNull(t *testing.T) {
	p := newPairing(t, 1, baselined)
	p.exit(t, 0, changes.KindMissingSweep, p.d, p.d.Add(-time.Second))
	require.NoError(t, p.e.DB.Exec(`UPDATE assets_changes SET recorded_at = clock_timestamp() - interval '181 days'`).Error)
	deleted, err := changes.Prune(context.Background(), p.e.DB, 180)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.Zero(t, p.e.countChanges(t))

	got, sum := p.reactivate(t, 0)
	require.Equal(t, changes.Summary{Reappeared: 1}, sum)
	require.Nil(t, got[0].PreviousObservedAt)
	require.Equal(t, "sweep", got[0].Evidence)
	require.Len(t, p.e.changesFor(t, p.pc.RunID), 1, "no first_seen")
}
