//go:build dbtest

package scope_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

type subject struct{ user, group, role *uint64 }

func readPolicy(t *testing.T, gdb *gorm.DB, name string, s subject, acct *uint64, families []string, mut func(*models.AssetAccessPolicy)) *models.AssetAccessPolicy {
	t.Helper()
	mode := "all"
	if acct != nil {
		mode = "one"
	}
	p := &models.AssetAccessPolicy{
		Name: name, UserID: s.user, GroupID: s.group, RoleID: s.role,
		Kind: "resource_read", AccountMode: mode, CloudAccountID: acct,
		Families: models.StringArray(families), Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}
	if mut != nil {
		mut(p)
	}
	require.NoError(t, gdb.Create(p).Error)
	return p
}

func actionPolicy(t *testing.T, gdb *gorm.DB, name string, s subject, acct *uint64, action string) *models.AssetAccessPolicy {
	t.Helper()
	mode := "all"
	if acct != nil {
		mode = "one"
	}
	p := &models.AssetAccessPolicy{
		Name: name, UserID: s.user, GroupID: s.group, RoleID: s.role,
		Kind: "account_action", AccountMode: mode, CloudAccountID: acct, Action: &action,
		Families: models.StringArray{}, Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}
	require.NoError(t, gdb.Create(p).Error)
	return p
}

func policyIDs(g scope.Grants) []uint64 {
	var ids []uint64
	for _, r := range g.Read {
		ids = append(ids, r.PolicyID)
	}
	for _, a := range g.Actions {
		ids = append(ids, a.PolicyID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func TestResolve_TruthTable(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	ctx := context.Background()
	r := scope.NewResolver(gdb)

	key := dbtest.SeedCloudKey(t, gdb, "scope-key")
	acctA := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-a", "us-east-1", "us-west-2")
	acctB := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-b", "eu-west-1")
	acctGone := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-gone", "ap-east-1")

	alice := dbtest.SeedUser(t, gdb, "scope-alice")
	other := dbtest.SeedUser(t, gdb, "scope-other")

	group := models.UserGroup{Code: "scope-dba", Name: "DBA"}
	require.NoError(t, gdb.Create(&group).Error)
	deadGroup := models.UserGroup{Code: "scope-dead", Name: "Dead"}
	require.NoError(t, gdb.Create(&deadGroup).Error)
	foreignGroup := models.UserGroup{Code: "scope-foreign", Name: "Foreign"}
	require.NoError(t, gdb.Create(&foreignGroup).Error)
	for _, gid := range []uint64{group.ID, deadGroup.ID} {
		require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: gid, UserID: alice.ID}).Error)
	}
	require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: foreignGroup.ID, UserID: other.ID}).Error)

	role := models.Role{Code: "scope-role", Name: "Role"}
	require.NoError(t, gdb.Create(&role).Error)
	deadRole := models.Role{Code: "scope-dead-role", Name: "Dead Role"}
	require.NoError(t, gdb.Create(&deadRole).Error)
	unassignedRole := models.Role{Code: "scope-unassigned", Name: "Unassigned"}
	require.NoError(t, gdb.Create(&unassignedRole).Error)
	for _, rid := range []uint64{role.ID, deadRole.ID} {
		require.NoError(t, gdb.Create(&models.UserRole{UserID: alice.ID, RoleID: rid}).Error)
	}

	all4 := []string{"database", "firewall", "instance", "network"}
	direct := readPolicy(t, gdb, "direct", subject{user: &alice.ID}, &acctA.ID, all4, nil)
	viaGroup := readPolicy(t, gdb, "via-group", subject{group: &group.ID}, &acctB.ID, []string{"database"}, func(p *models.AssetAccessPolicy) {
		pattern := "db_prod%*"
		p.NamePattern = &pattern
		p.TagExact = datatypes.JSON(`{"env":"prod"}`)
		p.TagPresent = models.StringArray{"owner"}
	})
	viaRole := actionPolicy(t, gdb, "via-role", subject{role: &role.ID}, &acctB.ID, "manage")
	regional := readPolicy(t, gdb, "regional", subject{user: &alice.ID}, &acctA.ID, []string{"instance"}, func(p *models.AssetAccessPolicy) {
		p.Regions = models.StringArray{"us-west-2", "us-east-1"}
	})
	// Contributes nothing: soft-deleted group, soft-deleted role, another
	// user's group, an unassigned role, another user directly, a deleted account.
	readPolicy(t, gdb, "dead-group", subject{group: &deadGroup.ID}, nil, all4, nil)
	actionPolicy(t, gdb, "dead-role", subject{role: &deadRole.ID}, nil, "manage")
	readPolicy(t, gdb, "foreign-group", subject{group: &foreignGroup.ID}, nil, all4, nil)
	readPolicy(t, gdb, "unassigned-role", subject{role: &unassignedRole.ID}, nil, all4, nil)
	readPolicy(t, gdb, "other-user", subject{user: &other.ID}, nil, all4, nil)
	readPolicy(t, gdb, "gone-account", subject{user: &alice.ID}, &acctGone.ID, all4, nil)
	require.NoError(t, gdb.Delete(&deadGroup).Error)
	require.NoError(t, gdb.Delete(&deadRole).Error)
	require.NoError(t, gdb.Delete(acctGone).Error)

	t.Run("direct, group and role subjects", func(t *testing.T) {
		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.NoError(t, err)
		require.Equal(t, []uint64{direct.ID, viaGroup.ID, viaRole.ID, regional.ID}, policyIDs(g))
		require.True(t, g.WholeAccountRead(acctA.ID))
		require.False(t, g.WholeAccountRead(acctB.ID))
		require.True(t, g.Can(scope.ActionManage, acctB.ID))
		require.False(t, g.Can(scope.ActionOperate, acctA.ID))
		require.False(t, g.CanSeeAccount(acctGone.ID))
		require.False(t, g.CanCreateAccount())

		var grp scope.ReadGrant
		for _, rg := range g.Read {
			if rg.PolicyID == viaGroup.ID {
				grp = rg
			}
		}
		require.Equal(t, acctB.ID, grp.AccountID)
		require.False(t, grp.AllAccounts)
		require.Equal(t, []scope.Family{scope.FamilyDatabase}, grp.Families)
		require.Equal(t, "db_prod%*", grp.NamePattern)
		require.Equal(t, map[string]string{"env": "prod"}, grp.TagExact)
		require.Equal(t, []string{"owner"}, grp.TagPresent)
	})

	t.Run("other user sees only their own grants", func(t *testing.T) {
		g, err := r.Resolve(ctx, gdb, other.ID)
		require.NoError(t, err)
		require.Len(t, g.Read, 2) // foreign-group + other-user, both all-accounts
		require.Empty(t, g.Actions)
	})

	t.Run("unknown user gets zero grants", func(t *testing.T) {
		g, err := r.Resolve(ctx, gdb, 999999)
		require.NoError(t, err)
		require.Empty(t, policyIDs(g))
		sql, _ := g.Predicate(scope.FamilyInstance)
		require.Equal(t, "FALSE", sql)
	})

	t.Run("regions outside enabled_regions are dropped", func(t *testing.T) {
		require.NoError(t, gdb.Model(acctA).Update("enabled_regions", models.StringArray{"us-west-2", "eu-north-1"}).Error)
		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.NoError(t, err)
		var found bool
		for _, rg := range g.Read {
			if rg.PolicyID == regional.ID {
				found = true
				require.Equal(t, []string{"us-west-2"}, rg.Regions)
			}
		}
		require.True(t, found)
	})

	t.Run("policy whose regions were all removed is dropped", func(t *testing.T) {
		require.NoError(t, gdb.Model(acctA).Update("enabled_regions", models.StringArray{"eu-north-1"}).Error)
		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.NoError(t, err)
		require.Equal(t, []uint64{direct.ID, viaGroup.ID, viaRole.ID}, policyIDs(g))
		// The remaining grants on instance are the unconditioned whole-account
		// one only; never "all regions" from the emptied regional policy.
		sql, args := g.Predicate(scope.FamilyInstance)
		require.Equal(t, "((cloud_account_id = ?))", sql)
		require.Equal(t, []any{acctA.ID}, args)
	})

	t.Run("disabled user gets zero grants", func(t *testing.T) {
		require.NoError(t, gdb.Model(alice).Update("status", "disabled").Error)
		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.NoError(t, err)
		require.Empty(t, policyIDs(g))
		require.False(t, g.HasRead())
		require.NoError(t, gdb.Model(alice).Update("status", "enabled").Error)
	})

	t.Run("deleted user gets zero grants", func(t *testing.T) {
		require.NoError(t, gdb.Delete(other).Error)
		g, err := r.Resolve(ctx, gdb, other.ID)
		require.NoError(t, err)
		require.Empty(t, policyIDs(g))
	})

	t.Run("resolves inside the caller's transaction", func(t *testing.T) {
		err := gdb.Transaction(func(tx *gorm.DB) error {
			g, err := r.Resolve(ctx, tx, alice.ID)
			require.NoError(t, err)
			require.NotEmpty(t, g.Read)
			return nil
		})
		require.NoError(t, err)
	})

	t.Run("predicate executes against PostgreSQL", func(t *testing.T) {
		require.NoError(t, gdb.Exec(`CREATE TABLE scope_proj (
			id BIGSERIAL PRIMARY KEY, cloud_account_id BIGINT NOT NULL, region TEXT NOT NULL,
			name TEXT NOT NULL, tags JSONB NOT NULL DEFAULT '{}', provider TEXT NOT NULL)`).Error)
		type row struct {
			acct           uint64
			region, name   string
			tags, provider string
		}
		rows := []row{
			{acctB.ID, "eu-west-1", "db_prod%-1", `{"env":"prod","owner":"x"}`, "aws"},    // literal match
			{acctB.ID, "eu-west-1", "dbXprodY-1", `{"env":"prod","owner":"x"}`, "aws"},    // _ and % as wildcards would match
			{acctB.ID, "eu-west-1", "DB_PROD%Z", `{"env":"prod","owner":"x"}`, "aws"},     // ILIKE is case-insensitive
			{acctB.ID, "eu-west-1", "db_prod%-2", `{"env":"prod"}`, "aws"},                // missing owner
			{acctB.ID, "eu-west-1", "db_prod%-3", `{"env":"dev","owner":"x"}`, "aws"},     // wrong env
			{acctB.ID, "eu-west-1", "db_prod%-4", `{"env":"prod","owner":"x"}`, "aliyun"}, // tagless provider
			{acctA.ID, "eu-west-1", "db_prod%-5", `{"env":"prod","owner":"x"}`, "aws"},    // other account
		}
		for _, rw := range rows {
			require.NoError(t, gdb.Exec(`INSERT INTO scope_proj (cloud_account_id, region, name, tags, provider) VALUES (?, ?, ?, ?::jsonb, ?)`,
				rw.acct, rw.region, rw.name, rw.tags, rw.provider).Error)
		}
		names := func(g scope.Grants, f scope.Family) []string {
			sql, args := g.Predicate(f)
			var out []string
			require.NoError(t, gdb.Table("scope_proj").Where(sql, args...).Order("name").Pluck("name", &out).Error)
			return out
		}

		// Only the group policy grants databases on account B; account A has
		// the whole-account direct grant.
		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.NoError(t, err)
		require.Equal(t, []string{"DB_PROD%Z", "db_prod%-1", "db_prod%-5"}, names(g, scope.FamilyDatabase))

		// Literal backslash.
		require.NoError(t, gdb.Exec(`INSERT INTO scope_proj (cloud_account_id, region, name, provider) VALUES (?, 'r', ?, 'aws'), (?, 'r', ?, 'aws')`,
			acctB.ID, `a\b`, acctB.ID, `aXb`).Error)
		bs := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: acctB.ID, Families: []scope.Family{scope.FamilyInstance}, NamePattern: `a\b`}}}
		require.Equal(t, []string{`a\b`}, names(bs, scope.FamilyInstance))

		// Regions bind as a text[] and global rows (empty region) never match.
		require.NoError(t, gdb.Exec(`INSERT INTO scope_proj (cloud_account_id, region, name, provider) VALUES (?, 'us-west-2', 'zonal', 'aws'), (?, '', 'global', 'aws'), (?, 'us-east-1', 'east', 'aws')`,
			acctA.ID, acctA.ID, acctA.ID).Error)
		reg := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: acctA.ID, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"us-west-2", ""}}}}
		require.Equal(t, []string{"zonal"}, names(reg, scope.FamilyInstance))

		require.Empty(t, names(scope.Grants{}, scope.FamilyInstance))
		var total, sys int64
		require.NoError(t, gdb.Table("scope_proj").Count(&total).Error)
		sql, args := scope.System().Predicate(scope.FamilyInstance)
		require.NoError(t, gdb.Table("scope_proj").Where(sql, args...).Count(&sys).Error)
		require.Equal(t, total, sys)

		// Account predicates execute too.
		var ids []uint64
		sql, args = g.AccountVisiblePredicate("id")
		require.NoError(t, gdb.Table("cloud_accounts").Where(sql, args...).Order("id").Pluck("id", &ids).Error)
		require.Equal(t, []uint64{acctA.ID, acctB.ID}, ids)
		sql, args = g.WholeAccountReadPredicate("id")
		ids = nil
		require.NoError(t, gdb.Table("cloud_accounts").Where(sql, args...).Pluck("id", &ids).Error)
		require.Equal(t, []uint64{acctA.ID}, ids)
	})

	t.Run("middleware stores the resolved scope", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		var got scope.Grants
		e := gin.New()
		e.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, alice.ID) }, scope.Middleware(r))
		e.GET("/x", func(c *gin.Context) { got = scope.FromContext(c.Request.Context()); c.Status(http.StatusNoContent) })
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.Equal(t, http.StatusNoContent, rec.Code)
		require.Equal(t, []uint64{direct.ID, viaGroup.ID, viaRole.ID}, policyIDs(got))
	})

	t.Run("middleware rejects missing user", func(t *testing.T) {
		e := gin.New()
		called := false
		e.Use(scope.Middleware(r))
		e.GET("/x", func(_ *gin.Context) { called = true })
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.False(t, called)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	// Runs last: it weakens a CHECK to plant a row the Go decoder must reject.
	t.Run("malformed policy fails closed", func(t *testing.T) {
		require.NoError(t, gdb.Exec(`ALTER TABLE asset_access_policies DROP CONSTRAINT chk_aap_resource_read`).Error)
		readPolicy(t, gdb, "malformed", subject{user: &alice.ID}, nil, []string{"vpc"}, nil)

		g, err := r.Resolve(ctx, gdb, alice.ID)
		require.Error(t, err)
		require.Empty(t, policyIDs(g))

		e := gin.New()
		called := false
		e.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, alice.ID) }, scope.Middleware(r))
		e.GET("/x", func(_ *gin.Context) { called = true })
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.False(t, called)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, float64(apperr.CodeInternal), body["code"])
		require.NotContains(t, rec.Body.String(), "vpc")
	})
}
