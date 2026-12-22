//go:build dbtest

package credentials_test

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

func TestModule_New_BuildsAllServices(t *testing.T) {
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer td()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := vault.NewCipher(key)
	require.NoError(t, err)
	m := credentials.New(gdb, cipher, audit.NewRecorder(gdb))
	require.NotNil(t, m.SSH)
	require.NotNil(t, m.Kubeconfig)
	require.NotNil(t, m.CloudKey)
	require.NotNil(t, m.Consumer)
}

func TestModule_MountRoutes_RegistersExactCredentialMethodsAndPaths(t *testing.T) {
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	defer td()
	_, err := permissions.Register(t.Context(), gdb, permissions.All)
	require.NoError(t, err)

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, _ := vault.NewCipher(key)
	mod := credentials.New(gdb, cipher, audit.NewRecorder(gdb))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, uint64(0)); c.Next() })
	cache := rbac.NewPermissionCache(gdb, time.Minute)
	protected := r.Group("/api/v1")
	mod.MountRoutes(protected, cache)

	// Hit every read endpoint with no permissions → expect 403 (gates exist).
	// With actor 0 (no real user), the cache load returns empty, so each
	// RequirePermission gate denies. We only care that the route is REGISTERED
	// (i.e. not 404) for each of the 9 endpoints.
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/credentials/ssh-keys"},
		{"POST", "/api/v1/credentials/ssh-keys"},
		{"GET", "/api/v1/credentials/ssh-keys/1"},
		{"PUT", "/api/v1/credentials/ssh-keys/1"},
		{"DELETE", "/api/v1/credentials/ssh-keys/1"},
		{"GET", "/api/v1/credentials/kubeconfigs"},
		{"POST", "/api/v1/credentials/kubeconfigs"},
		{"GET", "/api/v1/credentials/kubeconfigs/1"},
		{"PUT", "/api/v1/credentials/kubeconfigs/1"},
		{"DELETE", "/api/v1/credentials/kubeconfigs/1"},
		{"GET", "/api/v1/credentials/cloud-keys"},
		{"POST", "/api/v1/credentials/cloud-keys"},
		{"GET", "/api/v1/credentials/cloud-keys/1"},
		{"PUT", "/api/v1/credentials/cloud-keys/1"},
		{"DELETE", "/api/v1/credentials/cloud-keys/1"},
	}
	for _, r2 := range routes {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(r2.method, r2.path, nil)
		r.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "%s %s not registered", r2.method, r2.path)
	}
}

func TestRoutes_GitRepoPermissionMatrix(t *testing.T) {
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(t.Context(), gdb, permissions.All)
	require.NoError(t, err)
	cipher, err := vault.NewCipher(make([]byte, vault.KeyLen))
	require.NoError(t, err)
	mod := credentials.New(gdb, cipher, audit.NewRecorder(gdb))
	require.NotNil(t, mod.GitRepo)

	newUser := func(name string, codes ...string) uint64 {
		role := &models.Role{Code: name, Name: name}
		require.NoError(t, gdb.Create(role).Error)
		for _, code := range codes {
			var p models.Permission
			require.NoError(t, gdb.Where("code = ?", code).First(&p).Error)
			require.NoError(t, gdb.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
		}
		u := &models.User{Username: name, Email: name + "@example.test", PasswordHash: "x"}
		require.NoError(t, gdb.Create(u).Error)
		require.NoError(t, gdb.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
		return u.ID
	}
	users := map[string]uint64{
		"credentials:git_repo:read":   newUser("git-read", "credentials:git_repo:read"),
		"credentials:git_repo:write":  newUser("git-write", "credentials:git_repo:write"),
		"credentials:git_repo:delete": newUser("git-delete", "credentials:git_repo:delete"),
	}
	repo := &models.CredentialGitRepo{Name: "r", URL: "https://example.test/r.git", AuthType: "none"}
	require.NoError(t, gdb.Create(repo).Error)
	rid := strconv.FormatUint(repo.ID, 10)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
		c.Next()
	})
	mod.MountRoutes(r.Group("/api/v1"), rbac.NewPermissionCache(gdb, time.Minute))
	call := func(uid uint64, method, path string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		r.ServeHTTP(w, req)
		var env map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), "%s %s: %s", method, path, w.Body.String())
		require.NotEqual(t, http.StatusNotFound, w.Code, "%s %s must be registered", method, path)
		if code, ok := env["code"].(float64); ok && code == 40302 {
			return http.StatusForbidden
		}
		return w.Code
	}
	base := "/api/v1/credentials/git-repos"
	routes := []struct{ method, path, perm string }{
		{"GET", base, "credentials:git_repo:read"},
		{"GET", base + "/" + rid, "credentials:git_repo:read"},
		{"GET", base + "/" + rid + "/branches", "credentials:git_repo:read"},
		{"POST", base, "credentials:git_repo:write"},
		{"PUT", base + "/" + rid, "credentials:git_repo:write"},
		{"POST", base + "/probe", "credentials:git_repo:write"},
		{"POST", base + "/" + rid + "/test", "credentials:git_repo:write"},
		{"POST", base + "/" + rid + "/retrust", "credentials:git_repo:write"},
		{"DELETE", base + "/" + rid, "credentials:git_repo:delete"},
	}
	for _, rt := range routes {
		for perm, uid := range users {
			got := call(uid, rt.method, rt.path)
			if perm == rt.perm {
				require.NotEqual(t, http.StatusForbidden, got, "%s %s with %s", rt.method, rt.path, perm)
			} else {
				require.Equal(t, http.StatusForbidden, got, "%s %s with %s", rt.method, rt.path, perm)
			}
		}
	}
}
