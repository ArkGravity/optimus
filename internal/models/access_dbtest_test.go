//go:build dbtest

package models_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestAccessSchemaConstraints(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(teardown)
	user := dbtest.SeedUser(t, gdb, "access-user")
	key := dbtest.SeedCloudKey(t, gdb, "access-key")
	acct := dbtest.SeedCloudAccount(t, gdb, key.ID, "access-acct", "us-east-1")
	role := models.Role{Code: "access-role", Name: "Access Role"}
	require.NoError(t, gdb.Create(&role).Error)
	group := models.UserGroup{Code: "ops", Name: "Ops"}
	require.NoError(t, gdb.Create(&group).Error)

	str := func(v string) *string { return &v }
	// base returns a valid role-scoped resource_read policy; each case mutates it.
	base := func() models.AssetAccessPolicy {
		return models.AssetAccessPolicy{
			Name: "p", RoleID: &role.ID, Kind: "resource_read", AccountMode: "one",
			CloudAccountID: &acct.ID, Families: models.StringArray{"database"},
			Regions: models.StringArray{}, TagPresent: models.StringArray{},
			TagExact: datatypes.JSON(`{}`),
		}
	}
	reject := map[string]func(p *models.AssetAccessPolicy){
		"two subjects":        func(p *models.AssetAccessPolicy) { p.UserID = &user.ID },
		"no subject":          func(p *models.AssetAccessPolicy) { p.RoleID = nil },
		"one without account": func(p *models.AssetAccessPolicy) { p.CloudAccountID = nil },
		"all with account":    func(p *models.AssetAccessPolicy) { p.AccountMode = "all" },
		"empty families":      func(p *models.AssetAccessPolicy) { p.Families = models.StringArray{} },
		"unknown family":      func(p *models.AssetAccessPolicy) { p.Families = models.StringArray{"vpc"} },
		"conditions on network": func(p *models.AssetAccessPolicy) {
			p.Families = models.StringArray{"network"}
			p.NamePattern = str("x")
		},
		"regions with all": func(p *models.AssetAccessPolicy) {
			p.AccountMode = "all"
			p.CloudAccountID = nil
			p.Regions = models.StringArray{"us-east-1"}
		},
		"account_action w/ families": func(p *models.AssetAccessPolicy) { p.Kind = "account_action"; p.Action = str("operate") },
		"account_action no action":   func(p *models.AssetAccessPolicy) { p.Kind = "account_action"; p.Families = models.StringArray{} },
		"resource_read with action":  func(p *models.AssetAccessPolicy) { p.Action = str("operate") },
		"tag_exact array":            func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`[]`) },
		"bad kind":                   func(p *models.AssetAccessPolicy) { p.Kind = "other" },
	}
	for name, mutate := range reject {
		t.Run("reject "+name, func(t *testing.T) {
			p := base()
			mutate(&p)
			require.Error(t, gdb.Create(&p).Error)
		})
	}

	t.Run("accept role resource_read with conditions", func(t *testing.T) {
		p := base()
		p.Regions = models.StringArray{"us-east-1"}
		p.NamePattern = str("db-%")
		p.TagExact = datatypes.JSON(`{"env":"prod"}`)
		p.TagPresent = models.StringArray{"owner"}
		require.NoError(t, gdb.Create(&p).Error)
		var got models.AssetAccessPolicy
		require.NoError(t, gdb.First(&got, p.ID).Error)
		require.Equal(t, models.StringArray{"database"}, got.Families)
		require.Equal(t, models.StringArray{"us-east-1"}, got.Regions)
	})
	t.Run("accept group account_action manage on all accounts", func(t *testing.T) {
		p := models.AssetAccessPolicy{
			Name: "g", GroupID: &group.ID, Kind: "account_action", AccountMode: "all",
			Families: models.StringArray{}, Regions: models.StringArray{}, TagPresent: models.StringArray{},
			TagExact: datatypes.JSON(`{}`), Action: str("manage"),
		}
		require.NoError(t, gdb.Create(&p).Error)
	})
	t.Run("account delete restricted while referenced", func(t *testing.T) {
		require.Error(t, gdb.Exec("DELETE FROM cloud_accounts WHERE id = ?", acct.ID).Error)
	})
	t.Run("group code unique among live rows", func(t *testing.T) {
		require.Error(t, gdb.Create(&models.UserGroup{Code: "ops", Name: "dup"}).Error)
		require.NoError(t, gdb.Delete(&group).Error)
		require.NoError(t, gdb.Create(&models.UserGroup{Code: "ops", Name: "again"}).Error)
	})
}
