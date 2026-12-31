//go:build dbtest

package runs

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

type expiryFixture struct {
	t       *testing.T
	gdb     *gorm.DB
	repo    *Repo
	account *models.CloudAccount
}

func newExpiryFixture(t *testing.T) *expiryFixture {
	t.Helper()
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "expiry-key")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "expiry-account", "us-east-1")
	require.NoError(t, gdb.First(account, account.ID).Error)
	return &expiryFixture{t: t, gdb: gdb, repo: NewRepo(gdb), account: account}
}

func (f *expiryFixture) planning(timeout time.Duration) Head {
	f.t.Helper()
	head, err := f.repo.InsertPlanning(context.Background(), PlanningRequest{CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision, Trigger: "manual", Timeout: timeout})
	require.NoError(f.t, err)
	return head
}

// openHead returns a successful open head planning the given elements.
func (f *expiryFixture) openHead(planned ...string) Head {
	f.t.Helper()
	head := f.planning(15 * time.Minute)
	require.NoError(f.t, f.gdb.Transaction(func(tx *gorm.DB) error {
		return f.repo.FinishPlanningSuccessTx(context.Background(), tx, head.ID, planned)
	}))
	return head
}

func (f *expiryFixture) unitRequest(head Head, region string) UnitRequest {
	return UnitRequest{ParentRunID: head.ID, CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision,
		ResourceType: "instance", LocationType: "region", Location: region, Region: region, Trigger: "manual"}
}

func (f *expiryFixture) unit(head Head) UnitRun {
	f.t.Helper()
	run, err := f.repo.InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
	require.NoError(f.t, err)
	return run
}

func (f *expiryFixture) row(id uint64) models.AssetsSyncRun {
	f.t.Helper()
	var row models.AssetsSyncRun
	require.NoError(f.t, f.gdb.First(&row, id).Error)
	return row
}

// rowText renders the whole row so "byte-identical" can be asserted.
func (f *expiryFixture) rowText(id uint64) string {
	f.t.Helper()
	var text string
	require.NoError(f.t, f.gdb.Raw(`SELECT r::text FROM assets_sync_runs r WHERE id = ?`, id).Scan(&text).Error)
	return text
}

func (f *expiryFixture) expire(id uint64) {
	f.t.Helper()
	require.NoError(f.t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, id).Error)
}

const elemUSEast = "instance/region/us-east-1/us-east-1"

func TestExpiredPredicateBoundary(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.planning(15 * time.Minute)
	eval := func(repo *Repo, at string) bool {
		pred, args := repo.expiredSQL("r", at)
		var got bool
		require.NoError(t, f.gdb.Raw("SELECT "+pred+" FROM assets_sync_runs r WHERE r.id = ?", append(args, head.ID)...).Scan(&got).Error)
		return got
	}
	require.True(t, eval(f.repo, "r.expires_at"), "at = expires_at is expired")
	require.False(t, eval(f.repo, "r.expires_at - interval '1 microsecond'"))

	// Legacy rows fall back to started_at + the repo's own bound.
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = NULL WHERE id = ?`, head.ID).Error)
	require.True(t, eval(f.repo, "r.started_at + interval '20 minutes'"))
	require.False(t, eval(f.repo, "r.started_at + interval '20 minutes' - interval '1 microsecond'"))
	other := f.repo.WithLegacyBound(40 * time.Minute)
	require.False(t, eval(other, "r.started_at + interval '20 minutes'"))
	require.True(t, eval(other, "r.started_at + interval '40 minutes'"))
}

func TestInsertPlanningDBTimes(t *testing.T) {
	f := newExpiryFixture(t)
	for _, timeout := range []time.Duration{5 * time.Minute, 30 * time.Minute} {
		var before, after time.Time
		require.NoError(t, f.gdb.Raw(`SELECT clock_timestamp()`).Scan(&before).Error)
		head := f.planning(timeout)
		require.NoError(t, f.gdb.Raw(`SELECT clock_timestamp()`).Scan(&after).Error)
		row := f.row(head.ID)
		require.False(t, row.StartedAt.Before(before))
		require.False(t, row.StartedAt.After(after))
		require.NotNil(t, row.ExpiresAt)
		require.Equal(t, timeout+ExpiryMargin, row.ExpiresAt.Sub(row.StartedAt), "one DB instant for both columns")
		require.True(t, head.StartedAt.Equal(row.StartedAt))
		require.True(t, head.ExpiresAt.Equal(*row.ExpiresAt))
		require.NotNil(t, row.RoundVersion)
		require.EqualValues(t, 1, *row.RoundVersion)
		require.Equal(t, "planning", row.ResourceType)
		require.Equal(t, "global", row.LocationType)
		require.Equal(t, "global", row.Location)
		require.Equal(t, "running", row.Status)
		require.Nil(t, row.PlannedUnits)
	}
}

func TestFinishFailedPrecedence(t *testing.T) {
	ctx := context.Background()
	failure := FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208}
	t.Run("running unit not expired stores the given code", func(t *testing.T) {
		f := newExpiryFixture(t)
		run := f.unit(f.openHead(elemUSEast))
		outcome, err := f.repo.FinishUnitFailed(ctx, run.ID, run.Attempt, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		row := f.row(run.ID)
		require.Equal(t, "failed", row.Status)
		require.EqualValues(t, 43208, row.ErrorCode)
		require.Equal(t, "asset collection failed", row.Error)
		require.NotNil(t, row.FinishedAt)
	})
	t.Run("expired unit is interrupted", func(t *testing.T) {
		f := newExpiryFixture(t)
		run := f.unit(f.openHead(elemUSEast))
		f.expire(run.ID)
		outcome, err := f.repo.FinishUnitFailed(ctx, run.ID, run.Attempt, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeInterrupted, outcome)
		row := f.row(run.ID)
		require.Equal(t, "failed", row.Status)
		require.EqualValues(t, 43211, row.ErrorCode)
		require.Equal(t, "sync run interrupted", row.Error)
		require.Nil(t, row.ClosedAt, "only planning heads are closed")
	})
	t.Run("expired planning head is interrupted and closed expired", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planning(15 * time.Minute)
		f.expire(head.ID)
		outcome, err := f.repo.FinishPlanningFailed(ctx, head.ID, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeInterrupted, outcome)
		row := f.row(head.ID)
		require.EqualValues(t, 43211, row.ErrorCode)
		require.Equal(t, "sync run interrupted", row.Error)
		require.NotNil(t, row.ClosedAt)
		require.Equal(t, "expired", *row.CloseReason)
	})
	t.Run("planning head not expired is closed planning_failed", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planning(15 * time.Minute)
		outcome, err := f.repo.FinishPlanningFailed(ctx, head.ID, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		row := f.row(head.ID)
		require.Equal(t, "failed", row.Status)
		require.EqualValues(t, 43208, row.ErrorCode)
		require.NotNil(t, row.ClosedAt)
		require.Equal(t, "planning_failed", *row.CloseReason)
	})
	for _, status := range []string{"success", "failed"} {
		t.Run("already "+status+" is final", func(t *testing.T) {
			f := newExpiryFixture(t)
			head := f.openHead(elemUSEast)
			run := f.unit(head)
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET status = ?, finished_at = clock_timestamp(), error_code = 7 WHERE id = ?`, status, run.ID).Error)
			f.expire(run.ID)
			before := f.rowText(run.ID)
			outcome, err := f.repo.FinishUnitFailed(ctx, run.ID, run.Attempt, failure)
			require.NoError(t, err)
			require.Equal(t, OutcomeAlreadyFinal, outcome)
			require.Equal(t, before, f.rowText(run.ID))
			headBefore := f.rowText(head.ID)
			outcome, err = f.repo.FinishPlanningFailed(ctx, head.ID, failure)
			require.NoError(t, err)
			require.Equal(t, OutcomeAlreadyFinal, outcome)
			require.Equal(t, headBefore, f.rowText(head.ID))
		})
	}
	t.Run("unit with another attempt is unchanged", func(t *testing.T) {
		f := newExpiryFixture(t)
		run := f.unit(f.openHead(elemUSEast))
		before := f.rowText(run.ID)
		_, err := f.repo.FinishUnitFailed(ctx, run.ID, run.Attempt+1, failure)
		require.ErrorIs(t, err, ErrAttemptMismatch)
		require.Equal(t, before, f.rowText(run.ID))
	})
	t.Run("legacy rows use each repo's own bound", func(t *testing.T) {
		f := newExpiryFixture(t)
		legacy := func(age string) uint64 {
			row := models.AssetsSyncRun{CloudAccountID: f.account.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, Region: "us-east-1", ResourceType: "planning", StartedAt: time.Now(), Status: "running", Trigger: "cron"}
			require.NoError(t, f.gdb.Create(&row).Error)
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET started_at = clock_timestamp() - ?::interval WHERE id = ?`, age, row.ID).Error)
			return row.ID
		}
		worker := f.repo.WithLegacyBound(20 * time.Minute)
		reaper := f.repo.WithLegacyBound(40 * time.Minute)
		old := legacy("30 minutes")
		outcome, err := reaper.FinishPlanningFailed(ctx, old, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome, "30 minutes is inside the 40-minute bound")
		require.EqualValues(t, 43208, f.row(old).ErrorCode)
		old = legacy("30 minutes")
		outcome, err = worker.FinishPlanningFailed(ctx, old, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeInterrupted, outcome, "30 minutes is past the 20-minute bound")
		require.EqualValues(t, 43211, f.row(old).ErrorCode)
		older := legacy("41 minutes")
		outcome, err = f.repo.FinishPlanningFailed(ctx, older, failure)
		require.NoError(t, err)
		require.Equal(t, OutcomeInterrupted, outcome, "the default bound is 20 minutes")
	})
}

// waitForLockWait blocks until some backend waits on a row lock.
func waitForLockWait(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int64
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&n).Error)
		return n > 0
	}, 10*time.Second, 10*time.Millisecond)
}

// holdRowLock locks the run on a second connection and returns its release.
func holdRowLock(t *testing.T, gdb *gorm.DB, id uint64) func() {
	t.Helper()
	tx := gdb.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Exec(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE`, id).Error)
	released := false
	release := func() {
		if !released {
			released = true
			require.NoError(t, tx.Commit().Error)
		}
	}
	t.Cleanup(func() {
		if !released {
			tx.Rollback()
		}
	})
	return release
}

func TestLateFailureAfterLockWait(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + interval '1 second' WHERE id = ?`, run.ID).Error)
	release := holdRowLock(t, f.gdb, run.ID)
	type result struct {
		outcome Outcome
		err     error
	}
	done := make(chan result, 1)
	go func() {
		outcome, err := f.repo.FinishUnitFailed(context.Background(), run.ID, run.Attempt, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208})
		done <- result{outcome, err}
	}()
	waitForLockWait(t, f.gdb)
	// The expiry passes while the finaliser waits for the row lock.
	time.Sleep(1300 * time.Millisecond)
	release()
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, OutcomeInterrupted, got.outcome)
	require.EqualValues(t, 43211, f.row(run.ID).ErrorCode)
}

func TestFinishPlanningSuccessExpired(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.planning(15 * time.Minute)
	f.expire(head.ID)
	err := f.gdb.Transaction(func(tx *gorm.DB) error {
		return f.repo.FinishPlanningSuccessTx(context.Background(), tx, head.ID, []string{elemUSEast})
	})
	require.ErrorIs(t, err, ErrRunInterrupted)
	row := f.row(head.ID)
	require.Equal(t, "running", row.Status)
	require.Nil(t, row.PlannedUnits)
	require.Nil(t, row.PlanID)
	outcome, err := f.repo.FinishPlanningFailed(context.Background(), head.ID, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208})
	require.NoError(t, err)
	require.Equal(t, OutcomeInterrupted, outcome)
	row = f.row(head.ID)
	require.EqualValues(t, 43211, row.ErrorCode)
	require.Equal(t, "expired", *row.CloseReason)

	// A finished head refuses a second success.
	done := f.openHead(elemUSEast)
	err = f.gdb.Transaction(func(tx *gorm.DB) error {
		return f.repo.FinishPlanningSuccessTx(context.Background(), tx, done.ID, []string{elemUSEast})
	})
	require.ErrorIs(t, err, ErrRunNotRunning)
	stored := f.row(done.ID)
	require.NotNil(t, stored.PlanID)
	require.Nil(t, stored.PlannedUnits)
	require.Equal(t, []string{elemUSEast}, effectivePlan(t, f.gdb, done.ID))
}

func TestPausedWorkerBeforeAndAfterGuardedUpdate(t *testing.T) {
	t.Run("paused before the lock past expiry", func(t *testing.T) {
		f := newExpiryFixture(t)
		run := f.unit(f.openHead(elemUSEast))
		beforeGuardedLock = func(id uint64) { f.expire(id) }
		t.Cleanup(func() { beforeGuardedLock = nil })
		outcome, err := f.repo.FinishUnitFailed(context.Background(), run.ID, run.Attempt, FinishRequest{Status: "failed", ErrorCode: 43208})
		require.NoError(t, err)
		require.Equal(t, OutcomeInterrupted, outcome)
		require.EqualValues(t, 43211, f.row(run.ID).ErrorCode)
	})
	t.Run("paused after the guarded update", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planning(15 * time.Minute)
		var skipped []uint64
		afterGuardedUpdate = func(id uint64) {
			// The update passed; a reaper-style SKIP LOCKED select cannot see the row.
			require.NoError(t, f.gdb.Transaction(func(tx *gorm.DB) error {
				return tx.Raw(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE SKIP LOCKED`, id).Scan(&skipped).Error
			}))
			f.expireOther(id)
		}
		t.Cleanup(func() { afterGuardedUpdate = nil })
		require.NoError(t, f.gdb.Transaction(func(tx *gorm.DB) error {
			return f.repo.FinishPlanningSuccessTx(context.Background(), tx, head.ID, []string{elemUSEast})
		}))
		require.Empty(t, skipped)
		row := f.row(head.ID)
		require.Equal(t, "success", row.Status, "the committed success stays terminal")
		require.NotNil(t, row.PlanID)
		require.Nil(t, row.PlannedUnits)
		require.Equal(t, []string{elemUSEast}, effectivePlan(t, f.gdb, head.ID))
	})
}

// expireOther tries to expire a row locked by another transaction; it gives
// up at once (NOWAIT), proving the row is locked.
func (f *expiryFixture) expireOther(id uint64) {
	f.t.Helper()
	err := f.gdb.Transaction(func(tx *gorm.DB) error {
		return tx.Exec(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE NOWAIT`, id).Error
	})
	require.Error(f.t, err, "the guarded row is locked until commit")
}

// finishForTest writes a terminal transition directly, standing in for a
// finaliser in fixtures (production has no unguarded finish).
func finishForTest(t *testing.T, db *gorm.DB, id uint64, req FinishRequest) error {
	t.Helper()
	result := db.Exec(`UPDATE assets_sync_runs SET status = ?, finished_at = clock_timestamp(), items_seen = ?, items_softdeleted = ?, error = ?, error_code = ?
WHERE id = ? AND status = 'running'`, req.Status, req.ItemsSeen, req.ItemsSoftDeleted, req.Error, req.ErrorCode, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunNotRunning
	}
	return nil
}
