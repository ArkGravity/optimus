//go:build dbtest

package account

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

var allFamilies = []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}

func grantsCtx(g scope.Grants) context.Context {
	return scope.WithGrants(context.Background(), g)
}

func readGrant(accountID uint64, families ...scope.Family) scope.ReadGrant {
	return scope.ReadGrant{PolicyID: 1, AccountID: accountID, Families: families}
}

func actionGrant(accountID uint64, action scope.Action) scope.ActionGrant {
	return scope.ActionGrant{PolicyID: 2, AccountID: accountID, Action: action}
}

func seedScopedAccount(t *testing.T, gdb *gorm.DB, name string, key *models.CredentialCloudKey) *models.CloudAccount {
	t.Helper()
	row := &models.CloudAccount{
		Name: name, Provider: "aws", CloudKeyID: key.ID, ExternalAccountID: "111111111111",
		ScopeRevision: 3, EnabledRegions: models.StringArray{"us-east-1", "eu-west-1"}, Enabled: true,
	}
	require.NoError(t, gdb.Create(row).Error)
	return row
}

func seedPolicy(t *testing.T, gdb *gorm.DB, userID uint64, accountID *uint64, kind string) *models.AssetAccessPolicy {
	t.Helper()
	mode := "all"
	if accountID != nil {
		mode = "one"
	}
	p := &models.AssetAccessPolicy{
		Name: "p", UserID: &userID, Kind: kind, AccountMode: mode, CloudAccountID: accountID,
		Families: models.StringArray{}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}
	if kind == "resource_read" {
		p.Families = models.StringArray{"database", "firewall", "instance", "network"}
	} else {
		action := "manage"
		p.Action = &action
	}
	require.NoError(t, gdb.Create(p).Error)
	return p
}

func TestAccountList_LimitedSummary(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "limited-a", key)
	b := seedScopedAccount(t, gdb, "operate-b", key)
	c := seedScopedAccount(t, gdb, "whole-c", key)
	seedScopedAccount(t, gdb, "invisible-d", key)
	require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 3, Region: "us-east-1", ResourceType: "instance", Status: "success", Trigger: "manual", StartedAt: time.Now()}).Error)

	g := scope.Grants{
		Read:    []scope.ReadGrant{readGrant(a.ID, scope.FamilyDatabase), readGrant(c.ID, allFamilies...)},
		Actions: []scope.ActionGrant{actionGrant(b.ID, scope.ActionOperate)},
	}
	got, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Equal(t, int64(3), got.Total)
	require.Len(t, got.Items, 3)
	byID := map[uint64]Summary{}
	for _, item := range got.Items {
		byID[item.ID] = item
	}

	limited := byID[a.ID]
	require.True(t, limited.Limited)
	require.Equal(t, "limited-a", limited.Name)
	require.Equal(t, "aws", limited.Provider)
	require.False(t, limited.CanSync)
	require.False(t, limited.CanManage)
	require.Empty(t, limited.ProjectID)
	require.Empty(t, limited.ExternalAccountID)
	require.Zero(t, limited.CloudKeyID)
	require.Empty(t, limited.CloudKeyName)
	require.Zero(t, limited.RegionsCount)
	require.Nil(t, limited.LastSyncAt)
	require.Empty(t, limited.LastSyncStatus)
	require.Zero(t, limited.ScopeRevision)
	raw, err := json.Marshal(limited)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"limited":true`)
	require.Contains(t, string(raw), `"can_sync":false`)
	require.NotContains(t, string(raw), "last_sync_at")

	operate := byID[b.ID]
	require.True(t, operate.Limited)
	require.True(t, operate.CanSync)
	require.False(t, operate.CanManage)
	require.Zero(t, operate.CloudKeyID)

	whole := byID[c.ID]
	require.False(t, whole.Limited)
	require.False(t, whole.CanSync)
	require.Equal(t, key.ID, whole.CloudKeyID)
	require.Equal(t, key.Name, whole.CloudKeyName)
	require.Equal(t, 2, whole.RegionsCount)
	require.Equal(t, int64(3), whole.ScopeRevision)

	// Absent grants deny everything.
	none, err := svc.List(context.Background(), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Zero(t, none.Total)
	require.Empty(t, none.Items)

	// include_deleted shows deleted rows only under whole-account read.
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, c.ID).Error)
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, a.ID).Error)
	deleted, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20, IncludeDeleted: true})
	require.NoError(t, err)
	ids := []uint64{}
	for _, item := range deleted.Items {
		ids = append(ids, item.ID)
	}
	require.ElementsMatch(t, []uint64{b.ID, c.ID}, ids)
	require.Equal(t, int64(2), deleted.Total)
}

func TestAccountGet_RequiresWholeAccountRead(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	a := seedScopedAccount(t, repo.DB(), "detail", key)
	for name, g := range map[string]scope.Grants{
		"none":         {},
		"database":     {Read: []scope.ReadGrant{readGrant(a.ID, scope.FamilyDatabase)}},
		"conditioned":  {Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies, Regions: []string{"us-east-1"}}}},
		"operate":      {Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionOperate)}},
		"otherAccount": {Read: []scope.ReadGrant{readGrant(a.ID+100, allFamilies...)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.Get(grantsCtx(g), a.ID)
			requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
		})
	}
	for _, g := range []scope.Grants{
		{Read: []scope.ReadGrant{readGrant(a.ID, allFamilies...)}},
		{Read: []scope.ReadGrant{{AllAccounts: true, Families: allFamilies}}},
		{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}},
		scope.System(),
	} {
		got, err := svc.Get(grantsCtx(g), a.ID)
		require.NoError(t, err)
		require.False(t, got.Limited)
		require.Equal(t, key.ID, got.CloudKeyID)
		require.Equal(t, []string{"us-east-1", "eu-west-1"}, got.EnabledRegions)
	}
}

func TestAccountWrite_InvisibleIsNotFound_VisibleIsDenied(t *testing.T) {
	svc, repo, recorder, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "target", key)
	seedScopedAccount(t, gdb, "taken", key)
	taken := "taken"

	invisible := grantsCtx(scope.Grants{Read: []scope.ReadGrant{readGrant(a.ID+100, allFamilies...)}})
	_, err := svc.Update(invisible, 7, "", "", a.ID, UpdateRequest{Name: &taken})
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	_, err = svc.Delete(invisible, 7, "", "", a.ID)
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	// A nonexistent account answers exactly like an invisible one.
	_, err = svc.Update(invisible, 7, "", "", a.ID+999, UpdateRequest{Name: &taken})
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)

	// Visible without manage: denied before the name conflict check.
	for _, g := range []scope.Grants{
		{Read: []scope.ReadGrant{readGrant(a.ID, allFamilies...)}},
		{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionOperate)}},
	} {
		_, err = svc.Update(grantsCtx(g), 7, "", "", a.ID, UpdateRequest{Name: &taken})
		requireBizCode(t, err, apperr.CodePermissionDenied)
		_, err = svc.Delete(grantsCtx(g), 7, "", "", a.ID)
		requireBizCode(t, err, apperr.CodePermissionDenied)
	}

	// Create needs manage on all accounts; checked before the name conflict.
	perAccount := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}})
	_, err = svc.Create(perAccount, 7, "", "", CreateRequest{Name: "taken", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}})
	requireBizCode(t, err, apperr.CodePermissionDenied)
	require.Empty(t, recorder.snapshot())

	var row models.CloudAccount
	require.NoError(t, gdb.First(&row, a.ID).Error)
	require.Equal(t, "target", row.Name)

	// manage on the account allows edit.
	renamed := "renamed"
	got, err := svc.Update(perAccount, 7, "", "", a.ID, UpdateRequest{Name: &renamed})
	require.NoError(t, err)
	require.Equal(t, "renamed", got.Name)

	creator := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}})
	created, err := svc.Create(creator, 7, "", "", CreateRequest{Name: "fresh", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}})
	require.NoError(t, err)
	require.Equal(t, key.ID, created.CloudKeyID)
}

func TestRegionOptions_IgnoresRequestCloudKeyForExistingAccount(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	other := dbtest.SeedCloudKey(t, gdb, "other-key")
	a := seedScopedAccount(t, gdb, "regions", key)
	var consumed []uint64
	svc.consumer = keyConsumerFunc(func(_ context.Context, id uint64, purpose string) (*credentials.CloudKey, error) {
		consumed = append(consumed, id)
		return &credentials.CloudKey{Provider: "aws", AuthType: "access_key", AccessKeyID: "id", SecretAccessKey: "secret"}, nil
	})
	var projects []string
	svc.SetRegionCatalogs(map[string]RegionCatalog{"aws": catalogFunc(func(_ context.Context, _ *credentials.CloudKey, project string) ([]RegionOption, error) {
		projects = append(projects, project)
		return []RegionOption{{ID: "us-east-1", Name: "N. Virginia"}}, nil
	})})

	manage := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}})
	got, err := svc.RegionOptions(manage, 7, RegionOptionsQuery{AccountID: a.ID, Provider: "gcp", CloudKeyID: other.ID, ProjectID: "attacker-project"})
	require.NoError(t, err)
	require.Len(t, got.Items, 1)
	require.Equal(t, []uint64{key.ID}, consumed)
	require.Equal(t, []string{""}, projects)

	// Without account_id the caller needs manage on all accounts.
	_, err = svc.RegionOptions(manage, 7, RegionOptionsQuery{Provider: "aws", CloudKeyID: other.ID})
	requireBizCode(t, err, apperr.CodePermissionDenied)
	// Visible without manage → denied; invisible → not-found.
	operate := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionOperate)}})
	_, err = svc.RegionOptions(operate, 7, RegionOptionsQuery{AccountID: a.ID})
	requireBizCode(t, err, apperr.CodePermissionDenied)
	_, err = svc.RegionOptions(context.Background(), 7, RegionOptionsQuery{AccountID: a.ID})
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	require.Equal(t, []uint64{key.ID}, consumed)

	creator := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}})
	_, err = svc.RegionOptions(creator, 7, RegionOptionsQuery{Provider: "aws", CloudKeyID: other.ID})
	require.NoError(t, err)
	require.Equal(t, []uint64{key.ID, other.ID}, consumed)
	_, err = svc.RegionOptions(creator, 7, RegionOptionsQuery{Provider: "aws"})
	requireBizCode(t, err, apperr.CodeValidation)
}

func TestAccountDelete_RemovesPoliciesAtomically(t *testing.T) {
	repo, gdb := setupRepo(t)
	key := dbtest.SeedCloudKey(t, gdb, "delete-key")
	user := dbtest.SeedUser(t, gdb, "policy-holder")
	a := seedScopedAccount(t, gdb, "doomed", key)
	b := seedScopedAccount(t, gdb, "survivor", key)
	instance := &models.AWSInstance{CloudAccountID: a.ID, Region: "us-east-1", InstanceID: "i-doomed"}
	require.NoError(t, gdb.Create(instance).Error)
	readA := seedPolicy(t, gdb, user.ID, &a.ID, "resource_read")
	manageA := seedPolicy(t, gdb, user.ID, &a.ID, "account_action")
	onB := seedPolicy(t, gdb, user.ID, &b.ID, "resource_read")
	all := seedPolicy(t, gdb, user.ID, nil, "resource_read")
	ctx := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}})

	failing := NewService(repo, &fakeAudit{err: errors.New("audit down")}, nil)
	_, err := failing.Delete(ctx, 0, "", "", a.ID)
	require.Error(t, err)
	var alive models.CloudAccount
	require.NoError(t, gdb.First(&alive, a.ID).Error)
	require.NoError(t, gdb.First(&models.AWSInstance{}, instance.ID).Error)
	var policyCount int64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Count(&policyCount).Error)
	require.Equal(t, int64(4), policyCount)

	svc := NewService(repo, audit.NewRecorder(gdb), nil)
	cascaded, err := svc.Delete(ctx, 0, "", "", a.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), cascaded)
	var remaining []uint64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Order("id").Pluck("id", &remaining).Error)
	require.Equal(t, []uint64{onB.ID, all.ID}, remaining)
	require.ErrorIs(t, gdb.First(&models.CloudAccount{}, a.ID).Error, gorm.ErrRecordNotFound)

	var event models.AuditLog
	require.NoError(t, gdb.Where("action = ?", "assets.cloud_account.delete").First(&event).Error)
	var payload struct {
		Name             string   `json:"name"`
		Cascaded         int64    `json:"cascaded_resources_count"`
		DeletedPolicyIDs []uint64 `json:"deleted_policy_ids"`
	}
	require.NoError(t, json.Unmarshal(event.Payload, &payload))
	require.Equal(t, "doomed", payload.Name)
	require.Equal(t, int64(1), payload.Cascaded)
	require.Equal(t, []uint64{readA.ID, manageA.ID}, payload.DeletedPolicyIDs)
}

func TestAccountRecreatedSameName_DoesNotInheritPolicies(t *testing.T) {
	repo, gdb := setupRepo(t)
	key := dbtest.SeedCloudKey(t, gdb, "recreate-key")
	user := dbtest.SeedUser(t, gdb, "recreate-user")
	svc := NewService(repo, audit.NewRecorder(gdb), nil)
	admin := grantsCtx(scope.System())
	req := CreateRequest{Name: "prod", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}}
	first, err := svc.Create(admin, 0, "", "", req)
	require.NoError(t, err)
	seedPolicy(t, gdb, user.ID, &first.ID, "resource_read")
	seedPolicy(t, gdb, user.ID, &first.ID, "account_action")
	_, err = svc.Delete(admin, 0, "", "", first.ID)
	require.NoError(t, err)
	second, err := svc.Create(admin, 0, "", "", req)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)

	g, err := scope.NewResolver(gdb).Resolve(context.Background(), gdb, user.ID)
	require.NoError(t, err)
	require.False(t, g.CanSeeAccount(second.ID))
	require.False(t, g.Can(scope.ActionManage, second.ID))
	list, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Zero(t, list.Total)
	_, err = svc.Get(grantsCtx(g), second.ID)
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
}

// sysCtx carries the unrestricted scope for tests that predate data scope.
func sysCtx() context.Context { return grantsCtx(scope.System()) }
