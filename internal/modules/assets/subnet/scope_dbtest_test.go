//go:build dbtest

package subnet_test

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/subnet"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
)

var allFamilies = []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}

func withGrants(g scope.Grants) context.Context { return scope.WithGrants(context.Background(), g) }

// captureLogger records every statement of a gorm session.
type captureLogger struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}

func (c *captureLogger) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

func captured(gdb *gorm.DB) (*gorm.DB, *captureLogger) {
	c := &captureLogger{Interface: logger.Discard}
	return gdb.Session(&gorm.Session{Logger: c}), c
}

func keyOf(provider, family string, id uint64) string {
	return resource.AssetKey{Provider: provider, Family: family, ID: id}.String()
}

func listKeys(items []vpc.SubnetSummary) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.AssetKey
	}
	slices.Sort(out)
	return out
}

// TestSubnetListIncludesOrphans: the standalone list returns every readable
// subnet, orphans included; the nested list keeps only matched children.
func TestSubnetListIncludesOrphans(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "eu-west-1")
	gone := time.Now().Add(-time.Hour)
	vpcs := env.Seed(t,
		assetstest.Row{Table: "aws_vpcs", NativeID: "vpc-main", Region: "eu-west-1", Raw: map[string]any{"name": "vpc-main"}},
		assetstest.Row{Table: "aws_vpcs", NativeID: "vpc-dead", Region: "eu-west-1", DeletedAt: &gone, Raw: map[string]any{"name": "vpc-dead"}},
	)
	sub := func(native, vpcID string) assetstest.Row {
		return assetstest.Row{Table: "aws_subnets", NativeID: native, Region: "eu-west-1", Raw: map[string]any{"name": native, "vpc_id": vpcID}}
	}
	env.Seed(t, sub("sn-1", "vpc-main"), sub("sn-2", "vpc-main"), sub("sn-3", "vpc-main"),
		sub("sn-4", "vpc-absent"), sub("sn-5", "vpc-absent"), sub("sn-6", "vpc-dead"))

	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: env.Account.ID, Families: allFamilies}}}
	ctx := withGrants(g)
	res, err := subnet.NewService(subnet.NewRepo(env.DB)).List(ctx, vpc.ListQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 6, res.Total)
	require.Len(t, res.Items, 6)

	nested, err := vpc.NewService(vpc.NewRepo(env.DB)).ListSubnetsByVPCKey(ctx, keyOf("aws", "vpc", vpcs[0].ID), vpc.ListQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 3, nested.Total)
}

// subnetReadable is the independent read rule for the world's subnets: a
// live account, one network grant covering the row (account, regions, name
// glob, tags; GCP subnets carry no tags), and deleted rows only for a
// whole-account reader with include_deleted.
func subnetReadable(w *historyworld.World, c historyworld.GrantCase, a historyworld.Asset, includeDeleted bool) bool {
	if a.AccountID == w.C.ID {
		return false
	}
	if a.Deleted && !includeDeleted {
		return false
	}
	if c.Name == "system" {
		return true
	}
	covers := func(r scope.ReadGrant) bool { return r.AllAccounts || r.AccountID == a.AccountID }
	if a.Deleted {
		for _, r := range c.Grants.Read {
			conditional := len(r.Regions) > 0 || r.NamePattern != "" || len(r.TagExact) > 0 || len(r.TagPresent) > 0
			if covers(r) && !conditional && len(r.Families) == len(allFamilies) {
				return true
			}
		}
		return false
	}
	for _, r := range c.Grants.Read {
		if !covers(r) || !slices.Contains(r.Families, scope.FamilyNetwork) {
			continue
		}
		if len(r.Regions) > 0 && !slices.Contains(r.Regions, a.Region) {
			continue
		}
		if r.NamePattern != "" {
			if ok, _ := path.Match(r.NamePattern, a.Name); !ok {
				continue
			}
		}
		if len(r.TagExact) > 0 || len(r.TagPresent) > 0 {
			if a.Provider == "gcp" || !a.Tagged {
				continue
			}
		}
		return true
	}
	return false
}

func worldSubnets(w *historyworld.World) []historyworld.Asset {
	var out []historyworld.Asset
	for _, a := range w.Assets {
		if a.Family == "subnet" {
			out = append(out, a)
		}
	}
	return out
}

// TestSubnetListScope runs the Task 2 grant matrix for the network family.
func TestSubnetListScope(t *testing.T) {
	w := historyworld.Build(t)
	session, logs := captured(w.DB)
	svc := subnet.NewService(subnet.NewRepo(session))
	subnets := worldSubnets(w)
	sawRows := false
	for _, c := range w.Matrix() {
		for _, inc := range []bool{false, true} {
			logs.take()
			res, err := svc.List(withGrants(c.Grants), vpc.ListQuery{Size: 200, IncludeDeleted: inc})
			require.NoError(t, err, c.Name)
			var want []string
			for _, a := range subnets {
				if subnetReadable(w, c, a, inc) {
					want = append(want, a.Key())
				}
			}
			slices.Sort(want)
			got := listKeys(res.Items)
			if want == nil {
				want = []string{}
			}
			require.Equal(t, want, got, "%s include_deleted=%v", c.Name, inc)
			require.EqualValues(t, len(want), res.Total, c.Name)
			sqls := logs.take()
			if pred, _ := c.Grants.Predicate(scope.FamilyNetwork); pred == "FALSE" {
				require.Empty(t, sqls, "%s: no network branch runs no SQL", c.Name)
			} else {
				require.NotEmpty(t, sqls, c.Name)
				sawRows = sawRows || len(got) > 0
			}
			// project_id is redacted without detail access to the account.
			for _, it := range res.Items {
				if it.Provider == "gcp" {
					wantProject := ""
					if c.Name == "system" || c.Name == "all accounts" {
						wantProject = assetstest.GCPProjectID
					}
					require.Equal(t, wantProject, it.ProjectID, "%s %s", c.Name, it.AssetKey)
				}
			}
		}
	}
	require.True(t, sawRows)

	// Deleted rows: include_deleted reveals them only to whole readers.
	wholeA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.A.ID, Families: allFamilies}}}
	regional := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyNetwork}}}}
	deleted := func(g scope.Grants) int {
		res, err := svc.List(withGrants(g), vpc.ListQuery{Size: 200, IncludeDeleted: true, AccountID: w.A.ID})
		require.NoError(t, err)
		n := 0
		for _, it := range res.Items {
			if it.Deleted {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, deleted(wholeA))
	require.Equal(t, 0, deleted(regional))

	// A project_id filter matches only accounts with detail access.
	project := func(g scope.Grants) int64 {
		res, err := svc.List(withGrants(g), vpc.ListQuery{ProjectID: assetstest.GCPProjectID, Size: 200})
		require.NoError(t, err)
		return res.Total
	}
	allWhole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 3, AllAccounts: true, Families: allFamilies}}}
	allNetwork := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 4, AllAccounts: true, Families: []scope.Family{scope.FamilyNetwork}}}}
	gNetwork := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 5, AccountID: w.G.ID, Families: []scope.Family{scope.FamilyNetwork}}}}
	gManage := scope.Grants{Read: gNetwork.Read, Actions: []scope.ActionGrant{{PolicyID: 6, AccountID: w.G.ID, Action: scope.ActionManage}}}
	require.EqualValues(t, 4, project(allWhole))
	require.EqualValues(t, 0, project(allNetwork), "network read without detail access")
	require.EqualValues(t, 0, project(gNetwork))
	require.EqualValues(t, 4, project(gManage), "manage grants detail access")
	logs.take()
	require.EqualValues(t, 0, project(wholeA), "no detail access to G")
}

func TestSubnetListTagFilters(t *testing.T) {
	w := historyworld.Build(t)
	ctx := withGrants(scope.System())
	svc := subnet.NewService(subnet.NewRepo(w.DB))
	res, err := svc.List(ctx, vpc.ListQuery{TagKey: "env", TagOp: "equals", TagValue: "prod", Provider: "aws", Size: 200})
	require.NoError(t, err)
	var want []string
	for _, a := range worldSubnets(w) {
		if a.Provider == "aws" && a.Tagged && !a.Deleted && a.AccountID != w.C.ID {
			want = append(want, a.Key())
		}
	}
	slices.Sort(want)
	require.NotEmpty(t, want)
	require.Equal(t, want, listKeys(res.Items))
	require.EqualValues(t, len(want), res.Total)

	// Without tag evidence the governance operators match nothing.
	res, err = svc.List(ctx, vpc.ListQuery{TagKey: "env", TagOp: "missing", Size: 200})
	require.NoError(t, err)
	require.Zero(t, res.Total)

	// The nested list still refuses the tag trio.
	parent := w.Asset(t, w.A.ID, "web-a-vpc-1")
	_, err = vpc.NewService(vpc.NewRepo(w.DB)).ListSubnetsByVPCKey(ctx, parent.Key(), vpc.ListQuery{TagKey: "env"})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeValidation, be.Code)
}

// parentOf returns the marshalled parent object of a subnet detail.
func parentOf(t *testing.T, d *subnet.Detail) string {
	t.Helper()
	raw, err := json.Marshal(d)
	require.NoError(t, err)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &body))
	return string(body["parent"])
}

func TestSubnetParentStates(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "eu-west-1", "us-east-1")
	a := env.Account
	b := env.AddAccount(t, "aws", "eu-west-1")
	l := env.AddAccount(t, "aliyun", "cn-hangzhou", "cn-shanghai")
	g := env.AddAccount(t, "gcp", "europe-west1")
	host := env.AddAccount(t, "gcp", "europe-west1")
	gone := time.Now().Add(-time.Hour)
	named := func(table, native, region string, raw map[string]any, deleted bool) assetstest.Row {
		if raw == nil {
			raw = map[string]any{}
		}
		raw["name"] = native
		r := assetstest.Row{Table: table, NativeID: native, Region: region, Raw: raw}
		if deleted {
			r.DeletedAt = &gone
		}
		return r
	}
	awsVPC := func(acc *models.CloudAccount, native, region string, deleted bool) uint64 {
		return env.SeedFor(t, acc.ID, named("aws_vpcs", native, region, nil, deleted))[0].ID
	}
	awsSubnet := func(native, region, vpcID string, deleted bool) string {
		return keyOf("aws", "subnet", env.SeedFor(t, a.ID, named("aws_subnets", native, region, map[string]any{"vpc_id": vpcID}, deleted))[0].ID)
	}
	live := awsVPC(a, "vpc-live", "eu-west-1", false)
	awsVPC(a, "vpc-east", "us-east-1", false)
	awsVPC(a, "vpc-dead", "eu-west-1", true)
	awsVPC(b, "vpc-b", "eu-west-1", false)

	const (
		gcpMain   = "https://www.googleapis.com/compute/v1/projects/target-project/global/networks/main"
		gcpShared = "https://www.googleapis.com/compute/v1/projects/host-project/global/networks/shared"
	)
	gcpNet := env.SeedFor(t, g.ID, named("gcp_networks", "net-main", "", map[string]any{"native_ref": gcpMain}, false))[0].ID
	env.SeedFor(t, host.ID, named("gcp_networks", "net-shared", "", map[string]any{"native_ref": gcpShared}, false))
	gcpSubnet := func(native, ref string) string {
		return keyOf("gcp", "subnet", env.SeedFor(t, g.ID, named("gcp_subnets", native, "europe-west1", map[string]any{"network_ref": ref}, false))[0].ID)
	}
	aliyunVPC := env.SeedFor(t, l.ID, named("aliyun_vpcs", "vpc-l1", "cn-hangzhou", map[string]any{"native_ref": "vpc-l1"}, false))[0].ID
	aliyunSubnet := func(native, region string) string {
		return keyOf("aliyun", "subnet", env.SeedFor(t, l.ID, named("aliyun_vswitches", native, region, map[string]any{"network_ref": "vpc-l1"}, false))[0].ID)
	}

	matched := awsSubnet("sn-live", "eu-west-1", "vpc-live", false)
	deletedMatched := awsSubnet("sn-live-gone", "eu-west-1", "vpc-live", true)
	cases := map[string]struct {
		key    string
		parent string
	}{
		"aws same identity":           {matched, keyOf("aws", "vpc", live)},
		"aws deleted subnet live vpc": {deletedMatched, keyOf("aws", "vpc", live)},
		"gcp exact global ref":        {gcpSubnet("sn-gcp", gcpMain), keyOf("gcp", "vpc", gcpNet)},
		"aliyun same region":          {aliyunSubnet("vsw-1", "cn-hangzhou"), keyOf("aliyun", "vpc", aliyunVPC)},
		"aws other region":            {awsSubnet("sn-east", "eu-west-1", "vpc-east", false), ""},
		"aws empty ref":               {awsSubnet("sn-empty", "eu-west-1", "", false), ""},
		"aws absent vpc":              {awsSubnet("sn-absent", "eu-west-1", "vpc-absent", false), ""},
		"aws deleted vpc":             {awsSubnet("sn-dead", "eu-west-1", "vpc-dead", false), ""},
		"aws deleted vpc and subnet":  {awsSubnet("sn-dead-gone", "eu-west-1", "vpc-dead", true), ""},
		"aws other account vpc":       {awsSubnet("sn-b", "eu-west-1", "vpc-b", false), ""},
		"gcp shared vpc host":         {gcpSubnet("sn-shared", gcpShared), ""},
		"gcp empty ref":               {gcpSubnet("sn-gcp-empty", ""), ""},
		"aliyun other region":         {aliyunSubnet("vsw-2", "cn-shanghai"), ""},
		// A malformed regionless regional snapshot never links to a
		// readable parent in some region.
		"aws blank region":    {awsSubnet("sn-noregion", "", "vpc-live", false), ""},
		"aliyun blank region": {aliyunSubnet("vsw-noregion", ""), ""},
	}
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: allFamilies}}}
	svc := subnet.NewService(subnet.NewRepo(env.DB))
	var unavailable []string
	for name, c := range cases {
		d, err := svc.FindByKey(withGrants(whole), c.key, true)
		require.NoError(t, err, name)
		got := parentOf(t, d)
		if c.parent != "" {
			require.Equal(t, `{"asset_key":"`+c.parent+`"}`, got, name)
			require.Equal(t, c.parent, d.Parent.AssetKey, name)
			continue
		}
		unavailable = append(unavailable, got)
	}
	require.Len(t, unavailable, 11)
	for _, got := range unavailable {
		require.Equal(t, `{"status":"unavailable"}`, got)
	}

	// A subnet the caller reads whose parent VPC it cannot read: the same
	// unavailable state.
	nameGlob := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: a.ID, Families: []scope.Family{scope.FamilyNetwork}, NamePattern: "sn-*"}}}
	d, err := svc.FindByKey(withGrants(nameGlob), matched, false)
	require.NoError(t, err)
	require.Equal(t, `{"status":"unavailable"}`, parentOf(t, d))
	// A deleted subnet is hidden from a caller who does not read the whole account.
	_, err = svc.FindByKey(withGrants(nameGlob), deletedMatched, true)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)
	// Without include_deleted the deleted subnet is not found even for a whole reader.
	_, err = svc.FindByKey(withGrants(whole), deletedMatched, false)
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)
}

func TestSubnetDetailNotFoundParity(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "eu-west-1")
	b := env.AddAccount(t, "aws", "eu-west-1")
	id := env.Seed(t, assetstest.Row{Table: "aws_subnets", NativeID: "sn-a", Region: "eu-west-1", Raw: map[string]any{"name": "sn-a", "vpc_id": "vpc-a"}})[0].ID
	svc := subnet.NewService(subnet.NewRepo(env.DB))
	onB := withGrants(scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: b.ID, Families: allFamilies}}})
	onAInstances := withGrants(scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: env.Account.ID, Families: []scope.Family{scope.FamilyInstance}}}})

	errOf := func(ctx context.Context, key string) *apperr.BizError {
		_, err := svc.FindByKey(ctx, key, true)
		be, ok := apperr.AsBiz(err)
		require.True(t, ok, "%s: %v", key, err)
		return be
	}
	denied := errOf(onB, keyOf("aws", "subnet", id))
	require.Equal(t, apperr.CodeNotFound, denied.Code)
	for _, be := range []*apperr.BizError{
		errOf(onB, "aws:subnet:922337203685477"),
		errOf(onB, "922337203685477"),
		errOf(onAInstances, keyOf("aws", "subnet", id)),
		errOf(withGrants(scope.Grants{}), keyOf("aws", "subnet", id)),
	} {
		require.Equal(t, denied.Code, be.Code)
		require.Equal(t, denied.MessageKey, be.MessageKey)
		require.Equal(t, denied.Message, be.Message)
	}
	// Positive control and a wrong-family key.
	_, err := svc.FindByKey(withGrants(scope.System()), keyOf("aws", "subnet", id), false)
	require.NoError(t, err)
	be := errOf(withGrants(scope.System()), "aws:vpc:1")
	require.Equal(t, apperr.CodeValidation, be.Code)
	require.True(t, strings.HasPrefix(be.MessageKey, "common.validation"))
}
