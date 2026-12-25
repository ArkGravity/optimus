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

// TestSearchRoutePermissions: the search route needs assets:resource:read
// only (no assets:sync:read) plus a matching data scope.
func TestSearchRoutePermissions(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "search-route-key")
	a := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-route-a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, gdb, key.ID, "search-route-b", "us-east-1")
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: a.ID, Region: "us-east-1", InstanceID: "i-route", Name: "route-web", LastSeenAt: time.Now().UTC()}).Error)
	// Out-of-scope rows that a scope-blind handler would return: an instance
	// in another account and a VPC in the granted account's unscoped family.
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: b.ID, Region: "us-east-1", InstanceID: "i-route-b", Name: "route-other", LastSeenAt: time.Now().UTC()}).Error)
	require.NoError(t, gdb.Create(&models.AWSVPC{CloudAccountID: a.ID, Region: "us-east-1", VPCID: "vpc-route", Name: "route-vpc", LastSeenAt: time.Now().UTC()}).Error)

	reader := userWithCodes(t, gdb, "search-reader", "assets:resource:read")
	syncOnly := userWithCodes(t, gdb, "search-sync-only", "assets:sync:read", "assets:account:read")
	for _, uid := range []uint64{reader, syncOnly} {
		require.NoError(t, gdb.Create(&models.AssetAccessPolicy{Name: "read-" + strconv.FormatUint(uid, 10), UserID: &uid, Kind: "resource_read", AccountMode: "one", CloudAccountID: &a.ID,
			Families: models.StringArray{"instance"}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`)}).Error)
	}

	m := assetsmodule.Wire(context.Background(), assetsmodule.Input{DB: gdb})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	m.MountRoutes(protected, rbac.NewPermissionCache(gdb, time.Minute))

	call := func(uid uint64, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := call(reader, "/api/v1/assets/search?family=instance&q=route")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env struct {
		Data struct {
			Items []map[string]any `json:"items"`
			Total int64            `json:"total"`
			Match string           `json:"match"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.EqualValues(t, 1, env.Data.Total, "the other account's instance is hidden")
	require.Len(t, env.Data.Items, 1)
	require.Equal(t, "text", env.Data.Match)
	require.Equal(t, "route-web", env.Data.Items[0]["name"])

	// A family outside the reader's scope is an empty page, not an error.
	w = call(reader, "/api/v1/assets/search?family=vpc&q=route")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	env.Data.Items, env.Data.Total = nil, -1
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Zero(t, env.Data.Total, "the VPC exists but its family is outside the scope")
	require.Empty(t, env.Data.Items)

	w = call(syncOnly, "/api/v1/assets/search?family=instance&q=route")
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}
