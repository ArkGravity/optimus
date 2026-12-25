//go:build dbtest

package runs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

const elemUSWest = "instance/region/us-west-2/us-west-2"

// legacyRun inserts a row without round provenance (written before rounds),
// started ago before the DB clock.
func (f *expiryFixture) legacyRun(status string, ago time.Duration) uint64 {
	f.t.Helper()
	row := models.AssetsSyncRun{CloudAccountID: f.account.ID, Provider: f.account.Provider, LocationType: "region", Location: "us-east-1", Region: "us-east-1",
		ScopeRevision: f.account.ScopeRevision, ResourceType: "instance", Status: status, Trigger: "cron", StartedAt: time.Now()}
	require.NoError(f.t, f.gdb.Create(&row).Error)
	require.NoError(f.t, f.gdb.Exec(`UPDATE assets_sync_runs SET started_at = clock_timestamp() - make_interval(secs => ?) WHERE id = ?`, ago.Seconds(), row.ID).Error)
	return row.ID
}

func (f *expiryFixture) reap() ReapResult {
	f.t.Helper()
	res, err := f.repo.ReapExpired(context.Background())
	require.NoError(f.t, err)
	return res
}

func requireInterrupted(t *testing.T, row models.AssetsSyncRun) {
	t.Helper()
	require.Equal(t, "failed", row.Status)
	require.EqualValues(t, 43211, row.ErrorCode)
	require.Equal(t, "sync run interrupted", row.Error)
	require.NotNil(t, row.FinishedAt)
}

func TestReapPassOneRunning(t *testing.T) {
	f := newExpiryFixture(t)
	ctx := context.Background()

	open := f.openHead(elemUSEast, elemUSWest)
	expiredUnit := f.unit(open)
	f.expire(expiredUnit.ID)

	expiredHead := f.planning(15 * time.Minute)
	f.expire(expiredHead.ID)

	fresh := f.planning(15 * time.Minute)
	freshText := f.rowText(fresh.ID)

	done, err := f.repo.InsertUnit(ctx, f.unitRequest(open, "us-west-2"))
	require.NoError(t, err)
	require.NoError(t, finishForTest(t, f.gdb, done.ID, FinishRequest{Status: "success", ItemsSeen: 3}))
	f.expire(done.ID)
	doneText := f.rowText(done.ID)

	failedHead := f.planning(15 * time.Minute)
	_, err = f.repo.FinishPlanningFailed(ctx, failedHead.ID, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208})
	require.NoError(t, err)
	f.expire(failedHead.ID)
	failedText := f.rowText(failedHead.ID)

	legacyOld := f.legacyRun("running", 21*time.Minute)
	legacyFresh := f.legacyRun("running", 19*time.Minute)
	legacyFreshText := f.rowText(legacyFresh)
	openText := f.rowText(open.ID)

	res := f.reap()
	require.Equal(t, ReapResult{Runs: 3}, res)

	unit := f.row(expiredUnit.ID)
	requireInterrupted(t, unit)
	require.Nil(t, unit.ClosedAt, "unit runs are never closed")
	require.Nil(t, unit.CloseReason)

	head := f.row(expiredHead.ID)
	requireInterrupted(t, head)
	require.NotNil(t, head.ClosedAt)
	require.Equal(t, CloseExpired, *head.CloseReason)

	requireInterrupted(t, f.row(legacyOld))

	require.Equal(t, freshText, f.rowText(fresh.ID), "not expired")
	require.Equal(t, legacyFreshText, f.rowText(legacyFresh), "legacy row inside its bound")
	require.Equal(t, doneText, f.rowText(done.ID), "terminal rows are never changed")
	require.Equal(t, failedText, f.rowText(failedHead.ID), "terminal rows are never changed")
	require.Equal(t, openText, f.rowText(open.ID), "an unexpired open head stays open")
}

func TestReapPassTwoAfterChildrenSettle(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	child := f.unit(head)
	f.expire(head.ID)
	f.expire(child.ID)

	release := holdRowLock(t, f.gdb, child.ID)
	require.Equal(t, ReapResult{}, f.reap(), "the locked child is skipped and the head waits for it")
	require.Equal(t, "running", f.row(child.ID).Status)
	require.Nil(t, f.row(head.ID).ClosedAt)

	release()
	require.Equal(t, ReapResult{Runs: 1, Heads: 1}, f.reap())
	requireInterrupted(t, f.row(child.ID))
	closed := f.row(head.ID)
	require.Equal(t, "success", closed.Status, "planning status is preserved")
	require.NotNil(t, closed.ClosedAt)
	require.Equal(t, CloseExpired, *closed.CloseReason)
	require.EqualValues(t, 0, closed.ErrorCode)

	headText, childText := f.rowText(head.ID), f.rowText(child.ID)
	require.Equal(t, ReapResult{}, f.reap())
	require.Equal(t, headText, f.rowText(head.ID))
	require.Equal(t, childText, f.rowText(child.ID))
}

func TestReapLockHeldPastExpiry(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + interval '500 milliseconds' WHERE id = ?`, run.ID).Error)
	release := holdRowLock(t, f.gdb, run.ID)
	time.Sleep(700 * time.Millisecond)

	started := time.Now()
	require.Equal(t, ReapResult{}, f.reap())
	require.Less(t, time.Since(started), 2*time.Second, "a locked row is skipped, never waited for")
	require.Equal(t, "running", f.row(run.ID).Status)

	release()
	require.Equal(t, int64(1), f.reap().Runs)
	requireInterrupted(t, f.row(run.ID))
}

func TestReapBatches(t *testing.T) {
	f := newExpiryFixture(t)
	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger, started_at)
SELECT ?, ?, 'region', 'us-east-1', ?, 'us-east-1', 'instance', 'running', 'cron', clock_timestamp() - interval '1 hour'
FROM generate_series(1, 1201)`, f.account.ID, f.account.Provider, f.account.ScopeRevision).Error)
	var audits int64
	require.NoError(t, f.gdb.Table("audit_logs").Count(&audits).Error)

	var batches []int
	reapBatchLocked = func(pass int, ids []uint64) {
		if pass == 1 {
			batches = append(batches, len(ids))
		}
	}
	t.Cleanup(func() { reapBatchLocked = nil })

	require.Equal(t, ReapResult{Runs: 1201}, f.reap())
	require.GreaterOrEqual(t, len(batches), 3)
	for _, n := range batches {
		require.LessOrEqual(t, n, ReapBatch)
	}
	var running int64
	require.NoError(t, f.gdb.Model(&models.AssetsSyncRun{}).Where("status = 'running'").Count(&running).Error)
	require.Zero(t, running)
	var after int64
	require.NoError(t, f.gdb.Table("audit_logs").Count(&after).Error)
	require.Equal(t, audits, after, "the reaper never writes audit rows")
}

func TestPausedWorkerAfterLastChildWithReaper(t *testing.T) {
	ctx := context.Background()
	t.Run("closure delayed past expiry", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		child := f.unit(head)
		require.NoError(t, finishForTest(t, f.gdb, child.ID, FinishRequest{Status: "success"}))
		f.expire(head.ID)

		require.Equal(t, ReapResult{Heads: 1}, f.reap())
		closed := f.row(head.ID)
		require.Equal(t, CloseExpired, *closed.CloseReason)
		text := f.rowText(head.ID)

		outcome, err := f.repo.CloseRound(ctx, head.ID, StopNone)
		require.NoError(t, err)
		require.Equal(t, OutcomeAlreadyFinal, outcome, "never both closures")
		require.Equal(t, text, f.rowText(head.ID))
	})
	t.Run("resumed before expiry", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		child := f.unit(head)
		require.NoError(t, finishForTest(t, f.gdb, child.ID, FinishRequest{Status: "success"}))
		outcome, err := f.repo.CloseRound(ctx, head.ID, StopNone)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		require.Equal(t, CloseCompleted, *f.row(head.ID).CloseReason)

		f.expire(head.ID)
		text := f.rowText(head.ID)
		require.Equal(t, ReapResult{}, f.reap())
		require.Equal(t, text, f.rowText(head.ID))
	})
}

func TestReapStaleHeadAfterRestart(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	h1 := f.openHead(elemUSEast)
	f.expire(h1.ID)

	h2 := f.openHead(elemUSEast)
	_, err := f.repo.InsertUnit(ctx, f.unitRequest(h1, "us-east-1"))
	require.ErrorIs(t, err, ErrAdmissionRefused, "an expired head admits nothing")
	child := f.unit(h2)
	require.NoError(t, finishForTest(t, f.gdb, child.ID, FinishRequest{Status: "success"}))
	outcome, err := f.repo.CloseRound(ctx, h2.ID, StopNone)
	require.NoError(t, err)
	require.Equal(t, OutcomeApplied, outcome)

	require.Equal(t, ReapResult{Heads: 1}, f.reap())
	require.Equal(t, CloseExpired, *f.row(h1.ID).CloseReason)
	require.Equal(t, CloseCompleted, *f.row(h2.ID).CloseReason)
	var latest uint64
	require.NoError(t, f.gdb.Raw(`SELECT max(id) FROM assets_sync_runs WHERE resource_type = 'planning' AND cloud_account_id = ?`, f.account.ID).Scan(&latest).Error)
	require.Equal(t, h2.ID, latest)
}

func TestReapUsesStoredExpiry(t *testing.T) {
	f := newExpiryFixture(t)
	// Written by a worker whose account timeout is 5 minutes.
	head := f.planning(5 * time.Minute)
	// Shift both DB times so the stored expiry is 500 ms ahead.
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs r SET started_at = r.started_at - d.v, expires_at = r.expires_at - d.v
FROM (SELECT expires_at - clock_timestamp() - interval '500 milliseconds' AS v FROM assets_sync_runs WHERE id = ?) d WHERE r.id = ?`, head.ID, head.ID).Error)
	row := f.row(head.ID)
	require.Equal(t, 5*time.Minute+ExpiryMargin, row.ExpiresAt.Sub(row.StartedAt))

	// A reaper process configured with a 30 minute timeout (legacy bound 40
	// minutes) applies the stored expiry, never its own.
	reaper := NewRepo(f.gdb).WithLegacyBound(40 * time.Minute)
	res, err := reaper.ReapExpired(context.Background())
	require.NoError(t, err)
	require.Equal(t, ReapResult{}, res)
	require.Equal(t, "running", f.row(head.ID).Status)

	time.Sleep(700 * time.Millisecond)
	res, err = reaper.ReapExpired(context.Background())
	require.NoError(t, err)
	require.Equal(t, ReapResult{Runs: 1}, res)
	requireInterrupted(t, f.row(head.ID))
}

// TestReapLockOrderWithPin pauses the reaper while it holds a head row lock
// and runs the pin transaction's lock sequence (account, then head)
// against it. The reaper never locks an account and never waits for a row,
// so the pin waits for the reaper's commit and no deadlock can form.
func TestReapLockOrderWithPin(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.planning(15 * time.Minute)
	f.expire(head.ID)

	type result struct{ err error }
	pinDone := make(chan result, 1)
	reapBatchLocked = func(pass int, ids []uint64) {
		if pass != 1 {
			return
		}
		require.Equal(t, []uint64{head.ID}, ids)
		go func() {
			err := f.gdb.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE`, f.account.ID).Error; err != nil {
					return err
				}
				return f.repo.FinishPlanningSuccessTx(context.Background(), tx, head.ID, []string{elemUSEast})
			})
			pinDone <- result{err}
		}()
		waitForLockWait(t, f.gdb)
	}
	t.Cleanup(func() { reapBatchLocked = nil })

	require.Equal(t, ReapResult{Runs: 1}, f.reap())
	select {
	case got := <-pinDone:
		require.ErrorIs(t, got.err, ErrRunNotRunning, "the pin sees the reaped head after the reaper commits")
	case <-time.After(5 * time.Second):
		t.Fatal("pin transaction did not finish")
	}
	requireInterrupted(t, f.row(head.ID))
}

// Pass 2 ends when a batch selects no head, not when its re-check updates
// none: a whole batch can lose its heads to children that start between the
// SELECT snapshot and the update, and later heads must still be visited.
func TestReapPassTwoContinuesAfterEmptyUpdate(t *testing.T) {
	f := newExpiryFixture(t)
	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, planned_units, expires_at, round_version)
SELECT ?, ?, 'global', 'global', ?, '', 'planning', 'success', 'cron',
  clock_timestamp() - interval '1 hour', clock_timestamp() - interval '1 hour', ARRAY[?], clock_timestamp() - interval '1 minute', 1
FROM generate_series(1, ?)`, f.account.ID, f.account.Provider, f.account.ScopeRevision, elemUSEast, ReapBatch+1).Error)
	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, expires_at, round_version, parent_run_id, attempt)
SELECT h.cloud_account_id, h.provider, 'region', 'us-east-1', h.scope_revision, 'us-east-1', 'instance', 'success', 'cron',
  h.started_at, h.started_at, h.expires_at, 1, h.id, 1
FROM assets_sync_runs h WHERE h.resource_type = 'planning'`).Error)

	var flipped []uint64
	reapBatchLocked = func(pass int, ids []uint64) {
		if pass != reapHeads || flipped != nil {
			return
		}
		flipped = ids
		// Another connection: the children are not locked by the reaper.
		require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET status = 'running', finished_at = NULL, expires_at = clock_timestamp() + interval '1 hour' WHERE parent_run_id IN ?`, ids).Error)
	}
	t.Cleanup(func() { reapBatchLocked = nil })

	got := f.reap()
	require.Len(t, flipped, ReapBatch)
	require.Equal(t, ReapResult{Heads: 1}, got, "the head beyond the first batch is closed in the same call")
	var open int64
	require.NoError(t, f.gdb.Model(&models.AssetsSyncRun{}).Where("resource_type = 'planning' AND closed_at IS NULL").Count(&open).Error)
	require.EqualValues(t, ReapBatch, open)
}
