//go:build dbtest

package runs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type resolved struct {
	resolution Resolution
	terminal   Terminal
	err        error
}

func (f *expiryFixture) resolve(id uint64, attempt int64) resolved {
	f.t.Helper()
	resolution, terminal, err := f.repo.ResolveUnitOutcome(context.Background(), id, attempt)
	return resolved{resolution, terminal, err}
}

// The publish transaction still holds the row lock with its uncommitted
// success: the resolver waits for it, then sees the committed success.
func TestResolveLockedInFlightRow(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	tx := f.gdb.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, NewRepo(tx).FinishUnitSuccessTx(context.Background(), tx, run.ID, run.Attempt, 3, 1))
	done := make(chan resolved, 1)
	go func() {
		resolution, terminal, err := f.repo.ResolveUnitOutcome(context.Background(), run.ID, run.Attempt)
		done <- resolved{resolution, terminal, err}
	}()
	waitForLockWait(t, f.gdb)
	select {
	case <-done:
		t.Fatal("the resolver must wait for the in-flight transaction")
	default:
	}
	require.NoError(t, tx.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, ResolvedCommitted, got.resolution)
	row := f.row(run.ID)
	require.Equal(t, "success", row.Status)
	require.EqualValues(t, 3, row.ItemsSeen)
	require.EqualValues(t, 1, row.ItemsSoftDeleted)
}

func TestResolveRunningRow(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	before := f.rowText(run.ID)
	got := f.resolve(run.ID, run.Attempt)
	require.NoError(t, got.err)
	require.Equal(t, ResolvedNotCommitted, got.resolution)
	require.Equal(t, before, f.rowText(run.ID), "the resolver writes nothing")
}

func TestResolveOtherAttempt(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	before := f.rowText(run.ID)
	got := f.resolve(run.ID, run.Attempt+1)
	require.NoError(t, got.err)
	require.Equal(t, ResolvedIndeterminate, got.resolution)
	require.Equal(t, before, f.rowText(run.ID))
}

func TestResolveTerminalFailure(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	outcome, err := f.repo.FinishUnitFailed(context.Background(), run.ID, run.Attempt, FinishRequest{Status: "failed", Error: "asset collection failed", ErrorCode: 43299})
	require.NoError(t, err)
	require.Equal(t, OutcomeApplied, outcome)
	before := f.rowText(run.ID)
	got := f.resolve(run.ID, run.Attempt)
	require.NoError(t, got.err)
	require.Equal(t, ResolvedTerminal, got.resolution)
	require.Equal(t, Terminal{Status: "failed", ErrorCode: 43299}, got.terminal)
	require.Equal(t, before, f.rowText(run.ID))
}

func TestResolveMissingRow(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	got := f.resolve(run.ID+1000, run.Attempt)
	require.NoError(t, got.err)
	require.Equal(t, ResolvedIndeterminate, got.resolution)
}

func TestResolveReadError(t *testing.T) {
	f := newExpiryFixture(t)
	run := f.unit(f.openHead(elemUSEast))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resolution, _, err := f.repo.ResolveUnitOutcome(ctx, run.ID, run.Attempt)
	require.Error(t, err)
	require.Equal(t, ResolvedIndeterminate, resolution)
}

func TestFinishUnitSuccessTxGuards(t *testing.T) {
	f := newExpiryFixture(t)
	settle := func(id uint64, attempt int64) error {
		tx := f.gdb.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		return f.repo.FinishUnitSuccessTx(context.Background(), tx, id, attempt, 1, 0)
	}
	head := f.openHead(elemUSEast)
	run := f.unit(head)
	require.ErrorIs(t, settle(run.ID+1000, run.Attempt), ErrRunNotRunning)
	require.ErrorIs(t, settle(head.ID, run.Attempt), ErrRunNotRunning, "a planning head is not a unit run")
	require.ErrorIs(t, settle(run.ID, run.Attempt+1), ErrAttemptMismatch)
	f.expire(run.ID)
	require.ErrorIs(t, settle(run.ID, run.Attempt+1), ErrRunInterrupted, "expiry outranks the attempt check")
	require.ErrorIs(t, settle(run.ID, run.Attempt), ErrRunInterrupted)
	require.Equal(t, "running", f.row(run.ID).Status)
	other := f.unit(f.openHead(elemUSEast))
	require.NoError(t, finishForTest(t, f.gdb, other.ID, FinishRequest{Status: "failed", ErrorCode: 43211}))
	require.ErrorIs(t, settle(other.ID, other.Attempt), ErrRunNotRunning)
}
