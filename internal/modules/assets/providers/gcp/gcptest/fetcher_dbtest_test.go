//go:build dbtest

package gcptest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp/gcptest"
)

func TestFetcherPublishesScriptedRoundsThroughRealPublishers(t *testing.T) {
	env := assetstest.NewEnv(t, "gcp", "us-central1", "europe-west1")
	f := gcptest.NewFetcher()
	f.Zones("us-central1", "us-central1-b", "us-central1-a")
	f.Round("network", "global", []models.GCPNetwork{{NetworkID: "1"}})
	f.Round("subnet", "europe-west1", []models.GCPSubnet{{SubnetID: "101"}})
	f.Round("instance", "us-central1-b", []models.GCPInstance{{InstanceID: "201"}})
	engine := gcptest.NewEngine(t, env, f)
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))

	var locations []string
	require.NoError(t, env.DB.Model(&models.AssetsSyncRun{}).Where("resource_type <> 'planning'").Order("id").
		Select("resource_type || '/' || location").Scan(&locations).Error)
	require.Equal(t, []string{"network/global", "firewall/global", "subnet/europe-west1", "database/europe-west1", "subnet/us-central1", "database/us-central1",
		"instance/europe-west1-a", "instance/us-central1-a", "instance/us-central1-b"}, locations)
	var instance models.GCPInstance
	require.NoError(t, env.DB.First(&instance).Error)
	require.Equal(t, "us-central1-b", instance.Zone)
	require.Equal(t, "us-central1", instance.Region)
	var subnet models.GCPSubnet
	require.NoError(t, env.DB.First(&subnet).Error)
	require.Equal(t, "europe-west1", subnet.Region)
	var network models.GCPNetwork
	require.NoError(t, env.DB.First(&network).Error)
	require.Equal(t, "1", network.NetworkID)
}
