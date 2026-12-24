//go:build dbtest

package datapolicy_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/internal/modules/user"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// cascadeEnv seeds accounts A and B, users U and V, and policies with fixed
// IDs inserted out of ID order (103 before 101 and 102), so heap and index
// order start at the highest ID. Overlap of "account A" and "user U" is
// 101, 102 and 103; 104 is U on B, 105 is V on A, 106 is V on B.
type cascadeEnv struct {
	*env
	a, b     *models.CloudAccount
	u, v     *models.User
	accounts *account.Service
	users    *user.Service
}

func newCascadeEnv(t *testing.T) *cascadeEnv {
	t.Helper()
	e := newEnv(t)
	c := &cascadeEnv{env: e}
	c.a = dbtest.SeedCloudAccount(t, e.gdb, e.key, "a", "us-east-1")
	c.b = dbtest.SeedCloudAccount(t, e.gdb, e.key, "b", "us-east-1")
	c.u = dbtest.SeedUser(t, e.gdb, "u")
	c.v = dbtest.SeedUser(t, e.gdb, "v")
	for _, p := range []struct{ id, user, acc uint64 }{
		{103, c.u.ID, c.a.ID}, {101, c.u.ID, c.a.ID}, {102, c.u.ID, c.a.ID},
		{104, c.u.ID, c.b.ID}, {105, c.v.ID, c.a.ID}, {106, c.v.ID, c.b.ID},
	} {
		require.NoError(t, e.gdb.Exec(`INSERT INTO asset_access_policies
			(id, name, user_id, kind, account_mode, cloud_account_id, families)
			VALUES (?, 'p', ?, 'resource_read', 'one', ?, '{instance}')`, p.id, p.user, p.acc).Error)
	}
	rec := audit.NewRecorder(e.gdb)
	c.accounts = account.NewService(account.NewRepo(e.gdb), rec, nil)
	c.users = user.NewService(user.NewRepo(e.gdb), rbac.NewPermissionCache(e.gdb, time.Minute), rec,
		user.ServiceOptions{AdminUsername: "admin"})
	return c
}

func (c *cascadeEnv) deleteAccount() error {
	_, err := c.accounts.Delete(scope.WithGrants(context.Background(), scope.System()), c.actor, "", "", c.a.ID)
	return err
}

func (c *cascadeEnv) deleteUser() error {
	return c.users.Delete(context.Background(), c.actor, "", "", c.u.ID)
}

// holdRow runs lockSQL in its own transaction, rolled back at cleanup if
// the test does not commit it.
func holdRow(t *testing.T, gdb *gorm.DB, lockSQL string, id uint64) *gorm.DB {
	t.Helper()
	hold := gdb.Begin()
	require.NoError(t, hold.Error)
	t.Cleanup(func() { hold.Rollback() })
	require.NoError(t, hold.Exec(lockSQL, id).Error)
	return hold
}

// holdPolicy locks one policy row in its own transaction.
func holdPolicy(t *testing.T, gdb *gorm.DB, id uint64) *gorm.DB {
	t.Helper()
	return holdRow(t, gdb, `SELECT id FROM asset_access_policies WHERE id = ? FOR UPDATE`, id)
}

// waitForLockWaiters blocks until n sessions wait on a lock.
func waitForLockWaiters(t *testing.T, gdb *gorm.DB, n int64) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var got int64
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&got).Error)
		if got >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("fewer than %d sessions ever waited on a lock", n)
}

// lockedElsewhere reports whether another transaction holds the policy row.
func lockedElsewhere(t *testing.T, gdb *gorm.DB, id uint64) bool {
	t.Helper()
	probe := gdb.Begin()
	require.NoError(t, probe.Error)
	defer probe.Rollback()
	err := probe.Exec(`SELECT id FROM asset_access_policies WHERE id = ? FOR UPDATE NOWAIT`, id).Error
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return true
	}
	require.NoError(t, err)
	return false
}

func runAsync(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("operation did not finish")
		return nil
	}
}

func remainingPolicies(t *testing.T, gdb *gorm.DB) []uint64 {
	t.Helper()
	ids := []uint64{}
	require.NoError(t, gdb.Raw(`SELECT id FROM asset_access_policies ORDER BY id`).Scan(&ids).Error)
	return ids
}

func auditPolicyIDs(t *testing.T, gdb *gorm.DB, action, key string) []uint64 {
	t.Helper()
	var logs []models.AuditLog
	require.NoError(t, gdb.Where("action = ?", action).Find(&logs).Error)
	require.Len(t, logs, 1, action)
	var payload map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(logs[0].Payload, &payload))
	ids := []uint64{}
	require.NoError(t, json.Unmarshal(payload[key], &ids))
	return ids
}

// Each cascade locks its policy rows in ascending ID order before deleting
// them: while the highest overlapping policy (103, first in heap order) is
// held elsewhere, the waiting cascade already holds 101 and 102.
func TestPolicyCascade_LocksInIDOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(c *cascadeEnv) error
	}{
		{"account delete", (*cascadeEnv).deleteAccount},
		{"user delete", (*cascadeEnv).deleteUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCascadeEnv(t)
			hold := holdPolicy(t, c.gdb, 103)
			done := runAsync(func() error { return tc.run(c) })
			waitForLockWaiters(t, c.gdb, 1)
			require.True(t, lockedElsewhere(t, c.gdb, 101), "101 must be locked before waiting on 103")
			require.True(t, lockedElsewhere(t, c.gdb, 102), "102 must be locked before waiting on 103")
			require.NoError(t, hold.Commit().Error)
			require.NoError(t, waitDone(t, done))
		})
	}
}

// Account deletion and subject deletion cascading over the same policies
// both finish (no deadlock): the account delete, first in line, removes
// every policy on A; the user delete removes only U's remaining policy.
func TestPolicyCascade_AccountAndUserDeleteOverlap(t *testing.T) {
	c := newCascadeEnv(t)
	hold := holdPolicy(t, c.gdb, 103)
	accountDone := runAsync(c.deleteAccount)
	waitForLockWaiters(t, c.gdb, 1)
	userDone := runAsync(c.deleteUser)
	waitForLockWaiters(t, c.gdb, 2)
	require.NoError(t, hold.Commit().Error)
	require.NoError(t, waitDone(t, accountDone))
	require.NoError(t, waitDone(t, userDone))

	require.Equal(t, []uint64{106}, remainingPolicies(t, c.gdb))
	require.Equal(t, []uint64{101, 102, 103, 105}, auditPolicyIDs(t, c.gdb, "assets.cloud_account.delete", "deleted_policy_ids"))
	require.Equal(t, []uint64{104}, auditPolicyIDs(t, c.gdb, "user.delete", "policy_ids"))
}
