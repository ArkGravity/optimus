package module

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	asseterrs "github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
)

type fakeAccountSyncService struct {
	detail     *account.Detail
	err        error
	getCalls   int
	auditCalls int
	auditActor *uint64
}

func (f *fakeAccountSyncService) GetForSync(context.Context, uint64) (*account.Detail, error) {
	f.getCalls++
	return f.detail, f.err
}

func (f *fakeAccountSyncService) RecordSyncTrigger(_ context.Context, actor *uint64, _, _ string, _ uint64) {
	f.auditCalls++
	f.auditActor = actor
}

type fakeSyncEngine struct {
	locked      bool
	lockCalls   atomic.Int32
	runStarted  chan context.Context
	runReleased chan struct{}
	waitCancel  bool
	unlockCalls atomic.Int32
}

func (f *fakeSyncEngine) TryLock(uint64) bool { f.lockCalls.Add(1); return f.locked }
func (f *fakeSyncEngine) Unlock(uint64)       { f.unlockCalls.Add(1) }
func (f *fakeSyncEngine) RunAccountLocked(ctx context.Context, _ uint64, _ string, _ *uint64) error {
	f.runStarted <- ctx
	if f.waitCancel {
		<-ctx.Done()
		return ctx.Err()
	}
	if f.runReleased != nil {
		<-f.runReleased
	}
	return nil
}

func TestModuleShutdown_CancelsAndWaitsForManualWorker(t *testing.T) {
	rootCtx, cancel := context.WithCancel(context.Background())
	m := &Module{cancel: cancel, CronScheduler: cron.New()}
	svc := &fakeAccountSyncService{detail: enabledAccount("us-east-1")}
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1), waitCancel: true}
	c, rec, _ := testContext(t)

	newManualSyncTrigger(rootCtx, svc, engine, nil, &m.workers, assetsync.DefaultAccountTimeout)(c, 42)
	require.Equal(t, http.StatusOK, rec.Code)
	var workerCtx context.Context
	select {
	case workerCtx = <-engine.runStarted:
	case <-time.After(time.Second):
		t.Fatal("manual sync worker did not start")
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	defer shutdownCancel()
	require.NoError(t, m.Shutdown(shutdownCtx))
	require.ErrorIs(t, workerCtx.Err(), context.Canceled)
	require.EqualValues(t, 1, engine.unlockCalls.Load())

	// Once shutdown begins, no later trigger can add work or retain the lock.
	lateEngine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1)}
	lateCtx, lateRec, _ := testContext(t)
	newManualSyncTrigger(rootCtx, svc, lateEngine, nil, &m.workers, assetsync.DefaultAccountTimeout)(lateCtx, 42)
	require.Equal(t, http.StatusInternalServerError, lateRec.Code)
	require.EqualValues(t, 1, lateEngine.unlockCalls.Load())
	require.Empty(t, lateEngine.runStarted)
}

func TestManualSyncTrigger_RejectsDisabledAccountBeforeLockAndAudit(t *testing.T) {
	svc := &fakeAccountSyncService{detail: &account.Detail{Summary: account.Summary{Enabled: false}}}
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1)}
	c, rec, _ := testContext(t)

	newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)

	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Equal(t, int(asseterrs.CodeAssetsCloudAccountDisabled), envelopeCode(t, rec))
	require.Zero(t, svc.auditCalls)
	require.Empty(t, engine.runStarted)
}

func TestManualSyncTrigger_RejectsBusyAccountWithoutAudit(t *testing.T) {
	svc := &fakeAccountSyncService{detail: enabledAccount("us-east-1")}
	engine := &fakeSyncEngine{locked: false, runStarted: make(chan context.Context, 1)}
	c, rec, _ := testContext(t)

	newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, int(asseterrs.CodeAssetsSyncBusy), envelopeCode(t, rec))
	require.Zero(t, svc.auditCalls)
}

func TestManualSyncTrigger_AuditsInlineAndRunsWithDetachedBoundedContext(t *testing.T) {
	svc := &fakeAccountSyncService{detail: enabledAccount("us-east-1", "eu-west-1")}
	release := make(chan struct{})
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1), runReleased: release}
	c, rec, cancelRequest := testContext(t)
	c.Set(middleware.CtxKeyUserID, uint64(7))

	newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int(apperr.CodeOK), envelopeCode(t, rec))
	require.Equal(t, 1, svc.auditCalls)
	require.NotNil(t, svc.auditActor)
	require.Equal(t, uint64(7), *svc.auditActor)

	cancelRequest()
	var workerCtx context.Context
	select {
	case workerCtx = <-engine.runStarted:
	case <-time.After(time.Second):
		t.Fatal("manual sync worker did not start")
	}
	require.NoError(t, workerCtx.Err(), "request cancellation must not cancel the worker")
	deadline, ok := workerCtx.Deadline()
	require.True(t, ok)
	require.WithinDuration(t, time.Now().Add(assetsync.DefaultAccountTimeout), deadline, 100*time.Millisecond)

	close(release)
	require.Eventually(t, func() bool { return engine.unlockCalls.Load() == 1 }, time.Second, time.Millisecond)
}

func TestManualSyncTrigger_PropagatesLookupError(t *testing.T) {
	want := apperr.New(apperr.CodeNotFound, "common.not_found", "not found")
	svc := &fakeAccountSyncService{err: want}
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1)}
	c, rec, _ := testContext(t)

	newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)

	require.Equal(t, apperr.HTTPStatus(apperr.CodeNotFound), rec.Code)
	require.Equal(t, int(apperr.CodeNotFound), envelopeCode(t, rec))
}

func enabledAccount(regions ...string) *account.Detail {
	return &account.Detail{Summary: account.Summary{Enabled: true}, EnabledRegions: regions}
}

func testContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder, context.CancelFunc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	requestCtx, cancel := context.WithCancel(scope.WithGrants(context.Background(), scope.System()))
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(requestCtx)
	return c, rec, cancel
}

func envelopeCode(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	var got response.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got.Code
}

func TestModuleMountsCanonicalReadRoutesBehindAuthentication(t *testing.T) {
	m := Wire(context.Background(), Input{})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(crypto.NewJWTSigner("module-routing-test-secret-32-bytes"))), nil)
	for _, path := range []string{"/instances/gcp:instance:42", "/vpcs/gcp:vpc:42", "/vpcs/gcp:vpc:42/subnets", "/vpcs/42/subnets", "/databases/gcp:database:42", "/firewalls", "/firewalls/gcp:firewall:42", "/security-groups/42"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil))
		require.Equal(t, http.StatusUnauthorized, rec.Code, path)
		require.Equal(t, int(apperr.CodeTokenInvalid), envelopeCode(t, rec))
	}
}

func TestManualSyncTriggerHonorsConfiguredAccountCeiling(t *testing.T) {
	svc := &fakeAccountSyncService{detail: enabledAccount("us-central1")}
	release := make(chan struct{})
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1), runReleased: release}
	workers := &workerGroup{}
	c, rec, _ := testContext(t)
	newManualSyncTrigger(context.Background(), svc, engine, nil, workers, 25*time.Minute)(c, 42)
	require.Equal(t, http.StatusOK, rec.Code)
	ctx := <-engine.runStarted
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	require.WithinDuration(t, time.Now().Add(25*time.Minute), deadline, time.Second)
	close(release)
	workers.wait()
}

func TestManualSync_DeniedBeforeAuditAndLock(t *testing.T) {
	cases := map[string]struct {
		grants scope.Grants
		code   apperr.Code
	}{
		"invisible": {scope.Grants{Actions: []scope.ActionGrant{{AccountID: 7, Action: scope.ActionManage}}}, asseterrs.CodeAssetsCloudAccountNotFound},
		"absent":    {scope.Grants{}, asseterrs.CodeAssetsCloudAccountNotFound},
		"readOnly":  {scope.Grants{Read: []scope.ReadGrant{{AccountID: 42, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}}}}, apperr.CodePermissionDenied},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			svc := &fakeAccountSyncService{detail: enabledAccount("us-east-1")}
			engine := &fakeSyncEngine{locked: true}
			c, rec, cancel := testContext(t)
			defer cancel()
			c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), tc.grants))
			newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)
			require.Equal(t, int(tc.code), envelopeCode(t, rec))
			require.Zero(t, svc.getCalls)
			require.Zero(t, svc.auditCalls)
			require.Zero(t, engine.lockCalls.Load())
		})
	}

	// operate alone is enough to sync.
	svc := &fakeAccountSyncService{detail: enabledAccount("us-east-1")}
	engine := &fakeSyncEngine{locked: true, runStarted: make(chan context.Context, 1)}
	c, rec, cancel := testContext(t)
	defer cancel()
	c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), scope.Grants{Actions: []scope.ActionGrant{{AccountID: 42, Action: scope.ActionOperate}}}))
	workers := &workerGroup{}
	newManualSyncTrigger(context.Background(), svc, engine, nil, workers, assetsync.DefaultAccountTimeout)(c, 42)
	require.Zero(t, envelopeCode(t, rec), rec.Body.String())
	<-engine.runStarted
	workers.wg.Wait()
	require.Equal(t, 1, svc.auditCalls)
}

func TestScopeSummary(t *testing.T) {
	cases := map[string]struct {
		grants scope.Grants
		want   string
	}{
		"absent": {scope.Grants{}, `{"has_read_grant":false,"families":[],"can_create_account":false}`},
		"system": {scope.System(), `{"has_read_grant":true,"families":["database","firewall","instance","network"],"can_create_account":true}`},
		"read": {scope.Grants{Read: []scope.ReadGrant{
			{AccountID: 3, Families: []scope.Family{scope.FamilyNetwork}},
			{AllAccounts: true, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyInstance}},
		}}, `{"has_read_grant":true,"families":["database","instance","network"],"can_create_account":false}`},
		"actionOnly": {scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionManage}}}, `{"has_read_grant":false,"families":[],"can_create_account":true}`},
		"operateAll": {scope.Grants{Actions: []scope.ActionGrant{{AllAccounts: true, Action: scope.ActionOperate}}}, `{"has_read_grant":false,"families":[],"can_create_account":false}`},
		"manageOne":  {scope.Grants{Actions: []scope.ActionGrant{{AccountID: 9, Action: scope.ActionManage}}}, `{"has_read_grant":false,"families":[],"can_create_account":false}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(scope.WithGrants(context.Background(), tc.grants))
			handleScopeSummary(c)
			require.Equal(t, http.StatusOK, rec.Code)
			var env struct {
				Code int             `json:"code"`
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
			require.Zero(t, env.Code)
			require.JSONEq(t, tc.want, string(env.Data))
		})
	}

	// The route is mounted under /assets behind authentication.
	m := Wire(context.Background(), Input{})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(crypto.NewJWTSigner("module-routing-test-secret-32-bytes"))), nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/assets/scope", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, int(apperr.CodeTokenInvalid), envelopeCode(t, rec))
}

// Callers without detail access (whole-account read or manage) must not learn
// whether the account is disabled or a sync is already running: both states
// return one neutral outcome. Detail readers keep the precise codes.
func TestManualSync_NeutralOutcomeWithoutDetailAccess(t *testing.T) {
	operate := scope.Grants{Actions: []scope.ActionGrant{{AccountID: 42, Action: scope.ActionOperate}}}
	partialRead := scope.Grants{
		Read:    []scope.ReadGrant{{AccountID: 42, Families: []scope.Family{scope.FamilyInstance}}},
		Actions: []scope.ActionGrant{{AccountID: 42, Action: scope.ActionOperate}},
	}
	wholeRead := scope.Grants{
		Read:    []scope.ReadGrant{{AccountID: 42, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}}},
		Actions: []scope.ActionGrant{{AccountID: 42, Action: scope.ActionOperate}},
	}
	manage := scope.Grants{Actions: []scope.ActionGrant{{AccountID: 42, Action: scope.ActionManage}}}
	disabled := &account.Detail{Summary: account.Summary{Enabled: false}}

	type outcome struct {
		status int
		code   apperr.Code
		key    string
	}
	neutral := outcome{http.StatusConflict, asseterrs.CodeAssetsSyncUnavailable, asseterrs.KeySyncUnavailable}
	cases := map[string]struct {
		grants   scope.Grants
		detail   *account.Detail
		unlocked bool
		want     outcome
	}{
		"operateDisabled":     {operate, disabled, false, neutral},
		"operateBusy":         {operate, enabledAccount("us-east-1"), true, neutral},
		"partialReadDisabled": {partialRead, disabled, false, neutral},
		"partialReadBusy":     {partialRead, enabledAccount("us-east-1"), true, neutral},
		"wholeReadDisabled":   {wholeRead, disabled, false, outcome{http.StatusUnprocessableEntity, asseterrs.CodeAssetsCloudAccountDisabled, asseterrs.KeyCloudAccountDisabled}},
		"wholeReadBusy":       {wholeRead, enabledAccount("us-east-1"), true, outcome{http.StatusConflict, asseterrs.CodeAssetsSyncBusy, asseterrs.KeySyncBusy}},
		"manageDisabled":      {manage, disabled, false, outcome{http.StatusUnprocessableEntity, asseterrs.CodeAssetsCloudAccountDisabled, asseterrs.KeyCloudAccountDisabled}},
		"manageBusy":          {manage, enabledAccount("us-east-1"), true, outcome{http.StatusConflict, asseterrs.CodeAssetsSyncBusy, asseterrs.KeySyncBusy}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			svc := &fakeAccountSyncService{detail: tc.detail}
			engine := &fakeSyncEngine{locked: !tc.unlocked, runStarted: make(chan context.Context, 1)}
			c, rec, cancel := testContext(t)
			defer cancel()
			c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), tc.grants))
			newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, 42)
			var env response.Envelope
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
			require.Equal(t, tc.want.status, rec.Code, rec.Body.String())
			require.Equal(t, int(tc.want.code), env.Code)
			require.Equal(t, tc.want.key, env.MessageKey)
			require.Zero(t, svc.auditCalls)
			require.Empty(t, engine.runStarted)
		})
	}
}

func TestModuleShutdownStopsReaper(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	started := make(chan time.Duration, 1)
	returned := make(chan struct{})
	runReaper = func(ctx context.Context, engine *assetsync.Engine, _ *slog.Logger, interval time.Duration) {
		require.NotNil(t, engine)
		started <- interval
		// A first pass that blocks until shutdown.
		<-ctx.Done()
		close(returned)
	}
	t.Cleanup(func() { runReaper = assetsync.RunReaper })

	wired := make(chan *Module, 1)
	go func() { wired <- Wire(context.Background(), Input{}) }()
	var m *Module
	select {
	case m = <-wired:
	case <-time.After(5 * time.Second):
		t.Fatal("Wire blocked on the reaper's first pass")
	}
	select {
	case interval := <-started:
		require.Equal(t, assetsync.ReapInterval, interval)
	case <-time.After(5 * time.Second):
		t.Fatal("reaper was not started")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, m.Shutdown(shutdownCtx), "the worker group wait returns")
	select {
	case <-returned:
	default:
		t.Fatal("shutdown returned before the reaper")
	}
}
