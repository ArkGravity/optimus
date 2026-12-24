//go:build dbtest

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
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
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestAssetAuditVisibilityContract pins the documented exception to the asset
// data scope: an audit reader sees every asset audit event, whatever their own
// asset grants are, and changing those grants does not change the set.
func TestAssetAuditVisibilityContract(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "audit-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "audit-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "audit-b", "us-east-1")
	gone := dbtest.SeedCloudAccount(t, gdb, key.ID, "audit-gone", "us-east-1")
	require.NoError(t, gdb.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", gone.ID).Error)

	rec := audit.NewRecorder(gdb)
	ctx := context.Background()
	var want []float64
	for _, ev := range []audit.Event{
		{Action: "cloud_account.create", TargetType: "cloud_account", TargetID: strconv.FormatUint(a.ID, 10)},
		{Action: "cloud_account.update", TargetType: "cloud_account", TargetID: strconv.FormatUint(b.ID, 10)},
		{Action: "cloud_account.sync", TargetType: "cloud_account", TargetID: strconv.FormatUint(b.ID, 10)},
		{Action: "cloud_account.delete", TargetType: "cloud_account", TargetID: strconv.FormatUint(gone.ID, 10)},
	} {
		require.NoError(t, rec.Record(ctx, ev))
	}
	var ids []uint64
	require.NoError(t, gdb.Model(&models.AuditLog{}).Order("id").Pluck("id", &ids).Error)
	for _, id := range ids {
		want = append(want, float64(id))
	}
	require.Len(t, want, 4)

	noScope := userWithCodes(t, gdb, "auditor-none", "system:audit:read")
	narrow := userWithCodes(t, gdb, "auditor-narrow", "system:audit:read", "assets:resource:read", "assets:account:read")
	require.NoError(t, gdb.Create(&models.AssetAccessPolicy{Name: "narrow", UserID: &narrow, Kind: "resource_read", AccountMode: "one", CloudAccountID: &a.ID,
		Families: models.StringArray{"instance"}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`)}).Error)

	cache := rbac.NewPermissionCache(gdb, time.Minute)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	mountAuditRoutes(protected, audit.NewHandler(audit.NewService(audit.NewRepo(gdb))), cache)
	events := func(uid uint64) []float64 {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/audit-logs?page_size=100", nil)
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var env struct {
			Data struct {
				Items []map[string]any `json:"items"`
				Total int64            `json:"total"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		require.EqualValues(t, len(env.Data.Items), env.Data.Total)
		var got []float64
		for _, it := range env.Data.Items {
			got = append(got, it["id"].(float64))
		}
		sort.Float64s(got)
		return got
	}

	require.Equal(t, want, events(noScope))
	require.Equal(t, want, events(narrow))
	// Widening or removing the reader's asset grants leaves the set unchanged.
	manage := "manage"
	require.NoError(t, gdb.Create(&models.AssetAccessPolicy{Name: "manage-all", UserID: &noScope, Kind: "account_action", AccountMode: "all", Action: &manage,
		Families: models.StringArray{}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`)}).Error)
	require.NoError(t, gdb.Where("user_id = ?", narrow).Delete(&models.AssetAccessPolicy{}).Error)
	require.Equal(t, want, events(noScope))
	require.Equal(t, want, events(narrow))
}
