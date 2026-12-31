//go:build dbtest

package sync

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

// expireRound moves the stored expiry of a head and its children into the past.
func expireRound(t *testing.T, gdb *gorm.DB, head uint64) {
	t.Helper()
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ? OR parent_run_id = ?`, head, head).Error)
}

func reapNow(t *testing.T, engine *Engine) runs.ReapResult {
	t.Helper()
	res, err := engine.ReapExpiredRuns(context.Background())
	require.NoError(t, err)
	return res
}

func requireRunInterrupted(t *testing.T, run models.AssetsSyncRun) {
	t.Helper()
	require.Equal(t, "failed", run.Status)
	require.EqualValues(t, 43211, run.ErrorCode)
	require.Equal(t, "sync run interrupted", run.Error)
}

func TestReapCompletesIndeterminateRound(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{regionUnit("instance", "us-east-1")}), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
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
	require.Nil(t, head.ClosedAt)

	require.Equal(t, runs.ReapResult{}, reapNow(t, engine), "nothing before expiry")
	expireRound(t, gdb, head.ID)
	require.Equal(t, runs.ReapResult{Runs: 1, Heads: 1}, reapNow(t, engine))
	requireRunInterrupted(t, unitRun(t, gdb, "instance"))
	head = unitRun(t, gdb, "planning")
	require.Equal(t, "success", head.Status)
	require.Equal(t, runs.CloseExpired, *head.CloseReason, "never completed")
}

func TestReapIndeterminateLater(t *testing.T) {
	env := newSettleEnv(t)
	env.ids = []string{"x"}
	setPublishFailpoint(t, func(stage string, _ uint64) error {
		if stage == "before_commit" {
			return errors.New("connection lost")
		}
		return nil
	})
	env.engine.resolveOutcome = func(context.Context, uint64, int64) (runs.Resolution, runs.Terminal, error) {
		return runs.ResolvedIndeterminate, runs.Terminal{}, errors.New("read failed")
	}
	require.Error(t, env.run())
	run := unitRun(t, env.gdb, "instance")
	require.Equal(t, "running", run.Status)
	text := runText(t, env.gdb, run.ID)

	require.Equal(t, runs.ReapResult{}, reapNow(t, env.engine))
	require.Equal(t, text, runText(t, env.gdb, run.ID), "untouched before expiry")

	expireRound(t, env.gdb, *run.ParentRunID)
	require.Equal(t, runs.ReapResult{Runs: 1, Heads: 1}, reapNow(t, env.engine))
	requireRunInterrupted(t, runByID(t, env.gdb, run.ID))
	require.Nil(t, readFence(t, env.gdb, env.unit()), "the rolled-back publish never advanced the fence")
}

func TestCrashAfterPin(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: func(context.Context, models.CloudAccount, *credentials.CloudKey) (Plan, error) {
		return Plan{ExternalAccountID: "verified-crash", Units: []Unit{regionUnit("instance", "us-east-1")}}, nil
	}, fetch: noFetch(t)}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	before := externalAccountID(t, gdb, row.ID)
	setRoundFailpoint(t, func(string) error { return errSimulatedCrash })
	require.ErrorIs(t, engine.RunAccount(context.Background(), row.ID, "cron", nil), errSimulatedCrash)
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "running", head.Status)

	expireRound(t, gdb, head.ID)
	require.Equal(t, runs.ReapResult{Runs: 1}, reapNow(t, engine))
	head = unitRun(t, gdb, "planning")
	requireRunInterrupted(t, head)
	require.NotNil(t, head.ClosedAt)
	require.Equal(t, runs.CloseExpired, *head.CloseReason)
	require.Nil(t, head.PlannedUnits)
	require.Nil(t, head.PlanID)
	require.Equal(t, before, externalAccountID(t, gdb, row.ID))
	require.Zero(t, countRows(t, gdb, "assets_sync_units"), "fence untouched")
}

// midRoundStop is a four-unit round whose process stopped at unit 3's
// publish: units 1-2 committed, unit 3 left running, unit 4 never admitted.
type midRoundStop struct {
	gdb    *gorm.DB
	row    *models.CloudAccount
	engine *Engine
	head   uint64
	units  []Unit
}

func fourUnits() []Unit {
	return []Unit{regionUnit("instance", "us-east-1"), regionUnit("database", "us-east-1"), regionUnit("security_group", "us-east-1"), regionUnit("network", "us-east-1")}
}

// processStopsMidRound builds the midRoundStop fixture; nothing is reaped.
func processStopsMidRound(t *testing.T) midRoundStop {
	t.Helper()
	p := &fixtureProvider{name: "aws", plan: planOf(fourUnits()), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	var publishes atomic.Int32
	setCrashFailpoint(t, func(stage string) error {
		if stage == "before_publish_tx" && publishes.Add(1) == 3 {
			return errSimulatedCrash
		}
		return nil
	})
	require.ErrorIs(t, engine.RunAccount(context.Background(), row.ID, "cron", nil), errSimulatedCrash)
	require.NoError(t, gdb.First(row, row.ID).Error)
	units := fourUnits()
	for i := range units {
		units[i].Scope = account.CaptureScope(*row)
	}
	head := unitRun(t, gdb, "planning")
	require.Equal(t, "success", head.Status)
	require.Nil(t, head.ClosedAt)
	return midRoundStop{gdb: gdb, row: row, engine: engine, head: head.ID, units: units}
}

func TestProcessStopsMidRound(t *testing.T) {
	m := processStopsMidRound(t)
	children := roundChildren(t, m.gdb, m.head)
	require.Len(t, children, 3, "unit 4 was never admitted")
	require.Equal(t, "running", children["security_group"].Status)

	expireRound(t, m.gdb, m.head)
	require.Equal(t, runs.ReapResult{Runs: 1, Heads: 1}, reapNow(t, m.engine))

	children = roundChildren(t, m.gdb, m.head)
	requireRunInterrupted(t, children["security_group"])
	for _, rt := range []string{"instance", "database"} {
		require.Equal(t, "success", children[rt].Status, rt)
	}
	head := runByID(t, m.gdb, m.head)
	require.Equal(t, "success", head.Status)
	require.Equal(t, runs.CloseExpired, *head.CloseReason)
	for i, unit := range m.units {
		fence := readFence(t, m.gdb, unit)
		if i < 2 {
			require.NotNil(t, fence, unit.ResourceType)
			require.Equal(t, children[unit.ResourceType].ID, *fence.AcceptedRunID, unit.ResourceType)
			continue
		}
		require.Nil(t, fence, "fence of %s not advanced", unit.ResourceType)
	}
}

func TestReapBatchesLogOnce(t *testing.T) {
	p := &fixtureProvider{name: "aws", plan: planOf(threeUnits()), fetch: emptySnapshot}
	gdb, row, engine, _ := setupScopedEngine(t, p)
	var logs bytes.Buffer
	engine.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger, started_at)
SELECT ?, ?, 'region', 'us-east-1', ?, 'us-east-1', 'instance', 'running', 'cron', clock_timestamp() - interval '1 hour'
FROM generate_series(1, 1201)`, row.ID, row.Provider, row.ScopeRevision).Error)
	audits := countRows(t, gdb, "audit_logs")

	require.Equal(t, runs.ReapResult{Runs: 1201}, reapNow(t, engine))
	reaped := logRecords(t, &logs, "assets.sync.runs.reaped")
	require.Len(t, reaped, 1, "one count log per pass")
	require.EqualValues(t, 1201, reaped[0]["runs"])
	require.EqualValues(t, 0, reaped[0]["heads"])
	require.Equal(t, audits, countRows(t, gdb, "audit_logs"))

	logs.Reset()
	require.Equal(t, runs.ReapResult{}, reapNow(t, engine))
	require.Empty(t, logRecords(t, &logs, "assets.sync.runs.reaped"), "an empty pass logs nothing")
}

// TestReapConcurrentWithRoundsNoDeadlock runs rounds (pin: account then
// head; publish: account then run; closure: head) while the reaper loops,
// with every round expiring mid-way so both compete for the same rows. A
// deadlock would surface as a planning or unit database error (10002) or a
// reaper error.
func TestReapConcurrentWithRoundsNoDeadlock(t *testing.T) {
	var gdb *gorm.DB
	p := &fixtureProvider{name: "aws", plan: planOf(threeUnits()), fetch: func(ctx context.Context, unit Unit, key *credentials.CloudKey) (Snapshot, error) {
		if unit.ResourceType == "database" {
			require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() WHERE status IN ('running', 'success') AND closed_at IS NULL AND expires_at IS NOT NULL`).Error)
		}
		return emptySnapshot(ctx, unit, key)
	}}
	var row *models.CloudAccount
	var engine *Engine
	gdb, row, engine, _ = setupScopedEngine(t, p)

	ctx, cancel := context.WithCancel(context.Background())
	reaperErr := make(chan error, 1)
	var passes atomic.Int32
	go func() {
		for ctx.Err() == nil {
			if _, err := engine.ReapExpiredRuns(ctx); err != nil && ctx.Err() == nil {
				reaperErr <- err
				return
			}
			passes.Add(1)
		}
		reaperErr <- nil
	}()
	const rounds = 15
	for range rounds {
		_ = engine.RunAccount(context.Background(), row.ID, "cron", nil)
	}
	cancel()
	require.NoError(t, <-reaperErr)
	require.Positive(t, passes.Load())
	reapNow(t, engine)

	var heads []models.AssetsSyncRun
	require.NoError(t, gdb.Where("resource_type = 'planning'").Find(&heads).Error)
	require.Len(t, heads, rounds)
	for _, head := range heads {
		require.Equal(t, "success", head.Status, "the pin never failed")
		require.NotNil(t, head.ClosedAt, "every round is closed")
	}
	var codes []int32
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("parent_run_id IS NOT NULL").Distinct().Pluck("error_code", &codes).Error)
	for _, code := range codes {
		require.Contains(t, []int32{0, 43211}, code)
	}
	var deadlocks int64
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, gdb.Raw(`SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&deadlocks).Error)
	require.Zero(t, deadlocks)
}
