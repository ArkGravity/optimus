//go:build dbtest

package sync

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

func unitRun(t *testing.T, gdb *gorm.DB, resourceType string) models.AssetsSyncRun {
	t.Helper()
	var run models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = ?", resourceType).Order("id DESC").First(&run).Error)
	return run
}

func TestFenceEngineStaleUnitStores43101AndLaterUnitsPublish(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1")}}, nil
	}, fetch: func(_ context.Context, unit Unit, _ *credentials.CloudKey) (Snapshot, error) {
		return Snapshot{Complete: true, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
			if unit.ResourceType == "instance" {
				return Stats{}, tx.WithContext(ctx).Create(&models.AWSInstance{CloudAccountID: unit.Scope.AccountID, Region: unit.Region, InstanceID: "stale", LastSeenAt: unit.SweepAt}).Error
			}
			return Stats{Seen: 1}, tx.WithContext(ctx).Create(&models.AWSDatabase{CloudAccountID: unit.Scope.AccountID, Region: unit.Region, DBInstanceID: "fresh", LastSeenAt: unit.SweepAt}).Error
		}}, nil
	}}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	// A newer attempt of the instance unit has already been accepted.
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, accepted_attempt, accepted_sweep_at)
VALUES (?, 'instance', 'region', 'us-east-1', 'us-east-1', 9000000000000000000, '-infinity')`, row.ID).Error)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	stale := unitRun(t, gdb, "instance")
	require.Equal(t, "failed", stale.Status)
	require.EqualValues(t, 43101, stale.ErrorCode)
	require.Equal(t, "a newer sync of this unit already committed", stale.Error)
	var instances int64
	require.NoError(t, gdb.Model(&models.AWSInstance{}).Count(&instances).Error)
	require.Zero(t, instances)
	database := unitRun(t, gdb, "database")
	require.Equal(t, "success", database.Status)
	require.EqualValues(t, 1, database.ItemsSeen)
	unit := regionUnit("database", "us-east-1")
	unit.Scope = account.CaptureScope(*row)
	fence := readFence(t, gdb, unit)
	require.NotNil(t, fence)
	require.Equal(t, database.ID, *fence.AcceptedRunID)
}

func TestFenceEngineForeignTimestampStores10002(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: func(_ context.Context, unit Unit, _ *credentials.CloudKey) (Snapshot, error) {
		return Snapshot{Complete: true, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
			return Stats{Seen: 1}, tx.WithContext(ctx).Create(&models.AWSInstance{CloudAccountID: unit.Scope.AccountID, Region: unit.Region, InstanceID: "host-clock", LastSeenAt: time.Now()}).Error
		}}, nil
	}}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	run := unitRun(t, gdb, "instance")
	require.Equal(t, "failed", run.Status)
	require.EqualValues(t, 10002, run.ErrorCode)
	require.Equal(t, "asset persistence failed", run.Error)
	var count int64
	require.NoError(t, gdb.Model(&models.AWSInstance{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestFenceEngineFirstEmptyAndPopulatedUnitsSucceed(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1")}}, nil
	}, fetch: func(_ context.Context, unit Unit, _ *credentials.CloudKey) (Snapshot, error) {
		return Snapshot{Complete: true, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
			if unit.ResourceType == "database" {
				return Stats{}, nil
			}
			return Stats{Seen: 1}, tx.WithContext(ctx).Create(&models.AWSInstance{CloudAccountID: unit.Scope.AccountID, Region: unit.Region, InstanceID: "first", LastSeenAt: unit.SweepAt}).Error
		}}, nil
	}}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	planning := unitRun(t, gdb, "planning")
	for _, resourceType := range []string{"instance", "database"} {
		run := unitRun(t, gdb, resourceType)
		require.Equal(t, "success", run.Status, resourceType)
		require.NotNil(t, run.Attempt)
		require.NotNil(t, run.ParentRunID)
		require.Equal(t, planning.ID, *run.ParentRunID)
		require.NotNil(t, run.RoundVersion)
		require.EqualValues(t, 1, *run.RoundVersion)
		unit := regionUnit(resourceType, "us-east-1")
		unit.Scope = account.CaptureScope(*row)
		fence := readFence(t, gdb, unit)
		require.NotNil(t, fence, resourceType)
		require.Equal(t, *run.Attempt, *fence.AcceptedAttempt)
		require.Equal(t, run.ID, *fence.AcceptedRunID)
		require.True(t, fenceSweepEquals(t, gdb, unit, run.StartedAt), "the run's DB start is the accepted sweep time")
	}
	var instance models.AWSInstance
	require.NoError(t, gdb.First(&instance).Error)
	require.True(t, instance.LastSeenAt.Equal(unitRun(t, gdb, "instance").StartedAt))
}
