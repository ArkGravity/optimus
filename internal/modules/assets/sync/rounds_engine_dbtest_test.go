//go:build dbtest

package sync

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

func threeUnits() []Unit {
	return []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1"), regionUnit("security_group", "us-east-1")}
}

func planOf(units []Unit) func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
	return func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified", Units: units}, nil
	}
}

func roundChildren(t *testing.T, gdb *gorm.DB, head uint64) map[string]models.AssetsSyncRun {
	t.Helper()
	var rows []models.AssetsSyncRun
	require.NoError(t, gdb.Where("parent_run_id = ?", head).Find(&rows).Error)
	out := make(map[string]models.AssetsSyncRun, len(rows))
	for _, row := range rows {
		out[row.ResourceType] = row
	}
	return out
}

func countRows(t *testing.T, gdb *gorm.DB, table string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, gdb.Table(table).Count(&n).Error)
	return n
}

func TestRoundsEngineFlow(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: planOf(threeUnits()), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "success", head.Status)
	children := roundChildren(t, gdb, head.ID)
	require.Len(t, children, 3)
	for _, child := range children {
		require.Equal(t, "success", child.Status)
	}
	require.NotNil(t, head.ClosedAt)
	require.Equal(t, runs.CloseCompleted, *head.CloseReason)
}

func TestRoundsEngineStopEvents(t *testing.T) {
	ordinary := errors.New("raw provider failure")
	type env struct {
		gdb    *gorm.DB
		cancel context.CancelFunc
		expire func()
	}
	cases := []struct {
		name     string
		deadline bool
		fetch    func(e *env, ctx context.Context, unit Unit) error
		reason   string
		children []string
	}{
		{"identity failure on unit 1", false, func(_ *env, _ context.Context, unit Unit) error {
			if unit.ResourceType == "instance" {
				return ErrIdentityVerification
			}
			return nil
		}, runs.CloseStoppedIdentity, []string{"instance"}},
		{"identity failure on the final unit", false, func(_ *env, _ context.Context, unit Unit) error {
			if unit.ResourceType == "security_group" {
				return ErrIdentityVerification
			}
			return nil
		}, runs.CloseStoppedIdentity, []string{"instance", "database", "security_group"}},
		{"ordinary failure on the final unit", false, func(_ *env, _ context.Context, unit Unit) error {
			if unit.ResourceType == "security_group" {
				return ordinary
			}
			return nil
		}, runs.CloseCompleted, []string{"instance", "database", "security_group"}},
		{"cancel after an earlier recoverable failure", false, func(e *env, ctx context.Context, unit Unit) error {
			switch unit.ResourceType {
			case "instance":
				return ordinary
			case "database":
				e.cancel()
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}, runs.CloseStoppedCanceled, []string{"instance", "database"}},
		// The deadline fires inside the first unit's fetch, after planning,
		// whatever the host's speed.
		{"deadline", true, func(e *env, ctx context.Context, unit Unit) error {
			if unit.ResourceType == "instance" {
				e.expire()
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}, runs.CloseStoppedDeadline, []string{"instance"}},
		{"refused admission", false, func(e *env, _ context.Context, unit Unit) error {
			if unit.ResourceType == "instance" {
				// Revoke the next unit's plan element: the head is repointed to a
				// distinct plan without it, so its admission is refused.
				remaining := []string{"instance/region/us-east-1/us-east-1", "security_group/region/us-east-1/us-east-1"}
				var plan uint64
				require.NoError(t, e.gdb.Raw(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[] RETURNING id`,
					runs.PlanHash(remaining), models.StringArray(remaining)).Row().Scan(&plan))
				res := e.gdb.Exec(`UPDATE assets_sync_runs SET plan_id = ? WHERE resource_type = 'planning' AND plan_id IS NOT NULL`, plan)
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
			}
			return nil
		}, runs.CloseStoppedError, []string{"instance"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &env{}
			units := threeUnits()
			if tc.deadline {
				for i := range units {
					units[i].Budget = time.Minute
				}
			}
			p := &fixtureProvider{name: "aws", plan: planOf(units), fetch: func(ctx context.Context, unit Unit, key *credentials.CloudKey) (Snapshot, error) {
				if err := tc.fetch(e, ctx, unit); err != nil {
					return Snapshot{}, err
				}
				return emptySnapshot(ctx, unit, key)
			}}
			gdb, row, engine, _ := setupScopedEngine(t, p)
			e.gdb = gdb
			ctx, cancel := context.WithCancel(context.Background())
			if tc.deadline {
				deadline := newManualDeadline()
				e.expire = deadline.expire
				ctx = deadline
			}
			defer cancel()
			e.cancel = cancel
			require.Error(t, engine.RunAccount(ctx, row.ID, "cron", nil))
			head := unitRun(t, gdb, "planning")
			require.Equal(t, "success", head.Status)
			require.NotNil(t, head.ClosedAt, "closure is cancellation-independent")
			require.Equal(t, tc.reason, *head.CloseReason)
			children := roundChildren(t, gdb, head.ID)
			got := make([]string, 0, len(children))
			for rt, child := range children {
				got = append(got, rt)
				require.NotEqual(t, "running", child.Status, rt)
			}
			require.ElementsMatch(t, tc.children, got)
		})
	}
}

// manualDeadline is a context whose deadline the test fires: Err reports
// DeadlineExceeded once expired, and children inherit it.
type manualDeadline struct {
	context.Context
	done chan struct{}
	once gosync.Once
}

func newManualDeadline() *manualDeadline {
	return &manualDeadline{Context: context.Background(), done: make(chan struct{})}
}

func (m *manualDeadline) Done() <-chan struct{} { return m.done }

func (m *manualDeadline) Err() error {
	select {
	case <-m.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (m *manualDeadline) expire() { m.once.Do(func() { close(m.done) }) }

// A deadline or cancellation that fires while a unit's admission waits on the
// head lock closes the round with that reason, not stopped_error (T5 m1).
func TestRoundsEngineStopDuringAdmission(t *testing.T) {
	// admissionWaiters counts only the blocked admission statement (the head
	// FOR SHARE guard), not the closure's FOR UPDATE that follows the stop.
	admissionWaiters := func(gdb *gorm.DB) (int64, error) {
		var n int64
		err := gdb.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%FOR SHARE%' AND query NOT LIKE '%pg_stat_activity%'`).Scan(&n).Error
		return n, err
	}
	// poll waits up to a bound for cond; it never loops forever.
	poll := func(cond func() (bool, error)) error {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			ok, err := cond()
			if err != nil || ok {
				return err
			}
			time.Sleep(5 * time.Millisecond)
		}
		return errors.New("timed out waiting for the admission lock state")
	}
	cases := []struct {
		name   string
		reason string
		ctx    func() (context.Context, func())
	}{
		{"deadline", runs.CloseStoppedDeadline, func() (context.Context, func()) {
			d := newManualDeadline()
			return d, d.expire
		}},
		{"cancel", runs.CloseStoppedCanceled, func() (context.Context, func()) {
			return context.WithCancel(context.Background())
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := tc.ctx()
			var gdb *gorm.DB
			errCh := make(chan error, 1)
			started := false
			p := &fixtureProvider{name: "aws", plan: planOf(threeUnits()), fetch: func(fctx context.Context, unit Unit, key *credentials.CloudKey) (Snapshot, error) {
				if unit.ResourceType == "instance" {
					var head models.AssetsSyncRun
					require.NoError(t, gdb.Where("resource_type = 'planning'").First(&head).Error)
					// Another connection holds the head, so the next admission
					// (FOR SHARE on the head) waits; the stop fires meanwhile.
					holder := gdb.Begin()
					require.NoError(t, holder.Error)
					if err := holder.Exec(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE`, head.ID).Error; err != nil {
						holder.Rollback()
						require.NoError(t, err)
					}
					started = true
					go func() {
						// The holder is always released, success or not.
						defer holder.Rollback()
						err := poll(func() (bool, error) {
							n, err := admissionWaiters(gdb)
							return n > 0, err
						})
						stop()
						if err == nil {
							// Release only once the canceled admission is gone,
							// so the closure cannot be the waiter being counted.
							err = poll(func() (bool, error) {
								n, err := admissionWaiters(gdb)
								return n == 0, err
							})
						}
						errCh <- err
					}()
				}
				return emptySnapshot(fctx, unit, key)
			}}
			var row *models.CloudAccount
			var engine *Engine
			gdb, row, engine, _ = setupScopedEngine(t, p)
			require.Error(t, engine.RunAccount(ctx, row.ID, "cron", nil))
			require.True(t, started)
			require.NoError(t, <-errCh)
			head := unitRun(t, gdb, "planning")
			require.NotNil(t, head.ClosedAt)
			require.Equal(t, tc.reason, *head.CloseReason)
			children := roundChildren(t, gdb, head.ID)
			require.Len(t, children, 1)
			require.Equal(t, "success", children["instance"].Status)
		})
	}
}

func TestRoundsEngineIndeterminateChild(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{regionUnit("instance", "us-east-1")}), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	// The commit is rolled back unseen and the outcome cannot be resolved:
	// the engine writes nothing and the child stays running.
	setPublishFailpoint(t, func(stage string, _ uint64) error {
		if stage == "before_commit" {
			return errors.New("connection lost before commit")
		}
		return nil
	})
	engine.resolveOutcome = func(context.Context, uint64, int64) (runs.Resolution, runs.Terminal, error) {
		return runs.ResolvedIndeterminate, runs.Terminal{}, errors.New("reconnect failed")
	}
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "success", head.Status)
	require.Nil(t, head.ClosedAt, "a running child defers the closure")
	require.Nil(t, head.CloseReason)
	require.Equal(t, "running", unitRun(t, gdb, "instance").Status)
}

func noFetch(t *testing.T) func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
	return func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
		t.Fatal("fetch must not run")
		return Snapshot{}, nil
	}
}

func requirePlanningFailed(t *testing.T, gdb *gorm.DB, code int32) models.AssetsSyncRun {
	t.Helper()
	var all []models.AssetsSyncRun
	require.NoError(t, gdb.Find(&all).Error)
	require.Len(t, all, 1, "only the head, no children")
	head := all[0]
	require.Equal(t, "planning", head.ResourceType)
	require.Equal(t, "failed", head.Status)
	require.Equal(t, code, head.ErrorCode)
	require.NotNil(t, head.ClosedAt)
	require.Equal(t, runs.ClosePlanningFailed, *head.CloseReason)
	require.Nil(t, head.PlannedUnits)
	require.Zero(t, countRows(t, gdb, "assets_sync_units"))
	return head
}

// The worker path: the account is queued (lock owned) and disabled before
// the worker loads it.
func TestWorkerDisabledAccount(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		t.Fatal("planning must not run for a disabled account")
		return Plan{}, nil
	}, fetch: noFetch(t)}
	gdb, row, engine, consumer := setupScopedEngine(t, p)
	require.True(t, engine.TryLock(row.ID))
	defer engine.Unlock(row.ID)
	require.NoError(t, gdb.Model(row).Update("enabled", false).Error)
	err := engine.RunAccountLocked(context.Background(), row.ID, "manual", nil)
	require.Error(t, err)
	head := requirePlanningFailed(t, gdb, 43006)
	require.Equal(t, "cloud account is disabled", head.Error)
	require.Empty(t, consumer.keys, "no credential is read")
}

func TestWorkerLaterDisable(t *testing.T) {
	var gdb *gorm.DB
	var row *models.CloudAccount
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		// Disabled after the worker loaded the row, before the pin.
		require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("id = ?", row.ID).Update("enabled", false).Error)
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: noFetch(t)}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head := requirePlanningFailed(t, gdb, 43205)
	require.NotEqualValues(t, 43101, head.ErrorCode)
	require.Equal(t, "asset collection scope changed", head.Error)
}

// An account deleted after the worker loaded it is a scope change at the
// pin (43205), like a later disable (T5 m2).
func TestWorkerLaterDelete(t *testing.T) {
	var gdb *gorm.DB
	var row *models.CloudAccount
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		require.NoError(t, gdb.Delete(&models.CloudAccount{}, row.ID).Error)
		return Plan{ExternalAccountID: "verified", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: noFetch(t)}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	head := requirePlanningFailed(t, gdb, 43205)
	require.Equal(t, "asset collection scope changed", head.Error)
}

func TestInvalidConfigCopy(t *testing.T) {
	for _, provider := range []string{"aws", "gcp"} {
		t.Run(provider, func(t *testing.T) {
			p := &fixtureProvider{name: provider, plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
				t.Fatal("planning must not run for an invalid configuration")
				return Plan{}, nil
			}, fetch: noFetch(t)}
			gdb, row, engine, _ := setupScopedEngine(t, p)
			copyRow := *row
			if provider == "gcp" {
				copyRow.ProjectID = ""
			} else {
				copyRow.CloudKeyID = 0
			}
			require.Error(t, engine.runScopedAccount(context.Background(), copyRow, "cron", nil))
			requirePlanningFailed(t, gdb, 43205)
		})
	}
}

func TestPlanningFailedClosesHead(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{}, errors.New("raw provider failure")
	}, fetch: noFetch(t)}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: row.ID, Region: "us-east-1", InstanceID: "kept", LastSeenAt: old}).Error)
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	requirePlanningFailed(t, gdb, 43208)
	var instance models.AWSInstance
	require.NoError(t, gdb.Unscoped().First(&instance).Error)
	require.False(t, instance.DeletedAt.Valid, "nothing is pruned")
}

func TestScheduledContentionRecordsSkippedRound(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{regionUnit("instance", "us-east-1")}), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	audits := countRows(t, gdb, "audit_logs")
	require.True(t, engine.TryLock(row.ID))
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	var all []models.AssetsSyncRun
	require.NoError(t, gdb.Find(&all).Error)
	require.Len(t, all, 1)
	skip := all[0]
	require.Equal(t, "planning", skip.ResourceType)
	require.Equal(t, "global", skip.LocationType)
	require.Equal(t, "global", skip.Location)
	require.Equal(t, "", skip.Region)
	require.Equal(t, "skipped", skip.Status)
	require.NotNil(t, skip.FinishedAt)
	require.NotNil(t, skip.ClosedAt)
	require.True(t, skip.StartedAt.Equal(*skip.FinishedAt))
	require.True(t, skip.StartedAt.Equal(*skip.ClosedAt))
	require.Equal(t, runs.CloseSkipped, *skip.CloseReason)
	require.Nil(t, skip.PlannedUnits)
	require.Equal(t, row.ScopeRevision, skip.ScopeRevision)
	require.Equal(t, "cron", skip.Trigger)
	require.EqualValues(t, 1, *skip.RoundVersion)
	require.Nil(t, skip.ExpiresAt)
	require.Equal(t, audits, countRows(t, gdb, "audit_logs"))
	engine.Unlock(row.ID)

	// Health ignores skipped rounds.
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	repo := runs.NewRepo(gdb)
	health := func() ([]runs.HealthItem, int64, []runs.PlanningItem) {
		page, err := repo.Health(context.Background(), scope.System(), runs.HealthFilter{Page: 1, Size: 20})
		require.NoError(t, err)
		return page.Items, page.Total, page.Planning
	}
	beforeItems, beforeTotal, beforePlanning := health()
	require.True(t, engine.TryLock(row.ID))
	require.NoError(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	engine.Unlock(row.ID)
	afterItems, afterTotal, afterPlanning := health()
	require.Equal(t, beforeTotal, afterTotal)
	require.Equal(t, beforeItems, afterItems)
	require.Equal(t, beforePlanning, afterPlanning)
	var skips int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("status = 'skipped'").Count(&skips).Error)
	require.EqualValues(t, 2, skips)
}

func TestRoundScopeChangeMidRound(t *testing.T) {
	for _, change := range []string{"region removed", "account deleted"} {
		t.Run(change, func(t *testing.T) {
			var gdb *gorm.DB
			var row *models.CloudAccount
			p := &fixtureProvider{name: "aws", plan: planOf(threeUnits()), fetch: func(ctx context.Context, unit Unit, key *credentials.CloudKey) (Snapshot, error) {
				if unit.ResourceType == "database" {
					// Unit 1 has committed; the scope changes before unit 2 publishes.
					if change == "region removed" {
						require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("id = ?", row.ID).Updates(map[string]any{
							"enabled_regions": models.StringArray{"us-west-2"}, "scope_revision": gorm.Expr("scope_revision + 1")}).Error)
					} else {
						require.NoError(t, gdb.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, row.ID).Error)
					}
				}
				return emptySnapshot(ctx, unit, key)
			}}
			var engine *Engine
			gdb, row, engine, _ = setupScopedEngine(t, p)
			old := time.Now().Add(-time.Hour)
			require.NoError(t, gdb.Create(&models.AWSDatabase{CloudAccountID: row.ID, Region: "us-east-1", DBInstanceID: "kept", LastSeenAt: old}).Error)
			require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
			head := unitRun(t, gdb, "planning")
			require.NotNil(t, head.ClosedAt)
			require.Equal(t, runs.CloseCompleted, *head.CloseReason)
			children := roundChildren(t, gdb, head.ID)
			require.Len(t, children, 3)
			require.Equal(t, "success", children["instance"].Status)
			for _, rt := range []string{"database", "security_group"} {
				require.Equal(t, "failed", children[rt].Status, rt)
				require.EqualValues(t, 43205, children[rt].ErrorCode, rt)
				unit := regionUnit(rt, "us-east-1")
				unit.Scope = account.CaptureScope(*row)
				fence := readFence(t, gdb, unit)
				require.True(t, fence == nil || fence.AcceptedAttempt == nil, "fence not advanced for %s", rt)
			}
			var database models.AWSDatabase
			require.NoError(t, gdb.Unscoped().First(&database).Error)
			require.False(t, database.DeletedAt.Valid, "rows are not pruned")
		})
	}
}

// Review M2: when the interruption is stored, the log says so.
func TestUnitFailureLogsStoredInterruption(t *testing.T) {
	var gdb *gorm.DB
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{regionUnit("instance", "us-east-1")}), fetch: func(context.Context, Unit, *credentials.CloudKey) (Snapshot, error) {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE resource_type = 'instance'`).Error)
		return Snapshot{}, errors.New("raw fetch failure")
	}}
	var row *models.CloudAccount
	var engine *Engine
	gdb, row, engine, _ = setupScopedEngine(t, p)
	var buf bytes.Buffer
	engine.SetLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	require.Error(t, engine.RunAccount(context.Background(), row.ID, "cron", nil))
	run := unitRun(t, gdb, "instance")
	require.EqualValues(t, 43211, run.ErrorCode)
	require.Contains(t, buf.String(), `"msg":"assets.sync.run.interrupted"`)
	require.Contains(t, buf.String(), `"stored_code":43211`)
}
