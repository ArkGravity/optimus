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

// TestSyncHealthRoutePermissions drives the production-mounted route: it needs
// assets:sync:read and assets:resource:read, and returns data only for
// accounts the caller reads whole.
func TestSyncHealthRoutePermissions(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "health-route-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "health-route-a", "us-east-1")
	started := time.Now().Add(-time.Hour)
	finished := started.Add(time.Second)
	for _, rt := range []string{"planning", "instance"} {
		require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", Region: "us-east-1",
			ScopeRevision: 1, ResourceType: rt, StartedAt: started, FinishedAt: &finished, Status: "success", ItemsSeen: 1, Trigger: "cron"}).Error)
	}

	both := userWithCodes(t, gdb, "health-both", "assets:sync:read", "assets:resource:read")
	syncOnly := userWithCodes(t, gdb, "health-sync-only", "assets:sync:read")
	resourceOnly := userWithCodes(t, gdb, "health-resource-only", "assets:resource:read")
	neither := userWithCodes(t, gdb, "health-neither")
	partial := userWithCodes(t, gdb, "health-partial", "assets:sync:read", "assets:resource:read")
	for _, uid := range []uint64{both, syncOnly, resourceOnly, neither} {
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
		Data struct {
			Items    []map[string]any `json:"items"`
			Total    int64            `json:"total"`
			Planning []map[string]any `json:"planning"`
		} `json:"data"`
	}
	call := func(uid uint64) (*httptest.ResponseRecorder, body) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/sync-health", nil)
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env body
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		}
		return w, env
	}

	for name, uid := range map[string]uint64{"sync only": syncOnly, "resource only": resourceOnly, "neither": neither} {
		w, _ := call(uid)
		require.Equal(t, http.StatusForbidden, w.Code, "%s: %s", name, w.Body.String())
	}

	w, env := call(both)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.EqualValues(t, 1, env.Data.Total)
	require.Len(t, env.Data.Items, 1)
	item := env.Data.Items[0]
	require.Equal(t, "ok", item["state"])
	require.Equal(t, "health-route-a", item["cloud_account_name"])
	attempt := item["last_attempt"].(map[string]any)
	require.Contains(t, attempt, "run_id")
	require.Contains(t, attempt, "error_code")
	require.Nil(t, attempt["error_code"])
	success := item["last_success"].(map[string]any)
	require.EqualValues(t, 1, success["items_seen"])
	require.Contains(t, success, "items_softdeleted")
	for _, forbidden := range []string{"error", "trigger", "triggered_by_user_id"} {
		require.NotContains(t, item, forbidden)
		require.NotContains(t, attempt, forbidden)
	}
	require.Len(t, env.Data.Planning, 1)
	require.Equal(t, "planned", env.Data.Planning[0]["state"])

	w, env = call(partial)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Zero(t, env.Data.Total)
	require.NotNil(t, env.Data.Items)
	require.Empty(t, env.Data.Items)
	require.NotNil(t, env.Data.Planning)
	require.Empty(t, env.Data.Planning)
}

// TestEmptyResponsesCarryAsOf: a caller with both function codes and zero
// grants gets 200 and a database as_of from every sync read without data.
func TestEmptyResponsesCarryAsOf(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "as-of-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "as-of-a", "us-east-1")
	now := time.Now()
	require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", Region: "us-east-1",
		ScopeRevision: 1, ResourceType: "instance", StartedAt: now, FinishedAt: &now, Status: "success", ItemsSeen: 1, Trigger: "cron"}).Error)
	ungranted := userWithCodes(t, gdb, "as-of-ungranted", "assets:sync:read", "assets:resource:read")

	m := assetsmodule.Wire(context.Background(), assetsmodule.Input{DB: gdb})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	m.MountRoutes(protected, rbac.NewPermissionCache(gdb, time.Minute))

	for _, path := range []string{"/api/v1/assets/sync-runs", "/api/v1/assets/sync-health", "/api/v1/assets/sync-rounds", "/api/v1/assets/sync-rounds/summary"} {
		var before, after time.Time
		require.NoError(t, gdb.Raw(`SELECT clock_timestamp()`).Scan(&before).Error)
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Test-User", strconv.FormatUint(ungranted, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.NoError(t, gdb.Raw(`SELECT clock_timestamp()`).Scan(&after).Error)
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
		var env struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		raw, ok := env.Data["as_of"].(string)
		require.True(t, ok, "%s: as_of missing: %s", path, w.Body.String())
		asOf, err := time.Parse(time.RFC3339Nano, raw)
		require.NoError(t, err)
		require.False(t, asOf.IsZero(), path)
		require.False(t, asOf.Before(before), "%s: as_of %v before %v", path, asOf, before)
		require.False(t, asOf.After(after), "%s: as_of %v after %v", path, asOf, after)
		if items, ok := env.Data["items"]; ok {
			require.Equal(t, []any{}, items, path)
		}
	}
}
