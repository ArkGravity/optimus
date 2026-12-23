//go:build dbtest

package models_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// requirePg asserts the error is a PostgreSQL error with the given SQLSTATE and
// (when non-empty) constraint name.
func requirePg(t *testing.T, err error, code, constraint string) {
	t.Helper()
	require.Error(t, err)
	var pg *pgconn.PgError
	require.True(t, errors.As(err, &pg), "not a pg error: %v", err)
	require.Equal(t, code, pg.Code, pg.Message)
	if constraint != "" {
		require.Equal(t, constraint, pg.ConstraintName)
	}
}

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
	pairs := func(n int) datatypes.JSON {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf(`"k%d":"v"`, i)
		}
		return datatypes.JSON("{" + strings.Join(parts, ",") + "}")
	}
	long := func(n int) string { return strings.Repeat("a", n) }

	type tc struct {
		mutate     func(p *models.AssetAccessPolicy)
		constraint string
	}
	reject := map[string]tc{
		"two subjects":        {func(p *models.AssetAccessPolicy) { p.UserID = &user.ID }, "chk_aap_one_subject"},
		"no subject":          {func(p *models.AssetAccessPolicy) { p.RoleID = nil }, "chk_aap_one_subject"},
		"one without account": {func(p *models.AssetAccessPolicy) { p.CloudAccountID = nil }, "chk_aap_account_ref"},
		"all with account":    {func(p *models.AssetAccessPolicy) { p.AccountMode = "all" }, "chk_aap_account_ref"},
		"empty families":      {func(p *models.AssetAccessPolicy) { p.Families = models.StringArray{} }, "chk_aap_resource_read"},
		"unknown family":      {func(p *models.AssetAccessPolicy) { p.Families = models.StringArray{"vpc"} }, "chk_aap_resource_read"},
		"conditions on network": {func(p *models.AssetAccessPolicy) {
			p.Families = models.StringArray{"network"}
			p.NamePattern = str("x")
		}, "chk_aap_conditions_families"},
		"regions with all": {func(p *models.AssetAccessPolicy) {
			p.AccountMode = "all"
			p.CloudAccountID = nil
			p.Regions = models.StringArray{"us-east-1"}
		}, "chk_aap_regions_need_account"},
		"account_action w/ families": {func(p *models.AssetAccessPolicy) { p.Kind = "account_action"; p.Action = str("operate") }, "chk_aap_account_action"},
		"account_action no action":   {func(p *models.AssetAccessPolicy) { p.Kind = "account_action"; p.Families = models.StringArray{} }, "chk_aap_account_action"},
		"resource_read with action":  {func(p *models.AssetAccessPolicy) { p.Action = str("operate") }, "chk_aap_resource_read"},
		"tag_exact array":            {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`[]`) }, "chk_aap_tag_exact_valid"},
		"bad kind":                   {func(p *models.AssetAccessPolicy) { p.Kind = "other" }, "chk_aap_kind"},
		"11 tag_exact pairs":         {func(p *models.AssetAccessPolicy) { p.TagExact = pairs(11) }, "chk_aap_tag_exact_valid"},
		"tag_exact key 129":          {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`{"` + long(129) + `":"v"}`) }, "chk_aap_tag_exact_valid"},
		"tag_exact value 129":        {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`{"k":"` + long(129) + `"}`) }, "chk_aap_tag_exact_valid"},
		"tag_exact number value":     {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`{"k":1}`) }, "chk_aap_tag_exact_valid"},
		"tag_exact null value":       {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`{"k":null}`) }, "chk_aap_tag_exact_valid"},
		"tag_exact nested value":     {func(p *models.AssetAccessPolicy) { p.TagExact = datatypes.JSON(`{"k":{"a":"b"}}`) }, "chk_aap_tag_exact_valid"},
		"11 tag_present": {func(p *models.AssetAccessPolicy) {
			p.TagPresent = models.StringArray{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
		}, "chk_aap_limits"},
		"tag_present key 129": {func(p *models.AssetAccessPolicy) { p.TagPresent = models.StringArray{long(129)} }, "chk_aap_tag_present_shape"},
		"51 regions": {func(p *models.AssetAccessPolicy) {
			p.Regions = make(models.StringArray, 51)
			for i := range p.Regions {
				p.Regions[i] = fmt.Sprintf("r%d", i)
			}
		}, "chk_aap_limits"},
		"name_pattern 129": {func(p *models.AssetAccessPolicy) { p.NamePattern = str(long(129)) }, ""},
	}
	for name, c := range reject {
		t.Run("reject "+name, func(t *testing.T) {
			p := base()
			c.mutate(&p)
			code := "23514"
			if c.constraint == "" {
				code = "22001" // varchar(128) column length, not a CHECK
			}
			requirePg(t, gdb.Create(&p).Error, code, c.constraint)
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
	t.Run("accept limit boundaries", func(t *testing.T) {
		p := base()
		p.NamePattern = str(long(128))
		p.TagExact = pairs(10)
		p.TagPresent = models.StringArray{"a", "b", "c", "d", "e", "f", "g", "h", "i", long(128)}
		p.Families = models.StringArray{"database", "instance"}
		require.NoError(t, gdb.Create(&p).Error)
		q := base()
		q.TagExact = datatypes.JSON(`{"` + long(128) + `":"` + long(128) + `"}`)
		require.NoError(t, gdb.Create(&q).Error)
	})
	t.Run("accept group account_action manage on all accounts", func(t *testing.T) {
		p := models.AssetAccessPolicy{
			Name: "g", GroupID: &group.ID, Kind: "account_action", AccountMode: "all",
			Families: models.StringArray{}, Regions: models.StringArray{}, TagPresent: models.StringArray{},
			TagExact: datatypes.JSON(`{}`), Action: str("manage"),
		}
		require.NoError(t, gdb.Create(&p).Error)
	})

	// Raw SQL so Go types cannot normalize malformed array shapes.
	insert := func(families, regions, tagPresent string) error {
		return gdb.Exec(`INSERT INTO asset_access_policies
			(name, role_id, kind, account_mode, cloud_account_id, families, regions, tag_present)
			VALUES ('raw', ?, 'resource_read', 'one', ?, ?::text[], ?::text[], ?::text[])`,
			role.ID, acct.ID, families, regions, tagPresent).Error
	}
	rawCases := map[string]struct{ f, r, tp, constraint string }{
		"2-D families":      {`{{database},{instance}}`, `{}`, `{}`, "chk_aap_families_shape"},
		"NULL family":       {`{database,NULL}`, `{}`, `{}`, "chk_aap_families_shape"},
		"duplicate family":  {`{database,database}`, `{}`, `{}`, "chk_aap_families_shape"},
		"unsorted families": {`{instance,database}`, `{}`, `{}`, "chk_aap_families_shape"},
		"offset families":   {`[2:2]={database}`, `{}`, `{}`, "chk_aap_families_shape"},
		"2-D regions":       {`{database}`, `{{a},{b}}`, `{}`, "chk_aap_regions_shape"},
		"NULL region":       {`{database}`, `{NULL}`, `{}`, "chk_aap_regions_shape"},
		"2-D tag_present":   {`{database}`, `{}`, `{{a},{b}}`, "chk_aap_tag_present_shape"},
		"NULL tag_present":  {`{database}`, `{}`, `{NULL}`, "chk_aap_tag_present_shape"},
	}
	for name, c := range rawCases {
		t.Run("raw reject "+name, func(t *testing.T) {
			requirePg(t, insert(c.f, c.r, c.tp), "23514", c.constraint)
		})
	}
	t.Run("raw accept canonical families", func(t *testing.T) {
		require.NoError(t, insert(`{database,firewall,instance,network}`, `{}`, `{}`))
	})

	t.Run("account delete restricted while referenced", func(t *testing.T) {
		own := dbtest.SeedCloudAccount(t, gdb, key.ID, "restrict-acct", "us-east-1")
		p := base()
		p.CloudAccountID = &own.ID
		require.NoError(t, gdb.Create(&p).Error)
		requirePg(t, gdb.Exec("DELETE FROM cloud_accounts WHERE id = ?", own.ID).Error, "23503", "")
	})
	t.Run("group code unique among live rows", func(t *testing.T) {
		requirePg(t, gdb.Create(&models.UserGroup{Code: "ops", Name: "dup"}).Error, "23505", "user_groups_code_uniq")
		require.NoError(t, gdb.Delete(&group).Error)
		require.NoError(t, gdb.Create(&models.UserGroup{Code: "ops", Name: "again"}).Error)
	})
}
