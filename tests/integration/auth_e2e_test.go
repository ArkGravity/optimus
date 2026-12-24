//go:build dbtest

package integration_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/models"
)

func TestE2E_LoginRefreshReplayLogout(t *testing.T) {
	r, _ := setupServer(t)

	// 1) Login
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		mustJSONBody(t, map[string]string{"username": "admin", "password": "S3cret-Pass!"}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := bodyMap(t, rec)
	data := body["data"].(map[string]any)
	access1 := data["access_token"].(string)
	refresh1 := data["refresh_token"].(string)
	require.NotEmpty(t, access1)
	require.NotEmpty(t, refresh1)

	// 2) Hit /me with access1
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+access1)
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"username":"admin"`)

	// 3) Refresh
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		mustJSONBody(t, map[string]string{"refresh_token": refresh1}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	data2 := bodyMap(t, rec)["data"].(map[string]any)
	access2 := data2["access_token"].(string)
	refresh2 := data2["refresh_token"].(string)
	require.NotEqual(t, access1, access2)
	require.NotEqual(t, refresh1, refresh2)

	// 4) Replay refresh1 — must 401 with refresh_replay code
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		mustJSONBody(t, map[string]string{"refresh_token": refresh1}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.True(t, strings.Contains(rec.Body.String(), "refresh_replay") || strings.Contains(rec.Body.String(), "40104"))

	// 5) After replay, refresh2 should also be revoked
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		mustJSONBody(t, map[string]string{"refresh_token": refresh2}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.NotEqual(t, http.StatusOK, rec.Code)
}

func TestE2E_MeMenusFiltersByPermission(t *testing.T) {
	r, gdb := setupServer(t)

	hash, _ := crypto.HashPassword("viewer-pw-1", 4)
	v := &models.User{Username: "viewer1", Email: "v@x", PasswordHash: hash, Status: "enabled"}
	require.NoError(t, gdb.Create(v).Error)
	var viewer models.Role
	require.NoError(t, gdb.Where("code = ?", "viewer").First(&viewer).Error)
	require.NoError(t, gdb.Create(&models.UserRole{UserID: v.ID, RoleID: viewer.ID}).Error)

	access := login(t, r, "viewer1", "viewer-pw-1")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me/menus", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "assets.inventory")
	require.NotContains(t, rec.Body.String(), "system.users")
	require.Contains(t, rec.Body.String(), "dashboard")
}

func refreshCall(t *testing.T, r http.Handler, refresh string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		mustJSONBody(t, map[string]string{"refresh_token": refresh}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

func loginPair(t *testing.T, r http.Handler, username, password string) (string, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		mustJSONBody(t, map[string]string{"username": username, "password": password}))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equalf(t, http.StatusOK, rec.Code, "login %s failed: %s", username, rec.Body.String())
	data := bodyMap(t, rec)["data"].(map[string]any)
	return data["access_token"].(string), data["refresh_token"].(string)
}

// A refresh token issued before the account was disabled must not mint new
// tokens: disabling through the API revokes it, and a status flipped directly
// in the database is still refused by the refresh status check.
func TestE2E_RefreshRefusedForDisabledUser(t *testing.T) {
	r, gdb := setupServer(t)

	hash, _ := crypto.HashPassword("viewer-pw-1", 4)
	for _, name := range []string{"viewer1", "viewer2"} {
		u := &models.User{Username: name, Email: name + "@x", PasswordHash: hash, Status: "enabled"}
		require.NoError(t, gdb.Create(u).Error)
	}
	_, refresh1 := loginPair(t, r, "viewer1", "viewer-pw-1")
	_, refresh2 := loginPair(t, r, "viewer2", "viewer-pw-1")
	adminAccess := login(t, r, "admin", "S3cret-Pass!")

	var v1 models.User
	require.NoError(t, gdb.Where("username = ?", "viewer1").First(&v1).Error)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/users/"+strconv.FormatUint(v1.ID, 10)+"/status",
		mustJSONBody(t, map[string]string{"status": "disabled"}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminAccess)
	r.ServeHTTP(rec, req)
	require.Equalf(t, http.StatusOK, rec.Code, "disable failed: %s", rec.Body.String())

	rec = refreshCall(t, r, refresh1)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "40105")
	require.NotContains(t, rec.Body.String(), "access_token")

	// Disabled outside the user service (no token revocation).
	require.NoError(t, gdb.Model(&models.User{}).Where("username = ?", "viewer2").Update("status", "disabled").Error)
	rec = refreshCall(t, r, refresh2)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "40105")
	require.NotContains(t, rec.Body.String(), "access_token")
}
