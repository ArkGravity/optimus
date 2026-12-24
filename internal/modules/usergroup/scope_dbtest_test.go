//go:build dbtest

package usergroup_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/usergroup"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestGroupRevocation_NextRequest pins Review Focus 3: a user whose only grant
// comes from a group loses it on the very next Resolve after being removed
// from the group or after the group is soft-deleted.
func TestGroupRevocation_NextRequest(t *testing.T) {
	ctx := context.Background()

	setup := func(t *testing.T) (*usergroup.Service, *scope.Resolver, uint64, uint64, uint64) {
		svc, gdb, actor := newSvc(t)
		u := dbtest.SeedUser(t, gdb, "carol") // status defaults to enabled
		g, err := svc.Create(ctx, actor, "", "", usergroup.CreateRequest{Code: "dba", Name: "DBA"})
		require.NoError(t, err)
		_, err = svc.SetMembers(ctx, actor, "", "", g.ID, []uint64{u.ID})
		require.NoError(t, err)
		p := groupPolicy(t, gdb, g.ID)
		r := scope.NewResolver(gdb)
		grants, err := r.Resolve(ctx, nil, u.ID)
		require.NoError(t, err)
		require.Len(t, grants.Read, 1)
		require.Equal(t, p.ID, grants.Read[0].PolicyID)
		return svc, r, actor, u.ID, g.ID
	}

	t.Run("removed from group", func(t *testing.T) {
		svc, r, actor, uid, gid := setup(t)
		_, err := svc.SetMembers(ctx, actor, "", "", gid, []uint64{})
		require.NoError(t, err)
		grants, err := r.Resolve(ctx, nil, uid)
		require.NoError(t, err)
		require.Empty(t, grants.Read)
		require.Empty(t, grants.Actions)
	})

	// The resolver itself ignores a soft-deleted group even if its
	// membership row was left behind (defence in depth for Delete).
	t.Run("group soft-deleted with membership left", func(t *testing.T) {
		svc, r, _, uid, gid := setup(t)
		gdb := svc.Repo().DB()
		require.NoError(t, gdb.Exec(`UPDATE user_groups SET deleted_at = now() WHERE id = ?`, gid).Error)
		var members int64
		require.NoError(t, gdb.Table("user_group_members").Where("group_id = ? AND user_id = ?", gid, uid).Count(&members).Error)
		require.Equal(t, int64(1), members)
		grants, err := r.Resolve(ctx, nil, uid)
		require.NoError(t, err)
		require.Empty(t, grants.Read)
		require.Empty(t, grants.Actions)
	})

	t.Run("group soft-deleted", func(t *testing.T) {
		svc, r, actor, uid, gid := setup(t)
		require.NoError(t, svc.Delete(ctx, actor, "", "", gid))
		grants, err := r.Resolve(ctx, nil, uid)
		require.NoError(t, err)
		require.Empty(t, grants.Read)
		require.Empty(t, grants.Actions)
	})
}
