//go:build dbtest

package runs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// finishChild marks a unit run terminal, as its own finaliser would.
func (f *expiryFixture) finishChild(id uint64) {
	f.t.Helper()
	require.NoError(f.t, finishForTest(f.t, f.gdb, id, FinishRequest{Status: "success"}))
}

func TestAdmissionVsClosureSerialised(t *testing.T) {
	t.Run("closure lock held: admission waits, then is refused", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		tx := f.gdb.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		// The closure runs inside an open transaction, so its FOR UPDATE stays
		// held until the commit below.
		outcome, err := NewRepo(tx).CloseRound(context.Background(), head.ID, StopError)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		done := make(chan error, 1)
		go func() {
			_, err := f.repo.InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
			done <- err
		}()
		waitForLockWait(t, f.gdb)
		require.NoError(t, tx.Commit().Error)
		require.ErrorIs(t, <-done, ErrAdmissionRefused)
		require.Zero(t, f.children(head.ID))
		row := f.row(head.ID)
		require.Equal(t, CloseStoppedError, *row.CloseReason)
	})
	t.Run("admission lock held: closure waits, then sees the child", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		tx := f.gdb.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		run, err := NewRepo(tx).InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
		require.NoError(t, err)
		type result struct {
			outcome Outcome
			err     error
		}
		done := make(chan result, 1)
		go func() {
			outcome, err := f.repo.CloseRound(context.Background(), head.ID, StopNone)
			done <- result{outcome, err}
		}()
		waitForLockWait(t, f.gdb)
		require.NoError(t, NewRepo(tx).FinishUnitSuccessTx(context.Background(), tx, run.ID, run.Attempt, 0, 0))
		require.NoError(t, tx.Commit().Error)
		got := <-done
		require.NoError(t, got.err)
		require.Equal(t, OutcomeApplied, got.outcome, "the committed terminal child completes the round")
		require.Equal(t, CloseCompleted, *f.row(head.ID).CloseReason)
	})
}

func TestCloseRoundCompletedKeepsPlanningSuccess(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	head := f.openHead("database/region/us-east-1/us-east-1", elemUSEast)
	instance := f.unit(head)
	dbReq := f.unitRequest(head, "us-east-1")
	dbReq.ResourceType = "database"
	database, err := f.repo.InsertUnit(ctx, dbReq)
	require.NoError(t, err)
	f.finishChild(instance.ID)
	require.NoError(t, finishForTest(t, f.gdb, database.ID, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208}))
	before := f.row(head.ID)

	outcome, err := f.repo.CloseRound(ctx, head.ID, StopNone)
	require.NoError(t, err)
	require.Equal(t, OutcomeApplied, outcome)
	row := f.row(head.ID)
	require.Equal(t, "success", row.Status)
	require.NotNil(t, row.ClosedAt)
	require.Equal(t, CloseCompleted, *row.CloseReason)
	require.True(t, before.FinishedAt.Equal(*row.FinishedAt), "closure never touches the planning finish")
	require.NotNil(t, row.PlanID)
	require.Equal(t, *before.PlanID, *row.PlanID, "closure keeps the plan ID")
	require.Nil(t, row.PlannedUnits)
	require.Equal(t, []string{"database/region/us-east-1/us-east-1", elemUSEast}, effectivePlan(t, f.gdb, head.ID))
	text := f.rowText(head.ID)

	outcome, err = f.repo.CloseRound(ctx, head.ID, StopIdentity)
	require.NoError(t, err)
	require.Equal(t, OutcomeAlreadyFinal, outcome)
	require.Equal(t, text, f.rowText(head.ID))
}

func TestCloseRoundStopEventsCloseWithoutChildren(t *testing.T) {
	ctx := context.Background()
	for stop, reason := range map[StopEvent]string{StopIdentity: CloseStoppedIdentity, StopDeadline: CloseStoppedDeadline, StopCanceled: CloseStoppedCanceled, StopError: CloseStoppedError} {
		t.Run(string(stop), func(t *testing.T) {
			f := newExpiryFixture(t)
			head := f.openHead(elemUSEast)
			outcome, err := f.repo.CloseRound(ctx, head.ID, stop)
			require.NoError(t, err)
			require.Equal(t, OutcomeApplied, outcome)
			row := f.row(head.ID)
			require.Equal(t, reason, *row.CloseReason)
			require.Equal(t, "success", row.Status)
		})
	}
}

func TestCloseRoundDeferredWhileChildRunning(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	f.unit(head)
	outcome, err := f.repo.CloseRound(ctx, head.ID, StopNone)
	require.NoError(t, err)
	require.Equal(t, OutcomeDeferred, outcome)
	require.Nil(t, f.row(head.ID).ClosedAt)

	// A planned identity without any child also defers.
	f2 := newExpiryFixture(t)
	head2 := f2.openHead(elemUSEast)
	outcome, err = f2.repo.CloseRound(ctx, head2.ID, StopNone)
	require.NoError(t, err)
	require.Equal(t, OutcomeDeferred, outcome)
	require.Nil(t, f2.row(head2.ID).ClosedAt)
}

func TestCloseRoundExpiredLeftForReaper(t *testing.T) {
	ctx := context.Background()
	for _, stop := range []StopEvent{StopNone, StopError} {
		t.Run("stop="+string(stop), func(t *testing.T) {
			f := newExpiryFixture(t)
			head := f.openHead(elemUSEast)
			f.finishChild(f.unit(head).ID)
			f.expire(head.ID)
			text := f.rowText(head.ID)
			outcome, err := f.repo.CloseRound(ctx, head.ID, stop)
			require.NoError(t, err)
			require.Equal(t, OutcomeInterrupted, outcome)
			require.Nil(t, f.row(head.ID).ClosedAt)
			require.Equal(t, text, f.rowText(head.ID))
		})
	}
}

func TestCloseRoundRejectsNonSuccessHead(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	head := f.planning(DefaultLegacyBound)
	_, err := f.repo.CloseRound(ctx, head.ID, StopError)
	require.ErrorIs(t, err, ErrRunNotRunning)
	require.Nil(t, f.row(head.ID).ClosedAt)
	_, err = f.repo.CloseRound(ctx, 0, StopError)
	require.ErrorIs(t, err, ErrRunNotRunning)
}

func TestInsertSkippedHead(t *testing.T) {
	f := newExpiryFixture(t)
	id, err := f.repo.InsertSkippedHead(context.Background(), SkipRequest{CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision, Trigger: "cron"})
	require.NoError(t, err)
	row := f.row(id)
	require.Equal(t, "planning", row.ResourceType)
	require.Equal(t, "global", row.LocationType)
	require.Equal(t, "global", row.Location)
	require.Equal(t, "", row.Region)
	require.Equal(t, "skipped", row.Status)
	require.NotNil(t, row.FinishedAt)
	require.NotNil(t, row.ClosedAt)
	require.True(t, row.StartedAt.Equal(*row.FinishedAt))
	require.True(t, row.StartedAt.Equal(*row.ClosedAt))
	require.Equal(t, CloseSkipped, *row.CloseReason)
	require.Nil(t, row.PlannedUnits)
	require.Nil(t, row.ExpiresAt)
	require.Nil(t, row.ParentRunID)
	require.Equal(t, f.account.ScopeRevision, row.ScopeRevision)
	require.Equal(t, "cron", row.Trigger)
	require.EqualValues(t, 1, *row.RoundVersion)
}

// Review M1: an expired running unit reached with another attempt's token is
// still interrupted; expiry outranks the attempt check.
func TestFinishFailedExpiredBeforeAttemptCheck(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	f.expire(run.ID)
	outcome, err := f.repo.FinishUnitFailed(context.Background(), run.ID, run.Attempt+1, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43208})
	require.NoError(t, err)
	require.Equal(t, OutcomeInterrupted, outcome)
	row := f.row(run.ID)
	require.Equal(t, "failed", row.Status)
	require.EqualValues(t, 43211, row.ErrorCode)

	// Not expired: the mismatch still writes nothing.
	run2 := f.unit(f.openHead(elemUSEast))
	text := f.rowText(run2.ID)
	_, err = f.repo.FinishUnitFailed(context.Background(), run2.ID, run2.Attempt+1, FinishRequest{Status: "failed", ErrorCode: 43208})
	require.ErrorIs(t, err, ErrAttemptMismatch)
	require.Equal(t, text, f.rowText(run2.ID))
}
