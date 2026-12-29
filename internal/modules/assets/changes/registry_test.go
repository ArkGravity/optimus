package changes

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// matrixUnits restates the 13 matrix units independently of unitspec.
var matrixUnits = [][2]string{
	{"aws", "instance"}, {"aws", "network"}, {"aws", "database"}, {"aws", "security_group"},
	{"aliyun", "instance"}, {"aliyun", "network"}, {"aliyun", "database"}, {"aliyun", "security_group"},
	{"gcp", "network"}, {"gcp", "firewall"}, {"gcp", "subnet"}, {"gcp", "database"}, {"gcp", "instance"},
}

func TestRegistryEqualsUnitspecAndCascadeAllowlist(t *testing.T) {
	var tables []string
	for _, pu := range matrixUnits {
		specs, err := specsFor(pu[0], pu[1])
		require.NoError(t, err, "%s/%s", pu[0], pu[1])
		require.Equal(t, len(unitspec.Descriptors(pu[0], pu[1])), len(specs))
		for i, s := range specs {
			require.Equal(t, pu[0], s.Provider)
			require.Equal(t, unitspec.Descriptors(pu[0], pu[1])[i], s.Descriptor)
			switch s.Family {
			case "instance", "database":
				require.NotEmpty(t, s.rawColumns, s.Table)
			default:
				require.Empty(t, s.rawColumns, s.Table)
			}
			tables = append(tables, s.Table)
		}
	}
	want := slices.Clone(unitspec.Tables())
	slices.Sort(want)
	slices.Sort(tables)
	require.Equal(t, want, tables)
	require.Len(t, tables, 15)

	for _, bad := range [][2]string{{"aws", "subnet"}, {"gcp", "security_group"}, {"aws", "planning"}, {"other", "instance"}, {"", ""}} {
		_, err := specsFor(bad[0], bad[1])
		require.ErrorIs(t, err, unitspec.ErrInvalid, "%v", bad)
	}
}

func TestRegistryRawColumns(t *testing.T) {
	want := map[string]string{
		"aws_instances":    "state, COALESCE(host(private_ip), ''), COALESCE(host(public_ip), '')",
		"aliyun_instances": "native_status, network_interfaces",
		"gcp_instances":    "native_status, network_interfaces",
		"aws_databases":    "publicly_accessible, engine_version",
		"aliyun_databases": "publicly_accessible, engine_version",
		"gcp_databases":    "publicly_accessible, engine_version",
	}
	got := map[string]string{}
	for _, pu := range matrixUnits {
		specs, err := specsFor(pu[0], pu[1])
		require.NoError(t, err)
		for _, s := range specs {
			if s.rawColumns != "" {
				got[s.Table] = s.rawColumns
			}
		}
	}
	require.Equal(t, want, got)
}

func TestRegistryQueriesUseUnitScope(t *testing.T) {
	specs, err := specsFor("aws", "instance")
	require.NoError(t, err)
	u := unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-east-1"}
	where, args, err := unitScope(specs[0].Descriptor, 7, u)
	require.NoError(t, err)
	wantWhere, wantArgs, err := unitspec.LocationPredicate(specs[0].Descriptor, 7, u)
	require.NoError(t, err)
	require.Equal(t, wantWhere, where)
	require.Equal(t, wantArgs, args)
	require.Equal(t, "SELECT id, instance_id, region, last_seen_at, deleted_at, state, COALESCE(host(private_ip), ''), COALESCE(host(public_ip), '') FROM aws_instances WHERE (cloud_account_id = ? AND region = ?) AND deleted_at IS NULL ORDER BY id",
		specs[0].liveQuery(where))
	require.Equal(t, "SELECT id, instance_id, region, last_seen_at, deleted_at FROM aws_instances WHERE (cloud_account_id = ? AND region = ?) AND deleted_at IS NOT NULL ORDER BY id",
		specs[0].tombstoneQuery(where))

	gcpNet, err := specsFor("gcp", "network")
	require.NoError(t, err)
	_, _, err = unitScope(gcpNet[0].Descriptor, 7, u)
	require.ErrorIs(t, err, unitspec.ErrInvalid)
}
