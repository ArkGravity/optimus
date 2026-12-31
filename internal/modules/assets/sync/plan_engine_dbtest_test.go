//go:build dbtest

package sync

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

const (
	planElemDB       = "database/region/us-east-1/us-east-1"
	planElemInstance = "instance/region/us-east-1/us-east-1"
)

// twoUnitProvider plans instance and database in us-east-1 and publishes
// nothing.
func twoUnitProvider(identity string) *fixtureProvider {
	return &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: identity, Units: []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1")}}, nil
	}, fetch: emptySnapshot}
}

func childCount(t *testing.T, gdb *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("parent_run_id IS NOT NULL").Count(&n).Error)
	return n
}

func TestRoundPlanRollback(t *testing.T) {
	gdb, row, engine, _ := setupScopedEngine(t, twoUnitProvider("verified-rollback"))
	before := externalAccountID(t, gdb, row.ID)
	var stages []string
	setRoundFailpoint(t, func(stage string) error {
		stages = append(stages, stage)
		if stage == "after_plan" {
			return errors.New("forced failure after the plan write")
		}
		return nil
	})
	err := engine.RunAccount(context.Background(), row.ID, "cron", nil)
	require.Error(t, err)
	require.Equal(t, []string{"after_pin", "after_plan"}, stages)
	head := unitRun(t, gdb, "planning")
	requireStored(t, head, apperr.CodeDBError, "asset persistence failed")
	require.Nil(t, head.PlanID)
	require.Nil(t, head.PlannedUnits)
	require.Zero(t, countRows(t, gdb, "assets_sync_plans"), "the plan rolled back with the pin")
	require.Equal(t, before, externalAccountID(t, gdb, row.ID), "the pinned identity is unchanged")
	require.Zero(t, childCount(t, gdb))
}

func TestRoundPlanHashMismatch(t *testing.T) {
	gdb, row, engine, _ := setupScopedEngine(t, twoUnitProvider("verified-mismatch"))
	var logs bytes.Buffer
	engine.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	before := externalAccountID(t, gdb, row.ID)
	// A forged row under the account's plan hash with other units.
	hash := runs.PlanHash([]string{planElemDB, planElemInstance})
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[]`,
		hash, models.StringArray{planElemInstance}).Error)

	err := engine.RunAccount(context.Background(), row.ID, "cron", nil)
	require.Error(t, err)
	head := unitRun(t, gdb, "planning")
	requireStored(t, head, apperr.CodeDBError, "asset persistence failed")
	require.NotNil(t, head.CloseReason)
	require.Equal(t, runs.ClosePlanningFailed, *head.CloseReason)
	for _, element := range []string{planElemDB, planElemInstance} {
		require.NotContains(t, head.Error, element)
		require.NotContains(t, err.Error(), element)
		require.NotContains(t, logs.String(), element)
	}
	require.Nil(t, head.PlanID)
	require.Nil(t, head.PlannedUnits)
	require.Equal(t, before, externalAccountID(t, gdb, row.ID), "the pinned identity is unchanged")
	require.Zero(t, childCount(t, gdb))
	require.EqualValues(t, 1, countRows(t, gdb, "assets_sync_plans"))
}

func TestRoundPlanReusedAcrossRounds(t *testing.T) {
	gdb, row, engine, _ := setupScopedEngine(t, twoUnitProvider("verified-reuse"))
	ctx := context.Background()
	require.NoError(t, engine.RunAccount(ctx, row.ID, "cron", nil))
	require.NoError(t, engine.RunAccount(ctx, row.ID, "cron", nil))
	var heads []models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = 'planning'").Order("id").Find(&heads).Error)
	require.Len(t, heads, 2)
	for _, head := range heads {
		require.Equal(t, "success", head.Status)
		require.NotNil(t, head.PlanID)
		require.Nil(t, head.PlannedUnits)
	}
	require.Equal(t, *heads[0].PlanID, *heads[1].PlanID, "both rounds share one plan")
	require.EqualValues(t, 1, countRows(t, gdb, "assets_sync_plans"))

	repo := runs.NewRepo(gdb)
	type unitView struct{ Identity, State string }
	view := func(id uint64) (runs.RoundItem, []unitView) {
		d, err := repo.Round(ctx, scope.System(), id)
		require.NoError(t, err)
		require.Empty(t, d.UnplannedRuns)
		units := make([]unitView, len(d.Units))
		for i, u := range d.Units {
			units[i] = unitView{u.Identity, u.State}
		}
		return d.RoundItem, units
	}
	first, firstUnits := view(heads[0].ID)
	second, secondUnits := view(heads[1].ID)
	require.Len(t, firstUnits, 2)
	require.Equal(t, firstUnits, secondUnits)
	for _, item := range []runs.RoundItem{first, second} {
		require.EqualValues(t, 2, item.Planned)
		require.Equal(t, runs.CloseCompleted, *item.CloseReason)
	}
	require.Equal(t, []int64{first.Succeeded, first.Empty, first.Failed}, []int64{second.Succeeded, second.Empty, second.Failed})
}
