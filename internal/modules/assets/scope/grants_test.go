package scope

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
)

const (
	acctA uint64 = 11
	acctB uint64 = 22
)

var allFamilies = []Family{FamilyDatabase, FamilyFirewall, FamilyInstance, FamilyNetwork}

func TestPredicate_NoGrantIsFalse(t *testing.T) {
	sql, args := Grants{}.Predicate(FamilyInstance)
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)

	// A grant on another family does not leak.
	g := Grants{Read: []ReadGrant{{PolicyID: 1, AllAccounts: true, Families: []Family{FamilyDatabase}}}}
	sql, args = g.Predicate(FamilyInstance)
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)
}

func TestPredicate_SystemIsTrue(t *testing.T) {
	for _, f := range allFamilies {
		sql, args := System().Predicate(f)
		require.Equal(t, "TRUE", sql)
		require.Empty(t, args)
	}
}

func TestPredicate_AllAccountsUnconditionedIsTrue(t *testing.T) {
	g := Grants{Read: []ReadGrant{
		{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyInstance}, NamePattern: "web-*"},
		{PolicyID: 2, AllAccounts: true, Families: []Family{FamilyInstance}},
	}}
	sql, args := g.Predicate(FamilyInstance)
	require.Equal(t, "TRUE", sql)
	require.Empty(t, args)

	// An all-accounts grant with a condition is not TRUE.
	g = Grants{Read: []ReadGrant{{PolicyID: 3, AllAccounts: true, Families: []Family{FamilyInstance}, NamePattern: "web-*"}}}
	sql, args = g.Predicate(FamilyInstance)
	require.Equal(t, `((name ILIKE ? ESCAPE '\'))`, sql)
	require.Equal(t, []any{"web-%"}, args)
}

func TestPredicate_EscapesGlob(t *testing.T) {
	g := Grants{Read: []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyDatabase}, NamePattern: `db_prod%\*`}}}
	sql, args := g.Predicate(FamilyDatabase)
	require.Equal(t, `((cloud_account_id = ? AND name ILIKE ? ESCAPE '\'))`, sql)
	require.Equal(t, []any{acctA, `db\_prod\%\\%`}, args)
}

func TestPredicate_GrantsAreNotMerged(t *testing.T) {
	g := Grants{Read: []ReadGrant{
		{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyDatabase}, Regions: []string{"r1"}},
		{PolicyID: 2, AccountID: acctB, Families: []Family{FamilyDatabase}},
	}}
	sql, args := g.Predicate(FamilyDatabase)
	require.Equal(t, "((cloud_account_id = ? AND region = ANY(?::text[])) OR (cloud_account_id = ?))", sql)
	require.Equal(t, []any{acctA, models.StringArray{"r1"}, acctB}, args)
}

func TestPredicate_TagConditions(t *testing.T) {
	g := Grants{Read: []ReadGrant{{
		PolicyID: 1, AccountID: acctA, Families: []Family{FamilyDatabase, FamilyInstance},
		TagExact: map[string]string{"env": "prod"}, TagPresent: []string{"owner"},
	}}}
	sql, args := g.Predicate(FamilyInstance)
	require.Equal(t, "((cloud_account_id = ? AND tags @> ?::jsonb AND jsonb_exists(tags, ?)))", sql)
	require.Equal(t, []any{acctA, `{"env":"prod"}`, "owner"}, args)

	// Aliyun databases need tag evidence; other providers keep historic matching.
	sql, args = g.Predicate(FamilyDatabase)
	require.Equal(t, "((cloud_account_id = ? AND tags @> ?::jsonb AND jsonb_exists(tags, ?) AND (provider <> 'aliyun' OR tags_observed_at IS NOT NULL)))", sql)
	require.Equal(t, []any{acctA, `{"env":"prod"}`, "owner"}, args)

	// Without a provider or evidence column the tag-conditioned database
	// branch fails closed.
	sql, args = g.PredicateCols(FamilyDatabase, Columns{Account: "a", Region: "r", Name: "n", Tags: "t", TagsObservedAt: "o"})
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)
	sql, args = g.PredicateCols(FamilyDatabase, Columns{Account: "a", Region: "r", Name: "n", Tags: "t", Provider: "p"})
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)
	sql, _ = g.PredicateCols(FamilyDatabase, Columns{Account: "a", Region: "r", Name: "n", Tags: "t", Provider: "p", TagsObservedAt: "o"})
	require.Equal(t, "((a = ? AND t @> ?::jsonb AND jsonb_exists(t, ?) AND (p <> 'aliyun' OR o IS NOT NULL)))", sql)

	// The instance branch is unchanged: every provider collects instance tags
	// and none requires evidence, so no provider or evidence column is needed.
	sql, _ = g.PredicateCols(FamilyInstance, Columns{Account: "a", Region: "r", Name: "n", Tags: "t"})
	require.Equal(t, "((a = ? AND t @> ?::jsonb AND jsonb_exists(t, ?)))", sql)
}

func TestPredicate_TagGrantExcludesNotApplicableProviders(t *testing.T) {
	// Policies only attach conditions to instance and database grants; this
	// grant is built directly to pin the derivation for the other families.
	for _, f := range []Family{FamilyNetwork, FamilyFirewall} {
		g := Grants{Read: []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: []Family{f}, TagPresent: []string{"owner"}}}}
		sql, args := g.Predicate(f)
		require.Equal(t, "((cloud_account_id = ? AND jsonb_exists(tags, ?) AND provider <> ALL(?::text[])))", sql, f)
		require.Equal(t, []any{acctA, "owner", models.StringArray{"gcp"}}, args, f)
	}
}

func TestScopeTagListsMatchCapability(t *testing.T) {
	require.Empty(t, taglessProviders(FamilyInstance))
	require.Empty(t, taglessProviders(FamilyDatabase))
	require.Equal(t, []string{"gcp"}, taglessProviders(FamilyNetwork))
	require.Equal(t, []string{"gcp"}, taglessProviders(FamilyFirewall))
	require.Equal(t, []string{"aliyun"}, evidenceProviders(FamilyDatabase))
	for _, f := range []Family{FamilyInstance, FamilyNetwork, FamilyFirewall} {
		require.Empty(t, evidenceProviders(f), f)
	}
}

func TestPredicate_CustomColumnsAndEmptyRegion(t *testing.T) {
	g := Grants{Read: []ReadGrant{
		{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyInstance}, Regions: []string{""}},
		{PolicyID: 2, AccountID: acctB, Families: []Family{FamilyInstance}, Regions: []string{"", "r2"}},
	}}
	sql, args := g.PredicateCols(FamilyInstance, Columns{Account: "x.acct", Region: "x.reg", Name: "x.n", Tags: "x.t"})
	// A region list made only of empty strings matches nothing.
	require.Equal(t, "((x.acct = ? AND x.reg = ANY(?::text[])))", sql)
	require.Equal(t, []any{acctB, models.StringArray{"r2"}}, args)
}

func TestCan_ActionsDoNotImplyRead(t *testing.T) {
	g := Grants{Actions: []ActionGrant{{PolicyID: 1, AccountID: acctA, Action: ActionManage}}}
	require.True(t, g.Can(ActionManage, acctA))
	require.True(t, g.Can(ActionOperate, acctA))
	require.False(t, g.WholeAccountRead(acctA))
	require.True(t, g.CanSeeAccount(acctA))
	require.False(t, g.HasRead())
	require.Empty(t, g.ReadFamilies())
	for _, f := range allFamilies {
		sql, args := g.Predicate(f)
		require.Equal(t, "FALSE", sql)
		require.Empty(t, args)
	}
	sql, _ := g.WholeAccountReadPredicate("id")
	require.Equal(t, "FALSE", sql)
}

func TestCan_ReadOnANDManageOnBNeverManageA(t *testing.T) {
	g := Grants{
		Read:    []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: allFamilies}},
		Actions: []ActionGrant{{PolicyID: 2, AccountID: acctB, Action: ActionManage}},
	}
	require.False(t, g.Can(ActionManage, acctA))
	require.False(t, g.Can(ActionOperate, acctA))
	require.True(t, g.Can(ActionManage, acctB))
	require.True(t, g.WholeAccountRead(acctA))
	require.False(t, g.WholeAccountRead(acctB))
	require.False(t, g.CanCreateAccount())

	// operate does not imply manage.
	g = Grants{Actions: []ActionGrant{{PolicyID: 3, AccountID: acctA, Action: ActionOperate}}}
	require.True(t, g.Can(ActionOperate, acctA))
	require.False(t, g.Can(ActionManage, acctA))

	// manage on all accounts covers every account and creation.
	g = Grants{Actions: []ActionGrant{{PolicyID: 4, AllAccounts: true, Action: ActionManage}}}
	require.True(t, g.Can(ActionManage, 999))
	require.True(t, g.CanCreateAccount())
	require.True(t, System().CanCreateAccount())
	require.False(t, Grants{}.CanCreateAccount())
}

func TestWholeAccountRead_RequiresFourFamiliesNoConditions(t *testing.T) {
	three := Grants{Read: []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyDatabase, FamilyFirewall, FamilyInstance}}}}
	require.False(t, three.WholeAccountRead(acctA))

	conditioned := Grants{Read: []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: allFamilies, TagPresent: []string{"k"}}}}
	require.False(t, conditioned.WholeAccountRead(acctA))

	// Two policies that together cover four families are never merged.
	split := Grants{Read: []ReadGrant{
		{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyDatabase, FamilyFirewall}},
		{PolicyID: 2, AccountID: acctA, Families: []Family{FamilyInstance, FamilyNetwork}},
	}}
	require.False(t, split.WholeAccountRead(acctA))
	sql, _ := split.WholeAccountReadPredicate("id")
	require.Equal(t, "FALSE", sql)

	whole := Grants{Read: []ReadGrant{{PolicyID: 1, AccountID: acctA, Families: allFamilies}}}
	require.True(t, whole.WholeAccountRead(acctA))
	require.False(t, whole.WholeAccountRead(acctB))
	sql, args := whole.WholeAccountReadPredicate("a.id")
	require.Equal(t, "a.id IN (?)", sql)
	require.Equal(t, []any{acctA}, args)

	all := Grants{Read: []ReadGrant{{PolicyID: 1, AllAccounts: true, Families: allFamilies}}}
	require.True(t, all.WholeAccountRead(12345))
	sql, _ = all.WholeAccountReadPredicate("id")
	require.Equal(t, "TRUE", sql)
	require.True(t, System().WholeAccountRead(1))
}

func TestAccountVisiblePredicate(t *testing.T) {
	sql, args := Grants{}.AccountVisiblePredicate("id")
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)

	g := Grants{
		Read:    []ReadGrant{{PolicyID: 1, AccountID: acctB, Families: []Family{FamilyDatabase}, Regions: []string{"r"}}},
		Actions: []ActionGrant{{PolicyID: 2, AccountID: acctA, Action: ActionOperate}, {PolicyID: 3, AccountID: acctB, Action: ActionManage}},
	}
	sql, args = g.AccountVisiblePredicate("id")
	require.Equal(t, "id IN (?, ?)", sql)
	require.Equal(t, []any{acctA, acctB}, args)
	require.True(t, g.CanSeeAccount(acctA))
	require.False(t, g.CanSeeAccount(33))

	g.Actions = append(g.Actions, ActionGrant{PolicyID: 4, AllAccounts: true, Action: ActionOperate})
	sql, _ = g.AccountVisiblePredicate("id")
	require.Equal(t, "TRUE", sql)
	sql, _ = System().AccountVisiblePredicate("id")
	require.Equal(t, "TRUE", sql)
}

func TestReadAccountPredicate(t *testing.T) {
	actionOnly := Grants{Actions: []ActionGrant{{PolicyID: 1, AllAccounts: true, Action: ActionManage}}}
	sql, args := actionOnly.ReadAccountPredicate("cloud_account_id")
	require.Equal(t, "FALSE", sql, "action grants never imply read")
	require.Empty(t, args)

	sql, args = Grants{}.ReadAccountPredicate("cloud_account_id")
	require.Equal(t, "FALSE", sql)
	require.Empty(t, args)

	one := Grants{
		Read:    []ReadGrant{{PolicyID: 2, AccountID: 3, Families: []Family{FamilyInstance}, Regions: []string{"r"}}},
		Actions: []ActionGrant{{PolicyID: 3, AccountID: 4, Action: ActionManage}},
	}
	sql, args = one.ReadAccountPredicate("cloud_account_id")
	require.Equal(t, "cloud_account_id IN (?)", sql)
	require.Equal(t, []any{uint64(3)}, args)

	all := Grants{Read: []ReadGrant{one.Read[0], {PolicyID: 4, AllAccounts: true, Families: []Family{FamilyDatabase}, NamePattern: "x*"}}}
	sql, args = all.ReadAccountPredicate("cloud_account_id")
	require.Equal(t, "TRUE", sql)
	require.Empty(t, args)

	sql, args = System().ReadAccountPredicate("cloud_account_id")
	require.Equal(t, "TRUE", sql)
	require.Empty(t, args)
}

func TestReadFamiliesAndFamilyOf(t *testing.T) {
	g := Grants{Read: []ReadGrant{
		{PolicyID: 1, AccountID: acctA, Families: []Family{FamilyNetwork, FamilyDatabase}},
		{PolicyID: 2, AccountID: acctB, Families: []Family{FamilyDatabase}},
	}}
	require.Equal(t, []Family{FamilyDatabase, FamilyNetwork}, g.ReadFamilies())
	require.True(t, g.HasRead())
	require.Equal(t, allFamilies, System().ReadFamilies())

	cases := map[string]Family{"instance": FamilyInstance, "vpc": FamilyNetwork, "subnet": FamilyNetwork, "firewall": FamilyFirewall, "database": FamilyDatabase}
	for pub, want := range cases {
		got, ok := FamilyOf(pub)
		require.True(t, ok, pub)
		require.Equal(t, want, got, pub)
	}
	for _, bad := range []string{"", "network", "Instance", "securitygroup"} {
		_, ok := FamilyOf(bad)
		require.False(t, ok, bad)
	}
}

func TestFromContext_AbsentDenies(t *testing.T) {
	g := FromContext(context.Background())
	sql, _ := g.Predicate(FamilyInstance)
	require.Equal(t, "FALSE", sql)
	require.False(t, g.HasRead())
	require.False(t, g.CanSeeAccount(acctA))

	ctx := WithGrants(context.Background(), System())
	sql, _ = FromContext(ctx).Predicate(FamilyInstance)
	require.Equal(t, "TRUE", sql)
}

func TestActionPredicate_MatchesCan(t *testing.T) {
	g := Grants{Actions: []ActionGrant{{AccountID: acctA, Action: ActionManage}, {AccountID: acctB, Action: ActionOperate}}}
	sql, args := g.ActionPredicate("id", ActionManage)
	require.Equal(t, "id IN (?)", sql)
	require.Equal(t, []any{acctA}, args)
	sql, args = g.ActionPredicate("id", ActionOperate)
	require.Equal(t, "id IN (?, ?)", sql)
	require.Equal(t, []any{acctA, acctB}, args)
	sql, _ = Grants{Read: []ReadGrant{{AllAccounts: true, Families: familiesSorted}}}.ActionPredicate("id", ActionOperate)
	require.Equal(t, "FALSE", sql)
	sql, _ = Grants{Actions: []ActionGrant{{AllAccounts: true, Action: ActionOperate}}}.ActionPredicate("id", ActionManage)
	require.Equal(t, "FALSE", sql)
	sql, _ = Grants{Actions: []ActionGrant{{AllAccounts: true, Action: ActionManage}}}.ActionPredicate("id", ActionOperate)
	require.Equal(t, "TRUE", sql)
	sql, _ = System().ActionPredicate("id", ActionManage)
	require.Equal(t, "TRUE", sql)
}

func TestPolicyGrants(t *testing.T) {
	acct := acctA
	pattern := "db_*"
	p := models.AssetAccessPolicy{
		Kind: "resource_read", AccountMode: "one", CloudAccountID: &acct,
		Families: models.StringArray{"database"}, Regions: models.StringArray{"r1", "r2"},
		NamePattern: &pattern, TagExact: []byte(`{}`), TagPresent: models.StringArray{},
	}
	g, err := PolicyGrants(p, true, []string{"r1"})
	require.NoError(t, err)
	require.Len(t, g.Read, 1)
	require.Equal(t, []string{"r1"}, g.Read[0].Regions)
	require.Equal(t, acctA, g.Read[0].AccountID)

	// No region left enabled: matches nothing (never all regions).
	g, err = PolicyGrants(p, true, []string{"r9"})
	require.NoError(t, err)
	require.Empty(t, g.Read)

	// A policy on a deleted account grants nothing.
	g, err = PolicyGrants(p, false, []string{"r1"})
	require.NoError(t, err)
	require.Empty(t, g.Read)

	// Malformed: conditions on a family that does not allow them.
	p.Families = models.StringArray{"network"}
	_, err = PolicyGrants(p, true, []string{"r1"})
	require.Error(t, err)
}

func TestAccountDetailPredicate_MatchesReadsAccountDetail(t *testing.T) {
	whole := ReadGrant{AccountID: acctA, Families: familiesSorted}
	partial := ReadGrant{AccountID: acctB, Families: []Family{FamilyInstance}}
	cases := []struct {
		name string
		g    Grants
		sql  string
		args []any
	}{
		{"zero", Grants{}, "FALSE", nil},
		{"partialOnly", Grants{Read: []ReadGrant{partial}, Actions: []ActionGrant{{AccountID: acctB, Action: ActionOperate}}}, "FALSE", nil},
		{"wholeOnly", Grants{Read: []ReadGrant{whole, partial}}, "id IN (?)", []any{acctA}},
		{"manageOnly", Grants{Actions: []ActionGrant{{AccountID: acctB, Action: ActionManage}}}, "id IN (?)", []any{acctB}},
		{"both", Grants{Read: []ReadGrant{whole}, Actions: []ActionGrant{{AccountID: acctB, Action: ActionManage}}}, "(id IN (?) OR id IN (?))", []any{acctA, acctB}},
		{"manageAll", Grants{Read: []ReadGrant{whole}, Actions: []ActionGrant{{AllAccounts: true, Action: ActionManage}}}, "TRUE", nil},
		{"system", System(), "TRUE", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sql, args := tc.g.AccountDetailPredicate("id")
			require.Equal(t, tc.sql, sql)
			require.Equal(t, tc.args, args)
		})
	}
	g := Grants{Read: []ReadGrant{whole, partial}, Actions: []ActionGrant{{AccountID: acctB, Action: ActionOperate}}}
	require.True(t, g.ReadsAccountDetail(acctA))
	require.False(t, g.ReadsAccountDetail(acctB))
}
