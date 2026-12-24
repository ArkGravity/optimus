//go:build dbtest

package assets

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestConsumer_HiddenInstanceDoesNotCauseAmbiguity(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "consumer-scope-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "consumer-scope-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "consumer-scope-b", "us-east-1")
	c := dbtest.SeedCloudAccount(t, gdb, key.ID, "consumer-scope-c", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	ip := net.ParseIP("10.9.0.1")
	for _, row := range []models.AWSInstance{
		{CloudAccountID: a.ID, Region: "us-east-1", InstanceID: "i-a", Name: "a", PrivateIP: &ip, VPCID: "vpc-x", LastSeenAt: now},
		{CloudAccountID: b.ID, Region: "us-east-1", InstanceID: "i-b", Name: "b", PrivateIP: &ip, VPCID: "vpc-x", LastSeenAt: now},
		{CloudAccountID: c.ID, Region: "us-east-1", InstanceID: "i-c", Name: "c", VPCID: "vpc-x", LastSeenAt: now},
	} {
		require.NoError(t, gdb.Create(&row).Error)
	}
	require.NoError(t, gdb.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", c.ID).Error)

	cons := NewConsumer(gdb)
	ctx := context.Background()
	addr := netip.MustParseAddr("10.9.0.1")
	onlyA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}}}
	networkAll := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AllAccounts: true, Families: []scope.Family{scope.FamilyNetwork}}}}

	// Without restriction both instances match: ambiguous.
	_, err := cons.LookupInstanceByPrivateIP(ctx, scope.System(), addr)
	require.ErrorIs(t, err, ErrAssetsInstanceAmbiguous)
	// The hidden one is filtered before ambiguity is judged.
	got, err := cons.LookupInstanceByPrivateIP(ctx, onlyA, addr)
	require.NoError(t, err)
	require.Equal(t, "i-a", got.InstanceID)
	got, err = cons.LookupInstanceByPrivateIPScoped(ctx, onlyA, addr, InstanceScope{Provider: "aws"})
	require.NoError(t, err)
	require.Equal(t, "i-a", got.InstanceID)
	for _, g := range []scope.Grants{networkAll, {}} {
		_, err = cons.LookupInstanceByPrivateIP(ctx, g, addr)
		require.ErrorIs(t, err, ErrAssetsInstanceNotFound)
	}

	// ID lookups.
	got, err = cons.LookupInstanceByID(ctx, onlyA, int64(a.ID), "us-east-1", "i-a")
	require.NoError(t, err)
	require.Equal(t, "i-a", got.InstanceID)
	_, err = cons.LookupInstanceByID(ctx, onlyA, int64(b.ID), "us-east-1", "i-b")
	require.ErrorIs(t, err, ErrAssetsInstanceNotFound)
	_, err = cons.LookupInstanceByID(ctx, networkAll, int64(a.ID), "us-east-1", "i-a")
	require.ErrorIs(t, err, ErrAssetsInstanceNotFound)
	// Soft-deleted accounts are hidden even from System().
	_, err = cons.LookupInstanceByID(ctx, scope.System(), int64(c.ID), "us-east-1", "i-c")
	require.ErrorIs(t, err, ErrAssetsInstanceNotFound)

	// VPC lists.
	list, err := cons.ListInstancesByVPC(ctx, onlyA, int64(a.ID), "us-east-1", "vpc-x")
	require.NoError(t, err)
	require.Len(t, list, 1)
	list, err = cons.ListInstancesByVPC(ctx, onlyA, int64(b.ID), "us-east-1", "vpc-x")
	require.NoError(t, err)
	require.Empty(t, list)
	list, err = cons.ListInstancesByVPC(ctx, scope.Grants{}, int64(a.ID), "us-east-1", "vpc-x")
	require.NoError(t, err)
	require.Empty(t, list)
	list, err = cons.ListInstancesByVPC(ctx, scope.System(), int64(c.ID), "us-east-1", "vpc-x")
	require.NoError(t, err)
	require.Empty(t, list)
}
