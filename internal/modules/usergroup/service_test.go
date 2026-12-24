//go:build dbtest

package usergroup_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/user"
	"github.com/ArkGravity/optimus/internal/modules/usergroup"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// newSvc returns the service, its database and a seeded actor user ID (audit
// rows reference users).
func newSvc(t *testing.T) (*usergroup.Service, *gorm.DB, uint64) {
	t.Helper()
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	t.Cleanup(td)
	actor := dbtest.SeedUser(t, gdb, "actor")
	return usergroup.NewService(usergroup.NewRepo(gdb), audit.NewRecorder(gdb)), gdb, actor.ID
}

func auditActions(t *testing.T, gdb *gorm.DB, targetID uint64) []string {
	t.Helper()
	var actions []string
	require.NoError(t, gdb.Model(&models.AuditLog{}).
		Where("target_type = ? AND target_id = ?", "user_group", uintStr(targetID)).
		Order("id ASC").Pluck("action", &actions).Error)
	return actions
}

func uintStr(v uint64) string { return strconv.FormatUint(v, 10) }

func groupPolicy(t *testing.T, gdb *gorm.DB, groupID uint64) *models.AssetAccessPolicy {
	t.Helper()
	p := &models.AssetAccessPolicy{
		Name: "g", GroupID: &groupID, Kind: "resource_read", AccountMode: "all",
		Families: models.StringArray{"database"}, Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}
	require.NoError(t, gdb.Create(p).Error)
	return p
}

func TestUserGroup_CRUDAudited(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	bob := dbtest.SeedUser(t, gdb, "bob")

	created, err := svc.Create(ctx, actor, "127.0.0.1", "ua", usergroup.CreateRequest{Code: "dba", Name: "DBA", Description: "db team"})
	require.NoError(t, err)
	require.Equal(t, "dba", created.Code)
	require.Empty(t, created.Members)

	// Duplicate code among live groups is rejected.
	_, err = svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "dba", Name: "x"})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeUserGroupAlreadyExists, be.Code)
	require.Equal(t, 409, apperr.HTTPStatus(be.Code))

	name := "Database admins"
	updated, err := svc.Update(ctx, actor, "", "", created.ID, usergroup.UpdateRequest{Name: &name})
	require.NoError(t, err)
	require.Equal(t, name, updated.Name)
	require.Equal(t, "db team", updated.Description)

	// An empty update changes nothing and records no audit event.
	same, err := svc.Update(ctx, actor, "", "", created.ID, usergroup.UpdateRequest{})
	require.NoError(t, err)
	require.Equal(t, name, same.Name)
	_, err = svc.Update(ctx, actor, "", "", 999999, usergroup.UpdateRequest{})
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)

	detail, err := svc.SetMembers(ctx, actor, "", "", created.ID, []uint64{bob.ID, alice.ID, alice.ID})
	require.NoError(t, err)
	require.Len(t, detail.Members, 2)
	require.Equal(t, "alice", detail.Members[0].Username)
	require.Equal(t, "bob", detail.Members[1].Username)

	// Replace the set.
	detail, err = svc.SetMembers(ctx, actor, "", "", created.ID, []uint64{bob.ID})
	require.NoError(t, err)
	require.Len(t, detail.Members, 1)
	require.Equal(t, bob.ID, detail.Members[0].ID)

	// Unknown or deleted users are rejected and change nothing.
	_, err = svc.SetMembers(ctx, actor, "", "", created.ID, []uint64{bob.ID, 999999})
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeValidation, be.Code)
	got, err := svc.Get(ctx, created.ID)
	require.NoError(t, err)
	require.Len(t, got.Members, 1)

	list, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, int64(1), list[0].MemberCount)

	require.NoError(t, svc.Delete(ctx, actor, "", "", created.ID))
	_, err = svc.Get(ctx, created.ID)
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)
	list, err = svc.List(ctx)
	require.NoError(t, err)
	require.Empty(t, list)

	// Mutations on a deleted group are not found.
	_, err = svc.SetMembers(ctx, actor, "", "", created.ID, []uint64{bob.ID})
	be, ok = apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeNotFound, be.Code)

	require.Equal(t, []string{
		"user_group.create", "user_group.update", "user_group.set_members",
		"user_group.set_members", "user_group.delete",
	}, auditActions(t, gdb, created.ID))

	// The code is free again after soft delete.
	_, err = svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "dba", Name: "again"})
	require.NoError(t, err)
}

func TestUserGroup_DeleteRemovesMembershipsAndPolicies(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")

	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"})
	require.NoError(t, err)
	other, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "other", Name: "Other"})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", other.ID, []uint64{alice.ID})
	require.NoError(t, err)
	p := groupPolicy(t, gdb, g.ID)
	keep := groupPolicy(t, gdb, other.ID)

	require.NoError(t, svc.Delete(ctx, actor, "", "", g.ID))

	var members int64
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("group_id = ?", g.ID).Count(&members).Error)
	require.Zero(t, members)
	var policies int64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("id = ?", p.ID).Count(&policies).Error)
	require.Zero(t, policies)
	// Other groups are untouched.
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("id = ?", keep.ID).Count(&policies).Error)
	require.Equal(t, int64(1), policies)
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("group_id = ?", other.ID).Count(&members).Error)
	require.Equal(t, int64(1), members)

	// The group row is soft-deleted, not removed.
	var row models.UserGroup
	require.NoError(t, gdb.Unscoped().First(&row, g.ID).Error)
	require.True(t, row.DeletedAt.Valid)

	// The delete audit names the removed policies.
	var log models.AuditLog
	require.NoError(t, gdb.Where("action = ? AND target_id = ?", "user_group.delete", uintStr(g.ID)).First(&log).Error)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(log.Payload, &payload))
	require.Equal(t, []any{float64(p.ID)}, payload["policy_ids"])
	require.Equal(t, float64(1), payload["member_count"])
}

func TestUserGroup_DeleteRollsBackWhenAuditFails(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID})
	require.NoError(t, err)
	p := groupPolicy(t, gdb, g.ID)

	// Make the delete audit insert fail; the delete must roll back as a whole.
	require.NoError(t, gdb.Exec(`ALTER TABLE audit_logs ADD CONSTRAINT t_block CHECK (action <> 'user_group.delete')`).Error)
	require.Error(t, svc.Delete(ctx, actor, "", "", g.ID))

	_, err = svc.Get(ctx, g.ID)
	require.NoError(t, err)
	var policyIDs, memberIDs []uint64
	require.NoError(t, gdb.Model(&models.AssetAccessPolicy{}).Where("group_id = ?", g.ID).Pluck("id", &policyIDs).Error)
	require.Equal(t, []uint64{p.ID}, policyIDs)
	require.NoError(t, gdb.Model(&models.UserGroupMember{}).Where("group_id = ?", g.ID).Pluck("user_id", &memberIDs).Error)
	require.Equal(t, []uint64{alice.ID}, memberIDs)
	var audits int64
	require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ?", "user_group.delete").Count(&audits).Error)
	require.Zero(t, audits)
}

func setMembersPayload(t *testing.T, gdb *gorm.DB, groupID uint64) map[string][]uint64 {
	t.Helper()
	var log models.AuditLog
	require.NoError(t, gdb.Where("action = ? AND target_id = ?", "user_group.set_members", uintStr(groupID)).
		Order("id DESC").First(&log).Error)
	var payload map[string][]uint64
	require.NoError(t, json.Unmarshal(log.Payload, &payload))
	return payload
}

func TestUserGroup_SetMembersAuditsAddedAndRemoved(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	bob := dbtest.SeedUser(t, gdb, "bob")
	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{bob.ID})
	require.NoError(t, err)
	require.Equal(t, map[string][]uint64{"added": {bob.ID}, "removed": {alice.ID}}, setMembersPayload(t, gdb, g.ID))
}

// A member removed by a concurrent user delete is not reported again as
// removed by the member replacement that waited for it.
func TestUserGroup_SetMembersDoesNotReattributeConcurrentRemoval(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	bob := dbtest.SeedUser(t, gdb, "bob")
	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"})
	require.NoError(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID, bob.ID})
	require.NoError(t, err)

	// Hold an uncommitted user delete of alice.
	tx := gdb.Begin()
	_, err = user.SoftDeleteTx(tx, alice.ID)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{})
		done <- err
	}()
	// Wait until the replacement blocks on alice's membership row.
	require.Eventually(t, func() bool {
		var waiting int64
		_ = gdb.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%user_group_members%'`).Scan(&waiting).Error
		return waiting > 0
	}, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)

	require.Equal(t, map[string][]uint64{"added": {}, "removed": {bob.ID}}, setMembersPayload(t, gdb, g.ID))
}

// failMemberReads makes every read of the member list fail while on is set,
// standing in for a database error on the detail read after a write.
func failMemberReads(t *testing.T, gdb *gorm.DB) *atomic.Bool {
	t.Helper()
	var on atomic.Bool
	fail := func(tx *gorm.DB) {
		if on.Load() && tx.Statement.TableExpr != nil &&
			strings.HasPrefix(tx.Statement.TableExpr.SQL, "user_group_members ") {
			_ = tx.AddError(errors.New("injected member read failure"))
		}
	}
	require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register("test:fail_member_reads", fail))
	require.NoError(t, gdb.Callback().Row().Before("gorm:row").Register("test:fail_member_reads", fail))
	return &on
}

// A write whose detail read fails reports failure, and the stored state and
// audit agree with that report: the detail is built inside the write
// transaction, so nothing is committed.
func TestUserGroup_DetailReadFailureRollsBackWrite(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"})
	require.NoError(t, err)
	fail := failMemberReads(t, gdb)
	fail.Store(true)

	_, err = svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "dba", Name: "DBA"})
	require.Error(t, err)
	var n int64
	require.NoError(t, gdb.Model(&models.UserGroup{}).Where("code = ?", "dba").Count(&n).Error)
	require.Zero(t, n, "create reported failure but the group was committed")

	name := "Renamed"
	_, err = svc.Update(ctx, actor, "", "", g.ID, usergroup.UpdateRequest{Name: &name})
	require.Error(t, err)
	_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID})
	require.Error(t, err)

	fail.Store(false)
	got, err := svc.Get(ctx, g.ID)
	require.NoError(t, err)
	require.Equal(t, "Ops", got.Name, "update reported failure but was committed")
	require.Empty(t, got.Members, "set members reported failure but was committed")
	require.Equal(t, []string{"user_group.create"}, auditActions(t, gdb, g.ID))
	require.NoError(t, gdb.Model(&models.AuditLog{}).Where("action = ?", "user_group.create").Count(&n).Error)
	require.Equal(t, int64(1), n)

	// After the failure clears, a retry succeeds instead of hitting 46001.
	retry, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "dba", Name: "DBA"})
	require.NoError(t, err)
	require.Equal(t, "dba", retry.Code)
}

// A write whose caller receives only {id} never reads the detail, so a
// failing detail read cannot undo it: the write commits and audits once.
func TestUserGroup_IDOnlyWritesSkipDetailRead(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	ctx := context.Background()
	alice := dbtest.SeedUser(t, gdb, "alice")
	fail := failMemberReads(t, gdb)
	fail.Store(true)

	g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "ops", Name: "Ops"}, usergroup.IDOnlyResponse())
	require.NoError(t, err)
	require.NotZero(t, g.ID)
	name := "Renamed"
	out, err := svc.Update(ctx, actor, "", "", g.ID, usergroup.UpdateRequest{Name: &name}, usergroup.IDOnlyResponse())
	require.NoError(t, err)
	require.Equal(t, g.ID, out.ID)
	out, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{alice.ID}, usergroup.IDOnlyResponse())
	require.NoError(t, err)
	require.Equal(t, g.ID, out.ID)

	fail.Store(false)
	got, err := svc.Get(ctx, g.ID)
	require.NoError(t, err)
	require.Equal(t, "Renamed", got.Name)
	require.Len(t, got.Members, 1)
	require.Equal(t, []string{"user_group.create", "user_group.update", "user_group.set_members"}, auditActions(t, gdb, g.ID))
}
