//go:build dbtest

package vpc

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestVPCNumericParent_Scoped(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "vpc-scope-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "vpc-scope-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "vpc-scope-b", "us-east-1")
	c := dbtest.SeedCloudAccount(t, gdb, key.ID, "vpc-scope-c", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	vpcs := map[string]*models.AWSVPC{}
	for name, acct := range map[string]*models.CloudAccount{"a": a, "b": b, "c": c} {
		v := &models.AWSVPC{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: "vpc-" + name, Name: name, LastSeenAt: now}
		require.NoError(t, gdb.Create(v).Error)
		require.NoError(t, gdb.Create(&models.AWSSubnet{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: v.VPCID, SubnetID: "subnet-" + name, Name: "subnet-" + name, LastSeenAt: now}).Error)
		vpcs[name] = v
	}
	require.NoError(t, gdb.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", c.ID).Error)

	svc := NewService(NewRepo(gdb))
	networkA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}}}}
	instanceAll := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}}}

	requireNotFound := func(err error) {
		t.Helper()
		var biz *apperr.BizError
		require.ErrorAs(t, err, &biz)
		require.Equal(t, errs.CodeAssetsVPCNotFound, biz.Code)
	}
	subnets := func(g scope.Grants, id uint64) (*SubnetListResponse, error) {
		return svc.ListSubnetsByVPCRowID(scope.WithGrants(context.Background(), g), id, SubnetListQuery{})
	}

	res, err := subnets(networkA, vpcs["a"].ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Total)
	require.Equal(t, "subnet-a", res.Items[0].SubnetID)

	// A hidden parent answers exactly like a missing one.
	_, missingErr := subnets(networkA, 999999)
	requireNotFound(missingErr)
	for _, g := range []scope.Grants{networkA, instanceAll, {}} {
		_, err = subnets(g, vpcs["b"].ID)
		requireNotFound(err)
	}
	// A parent on a soft-deleted account is hidden even from System().
	_, err = subnets(scope.System(), vpcs["c"].ID)
	requireNotFound(err)
	res, err = subnets(scope.System(), vpcs["b"].ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Total)
}

// One Grants value with a network policy on A and only instance read plus a
// manage action on B: B's parent answers like a missing ID.
func TestVPCNumericParent_ScopedMixedGrants(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "vpc-mixed-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "vpc-mixed-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "vpc-mixed-b", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	vpcs := map[string]*models.AWSVPC{}
	for name, acct := range map[string]*models.CloudAccount{"a": a, "b": b} {
		v := &models.AWSVPC{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: "vpc-" + name, Name: name, LastSeenAt: now}
		require.NoError(t, gdb.Create(v).Error)
		for _, suffix := range []string{"1", "2"} {
			require.NoError(t, gdb.Create(&models.AWSSubnet{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: v.VPCID, SubnetID: "subnet-" + name + suffix, Name: "subnet-" + name + suffix, LastSeenAt: now}).Error)
		}
		vpcs[name] = v
	}
	g := scope.Grants{
		Read: []scope.ReadGrant{
			{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}},
			{PolicyID: 2, AccountID: b.ID, Families: []scope.Family{scope.FamilyInstance}},
		},
		Actions: []scope.ActionGrant{{PolicyID: 3, AccountID: b.ID, Action: scope.ActionManage}},
	}
	ctx := scope.WithGrants(context.Background(), g)
	svc := NewService(NewRepo(gdb))

	res, err := svc.ListSubnetsByVPCRowID(ctx, vpcs["a"].ID, SubnetListQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Total)
	require.Len(t, res.Items, 2)

	code := func(err error) apperr.Code {
		t.Helper()
		var biz *apperr.BizError
		require.ErrorAs(t, err, &biz)
		return biz.Code
	}
	_, missing := svc.ListSubnetsByVPCRowID(ctx, 999999, SubnetListQuery{})
	_, hidden := svc.ListSubnetsByVPCRowID(ctx, vpcs["b"].ID, SubnetListQuery{})
	require.Equal(t, errs.CodeAssetsVPCNotFound, code(missing))
	require.Equal(t, code(missing), code(hidden))
}
