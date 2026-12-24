//go:build dbtest

package datapolicy_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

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
	gdb   *gorm.DB
	svc   *datapolicy.Service
	actor uint64
	key   uint64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "migrations"))
	t.Cleanup(td)
	actor := dbtest.SeedUser(t, gdb, "actor")
	key := dbtest.SeedCloudKey(t, gdb, "key")
	svc := datapolicy.NewService(datapolicy.NewRepo(gdb), account.NewRepo(gdb), scope.NewResolver(gdb), query.NewRepo(gdb), audit.NewRecorder(gdb))
	return &env{gdb: gdb, svc: svc, actor: actor.ID, key: key.ID}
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

// TestPolicy_CreateRacesAccountDelete pins the create/delete serialisation:
// whichever wins, no policy survives on a deleted account.
func TestPolicy_CreateRacesAccountDelete(t *testing.T) {
	e := newEnv(t)
	accounts := account.NewService(account.NewRepo(e.gdb), audit.NewRecorder(e.gdb), nil)
	sysCtx := scope.WithGrants(context.Background(), scope.System())
	subject := dbtest.SeedUser(t, e.gdb, "subject")

	refused := 0
	for i := 0; i < 20; i++ {
		acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "race-"+strconv.Itoa(i), "us-east-1")
		var wg sync.WaitGroup
		var createErr, deleteErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, createErr = e.svc.Create(context.Background(), e.actor, "", "", readInput("user", subject.ID, acc.ID))
		}()
		go func() {
			defer wg.Done()
			<-start
			_, deleteErr = accounts.Delete(sysCtx, e.actor, "", "", acc.ID)
		}()
		close(start)
		wg.Wait()
		require.NoError(t, deleteErr)
		if createErr != nil {
			requireCode(t, createErr, apperr.CodeDataPolicyTargetInvalid)
			refused++
		}
		var n int64
		require.NoError(t, e.gdb.Model(&models.AssetAccessPolicy{}).Where("cloud_account_id = ?", acc.ID).Count(&n).Error)
		require.Zero(t, n, "iteration %d: policy survived on a deleted account", i)
	}
	t.Logf("create refused in %d of 20 races", refused)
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
	res, err := e.svc.Preview(ctx, editor.ID, candidate)
	require.NoError(t, err)
	require.NotNil(t, res.Counts.Instance)
	require.Equal(t, int64(2), *res.Counts.Instance)
	require.NotNil(t, res.Counts.Database)
	require.Zero(t, *res.Counts.Database)
	require.Nil(t, res.Counts.Network)
	require.Nil(t, res.Counts.Firewall)

	// An editor without grants previews nothing.
	nobody := dbtest.SeedUser(t, e.gdb, "nobody")
	res, err = e.svc.Preview(ctx, nobody.ID, candidate)
	require.NoError(t, err)
	require.Zero(t, *res.Counts.Instance)

	// A candidate on B alone intersected with A-only editor counts zero.
	res, err = e.svc.Preview(ctx, editor.ID, readInput("", 0, b.ID))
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
	_, err = e.svc.Update(ctx, e.actor, "", "", p.ID, readInput("user", alice.ID, deadAcc.ID))
	requireCode(t, err, apperr.CodeDataPolicyTargetInvalid)
	_, err = e.svc.Update(ctx, e.actor, "", "", p.ID, readInput("role", deadRole.ID, acc.ID))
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
