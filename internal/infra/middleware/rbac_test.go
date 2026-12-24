//go:build dbtest

package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

func setupRBACSeed(t *testing.T, gdb *gorm.DB) (adminUID, viewerUID uint64) {
	t.Helper()
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	admin := models.Role{Code: "admin", Name: "role.admin", IsBuiltin: true}
	viewer := models.Role{Code: "viewer", Name: "role.viewer", IsBuiltin: true}
	gdb.Create(&admin)
	gdb.Create(&viewer)
	var perms []models.Permission
	gdb.Find(&perms)
	for _, p := range perms {
		gdb.Create(&models.RolePermission{RoleID: admin.ID, PermissionID: p.ID})
		if strings.HasSuffix(p.Code, ":read") {
			gdb.Create(&models.RolePermission{RoleID: viewer.ID, PermissionID: p.ID})
		}
	}
	a := &models.User{Username: "adminx", Email: "a@x", PasswordHash: "x", Status: "enabled"}
	gdb.Create(a)
	gdb.Create(&models.UserRole{UserID: a.ID, RoleID: admin.ID})

	v := &models.User{Username: "viewerx", Email: "v@x", PasswordHash: "x", Status: "enabled"}
	gdb.Create(v)
	gdb.Create(&models.UserRole{UserID: v.ID, RoleID: viewer.ID})
	return a.ID, v.ID
}

func TestRBAC_AllowsUserWithPermission(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer teardown()
	adminUID, _ := setupRBACSeed(t, gdb)

	cache := rbac.NewPermissionCache(gdb, 0)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, adminUID); c.Next() })
	r.GET("/u", middleware.RequirePermission(cache, "system:user:write"), func(c *gin.Context) { c.Status(200) })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u", nil))
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestRBAC_RejectsUserWithoutPermission(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer teardown()
	_, viewerUID := setupRBACSeed(t, gdb)

	cache := rbac.NewPermissionCache(gdb, 0)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, viewerUID); c.Next() })
	r.GET("/u", middleware.RequirePermission(cache, "system:user:write"), func(c *gin.Context) { c.Status(200) })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u", nil))
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestRBAC_RejectsAnonymous(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer teardown()
	cache := rbac.NewPermissionCache(gdb, 0)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/u", middleware.RequirePermission(cache, "system:user:write"), func(c *gin.Context) { c.Status(200) })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRequireActiveUser_RejectsDisabled(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer teardown()
	adminUID, viewerUID := setupRBACSeed(t, gdb)
	require.NoError(t, gdb.Model(&models.User{}).Where("id = ?", viewerUID).Update("status", "disabled").Error)

	cache := rbac.NewPermissionCache(gdb, 0)
	gin.SetMode(gin.TestMode)
	for uid, want := range map[uint64]int{adminUID: http.StatusOK, viewerUID: http.StatusUnauthorized} {
		uid := uid
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, uid); c.Next() })
		r.GET("/u", middleware.RequireActiveUser(cache), func(c *gin.Context) { c.Status(200) })
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u", nil))
		require.Equal(t, want, rec.Code)
		if want != http.StatusOK {
			require.Contains(t, rec.Body.String(), `"code":40105`)
		}
	}
}

// TestRequireActiveUser_RejectsDeletedUserWithLiveToken: a soft-deleted user
// whose access token is still valid is refused with 40105 on a protected
// route (JWT authentication, then the active-user check), and the handler
// never runs.
func TestRequireActiveUser_RejectsDeletedUserWithLiveToken(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer teardown()
	adminUID, viewerUID := setupRBACSeed(t, gdb)
	signer := crypto.NewJWTSigner("deleted-user-test-secret-at-least-32-bytes")
	cache := rbac.NewPermissionCache(gdb, time.Minute)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	calls := 0
	protected := r.Group("/api/v1", middleware.JWTAuth(signer), middleware.RequireActiveUser(cache))
	protected.GET("/u", func(c *gin.Context) { calls++; c.Status(http.StatusOK) })
	call := func(uid uint64) *httptest.ResponseRecorder {
		token, err := signer.Sign(crypto.JWTClaims{UserID: uid}, time.Hour)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/u", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Warm the cache while the user is live, then soft-delete the user the
	// way user deletion does (the cache is invalidated by that service).
	require.Equal(t, http.StatusOK, call(viewerUID).Code)
	require.NoError(t, gdb.Delete(&models.User{}, viewerUID).Error)
	cache.InvalidateUser(viewerUID)
	calls = 0

	rec := call(viewerUID)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), `"code":40105`)
	require.Zero(t, calls)
	require.Equal(t, http.StatusOK, call(adminUID).Code)
}
