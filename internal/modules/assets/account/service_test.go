//go:build dbtest

package account

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/advisorylock"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials/cloudkey"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

type fakeAudit struct {
	mu     sync.Mutex
	events []audit.Event
	err    error
}

func (f *fakeAudit) Record(_ context.Context, event audit.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	return f.err
}

// WithTx returns the real recorder bound to tx: transactional events (account
// delete) land in audit_logs, not in events.
func (f *fakeAudit) WithTx(tx *gorm.DB) *audit.Recorder { return audit.NewRecorder(tx) }

func (f *fakeAudit) snapshot() []audit.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]audit.Event(nil), f.events...)
}

type unusedCipher struct{}

func (unusedCipher) Seal([]byte) ([]byte, error) { return nil, errors.New("unused") }
func (unusedCipher) Open([]byte) ([]byte, error) { return nil, errors.New("unused") }

func setupSvc(t *testing.T) (*Service, *Repo, *fakeAudit, *models.CredentialCloudKey) {
	t.Helper()
	repo, gdb := setupRepo(t)
	recorder := &fakeAudit{}
	cloudKey := dbtest.SeedCloudKey(t, gdb, "ck-"+t.Name())
	// Actor 7 must exist: transactional audit rows reference users.
	require.NoError(t, gdb.Create(&models.User{ID: 7, Username: "actor-7", Email: "actor-7@example.test", PasswordHash: "unused"}).Error)
	return NewService(repo, recorder, nil), repo, recorder, cloudKey
}

func requireBizCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	var bizErr *apperr.BizError
	require.Error(t, err)
	require.True(t, errors.As(err, &bizErr))
	require.Equal(t, code, bizErr.Code)
}

func parseTargetID(t *testing.T, value string) uint64 {
	t.Helper()
	id, err := strconv.ParseUint(value, 10, 64)
	require.NoError(t, err)
	return id
}

func TestService_Create_ValidatesProvider(t *testing.T) {
	svc, _, _, cloudKey := setupSvc(t)
	_, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "azure", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	requireBizCode(t, err, errs.CodeAssetsProviderUnsupported)
}

func TestService_Create_ValidatesRegion(t *testing.T) {
	svc, _, _, cloudKey := setupSvc(t)
	_, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"US_EAST_1"},
	})
	requireBizCode(t, err, errs.CodeAssetsRegionInvalid)
	_, err = svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{},
	})
	requireBizCode(t, err, errs.CodeAssetsRegionInvalid)
}

func TestService_Create_ChecksCloudKeyExists(t *testing.T) {
	repo, gdb := setupRepo(t)
	recorder := &fakeAudit{}
	svc := NewService(repo, recorder, nil)
	cloudKey := dbtest.SeedCloudKey(t, gdb, "missing-reference")
	require.NoError(t, gdb.Delete(cloudKey).Error)
	_, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	requireBizCode(t, err, errs.CodeAssetsCloudKeyNotFound)
}

func TestService_Create_NameConflict(t *testing.T) {
	svc, _, _, cloudKey := setupSvc(t)
	req := CreateRequest{Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"}}
	_, err := svc.Create(sysCtx(), 7, "", "", req)
	require.NoError(t, err)
	_, err = svc.Create(sysCtx(), 7, "", "", req)
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNameConflict)
}

// An explicit enabled=false is persisted and reported; omitting it keeps
// the default true.
func TestService_Create_PersistsEnabled(t *testing.T) {
	svc, repo, _, cloudKey := setupSvc(t)
	disabled := false
	for name, tc := range map[string]struct {
		enabled *bool
		want    bool
	}{"explicit false": {&disabled, false}, "omitted": {nil, true}} {
		t.Run(name, func(t *testing.T) {
			detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
				Name: "acct-" + strings.ReplaceAll(name, " ", "-"), Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"}, Enabled: tc.enabled,
			})
			require.NoError(t, err)
			require.Equal(t, tc.want, detail.Enabled, "response")
			var stored bool
			require.NoError(t, repo.DB().Raw("SELECT enabled FROM cloud_accounts WHERE id = ?", detail.ID).Scan(&stored).Error)
			require.Equal(t, tc.want, stored, "persisted")
		})
	}
}

func TestService_Create_WritesAudit(t *testing.T) {
	svc, _, recorder, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "10.0.0.1", "test-agent", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	events := recorder.snapshot()
	require.Len(t, events, 1)
	require.Equal(t, "assets.cloud_account.create", events[0].Action)
	require.Equal(t, "cloud_account", events[0].TargetType)
	require.Equal(t, detail.ID, parseTargetID(t, events[0].TargetID))
	require.Equal(t, uint64(7), *events[0].UserID)
	require.Equal(t, "10.0.0.1", events[0].IP)
	require.Equal(t, "test-agent", events[0].UserAgent)
	payload := events[0].Payload.(map[string]any)
	require.Equal(t, "prod", payload["name"])
	require.Equal(t, "aws", payload["provider"])
	require.Equal(t, cloudKey.ID, payload["cloudkey_id"])
	require.Equal(t, []string{"us-east-1"}, payload["regions"])
	require.True(t, detail.Enabled)
}

func TestCloudKeyCreateAndDeleteSerializeWithoutDanglingReference(t *testing.T) {
	repo, gdb := setupRepo(t)
	require.NoError(t, gdb.Create(&models.User{
		ID: 7, Username: "lifecycle-actor", Email: "lifecycle@example.com", PasswordHash: "unused",
	}).Error)
	key := dbtest.SeedCloudKey(t, gdb, "lifecycle-key")
	cloudKeySvc := cloudkey.NewService(cloudkey.NewRepo(gdb), unusedCipher{}, audit.NewRecorder(gdb))
	cloudKeySvc.SetAccountsInUseCounter(repo)
	accountSvc := NewService(repo, &fakeAudit{}, nil)
	ctx, cancel := context.WithTimeout(sysCtx(), 10*time.Second)
	defer cancel()

	lockReady := make(chan struct{})
	releaseLock := make(chan struct{})
	lockDone := make(chan error, 1)
	go func() {
		lockDone <- gdb.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := advisorylock.LockCloudKey(ctx, tx, key.ID); err != nil {
				return err
			}
			close(lockReady)
			select {
			case <-releaseLock:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-lockReady:
	case <-ctx.Done():
		t.Fatal("timed out acquiring lifecycle test lock")
	}

	createStarted := make(chan struct{})
	createDone := make(chan error, 1)
	go func() {
		close(createStarted)
		_, err := accountSvc.Create(ctx, 7, "", "", CreateRequest{
			Name: "concurrent", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"},
		})
		createDone <- err
	}()
	deleteStarted := make(chan struct{})
	deleteDone := make(chan error, 1)
	go func() {
		close(deleteStarted)
		deleteDone <- cloudKeySvc.Delete(ctx, 7, "", "", key.ID)
	}()
	<-createStarted
	<-deleteStarted

	select {
	case err := <-createDone:
		t.Fatalf("account create bypassed lifecycle lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case err := <-deleteDone:
		t.Fatalf("cloud key delete bypassed lifecycle lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseLock)
	require.NoError(t, <-lockDone)
	createErr := <-createDone
	deleteErr := <-deleteDone

	keyAlive, err := cloudKeySvc.Exists(ctx, key.ID)
	require.NoError(t, err)
	accountCount, err := repo.CountByCloudKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.False(t, !keyAlive && accountCount > 0, "live account must never reference a deleted cloud key")
	if createErr == nil {
		requireBizCode(t, deleteErr, errs.CodeAssetsCloudAccountInUse)
		require.True(t, keyAlive)
		require.EqualValues(t, 1, accountCount)
	} else {
		requireBizCode(t, createErr, errs.CodeAssetsCloudKeyNotFound)
		require.NoError(t, deleteErr)
		require.False(t, keyAlive)
		require.Zero(t, accountCount)
	}
}

func TestService_Update_RegionShrinkageCascades(t *testing.T) {
	svc, repo, _, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID,
		EnabledRegions: []string{"us-east-1", "us-west-2"},
	})
	require.NoError(t, err)
	seedResourceSet(t, repo.DB(), detail.ID, "us-east-1", "service-east")
	seedResourceSet(t, repo.DB(), detail.ID, "us-west-2", "service-west")

	updated, err := svc.Update(sysCtx(), 7, "", "", detail.ID, UpdateRequest{
		EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"us-east-1"}, updated.EnabledRegions)
	var alive []models.AWSInstance
	require.NoError(t, repo.DB().Where("cloud_account_id = ?", detail.ID).Find(&alive).Error)
	require.Len(t, alive, 1)
	require.Equal(t, "us-east-1", alive[0].Region)
	for _, model := range []any{&models.AWSVPC{}, &models.AWSSubnet{}, &models.AWSDatabase{}} {
		var count int64
		require.NoError(t, repo.DB().Model(model).Where("cloud_account_id = ?", detail.ID).Count(&count).Error)
		require.EqualValues(t, 1, count)
	}
}

func TestService_Delete_CascadesAllRegions(t *testing.T) {
	svc, repo, _, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID,
		EnabledRegions: []string{"us-east-1", "us-west-2"},
	})
	require.NoError(t, err)
	seedResourceSet(t, repo.DB(), detail.ID, "us-east-1", "delete-east")
	seedResourceSet(t, repo.DB(), detail.ID, "us-west-2", "delete-west")

	cascaded, err := svc.Delete(sysCtx(), 7, "delete-ip", "delete-ua", detail.ID)
	require.NoError(t, err)
	require.EqualValues(t, 8, cascaded)
	_, err = repo.FindByID(sysCtx(), detail.ID)
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	var event models.AuditLog
	require.NoError(t, repo.DB().Where("action = ?", "assets.cloud_account.delete").First(&event).Error)
	require.Equal(t, "cloud_account", event.TargetType)
	require.Equal(t, detail.ID, parseTargetID(t, event.TargetID))
	require.Equal(t, uint64(7), *event.UserID)
	require.Equal(t, "delete-ip", event.IP)
	require.Equal(t, "delete-ua", event.UserAgent)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(event.Payload, &payload))
	require.Equal(t, "prod", payload["name"])
	require.EqualValues(t, 8, payload["cascaded_resources_count"])
}

func TestService_GetListUpdateAndNoop(t *testing.T) {
	svc, _, recorder, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 9, "ip", "ua", CreateRequest{
		Name: "before", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	got, err := svc.Get(sysCtx(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, "before", got.Name)
	listed, err := svc.List(sysCtx(), ListQuery{})
	require.NoError(t, err)
	require.Len(t, listed.Items, 1)
	require.Equal(t, cloudKey.Name, listed.Items[0].CloudKeyName)

	name, description, enabled := "after", "desc", false
	updated, err := svc.Update(sysCtx(), 9, "update-ip", "update-ua", detail.ID, UpdateRequest{
		Name: &name, Description: &description, Enabled: &enabled, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	require.Equal(t, "after", updated.Name)
	require.False(t, updated.Enabled)
	events := recorder.snapshot()
	updateEvent := events[len(events)-1]
	require.Equal(t, "assets.cloud_account.update", updateEvent.Action)
	require.Equal(t, "cloud_account", updateEvent.TargetType)
	require.Equal(t, detail.ID, parseTargetID(t, updateEvent.TargetID))
	require.Equal(t, uint64(9), *updateEvent.UserID)
	require.Equal(t, "update-ip", updateEvent.IP)
	require.Equal(t, "update-ua", updateEvent.UserAgent)
	require.Equal(t, []string{"description", "enabled", "name"}, updateEvent.Payload.(map[string]any)["changed_fields"])

	before := len(events)
	_, err = svc.Update(sysCtx(), 9, "ip", "ua", detail.ID, UpdateRequest{EnabledRegions: []string{"us-east-1"}})
	require.NoError(t, err)
	require.Len(t, recorder.snapshot(), before, "equal regions must be a no-op")
}

func TestService_Create_PropagatesCloudKeyMetadataLookupError(t *testing.T) {
	repo, gdb := setupRepo(t)
	require.NoError(t, gdb.Migrator().DropTable(&models.CredentialCloudKey{}))
	svc := NewService(repo, &fakeAudit{}, nil)
	_, err := svc.Create(sysCtx(), 1, "", "", CreateRequest{Name: "prod", Provider: "aws", CloudKeyID: 42, EnabledRegions: []string{"us-east-1"}})
	require.Error(t, err)
}

func TestService_RecordSyncTriggerAudit(t *testing.T) {
	svc, _, recorder, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	actor := uint64(11)
	svc.RecordSyncTrigger(sysCtx(), &actor, "sync-ip", "sync-ua", detail.ID)
	event := recorder.snapshot()[1]
	require.Equal(t, "assets.cloud_account.sync_trigger", event.Action)
	require.Equal(t, "cloud_account", event.TargetType)
	require.Equal(t, detail.ID, parseTargetID(t, event.TargetID))
	require.Equal(t, actor, *event.UserID)
	require.Equal(t, "sync-ip", event.IP)
	require.Equal(t, "sync-ua", event.UserAgent)
	require.Equal(t, "manual", event.Payload.(map[string]any)["trigger"])
}

func TestService_Delete_RollsBackWhenCascadeFails(t *testing.T) {
	svc, repo, _, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "rollback", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	dbtest.SeedAWSInstance(t, repo.DB(), detail.ID, "us-east-1", "i-rollback")
	require.NoError(t, repo.DB().Migrator().DropTable(&models.AWSVPC{}))
	_, err = svc.Delete(sysCtx(), 7, "", "", detail.ID)
	require.Error(t, err)
	_, err = repo.FindByID(sysCtx(), detail.ID)
	require.NoError(t, err)
	var alive int64
	require.NoError(t, repo.DB().Model(&models.AWSInstance{}).Where("cloud_account_id = ?", detail.ID).Count(&alive).Error)
	require.EqualValues(t, 1, alive)
}

func TestService_PropagatesNameAndCloudKeyNameLookupErrors(t *testing.T) {
	t.Run("name lookup", func(t *testing.T) {
		repo, _ := setupRepo(t)
		require.NoError(t, repo.DB().Migrator().DropTable(&models.CloudAccount{}))
		svc := NewService(repo, &fakeAudit{}, nil)
		_, err := svc.Create(sysCtx(), 1, "", "", CreateRequest{
			Name: "prod", Provider: "aws", CloudKeyID: 1, EnabledRegions: []string{"us-east-1"},
		})
		require.Error(t, err)
	})
	t.Run("cloud key names lookup", func(t *testing.T) {
		svc, repo, _, cloudKey := setupSvc(t)
		_, err := svc.Create(sysCtx(), 1, "", "", CreateRequest{
			Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
		})
		require.NoError(t, err)
		require.NoError(t, repo.DB().Migrator().DropTable(&models.CredentialCloudKey{}))
		_, err = svc.List(sysCtx(), ListQuery{})
		require.Error(t, err)
	})
}

func TestService_UpdateDelete_DeletedAccountReturnsNotFoundWithoutAudit(t *testing.T) {
	svc, repo, recorder, cloudKey := setupSvc(t)
	detail, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "stale", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	require.NoError(t, repo.SoftDelete(sysCtx(), detail.ID))
	name := "renamed"
	_, err = svc.Update(sysCtx(), 7, "", "", detail.ID, UpdateRequest{Name: &name})
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	_, err = svc.Delete(sysCtx(), 7, "", "", detail.ID)
	requireBizCode(t, err, errs.CodeAssetsCloudAccountNotFound)
	require.Len(t, recorder.snapshot(), 1, "failed stale writes must not audit")
}

// A create or update whose detail read fails reports failure, and the stored
// state and audit agree: the detail is read inside the write transaction.
func TestService_DetailReadFailureRollsBackWrite(t *testing.T) {
	svc, repo, recorder, cloudKey := setupSvc(t)
	gdb := repo.DB()
	existing, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err)
	var fail atomic.Bool
	require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register("test:fail_sync_runs", func(tx *gorm.DB) {
		if fail.Load() && tx.Statement.Table == "assets_sync_runs" {
			_ = tx.AddError(errors.New("injected detail read failure"))
		}
	}))
	fail.Store(true)
	audits := len(recorder.snapshot())

	_, err = svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "staging", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.Error(t, err)
	var n int64
	require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("name = ?", "staging").Count(&n).Error)
	require.Zero(t, n, "create reported failure but the account was committed")

	desc := "changed"
	_, err = svc.Update(sysCtx(), 7, "", "", existing.ID, UpdateRequest{Description: &desc})
	require.Error(t, err)
	require.Len(t, recorder.snapshot(), audits, "failed writes must not audit")

	fail.Store(false)
	got, err := svc.Get(sysCtx(), existing.ID)
	require.NoError(t, err)
	require.Empty(t, got.Description, "update reported failure but was committed")
	_, err = svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "staging", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	})
	require.NoError(t, err, "a retry after the failure must not hit the name conflict")
}

// afterFirstCount runs f once, on another connection, right after the first
// count query on gdb, so a change commits between a list's count and page.
func afterFirstCount(t *testing.T, gdb *gorm.DB, f func()) *atomic.Bool {
	t.Helper()
	var fired atomic.Bool
	require.NoError(t, gdb.Callback().Query().After("gorm:query").Register("test:after_first_count", func(tx *gorm.DB) {
		if strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "count(") && fired.CompareAndSwap(false, true) {
			f()
		}
	}))
	return &fired
}

// The list total and page come from one snapshot: an account committed
// between the count and the page read appears in neither.
func TestRepo_ListCountAndPageShareSnapshot(t *testing.T) {
	repo, gdb := setupRepo(t)
	key := dbtest.SeedCloudKey(t, gdb, "snap-key")
	fired := afterFirstCount(t, gdb, func() { dbtest.SeedCloudAccount(t, gdb, key.ID, "late", "us-east-1") })
	items, total, err := repo.List(context.Background(), ListQuery{Page: 1, Size: 20}, scope.System())
	require.NoError(t, err)
	require.True(t, fired.Load())
	require.Equal(t, int64(len(items)), total, "total and page disagree")
	require.Zero(t, total)
}

// A create or update whose caller receives only {id} never reads the detail,
// so a failing detail read cannot undo it: the write commits and audits once.
func TestService_IDOnlyWritesSkipDetailRead(t *testing.T) {
	svc, repo, recorder, cloudKey := setupSvc(t)
	gdb := repo.DB()
	var fail atomic.Bool
	require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register("test:fail_sync_runs_id_only", func(tx *gorm.DB) {
		if fail.Load() && tx.Statement.Table == "assets_sync_runs" {
			_ = tx.AddError(errors.New("injected detail read failure"))
		}
	}))
	fail.Store(true)

	created, err := svc.Create(sysCtx(), 7, "", "", CreateRequest{
		Name: "prod", Provider: "aws", CloudKeyID: cloudKey.ID, EnabledRegions: []string{"us-east-1"},
	}, IDOnlyResponse())
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	desc := "changed"
	updated, err := svc.Update(sysCtx(), 7, "", "", created.ID, UpdateRequest{Description: &desc}, IDOnlyResponse())
	require.NoError(t, err)
	require.Equal(t, created.ID, updated.ID)

	fail.Store(false)
	got, err := svc.Get(sysCtx(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "changed", got.Description)
	events := recorder.snapshot()
	require.Len(t, events, 2)
	require.Equal(t, "assets.cloud_account.create", events[0].Action)
	require.Equal(t, "assets.cloud_account.update", events[1].Action)
}
