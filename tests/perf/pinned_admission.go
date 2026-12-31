//go:build dbtest

package perf

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Frozen replica (ruling Z6): the plan UPDATE and the admission statement
// below are the production SQL at 084bbba (runs.FinishPlanningSuccessTx and
// runs.InsertUnit before Phase 2 PR 4). They serve TestRefsPublishPerf's
// head-28 control and head-29 production arms, whose schemas have no
// plan_id column, so the PR 4 admission cannot run there, and the inline
// arm of the head-30 write-path cost tests (inlinePlanningSuccessTx).
// Production code gains no schema-version detection; do not "update" these
// statements.

// pinnedPlanSQL is the 084bbba guarded plan UPDATE (inline planned_units).
const pinnedPlanSQL = `UPDATE assets_sync_runs r
SET status = 'success', finished_at = clock_timestamp(), planned_units = ?::text[]
WHERE r.id = ? AND r.status = 'running' AND NOT (COALESCE(r.expires_at, r.started_at + make_interval(secs => ?)) <= clock_timestamp())`

// pinnedAdmitSQL is the 084bbba InsertUnit statement.
const pinnedAdmitSQL = `WITH h AS MATERIALIZED (
  SELECT id, resource_type, status, closed_at, expires_at, started_at, cloud_account_id, provider, scope_revision, planned_units
  FROM assets_sync_runs WHERE id = ? FOR SHARE)
INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type,
   status, trigger, triggered_by_user_id, parent_run_id, attempt, started_at, expires_at, round_version)
SELECT ?, ?, ?, ?, ?, ?, ?, 'running', ?, ?, h.id,
       nextval('assets_sync_attempt_seq'), date_trunc('microseconds', clock_timestamp()), h.expires_at, 1
FROM h
WHERE h.resource_type = 'planning' AND h.status = 'success' AND h.closed_at IS NULL
  AND h.cloud_account_id = ? AND h.provider = ? AND h.scope_revision = ?
  AND ?::text = ANY(h.planned_units)
  AND NOT (COALESCE(h.expires_at, h.started_at + make_interval(secs => ?)) <= clock_timestamp())
RETURNING id, attempt, started_at, expires_at`

// pinnedAdmit opens a head and admits one unit with SQL valid at heads
// 28–29 (InsertPlanning; the 084bbba plan UPDATE; the 084bbba InsertUnit
// statement with the attempt sequence, the head's expiry and the unit
// identity), returning the same Admitted values as assetstest.Env.Admit.
func pinnedAdmit(t *testing.T, gdb *gorm.DB, acc models.CloudAccount, u unitspec.Unit, trigger string) assetstest.Admitted {
	t.Helper()
	ctx := context.Background()
	legacy := runs.DefaultLegacyBound.Seconds()
	var revision int64
	require.NoError(t, gdb.Raw("SELECT scope_revision FROM cloud_accounts WHERE id = ?", acc.ID).Scan(&revision).Error)
	head, err := runs.NewRepo(gdb).InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: acc.ID, Provider: acc.Provider, ScopeRevision: revision,
		Trigger: trigger, Timeout: 15 * time.Minute})
	require.NoError(t, err)
	element := unitspec.Element(u)
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		var locked []string
		if err := tx.Raw(`SELECT status FROM assets_sync_runs WHERE id = ? FOR UPDATE`, head.ID).Scan(&locked).Error; err != nil {
			return err
		}
		require.Equal(t, []string{"running"}, locked, "pinned plan: the head is running")
		res := tx.Exec(pinnedPlanSQL, models.StringArray{element}, head.ID, legacy)
		if res.Error != nil {
			return res.Error
		}
		require.EqualValues(t, 1, res.RowsAffected, "pinned plan: guarded update")
		return nil
	}))
	var rows []runs.UnitRun
	require.NoError(t, gdb.Raw(pinnedAdmitSQL, head.ID,
		acc.ID, acc.Provider, u.LocationType, u.Location, revision, u.Region, u.ResourceType,
		trigger, nil,
		acc.ID, acc.Provider, revision, element, legacy).Scan(&rows).Error)
	require.Len(t, rows, 1, "pinned admission inserted the child")
	return assetstest.Admitted{HeadID: head.ID, RunID: rows[0].ID, Unit: u, Attempt: rows[0].Attempt, SweepAt: rows[0].StartedAt}
}

// inlinePlanningSuccessTx replicates the 084bbba FinishPlanningSuccessTx
// (head FOR UPDATE, status check, guarded UPDATE with the expiry
// predicate, planned_units) for the inline arm at head 30, where the
// inline layout is still valid (ck_assets_sync_run_planned) and the PR 4
// readers resolve it as the effective plan. The lock statement is the
// 084bbba lockRunTx; the caller passes the plan sorted, as 084bbba's
// engine did.
func inlinePlanningSuccessTx(tx *gorm.DB, headID uint64, planned []string) error {
	if len(planned) == 0 {
		return errors.New("planning success needs a non-empty plan")
	}
	var locked []struct{ Status, ResourceType string }
	if err := tx.Raw(`SELECT status, resource_type, attempt, error_code FROM assets_sync_runs WHERE id = ? FOR UPDATE`, headID).Scan(&locked).Error; err != nil {
		return err
	}
	if len(locked) != 1 || locked[0].ResourceType != "planning" || locked[0].Status != "running" {
		return runs.ErrRunNotRunning
	}
	result := tx.Exec(pinnedPlanSQL, models.StringArray(planned), headID, runs.DefaultLegacyBound.Seconds())
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return runs.ErrRunInterrupted
	}
	return nil
}
