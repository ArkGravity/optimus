//go:build dbtest

package query

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// seedEveryProjection stores, for each account, one active and one deleted
// row of every projection (instance, VPC, subnet, firewall, database) and
// returns family -> name -> asset key.
func seedEveryProjection(t *testing.T, gdb *gorm.DB, accounts map[string]uint64) map[string]map[string]string {
	t.Helper()
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	keys := map[string]map[string]string{}
	add := func(family, name string, id uint64) {
		if keys[family] == nil {
			keys[family] = map[string]string{}
		}
		keys[family][name] = "aws:" + family + ":" + strconv.FormatUint(id, 10)
	}
	for an, acct := range accounts {
		for _, state := range []string{"live", "gone"} {
			p := an + "-" + state + "-"
			inst := models.AWSInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: p + "inst", Name: p + "inst", LastSeenAt: now}
			vpc := models.AWSVPC{CloudAccountID: acct, Region: "us-east-1", VPCID: p + "vpc", Name: p + "vpc", LastSeenAt: now}
			subnet := models.AWSSubnet{CloudAccountID: acct, Region: "us-east-1", VPCID: p + "vpc", SubnetID: p + "subnet", Name: p + "subnet", LastSeenAt: now}
			fw := models.AWSSecurityGroup{CloudAccountID: acct, Region: "us-east-1", GroupID: p + "fw", Name: p + "fw", InboundRules: datatypes.JSON(`[]`), OutboundRules: datatypes.JSON(`[]`), LastSeenAt: now}
			dbRow := models.AWSDatabase{CloudAccountID: acct, Region: "us-east-1", DBInstanceID: p + "db", LastSeenAt: now}
			for _, row := range []any{&inst, &vpc, &subnet, &fw, &dbRow} {
				require.NoError(t, gdb.Create(row).Error)
				if state == "gone" {
					require.NoError(t, gdb.Delete(row).Error)
				}
			}
			add("instance", p+"inst", inst.ID)
			add("vpc", p+"vpc", vpc.ID)
			add("subnet", p+"subnet", subnet.ID)
			add("firewall", p+"fw", fw.ID)
			add("database", p+"db", dbRow.ID)
		}
	}
	return keys
}

// TestDeletedRowsPerProjection: every projection has an active and a deleted
// row per account; include_deleted reveals deleted rows (lists, totals and
// details) only on accounts the caller reads whole.
func TestDeletedRowsPerProjection(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "deleted-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "deleted-a", "us-east-1").ID
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "deleted-b", "us-east-1").ID
	keys := seedEveryProjection(t, gdb, map[string]uint64{"A": a, "B": b})
	repo := NewRepo(gdb)

	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	wholeA := scope.ReadGrant{PolicyID: 1, AccountID: a, Families: all}
	// B is read through one grant per family: every family, never whole.
	splitB := []scope.ReadGrant{
		{PolicyID: 2, AccountID: b, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyInstance}},
		{PolicyID: 3, AccountID: b, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyNetwork}},
	}
	g := scope.Grants{Read: append([]scope.ReadGrant{wholeA}, splitB...)}
	suffix := map[string]string{"instance": "inst", "vpc": "vpc", "subnet": "subnet", "firewall": "fw", "database": "db"}

	for _, fam := range scopedFamilies {
		t.Run(fam, func(t *testing.T) {
			s := suffix[fam]
			require.Equal(t, []string{"A-live-" + s, "B-live-" + s}, scopedList(t, repo, g, fam, false))
			require.Equal(t, []string{"A-gone-" + s, "A-live-" + s, "B-live-" + s}, scopedList(t, repo, g, fam, true))
			require.Equal(t, []string{"A-gone-" + s, "A-live-" + s, "B-gone-" + s, "B-live-" + s}, scopedList(t, repo, scope.System(), fam, true))
			for name, assetKey := range keys[fam] {
				withDeleted := scopedFind(repo, g, fam, assetKey, true)
				withoutDeleted := scopedFind(repo, g, fam, assetKey, false)
				switch name {
				case "A-live-" + s, "B-live-" + s:
					require.NoError(t, withDeleted, name)
					require.NoError(t, withoutDeleted, name)
				case "A-gone-" + s:
					require.NoError(t, withDeleted, name)
					require.True(t, errors.Is(withoutDeleted, gorm.ErrRecordNotFound), name)
				default:
					require.True(t, errors.Is(withDeleted, gorm.ErrRecordNotFound), name)
					require.True(t, errors.Is(withoutDeleted, gorm.ErrRecordNotFound), name)
				}
			}
		})
	}
}

// TestCountByFamilyMatchesLists: the standalone Count of each policy family
// equals the active list total for the same grants; network counts VPCs and
// subnets together, and firewall is included.
func TestCountByFamilyMatchesLists(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "count-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "count-a", "us-east-1").ID
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "count-b", "us-east-1").ID
	seedEveryProjection(t, gdb, map[string]uint64{"A": a, "B": b})
	repo := NewRepo(gdb)
	ctx := context.Background()
	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}

	grants := map[string]scope.Grants{
		"system":      scope.System(),
		"wholeA":      {Read: []scope.ReadGrant{{PolicyID: 1, AccountID: a, Families: all}}},
		"firewallAll": {Read: []scope.ReadGrant{{PolicyID: 2, AllAccounts: true, Families: []scope.Family{scope.FamilyFirewall}}}},
		"networkB":    {Read: []scope.ReadGrant{{PolicyID: 3, AccountID: b, Families: []scope.Family{scope.FamilyNetwork}}}},
		"none":        {},
	}
	for name, g := range grants {
		t.Run(name, func(t *testing.T) {
			listTotal := func(families ...string) int64 {
				var n int64
				for _, fam := range families {
					n += int64(len(scopedList(t, repo, g, fam, false)))
				}
				return n
			}
			for fam, lists := range map[scope.Family][]string{
				scope.FamilyInstance: {"instance"},
				scope.FamilyNetwork:  {"vpc", "subnet"},
				scope.FamilyFirewall: {"firewall"},
				scope.FamilyDatabase: {"database"},
			} {
				n, err := repo.Count(ctx, fam, g)
				require.NoError(t, err)
				require.Equal(t, listTotal(lists...), n, fam)
			}
		})
	}
	n, err := repo.Count(ctx, scope.FamilyFirewall, scope.System())
	require.NoError(t, err)
	require.EqualValues(t, 2, n, "one active firewall per account")
}
