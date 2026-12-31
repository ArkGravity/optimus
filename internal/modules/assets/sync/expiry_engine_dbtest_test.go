//go:build dbtest

package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

func setRoundFailpoint(t *testing.T, fp func(stage string) error) {
	t.Helper()
	roundFailpoint = fp
	t.Cleanup(func() { roundFailpoint = nil })
}

func setHeadObserved(t *testing.T, fn func(*runs.Head)) {
	t.Helper()
	headObserved = fn
	t.Cleanup(func() { headObserved = nil })
}

func emptySnapshot(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
	return Snapshot{Complete: true, Publish: func(context.Context, *gorm.DB) (Stats, error) { return Stats{}, nil }}, nil
}

func externalAccountID(t *testing.T, gdb *gorm.DB, id uint64) string {
	t.Helper()
	var row models.CloudAccount
	require.NoError(t, gdb.First(&row, id).Error)
	return row.ExternalAccountID
}

func TestPlanningSuccessWritesPlan(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified-plan", Units: []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1")}}, nil
	}, fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	before := externalAccountID(t, gdb, row.ID)
	var stages []string
	setRoundFailpoint(t, func(stage string) error {
		stages = append(stages, stage)
		// Inside the transaction: nothing is visible to other connections yet.
		require.Equal(t, before, externalAccountID(t, gdb, row.ID))
		head := unitRun(t, gdb, "planning")
		require.Equal(t, "running", head.Status)
		require.Nil(t, head.PlanID)
		require.Nil(t, head.PlannedUnits)
		require.Zero(t, countRows(t, gdb, "assets_sync_plans"))
		return nil
	})
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	require.Equal(t, []string{"after_pin", "after_plan"}, stages)
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "success", head.Status)
	require.NotNil(t, head.PlanID)
	require.Nil(t, head.PlannedUnits)
	var plan models.AssetsSyncPlan
	require.NoError(t, gdb.First(&plan, *head.PlanID).Error)
	require.Equal(t, models.StringArray{"database/region/us-east-1/us-east-1", "instance/region/us-east-1/us-east-1"}, plan.Units)
	require.NotNil(t, head.ExpiresAt)
	require.Equal(t, DefaultAccountTimeout+runs.ExpiryMargin, head.ExpiresAt.Sub(head.StartedAt))
	require.Equal(t, "verified-plan", externalAccountID(t, gdb, row.ID))
	var children int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("parent_run_id = ? AND status = 'success'", head.ID).Count(&children).Error)
	require.EqualValues(t, 2, children)
}

func TestCrashAfterPinRollsBack(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified-crash", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
		t.Fatal("fetch after a simulated crash")
		return Snapshot{}, nil
	}}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	before := externalAccountID(t, gdb, row.ID)
	setRoundFailpoint(t, func(string) error { return errSimulatedCrash })
	err := engine.RunAccount(context.Background(), row.ID, "cron", nil)
	require.ErrorIs(t, err, errSimulatedCrash)
	require.Equal(t, before, externalAccountID(t, gdb, row.ID), "the pin rolled back")
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "running", head.Status, "no finalisation after a crash")
	require.Nil(t, head.PlannedUnits)
	require.Nil(t, head.ClosedAt)
	var children int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("parent_run_id = ?", head.ID).Count(&children).Error)
	require.Zero(t, children)
}

func TestPlanningFailureStoresInterruptedWhenExpired(t *testing.T) {
	var gdb *gorm.DB
	expire := true
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		if expire {
			require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE resource_type = 'planning' AND status = 'running'`).Error)
		}
		return Plan{}, errors.New("raw provider failure")
	}, fetch: emptySnapshot}
	var row *models.CloudAccount
	var engine *Engine
	gdb, row, engine, _ = setupScopedEngine(t, p)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "failed", head.Status)
	require.EqualValues(t, 43211, head.ErrorCode)
	require.Equal(t, "sync run interrupted", head.Error)
	require.Equal(t, "expired", *head.CloseReason)

	expire = false
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head = unitRun(t, gdb, "planning")
	require.EqualValues(t, 43208, head.ErrorCode)
	require.Equal(t, "planning_failed", *head.CloseReason)
}

// An expired head refuses the planning success inside the pin transaction:
// the pin rolls back and the failure path stores the interruption.
func TestPlanningSuccessOnExpiredHeadRollsBackPin(t *testing.T) {
	var gdb *gorm.DB
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE resource_type = 'planning'`).Error)
		return Plan{ExternalAccountID: "verified-late", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: emptySnapshot}
	var row *models.CloudAccount
	var engine *Engine
	gdb, row, engine, _ = setupScopedEngine(t, p)
	before := externalAccountID(t, gdb, row.ID)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	require.Equal(t, before, externalAccountID(t, gdb, row.ID))
	head := unitRun(t, gdb, "planning")
	require.EqualValues(t, 43211, head.ErrorCode)
	require.Nil(t, head.PlannedUnits)
	require.Equal(t, "expired", *head.CloseReason)
}

// An expired unit run stores the interruption, never the ordinary failure.
func TestUnitFailureStoresInterruptedWhenExpired(t *testing.T) {
	var gdb *gorm.DB
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE resource_type = 'instance'`).Error)
		return Snapshot{}, errors.New("raw fetch failure")
	}}
	var row *models.CloudAccount
	var engine *Engine
	gdb, row, engine, _ = setupScopedEngine(t, p)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	run := unitRun(t, gdb, "instance")
	require.Equal(t, "failed", run.Status)
	require.EqualValues(t, 43211, run.ErrorCode)
}

func TestEngineHostSkew(t *testing.T) {
	const tolerance = 150 * time.Millisecond
	type observation struct {
		deadline, fetchAt time.Time
	}
	run := func(t *testing.T, ctx context.Context, units []Unit, planDelay time.Duration, observe func(*runs.Head)) (observation, time.Time) {
		var obs observation
		p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
			time.Sleep(planDelay)
			return Plan{ExternalAccountID: "verified", Units: units}, nil
		}, fetch: func(ctx context.Context, unit Unit, key *credentials.CloudKey) (Snapshot, error) {
			// Only the first unit is observed.
			if obs.fetchAt.IsZero() {
				obs.fetchAt = time.Now()
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				obs.deadline = deadline
			}
			return emptySnapshot(ctx, unit, key)
		}}
		_, row, engine, _ := setupScopedEngine(t, p)
		if observe != nil {
			setHeadObserved(t, observe)
		}
		start := time.Now()
		require.NoError(t, engine.RunAccount(ctx, row.ID, "cron", nil))
		return obs, start
	}
	unit := func(budget time.Duration) []Unit {
		u := regionUnit("instance", "us-east-1")
		u.Budget = budget
		return []Unit{u}
	}
	near := func(t *testing.T, want, got time.Time) {
		t.Helper()
		require.WithinDuration(t, want, got, tolerance)
	}
	for _, skew := range []time.Duration{-time.Hour, time.Hour} {
		t.Run("db pair shifted "+skew.String(), func(t *testing.T) {
			obs, start := run(t, context.Background(), unit(10*time.Minute), 0, func(h *runs.Head) {
				h.StartedAt, h.ExpiresAt = h.StartedAt.Add(skew), h.ExpiresAt.Add(skew)
			})
			// The plan budget (10m) wins; a skewed absolute host deadline would be 1h off.
			near(t, start.Add(10*time.Minute), obs.deadline)
		})
	}
	t.Run("unit budget wins", func(t *testing.T) {
		obs, _ := run(t, context.Background(), append(unit(time.Minute), regionUnit("database", "us-east-1")), 0, nil)
		near(t, obs.fetchAt.Add(time.Minute), obs.deadline)
	})
	t.Run("plan budget wins", func(t *testing.T) {
		obs, start := run(t, context.Background(), unit(3*time.Minute), 400*time.Millisecond, nil)
		near(t, start.Add(3*time.Minute), obs.deadline)
		require.True(t, obs.deadline.Before(obs.fetchAt.Add(3*time.Minute-200*time.Millisecond)), "planning time consumes the plan budget")
	})
	t.Run("round deadline wins", func(t *testing.T) {
		var shortened time.Time
		obs, _ := run(t, context.Background(), unit(10*time.Minute), 0, func(h *runs.Head) {
			// A head with only two minutes of DB lifetime left beyond the margin.
			h.ExpiresAt = h.StartedAt.Add(runs.ExpiryMargin + 2*time.Minute)
			shortened = time.Now()
		})
		near(t, shortened.Add(2*time.Minute), obs.deadline)
	})
	t.Run("inherited account deadline wins", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		parent, _ := ctx.Deadline()
		obs, _ := run(t, ctx, unit(10*time.Minute), 0, nil)
		require.Equal(t, parent, obs.deadline)
	})
}

// Review carry-over from Task 3: a run already finalised, or expired, cannot
// publish, even with a matching token and sweep time.
func TestFenceRejectsFinalisedOrExpiredRun(t *testing.T) {
	for name, mutate := range map[string]string{
		"finalised": `UPDATE assets_sync_runs SET status = 'failed', error_code = 43211 WHERE id = ?`,
		"expired":   `UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			gdb, _, unit := awsFenceAccount(t)
			a, sa := admitTestUnit(t, gdb, unit)
			require.NoError(t, gdb.Exec(mutate, sa.RunID).Error)
			called := false
			snap := instanceSnapshot(a, "x")
			inner := snap.Publish
			snap.Publish = func(ctx context.Context, tx *gorm.DB) (Stats, error) {
				called = true
				return inner(ctx, tx)
			}
			_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, a, snap, sa)
			require.ErrorIs(t, err, ErrStaleAttempt)
			require.False(t, called)
			require.Nil(t, readFence(t, gdb, unit))
			var count int64
			require.NoError(t, gdb.Model(&models.AWSInstance{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
