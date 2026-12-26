//go:build dbtest

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	assetsmodule "github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestSyncRoundsRoutePermissions drives the production-mounted rounds routes:
// both need assets:sync:read and assets:resource:read and return data only
// for accounts the caller reads whole.
func TestSyncRoundsRoutePermissions(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "rounds-route-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "rounds-route-a", "us-east-1")
	version := int16(1)
	planned := models.StringArray{"instance/region/us-east-1/us-east-1"}
	now := time.Now()
	reason := "completed"
	head := models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "global", Location: "global", ScopeRevision: 1,
		ResourceType: "planning", StartedAt: now, FinishedAt: &now, Status: "success", Trigger: "cron", RoundVersion: &version,
		PlannedUnits: &planned, ClosedAt: &now, CloseReason: &reason}
	require.NoError(t, gdb.Create(&head).Error)
	attempt := int64(1)
	require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", Region: "us-east-1",
		ScopeRevision: 1, ResourceType: "instance", StartedAt: now, FinishedAt: &now, Status: "success", ItemsSeen: 2, Trigger: "cron",
		RoundVersion: &version, ParentRunID: &head.ID, Attempt: &attempt}).Error)

	both := userWithCodes(t, gdb, "rounds-both", "assets:sync:read", "assets:resource:read")
	syncOnly := userWithCodes(t, gdb, "rounds-sync-only", "assets:sync:read")
	resourceOnly := userWithCodes(t, gdb, "rounds-resource-only", "assets:resource:read")
	partial := userWithCodes(t, gdb, "rounds-partial", "assets:sync:read", "assets:resource:read")
	ungranted := userWithCodes(t, gdb, "rounds-ungranted", "assets:sync:read", "assets:resource:read")
	accountReader := userWithCodes(t, gdb, "rounds-account-reader", "assets:account:read", "assets:sync:read", "assets:resource:read")
	accountOnly := userWithCodes(t, gdb, "rounds-account-only", "assets:account:read")
	for _, uid := range []uint64{both, syncOnly, resourceOnly, accountReader, accountOnly} {
		require.NoError(t, gdb.Create(&models.AssetAccessPolicy{Name: "whole-" + strconv.FormatUint(uid, 10), UserID: &uid, Kind: "resource_read", AccountMode: "one", CloudAccountID: &a.ID,
			Families: models.StringArray{"database", "firewall", "instance", "network"}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`)}).Error)
	}
	require.NoError(t, gdb.Create(&models.AssetAccessPolicy{Name: "partial", UserID: &partial, Kind: "resource_read", AccountMode: "one", CloudAccountID: &a.ID,
		Families: models.StringArray{"instance"}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`)}).Error)

	m := assetsmodule.Wire(context.Background(), assetsmodule.Input{DB: gdb})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	m.MountRoutes(protected, rbac.NewPermissionCache(gdb, time.Minute))

	type body struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	call := func(uid uint64, path string) (*httptest.ResponseRecorder, body) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env body
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return w, env
	}
	list := "/api/v1/assets/sync-rounds"
	detail := "/api/v1/assets/sync-rounds/" + strconv.FormatUint(head.ID, 10)
	summary := "/api/v1/assets/sync-rounds/summary"

	for _, path := range []string{list, detail, summary} {
		for name, uid := range map[string]uint64{"sync only": syncOnly, "resource only": resourceOnly} {
			w, _ := call(uid, path)
			require.Equal(t, http.StatusForbidden, w.Code, "%s %s: %s", name, path, w.Body.String())
		}
	}

	w, env := call(both, list)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.EqualValues(t, 1, env.Data["total"])
	require.NotEmpty(t, env.Data["as_of"])
	items := env.Data["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	for _, k := range []string{"round_id", "cloud_account_id", "cloud_account_name", "provider", "scope_revision", "current_revision", "trigger",
		"started_at", "finished_at", "planning", "state", "close_reason", "planned", "succeeded", "empty", "failed", "running",
		"interrupted", "pending", "omitted", "coverage"} {
		require.Contains(t, item, k)
	}
	require.Equal(t, "complete", item["state"])
	require.EqualValues(t, 1, item["coverage"])
	require.Equal(t, "rounds-route-a", item["cloud_account_name"])
	require.Contains(t, item["planning"].(map[string]any), "error_code")

	w, env = call(both, detail)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotEmpty(t, env.Data["as_of"])
	units := env.Data["units"].([]any)
	require.Len(t, units, 1)
	unit := units[0].(map[string]any)
	for _, k := range []string{"identity", "region", "zone", "state", "run_id", "started_at", "finished_at", "items_seen", "error_code"} {
		require.Contains(t, unit, k)
	}
	require.Equal(t, "ok", unit["state"])
	require.Equal(t, []any{}, env.Data["unplanned_runs"])

	w, env = call(partial, list)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Zero(t, env.Data["total"])
	require.Equal(t, []any{}, env.Data["items"])
	require.NotEmpty(t, env.Data["as_of"])

	w, env = call(partial, detail)
	require.Equal(t, 40401, env.Code, w.Body.String())

	// Summary: one readable complete account.
	w, env = call(both, summary)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotEmpty(t, env.Data["as_of"])
	require.EqualValues(t, 1, env.Data["accounts"])
	require.EqualValues(t, 1, env.Data["complete"])
	for _, k := range []string{"missing", "legacy", "prior_revision", "failed", "partial", "running"} {
		require.EqualValues(t, 0, env.Data[k], k)
	}
	require.Equal(t, map[string]any{"succeeded": float64(0), "planned": float64(0)}, env.Data["progress"])
	var closedAt time.Time
	require.NoError(t, gdb.Raw(`SELECT closed_at FROM assets_sync_runs WHERE id = ?`, head.ID).Scan(&closedAt).Error)
	for _, k := range []string{"newest_complete_at", "oldest_complete_at"} {
		got, err := time.Parse(time.RFC3339Nano, env.Data[k].(string))
		require.NoError(t, err)
		require.True(t, closedAt.Equal(got), "%s: %v vs %v", k, got, closedAt)
	}

	// Summary with both codes and zero grants.
	w, env = call(ungranted, summary)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	asOf, err := time.Parse(time.RFC3339Nano, env.Data["as_of"].(string))
	require.NoError(t, err)
	require.False(t, asOf.IsZero())
	for _, k := range []string{"accounts", "missing", "legacy", "prior_revision", "failed", "partial", "running", "complete"} {
		require.EqualValues(t, 0, env.Data[k], k)
	}
	require.Equal(t, map[string]any{"succeeded": float64(0), "planned": float64(0)}, env.Data["progress"])
	require.Nil(t, env.Data["newest_complete_at"])
	require.Nil(t, env.Data["oldest_complete_at"])
	require.Contains(t, env.Data, "newest_complete_at")

	// The production wiring feeds the account last_round.
	accountPath := "/api/v1/assets/cloud-accounts/" + strconv.FormatUint(a.ID, 10)
	w, env = call(accountReader, accountPath)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	lastRound := env.Data["last_round"].(map[string]any)
	require.EqualValues(t, head.ID, lastRound["round_id"])
	require.Equal(t, "complete", lastRound["state"])
	require.EqualValues(t, 1, lastRound["coverage"])
	w, env = call(accountOnly, accountPath)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, env.Data, "last_round")
}
