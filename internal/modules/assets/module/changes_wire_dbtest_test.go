//go:build dbtest

package module_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// These tests build the assets module through the real module.Wire from a
// loaded config.Config. Only the AWS client factory, fetcher and identity
// are fixtures; no change recorder is passed by hand, so every change row
// proves the production wiring of the config, engine, account service and
// scheduler.

const (
	wireRegion   = "us-east-1"
	wireRemoved  = "us-west-2"
	wireJWT      = "change-wire-test-secret-at-least-32-bytes"
	wireDeadline = 2 * time.Minute
)

type wireIdentity struct{}

func (wireIdentity) AccountID(context.Context, *credentials.CloudKey, string) (string, error) {
	return assetstest.AWSAccountID, nil
}

// wireFixture is one migrated database with one AWS account in two regions,
// one user U allowed to manage it, and a scripted AWS fetcher.
type wireFixture struct {
	env   *assetstest.Env
	f     *awstest.Fetcher
	user  uint64
	token string
}

func newWireFixture(t *testing.T) *wireFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	env := assetstest.NewEnv(t, "aws", wireRegion, wireRemoved)
	user := models.User{Username: "change-editor", Email: "change-editor@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, env.DB.Create(&user).Error)
	role := models.Role{Code: "asset-editor", Name: "editor"}
	require.NoError(t, env.DB.Create(&role).Error)
	perm := models.Permission{Code: permissions.PermAssetsAccountWrite, Name: "write", Category: "assets"}
	require.NoError(t, env.DB.Create(&perm).Error)
	require.NoError(t, env.DB.Create(&models.UserRole{UserID: user.ID, RoleID: role.ID}).Error)
	require.NoError(t, env.DB.Create(&models.RolePermission{RoleID: role.ID, PermissionID: perm.ID}).Error)
	manage := "manage"
	require.NoError(t, env.DB.Create(&models.AssetAccessPolicy{
		Name: "manage-account", UserID: &user.ID, Kind: "account_action", AccountMode: "one", CloudAccountID: &env.Account.ID, Action: &manage,
		Families: models.StringArray{}, Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}).Error)
	token, err := crypto.NewJWTSigner(wireJWT).Sign(crypto.JWTClaims{UserID: user.ID}, time.Hour)
	require.NoError(t, err)
	return &wireFixture{env: env, f: awstest.NewFetcher(), user: user.ID, token: token}
}

// wired is one module built by module.Wire, with its routes mounted.
type wired struct {
	fx     *wireFixture
	cfg    config.AssetsConfig
	m      *module.Module
	router *gin.Engine
}

// build loads a config file holding only the given assets overrides (the
// rest are config.Load defaults, never shell OPTIMUS_* overrides) and wires
// the module from it. The scheduler never starts on its own: the startup
// delay is an hour.
func (fx *wireFixture) build(t *testing.T, assetsYAML string) *wired {
	t.Helper()
	assetstest.IsolateConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "server:\n  port: 8080\nassets:\n  sync_startup_delay: 1h\n" + assetsYAML
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, time.Hour, cfg.Assets.SyncStartupDelay, "effective startup delay")
	if assetsYAML == "" {
		require.True(t, cfg.Assets.ChangeRecordsEnabled, "effective default: change records enabled")
		require.Equal(t, 180, cfg.Assets.ChangeRetentionDays, "effective default change retention")
		require.Equal(t, "*/15 * * * *", cfg.Assets.SyncCron, "effective default sync cron")
	}
	m := module.Wire(context.Background(), module.Input{
		DB:                  fx.env.DB,
		Config:              cfg.Assets,
		Audit:               audit.NewRecorder(fx.env.DB),
		CredentialsConsumer: awstest.Consumer{},
		ClientFactory:       fx.f.WrapFactory(nil),
		Fetcher:             fx.f,
		AWSIdentity:         wireIdentity{},
	})
	w := &wired{fx: fx, cfg: cfg.Assets, m: m, router: gin.New()}
	m.MountRoutes(w.router.Group("/api/v1", middleware.JWTAuth(crypto.NewJWTSigner(wireJWT))), rbac.NewPermissionCache(fx.env.DB, time.Minute))
	t.Cleanup(func() { w.shutdown(t) })
	return w
}

func (w *wired) shutdown(t *testing.T) {
	t.Helper()
	if w.m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wireDeadline)
	defer cancel()
	require.NoError(t, w.m.Shutdown(ctx))
	w.m = nil
}

func (w *wired) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, "/api/v1/assets"+path, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+w.fx.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	var env struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Zero(t, env.Code, rec.Body.String())
	return rec
}

// manualSync triggers a manual sync as U over HTTP and waits until its
// worker has released the account lock.
func (w *wired) manualSync(t *testing.T) {
	t.Helper()
	id := w.fx.env.Account.ID
	w.do(t, http.MethodPost, fmt.Sprintf("/cloud-accounts/%d/sync", id), nil)
	deadline := time.Now().Add(wireDeadline)
	for !w.m.Engine.TryLock(id) {
		require.True(t, time.Now().Before(deadline), "manual sync did not finish")
		time.Sleep(20 * time.Millisecond)
	}
	w.m.Engine.Unlock(id)
}

// setRegions updates the account's enabled regions as U over HTTP.
func (w *wired) setRegions(t *testing.T, regions ...string) {
	t.Helper()
	w.do(t, http.MethodPut, fmt.Sprintf("/cloud-accounts/%d", w.fx.env.Account.ID), map[string]any{"enabled_regions": regions})
}

// entry finds the scheduler entry registered with spec, by comparing the
// next fire times of its schedule from a fixed UTC reference.
func (w *wired) entry(spec string) (cron.Entry, bool) {
	want, err := cron.ParseStandard(spec)
	if err != nil {
		panic(err)
	}
	for _, e := range w.m.CronScheduler.Entries() {
		same := true
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 4 && same; i++ {
			next := want.Next(at)
			same = e.Schedule.Next(at).Equal(next)
			at = next
		}
		if same {
			return e, true
		}
	}
	return cron.Entry{}, false
}

// cronSync invokes the scheduler's registered sync callback directly.
func (w *wired) cronSync(t *testing.T) {
	t.Helper()
	e, ok := w.entry(w.cfg.SyncCron)
	require.True(t, ok, "sync entry registered")
	e.Job.Run()
}

func (fx *wireFixture) instances(region string, ids ...string) {
	out := make([]models.AWSInstance, 0, len(ids))
	for _, id := range ids {
		private := net.ParseIP("10.0.0.10")
		out = append(out, models.AWSInstance{InstanceID: id, Name: id, State: "running", PrivateIP: &private})
	}
	fx.f.Round("instance", region, out)
}

func (fx *wireFixture) changes(t *testing.T) []models.AssetsChange {
	t.Helper()
	var out []models.AssetsChange
	require.NoError(t, fx.env.DB.Where("cloud_account_id = ?", fx.env.Account.ID).Order("id").Find(&out).Error)
	return out
}

func (fx *wireFixture) count(t *testing.T, table string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, fx.env.DB.Table(table).Count(&n).Error)
	return n
}

func (fx *wireFixture) revision(t *testing.T) int64 {
	t.Helper()
	var revision int64
	require.NoError(t, fx.env.DB.Raw("SELECT scope_revision FROM cloud_accounts WHERE id = ?", fx.env.Account.ID).Scan(&revision).Error)
	return revision
}

func (fx *wireFixture) units(t *testing.T, region string) []models.AssetsSyncUnit {
	t.Helper()
	var out []models.AssetsSyncUnit
	require.NoError(t, fx.env.DB.Where("cloud_account_id = ? AND region = ?", fx.env.Account.ID, region).Order("resource_type").Find(&out).Error)
	require.NotEmpty(t, out, region)
	return out
}

func (fx *wireFixture) instanceUnit(t *testing.T, region string) models.AssetsSyncUnit {
	t.Helper()
	var u models.AssetsSyncUnit
	require.NoError(t, fx.env.DB.Where("cloud_account_id = ? AND resource_type = 'instance' AND region = ?", fx.env.Account.ID, region).First(&u).Error)
	return u
}

// latestInstanceRun is the newest instance unit run of region.
func (fx *wireFixture) latestInstanceRun(t *testing.T, region string) models.AssetsSyncRun {
	t.Helper()
	var run models.AssetsSyncRun
	require.NoError(t, fx.env.DB.Where("cloud_account_id = ? AND parent_run_id IS NOT NULL AND resource_type = 'instance' AND region = ?", fx.env.Account.ID, region).
		Order("id DESC").First(&run).Error)
	return run
}

func nativeKinds(rows []models.AssetsChange) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind+":"+r.NativeID)
	}
	sort.Strings(out)
	return out
}

func TestWireRecordsManualAndCronSyncs(t *testing.T) {
	fx := newWireFixture(t)
	w := fx.build(t, "")
	require.True(t, w.cfg.ChangeRecordsEnabled, "default config enables change records")

	// The first sync sets the baseline and records nothing.
	fx.instances(wireRegion, "i-1")
	w.manualSync(t)
	require.Empty(t, fx.changes(t))

	fx.instances(wireRegion, "i-1", "i-2")
	w.manualSync(t)
	manual := fx.changes(t)
	require.Equal(t, []string{"first_seen:i-2"}, nativeKinds(manual))
	run := fx.latestInstanceRun(t, wireRegion)
	require.NotNil(t, manual[0].Trigger)
	require.Equal(t, "manual", *manual[0].Trigger)
	require.NotNil(t, manual[0].TriggeredByUserID)
	require.Equal(t, fx.user, *manual[0].TriggeredByUserID)
	require.Equal(t, run.ID, *manual[0].RunID)

	audits := fx.count(t, "audit_logs")
	fx.instances(wireRegion, "i-1", "i-2", "i-3")
	w.cronSync(t)
	all := fx.changes(t)
	require.Len(t, all, 2)
	cronRow := all[1]
	require.Equal(t, "first_seen:i-3", cronRow.Kind+":"+cronRow.NativeID)
	require.NotNil(t, cronRow.Trigger)
	require.Equal(t, "cron", *cronRow.Trigger)
	require.Nil(t, cronRow.TriggeredByUserID)
	require.Equal(t, fx.latestInstanceRun(t, wireRegion).ID, *cronRow.RunID)
	require.Equal(t, audits, fx.count(t, "audit_logs"), "cron sync writes no audit row")
}

func TestWireRegionRemovalRecordsThroughService(t *testing.T) {
	fx := newWireFixture(t)
	w := fx.build(t, "")
	fx.instances(wireRegion, "i-keep")
	fx.instances(wireRemoved, "i-west-1", "i-west-2")
	w.manualSync(t)
	require.Empty(t, fx.changes(t))
	before := fx.revision(t)

	w.setRegions(t, wireRegion)

	after := fx.revision(t)
	require.Greater(t, after, before, "region removal bumps the scope revision")
	rows := fx.changes(t)
	require.Equal(t, []string{"scope_removed:i-west-1", "scope_removed:i-west-2"}, nativeKinds(rows))
	for _, r := range rows {
		require.Equal(t, wireRemoved, r.Region)
		require.Equal(t, "scope_change", r.Source)
		require.Equal(t, "local_scope", r.Evidence)
		require.Equal(t, after, r.ScopeRevision)
		require.NotNil(t, r.TriggeredByUserID)
		require.Equal(t, fx.user, *r.TriggeredByUserID)
	}
	for _, u := range fx.units(t, wireRemoved) {
		require.Nil(t, u.ChangeBaselineAt, "removed region's baseline is reset")
	}
}

func TestWireDisabledMarksGapAndRecovers(t *testing.T) {
	fx := newWireFixture(t)
	// An enabled baseline over both regions, so the disabled steps below
	// would have recorded rows and must open gaps that were closed.
	enabled := fx.build(t, "")
	fx.instances(wireRegion, "i-1")
	fx.instances(wireRemoved, "i-west")
	enabled.manualSync(t)
	require.Empty(t, fx.changes(t))
	for _, region := range []string{wireRegion, wireRemoved} {
		for _, u := range fx.units(t, region) {
			require.NotNil(t, u.ChangeBaselineAt, region)
			require.Nil(t, u.ChangeGapStartedAt, region)
		}
	}
	enabled.shutdown(t)

	disabled := fx.build(t, "  change_records_enabled: false\n")
	require.False(t, disabled.cfg.ChangeRecordsEnabled)

	// Region removal while disabled: no rows, a gap and a reset baseline.
	disabled.setRegions(t, wireRegion)
	require.Empty(t, fx.changes(t))
	for _, u := range fx.units(t, wireRemoved) {
		require.Nil(t, u.ChangeBaselineAt, "removed region's baseline is reset")
		require.NotNil(t, u.ChangeGapStartedAt, "removed region's unit opens a gap")
	}
	require.Nil(t, fx.instanceUnit(t, wireRegion).ChangeGapStartedAt, "kept region is untouched")

	// Sync while disabled: a new instance records nothing and opens a gap.
	fx.instances(wireRegion, "i-1", "i-2")
	disabled.manualSync(t)
	require.Empty(t, fx.changes(t))
	gapRun := fx.latestInstanceRun(t, wireRegion)
	gapUnit := fx.instanceUnit(t, wireRegion)
	require.NotNil(t, gapUnit.ChangeGapStartedAt)
	require.True(t, gapUnit.ChangeGapStartedAt.Equal(gapRun.StartedAt), "gap starts at the disabled sweep")
	require.NotNil(t, gapUnit.ChangeBaselineAt, "a disabled sync keeps the baseline")
	disabled.shutdown(t)

	// Recovery: the next enabled sync closes the gap and records no entry.
	recovered := fx.build(t, "  change_records_enabled: true\n")
	fx.instances(wireRegion, "i-1", "i-2", "i-3")
	recovered.manualSync(t)
	require.Empty(t, fx.changes(t), "recovery records no first_seen")
	recoveryRun := fx.latestInstanceRun(t, wireRegion)
	unit := fx.instanceUnit(t, wireRegion)
	require.Nil(t, unit.ChangeGapStartedAt)
	require.NotNil(t, unit.ChangeGapEndedAt)
	require.True(t, unit.ChangeGapEndedAt.Equal(recoveryRun.StartedAt), "gap ends at the recovery sweep")

	// Recording resumes after the recovery publish.
	fx.instances(wireRegion, "i-1", "i-2", "i-3", "i-4")
	recovered.manualSync(t)
	require.Equal(t, []string{"first_seen:i-4"}, nativeKinds(fx.changes(t)))
}

func TestWireSchedulesChangePrune(t *testing.T) {
	const changePruneCron = "30 3 * * *"
	t.Run("retention 45", func(t *testing.T) {
		fx := newWireFixture(t)
		w := fx.build(t, "  change_retention_days: 45\n")
		require.Equal(t, 45, w.cfg.ChangeRetentionDays)
		require.Len(t, w.m.CronScheduler.Entries(), 3)
		e, ok := w.entry(changePruneCron)
		require.True(t, ok, "change prune entry registered")
		seedAgedChange(t, fx, "old", 46)
		seedAgedChange(t, fx, "kept", 44)

		e.Job.Run()

		var natives []string
		require.NoError(t, fx.env.DB.Raw("SELECT native_id FROM assets_changes ORDER BY id").Scan(&natives).Error)
		require.Equal(t, []string{"kept"}, natives)
	})
	t.Run("retention 0", func(t *testing.T) {
		fx := newWireFixture(t)
		w := fx.build(t, "  change_retention_days: 0\n")
		require.Zero(t, w.cfg.ChangeRetentionDays)
		_, ok := w.entry(changePruneCron)
		require.False(t, ok, "change prune entry absent")
		_, ok = w.entry(w.cfg.SyncCron)
		require.True(t, ok)
		_, ok = w.entry("0 3 * * *")
		require.True(t, ok, "run prune stays")
		require.Len(t, w.m.CronScheduler.Entries(), 2)
	})
}

// seedAgedChange inserts one sync change row recorded the given days before
// the database clock.
func seedAgedChange(t *testing.T, fx *wireFixture, nativeID string, days int) {
	t.Helper()
	require.NoError(t, fx.env.DB.Exec(`INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, kind, evidence,
  projection_version, observed_at, recorded_at, source, scope_revision, run_id, round_id)
VALUES (?, 'aws', 'instance', 1, ?, 'first_seen', 'sweep', 1,
  clock_timestamp() - make_interval(days => ?), clock_timestamp() - make_interval(days => ?), 'sync', 1, 900001, 900000)`,
		fx.env.Account.ID, nativeID, days, days).Error)
}
