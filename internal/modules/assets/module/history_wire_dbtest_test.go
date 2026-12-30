//go:build dbtest

package module

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

const historyWireSecret = "history-wire-test-secret-at-least-32-bytes"

// historyWorld builds the history world with registered permissions.
func historyWorld(t *testing.T) *historyworld.World {
	t.Helper()
	w := historyworld.Build(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	return w
}

// historyRouter wires the module on the world with cfg and mounts it behind
// JWT auth and the active-user check, as the composition root does.
func historyRouter(t *testing.T, w *historyworld.World, cfg config.AssetsConfig) (*Module, *gin.Engine) {
	t.Helper()
	m := Wire(context.Background(), Input{DB: w.DB, Config: cfg})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	cache := rbac.NewPermissionCache(w.DB, time.Minute)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(crypto.NewJWTSigner(historyWireSecret)), middleware.RequireActiveUser(cache)), cache)
	return m, router
}

// historyUser creates an enabled user holding codes and, when wholeAccount
// is set, a whole-account read of it; it returns a bearer token.
func historyUser(t *testing.T, w *historyworld.World, name string, wholeAccount *uint64, codes ...string) string {
	t.Helper()
	u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, w.DB.Create(&u).Error)
	role := models.Role{Code: "r-" + name, Name: name}
	require.NoError(t, w.DB.Create(&role).Error)
	require.NoError(t, w.DB.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
	for _, code := range codes {
		var p models.Permission
		require.NoError(t, w.DB.Where("code = ?", code).First(&p).Error)
		require.NoError(t, w.DB.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
	}
	if wholeAccount != nil {
		require.NoError(t, w.DB.Create(&models.AssetAccessPolicy{
			Name: name, UserID: &u.ID, Kind: "resource_read", AccountMode: "one", CloudAccountID: wholeAccount,
			Families: models.StringArray{"database", "firewall", "instance", "network"}, Regions: models.StringArray{},
			TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
		}).Error)
	}
	token, err := crypto.NewJWTSigner(historyWireSecret).Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
	require.NoError(t, err)
	return token
}

func historyGet(t *testing.T, router *gin.Engine, token, path string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(rec, req)
	var env struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	return rec.Code, env.Data
}

func TestWireHistoryConfig(t *testing.T) {
	w := historyWorld(t)
	token := historyUser(t, w, "config", &w.A.ID, permissions.PermAssetsResourceRead)
	timeline := "/instances/" + w.Asset(t, w.A.ID, "web-a-instance-1").Key() + "/changes"

	_, router := historyRouter(t, w, config.AssetsConfig{ChangeRecordsEnabled: true, ChangeRetentionDays: 45})
	for _, path := range []string{"/changes", timeline} {
		status, data := historyGet(t, router, token, path)
		require.Equal(t, http.StatusOK, status, path)
		facts := data["history"].(map[string]any)
		require.EqualValues(t, 45, facts["retention_days"], path)
		require.Equal(t, true, facts["recording_enabled"], path)
		asOf, err := time.Parse(time.RFC3339Nano, data["as_of"].(string))
		require.NoError(t, err)
		require.Equal(t, asOf.Add(-45*24*time.Hour).Format("2006-01-02T15:04:05.000000Z"), facts["retention_horizon"], path)
		require.NotNil(t, facts["schema_installed_on"], path)
	}

	_, router = historyRouter(t, w, config.AssetsConfig{ChangeRecordsEnabled: false})
	for _, path := range []string{"/changes", timeline} {
		status, data := historyGet(t, router, token, path)
		require.Equal(t, http.StatusOK, status, path)
		facts := data["history"].(map[string]any)
		require.Equal(t, false, facts["recording_enabled"], path)
		require.EqualValues(t, 0, facts["retention_days"], path)
		require.Contains(t, facts, "retention_horizon")
		require.Nil(t, facts["retention_horizon"], "retention 0 has no horizon")
	}
}

func TestWireHistoryFailedLookupSuppressesFacts(t *testing.T) {
	w := historyWorld(t)
	asset := w.Asset(t, w.A.ID, "web-a-instance-1")
	unit, err := unitspec.UnitFor(asset.Provider, asset.Table, asset.Region, asset.Zone)
	require.NoError(t, err)
	baseline := w.Since
	w.SeedUnit(t, unit, &baseline, nil, nil)
	token := historyUser(t, w, "facts", &w.A.ID, permissions.PermAssetsResourceRead, permissions.PermAssetsSyncRead)
	denied := historyUser(t, w, "nofacts", &w.A.ID, permissions.PermAssetsSyncRead)
	m, router := historyRouter(t, w, config.AssetsConfig{ChangeRecordsEnabled: true, ChangeRetentionDays: 180})
	timeline := "/instances/" + asset.Key() + "/changes"
	countSync := func(data map[string]any) (withSync, syncRows int) {
		for _, it := range data["items"].([]any) {
			item := it.(map[string]any)
			if item["source"] == "sync" {
				syncRows++
			}
			if item["sync"] != nil {
				withSync++
			}
		}
		return withSync, syncRows
	}

	// Control: through the real cache both facts are present.
	status, data := historyGet(t, router, token, "/changes")
	require.Equal(t, http.StatusOK, status)
	withSync, syncRows := countSync(data)
	require.Positive(t, syncRows)
	require.Equal(t, syncRows, withSync)
	status, data = historyGet(t, router, token, timeline)
	require.Equal(t, http.StatusOK, status)
	cov := data["coverage"].(map[string]any)
	require.Equal(t, true, cov["unit_known"])
	require.NotNil(t, cov["baseline_at"])

	// Replace only the history handler's lookup; the mandatory permission
	// middleware keeps the real cache.
	var failing atomic.Int64
	m.historyHandler.SetPermissionLookup(func(context.Context, uint64) ([]string, error) {
		failing.Add(1)
		return nil, errors.New("permission cache unavailable")
	})
	status, data = historyGet(t, router, token, "/changes")
	require.Equal(t, http.StatusOK, status)
	withSync, syncRows = countSync(data)
	require.Positive(t, syncRows)
	require.Zero(t, withSync, "a failed lookup suppresses sync")
	status, data = historyGet(t, router, token, timeline)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, data, "coverage")
	require.Nil(t, data["coverage"], "a failed lookup suppresses coverage")
	require.NotNil(t, data["earliest_retained_at"])
	require.EqualValues(t, 2, failing.Load(), "one handler lookup per request")

	// The middleware decides from the real cache: a caller without
	// assets:resource:read is refused before the handler's lookup runs.
	status, _ = historyGet(t, router, denied, "/changes")
	require.Equal(t, http.StatusForbidden, status)
	status, _ = historyGet(t, router, denied, timeline)
	require.Equal(t, http.StatusForbidden, status)
	require.EqualValues(t, 2, failing.Load(), "the middleware never calls the handler's lookup")
}
