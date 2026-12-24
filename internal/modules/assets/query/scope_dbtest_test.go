//go:build dbtest

package query

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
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

var scopedFamilies = []string{"instance", "vpc", "subnet", "firewall", "database"}

// scopedList lists one public family and returns the visible row names.
func scopedList(t *testing.T, repo *Repo, g scope.Grants, family string, includeDeleted bool) []string {
	t.Helper()
	ctx := context.Background()
	f := Filter{Page: 1, Size: 200, IncludeDeleted: includeDeleted}
	var names []string
	var total int64
	var err error
	switch family {
	case "instance":
		var rows []Instance
		rows, total, err = repo.ListInstances(ctx, g, f)
		for _, r := range rows {
			names = append(names, r.Name)
		}
	case "vpc":
		var rows []VPC
		rows, total, err = repo.ListVPCs(ctx, g, f)
		for _, r := range rows {
			names = append(names, r.Name)
		}
	case "subnet":
		var rows []Subnet
		rows, total, err = repo.ListSubnets(ctx, g, f)
		for _, r := range rows {
			names = append(names, r.Name)
		}
	case "firewall":
		var rows []Firewall
		rows, total, err = repo.ListFirewalls(ctx, g, f)
		for _, r := range rows {
			names = append(names, r.Name)
		}
	case "database":
		var rows []Database
		rows, total, err = repo.ListDatabases(ctx, g, f)
		for _, r := range rows {
			names = append(names, r.Name)
		}
	}
	require.NoError(t, err, family)
	require.EqualValues(t, len(names), total, family)
	sort.Strings(names)
	return names
}

func scopedFind(repo *Repo, g scope.Grants, family, key string, includeDeleted bool) error {
	ctx := context.Background()
	var err error
	switch family {
	case "instance":
		_, err = repo.FindInstance(ctx, g, key, includeDeleted)
	case "vpc":
		_, err = repo.FindVPC(ctx, g, key, includeDeleted)
	case "subnet":
		_, err = repo.FindSubnet(ctx, g, key, includeDeleted)
	case "firewall":
		_, err = repo.FindFirewall(ctx, g, key, includeDeleted)
	case "database":
		_, err = repo.FindDatabase(ctx, g, key, includeDeleted)
	}
	return err
}

// scopedKeys returns name -> asset key for every row of the family, including
// rows hidden by the account join (read straight from the projection sources).
func scopedKeys(t *testing.T, gdb *gorm.DB, family string) map[string]string {
	t.Helper()
	table := map[string]string{"instance": "aws_instances", "vpc": "aws_vpcs", "subnet": "aws_subnets", "firewall": "aws_security_groups", "database": "aws_databases"}[family]
	nameCol := "name"
	if family == "database" {
		nameCol = "db_instance_id"
	}
	var rows []struct {
		ID   uint64
		Name string
	}
	require.NoError(t, gdb.Raw("SELECT id, "+nameCol+" AS name FROM "+table).Scan(&rows).Error)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Name] = "aws:" + family + ":" + strconv.FormatUint(r.ID, 10)
	}
	return out
}

func TestScopedReads(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "scoped-key")
	accounts := map[string]*models.CloudAccount{
		"A": dbtest.SeedCloudAccount(t, gdb, key.ID, "scoped-a", "us-east-1", "us-west-2"),
		"B": dbtest.SeedCloudAccount(t, gdb, key.ID, "scoped-b", "us-east-1", "us-west-2"),
		"C": dbtest.SeedCloudAccount(t, gdb, key.ID, "scoped-c", "us-east-1", "us-west-2"),
	}
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	regions := map[string]string{"e": "us-east-1", "w": "us-west-2"}
	for an, acct := range accounts {
		for rn, region := range regions {
			p := an + "-" + rn + "-"
			tags := datatypes.JSON(`{"env":"prod"}`)
			require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: acct.ID, Region: region, InstanceID: p + "inst", Name: p + "inst", Tags: tags, LastSeenAt: now}).Error)
			require.NoError(t, gdb.Create(&models.AWSVPC{CloudAccountID: acct.ID, Region: region, VPCID: p + "vpc", Name: p + "vpc", LastSeenAt: now}).Error)
			require.NoError(t, gdb.Create(&models.AWSSubnet{CloudAccountID: acct.ID, Region: region, VPCID: p + "vpc", SubnetID: p + "subnet", Name: p + "subnet", LastSeenAt: now}).Error)
			require.NoError(t, gdb.Create(&models.AWSSecurityGroup{CloudAccountID: acct.ID, Region: region, GroupID: p + "fw", Name: p + "fw", LastSeenAt: now}).Error)
			require.NoError(t, gdb.Create(&models.AWSDatabase{CloudAccountID: acct.ID, Region: region, DBInstanceID: p + "db", LastSeenAt: now}).Error)
			require.NoError(t, gdb.Create(&models.AWSDatabase{CloudAccountID: acct.ID, Region: region, DBInstanceID: p + "scratch", LastSeenAt: now}).Error)
		}
		gone := models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: an + "-gone", Name: an + "-gone", LastSeenAt: now}
		require.NoError(t, gdb.Create(&gone).Error)
		require.NoError(t, gdb.Delete(&gone).Error)
	}
	// Account C is soft-deleted; its rows stay in the tables but are hidden.
	require.NoError(t, gdb.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", accounts["C"].ID).Error)

	a, b := accounts["A"].ID, accounts["B"].ID
	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	wholeA := scope.ReadGrant{PolicyID: 1, AccountID: a, Families: all}
	instanceA := scope.ReadGrant{PolicyID: 2, AccountID: a, Families: []scope.Family{scope.FamilyInstance}}
	instanceB := scope.ReadGrant{PolicyID: 3, AccountID: b, Families: []scope.Family{scope.FamilyInstance}}
	instanceAll := scope.ReadGrant{PolicyID: 4, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}
	dbaA := scope.ReadGrant{PolicyID: 5, AccountID: a, Families: []scope.Family{scope.FamilyDatabase}, Regions: []string{"us-east-1"}, NamePattern: "*-db"}
	actionOnly := scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 6, AllAccounts: true, Action: scope.ActionManage}}}

	type want map[string][]string
	rowsOf := func(accts string, family string, extra ...string) []string {
		var out []string
		for _, an := range accts {
			for _, rn := range []string{"e", "w"} {
				p := string(an) + "-" + rn + "-"
				if family == "database" {
					out = append(out, p+"db", p+"scratch")
				} else {
					out = append(out, p+map[string]string{"instance": "inst", "vpc": "vpc", "subnet": "subnet", "firewall": "fw"}[family])
				}
			}
		}
		out = append(out, extra...)
		sort.Strings(out)
		return out
	}
	everyFamily := func(accts string) want {
		w := want{}
		for _, fam := range scopedFamilies {
			w[fam] = rowsOf(accts, fam)
		}
		return w
	}

	cases := []struct {
		name           string
		grants         scope.Grants
		includeDeleted bool
		want           want
	}{
		{name: "system hides soft-deleted account", grants: scope.System(), want: everyFamily("AB")},
		{name: "system include deleted", grants: scope.System(), includeDeleted: true, want: func() want {
			w := everyFamily("AB")
			w["instance"] = rowsOf("AB", "instance", "A-gone", "B-gone")
			return w
		}()},
		{name: "zero grants deny", grants: scope.Grants{}, want: want{}},
		{name: "action-only grant sees no rows", grants: actionOnly, want: want{}},
		{name: "all-accounts unconditioned instance grant", grants: scope.Grants{Read: []scope.ReadGrant{instanceAll}}, want: want{"instance": rowsOf("AB", "instance")}},
		{name: "database-only grant with region and name pattern", grants: scope.Grants{Read: []scope.ReadGrant{dbaA}}, want: want{"database": {"A-e-db"}}},
		{name: "whole-account read", grants: scope.Grants{Read: []scope.ReadGrant{wholeA}}, want: everyFamily("A")},
		{name: "whole-account include deleted", grants: scope.Grants{Read: []scope.ReadGrant{wholeA}}, includeDeleted: true, want: func() want {
			w := everyFamily("A")
			w["instance"] = rowsOf("A", "instance", "A-gone")
			return w
		}()},
		{name: "partial grant include deleted shows active only", grants: scope.Grants{Read: []scope.ReadGrant{instanceA}}, includeDeleted: true, want: want{"instance": rowsOf("A", "instance")}},
		{name: "mixed whole and partial include deleted", grants: scope.Grants{Read: []scope.ReadGrant{wholeA, instanceB}}, includeDeleted: true, want: func() want {
			w := everyFamily("A")
			w["instance"] = rowsOf("AB", "instance", "A-gone")
			return w
		}()},
	}

	repo := NewRepo(gdb)
	keys := map[string]map[string]string{}
	for _, fam := range scopedFamilies {
		keys[fam] = scopedKeys(t, gdb, fam)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fam := range scopedFamilies {
				got := scopedList(t, repo, tc.grants, fam, tc.includeDeleted)
				expected := tc.want[fam]
				if expected == nil {
					require.Empty(t, got, fam)
				} else {
					require.Equal(t, expected, got, fam)
				}
				visible := map[string]bool{}
				for _, n := range expected {
					visible[n] = true
				}
				for name, assetKey := range keys[fam] {
					err := scopedFind(repo, tc.grants, fam, assetKey, tc.includeDeleted)
					if visible[name] {
						require.NoError(t, err, "%s %s", fam, name)
					} else {
						require.True(t, errors.Is(err, gorm.ErrRecordNotFound), "%s %s: %v", fam, name, err)
					}
				}
			}
		})
	}

	t.Run("subnets by vpc require a visible parent", func(t *testing.T) {
		ctx := context.Background()
		parentA := keys["vpc"]["A-e-vpc"]
		f := Filter{Page: 1, Size: 200}
		_, _, err := repo.ListSubnetsByVPC(ctx, scope.Grants{Read: []scope.ReadGrant{instanceA}}, parentA, f)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, _, err = repo.ListSubnetsByVPC(ctx, scope.Grants{}, parentA, f)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		rows, total, err := repo.ListSubnetsByVPC(ctx, scope.Grants{Read: []scope.ReadGrant{wholeA}}, parentA, f)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Equal(t, "A-e-subnet", rows[0].Name)
		_, _, err = repo.ListSubnetsByVPC(ctx, scope.Grants{Read: []scope.ReadGrant{wholeA}}, keys["vpc"]["B-e-vpc"], f)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, _, err = repo.ListSubnetsByVPC(ctx, scope.System(), keys["vpc"]["C-e-vpc"], f)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	})

	t.Run("client filters never widen a limited grant", func(t *testing.T) {
		ctx := context.Background()
		limited := scope.Grants{Read: []scope.ReadGrant{dbaA}}
		rows, total, err := repo.ListDatabases(ctx, limited, Filter{AccountID: b, Page: 1, Size: 200})
		require.NoError(t, err)
		require.Empty(t, rows)
		require.Zero(t, total)
		rows, total, err = repo.ListDatabases(ctx, limited, Filter{Q: "B-e-db", Page: 1, Size: 200})
		require.NoError(t, err)
		require.Empty(t, rows)
		require.Zero(t, total)
		rows, total, err = repo.ListDatabases(ctx, limited, Filter{Q: "-db", Page: 1, Size: 200})
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Equal(t, "A-e-db", rows[0].Name)
	})

	t.Run("count ANDs every grant set over active rows", func(t *testing.T) {
		ctx := context.Background()
		count := func(fam scope.Family, gs ...scope.Grants) int64 {
			n, err := repo.Count(ctx, fam, gs...)
			require.NoError(t, err)
			return n
		}
		require.EqualValues(t, 8, count(scope.FamilyNetwork, scope.System()))
		require.EqualValues(t, 4, count(scope.FamilyInstance, scope.System()))
		require.EqualValues(t, 8, count(scope.FamilyDatabase, scope.System()))
		require.EqualValues(t, 1, count(scope.FamilyDatabase, scope.System(), scope.Grants{Read: []scope.ReadGrant{dbaA}}))
		require.EqualValues(t, 2, count(scope.FamilyInstance, scope.Grants{Read: []scope.ReadGrant{wholeA}}, scope.Grants{Read: []scope.ReadGrant{instanceAll}}))
		require.EqualValues(t, 0, count(scope.FamilyInstance, scope.Grants{Read: []scope.ReadGrant{instanceA}}, scope.Grants{Read: []scope.ReadGrant{instanceB}}))
		require.EqualValues(t, 0, count(scope.FamilyInstance, actionOnly))
		require.EqualValues(t, 0, count(scope.FamilyInstance))
		_, err := repo.Count(ctx, scope.Family("bogus"), scope.System())
		require.Error(t, err)
	})
}

func TestFirewallDetailStripsPeerGroupIdentity(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "peer-key")
	acctA := dbtest.SeedCloudAccount(t, gdb, key.ID, "peer-a", "cn-hangzhou")
	acctB := dbtest.SeedCloudAccount(t, gdb, key.ID, "peer-b", "cn-hangzhou")
	require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("id IN ?", []uint64{acctA.ID, acctB.ID}).Update("provider", "aliyun").Error)
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	// The native facts use the exact shape the Aliyun collector stores.
	facts := `{"security_group_type":"normal",
	 "aliyun_inbound_rule_facts":[{"rule_index":0,"rule_id":"sgr-in","source_group_id":"sg-b","source_group_name":"peer-b-secret-in","source_group_owner_account":"peer-b-owner-in"}],
	 "aliyun_outbound_rule_facts":[{"rule_index":0,"rule_id":"sgr-out","destination_group_id":"sg-b","destination_group_name":"peer-b-secret-out","destination_group_owner_account":"peer-b-owner-out"}]}`
	rules := func(direction string) datatypes.JSON {
		return datatypes.JSON(`[{"direction":"` + direction + `","protocol":"tcp","target_type":"security_group","target":"sg-b","action":"allow"}]`)
	}
	groupA := models.AliyunSecurityGroup{CloudAccountID: acctA.ID, FirewallID: "sg-a", Name: "group-a", Region: "cn-hangzhou", InboundRules: rules("inbound"), OutboundRules: rules("outbound"), NativeDetails: datatypes.JSON(facts), LastSeenAt: now}
	require.NoError(t, gdb.Create(&groupA).Error)
	groupB := models.AliyunSecurityGroup{CloudAccountID: acctB.ID, FirewallID: "sg-b", Name: "peer-b-secret-in", Region: "cn-hangzhou", LastSeenAt: now}
	require.NoError(t, gdb.Create(&groupB).Error)

	repo := NewRepo(gdb)
	onlyA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: acctA.ID, Families: []scope.Family{scope.FamilyFirewall}}}}
	assetKey := "aliyun:firewall:" + strconv.FormatUint(groupA.ID, 10)
	check := func(t *testing.T) {
		t.Helper()
		row, err := repo.FindFirewall(context.Background(), onlyA, assetKey, false)
		require.NoError(t, err)
		require.Len(t, row.InboundRules, 1)
		require.Len(t, row.OutboundRules, 1)
		require.Equal(t, "sg-b", row.InboundRules[0].Target)
		require.Equal(t, "sg-b", row.NativeDetails.AliyunInboundRuleFacts[0].SourceGroupID)
		require.Equal(t, "sg-b", row.NativeDetails.AliyunOutboundRuleFacts[0].DestinationGroupID)
		raw, err := json.Marshal(row)
		require.NoError(t, err)
		for _, secret := range []string{"peer-b-secret-in", "peer-b-secret-out", "peer-b-owner-in", "peer-b-owner-out"} {
			require.NotContains(t, string(raw), secret)
		}
	}
	_, err := repo.FindFirewall(context.Background(), onlyA, "aliyun:firewall:"+strconv.FormatUint(groupB.ID, 10), false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound, "the peer itself is outside the grant")
	t.Run("peer unauthorized", check)
	require.NoError(t, gdb.Delete(&groupB).Error)
	t.Run("peer soft-deleted", check)
	require.NoError(t, gdb.Unscoped().Delete(&groupB).Error)
	t.Run("peer unmanaged", check)
}

// TestTagGrantEvidenceAliyunDatabase: a tag grant matches Aliyun database rows
// only once their tags were observed, while AWS, GCP and Aliyun ECS rows keep
// matching historic tags. Repo.Count agrees with the list totals.
func TestTagGrantEvidenceAliyunDatabase(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "evidence-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "evidence-a", "us-east-1").ID
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	prod := datatypes.JSON(`{"env":"prod"}`)
	empty, list := datatypes.JSON(`{}`), datatypes.JSON(`[]`)
	for _, row := range []any{
		&models.AliyunDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: "ali-null", Name: "ali-null", Endpoints: list, Tags: prod, NativeDetails: empty, LastSeenAt: now},
		&models.AliyunDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: "ali-seen", Name: "ali-seen", Endpoints: list, Tags: prod, NativeDetails: empty, LastSeenAt: now, TagsObservedAt: &now},
		&models.AliyunDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: "ali-dev", Name: "ali-dev", Endpoints: list, Tags: datatypes.JSON(`{"env":"dev"}`), NativeDetails: empty, LastSeenAt: now, TagsObservedAt: &now},
		&models.AWSDatabase{CloudAccountID: acct, Region: "us-east-1", DBInstanceID: "aws-null", Tags: prod, LastSeenAt: now},
		&models.GCPDatabase{CloudAccountID: acct, Region: "us-east-1", DatabaseID: "gcp-null", Name: "gcp-null", Endpoints: list, Tags: prod, NativeDetails: empty, LastSeenAt: now},
		&models.AliyunInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: "ecs-null", Name: "ecs-null", NetworkInterfaces: list, Tags: prod, NativeDetails: empty, LastSeenAt: now},
		&models.AWSInstance{CloudAccountID: acct, Region: "us-east-1", InstanceID: "ec2-null", Name: "ec2-null", Tags: prod, LastSeenAt: now},
		&models.GCPNetwork{CloudAccountID: acct, NetworkID: "gcp-net", Name: "gcp-net", CIDRBlocks: list, Tags: empty, NativeDetails: empty, LastSeenAt: now},
	} {
		require.NoError(t, gdb.Create(row).Error)
	}
	repo := NewRepo(gdb)
	ctx := context.Background()
	tagged := scope.Grants{Read: []scope.ReadGrant{{
		PolicyID: 1, AccountID: acct, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyInstance},
		TagExact: map[string]string{"env": "prod"},
	}}}

	require.Equal(t, []string{"ali-seen", "aws-null", "gcp-null"}, scopedList(t, repo, tagged, "database", false))
	require.Equal(t, []string{"ec2-null", "ecs-null"}, scopedList(t, repo, tagged, "instance", false))
	for fam, want := range map[scope.Family]int64{scope.FamilyDatabase: 3, scope.FamilyInstance: 2} {
		n, err := repo.Count(ctx, fam, tagged)
		require.NoError(t, err)
		require.Equal(t, want, n, fam)
	}

	// Rows carry the evidence time and the derived tag status.
	dbs, _, err := repo.ListDatabases(ctx, scope.System(), Filter{Page: 1, Size: 50})
	require.NoError(t, err)
	status := map[string]string{}
	for _, d := range dbs {
		status[d.Name] = d.TagStatus
		if d.Name == "ali-seen" {
			require.NotNil(t, d.TagsObservedAt)
			require.True(t, now.Equal(*d.TagsObservedAt))
		}
		if d.Name == "ali-null" {
			require.Nil(t, d.TagsObservedAt)
		}
	}
	require.Equal(t, map[string]string{"ali-null": "unknown", "ali-seen": "observed", "ali-dev": "observed", "aws-null": "unknown", "gcp-null": "unknown"}, status)
	vpcs, _, err := repo.ListVPCs(ctx, scope.System(), Filter{Page: 1, Size: 50})
	require.NoError(t, err)
	require.Len(t, vpcs, 1)
	require.Equal(t, "not_applicable", vpcs[0].TagStatus)
	require.Nil(t, vpcs[0].TagsObservedAt)
	found, err := repo.FindDatabase(ctx, scope.System(), dbs[0].AssetKey, false)
	require.NoError(t, err)
	require.Equal(t, dbs[0].TagStatus, found.TagStatus)
}
