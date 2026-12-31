//go:build dbtest

package runs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// planRound inserts a closed successful round head referencing plan,
// started days ago (0 keeps it recent).
func (f *expiryFixture) planRound(plan uint64, days float64) uint64 {
	f.t.Helper()
	now := time.Now()
	reason := CloseCompleted
	id := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		PlanID: &plan, FinishedAt: &now, ClosedAt: &now, CloseReason: &reason})
	if days > 0 {
		f.startedDaysAgo(id, days)
	}
	return id
}

func (f *expiryFixture) planExists(id uint64) bool {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.gdb.Model(&models.AssetsSyncPlan{}).Where("id = ?", id).Count(&n).Error)
	return n == 1
}

// danglingRefs counts heads whose plan_id names no plan row.
func (f *expiryFixture) danglingRefs() int64 {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.gdb.Raw(`SELECT count(*) FROM assets_sync_runs r WHERE r.plan_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM assets_sync_plans p WHERE p.id = r.plan_id)`).Scan(&n).Error)
	return n
}

// recordPruneBatches installs pruneBatchDeleted and returns the batches per
// branch.
func recordPruneBatches(t *testing.T) map[string][]int64 {
	t.Helper()
	batches := map[string][]int64{}
	pruneBatchDeleted = func(branch string, n int64) { batches[branch] = append(batches[branch], n) }
	t.Cleanup(func() { pruneBatchDeleted = nil })
	return batches
}

func clearBatches(batches map[string][]int64) {
	for k := range batches {
		delete(batches, k)
	}
}

func TestPruneSweepsUnreferencedPlans(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	x := sharedPlan(t, f.gdb, []string{elemUSEast})
	y := sharedPlan(t, f.gdb, []string{elemEUWest})
	var old []uint64
	for i := 0; i < 3; i++ {
		old = append(old, f.planRound(x, 100))
	}
	child := f.childRow(old[0], "success")
	f.startedDaysAgo(child, 100)
	successor := f.planRound(y, 0)
	never := sharedPlan(t, f.gdb, []string{elemUSWest})
	batches := recordPruneBatches(t)

	zero, err := f.repo.Prune(ctx, 0)
	require.NoError(t, err)
	require.Zero(t, zero)
	require.Empty(t, batches, "Prune(0) runs no batch")
	require.EqualValues(t, 3, f.planCount())
	for _, id := range append(old, child) {
		require.True(t, f.exists(id))
	}

	deleted, err := f.repo.Prune(ctx, 91)
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted, "roots only; plans are not counted")
	require.Equal(t, map[string][]int64{"rounds": {3}, "plans": {2}}, batches)
	for _, id := range append(old, child) {
		require.False(t, f.exists(id), "pruned %d", id)
	}
	require.False(t, f.planExists(x), "orphaned by this prune")
	require.False(t, f.planExists(never), "never referenced")
	require.True(t, f.planExists(y))
	require.True(t, f.exists(successor))
	require.Zero(t, f.danglingRefs())
}

func TestPruneKeepsSharedPlan(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	units := []string{elemEUWest, elemUSEast}
	x := sharedPlan(t, f.gdb, units)
	y := sharedPlan(t, f.gdb, []string{elemUSWest})

	a := f.account
	oldA := f.planRound(x, 100)
	f.planRound(y, 0)
	b := f.newAccount("prune-shared-b")
	headB := f.planRound(x, 10)
	f.account = a

	deleted, err := f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.False(t, f.exists(oldA))
	require.True(t, f.planExists(x), "still referenced by B")
	f.account = b
	d := f.round(headB)
	require.EqualValues(t, 2, d.Planned)
	require.Len(t, d.Units, 2)

	f.startedDaysAgo(headB, 100)
	z := sharedPlan(t, f.gdb, []string{elemDBUSEast})
	newerB := f.planRound(z, 0)
	deleted, err = f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.False(t, f.exists(headB))
	require.False(t, f.planExists(x))
	require.True(t, f.planExists(z))
	require.True(t, f.planExists(y))
	require.True(t, f.exists(newerB))
	require.Zero(t, f.danglingRefs())
}

func TestPruneSweepSkipsLockedPlan(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	u := sharedPlan(t, f.gdb, []string{elemUSEast})
	pruner, prunerPID := dedicatedRepo(t, f.gdb)

	l := f.gdb.Begin()
	require.NoError(t, l.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			l.Rollback()
		}
	})
	var lPID int64
	require.NoError(t, l.Raw(`SELECT pg_backend_pid()`).Scan(&lPID).Error)
	require.NotEqual(t, prunerPID, lPID, "distinct sessions")
	require.NoError(t, l.Exec(`SELECT id FROM assets_sync_plans WHERE id = ? FOR KEY SHARE`, u).Error)

	started := time.Now()
	deleted, err := pruner.Prune(ctx, 90)
	require.NoError(t, err)
	require.Zero(t, deleted)
	require.Less(t, time.Since(started), 2*time.Second, "SKIP LOCKED never waits")
	require.True(t, f.planExists(u))

	require.NoError(t, l.Commit().Error)
	committed = true
	_, err = pruner.Prune(ctx, 90)
	require.NoError(t, err)
	require.False(t, f.planExists(u))
}

// failPlanDelete installs a BEFORE DELETE trigger on assets_sync_plans that
// raises code for plan marked; it returns the trigger's removal.
func failPlanDelete(t *testing.T, gdb *gorm.DB, marked uint64, code string) func() {
	t.Helper()
	require.NoError(t, gdb.Exec(fmt.Sprintf(`CREATE FUNCTION test_fail_plan_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.id = %d THEN
    RAISE EXCEPTION 'forced plan delete failure' USING ERRCODE = '%s';
  END IF;
  RETURN OLD;
END $$`, marked, code)).Error)
	require.NoError(t, gdb.Exec(`CREATE TRIGGER test_fail_plan_delete BEFORE DELETE ON assets_sync_plans
FOR EACH ROW EXECUTE FUNCTION test_fail_plan_delete()`).Error)
	return func() {
		require.NoError(t, gdb.Exec(`DROP TRIGGER test_fail_plan_delete ON assets_sync_plans`).Error)
		require.NoError(t, gdb.Exec(`DROP FUNCTION test_fail_plan_delete()`).Error)
	}
}

func TestPruneSweepErrors(t *testing.T) {
	ctx := context.Background()
	const seeded = 1200
	// world: one prunable round on X with a newer successor on Y, then
	// seeded unreferenced plans; the marked plan is the lowest seeded ID,
	// in the sweep's first batch (with X).
	world := func(t *testing.T) (f *expiryFixture, root, x, y, marked uint64) {
		f = newExpiryFixture(t)
		x = sharedPlan(t, f.gdb, []string{elemUSEast})
		y = sharedPlan(t, f.gdb, []string{elemEUWest})
		root = f.planRound(x, 100)
		f.planRound(y, 0)
		require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_plans (plan_hash, units)
SELECT sha256(convert_to('seed-' || g, 'UTF8')), ARRAY['instance/region/r' || g || '/r' || g]
FROM generate_series(1, ?) g`, seeded).Error)
		require.NoError(t, f.gdb.Raw(`SELECT min(id) FROM assets_sync_plans WHERE id > ?`, y).Scan(&marked).Error)
		require.EqualValues(t, seeded+2, f.planCount())
		return f, root, x, y, marked
	}

	for _, code := range []string{"23503", "55P03"} {
		t.Run(code, func(t *testing.T) {
			f, root, x, y, marked := world(t)
			drop := failPlanDelete(t, f.gdb, marked, code)
			batches := recordPruneBatches(t)

			deleted, err := f.repo.Prune(ctx, 90)
			require.NoError(t, err, "a skipped batch is not an error")
			require.EqualValues(t, 1, deleted)
			require.False(t, f.exists(root), "the round root stays committed")
			require.Equal(t, map[string][]int64{"rounds": {1}}, batches, "the sweep ended at the skipped batch")
			require.EqualValues(t, seeded+2, f.planCount(), "the marked batch and later batches are intact")
			require.True(t, f.planExists(marked))
			require.True(t, f.planExists(x))

			drop()
			clearBatches(batches)
			deleted, err = f.repo.Prune(ctx, 90)
			require.NoError(t, err)
			require.Zero(t, deleted)
			require.Equal(t, map[string][]int64{"plans": {500, 500, 201}}, batches)
			require.EqualValues(t, 1, f.planCount())
			require.True(t, f.planExists(y))
		})
	}

	t.Run("22012", func(t *testing.T) {
		f, root, x, _, marked := world(t)
		failPlanDelete(t, f.gdb, marked, "22012")
		batches := recordPruneBatches(t)

		_, err := f.repo.Prune(ctx, 90)
		require.Error(t, err)
		var pgErr *pgconn.PgError
		require.True(t, errors.As(err, &pgErr), "%v", err)
		require.Equal(t, "22012", pgErr.Code)
		require.False(t, f.exists(root), "the earlier root deletion stays committed")
		require.Equal(t, map[string][]int64{"rounds": {1}}, batches)
		require.EqualValues(t, seeded+2, f.planCount())
		require.True(t, f.planExists(x))
	})

	t.Run("rollback_fails", func(t *testing.T) {
		f, root, _, _, marked := world(t)
		failPlanDelete(t, f.gdb, marked, "23503")
		batches := recordPruneBatches(t)
		calls := 0
		planSweepStage = func(tx *gorm.DB) {
			calls++
			require.NoError(t, tx.Exec(`RELEASE SAVEPOINT plan_sweep`).Error)
		}
		t.Cleanup(func() { planSweepStage = nil })

		_, err := f.repo.Prune(ctx, 90)
		require.Error(t, err)
		var pgErr *pgconn.PgError
		require.True(t, errors.As(err, &pgErr), "the failed ROLLBACK TO is returned: %v", err)
		require.Equal(t, "3B001", pgErr.Code)
		require.Equal(t, 1, calls, "no further batch")
		require.False(t, f.exists(root))
		require.Equal(t, map[string][]int64{"rounds": {1}}, batches)
		require.EqualValues(t, seeded+2, f.planCount())
	})
}

// racePlanner is session P of the reuse-race gate: it records planning
// success of head in its own transaction (pin marker first) and blocks at
// the first planStage call named barrier until released.
type racePlanner struct {
	t        *testing.T
	pid      int64
	reached  chan struct{}
	release  chan struct{}
	done     chan error
	once     sync.Once
	joined   bool
	stages   []string
	timedOut bool
}

// startPlanner starts P. atBarrier, when set, runs on P's transaction at the
// barrier, before P signals it.
func startPlanner(t *testing.T, f *expiryFixture, head uint64, units []string, barrier string, atBarrier func(db *gorm.DB)) *racePlanner {
	t.Helper()
	p := &racePlanner{t: t, reached: make(chan struct{}, 1), release: make(chan struct{}), done: make(chan error, 1)}
	hit := false
	planStage = func(stage string, db *gorm.DB) {
		p.stages = append(p.stages, stage)
		if stage != barrier || hit {
			return
		}
		hit = true
		if atBarrier != nil {
			atBarrier(db)
		}
		p.reached <- struct{}{}
		select {
		case <-p.release:
		case <-time.After(10 * time.Second):
			p.timedOut = true
		}
	}
	// Registered first, so it runs after the join below.
	t.Cleanup(func() { planStage = nil })

	tx := f.gdb.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Raw(`SELECT pg_backend_pid()`).Scan(&p.pid).Error)
	f.pinMarker(tx, "pinned-race")
	go func() {
		err := f.repo.FinishPlanningSuccessTx(context.Background(), tx, head, units)
		if err == nil {
			err = tx.Commit().Error
		} else {
			tx.Rollback()
		}
		p.done <- err
	}()
	t.Cleanup(func() {
		p.unblock()
		if !p.joined {
			select {
			case <-p.done:
			case <-time.After(10 * time.Second):
				t.Error("planner did not finish")
			}
		}
	})
	return p
}

func (p *racePlanner) unblock() { p.once.Do(func() { close(p.release) }) }

func (p *racePlanner) waitBarrier() {
	p.t.Helper()
	select {
	case <-p.reached:
	case <-time.After(10 * time.Second):
		p.t.Fatal("planner never reached its barrier")
	}
}

// finish releases P and joins it, returning its result.
func (p *racePlanner) finish() error {
	p.t.Helper()
	p.unblock()
	select {
	case err := <-p.done:
		p.joined = true
		require.False(p.t, p.timedOut, "barrier timed out")
		return err
	case <-time.After(10 * time.Second):
		p.t.Fatal("planner did not finish")
		return nil
	}
}

// requireNoBlocker asserts no session waits on P.
func requireNoBlocker(t *testing.T, gdb *gorm.DB, pid int64) {
	t.Helper()
	var n int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND ?::int = ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error)
	require.Zero(t, n, "no session waits on the planner")
}

func TestPlanReusePruneRace(t *testing.T) {
	ctx := context.Background()
	units := []string{elemEUWest, elemUSEast}

	// setup: X is unreferenced (its heads already pruned) and P's head is a
	// fresh, eligible planning head.
	setup := func(t *testing.T) (f *expiryFixture, x, head uint64, pruner *Repo, prunerPID int64) {
		f = newExpiryFixture(t)
		x = sharedPlan(t, f.gdb, units)
		head = f.planning(15 * time.Minute).ID
		pruner, prunerPID = dedicatedRepo(t, f.gdb)
		return
	}
	// prune runs the concurrent Prune: it never waits on P.
	prune := func(t *testing.T, f *expiryFixture, pruner *Repo, prunerPID int64, p *racePlanner) {
		require.NotEqual(t, prunerPID, p.pid, "distinct sessions")
		started := time.Now()
		deleted, err := pruner.Prune(ctx, 90)
		require.NoError(t, err)
		require.Zero(t, deleted)
		require.Less(t, time.Since(started), 2*time.Second, "no wait on the planner")
		requireNoBlocker(t, f.gdb, p.pid)
	}
	// eventualCleanup closes and ages P's round, adds a newer successor on
	// S, prunes and expects P's head and its plan gone.
	eventualCleanup := func(t *testing.T, f *expiryFixture, head, plan uint64) {
		outcome, err := f.repo.CloseRound(ctx, head, StopError)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		f.startedDaysAgo(head, 100)
		s := sharedPlan(t, f.gdb, []string{elemDBUSEast})
		successor := f.planRound(s, 0)
		deleted, err := f.repo.Prune(ctx, 90)
		require.NoError(t, err)
		require.EqualValues(t, 1, deleted)
		require.False(t, f.exists(head))
		require.False(t, f.planExists(plan))
		require.True(t, f.exists(successor))
		require.True(t, f.planExists(s))
		require.Zero(t, f.danglingRefs())
	}
	expireOwn := func(t *testing.T, head uint64) func(db *gorm.DB) {
		return func(db *gorm.DB) {
			res := db.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, head)
			assert.NoError(t, res.Error)
			assert.EqualValues(t, 1, res.RowsAffected)
		}
	}
	expiresAt := func(t *testing.T, f *expiryFixture, head uint64) string {
		var s string
		require.NoError(t, f.gdb.Raw(`SELECT expires_at::text FROM assets_sync_runs WHERE id = ?`, head).Scan(&s).Error)
		return s
	}

	t.Run("prune_after_conflict", func(t *testing.T) {
		f, x, head, pruner, prunerPID := setup(t)
		p := startPlanner(t, f, head, units, "after_conflict", nil)
		p.waitBarrier()
		prune(t, f, pruner, prunerPID, p)
		require.False(t, f.planExists(x), "the concurrent prune deleted X")
		require.NoError(t, p.finish())

		require.Equal(t, []string{"after_conflict", "before_attach"}, p.stages, "a miss, then a created row: 2 attempts")
		plan := f.requirePlanID(head)
		require.NotEqual(t, x, plan, "a new plan row")
		require.Equal(t, units, effectivePlan(t, f.gdb, head))
		require.False(t, f.planExists(x))
		require.Zero(t, f.danglingRefs())
		require.Equal(t, "pinned-race", f.marker())
		eventualCleanup(t, f, head, plan)
	})

	t.Run("reuse_locks_first", func(t *testing.T) {
		f, x, head, pruner, prunerPID := setup(t)
		p := startPlanner(t, f, head, units, "after_lock", nil)
		p.waitBarrier()
		prune(t, f, pruner, prunerPID, p)
		require.True(t, f.planExists(x), "the locked plan is skipped")
		require.NoError(t, p.finish())

		require.Equal(t, []string{"after_conflict", "after_lock", "before_attach"}, p.stages)
		require.Equal(t, x, f.requirePlanID(head), "exactly X")
		require.Equal(t, units, effectivePlan(t, f.gdb, head))
		require.Zero(t, f.danglingRefs())
		require.Equal(t, "pinned-race", f.marker())
		_, err := f.repo.Prune(ctx, 90)
		require.NoError(t, err)
		require.True(t, f.planExists(x), "referenced")
		eventualCleanup(t, f, head, x)
	})

	for _, tc := range []struct{ name, barrier string }{
		{"expired_after_conflict", "after_conflict"},
		{"expired_after_lock", "after_lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, x, head, pruner, prunerPID := setup(t)
			before := f.marker()
			expires := expiresAt(t, f, head)
			p := startPlanner(t, f, head, units, tc.barrier, expireOwn(t, head))
			p.waitBarrier()
			prune(t, f, pruner, prunerPID, p)
			require.ErrorIs(t, p.finish(), ErrRunInterrupted)

			f.requireUnplanned(head)
			require.Equal(t, expires, expiresAt(t, f, head), "the expiry rolled back with P")
			require.Equal(t, before, f.marker(), "the original pin marker survives")
			require.Zero(t, f.danglingRefs())
			if tc.barrier == "after_conflict" {
				require.Equal(t, []string{"after_conflict", "before_attach"}, p.stages)
				require.Zero(t, f.planCount(), "X pruned, P's new row rolled back")
				return
			}
			require.Equal(t, []string{"after_conflict", "after_lock", "before_attach"}, p.stages)
			var ids []uint64
			require.NoError(t, f.gdb.Model(&models.AssetsSyncPlan{}).Pluck("id", &ids).Error)
			require.Equal(t, []uint64{x}, ids, "no plan row committed by P")
			_, err := f.repo.Prune(ctx, 90)
			require.NoError(t, err)
			require.False(t, f.planExists(x), "still unreferenced, now swept")
		})
	}
}
