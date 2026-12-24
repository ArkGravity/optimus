//go:build dbtest

package query

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestAccountIdentityNeedsDetailAccess checks that resource rows carry the
// account identifiers (GCP project_id, AWS owner_id) only for callers with
// detail access to the row's account (whole-account read or manage), the same
// rule that limits account rows. The JSON shape stays the same.
func TestAccountIdentityNeedsDetailAccess(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "identity-key")
	aws := dbtest.SeedCloudAccount(t, gdb, key.ID, "identity-aws", "us-east-1")
	gcp := dbtest.SeedCloudAccount(t, gdb, key.ID, "identity-gcp", "us-central1")
	require.NoError(t, gdb.Model(gcp).Updates(map[string]any{"provider": "gcp", "project_id": "secret-project-x"}).Error)
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	sg := models.AWSSecurityGroup{CloudAccountID: aws.ID, Region: "us-east-1", GroupID: "sg-1", Name: "sg-1", OwnerID: "123456789012", InboundRules: datatypes.JSON(`[]`), OutboundRules: datatypes.JSON(`[]`), LastSeenAt: now}
	require.NoError(t, gdb.Create(&sg).Error)
	inst := models.GCPInstance{CloudAccountID: gcp.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "1", Name: "web-1", LastSeenAt: now}
	require.NoError(t, gdb.Create(&inst).Error)
	repo := NewRepo(gdb)
	ctx := context.Background()

	all := []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}
	partial := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: aws.ID, Families: []scope.Family{scope.FamilyFirewall}},
		{PolicyID: 2, AccountID: gcp.ID, Families: []scope.Family{scope.FamilyInstance}},
	}}
	// Two partial grants together read every family but never a whole account.
	split := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: aws.ID, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyInstance}},
		{PolicyID: 3, AccountID: aws.ID, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyNetwork}},
		{PolicyID: 2, AccountID: gcp.ID, Families: []scope.Family{scope.FamilyInstance}},
	}}
	operate := scope.Grants{Read: partial.Read, Actions: []scope.ActionGrant{{PolicyID: 4, AllAccounts: true, Action: scope.ActionOperate}}}
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 5, AllAccounts: true, Families: all}}}
	manage := scope.Grants{Read: partial.Read, Actions: []scope.ActionGrant{{PolicyID: 6, AllAccounts: true, Action: scope.ActionManage}}}

	cases := map[string]struct {
		grants  scope.Grants
		visible bool
	}{
		"partial":           {partial, false},
		"splitFamilies":     {split, false},
		"partialAndOperate": {operate, false},
		"wholeAccountRead":  {whole, true},
		"partialAndManage":  {manage, true},
		"system":            {scope.System(), true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wantOwner, wantProject := "", ""
			if tc.visible {
				wantOwner, wantProject = "123456789012", "secret-project-x"
			}
			firewalls, total, err := repo.ListFirewalls(ctx, tc.grants, Filter{Page: 1, Size: 20})
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Equal(t, wantOwner, firewalls[0].OwnerID)
			fw, err := repo.FindFirewall(ctx, tc.grants, "aws:firewall:"+strconv.FormatUint(sg.ID, 10), false)
			require.NoError(t, err)
			require.Equal(t, wantOwner, fw.OwnerID)

			instances, total, err := repo.ListInstances(ctx, tc.grants, Filter{Page: 1, Size: 20})
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Equal(t, wantProject, instances[0].ProjectID)
			found, err := repo.FindInstance(ctx, tc.grants, "gcp:instance:"+strconv.FormatUint(inst.ID, 10), false)
			require.NoError(t, err)
			require.Equal(t, wantProject, found.ProjectID)
			raw, err := json.Marshal(found)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"project_id":"`+wantProject+`"`, "the key stays in the JSON shape")
			if !tc.visible {
				for _, secret := range []string{"secret-project-x", "123456789012"} {
					for _, v := range []any{firewalls, fw, instances, found} {
						b, _ := json.Marshal(v)
						require.NotContains(t, string(b), secret)
					}
				}
			}

			// The project filter must not work as an oracle for a hidden
			// project: it matches only rows whose project the caller may read.
			filtered, total, err := repo.ListInstances(ctx, tc.grants, Filter{ProjectID: "secret-project-x", Page: 1, Size: 20})
			require.NoError(t, err)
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
