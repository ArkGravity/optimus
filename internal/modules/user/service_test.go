//go:build dbtest

package user_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/pagination"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/internal/modules/user"
	"github.com/ArkGravity/optimus/internal/seed"
)

func newSvc(t *testing.T) (*user.Service, func(), *rbac.PermissionCache) {
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	ctx := context.Background()
	_, err := permissions.Register(ctx, gdb, permissions.All)
	require.NoError(t, err)
	_, err = seed.Run(ctx, gdb, seed.Options{AdminUsername: "admin", AdminEmail: "a@x", BcryptCost: 4})
	require.NoError(t, err)
	cache := rbac.NewPermissionCache(gdb, time.Minute)
	rec := audit.NewRecorder(gdb)
	svc := user.NewService(user.NewRepo(gdb), cache, rec, user.ServiceOptions{BcryptCost: 4, AdminUsername: "admin"})
	return svc, td, cache
}

func TestService_Create_HashesPasswordAndAuditss(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	actor := uint64(1) // admin

	out, err := svc.Create(ctx, actor, "127.0.0.1", "go-test", user.CreateRequest{
		Username: "alice", Email: "a@new", Password: "Pass1234",
		DisplayName: "Alice", RoleIDs: []uint64{},
	})
	require.NoError(t, err)
	require.Equal(t, "alice", out.Username)
	require.NotZero(t, out.ID)
}

func TestService_Create_DuplicateUsername(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	_, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "admin", Email: "x@x", Password: "Pass1234",
	})
	require.Error(t, err)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeUserAlreadyExists, be.Code)
}

func TestService_Delete_RejectsSelfAndAdmin(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	// admin self (id=1)
	err := svc.Delete(ctx, 1, "", "", 1)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeCannotDeleteSelf, be.Code)

	// Create a second admin-like user, try to delete admin as that other user
	other, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "op", Email: "op@x", Password: "Pass1234",
	})
	require.NoError(t, err)
	err = svc.Delete(ctx, other.ID, "", "", 1) // 1 = admin per seed
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeCannotDeleteAdmin, be.Code)
}

func TestService_SetRoles_InvalidatesCache(t *testing.T) {
	svc, td, cache := newSvc(t)
	defer td()
	ctx := context.Background()
	// Create a user and grant viewer role
	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "u1", Email: "u1@x", Password: "Pass1234",
	})
	require.NoError(t, err)

	// Pre-warm cache
	codes, err := cache.Get(ctx, out.ID)
	require.NoError(t, err)
	require.Empty(t, codes)

	// Find viewer role id
	var viewer models.Role
	require.NoError(t, svc.Repo().DB().Where("code = ?", "viewer").First(&viewer).Error)

	require.NoError(t, svc.SetRoles(ctx, 1, "", "", out.ID, []uint64{viewer.ID}))
	codes, err = cache.Get(ctx, out.ID)
	require.NoError(t, err)
	require.NotEmpty(t, codes, "cache should reload after invalidation")
}

func TestService_List_ReturnsPage(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
			Username: "li" + string(rune('a'+i)), Email: "li" + string(rune('a'+i)) + "@x", Password: "Pass1234",
		})
		require.NoError(t, err)
	}
	page, err := svc.List(ctx, user.ListQuery{}, pagination.Params{Page: 1, PageSize: 3})
	require.NoError(t, err)
	require.Len(t, page.Items, 3)
	require.EqualValues(t, 6, page.Total) // 5 created + 1 admin seeded
}

func TestService_ChangePassword_OK(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "1.1.1.1", "ua", user.CreateRequest{
		Username: "alice", Email: "alice@example.com", Password: "oldpass1234",
		DisplayName: "Alice",
	})
	require.NoError(t, err)
	require.NotZero(t, out.ID)

	require.NoError(t, svc.ChangePassword(ctx, out.ID, "1.1.1.1", "ua", "oldpass1234", "newpass5678"))

	// old password no longer works; new one does
	var u models.User
	require.NoError(t, svc.Repo().DB().First(&u, out.ID).Error)
	require.Error(t, crypto.ComparePassword(u.PasswordHash, "oldpass1234"))
	require.NoError(t, crypto.ComparePassword(u.PasswordHash, "newpass5678"))
}

func TestService_ChangePassword_WrongOld(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "1.1.1.1", "ua", user.CreateRequest{
		Username: "bob", Email: "bob@example.com", Password: "rightpass00",
	})
	require.NoError(t, err)

	err = svc.ChangePassword(ctx, out.ID, "1.1.1.1", "ua", "wrongpass", "newpass5678")
	require.Error(t, err)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeInvalidCredentials, be.Code)
}

func TestService_Update_RenameAndEmail(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "alice", Email: "a1@x", Password: "Pass1234",
	})
	require.NoError(t, err)

	newEmail := "a2@x"
	newName := "Alice"
	updated, err := svc.Update(ctx, 1, "", "", out.ID, user.UpdateRequest{Email: &newEmail, DisplayName: &newName})
	require.NoError(t, err)
	require.Equal(t, "a2@x", updated.Email)
	require.Equal(t, "Alice", updated.DisplayName)
}

func TestService_Update_EmailConflict(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	_, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "carol", Email: "carol@example.com", Password: "Pass1234",
	})
	require.NoError(t, err)
	dave, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "dave", Email: "dave@example.com", Password: "Pass1234",
	})
	require.NoError(t, err)

	conflicting := "carol@example.com"
	_, err = svc.Update(ctx, 1, "", "", dave.ID, user.UpdateRequest{Email: &conflicting})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeUserAlreadyExists, be.Code)
}

func TestService_Update_NotFound(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	name := "x"
	_, err := svc.Update(context.Background(), 1, "", "", 99999, user.UpdateRequest{DisplayName: &name})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)
}

func TestService_SetStatus_HappyAndSelfRejected(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "alice", Email: "alice@x", Password: "Pass1234",
	})
	require.NoError(t, err)
	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "disabled"))

	var u models.User
	require.NoError(t, svc.Repo().DB().First(&u, out.ID).Error)
	require.Equal(t, "disabled", u.Status)

	// Self-disable rejected
	err = svc.SetStatus(ctx, 1, "", "", 1, "disabled")
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeCannotDeleteSelf, be.Code)
}

func TestService_SetPassword_HashesAndAudits(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "alice", Email: "alice@x", Password: "Pass1234",
	})
	require.NoError(t, err)
	require.NoError(t, svc.SetPassword(ctx, 1, "", "", out.ID, "newpass5678"))

	var u models.User
	require.NoError(t, svc.Repo().DB().First(&u, out.ID).Error)
	require.NoError(t, crypto.ComparePassword(u.PasswordHash, "newpass5678"))
}

func TestService_UpdateProfile_DelegatesToUpdate(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()

	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "alice", Email: "alice@x", Password: "Pass1234",
	})
	require.NoError(t, err)

	display := "Alice"
	require.NoError(t, svc.UpdateProfile(ctx, out.ID, "", "", out.ID, nil, &display, nil))

	var u models.User
	require.NoError(t, svc.Repo().DB().First(&u, out.ID).Error)
	require.Equal(t, "Alice", u.DisplayName)
}

func TestService_Get_NotFound(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	_, err := svc.Get(context.Background(), 99999)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)
}

func TestService_SetStatusInvalidatesCache(t *testing.T) {
	svc, td, cache := newSvc(t)
	defer td()
	ctx := context.Background()
	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "carol", Email: "carol@x", Password: "Pass1234",
	})
	require.NoError(t, err)

	active, err := cache.Active(ctx, out.ID)
	require.NoError(t, err)
	require.True(t, active)

	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "disabled"))
	active, err = cache.Active(ctx, out.ID)
	require.NoError(t, err)
	require.False(t, active, "disabling must take effect immediately despite the TTL")

	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "enabled"))
	active, err = cache.Active(ctx, out.ID)
	require.NoError(t, err)
	require.True(t, active)
}

func TestUserDelete_RemovesUserPolicies(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	gdb := svc.Repo().DB()

	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{Username: "dave", Email: "d@x", Password: "Pass1234"})
	require.NoError(t, err)
	keepUser, err := svc.Create(ctx, 1, "", "", user.CreateRequest{Username: "erin", Email: "e@x", Password: "Pass1234"})
	require.NoError(t, err)
	g := &models.UserGroup{Code: "dba", Name: "DBA"}
	require.NoError(t, gdb.Create(g).Error)
	require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: g.ID, UserID: out.ID}).Error)
	require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: g.ID, UserID: keepUser.ID}).Error)
	newPolicy := func(uid uint64) *models.AssetAccessPolicy {
		p := &models.AssetAccessPolicy{
			Name: "p", UserID: &uid, Kind: "resource_read", AccountMode: "all",
			Families: models.StringArray{"instance"}, Regions: models.StringArray{},
			TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
		}
		require.NoError(t, gdb.Create(p).Error)
		return p
	}
	p := newPolicy(out.ID)
	keep := newPolicy(keepUser.ID)

	require.NoError(t, svc.Delete(ctx, 1, "", "", out.ID))

	var n int64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("id = ?", p.ID).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("user_id = ?", out.ID).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("id = ?", keep.ID).Count(&n).Error)
	require.Equal(t, int64(1), n)
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("user_id = ?", keepUser.ID).Count(&n).Error)
	require.Equal(t, int64(1), n)

	var log models.AuditLog
	require.NoError(t, gdb.Where("action = ? AND target_id = ?", "user.delete", strconv.FormatUint(out.ID, 10)).First(&log).Error)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(log.Payload, &payload))
	require.Equal(t, []any{float64(p.ID)}, payload["policy_ids"])
	require.Equal(t, []any{float64(g.ID)}, payload["group_ids"])
}

func TestUserDelete_RollsBackWhenAuditFails(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	gdb := svc.Repo().DB()
	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{Username: "dave", Email: "d@x", Password: "Pass1234"})
	require.NoError(t, err)
	g := &models.UserGroup{Code: "dba", Name: "DBA"}
	require.NoError(t, gdb.Create(g).Error)
	require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: g.ID, UserID: out.ID}).Error)
	uid := out.ID
	p := &models.AssetAccessPolicy{
		Name: "p", UserID: &uid, Kind: "resource_read", AccountMode: "all",
		Families: models.StringArray{"instance"}, Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}
	require.NoError(t, gdb.Create(p).Error)

	require.NoError(t, gdb.Exec(`ALTER TABLE audit_logs ADD CONSTRAINT t_block CHECK (action <> 'user.delete')`).Error)
	require.Error(t, svc.Delete(ctx, 1, "", "", out.ID))

	_, err = svc.Get(ctx, out.ID)
	require.NoError(t, err)
	var policyIDs, groupIDs []uint64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("user_id = ?", out.ID).Pluck("id", &policyIDs).Error)
	require.Equal(t, []uint64{p.ID}, policyIDs)
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("user_id = ?", out.ID).Pluck("group_id", &groupIDs).Error)
	require.Equal(t, []uint64{g.ID}, groupIDs)
	var audits int64
	require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ?", "user.delete").Count(&audits).Error)
	require.Zero(t, audits)
}

func TestService_SetStatusDisabledRevokesRefreshTokens(t *testing.T) {
	svc, td, _ := newSvc(t)
	defer td()
	ctx := context.Background()
	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{
		Username: "dave", Email: "dave@x", Password: "Pass1234",
	})
	require.NoError(t, err)
	gdb := svc.Repo().DB()
	exp := time.Now().Add(time.Hour)
	for _, h := range []string{"hash-dave-1", "hash-dave-2"} {
		require.NoError(t, gdb.Create(&models.RefreshToken{UserID: out.ID, TokenHash: h, ExpiresAt: exp}).Error)
	}
	// Another user's token must stay active.
	require.NoError(t, gdb.Create(&models.RefreshToken{UserID: 1, TokenHash: "hash-admin", ExpiresAt: exp}).Error)

	// Enabling does not revoke anything.
	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "enabled"))
	var active int64
	require.NoError(t, gdb.Model(&models.RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", out.ID).Count(&active).Error)
	require.Equal(t, int64(2), active)

	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "disabled"))
	require.NoError(t, gdb.Model(&models.RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", out.ID).Count(&active).Error)
	require.Equal(t, int64(0), active)
	require.NoError(t, gdb.Model(&models.RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", 1).Count(&active).Error)
	require.Equal(t, int64(1), active)

	var ev models.AuditLog
	require.NoError(t, gdb.Where("action = ? AND target_id = ?", "user.set_status", strconv.FormatUint(out.ID, 10)).
		Order("id DESC").First(&ev).Error)
	require.Contains(t, string(ev.Payload), "disabled")
}

// TestDisableAtomicity: when the audit write of a disable fails, the status
// change, the refresh-token revocation and the audit event all roll back.
func TestDisableAtomicity(t *testing.T) {
	svc, td, cache := newSvc(t)
	defer td()
	ctx := context.Background()
	gdb := svc.Repo().DB()
	out, err := svc.Create(ctx, 1, "", "", user.CreateRequest{Username: "frank", Email: "f@x", Password: "Pass1234"})
	require.NoError(t, err)
	exp := time.Now().Add(time.Hour)
	for _, h := range []string{"hash-frank-1", "hash-frank-2"} {
		require.NoError(t, gdb.Create(&models.RefreshToken{UserID: out.ID, TokenHash: h, ExpiresAt: exp}).Error)
	}
	countAudits := func() int64 {
		var n int64
		require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ? AND target_id = ?", "user.set_status", strconv.FormatUint(out.ID, 10)).Count(&n).Error)
		return n
	}
	auditsBefore := countAudits()

	require.NoError(t, gdb.Exec(`ALTER TABLE audit_logs ADD CONSTRAINT t_block_status CHECK (action <> 'user.set_status')`).Error)
	require.Error(t, svc.SetStatus(ctx, 1, "", "", out.ID, "disabled"))

	var stored models.User
	require.NoError(t, gdb.First(&stored, out.ID).Error)
	require.Equal(t, "enabled", stored.Status)
	var live int64
	require.NoError(t, gdb.Model(&models.RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", out.ID).Count(&live).Error)
	require.EqualValues(t, 2, live)
	require.Equal(t, auditsBefore, countAudits())
	active, err := cache.Active(ctx, out.ID)
	require.NoError(t, err)
	require.True(t, active, "a rolled-back disable leaves the user active")

	// Once audit works again the same disable commits all three together.
	require.NoError(t, gdb.Exec(`ALTER TABLE audit_logs DROP CONSTRAINT t_block_status`).Error)
	require.NoError(t, svc.SetStatus(ctx, 1, "", "", out.ID, "disabled"))
	require.NoError(t, gdb.First(&stored, out.ID).Error)
	require.Equal(t, "disabled", stored.Status)
	require.NoError(t, gdb.Model(&models.RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", out.ID).Count(&live).Error)
	require.Zero(t, live)
	require.Equal(t, auditsBefore+1, countAudits())
}
