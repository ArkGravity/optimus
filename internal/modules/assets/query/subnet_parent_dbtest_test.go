//go:build dbtest

package query

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestFindSubnetParentNoNetworkGrant calls the parent helper directly with a
// subnet row and grants that do not read the parent's account in the network
// family: the parent is unavailable (ok=false) and no error is returned.
func TestFindSubnetParentNoNetworkGrant(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "parent-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "parent-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "parent-b", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	v := models.AWSVPC{CloudAccountID: a.ID, Region: "us-east-1", VPCID: "vpc-1", Name: "vpc-1", LastSeenAt: now}
	require.NoError(t, gdb.Create(&v).Error)
	sn := models.AWSSubnet{CloudAccountID: a.ID, Region: "us-east-1", VPCID: "vpc-1", SubnetID: "subnet-1", Name: "subnet-1", LastSeenAt: now}
	require.NoError(t, gdb.Create(&sn).Error)

	repo := NewRepo(gdb)
	ctx := context.Background()
	s, err := repo.FindSubnet(ctx, scope.System(), "aws:subnet:"+strconv.FormatUint(sn.ID, 10), false)
	require.NoError(t, err)

	read := func(r scope.ReadGrant) scope.Grants { return scope.Grants{Read: []scope.ReadGrant{r}} }
	for name, g := range map[string]scope.Grants{
		"none":            {},
		"instance on A":   read(scope.ReadGrant{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}),
		"network on B":    read(scope.ReadGrant{PolicyID: 2, AccountID: b.ID, Families: []scope.Family{scope.FamilyNetwork}}),
		"action-only":     {Actions: []scope.ActionGrant{{PolicyID: 3, AllAccounts: true, Action: scope.ActionManage}}},
		"other region":    read(scope.ReadGrant{PolicyID: 4, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}, Regions: []string{"eu-west-1"}}),
		"subnet-only tag": read(scope.ReadGrant{PolicyID: 5, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}, NamePattern: "subnet-*"}),
	} {
		got, ok, err := repo.FindSubnetParent(ctx, g, *s)
		require.NoError(t, err, name)
		require.False(t, ok, name)
		require.Empty(t, got, name)
	}

	// Positive control: a network reader of A sees the parent.
	got, ok, err := repo.FindSubnetParent(ctx, read(scope.ReadGrant{PolicyID: 6, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}}), *s)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "aws:vpc:"+strconv.FormatUint(v.ID, 10), got)
}
