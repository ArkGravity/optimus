//go:build dbtest

package securitygroup

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestLegacySecurityGroups_OwnerNeedsDetailAccess checks that the legacy
// projection keeps owner_id (the AWS account ID) in its JSON shape but blanks
// it unless the caller reads the account whole or manages it.
func TestLegacySecurityGroups_OwnerNeedsDetailAccess(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "sg-owner-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "sg-owner-a", "us-east-1")
	row := models.AWSSecurityGroup{CloudAccountID: a.ID, Region: "us-east-1", GroupID: "sg-a", Name: "a-live", OwnerID: "123456789012", InboundRules: datatypes.JSON(`[]`), OutboundRules: datatypes.JSON(`[]`), LastSeenAt: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)}
	require.NoError(t, gdb.Create(&row).Error)
	svc := NewService(NewRepo(gdb))
	firewallA := []scope.ReadGrant{{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyFirewall}}}

	cases := map[string]struct {
		grants scope.Grants
		want   string
	}{
		"partial":          {scope.Grants{Read: firewallA}, ""},
		"partialOperate":   {scope.Grants{Read: firewallA, Actions: []scope.ActionGrant{{PolicyID: 2, AccountID: a.ID, Action: scope.ActionOperate}}}, ""},
		"wholeAccountRead": {scope.Grants{Read: []scope.ReadGrant{{PolicyID: 3, AccountID: a.ID, Families: allFamilies}}}, "123456789012"},
		"partialManage":    {scope.Grants{Read: firewallA, Actions: []scope.ActionGrant{{PolicyID: 4, AccountID: a.ID, Action: scope.ActionManage}}}, "123456789012"},
		"system":           {scope.System(), "123456789012"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := scope.WithGrants(context.Background(), tc.grants)
			res, err := svc.List(ctx, ListQuery{})
			require.NoError(t, err)
			require.Len(t, res.Items, 1)
			require.Equal(t, tc.want, res.Items[0].OwnerID)
			detail, err := svc.Get(ctx, row.ID)
			require.NoError(t, err)
			require.Equal(t, tc.want, detail.OwnerID)
			raw, err := json.Marshal(detail)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"owner_id":"`+tc.want+`"`)
		})
	}
}
