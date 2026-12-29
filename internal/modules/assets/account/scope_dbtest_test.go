//go:build dbtest

package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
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
	e := seedScopedAccount(t, gdb, "manage-e", key)
	f := seedScopedAccount(t, gdb, "partial-manage-f", key)
	require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 3, Region: "us-east-1", ResourceType: "instance", Status: "success", Trigger: "manual", StartedAt: time.Now()}).Error)

	g := scope.Grants{
		Read:    []scope.ReadGrant{readGrant(a.ID, scope.FamilyDatabase), readGrant(c.ID, allFamilies...), readGrant(f.ID, scope.FamilyInstance)},
		Actions: []scope.ActionGrant{actionGrant(b.ID, scope.ActionOperate), actionGrant(e.ID, scope.ActionManage), actionGrant(f.ID, scope.ActionManage)},
	}
	got, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Equal(t, int64(5), got.Total)
	require.Len(t, got.Items, 5)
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
	require.False(t, limited.Enabled)
	require.True(t, limited.CreatedAt.IsZero())
	require.True(t, limited.UpdatedAt.IsZero())
	require.Nil(t, limited.LastRound)
	// A limited row never serialises last_round, even if one were set.
	withRound := limited
	withRound.LastRound = &LastRound{RoundID: 1, State: "complete"}
	rawRound, err := json.Marshal(withRound)
	require.NoError(t, err)
	require.NotContains(t, string(rawRound), "last_round")
	full := Summary{ID: 1, LastRound: &LastRound{RoundID: 1}}
	full.limit()
	require.Nil(t, full.LastRound, "limit clears last_round")
	raw, err := json.Marshal(limited)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"limited-a","provider":"aws","limited":true,"can_sync":false,"can_manage":false}`, a.ID), string(raw))
	// The list envelope uses the same shape.
	rawList, err := json.Marshal(got)
	require.NoError(t, err)
	var decoded struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rawList, &decoded))
	for _, item := range decoded.Items {
		if uint64(item["id"].(float64)) == a.ID || uint64(item["id"].(float64)) == b.ID {
			keys := make([]string, 0, len(item))
			for k := range item {
				keys = append(keys, k)
			}
			require.ElementsMatch(t, []string{"id", "name", "provider", "limited", "can_sync", "can_manage"}, keys)
		}
	}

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
	require.True(t, whole.Enabled)
	rawWhole, err := json.Marshal(whole)
	require.NoError(t, err)
	require.Contains(t, string(rawWhole), `"enabled":true`)
	require.Contains(t, string(rawWhole), `"cloudkey_id"`)
	// Only the full summary carries can_view_sync_history, true only for a
	// whole-account read grant; manage and partial read never imply it.
	require.True(t, whole.CanViewSyncHistory)
	require.Contains(t, string(rawWhole), `"can_view_sync_history":true`)
	for _, id := range []uint64{e.ID, f.ID} {
		row := byID[id]
		require.False(t, row.Limited, row.Name)
		require.True(t, row.CanManage, row.Name)
		require.False(t, row.CanViewSyncHistory, row.Name)
		rawRow, err := json.Marshal(row)
		require.NoError(t, err)
		require.Contains(t, string(rawRow), `"can_view_sync_history":false`, row.Name)
	}
	require.False(t, limited.CanViewSyncHistory)

	// The enabled filter matches only rows whose enabled flag is readable;
	// list and total agree. a and b are enabled but limited.
	enabled := true
	filtered, err := svc.List(grantsCtx(g), ListQuery{Enabled: &enabled, Page: 1, Size: 20})
	require.NoError(t, err)
	require.Equal(t, int64(3), filtered.Total)
	require.Len(t, filtered.Items, 3)
	filteredIDs := []uint64{}
	for _, item := range filtered.Items {
		filteredIDs = append(filteredIDs, item.ID)
	}
	require.ElementsMatch(t, []uint64{c.ID, e.ID, f.ID}, filteredIDs)
	disabled := false
	filtered, err = svc.List(grantsCtx(g), ListQuery{Enabled: &disabled, Page: 1, Size: 20})
	require.NoError(t, err)
	require.Zero(t, filtered.Total)
	require.Empty(t, filtered.Items)
	// manage also reads enabled.
	manageB := scope.Grants{Actions: []scope.ActionGrant{actionGrant(b.ID, scope.ActionManage)}}
	filtered, err = svc.List(grantsCtx(manageB), ListQuery{Enabled: &enabled, Page: 1, Size: 20})
	require.NoError(t, err)
	require.Equal(t, int64(1), filtered.Total)
	require.Equal(t, b.ID, filtered.Items[0].ID)

	// Absent grants deny everything.
	none, err := svc.List(context.Background(), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Zero(t, none.Total)
	require.Empty(t, none.Items)

	// Deleted accounts never return, whatever the grant.
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, c.ID).Error)
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, a.ID).Error)
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, e.ID).Error)
	require.NoError(t, gdb.Delete(&models.CloudAccount{}, f.ID).Error)
	deleted, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Len(t, deleted.Items, 1)
	require.Equal(t, b.ID, deleted.Items[0].ID)
	require.Equal(t, int64(1), deleted.Total)
}

func TestAccountList_DeletedAccountAbsentEvenWithIncludeDeleted(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	user := dbtest.SeedUser(t, gdb, "whole-reader")
	a := seedScopedAccount(t, gdb, "deleted-later", key)
	seedPolicy(t, gdb, user.ID, &a.ID, "resource_read")
	seedPolicy(t, gdb, user.ID, nil, "resource_read")
	_, err := svc.Delete(sysCtx(), 7, "", "", a.ID)
	require.NoError(t, err)
	g, err := scope.NewResolver(gdb).Resolve(context.Background(), gdb, user.ID)
	require.NoError(t, err)
	require.True(t, g.WholeAccountRead(a.ID), "the all-accounts policy still reads every account")
	router := gin.New()
	router.GET("/accounts", withGrants(user.ID, g), NewHandler(svc).List)
	for _, path := range []string{"/accounts", "/accounts?include_deleted=true"} {
		rec := serve(router, http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Data ListResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Zero(t, body.Data.Total, path)
		require.Empty(t, body.Data.Items, path)
	}
}

func withGrants(userID uint64, g scope.Grants) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.CtxKeyUserID, userID)
		c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), g))
		c.Next()
	}
}

func staticPermissions(codes ...string) PermissionLookup {
	return func(context.Context, uint64) ([]string, error) { return codes, nil }
}

func TestAccountWriteResponses_TrimmedWithoutAccountRead(t *testing.T) {
	svc, _, _, key := setupSvc(t)
	creator := scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}}
	for _, tc := range []struct {
		name   string
		lookup PermissionLookup
		full   bool
	}{
		{"withoutRead", staticPermissions("assets:account:write"), false},
		{"lookupFails", func(context.Context, uint64) ([]string, error) { return nil, errors.New("cache down") }, false},
		{"unwired", nil, false},
		{"withRead", staticPermissions("assets:account:write", "assets:account:read"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewHandler(svc)
			if tc.lookup != nil {
				handler.SetPermissionLookup(tc.lookup)
			}
			router := gin.New()
			router.POST("/accounts", withGrants(7, creator), handler.Create)
			router.PUT("/accounts/:id", withGrants(7, creator), handler.Update)
			check := func(rec *httptest.ResponseRecorder, id uint64) uint64 {
				t.Helper()
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var body struct {
					Data map[string]any `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				got := uint64(body.Data["id"].(float64))
				if id != 0 {
					require.Equal(t, id, got)
				}
				if tc.full {
					require.Contains(t, body.Data, "cloudkey_id")
					require.Contains(t, body.Data, "enabled_regions")
				} else {
					require.Equal(t, map[string]any{"id": float64(got)}, body.Data)
				}
				return got
			}
			id := check(serve(router, http.MethodPost, "/accounts", CreateRequest{Name: "resp-" + tc.name, Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}}), 0)
			path := "/accounts/" + strconv.FormatUint(id, 10)
			check(serve(router, http.MethodPut, path, UpdateRequest{}), id)
			name := "renamed-" + tc.name
			check(serve(router, http.MethodPut, path, UpdateRequest{Name: &name}), id)
		})
	}
}

func TestAccountUpdate_ImmutableFieldsGiveNoOracle(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	a := seedScopedAccount(t, repo.DB(), "oracle", key)
	ctx := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}})
	sameKey, otherKey := key.ID, key.ID+1
	sameProvider, otherProvider := "aws", "gcp"
	sameProject, otherProject := "", "x"
	for _, req := range []UpdateRequest{
		{CloudKeyID: &sameKey}, {CloudKeyID: &otherKey},
		{Provider: &sameProvider}, {Provider: &otherProvider},
		{ProjectID: &sameProject}, {ProjectID: &otherProject},
	} {
		_, err := svc.Update(ctx, 7, "", "", a.ID, req)
		requireBizCode(t, err, errs.CodeAssetsConfig)
	}
}

func TestAccountDelete_ResponseHasNoCounts(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "delete-response", key)
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: a.ID, Region: "us-east-1", InstanceID: "i-counted"}).Error)
	handler := NewHandler(svc)
	handler.SetPermissionLookup(staticPermissions("assets:account:delete"))
	router := gin.New()
	router.DELETE("/accounts/:id", withGrants(7, scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}}), handler.Delete)
	rec := serve(router, http.MethodDelete, "/accounts/"+strconv.FormatUint(a.ID, 10), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, map[string]any{"id": float64(a.ID)}, body.Data)
	var event models.AuditLog
	require.NoError(t, gdb.Where("action = ? AND target_id = ?", "assets.cloud_account.delete", strconv.FormatUint(a.ID, 10)).First(&event).Error)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(event.Payload, &payload))
	require.EqualValues(t, 1, payload["cascaded_resources_count"])
}

func TestAccountDetail_FlagsMatchList(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "flags-a", key)
	b := seedScopedAccount(t, gdb, "flags-b", key)
	for _, g := range []scope.Grants{
		{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage), actionGrant(b.ID, scope.ActionManage)}},
		{Read: []scope.ReadGrant{readGrant(a.ID, allFamilies...), readGrant(b.ID, allFamilies...)}, Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionOperate)}},
		scope.System(),
	} {
		list, err := svc.List(grantsCtx(g), ListQuery{Page: 1, Size: 20})
		require.NoError(t, err)
		require.Len(t, list.Items, 2)
		for _, item := range list.Items {
			detail, err := svc.Get(grantsCtx(g), item.ID)
			require.NoError(t, err)
			require.Equal(t, item.CanSync, detail.CanSync)
			require.Equal(t, item.CanManage, detail.CanManage)
		}
	}
	renamed := "flags-renamed"
	manage := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionManage)}})
	updated, err := svc.Update(manage, 7, "", "", a.ID, UpdateRequest{Name: &renamed})
	require.NoError(t, err)
	require.True(t, updated.CanSync)
	require.True(t, updated.CanManage)
	created, err := svc.Create(grantsCtx(scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}}), 7, "", "", CreateRequest{Name: "flags-c", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}})
	require.NoError(t, err)
	require.True(t, created.CanSync)
	require.True(t, created.CanManage)
}

func TestAccountName_ConflictIsGeneric(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	seedScopedAccount(t, gdb, "hidden-name", key)
	other := seedScopedAccount(t, gdb, "mine", key)
	creator := grantsCtx(scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}})
	_, err := svc.Create(creator, 7, "", "", CreateRequest{Name: "hidden-name", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}})
	requireNameUnavailable(t, err)
	hidden := "hidden-name"
	_, err = svc.Update(creator, 7, "", "", other.ID, UpdateRequest{Name: &hidden})
	requireNameUnavailable(t, err)
	// The database unique-violation branch uses the same message.
	requireNameUnavailable(t, repo.Create(context.Background(), &models.CloudAccount{Name: "hidden-name", Provider: "aws", CloudKeyID: key.ID, Enabled: true, EnabledRegions: models.StringArray{"us-east-1"}}))
}

func requireNameUnavailable(t *testing.T, err error) {
	t.Helper()
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNameConflict)
	be, _ := apperr.AsBiz(err)
	require.Equal(t, "cloud account name unavailable", be.Message)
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

	// The real recorder fails inside the transaction: a trigger rejects the
	// delete event, so account, resources, policies and audit all roll back.
	svc := NewService(repo, audit.NewRecorder(gdb), nil)
	require.NoError(t, gdb.Exec(`CREATE FUNCTION fail_account_delete_audit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'audit down'; END $$`).Error)
	require.NoError(t, gdb.Exec(`CREATE TRIGGER fail_account_delete_audit BEFORE INSERT ON audit_logs
FOR EACH ROW WHEN (NEW.action = 'assets.cloud_account.delete') EXECUTE FUNCTION fail_account_delete_audit()`).Error)
	_, err := svc.Delete(ctx, 0, "", "", a.ID)
	require.ErrorContains(t, err, "audit down")
	var alive models.CloudAccount
	require.NoError(t, gdb.First(&alive, a.ID).Error)
	require.NoError(t, gdb.First(&models.AWSInstance{}, instance.ID).Error)
	var policyCount, auditCount int64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Count(&policyCount).Error)
	require.Equal(t, int64(4), policyCount)
	require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ?", "assets.cloud_account.delete").Count(&auditCount).Error)
	require.Zero(t, auditCount)
	require.NoError(t, gdb.Exec(`DROP TRIGGER fail_account_delete_audit ON audit_logs`).Error)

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

// TestRepoList_LimitedRowsSkipSyncRunLookup pins that sync activity is read
// only for rows the caller may see in detail, before any later limit().
func TestRepoList_LimitedRowsSkipSyncRunLookup(t *testing.T) {
	_, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	limited := seedScopedAccount(t, gdb, "limited-sync", key)
	whole := seedScopedAccount(t, gdb, "whole-sync", key)
	for _, id := range []uint64{limited.ID, whole.ID} {
		require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: id, Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 3, Region: "us-east-1", ResourceType: "instance", Status: "success", Trigger: "manual", StartedAt: time.Now()}).Error)
	}
	g := scope.Grants{Read: []scope.ReadGrant{readGrant(limited.ID, scope.FamilyDatabase), readGrant(whole.ID, allFamilies...)}}
	items, _, err := repo.List(context.Background(), ListQuery{Page: 1, Size: 20}, g)
	require.NoError(t, err)
	byID := map[uint64]Summary{}
	for _, it := range items {
		byID[it.ID] = it
	}
	require.Nil(t, byID[limited.ID].LastSyncAt)
	require.Empty(t, byID[limited.ID].LastSyncStatus)
	require.NotNil(t, byID[whole.ID].LastSyncAt)
	require.Equal(t, "success", byID[whole.ID].LastSyncStatus)
}

// TestGetForSync_OperateOnlyReadsNoSyncHistory pins that the manual-sync lookup
// returns Enabled without querying assets_sync_runs or the key name.
func TestGetForSync_OperateOnlyReadsNoSyncHistory(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "operate-only", key)
	var touched []string
	name := "t7_count_" + t.Name()
	require.NoError(t, gdb.Callback().Query().After("gorm:query").Register(name, func(d *gorm.DB) {
		touched = append(touched, d.Statement.SQL.String())
	}))
	t.Cleanup(func() { _ = gdb.Callback().Query().Remove(name) })

	g := scope.Grants{Actions: []scope.ActionGrant{actionGrant(a.ID, scope.ActionOperate)}}
	detail, err := svc.GetForSync(grantsCtx(g), a.ID)
	require.NoError(t, err)
	require.True(t, detail.Enabled)
	require.NotEmpty(t, touched)
	for _, q := range touched {
		require.NotContains(t, q, "assets_sync_runs")
		require.NotContains(t, q, "credential_cloud_keys")
	}
}
