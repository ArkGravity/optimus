//go:build dbtest

package datapolicy_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

type env struct {
	gdb     *gorm.DB
	svc     *datapolicy.Service
	counter *countingCounter
	actor   uint64
	key     uint64
}

// countingCounter wraps query.Repo and records how often Count ran.
type countingCounter struct {
	inner *query.Repo
	calls atomic.Int64
}

func (c *countingCounter) Count(ctx context.Context, fam scope.Family, gs ...scope.Grants) (int64, error) {
	c.calls.Add(1)
	return c.inner.Count(ctx, fam, gs...)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	t.Cleanup(td)
	actor := dbtest.SeedUser(t, gdb, "actor")
	key := dbtest.SeedCloudKey(t, gdb, "key")
	counter := &countingCounter{inner: query.NewRepo(gdb)}
	svc := datapolicy.NewService(datapolicy.NewRepo(gdb), account.NewRepo(gdb), scope.NewResolver(gdb), counter, audit.NewRecorder(gdb))
	return &env{gdb: gdb, svc: svc, counter: counter, actor: actor.ID, key: key.ID}
}

func u64(v uint64) *uint64 { return &v }

func requireCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "want biz error %d, got %v", code, err)
	require.Equal(t, code, be.Code, be.Message)
}

func readInput(subjectType string, subjectID, accountID uint64) datapolicy.PolicyInput {
	return datapolicy.PolicyInput{
		Name: "p", SubjectType: subjectType, SubjectID: subjectID, Kind: "resource_read",
		AccountMode: "one", CloudAccountID: u64(accountID), Families: []string{"instance"},
	}
}

func seedGroup(t *testing.T, gdb *gorm.DB, code string, members ...uint64) *models.UserGroup {
	t.Helper()
	g := &models.UserGroup{Code: code, Name: "group " + code}
	require.NoError(t, gdb.Create(g).Error)
	for _, m := range members {
		require.NoError(t, gdb.Create(&models.UserGroupMember{GroupID: g.ID, UserID: m}).Error)
	}
	return g
}

func seedRole(t *testing.T, gdb *gorm.DB, code string, users ...uint64) *models.Role {
	t.Helper()
	r := &models.Role{Code: code, Name: "role " + code}
	require.NoError(t, gdb.Create(r).Error)
	for _, u := range users {
		require.NoError(t, gdb.Create(&models.UserRole{UserID: u, RoleID: r.ID}).Error)
	}
	return r
}

// TestPolicy_CreateAndAccountDeleteSerialise fixes each lock order with a
// gate transaction that holds the account row: the operation queued first
// takes the account lock first once the gate commits. Whichever runs first,
// no policy survives on the deleted account.
func TestPolicy_CreateAndAccountDeleteSerialise(t *testing.T) {
	for _, createFirst := range []bool{true, false} {
		name := "delete first"
		if createFirst {
			name = "create first"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			accounts := account.NewService(account.NewRepo(e.gdb), audit.NewRecorder(e.gdb), nil)
			sysCtx := scope.WithGrants(context.Background(), scope.System())
			subject := dbtest.SeedUser(t, e.gdb, "subject")
			acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "race", "us-east-1")

			gate := holdRow(t, e.gdb, `SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE`, acc.ID)
			var created *datapolicy.PolicyView
			create := func() error {
				var err error
				created, err = e.svc.Create(context.Background(), e.actor, "", "", readInput("user", subject.ID, acc.ID))
				return err
			}
			del := func() error {
				_, err := accounts.Delete(sysCtx, e.actor, "", "", acc.ID)
				return err
			}
			first, second := del, create
			if createFirst {
				first, second = create, del
			}
			firstDone := runAsync(first)
			waitForLockWaiters(t, e.gdb, 1)
			secondDone := runAsync(second)
			waitForLockWaiters(t, e.gdb, 2)
			require.NoError(t, gate.Commit().Error)
			firstErr, secondErr := waitDone(t, firstDone), waitDone(t, secondDone)

			createErr, deleteErr := secondErr, firstErr
			if createFirst {
				createErr, deleteErr = firstErr, secondErr
			}
			require.NoError(t, deleteErr)
			deleted := auditPolicyIDs(t, e.gdb, "assets.cloud_account.delete", "deleted_policy_ids")
			if createFirst {
				// The view is built inside the creating transaction; the
				// delete that follows removes the new policy with the account.
				require.NoError(t, createErr)
				require.NotNil(t, created)
				require.Equal(t, acc.ID, *created.CloudAccountID)
				require.Equal(t, []uint64{created.ID}, deleted)
			} else {
				// Create re-checks the account after its lock wait.
				requireCode(t, createErr, apperr.CodeDataPolicyTargetInvalid)
				require.Empty(t, deleted)
				var n int64
				require.NoError(t, e.gdb.Model(&models.AuditLog{}).Where("action = ?", "data_policy.create").Count(&n).Error)
				require.Zero(t, n)
			}
			var n int64
			require.NoError(t, e.gdb.Model(&models.AssetAccessPolicy{}).Where("cloud_account_id = ?", acc.ID).Count(&n).Error)
			require.Zero(t, n, "policy survived on a deleted account")
		})
	}
}

// TestPreview_IntersectsEditorScope: the editor reads only account A, the
// candidate covers all accounts, so the preview counts only A's rows.
func TestPreview_IntersectsEditorScope(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := dbtest.SeedCloudAccount(t, e.gdb, e.key, "a", "us-east-1")
	b := dbtest.SeedCloudAccount(t, e.gdb, e.key, "b", "us-east-1")
	dbtest.SeedAWSInstance(t, e.gdb, a.ID, "us-east-1", "i-a1")
	dbtest.SeedAWSInstance(t, e.gdb, a.ID, "us-east-1", "i-a2")
	dbtest.SeedAWSInstance(t, e.gdb, b.ID, "us-east-1", "i-b1")

	editor := dbtest.SeedUser(t, e.gdb, "editor")
	_, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", editor.ID, a.ID))
	require.NoError(t, err)

	candidate := datapolicy.PolicyInput{Kind: "resource_read", AccountMode: "all", Families: []string{"instance", "database"}}
	res, err := e.svc.Preview(ctx, editor.ID, candidate, true)
	require.NoError(t, err)
	require.NotNil(t, res.Counts.Instance)
	require.Equal(t, int64(2), *res.Counts.Instance)
	require.NotNil(t, res.Counts.Database)
	require.Zero(t, *res.Counts.Database)
	require.Nil(t, res.Counts.Network)
	require.Nil(t, res.Counts.Firewall)

	// An editor without grants previews nothing.
	nobody := dbtest.SeedUser(t, e.gdb, "nobody")
	res, err = e.svc.Preview(ctx, nobody.ID, candidate, true)
	require.NoError(t, err)
	require.Zero(t, *res.Counts.Instance)

	// A candidate on B alone intersected with A-only editor counts zero.
	res, err = e.svc.Preview(ctx, editor.ID, readInput("", 0, b.ID), true)
	require.NoError(t, err)
	require.Zero(t, *res.Counts.Instance)
}

func TestEffective_ListsSources(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	other := dbtest.SeedUser(t, e.gdb, "other")
	grp := seedGroup(t, e.gdb, "dba", alice.ID)
	role := seedRole(t, e.gdb, "ops", alice.ID)
	deadGroup := seedGroup(t, e.gdb, "gone", alice.ID)

	direct, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.NoError(t, err)
	viaGroup, err := e.svc.Create(ctx, e.actor, "", "", readInput("group", grp.ID, acc.ID))
	require.NoError(t, err)
	viaRole, err := e.svc.Create(ctx, e.actor, "", "", datapolicy.PolicyInput{
		Name: "ops", SubjectType: "role", SubjectID: role.ID, Kind: "account_action",
		AccountMode: "all", ConfirmAllAccounts: true, Action: "operate",
	})
	require.NoError(t, err)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("user", other.ID, acc.ID))
	require.NoError(t, err)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("group", deadGroup.ID, acc.ID))
	require.NoError(t, err)
	// A soft-deleted group contributes nothing even with its rows left.
	require.NoError(t, e.gdb.Exec(`UPDATE user_groups SET deleted_at = now() WHERE id = ?`, deadGroup.ID).Error)

	got, err := e.svc.Effective(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, direct.ID, got[0].Policy.ID)
	require.Equal(t, "direct", got[0].Source)
	require.Equal(t, "alice", got[0].SourceName)
	require.Equal(t, viaGroup.ID, got[1].Policy.ID)
	require.Equal(t, "group", got[1].Source)
	require.Equal(t, "group dba", got[1].SourceName)
	require.Equal(t, viaRole.ID, got[2].Policy.ID)
	require.Equal(t, "role", got[2].Source)
	require.Equal(t, "role ops", got[2].SourceName)

	// Disabled users contribute nothing.
	require.NoError(t, e.gdb.Exec(`UPDATE users SET status = 'disabled' WHERE id = ?`, alice.ID).Error)
	got, err = e.svc.Effective(ctx, alice.ID)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = e.svc.Effective(ctx, 999999)
	requireCode(t, err, apperr.CodeNotFound)
}

func TestPolicy_CRUDAuditedWithoutConditions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1", "eu-west-1")
	acc2 := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc2", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	grp := seedGroup(t, e.gdb, "dba")

	in := datapolicy.PolicyInput{
		Name: "dba", Description: "db team", SubjectType: "user", SubjectID: alice.ID,
		Kind: "resource_read", AccountMode: "one", CloudAccountID: u64(acc.ID),
		Families: []string{"instance", "database"}, Regions: []string{"eu-west-1"},
		NamePattern: "secretpattern*", TagExact: map[string]string{"secretkey": "secretvalue"},
		TagPresent: []string{"secretpresent"},
	}
	created, err := e.svc.Create(ctx, e.actor, "1.2.3.4", "ua", in)
	require.NoError(t, err)
	require.Equal(t, "user", created.SubjectType)
	require.Equal(t, "alice", created.SubjectName)
	require.Equal(t, "acc", created.AccountName)
	require.Equal(t, []string{"database", "instance"}, created.Families)
	require.Equal(t, map[string]string{"secretkey": "secretvalue"}, created.TagExact)

	got, err := e.svc.Get(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, created.ID, got.ID)
	require.Equal(t, []string{"eu-west-1"}, got.Regions)

	// Region not enabled on the account.
	bad := in
	bad.Regions = []string{"ap-south-1"}
	_, err = e.svc.Create(ctx, e.actor, "", "", bad)
	requireCode(t, err, apperr.CodeValidation)

	// Retarget to another account and subject.
	upd := in
	upd.SubjectType, upd.SubjectID = "group", grp.ID
	upd.CloudAccountID = u64(acc2.ID)
	upd.Regions = []string{"us-east-1"}
	upd.ExpectedUpdatedAt = &created.UpdatedAt
	updated, err := e.svc.Update(ctx, e.actor, "", "", created.ID, upd)
	require.NoError(t, err)
	require.Equal(t, "group", updated.SubjectType)
	require.Equal(t, grp.ID, updated.SubjectID)
	require.Equal(t, acc2.ID, *updated.CloudAccountID)

	list, err := e.svc.List(ctx, datapolicy.ListQuery{SubjectType: "group", SubjectID: grp.ID})
	require.NoError(t, err)
	require.Len(t, list, 1)
	list, err = e.svc.List(ctx, datapolicy.ListQuery{AccountID: acc.ID})
	require.NoError(t, err)
	require.Empty(t, list)
	list, err = e.svc.List(ctx, datapolicy.ListQuery{Kind: "account_action"})
	require.NoError(t, err)
	require.Empty(t, list)

	require.NoError(t, e.svc.Delete(ctx, e.actor, "", "", created.ID))
	_, err = e.svc.Get(ctx, created.ID)
	requireCode(t, err, apperr.CodeNotFound)
	requireCode(t, e.svc.Delete(ctx, e.actor, "", "", created.ID), apperr.CodeNotFound)
	_, err = e.svc.Update(ctx, e.actor, "", "", created.ID, upd)
	requireCode(t, err, apperr.CodeNotFound)

	var logs []models.AuditLog
	require.NoError(t, e.gdb.Where("target_type = ? AND target_id = ?", "data_policy", strconv.FormatUint(created.ID, 10)).
		Order("id ASC").Find(&logs).Error)
	require.Len(t, logs, 3)
	require.Equal(t, "data_policy.create", logs[0].Action)
	require.Equal(t, "data_policy.update", logs[1].Action)
	require.Equal(t, "data_policy.delete", logs[2].Action)
	for _, l := range logs {
		raw := string(l.Payload)
		for _, secret := range []string{"secretpattern", "secretkey", "secretvalue", "secretpresent", "eu-west-1"} {
			require.NotContains(t, raw, secret)
		}
		var payload map[string]any
		require.NoError(t, json.Unmarshal(l.Payload, &payload))
		if after, ok := payload["after"].(map[string]any); ok {
			require.Contains(t, payload, "before")
			payload = after
		}
		require.Equal(t, "resource_read", payload["kind"])
		require.Contains(t, payload, "subject")
		require.Contains(t, payload, "target")
	}
	require.Equal(t, "1.2.3.4", logs[0].IP)
}

// TestPolicy_UpdateRejectsStaleVersion: two editors open the same version and
// save different fields in turn. The second save carries the stale version,
// fails with 46103, and the first editor's change survives.
func TestPolicy_UpdateRejectsStaleVersion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	created, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.NoError(t, err)

	// Both editors open the same version (as the form does through Get).
	opened, err := e.svc.Get(ctx, created.ID)
	require.NoError(t, err)
	formA := readInput("user", alice.ID, acc.ID)
	formA.ExpectedUpdatedAt = &opened.UpdatedAt
	formB := formA

	formA.Name = "renamed by A"
	savedA, err := e.svc.Update(ctx, e.actor, "", "", created.ID, formA)
	require.NoError(t, err)
	require.Equal(t, "renamed by A", savedA.Name)

	formB.Description = "described by B"
	_, err = e.svc.Update(ctx, e.actor, "", "", created.ID, formB)
	requireCode(t, err, apperr.CodeDataPolicyVersionConflict)

	got, err := e.svc.Get(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed by A", got.Name)
	require.Empty(t, got.Description)

	// The version A's save returned is current, so B can save after reloading.
	formB.Name = got.Name
	formB.ExpectedUpdatedAt = &got.UpdatedAt
	savedB, err := e.svc.Update(ctx, e.actor, "", "", created.ID, formB)
	require.NoError(t, err)
	require.Equal(t, "renamed by A", savedB.Name)
	require.Equal(t, "described by B", savedB.Description)

	// Update requires a version.
	formB.ExpectedUpdatedAt = nil
	_, err = e.svc.Update(ctx, e.actor, "", "", created.ID, formB)
	requireCode(t, err, apperr.CodeValidation)

	var n int64
	require.NoError(t, e.gdb.Model(&models.AuditLog{}).Where("action = ? AND target_id = ?", "data_policy.update", strconv.FormatUint(created.ID, 10)).Count(&n).Error)
	require.Equal(t, int64(2), n, "the refused save writes no audit event")
}

func TestPolicy_SubjectAndTargetMustBeLive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	disabled := dbtest.SeedUser(t, e.gdb, "disabled")
	require.NoError(t, e.gdb.Exec(`UPDATE users SET status = 'disabled' WHERE id = ?`, disabled.ID).Error)
	gone := dbtest.SeedUser(t, e.gdb, "gone")
	require.NoError(t, e.gdb.Delete(&models.User{}, gone.ID).Error)
	deadGroup := seedGroup(t, e.gdb, "dead")
	require.NoError(t, e.gdb.Delete(&models.UserGroup{}, deadGroup.ID).Error)
	deadRole := seedRole(t, e.gdb, "dead")
	require.NoError(t, e.gdb.Delete(&models.Role{}, deadRole.ID).Error)
	deadAcc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "dead", "us-east-1")
	require.NoError(t, e.gdb.Delete(&models.CloudAccount{}, deadAcc.ID).Error)

	_, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", gone.ID, acc.ID))
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("user", 999999, acc.ID))
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("group", deadGroup.ID, acc.ID))
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("role", deadRole.ID, acc.ID))
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, deadAcc.ID))
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, 999999))
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)

	// Disabled users remain valid subjects.
	_, err = e.svc.Create(ctx, e.actor, "", "", readInput("user", disabled.ID, acc.ID))
	require.NoError(t, err)

	// Retargeting onto a deleted account is refused and leaves the row as is.
	p, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.NoError(t, err)
	toDead := readInput("user", alice.ID, deadAcc.ID)
	toDead.ExpectedUpdatedAt = &p.UpdatedAt
	_, err = e.svc.Update(ctx, e.actor, "", "", p.ID, toDead)
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	toDeadRole := readInput("role", deadRole.ID, acc.ID)
	toDeadRole.ExpectedUpdatedAt = &p.UpdatedAt
	_, err = e.svc.Update(ctx, e.actor, "", "", p.ID, toDeadRole)
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	again, err := e.svc.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, acc.ID, *again.CloudAccountID)
	require.Equal(t, "user", again.SubjectType)
}

func TestOptions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "zeta", "us-east-1")
	dead := dbtest.SeedCloudAccount(t, e.gdb, e.key, "alpha", "us-east-1")
	require.NoError(t, e.gdb.Delete(&models.CloudAccount{}, dead.ID).Error)
	accs, err := e.svc.AccountOptions(ctx)
	require.NoError(t, err)
	require.Len(t, accs, 1)
	require.Equal(t, acc.ID, accs[0].ID)
	require.Equal(t, "aws", accs[0].Provider)
	require.Equal(t, []string{"us-east-1"}, accs[0].EnabledRegions)

	dbtest.SeedUser(t, e.gdb, "alice")
	dbtest.SeedUser(t, e.gdb, "al_ice")
	subs, err := e.svc.SubjectOptions(ctx, "user", "al_")
	require.NoError(t, err)
	require.Len(t, subs, 1) // `_` matches literally
	require.Equal(t, "al_ice", subs[0].Name)
	seedGroup(t, e.gdb, "dba")
	subs, err = e.svc.SubjectOptions(ctx, "group", "")
	require.NoError(t, err)
	require.Len(t, subs, 1)
	seedRole(t, e.gdb, "ops")
	subs, err = e.svc.SubjectOptions(ctx, "role", "ops")
	require.NoError(t, err)
	require.Len(t, subs, 1)
	_, err = e.svc.SubjectOptions(ctx, "team", "")
	requireCode(t, err, apperr.CodeValidation)
}

// Without assets:resource:read the preview reveals nothing: every requested
// family counts zero and no count query runs.
func TestPreview_WithoutAssetReadCountsNothing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := dbtest.SeedCloudAccount(t, e.gdb, e.key, "a", "us-east-1")
	dbtest.SeedAWSInstance(t, e.gdb, a.ID, "us-east-1", "i-a1")
	editor := dbtest.SeedUser(t, e.gdb, "editor")
	_, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", editor.ID, a.ID))
	require.NoError(t, err)

	candidate := datapolicy.PolicyInput{Kind: "resource_read", AccountMode: "all", Families: []string{"instance", "network"}}
	res, err := e.svc.Preview(ctx, editor.ID, candidate, false)
	require.NoError(t, err)
	require.Zero(t, *res.Counts.Instance)
	require.Zero(t, *res.Counts.Network)
	require.Nil(t, res.Counts.Database)
	require.Zero(t, e.counter.calls.Load())

	res, err = e.svc.Preview(ctx, editor.ID, candidate, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), *res.Counts.Instance)
}

// An account_action preview on one account checks it like save does.
func TestPreview_AccountActionChecksAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dead := dbtest.SeedCloudAccount(t, e.gdb, e.key, "dead", "us-east-1")
	require.NoError(t, e.gdb.Delete(&models.CloudAccount{}, dead.ID).Error)
	disabled := dbtest.SeedCloudAccount(t, e.gdb, e.key, "disabled", "us-east-1")
	require.NoError(t, e.gdb.Model(&models.CloudAccount{}).Where("id = ?", disabled.ID).Update("enabled", false).Error)
	in := func(id uint64) datapolicy.PolicyInput {
		return datapolicy.PolicyInput{Kind: "account_action", AccountMode: "one", CloudAccountID: u64(id), Action: "operate"}
	}
	_, err := e.svc.Preview(ctx, e.actor, in(dead.ID), true)
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	_, err = e.svc.Preview(ctx, e.actor, in(999999), true)
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	res, err := e.svc.Preview(ctx, e.actor, in(disabled.ID), true)
	require.NoError(t, err)
	require.Equal(t, datapolicy.PreviewCounts{}, res.Counts)
}

// Effective drops exactly what the Resolver drops and reports the regions
// still in effect.
func TestEffective_MatchesResolver(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "r1", "r2", "r3")
	gone := dbtest.SeedCloudAccount(t, e.gdb, e.key, "gone", "r1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")

	regional := readInput("user", alice.ID, acc.ID)
	regional.Regions = []string{"r1", "r2"}
	pRegional, err := e.svc.Create(ctx, e.actor, "", "", regional)
	require.NoError(t, err)
	pWhole, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.NoError(t, err)
	pGone, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, gone.ID))
	require.NoError(t, err)
	// A leftover policy on a soft-deleted account (bypassing the account
	// delete path) grants nothing.
	require.NoError(t, e.gdb.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, gone.ID).Error)

	resolver := scope.NewResolver(e.gdb)
	check := func(t *testing.T, wantRegions map[uint64][]string) {
		t.Helper()
		got, err := e.svc.Effective(ctx, alice.ID)
		require.NoError(t, err)
		gotRegions := map[uint64][]string{}
		for _, g := range got {
			gotRegions[g.Policy.ID] = g.Policy.Regions
			require.Equal(t, "direct", g.Source)
		}
		require.Equal(t, wantRegions, gotRegions)
		grants, err := resolver.Resolve(ctx, nil, alice.ID)
		require.NoError(t, err)
		ids := map[uint64]bool{}
		for _, r := range grants.Read {
			ids[r.PolicyID] = true
		}
		require.Len(t, ids, len(got))
		for id := range gotRegions {
			require.True(t, ids[id], "policy %d listed but not resolved", id)
		}
		require.NotContains(t, gotRegions, pGone.ID)
	}

	check(t, map[uint64][]string{pRegional.ID: {"r1", "r2"}, pWhole.ID: {}})

	// Partial removal: the removed region is no longer shown.
	require.NoError(t, e.gdb.Exec(`UPDATE cloud_accounts SET enabled_regions = '{r1,r3}' WHERE id = ?`, acc.ID).Error)
	check(t, map[uint64][]string{pRegional.ID: {"r1"}, pWhole.ID: {}})

	// Full removal: the region-limited policy matches nothing and is dropped.
	require.NoError(t, e.gdb.Exec(`UPDATE cloud_accounts SET enabled_regions = '{r3}' WHERE id = ?`, acc.ID).Error)
	check(t, map[uint64][]string{pWhole.ID: {}})
}

func TestList_RejectsIDsBeyondBigint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	huge := uint64(math.MaxInt64) + 1
	_, err := e.svc.List(ctx, datapolicy.ListQuery{AccountID: huge})
	requireCode(t, err, apperr.CodeValidation)
	_, err = e.svc.List(ctx, datapolicy.ListQuery{SubjectType: "user", SubjectID: huge})
	requireCode(t, err, apperr.CodeValidation)
	_, err = e.svc.Get(ctx, huge)
	requireCode(t, err, apperr.CodeNotFound)
	_, err = e.svc.Effective(ctx, huge)
	requireCode(t, err, apperr.CodeNotFound)
}

// waitForLockWaiter blocks until another session waits on a row lock.
func waitForLockWaiter(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var n int64
		require.NoError(t, gdb.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n).Error)
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("update never blocked on the held lock")
}

// retargetEnv seeds accounts A < B < C, users alice and bob, and a policy on
// A for alice.
type retargetEnv struct {
	*env
	a, b, c   *models.CloudAccount
	alice     *models.User
	bob       *models.User
	policyID  uint64
	version   time.Time
	retargetB datapolicy.PolicyInput
}

func newRetargetEnv(t *testing.T) *retargetEnv {
	e := newEnv(t)
	r := &retargetEnv{env: e}
	r.a = dbtest.SeedCloudAccount(t, e.gdb, e.key, "a", "us-east-1")
	r.b = dbtest.SeedCloudAccount(t, e.gdb, e.key, "b", "us-east-1")
	r.c = dbtest.SeedCloudAccount(t, e.gdb, e.key, "c", "us-east-1")
	r.alice = dbtest.SeedUser(t, e.gdb, "alice")
	r.bob = dbtest.SeedUser(t, e.gdb, "bob")
	p, err := e.svc.Create(context.Background(), e.actor, "", "", readInput("user", r.alice.ID, r.a.ID))
	require.NoError(t, err)
	r.policyID = p.ID
	r.version = p.UpdatedAt
	r.retargetB = readInput("user", r.alice.ID, r.b.ID)
	return r
}

// runBlocked starts Update while hold keeps a row locked, waits until Update
// waits on that lock, then runs release on hold and commits.
func (r *retargetEnv) runBlocked(t *testing.T, lockSQL string, lockID uint64, in datapolicy.PolicyInput, release func(hold *gorm.DB)) (*datapolicy.PolicyView, error) {
	t.Helper()
	hold := r.gdb.Begin()
	require.NoError(t, hold.Error)
	require.NoError(t, hold.Exec(lockSQL, lockID).Error)
	type result struct {
		v   *datapolicy.PolicyView
		err error
	}
	done := make(chan result, 1)
	in.ExpectedUpdatedAt = &r.version
	go func() {
		v, err := r.svc.Update(context.Background(), r.actor, "", "", r.policyID, in)
		done <- result{v, err}
	}()
	waitForLockWaiter(t, r.gdb)
	release(hold)
	require.NoError(t, hold.Commit().Error)
	res := <-done
	return res.v, res.err
}

func (r *retargetEnv) policyAccount(t *testing.T) *uint64 {
	t.Helper()
	var p models.AssetAccessPolicy
	if err := r.gdb.First(&p, r.policyID).Error; err != nil {
		return nil
	}
	return p.CloudAccountID
}

// The new target account is deleted while Update waits for its lock: the
// post-lock re-check refuses with 46101 and the policy stays on A.
func TestRetarget_NewAccountDeletedConcurrently(t *testing.T) {
	r := newRetargetEnv(t)
	_, err := r.runBlocked(t, `SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE`, r.b.ID, r.retargetB, func(hold *gorm.DB) {
		require.NoError(t, hold.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, r.b.ID).Error)
	})
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	require.Equal(t, r.a.ID, *r.policyAccount(t))
}

// The old target account is deleted (with its policies) while Update waits
// for its lock: the policy row is gone, so Update is not-found and nothing
// is recreated on B.
func TestRetarget_OldAccountDeletedConcurrently(t *testing.T) {
	r := newRetargetEnv(t)
	_, err := r.runBlocked(t, `SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE`, r.a.ID, r.retargetB, func(hold *gorm.DB) {
		require.NoError(t, hold.Exec(`DELETE FROM asset_access_policies WHERE cloud_account_id = ?`, r.a.ID).Error)
		require.NoError(t, hold.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, r.a.ID).Error)
	})
	requireCode(t, err, apperr.CodeNotFound)
	require.Nil(t, r.policyAccount(t))
	var n int64
	require.NoError(t, r.gdb.Model(&models.AssetAccessPolicy{}).Count(&n).Error)
	require.Zero(t, n)
}

// The new subject is soft-deleted while Update waits for its share lock:
// 46102 and the policy keeps its subject.
func TestRetarget_SubjectDeletedConcurrently(t *testing.T) {
	r := newRetargetEnv(t)
	in := readInput("user", r.bob.ID, r.a.ID)
	_, err := r.runBlocked(t, `SELECT id FROM users WHERE id = ? FOR NO KEY UPDATE`, r.bob.ID, in, func(hold *gorm.DB) {
		require.NoError(t, hold.Exec(`DELETE FROM asset_access_policies WHERE user_id = ?`, r.bob.ID).Error)
		require.NoError(t, hold.Exec(`UPDATE users SET deleted_at = now() WHERE id = ?`, r.bob.ID).Error)
	})
	requireCode(t, err, apperr.CodeDataPolicySubjectInvalid)
	var p models.AssetAccessPolicy
	require.NoError(t, r.gdb.First(&p, r.policyID).Error)
	require.Equal(t, r.alice.ID, *p.UserID)
}

// The policy moves to C between Update's read and its row lock: Update
// retries with the new old-target and succeeds; the audit "before" is C.
func TestRetarget_RetriesWhenTargetMoves(t *testing.T) {
	r := newRetargetEnv(t)
	v, err := r.runBlocked(t, `SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE`, r.b.ID, r.retargetB, func(hold *gorm.DB) {
		require.NoError(t, hold.Exec(`UPDATE asset_access_policies SET cloud_account_id = ? WHERE id = ?`, r.c.ID, r.policyID).Error)
	})
	require.NoError(t, err)
	require.Equal(t, r.b.ID, *v.CloudAccountID)
	require.Equal(t, r.b.ID, *r.policyAccount(t))
	var logs []models.AuditLog
	require.NoError(t, r.gdb.Where("action = ? AND target_id = ?", "data_policy.update", strconv.FormatUint(r.policyID, 10)).Find(&logs).Error)
	require.Len(t, logs, 1)
	var payload struct {
		Before struct {
			Target struct {
				CloudAccountID uint64 `json:"cloud_account_id"`
			} `json:"target"`
		} `json:"before"`
	}
	require.NoError(t, json.Unmarshal(logs[0].Payload, &payload))
	require.Equal(t, r.c.ID, payload.Before.Target.CloudAccountID)
}

// failViewReads makes every policy view read fail while on is set.
func failViewReads(t *testing.T, gdb *gorm.DB) *atomic.Bool {
	t.Helper()
	var on atomic.Bool
	require.NoError(t, gdb.Callback().Row().Before("gorm:row").Register("test:fail_view_reads", func(tx *gorm.DB) {
		if on.Load() && strings.Contains(tx.Statement.SQL.String(), "AS subject_name") {
			_ = tx.AddError(errors.New("injected view read failure"))
		}
	}))
	return &on
}

// An id-only write never reads the view and commits; a write that needs the
// view rolls back with its audit when the read fails.
func TestPolicy_ViewReadOnlyWhenNeeded(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	fail := failViewReads(t, e.gdb)
	fail.Store(true)

	_, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.Error(t, err)
	var n int64
	require.NoError(t, e.gdb.Model(&models.AssetAccessPolicy{}).Count(&n).Error)
	require.Zero(t, n, "a failed view read must roll the create back")
	require.NoError(t, e.gdb.Model(&models.AuditLog{}).Where("target_type = ?", "data_policy").Count(&n).Error)
	require.Zero(t, n)

	created, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID), datapolicy.IDOnlyResponse())
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	var stored models.AssetAccessPolicy
	require.NoError(t, e.gdb.First(&stored, created.ID).Error)
	upd := readInput("user", alice.ID, acc.ID)
	upd.Name = "renamed"
	upd.ExpectedUpdatedAt = &stored.UpdatedAt
	updated, err := e.svc.Update(ctx, e.actor, "", "", created.ID, upd, datapolicy.IDOnlyResponse())
	require.NoError(t, err)
	require.Equal(t, created.ID, updated.ID)

	fail.Store(false)
	got, err := e.svc.Get(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", got.Name)
	require.NoError(t, e.gdb.Model(&models.AuditLog{}).Where("target_type = ?", "data_policy").Count(&n).Error)
	require.Equal(t, int64(2), n)
}

// TestPolicyUpdateViewRollback: when the full-view read inside an update
// fails, the update rolls back entirely: the name, the version (updated_at)
// and the audit trail stay as they were.
func TestPolicyUpdateViewRollback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	created, err := e.svc.Create(ctx, e.actor, "", "", readInput("user", alice.ID, acc.ID))
	require.NoError(t, err)
	var before models.AssetAccessPolicy
	require.NoError(t, e.gdb.First(&before, created.ID).Error)
	audits := func() int64 {
		var n int64
		require.NoError(t, e.gdb.Model(&models.AuditLog{}).Where("target_type = ?", "data_policy").Count(&n).Error)
		return n
	}
	auditsBefore := audits()

	fail := failViewReads(t, e.gdb)
	fail.Store(true)
	upd := readInput("user", alice.ID, acc.ID)
	upd.Name = "renamed"
	upd.ExpectedUpdatedAt = &before.UpdatedAt
	_, err = e.svc.Update(ctx, e.actor, "", "", created.ID, upd)
	require.Error(t, err)
	fail.Store(false)

	var after models.AssetAccessPolicy
	require.NoError(t, e.gdb.First(&after, created.ID).Error)
	require.Equal(t, before.Name, after.Name)
	require.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "version unchanged")
	require.Equal(t, auditsBefore, audits())

	// The editor's version is still current, so a retry succeeds.
	updated, err := e.svc.Update(ctx, e.actor, "", "", created.ID, upd)
	require.NoError(t, err)
	require.Equal(t, "renamed", updated.Name)
	require.Equal(t, auditsBefore+1, audits())
}
