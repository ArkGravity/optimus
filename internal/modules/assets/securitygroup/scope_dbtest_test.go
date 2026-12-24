//go:build dbtest

package securitygroup

import (
	"context"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

var allFamilies = []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}

func TestLegacySecurityGroups_Scoped(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "sg-scope-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-scope-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-scope-b", "us-east-1")
	c := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-scope-c", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	rules := datatypes.JSON(`[{"protocol":"tcp","from_port":443,"to_port":443,"target_type":"security_group","target":"sg-peer","owner_id":"999999999999"}]`)
	ids := map[string]uint64{}
	for _, row := range []models.AWSSecurityGroup{
		{CloudAccountID: a.ID, Region: "us-east-1", GroupID: "sg-a", Name: "a-live", InboundRules: rules, LastSeenAt: now},
		{CloudAccountID: a.ID, Region: "us-east-1", GroupID: "sg-a-gone", Name: "a-gone", LastSeenAt: now},
		{CloudAccountID: b.ID, Region: "us-east-1", GroupID: "sg-b", Name: "b-live", LastSeenAt: now},
		{CloudAccountID: c.ID, Region: "us-east-1", GroupID: "sg-c", Name: "c-live", LastSeenAt: now},
	} {
		require.NoError(t, gdb.Create(&row).Error)
		ids[row.Name] = row.ID
	}
	require.NoError(t, gdb.Exec("UPDATE aws_security_groups SET deleted_at = now() WHERE id = ?", ids["a-gone"]).Error)
	require.NoError(t, gdb.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", c.ID).Error)

	svc := NewService(NewRepo(gdb))
	firewallA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyFirewall}}}}
	wholeA := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: a.ID, Families: allFamilies}}}
	networkAll := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 3, AllAccounts: true, Families: []scope.Family{scope.FamilyNetwork}}}}

	list := func(g scope.Grants, includeDeleted bool) []string {
		t.Helper()
		ctx := scope.WithGrants(context.Background(), g)
		res, err := svc.List(ctx, ListQuery{IncludeDeleted: includeDeleted})
		require.NoError(t, err)
		require.EqualValues(t, len(res.Items), res.Total)
		names := make([]string, 0, len(res.Items))
		for _, item := range res.Items {
			names = append(names, item.Name)
		}
		sort.Strings(names)
		return names
	}
	visible := func(g scope.Grants, name string) bool {
		t.Helper()
		ctx := scope.WithGrants(context.Background(), g)
		detail, err := svc.Get(ctx, ids[name])
		if err == nil {
			require.Equal(t, name, detail.Name)
			for _, rule := range detail.InboundRules {
				require.Empty(t, rule.OwnerID)
			}
			return true
		}
		var biz *apperr.BizError
		require.ErrorAs(t, err, &biz)
		require.Equal(t, apperr.CodeNotFound, biz.Code)
		return false
	}

	// Soft-deleted accounts are hidden for everyone, including System().
	require.Equal(t, []string{"a-live", "b-live"}, list(scope.System(), false))
	require.Equal(t, []string{"a-gone", "a-live", "b-live"}, list(scope.System(), true))
	require.False(t, visible(scope.System(), "c-live"))
	require.True(t, visible(scope.System(), "a-gone"))

	// A partial firewall grant sees its account's live rows only.
	require.Equal(t, []string{"a-live"}, list(firewallA, false))
	require.Equal(t, []string{"a-live"}, list(firewallA, true))
	require.True(t, visible(firewallA, "a-live"))
	require.False(t, visible(firewallA, "a-gone"))
	require.False(t, visible(firewallA, "b-live"))

	// Deleted rows need a whole-account read.
	require.Equal(t, []string{"a-gone", "a-live"}, list(wholeA, true))
	require.True(t, visible(wholeA, "a-gone"))

	// A grant without the firewall family, or no grant, sees nothing.
	for _, g := range []scope.Grants{networkAll, {}} {
		require.Empty(t, list(g, true))
		require.False(t, visible(g, "a-live"))
	}
	// Absent grants in the context deny.
	res, err := svc.List(context.Background(), ListQuery{})
	require.NoError(t, err)
	require.Zero(t, res.Total)
}

// One Grants value holding several policies: grants are never merged, so the
// whole-account reveal of deleted rows applies to A only.
func TestLegacySecurityGroups_ScopedMixedGrants(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "sg-mixed-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-mixed-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-mixed-b", "us-east-1")
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	ids := map[string]uint64{}
	for _, row := range []models.AWSSecurityGroup{
		{CloudAccountID: a.ID, Region: "us-east-1", GroupID: "sg-a", Name: "a-live", LastSeenAt: now},
		{CloudAccountID: a.ID, Region: "us-east-1", GroupID: "sg-a-gone", Name: "a-gone", LastSeenAt: now},
		{CloudAccountID: b.ID, Region: "us-east-1", GroupID: "sg-b", Name: "b-live", LastSeenAt: now},
		{CloudAccountID: b.ID, Region: "us-east-1", GroupID: "sg-b-gone", Name: "b-gone", LastSeenAt: now},
	} {
		require.NoError(t, gdb.Create(&row).Error)
		ids[row.Name] = row.ID
	}
	require.NoError(t, gdb.Exec("UPDATE aws_security_groups SET deleted_at = now() WHERE id IN (?, ?)", ids["a-gone"], ids["b-gone"]).Error)

	g := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: a.ID, Families: allFamilies},
		{PolicyID: 2, AccountID: b.ID, Families: []scope.Family{scope.FamilyFirewall}},
	}}
	ctx := scope.WithGrants(context.Background(), g)
	svc := NewService(NewRepo(gdb))

	res, err := svc.List(ctx, ListQuery{IncludeDeleted: true})
	require.NoError(t, err)
	require.EqualValues(t, 3, res.Total)
	names := make([]string, 0, len(res.Items))
	for _, item := range res.Items {
		names = append(names, item.Name)
	}
	sort.Strings(names)
	require.Equal(t, []string{"a-gone", "a-live", "b-live"}, names)

	// Pagination keeps the total of the whole filtered set.
	res, err = svc.List(ctx, ListQuery{IncludeDeleted: true, Page: 2, Size: 2})
	require.NoError(t, err)
	require.EqualValues(t, 3, res.Total)
	require.Len(t, res.Items, 1)

	for name, want := range map[string]bool{"a-live": true, "a-gone": true, "b-live": true, "b-gone": false} {
		_, err := svc.Get(ctx, ids[name])
		if want {
			require.NoError(t, err, name)
			continue
		}
		var biz *apperr.BizError
		require.ErrorAs(t, err, &biz, name)
		require.Equal(t, apperr.CodeNotFound, biz.Code, name)
	}
}
