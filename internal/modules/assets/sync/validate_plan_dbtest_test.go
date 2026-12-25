//go:build dbtest

package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// An AWS plan carrying a unit no AWS provider produces must fail planning
// before the identity pin runs.
func TestValidatePlanRejectsUnproducedUnits(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "123456789012", Units: []Unit{regionUnit("instance", "us-east-1"), regionUnit("subnet", "us-east-1")}}, nil
	}, fetch: func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
		t.Fatal("fetch after rejected plan")
		return Snapshot{}, nil
	}}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.Empty(t, row.ExternalAccountID)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))

	var found []models.AssetsSyncRun
	require.NoError(t, gdb.Find(&found).Error)
	require.Len(t, found, 1)
	require.Equal(t, "planning", found[0].ResourceType)
	require.Equal(t, "failed", found[0].Status)
	require.Equal(t, int32(errs.CodeAssetsConfig), found[0].ErrorCode)
	require.Equal(t, int32(43205), found[0].ErrorCode)

	var after models.CloudAccount
	require.NoError(t, gdb.First(&after, row.ID).Error)
	require.Empty(t, after.ExternalAccountID, "pin must not run for a rejected plan")
}
