//go:build dbtest

package runs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func (f *expiryFixture) children(head uint64) int64 {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.gdb.Model(&models.AssetsSyncRun{}).Where("parent_run_id = ?", head).Count(&n).Error)
	return n
}

func TestAdmissionGuard(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		mutate func(f *expiryFixture, head Head, req *UnitRequest)
	}{
		{"head still running", func(f *expiryFixture, head Head, _ *UnitRequest) {
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET status = 'running', finished_at = NULL WHERE id = ?`, head.ID).Error)
		}},
		{"head failed", func(f *expiryFixture, head Head, _ *UnitRequest) {
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed' WHERE id = ?`, head.ID).Error)
		}},
		{"head closed", func(f *expiryFixture, head Head, _ *UnitRequest) {
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET closed_at = clock_timestamp(), close_reason = 'completed' WHERE id = ?`, head.ID).Error)
		}},
		{"head expired", func(f *expiryFixture, head Head, _ *UnitRequest) { f.expire(head.ID) }},
		{"other account", func(f *expiryFixture, _ Head, req *UnitRequest) {
			key := dbtest.SeedCloudKey(t, f.gdb, "other-key")
			other := dbtest.SeedCloudAccount(t, f.gdb, key.ID, "other-account", "us-east-1")
			req.CloudAccountID = other.ID
		}},
		{"other provider", func(_ *expiryFixture, _ Head, req *UnitRequest) { req.Provider = "aliyun" }},
		{"other scope revision", func(_ *expiryFixture, _ Head, req *UnitRequest) { req.ScopeRevision++ }},
		{"element not planned (same region, other location)", func(_ *expiryFixture, _ Head, req *UnitRequest) { req.Location = "us-east-1x" }},
		{"element not planned (other type)", func(_ *expiryFixture, _ Head, req *UnitRequest) { req.ResourceType = "database" }},
		{"not a planning head", func(f *expiryFixture, head Head, req *UnitRequest) {
			child := f.unit(head)
			req.ParentRunID = child.ID
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newExpiryFixture(t)
			head := f.openHead(elemUSEast)
			req := f.unitRequest(head, "us-east-1")
			tc.mutate(f, head, &req)
			before := f.children(req.ParentRunID)
			_, err := f.repo.InsertUnit(ctx, req)
			require.ErrorIs(t, err, ErrAdmissionRefused)
			require.Equal(t, before, f.children(req.ParentRunID))
		})
	}
	t.Run("duplicate identity in one head", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		f.unit(head)
		_, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "us-east-1"))
		require.ErrorIs(t, err, ErrAdmissionRefused)
		require.EqualValues(t, 1, f.children(head.ID))
	})
	t.Run("valid admission copies the head expiry", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead("database/region/us-east-1/us-east-1", elemUSEast)
		run := f.unit(head)
		row := f.row(run.ID)
		require.NotNil(t, row.ExpiresAt)
		require.True(t, row.ExpiresAt.Equal(head.ExpiresAt))
		require.True(t, run.ExpiresAt.Equal(head.ExpiresAt))
		require.Equal(t, head.ID, *row.ParentRunID)
		require.EqualValues(t, 1, *row.RoundVersion)
		require.Equal(t, run.Attempt, *row.Attempt)
		require.True(t, row.StartedAt.Equal(run.StartedAt))
	})
}

func TestAdmissionExpiryDuringLockWait(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + interval '1 second' WHERE id = ?`, head.ID).Error)
	release := holdRowLock(t, f.gdb, head.ID)
	done := make(chan error, 1)
	go func() {
		_, err := f.repo.InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
		done <- err
	}()
	waitForLockWait(t, f.gdb)
	time.Sleep(1300 * time.Millisecond)
	release()
	require.ErrorIs(t, <-done, ErrAdmissionRefused)
	require.Zero(t, f.children(head.ID))
}

// A closure that commits while an admission waits is seen by the admission.
func TestAdmissionSeesClosureCommittedDuringLockWait(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	tx := f.gdb.Begin()
	require.NoError(t, tx.Exec(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE`, head.ID).Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.repo.InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
		done <- err
	}()
	waitForLockWait(t, f.gdb)
	require.NoError(t, tx.Exec(`UPDATE assets_sync_runs SET closed_at = clock_timestamp(), close_reason = 'stopped_error' WHERE id = ?`, head.ID).Error)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-done, ErrAdmissionRefused)
	require.Zero(t, f.children(head.ID))
}
