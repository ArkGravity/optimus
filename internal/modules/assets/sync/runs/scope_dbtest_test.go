//go:build dbtest

package runs

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestSyncRuns_WholeAccountReadOnly(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "scope-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-b", "us-east-1")
	now := time.Now()
	runA := models.AssetsSyncRun{CloudAccountID: a.ID, Region: "us-east-1", Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, ResourceType: "instance", StartedAt: now, Status: "success", Trigger: "cron"}
	runB := runA
	runB.CloudAccountID = b.ID
	require.NoError(t, gdb.Create(&runA).Error)
	require.NoError(t, gdb.Create(&runB).Error)
	repo := NewRepo(gdb)
	filter := ListFilter{Page: 1, Size: 20}

	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	cases := []struct {
		name   string
		grants scope.Grants
		want   []uint64
	}{
		{"zero grants", scope.Grants{}, nil},
		{"single family", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}}}, nil},
		{"database only", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: []scope.Family{scope.FamilyDatabase}}}}, nil},
		{"partial grants not merged", scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall}},
			{PolicyID: 2, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		}}, nil},
		{"conditioned", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: all, NamePattern: "db-*"}}}, nil},
		{"action only", scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionManage}}}, nil},
		{"whole account", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: all}}}, []uint64{runA.ID}},
		{"all accounts", scope.Grants{Read: []scope.ReadGrant{{AllAccounts: true, Families: all}}}, []uint64{runB.ID, runA.ID}},
		{"system", scope.System(), []uint64{runB.ID, runA.ID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := repo.List(context.Background(), tc.grants, filter)
			require.NoError(t, err)
			require.False(t, page.AsOf.IsZero(), "every page carries as_of")
			items, total := page.Items, page.Total
			require.EqualValues(t, len(tc.want), total)
			ids := make([]uint64, 0, len(items))
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			if len(tc.want) == 0 {
				require.Empty(t, ids)
			} else {
				require.Equal(t, tc.want, ids)
			}
		})
	}
}
