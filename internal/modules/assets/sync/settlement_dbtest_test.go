//go:build dbtest

package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
)

func setPublishFailpoint(t *testing.T, fp func(stage string, runID uint64) error) {
	t.Helper()
	publishFailpoint = fp
	t.Cleanup(func() { publishFailpoint = nil })
}

func setCrashFailpoint(t *testing.T, fp func(stage string) error) {
	t.Helper()
	crashFailpoint = fp
	t.Cleanup(func() { crashFailpoint = nil })
}

// settleEnv drives the real engine over one AWS instance unit with the real
// AWS publisher, counting publisher and finaliser calls and capturing logs.
type settleEnv struct {
	t         *testing.T
	gdb       *gorm.DB
	row       *models.CloudAccount
	engine    *Engine
	logs      *bytes.Buffer
	ids       []string
	warnings  []SafeWarning
	partial   bool
	fetchHook func(ctx context.Context, unit Unit) error
	// states sets the native state per instance ID; adjust rewrites the
	// publisher's reported stats.
	states map[string]string
	adjust func(Stats) Stats
	// onFinalise runs before each failure finalisation.
	onFinalise func(runID uint64)
	publishes  atomic.Int32
	finalises  atomic.Int32
}

var tagWarning = SafeWarning{Code: "43202", NativeCode: "UnauthorizedOperation", Site: "aws/ec2.DescribeTags"}

func newSettleEnv(t *testing.T) *settleEnv {
	t.Helper()
	env := &settleEnv{t: t, logs: &bytes.Buffer{}}
	unit := regionUnit("instance", "us-east-1")
	unit.Budget = 30 * time.Second
	p := &fixtureProvider{name: "aws", plan: planOf([]Unit{unit}), fetch: func(ctx context.Context, unit Unit, _ *credentials.CloudKey) (Snapshot, error) {
		if env.fetchHook != nil {
			if err := env.fetchHook(ctx, unit); err != nil {
				return Snapshot{}, err
			}
		}
		snap := statefulInstanceSnapshot(unit, env.states, env.ids...)
		publish := snap.Publish
		snap.Publish = func(ctx context.Context, tx *gorm.DB) (Stats, error) {
			env.publishes.Add(1)
			stats, err := publish(ctx, tx)
			if env.adjust != nil {
				stats = env.adjust(stats)
			}
			return stats, err
		}
		snap.Warnings = env.warnings
		snap.Complete = !env.partial
		return snap, nil
	}}
	env.gdb, env.row, env.engine, _ = setupScopedEngine(t, p)
	env.engine.SetLogger(slog.New(slog.NewJSONHandler(env.logs, nil)))
	beforeFinalise = func(runID uint64) {
		env.finalises.Add(1)
		if env.onFinalise != nil {
			env.onFinalise(runID)
		}
	}
	t.Cleanup(func() { beforeFinalise = nil })
	return env
}

func (env *settleEnv) run() error {
	return env.engine.RunAccount(context.Background(), env.row.ID, "cron", nil)
}

// seed commits a first successful run publishing ids and resets the counters
// and logs.
func (env *settleEnv) seed(ids ...string) models.AssetsSyncRun {
	env.t.Helper()
	env.ids = ids
	require.NoError(env.t, env.run())
	seeded := unitRun(env.t, env.gdb, "instance")
	require.Equal(env.t, "success", seeded.Status)
	env.publishes.Store(0)
	env.finalises.Store(0)
	env.logs.Reset()
	return seeded
}

func (env *settleEnv) unit() Unit {
	env.t.Helper()
	var row models.CloudAccount
	require.NoError(env.t, env.gdb.First(&row, env.row.ID).Error)
	unit := regionUnit("instance", "us-east-1")
	unit.Scope = account.CaptureScope(row)
	return unit
}

func (env *settleEnv) fenceRunID() uint64 {
	env.t.Helper()
	fence := readFence(env.t, env.gdb, env.unit())
	require.NotNil(env.t, fence)
	require.NotNil(env.t, fence.AcceptedRunID)
	return *fence.AcceptedRunID
}

func (env *settleEnv) records(msg string) []map[string]any {
	env.t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(env.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		require.NoError(env.t, json.Unmarshal([]byte(line), &record))
		if record["msg"] == msg {
			out = append(out, record)
		}
	}
	return out
}

func runText(t *testing.T, gdb *gorm.DB, id uint64) string {
	t.Helper()
	var text string
	require.NoError(t, gdb.Raw(`SELECT r::text FROM assets_sync_runs r WHERE id = ?`, id).Scan(&text).Error)
	return text
}

func runByID(t *testing.T, gdb *gorm.DB, id uint64) models.AssetsSyncRun {
	t.Helper()
	var run models.AssetsSyncRun
	require.NoError(t, gdb.First(&run, id).Error)
	return run
}

func requireStored(t *testing.T, run models.AssetsSyncRun, code apperr.Code, text string) {
	t.Helper()
	require.Equal(t, "failed", run.Status)
	require.EqualValues(t, code, run.ErrorCode)
	require.Equal(t, text, run.Error)
}

func requireCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	biz, ok := apperr.AsBiz(err)
	require.True(t, ok, "a business error is returned")
	require.Equal(t, code, biz.Code)
}

// publishNewerAttempt admits and commits the next attempt of the unit under
// its own head, on its own connection.
func publishNewerAttempt(t *testing.T, env *settleEnv, ids ...string) Settlement {
	t.Helper()
	b, sb := admitTestUnit(t, env.gdb, env.unit())
	deps := PublishDeps{Runs: runs.NewRepo(env.gdb)}
	if env.engine.changeRecorder != nil {
		deps = observedDeps(t, env.gdb, env.engine.changeRecorder, b, sb)
	}
	_, err := PublishSnapshot(context.Background(), env.gdb, deps, b, instanceSnapshot(b, ids...), sb)
	require.NoError(t, err)
	return sb
}

func TestSettlementAtomicWithSnapshot(t *testing.T) {
	cases := []struct {
		name              string
		ids               []string
		seen, softDeleted int32
	}{
		{"non-empty", []string{"a", "b"}, 2, 1},
		{"empty", nil, 0, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSettleEnv(t)
			first := env.seed("a", "b", "c")
			before := instanceStates(t, env.gdb)
			env.ids, env.warnings = tc.ids, []SafeWarning{tagWarning}
			checked := false
			setPublishFailpoint(t, func(stage string, runID uint64) error {
				if stage != "before_commit" {
					return nil
				}
				// Guarded success has run but nothing is committed: another
				// connection still sees the old snapshot, fence and running row.
				checked = true
				require.Equal(t, "running", runByID(t, env.gdb, runID).Status)
				require.Equal(t, before, instanceStates(t, env.gdb))
				require.Equal(t, first.ID, env.fenceRunID())
				require.Empty(t, env.records("assets.sync.unit.tags_unavailable"))
				return nil
			})
			require.NoError(t, env.run())
			require.True(t, checked)
			run := unitRun(t, env.gdb, "instance")
			require.Equal(t, "success", run.Status)
			require.NotNil(t, run.FinishedAt)
			require.Equal(t, tc.seen, run.ItemsSeen)
			require.Equal(t, tc.softDeleted, run.ItemsSoftDeleted)
			require.Equal(t, run.ID, env.fenceRunID())
			live := 0
			for _, state := range instanceStates(t, env.gdb) {
				if !state.Deleted {
					live++
				}
			}
			require.EqualValues(t, tc.seen, live)
			warnings := env.records("assets.sync.unit.tags_unavailable")
			require.Len(t, warnings, 1)
			require.EqualValues(t, run.ID, warnings[0]["run_id"])
			require.EqualValues(t, 1, env.publishes.Load())
			require.Zero(t, env.finalises.Load())
		})
	}
}

func TestSettlementRollbackThenFailure(t *testing.T) {
	env := newSettleEnv(t)
	first := env.seed("a", "b")
	before := instanceStates(t, env.gdb)
	env.ids, env.warnings = []string{"c"}, []SafeWarning{tagWarning}
	setPublishFailpoint(t, func(stage string, _ uint64) error {
		if stage == "at_guarded_update" {
			return errors.New("connection reset at guarded update")
		}
		return nil
	})
	checked := false
	env.onFinalise = func(runID uint64) {
		checked = true
		require.Equal(t, before, instanceStates(t, env.gdb))
		require.Equal(t, first.ID, env.fenceRunID())
		require.Equal(t, "running", runByID(t, env.gdb, runID).Status)
	}
	err := env.run()
	require.Error(t, err)
	requireCode(t, err, apperr.CodeDBError)
	require.True(t, checked)
	requireStored(t, unitRun(t, env.gdb, "instance"), apperr.CodeDBError, "asset persistence failed")
	require.Empty(t, env.records("assets.sync.unit.tags_unavailable"))
	require.EqualValues(t, 1, env.finalises.Load())
}

func TestSettlementGuardExpired(t *testing.T) {
	t.Run("expired before the guarded update", func(t *testing.T) {
		env := newSettleEnv(t)
		first := env.seed("a", "b")
		before := instanceStates(t, env.gdb)
		env.ids = []string{"c"}
		setPublishFailpoint(t, func(stage string, runID uint64) error {
			if stage == "at_guarded_update" {
				require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, runID).Error)
			}
			return nil
		})
		err := env.run()
		require.Error(t, err)
		requireCode(t, err, errs.CodeAssetsInterrupted)
		requireStored(t, unitRun(t, env.gdb, "instance"), errs.CodeAssetsInterrupted, "sync run interrupted")
		require.Equal(t, before, instanceStates(t, env.gdb))
		require.Equal(t, first.ID, env.fenceRunID())
	})
	t.Run("already reaped", func(t *testing.T) {
		env := newSettleEnv(t)
		first := env.seed("a", "b")
		before := instanceStates(t, env.gdb)
		env.ids = []string{"c"}
		var reaped string
		setPublishFailpoint(t, func(stage string, runID uint64) error {
			if stage == "at_guarded_update" {
				require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed', finished_at = clock_timestamp(), error_code = 43211, error = 'sync run interrupted' WHERE id = ?`, runID).Error)
				reaped = runText(t, env.gdb, runID)
			}
			return nil
		})
		err := env.run()
		require.Error(t, err)
		requireCode(t, err, apperr.CodeDBError)
		run := unitRun(t, env.gdb, "instance")
		require.Equal(t, reaped, runText(t, env.gdb, run.ID), "the reaped row stays byte-identical")
		require.Equal(t, before, instanceStates(t, env.gdb))
		require.Equal(t, first.ID, env.fenceRunID())
		require.EqualValues(t, 1, env.finalises.Load())
		skipped := env.records("assets.sync.run.finalisation_skipped")
		require.Len(t, skipped, 1)
		require.EqualValues(t, run.ID, skipped[0]["run_id"])
		require.Equal(t, "already_final", skipped[0]["reason"])
	})
}

// The settlement guard fails after the observer staged its change rows: the
// whole transaction rolls back, change rows, baseline and gap included
// (Review Focus 6). The attempt is a recovery publish of a unit without a
// baseline, so it would have set the baseline and closed the gap.
func TestSettlementGuardExpiredAfterChangesStaged(t *testing.T) {
	for _, mode := range []string{"expired", "reaped"} {
		t.Run(mode, func(t *testing.T) {
			env := newSettleEnv(t)
			env.states = map[string]string{"a": "running", "b": "running"}
			env.seed("a", "b")
			env.record(false)
			require.NoError(t, env.run())
			first := unitRun(t, env.gdb, "instance")
			env.record(true)
			env.ids, env.states = []string{"a"}, map[string]string{"a": "stopped"}
			before := env.state()
			require.Nil(t, before.Unit[0]["change_baseline_at"])
			require.NotNil(t, before.Unit[0]["change_gap_started_at"])
			staged := env.stageCounter()
			var reaped string
			setPublishFailpoint(t, func(stage string, runID uint64) error {
				if stage != "at_guarded_update" {
					return nil
				}
				require.EqualValues(t, 2, staged.Load(), "one update and one disappearance are staged")
				switch mode {
				case "expired":
					require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, runID).Error)
				case "reaped":
					require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed', finished_at = clock_timestamp(), error_code = 43211, error = 'sync run interrupted' WHERE id = ?`, runID).Error)
					reaped = runText(t, env.gdb, runID)
				}
				return nil
			})
			err := env.run()
			run := unitRun(t, env.gdb, "instance")
			require.Equal(t, before, env.state(), "assets, fence, baseline, gaps and history are byte-identical")
			require.Empty(t, env.changeKeys(run.ID))
			require.Equal(t, first.ID, env.fenceRunID())
			switch mode {
			case "expired":
				requireCode(t, err, errs.CodeAssetsInterrupted)
				requireStored(t, run, errs.CodeAssetsInterrupted, "sync run interrupted")
			case "reaped":
				requireCode(t, err, apperr.CodeDBError)
				require.Equal(t, reaped, runText(t, env.gdb, run.ID), "the reaped row stays byte-identical")
			}
		})
	}
}

// A disabled recorder stages a new gap start inside the publish; when the
// settlement guard then expires, the gap rolls back with everything else,
// so an unsettled publish never leaves a recording gap behind.
func TestSettlementGuardExpiredAfterDisabledGapStaged(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	env.seed("a", "b")
	first := unitRun(t, env.gdb, "instance")
	env.record(false)
	env.ids = []string{"a"}
	before := env.state()
	require.NotNil(t, before.Unit[0]["change_baseline_at"])
	require.Nil(t, before.Unit[0]["change_gap_started_at"], "no gap before the disabled publish")
	var staged atomic.Bool
	env.engine.wrapObserver = func(inner PublishObserver) PublishObserver {
		return &wrappedObserver{inner: inner, after: func(tx *gorm.DB) {
			var gap []*time.Time
			require.NoError(t, tx.Raw(`SELECT change_gap_started_at FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = 'instance'`, env.row.ID).Scan(&gap).Error)
			require.Len(t, gap, 1)
			staged.Store(gap[0] != nil)
		}}
	}
	setPublishFailpoint(t, func(stage string, runID uint64) error {
		if stage != "at_guarded_update" {
			return nil
		}
		require.True(t, staged.Load(), "the disabled recorder staged a gap start in the publish tx")
		require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, runID).Error)
		return nil
	})
	err := env.run()
	requireCode(t, err, errs.CodeAssetsInterrupted)
	run := unitRun(t, env.gdb, "instance")
	requireStored(t, run, errs.CodeAssetsInterrupted, "sync run interrupted")
	require.True(t, staged.Load())
	require.Equal(t, before, env.state(), "assets, fence, baseline and gaps are byte-identical")
	require.Nil(t, env.unitField("change_gap_started_at"), "the staged gap is absent after rollback")
	require.Equal(t, first.ID, env.fenceRunID())
}

// A reaper (FOR UPDATE SKIP LOCKED) running after the guarded success cannot
// touch the locked row, so a committed snapshot and advanced fence never sit
// next to a run stored as 43211.
func TestSettlementReaperCannotSplitCommittedSnapshot(t *testing.T) {
	env := newSettleEnv(t)
	env.seed("a")
	env.ids = []string{"b"}
	setPublishFailpoint(t, func(stage string, runID uint64) error {
		if stage == "before_commit" {
			result := env.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed', error_code = 43211, error = 'sync run interrupted'
WHERE id IN (SELECT id FROM assets_sync_runs WHERE id = ? AND status = 'running' FOR UPDATE SKIP LOCKED)`, runID)
			require.NoError(t, result.Error)
			require.Zero(t, result.RowsAffected)
		}
		return nil
	})
	require.NoError(t, env.run())
	run := unitRun(t, env.gdb, "instance")
	require.Equal(t, "success", run.Status)
	require.Equal(t, run.ID, env.fenceRunID())
}

func TestFailpointAfterPrune(t *testing.T) {
	env := newSettleEnv(t)
	first := env.seed("a", "b", "c")
	before := instanceStates(t, env.gdb)
	env.ids = []string{"a"}
	setPublishFailpoint(t, func(stage string, _ uint64) error {
		if stage == "after_prune" {
			require.Equal(t, before, instanceStates(t, env.gdb), "the prune is not visible outside the transaction")
			return errors.New("crash after prune")
		}
		return nil
	})
	require.Error(t, env.run())
	require.Equal(t, before, instanceStates(t, env.gdb))
	require.Equal(t, first.ID, env.fenceRunID())
	requireStored(t, unitRun(t, env.gdb, "instance"), apperr.CodeDBError, "asset persistence failed")
}

func TestCommitFailedNotCommitted(t *testing.T) {
	cases := []struct {
		name   string
		expire bool
		code   apperr.Code
		text   string
	}{
		{"running", false, apperr.CodeDBError, "asset persistence failed"},
		{"expired", true, errs.CodeAssetsInterrupted, "sync run interrupted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSettleEnv(t)
			env.record(true)
			first := env.seed("a", "b")
			before := instanceStates(t, env.gdb)
			env.ids, env.warnings = []string{"c"}, []SafeWarning{tagWarning}
			staged := env.stageCounter()
			setPublishFailpoint(t, func(stage string, _ uint64) error {
				if stage == "before_commit" {
					return errors.New("commit lost")
				}
				return nil
			})
			var resolved atomic.Int32
			repo := runs.NewRepo(env.gdb)
			env.engine.resolveOutcome = func(ctx context.Context, runID uint64, attempt int64) (runs.Resolution, runs.Terminal, error) {
				resolved.Add(1)
				resolution, terminal, err := repo.ResolveUnitOutcome(ctx, runID, attempt)
				require.NoError(t, err)
				require.Equal(t, runs.ResolvedNotCommitted, resolution)
				if tc.expire {
					require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, runID).Error)
				}
				return resolution, terminal, err
			}
			err := env.run()
			require.Error(t, err)
			requireCode(t, err, tc.code)
			require.EqualValues(t, 1, resolved.Load())
			require.EqualValues(t, 1, env.publishes.Load())
			require.EqualValues(t, 1, env.finalises.Load())
			requireStored(t, unitRun(t, env.gdb, "instance"), tc.code, tc.text)
			require.Equal(t, before, instanceStates(t, env.gdb))
			require.Equal(t, first.ID, env.fenceRunID())
			require.Empty(t, env.records("assets.sync.unit.tags_unavailable"))
			require.EqualValues(t, 3, staged.Load(), "the rolled-back attempt had staged its changes")
			require.Empty(t, env.changeKeys(unitRun(t, env.gdb, "instance").ID))
		})
	}
}

// The commit is lost and the reaper settles the attempt before the resolver
// reads it: the engine reports the stored outcome (43211), writes nothing
// and logs no warnings (T6 M1/M2).
func TestCommitFailedResolvedTerminal(t *testing.T) {
	cases := []struct {
		name string
		code int32
		want apperr.Code
	}{
		{"interrupted", 43211, errs.CodeAssetsInterrupted},
		{"other stored failure", 43208, apperr.CodeDBError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSettleEnv(t)
			first := env.seed("a", "b")
			before := instanceStates(t, env.gdb)
			env.ids, env.warnings = []string{"c"}, []SafeWarning{tagWarning}
			setPublishFailpoint(t, func(stage string, _ uint64) error {
				if stage == "before_commit" {
					return errors.New("commit lost")
				}
				return nil
			})
			repo := runs.NewRepo(env.gdb)
			var settled string
			env.engine.resolveOutcome = func(ctx context.Context, runID uint64, attempt int64) (runs.Resolution, runs.Terminal, error) {
				require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed', finished_at = clock_timestamp(), error_code = ?, error = 'stored' WHERE id = ?`, tc.code, runID).Error)
				settled = runText(t, env.gdb, runID)
				resolution, terminal, err := repo.ResolveUnitOutcome(ctx, runID, attempt)
				require.NoError(t, err)
				require.Equal(t, runs.ResolvedTerminal, resolution)
				require.Equal(t, runs.Terminal{Status: "failed", ErrorCode: tc.code}, terminal)
				return resolution, terminal, err
			}
			err := env.run()
			require.Error(t, err)
			requireCode(t, err, tc.want)
			require.Zero(t, env.finalises.Load(), "nothing is finalised")
			run := unitRun(t, env.gdb, "instance")
			require.Equal(t, settled, runText(t, env.gdb, run.ID), "the settled row stays byte-identical")
			require.Equal(t, before, instanceStates(t, env.gdb))
			require.Equal(t, first.ID, env.fenceRunID())
			require.Empty(t, env.records("assets.sync.unit.tags_unavailable"))
		})
	}
}

func TestLostAckTwoConnections(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	env.states = map[string]string{"x": "running"}
	seeded := env.seed("x")
	env.ids, env.warnings = []string{"x", "a-row"}, []SafeWarning{tagWarning}
	env.states = map[string]string{"x": "stopped"}
	var b Settlement
	fired := false
	setPublishFailpoint(t, func(stage string, _ uint64) error {
		// Fires once, for A; B's own publish passes through.
		if stage != "after_commit" || fired {
			return nil
		}
		fired = true
		// A committed but never saw the acknowledgement; B, the next attempt
		// of the same unit under another head, commits before A resolves.
		b = publishNewerAttempt(t, env, "b-row")
		return errors.New("acknowledgement lost")
	})
	require.NoError(t, env.run(), "A is reported as success")
	var a models.AssetsSyncRun
	require.NoError(t, env.gdb.Where("resource_type = 'instance' AND id NOT IN ?", []uint64{seeded.ID, b.RunID}).First(&a).Error)
	require.Equal(t, "success", a.Status)
	require.Equal(t, "success", runByID(t, env.gdb, b.RunID).Status)
	require.Equal(t, b.RunID, env.fenceRunID())
	require.EqualValues(t, 1, env.publishes.Load(), "A is never republished")
	require.Zero(t, env.finalises.Load())
	warnings := env.records("assets.sync.unit.tags_unavailable")
	require.Len(t, warnings, 1)
	require.EqualValues(t, a.ID, warnings[0]["run_id"])
	// Each attempt's deltas exist exactly once, under its own run.
	require.Equal(t, []string{"first_seen:a-row", "updated:x"}, env.changeKeys(a.ID))
	require.Equal(t, []string{"first_seen:b-row", "missing_sweep:a-row", "missing_sweep:x"}, env.changeKeys(b.RunID))
	require.Len(t, env.state().Changes, 5, "no delta is duplicated")
}

func TestLostAckIndeterminate(t *testing.T) {
	cases := []struct {
		name   string
		stage  string
		status string
	}{
		{"committed", "after_commit", "success"},
		{"rolled back", "before_commit", "running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSettleEnv(t)
			env.ids, env.warnings = []string{"x"}, []SafeWarning{tagWarning}
			setPublishFailpoint(t, func(stage string, _ uint64) error {
				if stage == tc.stage {
					return errors.New("connection lost")
				}
				return nil
			})
			var resolved atomic.Int32
			env.engine.resolveOutcome = func(context.Context, uint64, int64) (runs.Resolution, runs.Terminal, error) {
				resolved.Add(1)
				return runs.ResolvedIndeterminate, runs.Terminal{}, errors.New("read failed")
			}
			err := env.run()
			require.Error(t, err)
			requireCode(t, err, apperr.CodeDBError)
			require.EqualValues(t, 1, resolved.Load(), "no retry")
			require.Zero(t, env.finalises.Load())
			require.EqualValues(t, 1, env.publishes.Load())
			run := unitRun(t, env.gdb, "instance")
			unknown := env.records("assets.sync.unit.outcome_unknown")
			require.Len(t, unknown, 1)
			require.EqualValues(t, run.ID, unknown[0]["run_id"])
			require.Empty(t, env.records("assets.sync.unit.tags_unavailable"))
			require.Equal(t, tc.status, run.Status)
			// A second connection finds the row unlocked and writable.
			require.NoError(t, env.gdb.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE NOWAIT`, run.ID).Error; err != nil {
					return err
				}
				return tx.Exec(`UPDATE assets_sync_runs SET error = error WHERE id = ?`, run.ID).Error
			}))
		})
	}
}

func TestStoredCodesAndTexts(t *testing.T) {
	t.Run("stale attempt", func(t *testing.T) {
		env := newSettleEnv(t)
		env.ids = []string{"a"}
		var a, b uint64
		env.fetchHook = func(context.Context, Unit) error {
			a = unitRun(t, env.gdb, "instance").ID
			b = publishNewerAttempt(t, env, "b").RunID
			return nil
		}
		err := env.run()
		requireCode(t, err, errs.CodeAssetsSyncBusy)
		requireStored(t, runByID(t, env.gdb, a), errs.CodeAssetsSyncBusy, "a newer sync of this unit already committed")
		require.Equal(t, b, env.fenceRunID())
		require.Zero(t, env.publishes.Load())
	})
	t.Run("partial snapshot", func(t *testing.T) {
		env := newSettleEnv(t)
		first := env.seed("a", "b")
		before := instanceStates(t, env.gdb)
		env.ids, env.partial = []string{"c"}, true
		err := env.run()
		requireCode(t, err, errs.CodeAssetsPartial)
		requireStored(t, unitRun(t, env.gdb, "instance"), errs.CodeAssetsPartial, "asset snapshot is incomplete")
		require.Zero(t, env.publishes.Load(), "no publish, no prune")
		require.Equal(t, before, instanceStates(t, env.gdb))
		require.Equal(t, first.ID, env.fenceRunID())
	})
	t.Run("database error", func(t *testing.T) {
		env := newSettleEnv(t)
		env.ids = []string{"a"}
		setPublishFailpoint(t, func(stage string, _ uint64) error {
			if stage == "after_prune" {
				return errors.New("pq: connection reset")
			}
			return nil
		})
		err := env.run()
		requireCode(t, err, apperr.CodeDBError)
		requireStored(t, unitRun(t, env.gdb, "instance"), apperr.CodeDBError, "asset persistence failed")
		require.NotContains(t, env.logs.String(), "connection reset")
	})
	t.Run("cancellation mid-fetch", func(t *testing.T) {
		env := newSettleEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env.fetchHook = func(ctx context.Context, _ Unit) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}
		err := env.engine.RunAccount(ctx, env.row.ID, "cron", nil)
		require.ErrorIs(t, err, context.Canceled)
		requireStored(t, unitRun(t, env.gdb, "instance"), errs.CodeAssetsOther, "asset collection failed")
	})
	t.Run("already reaped", func(t *testing.T) {
		env := newSettleEnv(t)
		var reaped string
		var runID uint64
		env.fetchHook = func(context.Context, Unit) error {
			running := unitRun(t, env.gdb, "instance")
			runID = running.ID
			require.NoError(t, env.gdb.Exec(`UPDATE assets_sync_runs SET status = 'failed', finished_at = clock_timestamp(), error_code = 43211, error = 'sync run interrupted' WHERE id = ?`, runID).Error)
			reaped = runText(t, env.gdb, runID)
			return errors.New("raw provider failure")
		}
		require.Error(t, env.run())
		require.Equal(t, reaped, runText(t, env.gdb, runID))
		skipped := env.records("assets.sync.run.finalisation_skipped")
		require.Len(t, skipped, 1)
		require.Equal(t, "already_final", skipped[0]["reason"])
	})
}

func TestZeroChangeSuccess(t *testing.T) {
	env := newSettleEnv(t)
	first := env.seed("a", "b")
	before := instanceStates(t, env.gdb)
	require.NoError(t, env.run())
	run := unitRun(t, env.gdb, "instance")
	require.NotEqual(t, first.ID, run.ID)
	require.Equal(t, "success", run.Status)
	require.EqualValues(t, 2, run.ItemsSeen)
	require.Zero(t, run.ItemsSoftDeleted)
	require.Equal(t, run.ID, env.fenceRunID())
	require.Len(t, instanceStates(t, env.gdb), len(before))
}

func TestCrashBeforePublishTx(t *testing.T) {
	env := newSettleEnv(t)
	first := env.seed("a", "b")
	before := instanceStates(t, env.gdb)
	env.ids = []string{"c"}
	setCrashFailpoint(t, func(stage string) error {
		if stage == "before_publish_tx" {
			return errSimulatedCrash
		}
		return nil
	})
	require.ErrorIs(t, env.run(), errSimulatedCrash)
	require.Zero(t, env.publishes.Load())
	require.Zero(t, env.finalises.Load())
	require.Equal(t, before, instanceStates(t, env.gdb))
	require.Equal(t, first.ID, env.fenceRunID())
	run := unitRun(t, env.gdb, "instance")
	require.Equal(t, "running", run.Status)
	head := unitRun(t, env.gdb, "planning")
	require.Equal(t, "success", head.Status)
	require.Nil(t, head.ClosedAt, "the head stays open")
}
