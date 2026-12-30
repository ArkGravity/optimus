package query

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestScopedFamilyRelation(t *testing.T) {
	_, _, ok := ScopedFamilyRelation(scope.Grants{}, "instance", "")
	require.False(t, ok, "no grant produces no SQL")
	instanceOnly := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: 3, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"eu-west-1"}}}}
	_, _, ok = ScopedFamilyRelation(instanceOnly, "vpc", "")
	require.False(t, ok, "a family outside the grant produces no SQL")
	_, _, ok = ScopedFamilyRelation(scope.System(), "eip", "")
	require.False(t, ok, "unknown family")
	_, _, ok = ScopedFamilyRelation(scope.System(), "instance", "azure")
	require.False(t, ok, "unknown provider")

	sql, args, ok := ScopedFamilyRelation(instanceOnly, "instance", "aws")
	require.True(t, ok)
	require.True(t, strings.HasPrefix(sql, "SELECT p.id, p.provider, p.cloud_account_id, p.cloud_account_name, p.name, p.region, p.zone, p.deleted_at FROM ("))
	require.Contains(t, sql, "FROM aws_instances r")
	require.NotContains(t, sql, "aliyun_instances")
	require.True(t, strings.HasSuffix(sql, ") p WHERE ((p.cloud_account_id = ? AND p.region = ANY(?::text[]))) AND p.deleted_at IS NULL"), sql)
	require.Len(t, args, 2)

	sql, _, ok = ScopedFamilyRelation(scope.System(), "subnet", "")
	require.True(t, ok)
	require.Contains(t, sql, "aws_subnets")
	require.Contains(t, sql, "aliyun_vswitches")
	require.Contains(t, sql, "gcp_subnets")
	require.True(t, strings.HasSuffix(sql, ") p WHERE TRUE"), "System() reads deleted rows: %s", sql)

	families := []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	mixed := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: 4, Families: families}, {PolicyID: 3, AccountID: 5, Families: []scope.Family{scope.FamilyDatabase}}}}
	sql, args, ok = ScopedFamilyRelation(mixed, "database", "gcp")
	require.True(t, ok)
	require.True(t, strings.HasSuffix(sql, " AND (p.deleted_at IS NULL OR p.cloud_account_id IN (?))"), sql)
	require.Equal(t, []any{uint64(4), uint64(5), uint64(4)}, args)
}
