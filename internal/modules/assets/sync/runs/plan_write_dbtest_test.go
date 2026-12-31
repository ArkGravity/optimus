//go:build dbtest

package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// effectivePlan reads head id's effective plan (plan row, else inline).
func effectivePlan(t *testing.T, gdb *gorm.DB, id uint64) []string {
	t.Helper()
	var units models.StringArray
	require.NoError(t, gdb.Raw(`SELECT `+effectivePlanSQL("h")+` FROM assets_sync_runs h WHERE h.id = ?`, id).Row().Scan(&units))
	return []string(units)
}

// pinMarker is the pin stand-in of the conventions: the planning
// transaction first updates the test account's external_account_id.
func (f *expiryFixture) pinMarker(tx *gorm.DB, marker string) {
	f.t.Helper()
	res := tx.Exec(`UPDATE cloud_accounts SET external_account_id = ? WHERE id = ?`, marker, f.account.ID)
	require.NoError(f.t, res.Error)
	require.EqualValues(f.t, 1, res.RowsAffected)
}

func (f *expiryFixture) marker() string {
	f.t.Helper()
	var marker string
	require.NoError(f.t, f.gdb.Raw(`SELECT external_account_id FROM cloud_accounts WHERE id = ?`, f.account.ID).Scan(&marker).Error)
	return marker
}

// planTx records planning success of head with units in a transaction that
// first writes the pin marker, as the engine's pin transaction does.
func (f *expiryFixture) planTx(head uint64, marker string, units ...string) error {
	f.t.Helper()
	return f.gdb.Transaction(func(tx *gorm.DB) error {
		f.pinMarker(tx, marker)
		return f.repo.FinishPlanningSuccessTx(context.Background(), tx, head, units)
	})
}

// plannedHead is a fresh head planned with units through the writer.
func (f *expiryFixture) plannedHead(units ...string) uint64 {
	f.t.Helper()
	head := f.planning(15 * time.Minute)
	require.NoError(f.t, f.planTx(head.ID, "pinned-"+strconv.FormatUint(head.ID, 10), units...))
	return head.ID
}

func (f *expiryFixture) planCount() int64 {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.gdb.Model(&models.AssetsSyncPlan{}).Count(&n).Error)
	return n
}

// requirePlanID asserts head id references a plan row and stores no inline
// plan; it returns the plan ID.
func (f *expiryFixture) requirePlanID(id uint64) uint64 {
	f.t.Helper()
	row := f.row(id)
	require.NotNil(f.t, row.PlanID)
	require.Nil(f.t, row.PlannedUnits)
	return *row.PlanID
}

// requireUnplanned asserts head id is still running with no plan stored.
func (f *expiryFixture) requireUnplanned(id uint64) {
	f.t.Helper()
	row := f.row(id)
	require.Equal(f.t, "running", row.Status)
	require.Nil(f.t, row.PlanID)
	require.Nil(f.t, row.PlannedUnits)
}

// forgePlan inserts a plan row under hash with other units.
func forgePlan(t *testing.T, gdb *gorm.DB, hash []byte, units []string) uint64 {
	t.Helper()
	var id uint64
	require.NoError(t, gdb.Raw(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[] RETURNING id`,
		hash, models.StringArray(units)).Row().Scan(&id))
	return id
}

// recordPlanStages installs the planStage seam; act, when set, runs on each
// call after it is recorded.
func recordPlanStages(t *testing.T, act func(stage string, db *gorm.DB)) *[]string {
	t.Helper()
	stages := &[]string{}
	planStage = func(stage string, db *gorm.DB) {
		*stages = append(*stages, stage)
		if act != nil {
			act(stage, db)
		}
	}
	t.Cleanup(func() { planStage = nil })
	return stages
}

func countStage(stages []string, stage string) int {
	n := 0
	for _, s := range stages {
		if s == stage {
			n++
		}
	}
	return n
}

const elemDBUSEast = "database/region/us-east-1/us-east-1"

func TestPlanGetOrCreate(t *testing.T) {
	f := newExpiryFixture(t)
	a := f.account
	headA := f.plannedHead(elemUSEast, elemDBUSEast)
	planA := f.requirePlanID(headA)

	f.newAccount("plan-reuse-b")
	headB := f.plannedHead(elemDBUSEast, elemUSEast)
	require.Equal(t, planA, f.requirePlanID(headB), "same units in another order reuse the row")

	f.account = a
	headC := f.plannedHead(elemUSWest)
	planC := f.requirePlanID(headC)
	require.NotEqual(t, planA, planC)

	require.EqualValues(t, 2, f.planCount())
	var plans []models.AssetsSyncPlan
	require.NoError(t, f.gdb.Order("id").Find(&plans).Error)
	require.Equal(t, models.StringArray{elemDBUSEast, elemUSEast}, plans[0].Units, "stored canonical")
	require.Equal(t, PlanHash([]string{elemDBUSEast, elemUSEast}), plans[0].PlanHash)
	require.Equal(t, models.StringArray{elemUSWest}, plans[1].Units)
	for _, head := range []uint64{headA, headB, headC} {
		row := f.row(head)
		require.Equal(t, "success", row.Status)
		require.NotNil(t, row.FinishedAt)
	}
}

// planSnapshot is one plan row as stored, xmin included.
type planSnapshot struct {
	ID    uint64
	Units string
	Xmin  string
}

func (f *expiryFixture) planSnapshots() []planSnapshot {
	f.t.Helper()
	var rows []planSnapshot
	require.NoError(f.t, f.gdb.Raw(`SELECT id, units::text AS units, xmin::text AS xmin FROM assets_sync_plans ORDER BY id`).Scan(&rows).Error)
	return rows
}

func TestPlanRowsImmutable(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	p1 := []string{elemUSEast, elemUSWest}
	p2 := []string{elemEUWest}

	// Two old closed rounds, prunable; their plans stay referenced by the
	// newer heads below.
	old1 := f.plannedHead(p1...)
	old2 := f.plannedHead(p2...)
	for _, id := range []uint64{old1, old2} {
		outcome, err := f.repo.CloseRound(ctx, id, StopError)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		f.startedDaysAgo(id, 10)
	}
	open1 := f.plannedHead(p1...)
	open2 := f.plannedHead(p2...)
	expiring := f.plannedHead(p2...)
	expected := f.planSnapshots()
	require.Len(t, expected, 2)

	// Reuse by another account's planning.
	a := f.account
	f.newAccount("plan-immutable-b")
	reuse := f.plannedHead(elemUSWest, elemUSEast)
	require.Equal(t, f.requirePlanID(open1), f.requirePlanID(reuse))

	// Admission and closure under the plan.
	f.account = a
	east, err := f.repo.InsertUnit(ctx, f.unitRequest(Head{ID: open1}, "us-east-1"))
	require.NoError(t, err)
	west, err := f.repo.InsertUnit(ctx, f.unitRequest(Head{ID: open1}, "us-west-2"))
	require.NoError(t, err)
	f.finishChild(east.ID)
	f.finishChild(west.ID)
	outcome, err := f.repo.CloseRound(ctx, open1, StopNone)
	require.NoError(t, err)
	require.Equal(t, OutcomeApplied, outcome)

	// Reaping an expired head.
	f.expire(expiring)
	require.Equal(t, ReapResult{Heads: 1}, f.reap())
	require.Equal(t, CloseExpired, *f.row(expiring).CloseReason)

	// A prune that deletes the old rounds but keeps both plans referenced.
	pruned, err := f.repo.Prune(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, pruned)
	require.False(t, f.exists(old1))
	require.False(t, f.exists(old2))
	require.True(t, f.exists(open2))

	require.Equal(t, expected, f.planSnapshots(), "no plan missing, added, rewritten or with a new xmin")
}

func TestPlanHashMismatchGuard(t *testing.T) {
	f := newExpiryFixture(t)
	x := []string{elemUSEast}
	forgePlan(t, f.gdb, PlanHash(x), []string{elemUSWest})
	head := f.planning(15 * time.Minute)
	before := f.marker()

	err := f.planTx(head.ID, "pinned-mismatch", x...)
	require.ErrorIs(t, err, ErrPlanHashMismatch)
	require.NotContains(t, err.Error(), elemUSEast)
	require.NotContains(t, err.Error(), elemUSWest)

	f.requireUnplanned(head.ID)
	require.Equal(t, before, f.marker(), "the pin rolled back")
	require.EqualValues(t, 1, f.planCount())
}

func TestPlanAttachForeignKeySavepoint(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	x := []string{elemUSWest, elemUSEast}
	u := sharedPlan(t, f.gdb, []string{elemUSEast, elemUSWest})
	head := f.planning(15 * time.Minute)

	deleted := false
	stages := recordPlanStages(t, func(stage string, db *gorm.DB) {
		if stage == "before_attach" && !deleted {
			deleted = true
			require.NoError(t, db.Exec(`DELETE FROM assets_sync_plans WHERE id = ?`, u).Error)
		}
	})
	tx := f.gdb.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	f.pinMarker(tx, "pinned-savepoint")
	require.NoError(t, f.repo.FinishPlanningSuccessTx(ctx, tx, head.ID, x))
	require.Equal(t, []string{"after_conflict", "after_lock", "before_attach", "after_conflict", "after_lock", "before_attach"}, *stages,
		"attempt 2 reuses the plan the rollback restored")
	require.NoError(t, tx.Exec(`SELECT 1`).Error, "the transaction is usable")
	require.NoError(t, tx.Commit().Error)

	require.Equal(t, u, f.requirePlanID(head.ID))
	require.Equal(t, []string{elemUSEast, elemUSWest}, effectivePlan(t, f.gdb, head.ID))
	require.Equal(t, "pinned-savepoint", f.marker(), "the commit keeps the pin marker")
	require.EqualValues(t, 1, f.planCount())
}

func TestPlanAttemptsBounded(t *testing.T) {
	ctx := context.Background()
	x := []string{elemUSEast, elemUSWest}
	hash := PlanHash(x)
	deleteOwn := func(db *gorm.DB) {
		require.NoError(t, db.Exec(`DELETE FROM assets_sync_plans WHERE plan_hash = ?`, hash).Error)
	}
	// run calls the writer in a pinned transaction and checks that nothing
	// is attached and the transaction stays usable before rolling it back.
	run := func(t *testing.T, f *expiryFixture, head uint64) error {
		tx := f.gdb.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		f.pinMarker(tx, "pinned-bounded")
		err := f.repo.FinishPlanningSuccessTx(ctx, tx, head, x)
		var planID *uint64
		require.NoError(t, tx.Raw(`SELECT plan_id FROM assets_sync_runs WHERE id = ?`, head).Row().Scan(&planID))
		require.Nil(t, planID, "nothing is attached")
		require.NoError(t, tx.Rollback().Error)
		return err
	}

	t.Run("foreign key every attempt", func(t *testing.T) {
		f := newExpiryFixture(t)
		sharedPlan(t, f.gdb, x)
		head := f.planning(15 * time.Minute)
		before := f.marker()
		stages := recordPlanStages(t, func(stage string, db *gorm.DB) {
			if stage == "before_attach" {
				deleteOwn(db)
			}
		})
		err := run(t, f, head.ID)
		require.ErrorIs(t, err, ErrPlanUnavailable)
		require.Equal(t, planAttempts, countStage(*stages, "before_attach"))
		require.Equal(t, 3, countStage(*stages, "before_attach"))
		f.requireUnplanned(head.ID)
		require.Equal(t, before, f.marker())
		require.EqualValues(t, 1, f.planCount())
	})

	t.Run("missing row then foreign key twice", func(t *testing.T) {
		f := newExpiryFixture(t)
		sharedPlan(t, f.gdb, x)
		head := f.planning(15 * time.Minute)
		stages := recordPlanStages(t, func(stage string, db *gorm.DB) {
			switch stage {
			case "after_conflict":
				// Another session deletes the unreferenced row and commits:
				// the conflict took no lock, so the lookup misses.
				var planner, other int64
				require.NoError(t, db.Raw(`SELECT pg_backend_pid()`).Scan(&planner).Error)
				require.NoError(t, f.gdb.Transaction(func(o *gorm.DB) error {
					require.NoError(t, o.Raw(`SELECT pg_backend_pid()`).Scan(&other).Error)
					return o.Exec(`DELETE FROM assets_sync_plans WHERE plan_hash = ?`, hash).Error
				}))
				require.NotEqual(t, planner, other, "distinct sessions")
			case "before_attach":
				deleteOwn(db)
			}
		})
		err := run(t, f, head.ID)
		require.ErrorIs(t, err, ErrPlanUnavailable)
		require.Equal(t, []string{"after_conflict", "before_attach", "before_attach"}, *stages, "1 miss + 2 FK = 3 attempts")
		f.requireUnplanned(head.ID)
		require.Zero(t, f.planCount())
	})
}

func TestPlanRollbackFailureStops(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	x := []string{elemUSEast}
	u := sharedPlan(t, f.gdb, x)
	head := f.planning(15 * time.Minute)
	before := f.marker()
	stages := recordPlanStages(t, func(stage string, db *gorm.DB) {
		if stage == "before_attach" {
			require.NoError(t, db.Exec(`RELEASE SAVEPOINT round_plan`).Error)
			require.NoError(t, db.Exec(`DELETE FROM assets_sync_plans WHERE id = ?`, u).Error)
		}
	})
	tx := f.gdb.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	f.pinMarker(tx, "pinned-rollback-failure")
	err := f.repo.FinishPlanningSuccessTx(ctx, tx, head.ID, x)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrPlanUnavailable)
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "the failed ROLLBACK TO is returned: %v", err)
	require.Equal(t, "3B001", pgErr.Code)
	require.Equal(t, 1, countStage(*stages, "before_attach"), "stops after 1 attempt")
	require.NoError(t, tx.Rollback().Error)

	f.requireUnplanned(head.ID)
	require.Equal(t, before, f.marker(), "nothing commits")
	require.EqualValues(t, 1, f.planCount())
}

func TestPlanAttachExpiredHead(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.planning(15 * time.Minute)
	f.expire(head.ID)
	before := f.marker()
	// The writer really creates the row before the guarded attach refuses:
	// inside the planner's transaction the plan count is 1.
	var inside []int64
	stages := recordPlanStages(t, func(stage string, db *gorm.DB) {
		var n int64
		require.NoError(t, db.Model(&models.AssetsSyncPlan{}).Count(&n).Error)
		inside = append(inside, n)
	})
	err := f.planTx(head.ID, "pinned-expired", elemUSEast)
	require.ErrorIs(t, err, ErrRunInterrupted)
	require.Equal(t, []string{"before_attach"}, *stages, "created, not reused")
	require.Equal(t, []int64{1}, inside, "the plan row existed before the rollback")
	require.Zero(t, f.planCount(), "the rollback removes the created plan")
	f.requireUnplanned(head.ID)
	require.Equal(t, before, f.marker())
}

// largePlan is n deterministic, incompressible zone elements.
func largePlan(n int) []string {
	out := make([]string, n)
	for i := range out {
		sum := sha256.Sum256([]byte(strconv.Itoa(i)))
		h := hex.EncodeToString(sum[:])
		out[i] = "instance/zone/" + h[:24] + "-z/" + h[24:40]
	}
	return out
}

func TestPlanLargeArray(t *testing.T) {
	units := largePlan(300)
	canonical, err := CanonicalPlan(units)
	require.NoError(t, err)

	t.Run("created and reused", func(t *testing.T) {
		f := newExpiryFixture(t)
		first := f.plannedHead(units...)
		plan := f.requirePlanID(first)
		var size int64
		require.NoError(t, f.gdb.Raw(`SELECT pg_column_size(units) FROM assets_sync_plans WHERE id = ?`, plan).Scan(&size).Error)
		require.Greater(t, size, int64(2048), "past the TOAST threshold")
		second := f.plannedHead(units...)
		require.Equal(t, plan, f.requirePlanID(second))
		require.Equal(t, canonical, effectivePlan(t, f.gdb, second))
		require.EqualValues(t, 1, f.planCount())
	})

	t.Run("forged row detected", func(t *testing.T) {
		f := newExpiryFixture(t)
		forged := append([]string(nil), canonical...)
		forged[len(forged)-1] = strings.Replace(forged[len(forged)-1], "-z/", "-y/", 1)
		forgePlan(t, f.gdb, PlanHash(canonical), forged)
		head := f.planning(15 * time.Minute)
		require.ErrorIs(t, f.planTx(head.ID, "pinned-large", units...), ErrPlanHashMismatch)
		f.requireUnplanned(head.ID)
		require.EqualValues(t, 1, f.planCount())
	})
}
