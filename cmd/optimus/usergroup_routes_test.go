//go:build dbtest

package main

import (
	"bytes"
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
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/internal/modules/usergroup"
)

// userWithCodes creates an enabled user holding a fresh role with codes.
func userWithCodes(t *testing.T, gdb *gorm.DB, name string, codes ...string) uint64 {
	t.Helper()
	u := &models.User{Username: name, Email: name + "@example.test", PasswordHash: "h", Status: "enabled"}
	require.NoError(t, gdb.Create(u).Error)
	r := &models.Role{Code: "r-" + name, Name: name}
	require.NoError(t, gdb.Create(r).Error)
	require.NoError(t, gdb.Create(&models.UserRole{UserID: u.ID, RoleID: r.ID}).Error)
	for _, code := range codes {
		var p models.Permission
		require.NoError(t, gdb.Where("code = ?", code).First(&p).Error)
		require.NoError(t, gdb.Create(&models.RolePermission{RoleID: r.ID, PermissionID: p.ID}).Error)
	}
	return u.ID
}

// TestUserGroupRoutes_WriteResponsesTrimmedWithoutRead drives the
// production-mounted routes (mountUserGroupRoutes with the shared permission
// cache): a write-only caller never receives member lists.
func TestUserGroupRoutes_WriteResponsesTrimmedWithoutRead(t *testing.T) {
	// Other tests in this package leave goose reading the embedded FS; the
	// shared helper migrates from the directory on disk.
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	// Member additions need system:user:read; neither caller here is
	// refused for it, so only the group read code differs.
	writer := userWithCodes(t, gdb, "writer", "system:user_group:write", "system:user:read")
	reader := userWithCodes(t, gdb, "reader", "system:user_group:read", "system:user_group:write", "system:user:read")
	member := &models.User{Username: "member", Email: "m@example.test", PasswordHash: "h", DisplayName: "Member"}
	require.NoError(t, gdb.Create(member).Error)

	cache := rbac.NewPermissionCache(gdb, time.Minute)
	svc := usergroup.NewService(usergroup.NewRepo(gdb), audit.NewRecorder(gdb))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	mountUserGroupRoutes(protected, usergroup.NewHandler(svc, cache.Get), cache)

	do := func(uid uint64, method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Data map[string]any `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		return w.Code, env.Data
	}
	idOnly := func(t *testing.T, data map[string]any) {
		t.Helper()
		require.Len(t, data, 1, "write-only response must be {id}: %v", data)
		require.Contains(t, data, "id")
	}

	// Write-only caller: create, member replacement, real and empty update
	// all return {id}; GET is forbidden.
	status, data := do(writer, http.MethodPost, "/api/v1/system/user-groups", `{"code":"dba","name":"DBA"}`)
	require.Equal(t, http.StatusOK, status)
	idOnly(t, data)
	base := "/api/v1/system/user-groups/" + strconv.FormatUint(uint64(data["id"].(float64)), 10)

	status, data = do(writer, http.MethodPut, base+"/members", `{"user_ids":[`+strconv.FormatUint(member.ID, 10)+`]}`)
	require.Equal(t, http.StatusOK, status)
	idOnly(t, data)
	status, data = do(writer, http.MethodPut, base, `{"name":"Database"}`)
	require.Equal(t, http.StatusOK, status)
	idOnly(t, data)
	status, data = do(writer, http.MethodPut, base, `{}`)
	require.Equal(t, http.StatusOK, status)
	idOnly(t, data)
	status, _ = do(writer, http.MethodGet, base, ``)
	require.Equal(t, http.StatusForbidden, status)
	status, _ = do(writer, http.MethodGet, "/api/v1/system/user-groups", ``)
	require.Equal(t, http.StatusForbidden, status)

	// Read+write control: the same writes return the detail with members.
	status, data = do(reader, http.MethodPut, base, `{}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "Database", data["name"])
	require.Len(t, data["members"], 1)
	status, data = do(reader, http.MethodPut, base+"/members", `{"user_ids":[`+strconv.FormatUint(member.ID, 10)+`]}`)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, data["members"], 1)
	status, data = do(reader, http.MethodPost, "/api/v1/system/user-groups", `{"code":"ops","name":"Ops"}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "ops", data["code"])
	require.Contains(t, data, "members")
	status, data = do(reader, http.MethodGet, base, ``)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, data["members"], 1)

	// Delete needs its own permission.
	status, _ = do(writer, http.MethodDelete, base, ``)
	require.Equal(t, http.StatusForbidden, status)
}

// TestUserGroupRoutes_MemberAdditionsNeedUserRead: replacing the member set
// with any user who is not already a member needs system:user:read, so a
// group writer cannot list usernames or probe user IDs. Removing members, or
// resubmitting the current set, needs only the group write code. A refused
// replacement writes nothing and records no audit event.
func TestUserGroupRoutes_MemberAdditionsNeedUserRead(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	writer := userWithCodes(t, gdb, "writer", "system:user_group:write", "system:user_group:read")
	directory := userWithCodes(t, gdb, "directory", "system:user_group:write", "system:user:read")
	alice := &models.User{Username: "alice", Email: "alice@example.test", PasswordHash: "h"}
	bob := &models.User{Username: "bob", Email: "bob@example.test", PasswordHash: "h"}
	require.NoError(t, gdb.Create(alice).Error)
	require.NoError(t, gdb.Create(bob).Error)
	group := &models.UserGroup{Code: "dba", Name: "DBA"}
	require.NoError(t, gdb.Create(group).Error)
	require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: group.ID, UserID: alice.ID}).Error)

	cache := rbac.NewPermissionCache(gdb, time.Minute)
	svc := usergroup.NewService(usergroup.NewRepo(gdb), audit.NewRecorder(gdb))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	mountUserGroupRoutes(protected, usergroup.NewHandler(svc, cache.Get), cache)
	path := "/api/v1/system/user-groups/" + strconv.FormatUint(group.ID, 10) + "/members"
	put := func(uid uint64, ids string) (int, int, string) {
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(`{"user_ids":[`+ids+`]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Code       int    `json:"code"`
			MessageKey string `json:"message_key"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		return w.Code, env.Code, env.MessageKey
	}
	members := func() []uint64 {
		var ids []uint64
		require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("group_id = ?", group.ID).Order("user_id").Pluck("user_id", &ids).Error)
		return ids
	}
	audits := func() int64 {
		var n int64
		require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ?", "user_group.set_members").Count(&n).Error)
		return n
	}
	id := func(u *models.User) string { return strconv.FormatUint(u.ID, 10) }

	// Adding a live user, or probing a missing ID, is refused identically.
	for _, ids := range []string{id(alice) + "," + id(bob), id(bob), "999999", id(alice) + ",999999"} {
		status, code, key := put(writer, ids)
		require.Equal(t, http.StatusForbidden, status, ids)
		require.Equal(t, 40302, code, ids)
		require.Equal(t, "auth.permission_denied", key, ids)
		require.Equal(t, []uint64{alice.ID}, members(), ids)
		require.Zero(t, audits(), ids)
	}

	// Resubmitting the current set and removing members need no user read.
	status, _, _ := put(writer, id(alice))
	require.Equal(t, http.StatusOK, status)
	status, _, _ = put(writer, ``)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, members())
	require.EqualValues(t, 2, audits())

	// With system:user:read the same additions succeed.
	status, _, _ = put(directory, id(alice)+","+id(bob))
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []uint64{alice.ID, bob.ID}, members())
	status, code, key := put(directory, "999999")
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "user_group.invalid_members", key, code)
}
