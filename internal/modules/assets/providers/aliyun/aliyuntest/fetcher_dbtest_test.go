//go:build dbtest

package aliyuntest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aliyun/aliyuntest"
)

func TestFetcherPublishesScriptedRoundsThroughRealPublishers(t *testing.T) {
	env := assetstest.NewEnv(t, "aliyun", "cn-hangzhou")
	f := aliyuntest.NewFetcher()
	f.Round("instance", "cn-hangzhou", []models.AliyunInstance{{InstanceID: "i-a"}})
	f.Round("network", "cn-hangzhou", aliyuntest.Network{VPCs: []models.AliyunVPC{{NetworkID: "vpc-a"}}, VSwitches: []models.AliyunVSwitch{{SubnetID: "vsw-a"}}})
	engine := aliyuntest.NewEngine(t, env, f)
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))

	var runs []models.AssetsSyncRun
	require.NoError(t, env.DB.Where("resource_type <> 'planning'").Order("id").Find(&runs).Error)
	require.Len(t, runs, 4)
	for _, run := range runs {
		require.Equal(t, "success", run.Status, run.ResourceType)
	}
	for table, want := range map[string]int64{"aliyun_instances": 1, "aliyun_vpcs": 1, "aliyun_vswitches": 1, "aliyun_databases": 0} {
		var n int64
		require.NoError(t, env.DB.Table(table).Where("deleted_at IS NULL").Count(&n).Error)
		require.Equal(t, want, n, table)
	}

	f.Round("instance", "cn-hangzhou", nil)
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	var live int64
	require.NoError(t, env.DB.Model(&models.AliyunInstance{}).Count(&live).Error)
	require.Zero(t, live, "an empty round prunes the unit")
}
