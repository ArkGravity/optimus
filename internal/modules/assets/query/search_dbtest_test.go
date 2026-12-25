//go:build dbtest

package query_test

import (
	"context"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	gcpprovider "github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/search"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

var searchFamilyNames = []string{"instance", "vpc", "subnet", "firewall", "database"}

var searchNow = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

func startSearchDB(t *testing.T) *gorm.DB {
	t.Helper()
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	return gdb
}

// countSQL counts every query and raw statement issued through gdb.
func countSQL(t *testing.T, gdb *gorm.DB) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	bump := func(*gorm.DB) { n.Add(1) }
	require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register("test:count_query", bump))
	require.NoError(t, gdb.Callback().Row().Before("gorm:row").Register("test:count_row", bump))
	require.NoError(t, gdb.Callback().Raw().Before("gorm:raw").Register("test:count_raw", bump))
	return &n
}

// searchRows runs one search through the repository with a page of 50.
func searchRows(t *testing.T, repo *query.Repo, g scope.Grants, c query.SearchCriteria) ([]query.SearchRow, int64) {
	t.Helper()
	if c.Filter.Page == 0 {
		c.Filter.Page, c.Filter.Size = 1, 50
	}
	rows, total, err := repo.Search(context.Background(), g, c)
	require.NoError(t, err)
	return rows, total
}

func rowNames(rows []query.SearchRow) []string {
	names := []string{}
	for _, r := range rows {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names
}

// searchService resolves q through the HTTP-facing service, then names hits.
func searchService(t *testing.T, gdb *gorm.DB, g scope.Grants, in search.SearchQuery) ([]string, *search.SearchResponse) {
	t.Helper()
	if in.Size == 0 {
		in.Size = 50
	}
	out, err := search.NewService(query.NewRepo(gdb)).Search(context.Background(), g, in)
	require.NoError(t, err)
	require.EqualValues(t, len(out.Items), out.Total)
	return rowNames(out.Items), out
}

func ip(s string) *net.IP  { v := net.ParseIP(s); return &v }
func str(s string) *string { return &s }

func gcpAccount(t *testing.T, gdb *gorm.DB, keyID uint64, name, project string, regions ...string) *models.CloudAccount {
	t.Helper()
	row := dbtest.SeedCloudAccount(t, gdb, keyID, name, regions...)
	require.NoError(t, gdb.Model(row).Updates(map[string]any{"provider": "gcp", "project_id": project}).Error)
	require.NoError(t, gdb.First(row, row.ID).Error)
	return row
}

// TestSearchScopeTruthTable: search applies the Phase 0 data scope per family
// exactly like the family lists: regional, name-glob and tag conditions,
// grants evaluated one at a time, action-only and zero grants see nothing,
// and families outside the scope run no SQL.
func TestSearchScopeTruthTable(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-scope-key")
	accounts := map[string]*models.CloudAccount{
		"A": dbtest.SeedCloudAccount(t, gdb, key.ID, "search-a", "us-east-1", "us-west-2"),
		"B": dbtest.SeedCloudAccount(t, gdb, key.ID, "search-b", "us-east-1", "us-west-2"),
	}
	for an, acct := range accounts {
		for rn, region := range map[string]string{"e": "us-east-1", "w": "us-west-2"} {
			p := an + "-" + rn + "-"
			tags := datatypes.JSON(`{"env":"prod"}`)
			if rn == "w" {
				tags = datatypes.JSON(`{"env":"dev"}`)
			}
			for _, row := range []any{
				&models.AWSInstance{CloudAccountID: acct.ID, Region: region, InstanceID: p + "inst", Name: p + "inst", Tags: tags, LastSeenAt: searchNow},
				&models.AWSVPC{CloudAccountID: acct.ID, Region: region, VPCID: p + "vpc", Name: p + "vpc", Tags: tags, LastSeenAt: searchNow},
				&models.AWSSubnet{CloudAccountID: acct.ID, Region: region, VPCID: p + "vpc", SubnetID: p + "subnet", Name: p + "subnet", Tags: tags, LastSeenAt: searchNow},
				&models.AWSSecurityGroup{CloudAccountID: acct.ID, Region: region, GroupID: p + "fw", Name: p + "fw", Tags: tags, LastSeenAt: searchNow},
				&models.AWSDatabase{CloudAccountID: acct.ID, Region: region, DBInstanceID: p + "db", Tags: tags, LastSeenAt: searchNow},
				&models.AWSDatabase{CloudAccountID: acct.ID, Region: region, DBInstanceID: p + "scratch", Tags: tags, LastSeenAt: searchNow},
			} {
				require.NoError(t, gdb.Create(row).Error)
			}
		}
	}
	a, b := accounts["A"].ID, accounts["B"].ID
	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	regionalA := scope.ReadGrant{PolicyID: 1, AccountID: a, Families: all, Regions: []string{"us-east-1"}}
	dbaA := scope.ReadGrant{PolicyID: 2, AccountID: a, Families: []scope.Family{scope.FamilyDatabase}, Regions: []string{"us-east-1"}, NamePattern: "*-db"}
	prodA := scope.ReadGrant{PolicyID: 3, AccountID: a, Families: []scope.Family{scope.FamilyInstance, scope.FamilyDatabase}, TagExact: map[string]string{"env": "prod"}}
	eastB := scope.ReadGrant{PolicyID: 4, AccountID: b, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"us-east-1"}}
	devAll := scope.ReadGrant{PolicyID: 5, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}, TagExact: map[string]string{"env": "dev"}}
	actionOnly := scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 6, AllAccounts: true, Action: scope.ActionManage}}}

	suffix := map[string][]string{"instance": {"inst"}, "vpc": {"vpc"}, "subnet": {"subnet"}, "firewall": {"fw"}, "database": {"db", "scratch"}}
	rowsOf := func(family string, prefixes ...string) []string {
		out := []string{}
		for _, p := range prefixes {
			for _, s := range suffix[family] {
				out = append(out, p+s)
			}
		}
		sort.Strings(out)
		return out
	}
	everyFamily := func(prefixes ...string) map[string][]string {
		w := map[string][]string{}
		for _, fam := range searchFamilyNames {
			w[fam] = rowsOf(fam, prefixes...)
		}
		return w
	}
	cases := []struct {
		name   string
		grants scope.Grants
		want   map[string][]string
	}{
		{"system", scope.System(), everyFamily("A-e-", "A-w-", "B-e-", "B-w-")},
		{"regional grant", scope.Grants{Read: []scope.ReadGrant{regionalA}}, everyFamily("A-e-")},
		{"name glob", scope.Grants{Read: []scope.ReadGrant{dbaA}}, map[string][]string{"database": {"A-e-db"}}},
		{"tag condition", scope.Grants{Read: []scope.ReadGrant{prodA}}, map[string][]string{"instance": {"A-e-inst"}, "database": {"A-e-db", "A-e-scratch"}}},
		// Two grants OR as wholes: the region of one never combines with the
		// tag of the other.
		{"two grants not merged", scope.Grants{Read: []scope.ReadGrant{eastB, devAll}}, map[string][]string{"instance": {"A-w-inst", "B-e-inst", "B-w-inst"}}},
		{"action only", actionOnly, map[string][]string{}},
		{"zero grants", scope.Grants{}, map[string][]string{}},
	}
	repo := query.NewRepo(gdb)
	counter := countSQL(t, gdb)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fam := range searchFamilyNames {
				before := counter.Load()
				// Every seeded name contains "-": the text criterion matches all.
				rows, total := searchRows(t, repo, tc.grants, query.SearchCriteria{Family: fam, Match: query.MatchText, Text: "-"})
				require.EqualValues(t, len(rows), total, fam)
				want := tc.want[fam]
				if want == nil {
					require.Empty(t, rows, fam)
					require.Equal(t, before, counter.Load(), "%s: a family outside the scope runs no SQL", fam)
					continue
				}
				require.Equal(t, want, rowNames(rows), fam)
				for _, r := range rows {
					require.Equal(t, fam, r.Family)
					require.False(t, r.Deleted)
				}
				// The family list agrees on the same grant.
				require.Equal(t, want, listNames(t, repo, tc.grants, fam), fam)
			}
		})
	}
}

func listNames(t *testing.T, repo *query.Repo, g scope.Grants, family string) []string {
	t.Helper()
	ctx := context.Background()
	f := query.Filter{Page: 1, Size: 200}
	names := []string{}
	add := func(name string) { names = append(names, name) }
	var err error
	switch family {
	case "instance":
		var rows []query.Instance
		rows, _, err = repo.ListInstances(ctx, g, f)
		for _, r := range rows {
			add(r.Name)
		}
	case "vpc":
		var rows []query.VPC
		rows, _, err = repo.ListVPCs(ctx, g, f)
		for _, r := range rows {
			add(r.Name)
		}
	case "subnet":
		var rows []query.Subnet
		rows, _, err = repo.ListSubnets(ctx, g, f)
		for _, r := range rows {
			add(r.Name)
		}
	case "firewall":
		var rows []query.Firewall
		rows, _, err = repo.ListFirewalls(ctx, g, f)
		for _, r := range rows {
			add(r.Name)
		}
	case "database":
		var rows []query.Database
		rows, _, err = repo.ListDatabases(ctx, g, f)
		for _, r := range rows {
			add(r.Name)
		}
	}
	require.NoError(t, err)
	sort.Strings(names)
	return names
}

// TestSearchRegionRemovalAndAccountDeletion: search reads live rows, so a
// region removal through account.Service hides that region's rows and total
// on the next query, GCP global rows remain, and a publish captured at the
// old revision cannot revive them. Account deletion hides every row.
func TestSearchRegionRemovalAndAccountDeletion(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-region-key")
	g := gcpAccount(t, gdb, key.ID, "search-gcp", "search-proj", "europe-west1", "us-central1")
	other := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-other", "us-east-1")
	require.NoError(t, gdb.Create(&models.AWSVPC{CloudAccountID: other.ID, Region: "us-east-1", VPCID: "net-aws", Name: "net-aws", LastSeenAt: searchNow}).Error)
	ref := "projects/search-proj/global/networks/net-g"
	ctx := context.Background()
	stale := account.CaptureScope(*g)
	at := time.Now().UTC().Truncate(time.Microsecond)
	central := resource.Location{Type: "region", Name: "us-central1", Region: "us-central1"}
	west := resource.Location{Type: "region", Name: "europe-west1", Region: "europe-west1"}
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		if _, _, err := gcpprovider.PublishNetworks(ctx, tx, stale, resource.Location{Type: "global", Name: "global"}, at, []models.GCPNetwork{{NetworkID: "1", NativeRef: ref, Name: "net-g", CIDRBlocks: datatypes.JSON(`[]`)}}); err != nil {
			return err
		}
		if _, _, err := gcpprovider.PublishSubnets(ctx, tx, stale, central, at, []models.GCPSubnet{{SubnetID: "11", NetworkRef: ref, Name: "net-sub-central", CIDRBlocks: datatypes.JSON(`["10.128.0.0/20"]`)}}); err != nil {
			return err
		}
		_, _, err := gcpprovider.PublishSubnets(ctx, tx, stale, west, at, []models.GCPSubnet{{SubnetID: "12", NetworkRef: ref, Name: "net-sub-west", CIDRBlocks: datatypes.JSON(`["10.132.0.0/20"]`)}})
		return err
	}))
	repo := query.NewRepo(gdb)
	names := func(family string) ([]string, int64) {
		rows, total := searchRows(t, repo, scope.System(), query.SearchCriteria{Family: family, Match: query.MatchText, Text: "net-"})
		return rowNames(rows), total
	}
	got, total := names("subnet")
	require.Equal(t, []string{"net-sub-central", "net-sub-west"}, got)
	require.EqualValues(t, 2, total)

	accounts := account.NewService(account.NewRepo(gdb), audit.NewRecorder(gdb), nil)
	sys := scope.WithGrants(ctx, scope.System())
	_, err := accounts.Update(sys, 0, "", "", g.ID, account.UpdateRequest{EnabledRegions: []string{"europe-west1"}})
	require.NoError(t, err)
	got, total = names("subnet")
	require.Equal(t, []string{"net-sub-west"}, got)
	require.EqualValues(t, 1, total)
	got, _ = names("vpc")
	require.Equal(t, []string{"net-aws", "net-g"}, got, "global GCP networks remain")

	// A publish captured before the change is refused and revives nothing.
	err = gdb.Transaction(func(tx *gorm.DB) error {
		_, _, err := gcpprovider.PublishSubnets(ctx, tx, stale, central, at.Add(time.Minute), []models.GCPSubnet{{SubnetID: "11", NetworkRef: ref, Name: "net-sub-central", CIDRBlocks: datatypes.JSON(`["10.128.0.0/20"]`)}})
		return err
	})
	require.ErrorIs(t, err, account.ErrScopeIneligible)
	got, total = names("subnet")
	require.Equal(t, []string{"net-sub-west"}, got)
	require.EqualValues(t, 1, total)

	_, err = accounts.Delete(sys, 0, "", "", g.ID)
	require.NoError(t, err)
	for _, fam := range []string{"subnet", "vpc"} {
		got, _ = names(fam)
		for _, n := range got {
			require.NotContains(t, n, "net-g", fam)
			require.NotContains(t, n, "net-sub", fam)
		}
	}
	got, total = names("vpc")
	require.Equal(t, []string{"net-aws"}, got)
	require.EqualValues(t, 1, total)
}

// TestSearchAccountIdentity: project_id is blanked without account detail
// access exactly as ListInstances does, and a project_id filter without
// detail access matches nothing.
func TestSearchAccountIdentity(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-identity-key")
	g := gcpAccount(t, gdb, key.ID, "search-identity", "secret-project-x", "us-central1")
	require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: g.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "1", Name: "web-1", LastSeenAt: searchNow}).Error)
	repo := query.NewRepo(gdb)
	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	partial := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: g.ID, Families: []scope.Family{scope.FamilyInstance}}}}
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AllAccounts: true, Families: all}}}
	operate := scope.Grants{Read: partial.Read, Actions: []scope.ActionGrant{{PolicyID: 3, AllAccounts: true, Action: scope.ActionOperate}}}
	manage := scope.Grants{Read: partial.Read, Actions: []scope.ActionGrant{{PolicyID: 4, AllAccounts: true, Action: scope.ActionManage}}}
	for name, tc := range map[string]struct {
		grants  scope.Grants
		visible bool
	}{"partial": {partial, false}, "operate": {operate, false}, "whole": {whole, true}, "manage": {manage, true}, "system": {scope.System(), true}} {
		t.Run(name, func(t *testing.T) {
			rows, total := searchRows(t, repo, tc.grants, query.SearchCriteria{Family: "instance", Match: query.MatchText, Text: "web"})
			require.EqualValues(t, 1, total)
			list, _, err := repo.ListInstances(context.Background(), tc.grants, query.Filter{Page: 1, Size: 20})
			require.NoError(t, err)
			require.Equal(t, list[0].ProjectID, rows[0].ProjectID, "search trims exactly as the list")
			want := ""
			if tc.visible {
				want = "secret-project-x"
			}
			require.Equal(t, want, rows[0].ProjectID)

			filtered, total := searchRows(t, repo, tc.grants, query.SearchCriteria{Family: "instance", Match: query.MatchText, Text: "web", Filter: query.Filter{ProjectID: "secret-project-x", Page: 1, Size: 50}})
			if tc.visible {
				require.EqualValues(t, 1, total)
				require.Len(t, filtered, 1)
			} else {
				require.Zero(t, total)
				require.Empty(t, filtered)
			}
		})
	}
}

// TestSearchScopeNonTextCriteria: the IP, CIDR, asset-key and tag-pair
// criteria go through the same data scope as text; a row outside the grant
// is hidden with a zero total in every mode, while the in-scope twin matches.
func TestSearchScopeNonTextCriteria(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-modes-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-modes-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-modes-b", "us-east-1")
	in := models.AWSInstance{CloudAccountID: a.ID, Region: "us-east-1", InstanceID: "i-in", Name: "in-scope", PrivateIP: ip("10.9.0.1"), Tags: datatypes.JSON(`{"team":"in"}`), LastSeenAt: searchNow}
	out := models.AWSInstance{CloudAccountID: b.ID, Region: "us-east-1", InstanceID: "i-out", Name: "out-of-scope", PrivateIP: ip("10.9.1.1"), Tags: datatypes.JSON(`{"team":"out"}`), LastSeenAt: searchNow}
	require.NoError(t, gdb.Create(&in).Error)
	require.NoError(t, gdb.Create(&out).Error)
	require.NoError(t, gdb.Create(&models.AWSSubnet{CloudAccountID: b.ID, Region: "us-east-1", VPCID: "vpc-out", SubnetID: "subnet-out", Name: "out-subnet", CIDRBlock: str("10.9.1.0/24"), LastSeenAt: searchNow}).Error)
	grant := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}}}}
	for _, tc := range []struct {
		name, family, q string
		match           query.SearchMatch
		sys, scoped     []string
	}{
		{"ip out", "instance", "10.9.1.1", query.MatchIP, []string{"out-of-scope"}, []string{}},
		{"ip in", "instance", "10.9.0.1", query.MatchIP, []string{"in-scope"}, []string{"in-scope"}},
		{"cidr", "instance", "10.9.0.0/16", query.MatchCIDR, []string{"in-scope", "out-of-scope"}, []string{"in-scope"}},
		{"subnet cidr out", "subnet", "10.9.0.0/16", query.MatchCIDR, []string{"out-subnet"}, []string{}},
		{"asset key out", "instance", "aws:instance:" + strconv.FormatUint(out.ID, 10), query.MatchAssetKey, []string{"out-of-scope"}, []string{}},
		{"asset key in", "instance", "aws:instance:" + strconv.FormatUint(in.ID, 10), query.MatchAssetKey, []string{"in-scope"}, []string{"in-scope"}},
		{"tag pair out", "instance", "team=out", query.MatchTagPair, []string{"out-of-scope"}, []string{}},
		{"tag pair in", "instance", "team=in", query.MatchTagPair, []string{"in-scope"}, []string{"in-scope"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names, resp := searchService(t, gdb, scope.System(), search.SearchQuery{Family: tc.family, Q: tc.q})
			require.Equal(t, tc.match, resp.Match)
			require.Equal(t, tc.sys, names, "the row exists under System()")
			names, resp = searchService(t, gdb, grant, search.SearchQuery{Family: tc.family, Q: tc.q})
			require.Equal(t, tc.match, resp.Match)
			require.Equal(t, tc.scoped, names)
			require.EqualValues(t, len(tc.scoped), resp.Total)
		})
	}
}

// TestSearchMatching covers text escaping, tag text, bare numbers, GCP
// decimal native IDs, IP equality, CIDR within, hostname endpoints,
// firewalls, deleted rows, paging totals and the unchanged list q.
func TestSearchMatching(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-match-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-match", "us-east-1")
	g := gcpAccount(t, gdb, key.ID, "search-match-gcp", "match-proj", "us-central1")
	ali := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-match-ali", "cn-hangzhou")
	require.NoError(t, gdb.Model(ali).Update("provider", "aliyun").Error)
	nic := func(addresses string) datatypes.JSON {
		return datatypes.JSON(`[{"id":"nic0","network_ref":"projects/match-proj/global/networks/net","private_ipv4":` + addresses + `,"public_ipv6":["2001:db8::7"]}]`)
	}
	var lit models.AWSInstance
	for _, row := range []any{
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-back", Name: `lit\back`, PrivateIP: ip("10.0.0.5"), LastSeenAt: searchNow},
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-pct", Name: "lit%pct", LastSeenAt: searchNow},
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-us", Name: "lit_us", LastSeenAt: searchNow},
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-plain", Name: "litXplain", PrivateIP: ip("10.0.0.50"), LastSeenAt: searchNow},
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-tagged", Name: "tagged", Tags: datatypes.JSON(`{"CostCenter":"Finance-xx"}`), LastSeenAt: searchNow},
		&models.GCPInstance{CloudAccountID: g.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "1234567890123", Name: "g-inst", NetworkInterfaces: nic(`["10.128.0.7"]`), LastSeenAt: searchNow},
		&models.GCPInstance{CloudAccountID: g.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "9876543210987", Name: "g-mapped", NetworkInterfaces: datatypes.JSON(`[{"private_ipv4":["::ffff:10.128.0.8","not-an-ip"]}]`), LastSeenAt: searchNow},
		&models.GCPNetwork{CloudAccountID: g.ID, NetworkID: "5555", NativeRef: "projects/match-proj/global/networks/net", Name: "g-net", CIDRBlocks: datatypes.JSON(`["10.128.0.0/9"]`), LastSeenAt: searchNow},
		&models.GCPSubnet{CloudAccountID: g.ID, Region: "us-central1", SubnetID: "6666", NetworkRef: "projects/match-proj/global/networks/net", Name: "g-sub", CIDRBlocks: datatypes.JSON(`["10.128.0.0/20","bogus"]`), LastSeenAt: searchNow},
		&models.AWSVPC{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: "vpc-a", Name: "aws-vpc", CIDRBlock: str("10.0.0.0/16"), LastSeenAt: searchNow},
		&models.AWSSubnet{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: "vpc-a", SubnetID: "subnet-a", Name: "aws-sub", CIDRBlock: str("10.0.1.0/24"), LastSeenAt: searchNow},
		&models.GCPFirewall{CloudAccountID: g.ID, FirewallID: "7777", NetworkRef: "projects/match-proj/global/networks/net", Name: "g-fw", Description: "10.128.0.7", LastSeenAt: searchNow},
		&models.GCPDatabase{CloudAccountID: g.ID, Region: "us-central1", DatabaseID: "g-db", Name: "g-db", Endpoints: datatypes.JSON(`[{"address":"10.128.0.9","type":"private"},{"address":"g-db.example.com","type":"dns"}]`), LastSeenAt: searchNow},
		&models.AWSDatabase{CloudAccountID: acct.ID, Region: "us-east-1", DBInstanceID: "aws-db", Endpoint: "10.0.0.99.example.com", LastSeenAt: searchNow},
		// Aliyun shapes as the collector writes them.
		&models.AliyunInstance{CloudAccountID: ali.ID, Region: "cn-hangzhou", Zone: "cn-hangzhou-h", InstanceID: "i-bp1ali", Name: "ali-inst", NetworkInterfaces: datatypes.JSON(`[{"id":"eni-1","network_ref":"vpc-ali","subnet_ref":"vsw-ali","private_ipv4":["172.16.3.4"],"public_ipv4":["47.96.0.10"]}]`), Tags: datatypes.JSON(`{"app":"ali-web"}`), LastSeenAt: searchNow},
		&models.AliyunVPC{CloudAccountID: ali.ID, Region: "cn-hangzhou", NetworkID: "vpc-ali", NativeRef: "vpc-ali", Name: "ali-vpc", CIDRBlocks: datatypes.JSON(`["172.16.0.0/12"]`), LastSeenAt: searchNow},
		&models.AliyunVSwitch{CloudAccountID: ali.ID, Region: "cn-hangzhou", Zone: "cn-hangzhou-h", SubnetID: "vsw-ali", NetworkRef: "vpc-ali", Name: "ali-vsw", CIDRBlocks: datatypes.JSON(`["172.16.3.0/24"]`), LastSeenAt: searchNow},
		&models.AliyunDatabase{CloudAccountID: ali.ID, Region: "cn-hangzhou", DatabaseID: "rm-ali", Name: "ali-db", Endpoints: datatypes.JSON(`[{"address":"172.16.3.20","port":3306,"type":"private"},{"address":"rm-ali.mysql.rds.aliyuncs.com","port":3306,"type":"public"}]`), LastSeenAt: searchNow},
	} {
		require.NoError(t, gdb.Create(row).Error)
		if r, ok := row.(*models.AWSInstance); ok && r.InstanceID == "i-us" {
			lit = *r
		}
	}
	gone := models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-gone", Name: "lit-gone", PrivateIP: ip("10.0.0.5"), LastSeenAt: searchNow}
	require.NoError(t, gdb.Create(&gone).Error)
	require.NoError(t, gdb.Delete(&gone).Error)
	sys := scope.System()
	q := func(family, q string) ([]string, query.SearchMatch) {
		t.Helper()
		names, out := searchService(t, gdb, sys, search.SearchQuery{Family: family, Q: q})
		return names, out.Match
	}

	t.Run("LIKE metacharacters match literally", func(t *testing.T) {
		names, match := q("instance", `\`)
		require.Equal(t, query.MatchText, match)
		require.Equal(t, []string{`lit\back`}, names)
		names, _ = q("instance", "%")
		require.Equal(t, []string{"lit%pct"}, names)
		names, _ = q("instance", "_")
		require.Equal(t, []string{"lit_us"}, names)
		names, _ = q("instance", "LIT")
		require.Equal(t, []string{"lit%pct", "litXplain", `lit\back`, "lit_us"}, names, "case-insensitive; deleted rows never appear")
	})
	t.Run("tag key and value text", func(t *testing.T) {
		names, _ := q("instance", "costcenter")
		require.Equal(t, []string{"tagged"}, names)
		names, _ = q("instance", "FINANCE")
		require.Equal(t, []string{"tagged"}, names)
		names, match := q("instance", "CostCenter=Finance-xx")
		require.Equal(t, query.MatchTagPair, match)
		require.Equal(t, []string{"tagged"}, names)
		names, _ = q("instance", "CostCenter=Finance")
		require.Empty(t, names, "a tag pair is exact")
	})
	t.Run("location text", func(t *testing.T) {
		names, _ := q("subnet", "US-CENTRAL1")
		require.Equal(t, []string{"g-sub"}, names)
	})
	t.Run("bare numbers are text, asset keys are exact", func(t *testing.T) {
		id := strconv.FormatUint(lit.ID, 10)
		names, match := q("instance", id)
		require.Equal(t, query.MatchText, match)
		require.NotContains(t, names, "lit_us", "a bare number never selects an AWS row ID")
		names, match = q("instance", "aws:instance:"+id)
		require.Equal(t, query.MatchAssetKey, match)
		require.Equal(t, []string{"lit_us"}, names)
		names, match = q("instance", "aws:vpc:"+id)
		require.Equal(t, query.MatchAssetKey, match)
		require.Empty(t, names)
		names, _ = q("instance", "gcp:instance:"+id)
		require.Empty(t, names, "the provider must match")
		names, _ = q("instance", "1234567890123")
		require.Equal(t, []string{"g-inst"}, names, "GCP decimal native IDs are found as text")
	})
	t.Run("IP equality", func(t *testing.T) {
		names, match := q("instance", "10.0.0.5")
		require.Equal(t, query.MatchIP, match)
		require.Equal(t, []string{`lit\back`}, names)
		names, _ = q("instance", "10.128.0.7")
		require.Equal(t, []string{"g-inst"}, names)
		names, _ = q("instance", "::ffff:10.128.0.7")
		require.Equal(t, []string{"g-inst"}, names)
		names, _ = q("instance", "10.128.0.8")
		require.Equal(t, []string{"g-mapped"}, names, "stored IPv4-mapped addresses are unmapped")
		names, _ = q("instance", "2001:0db8:0:0::7")
		require.Equal(t, []string{"g-inst"}, names)
		names, _ = q("database", "10.128.0.9")
		require.Equal(t, []string{"g-db"}, names)
		names, _ = q("database", "10.0.0.99")
		require.Empty(t, names, "hostname endpoints are skipped")
		names, _ = q("vpc", "10.128.0.7")
		require.Equal(t, []string{"g-net"}, names)
		names, _ = q("subnet", "10.128.0.7")
		require.Equal(t, []string{"g-sub"}, names)
		names, _ = q("subnet", "10.0.1.9")
		require.Equal(t, []string{"aws-sub"}, names)
		names, _ = q("firewall", "10.128.0.7")
		require.Empty(t, names, "firewalls never match addresses")
		names, out := searchService(t, gdb, sys, search.SearchQuery{Family: "instance", IP: "10.0.0.50"})
		require.Equal(t, query.MatchIP, out.Match)
		require.Equal(t, []string{"litXplain"}, names)
	})
	t.Run("CIDR within, one direction", func(t *testing.T) {
		names, match := q("instance", "10.128.0.0/24")
		require.Equal(t, query.MatchCIDR, match)
		require.Equal(t, []string{"g-inst", "g-mapped"}, names)
		names, _ = q("database", "10.128.0.0/16")
		require.Equal(t, []string{"g-db"}, names)
		names, _ = q("subnet", "10.128.0.0/16")
		require.Equal(t, []string{"g-sub"}, names, "a child block is within its parent query")
		names, _ = q("vpc", "10.128.0.0/16")
		require.Empty(t, names, "a parent block is not within a child query")
		names, _ = q("subnet", "10.128.0.0/20")
		require.Equal(t, []string{"g-sub"}, names, "equal blocks are within")
		names, _ = q("vpc", "10.0.0.0/8")
		require.Equal(t, []string{"aws-vpc", "g-net"}, names)
		names, _ = q("firewall", "10.0.0.0/8")
		require.Empty(t, names)
		names, out := searchService(t, gdb, sys, search.SearchQuery{Family: "subnet", CIDR: "10.0.0.0/16"})
		require.Equal(t, query.MatchCIDR, out.Match)
		require.Equal(t, []string{"aws-sub"}, names)
		// IPv4-mapped prefixes are unmapped like IP inputs.
		names, match = q("instance", "::ffff:10.128.0.0/120")
		require.Equal(t, query.MatchCIDR, match)
		require.Equal(t, []string{"g-inst", "g-mapped"}, names)
		names, _ = searchService(t, gdb, sys, search.SearchQuery{Family: "subnet", CIDR: "::ffff:10.0.0.0/112"})
		require.Equal(t, []string{"aws-sub"}, names)
	})
	t.Run("Aliyun shapes", func(t *testing.T) {
		names, _ := q("instance", "172.16.3.4")
		require.Equal(t, []string{"ali-inst"}, names)
		names, _ = q("instance", "47.96.0.10")
		require.Equal(t, []string{"ali-inst"}, names)
		names, _ = q("instance", "172.16.0.0/16")
		require.Equal(t, []string{"ali-inst"}, names)
		names, _ = q("database", "172.16.3.20")
		require.Equal(t, []string{"ali-db"}, names)
		names, _ = q("database", "172.16.3.0/24")
		require.Equal(t, []string{"ali-db"}, names, "hostname endpoints are skipped, private addresses match")
		names, _ = q("subnet", "172.16.3.9")
		require.Equal(t, []string{"ali-vsw"}, names)
		names, _ = q("vpc", "172.16.3.9")
		require.Equal(t, []string{"ali-vpc"}, names)
		names, _ = q("vpc", "172.16.0.0/16")
		require.Empty(t, names, "a parent block is not within a child query")
		names, _ = q("instance", "app=ali-web")
		require.Equal(t, []string{"ali-inst"}, names)
		names, _ = q("instance", "i-bp1ali")
		require.Equal(t, []string{"ali-inst"}, names)
		names, _ = searchService(t, gdb, sys, search.SearchQuery{Family: "subnet", Q: "ali", Provider: "aliyun"})
		require.Equal(t, []string{"ali-vsw"}, names)
	})
	t.Run("subnet rows carry the network reference", func(t *testing.T) {
		_, out := searchService(t, gdb, sys, search.SearchQuery{Family: "subnet", Q: "g-sub"})
		require.Len(t, out.Items, 1)
		require.Equal(t, "projects/match-proj/global/networks/net", out.Items[0].NetworkRef)
		require.Equal(t, "subnet", out.Items[0].Family)
		require.Equal(t, "not_applicable", out.Items[0].TagStatus)
		_, out = searchService(t, gdb, sys, search.SearchQuery{Family: "vpc", Q: "g-net"})
		require.Empty(t, out.Items[0].NetworkRef)
	})
	t.Run("filters only", func(t *testing.T) {
		names, out := searchService(t, gdb, sys, search.SearchQuery{Family: "instance", TagKey: "CostCenter", TagOp: "exists"})
		require.Equal(t, query.MatchFilters, out.Match)
		require.Equal(t, []string{"tagged"}, names)
		names, _ = searchService(t, gdb, sys, search.SearchQuery{Family: "instance", Q: "lit", Provider: "gcp"})
		require.Empty(t, names)
	})
	t.Run("totals across pages", func(t *testing.T) {
		for i := 0; i < 7; i++ {
			require.NoError(t, gdb.Create(&models.AWSVPC{CloudAccountID: acct.ID, Region: "us-east-1", VPCID: "page-" + strconv.Itoa(i), Name: "page-vpc-" + strconv.Itoa(i), LastSeenAt: searchNow.Add(time.Duration(i) * time.Minute)}).Error)
		}
		svc := search.NewService(query.NewRepo(gdb))
		seen := map[string]bool{}
		for page, want := range map[int]int{1: 3, 2: 3, 3: 1, 4: 0} {
			out, err := svc.Search(context.Background(), sys, search.SearchQuery{Family: "vpc", Q: "page-vpc", Page: page, Size: 3})
			require.NoError(t, err)
			require.EqualValues(t, 7, out.Total)
			require.Len(t, out.Items, want)
			for _, it := range out.Items {
				require.False(t, seen[it.Name])
				seen[it.Name] = true
			}
		}
		require.Len(t, seen, 7)
	})
	t.Run("list q behaviour unchanged", func(t *testing.T) {
		// The list q is still an unescaped substring: % stays a wildcard there.
		rows, total, err := query.NewRepo(gdb).ListInstances(context.Background(), sys, query.Filter{Q: "lit%", Page: 1, Size: 50})
		require.NoError(t, err)
		require.EqualValues(t, 4, total)
		require.Len(t, rows, 4)
	})
}

// statementRecorder keeps the interpolated SQL of every statement, in order.
type statementRecorder struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (r *statementRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *statementRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.sqls = append(r.sqls, strings.TrimSpace(sql))
	r.mu.Unlock()
}

// TestSearchDisablesJITPerTransaction: every search issues SET LOCAL jit =
// off before its count and page statements, inside the read transaction, and
// the setting does not leak to the session afterwards.
func TestSearchDisablesJITPerTransaction(t *testing.T) {
	gdb := startSearchDB(t)
	key := dbtest.SeedCloudKey(t, gdb, "search-jit-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-jit", "us-east-1")
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-jit", Name: "jit-web", PrivateIP: ip("10.7.0.1"), LastSeenAt: searchNow}).Error)
	// One connection, so a leaked session setting would be visible below.
	sqlDB, err := gdb.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	var before string
	require.NoError(t, gdb.Raw("SHOW jit").Scan(&before).Error)
	require.Equal(t, "on", before, "the test database keeps the PostgreSQL default")

	rec := &statementRecorder{Interface: logger.Discard}
	repo := query.NewRepo(gdb.Session(&gorm.Session{Logger: rec}))
	for _, c := range []query.SearchCriteria{
		{Family: "instance", Match: query.MatchText, Text: "jit"},
		{Family: "instance", Match: query.MatchIP, IP: "10.7.0.1"},
	} {
		rec.mu.Lock()
		rec.sqls = nil
		rec.mu.Unlock()
		rows, total := searchRows(t, repo, scope.System(), c)
		require.EqualValues(t, 1, total)
		require.Len(t, rows, 1)
		rec.mu.Lock()
		sqls := append([]string{}, rec.sqls...)
		rec.mu.Unlock()
		// GORM logs BEGIN/COMMIT only through the driver, so the recorded
		// statements are exactly the three inside the transaction.
		require.Len(t, sqls, 3, "%v", sqls)
		require.Equal(t, "SET LOCAL jit = off", sqls[0])
		require.True(t, strings.HasPrefix(sqls[1], "SELECT count(*)"), sqls[1])
		require.True(t, strings.HasPrefix(sqls[2], "SELECT id, provider,"), sqls[2])
	}
	var after string
	require.NoError(t, gdb.Raw("SHOW jit").Scan(&after).Error)
	require.Equal(t, before, after, "SET LOCAL must not change the session setting")
}
