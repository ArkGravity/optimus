//go:build dbtest

package sync

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// settleSpec is the canonical unit of settleEnv.
var settleSpec = unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-east-1"}

func (env *settleEnv) record(enabled bool) {
	env.engine.SetChangeRecorder(changes.NewRecorder(enabled))
}

func (env *settleEnv) fixture() *assetstest.Env {
	return &assetstest.Env{DB: env.gdb, Account: env.row, Runs: runs.NewRepo(env.gdb)}
}

// state is the unit's assets, unit row and the account's change rows; runs
// are account-wide and compared separately.
func (env *settleEnv) state() assetstest.State {
	env.t.Helper()
	s := env.fixture().Snapshot(env.t, settleSpec)
	s.Runs = nil
	return s
}

func (env *settleEnv) unitField(key string) any {
	env.t.Helper()
	s := env.state()
	require.Len(env.t, s.Unit, 1)
	return s.Unit[0][key]
}

// changeKeys lists one run's change rows as sorted "kind:native_id".
func (env *settleEnv) changeKeys(runID uint64) []string {
	env.t.Helper()
	return changeKeysOf(env.fixture().ChangesForRun(env.t, runID))
}

func changeKeysOf(rows []models.AssetsChange) []string {
	out := make([]string, 0, len(rows))
	for _, c := range rows {
		out = append(out, c.Kind+":"+c.NativeID)
	}
	slices.Sort(out)
	return out
}

// wrappedObserver lets a test look at the publish transaction right after
// the real observer's hooks.
type wrappedObserver struct {
	inner         PublishObserver
	before, after func(tx *gorm.DB)
}

func (o *wrappedObserver) BeforePublish(ctx context.Context, tx *gorm.DB, unit Unit) error {
	if err := o.inner.BeforePublish(ctx, tx, unit); err != nil {
		return err
	}
	if o.before != nil {
		o.before(tx)
	}
	return nil
}

func (o *wrappedObserver) AfterPublish(ctx context.Context, tx *gorm.DB, unit Unit, stats Stats) error {
	if err := o.inner.AfterPublish(ctx, tx, unit, stats); err != nil {
		return err
	}
	if o.after != nil {
		o.after(tx)
	}
	return nil
}

// stageCounter records, on the publish transaction after AfterPublish, how
// many change rows the current attempt (the newest instance run) staged.
func (env *settleEnv) stageCounter() *atomic.Int64 {
	staged := &atomic.Int64{}
	staged.Store(-1)
	env.engine.wrapObserver = func(inner PublishObserver) PublishObserver {
		return &wrappedObserver{inner: inner, after: func(tx *gorm.DB) {
			var n int64
			require.NoError(env.t, tx.Raw(`SELECT count(*) FROM assets_changes
WHERE run_id = (SELECT max(id) FROM assets_sync_runs WHERE resource_type = 'instance')`).Scan(&n).Error)
			staged.Store(n)
		}}
	}
	return staged
}

// observedDeps builds the publish dependencies of a directly published
// attempt with the production change observer.
func observedDeps(t *testing.T, gdb *gorm.DB, recorder *changes.Recorder, u Unit, s Settlement) PublishDeps {
	t.Helper()
	run := runByID(t, gdb, s.RunID)
	require.NotNil(t, run.ParentRunID)
	return PublishDeps{Runs: runs.NewRepo(gdb), Observer: NewChangeObserver(recorder, u, s, *run.ParentRunID, run.Trigger, nil, nil)}
}

func TestPublishWithObserverRecordsAndSettles(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	env.states = map[string]string{"a": "running", "b": "running", "c": "running"}
	first := env.seed("a", "b", "c")
	require.Empty(t, env.changeKeys(first.ID), "the first publish is the baseline")
	env.ids = []string{"a", "b", "d"}
	env.states = map[string]string{"a": "stopped", "b": "running", "d": "running"}
	before := env.state()
	locked := false
	env.engine.wrapObserver = func(inner PublishObserver) PublishObserver {
		return &wrappedObserver{inner: inner, before: func(*gorm.DB) {
			// Capture runs while the publish holds the unit row lock.
			err := env.gdb.Transaction(func(tx *gorm.DB) error {
				return tx.Exec(`SELECT 1 FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = 'instance' FOR UPDATE NOWAIT`, env.row.ID).Error
			})
			require.ErrorContains(t, err, "55P03")
			locked = true
		}}
	}
	committed := false
	setPublishFailpoint(t, func(stage string, runID uint64) error {
		if stage != "before_commit" {
			return nil
		}
		committed = true
		require.Equal(t, before, env.state(), "change rows, assets and fence commit together")
		require.Equal(t, "running", runByID(t, env.gdb, runID).Status)
		return nil
	})
	require.NoError(t, env.run())
	require.True(t, locked)
	require.True(t, committed)
	run := unitRun(t, env.gdb, "instance")
	require.Equal(t, "success", run.Status)
	require.Equal(t, run.ID, env.fenceRunID())
	require.Equal(t, []string{"first_seen:d", "missing_sweep:c", "updated:a"}, env.changeKeys(run.ID))
	for _, c := range env.fixture().ChangesForRun(t, run.ID) {
		require.Equal(t, changes.SourceSync, c.Source)
		require.Equal(t, run.ParentRunID, c.RoundID)
		require.Equal(t, "cron", *c.Trigger)
		require.Nil(t, c.TriggeredByUserID)
		require.Equal(t, run.ScopeRevision, c.ScopeRevision)
	}
	// SweepAt travels at database precision: observed_at equals the run's
	// stored started_at exactly.
	var exact bool
	require.NoError(t, env.gdb.Raw(`SELECT bool_and(c.observed_at = r.started_at) FROM assets_changes c JOIN assets_sync_runs r ON r.id = c.run_id WHERE c.run_id = ?`, run.ID).Scan(&exact).Error)
	require.True(t, exact)
}

func TestRecorderErrorRollsBackPublishAndRun(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	env.states = map[string]string{"a": "running", "b": "running"}
	first := env.seed("a", "b")
	env.ids, env.states = []string{"a"}, map[string]string{"a": "stopped"}
	before := env.state()
	t.Run("insert fails", func(t *testing.T) {
		assetstest.FailChangeInserts(t, env.gdb, 0)
		requireCode(t, env.run(), apperr.CodeDBError)
	})
	run := unitRun(t, env.gdb, "instance")
	requireStored(t, run, apperr.CodeDBError, "asset persistence failed")
	require.Equal(t, before, env.state(), "assets, fence, baseline, gaps and history are unchanged")
	require.Equal(t, first.ID, env.fenceRunID())
	require.Empty(t, env.changeKeys(run.ID))
	require.NotContains(t, env.logs.String(), assetstest.FailChangeInsertsMessage)
}

func TestInconsistencyLogsAndStoresDBError(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	first := env.seed("a", "b")
	logger, records := assetstest.CaptureLogs(t)
	env.engine.SetLogger(logger)
	env.ids = []string{"a"}
	env.adjust = func(s Stats) Stats {
		s.Seen++
		return s
	}
	before := env.state()
	requireCode(t, env.run(), apperr.CodeDBError)
	run := unitRun(t, env.gdb, "instance")
	requireStored(t, run, apperr.CodeDBError, "asset persistence failed")
	require.Equal(t, before, env.state())
	require.Equal(t, first.ID, env.fenceRunID())
	var found []assetstest.LogRecord
	for _, r := range records() {
		if r.Message == "assets.sync.changes.inconsistent" {
			found = append(found, r)
		}
	}
	require.Len(t, found, 1)
	keys := make([]string, 0, len(found[0].Attrs))
	for k := range found[0].Attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	require.Equal(t, []string{"missing", "post_live", "run_id", "seen", "soft_deleted"}, keys)
	attrs := found[0].Attrs
	require.EqualValues(t, run.ID, attrs["run_id"])
	require.EqualValues(t, 1, attrs["post_live"])
	require.EqualValues(t, 2, attrs["seen"])
	require.EqualValues(t, 1, attrs["missing"])
	require.EqualValues(t, 1, attrs["soft_deleted"])
}

func TestRejectedPublishWithRecordingDisabledMarksNoGap(t *testing.T) {
	cases := []struct {
		name string
		code apperr.Code
		text string
		arm  func(env *settleEnv)
	}{
		{"incomplete snapshot", errs.CodeAssetsPartial, "asset snapshot is incomplete", func(env *settleEnv) { env.partial = true }},
		{"stale scope", errs.CodeAssetsConfig, "asset collection scope changed", func(env *settleEnv) {
			env.fetchHook = func(context.Context, Unit) error {
				return env.gdb.Exec(`UPDATE cloud_accounts SET scope_revision = scope_revision + 1 WHERE id = ?`, env.row.ID).Error
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSettleEnv(t)
			env.record(true)
			env.seed("a", "b")
			env.record(false)
			env.ids = []string{"a"}
			tc.arm(env)
			before := env.state()
			require.Nil(t, before.Unit[0]["change_gap_started_at"])
			requireCode(t, env.run(), tc.code)
			requireStored(t, unitRun(t, env.gdb, "instance"), tc.code, tc.text)
			require.Equal(t, before, env.state(), "a rejected publish opens no gap")
			// Control: the next accepted disabled publish does open it.
			env.partial, env.fetchHook = false, nil
			require.NoError(t, env.run())
			require.NotNil(t, env.unitField("change_gap_started_at"))
		})
	}
}

func TestFailedRecoveryKeepsGapOpen(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	env.seed("a", "b")
	env.record(false)
	require.NoError(t, env.run())
	opened := env.state()
	require.NotNil(t, opened.Unit[0]["change_gap_started_at"])
	require.Nil(t, opened.Unit[0]["change_gap_ended_at"])
	baseline := opened.Unit[0]["change_baseline_at"]
	require.NotNil(t, baseline)

	env.record(true)
	env.ids = []string{"a"}
	t.Run("recovery fails", func(t *testing.T) {
		assetstest.FailChangeInserts(t, env.gdb, 0)
		requireCode(t, env.run(), apperr.CodeDBError)
	})
	failed := unitRun(t, env.gdb, "instance")
	requireStored(t, failed, apperr.CodeDBError, "asset persistence failed")
	require.Equal(t, opened, env.state(), "gap start, gap end and baseline are unchanged")

	require.NoError(t, env.run())
	retry := unitRun(t, env.gdb, "instance")
	require.Equal(t, "success", retry.Status)
	closed := env.state()
	require.Nil(t, closed.Unit[0]["change_gap_started_at"])
	require.Equal(t, baseline, closed.Unit[0]["change_baseline_at"])
	var endsAtRetry bool
	require.NoError(t, env.gdb.Raw(`SELECT u.change_gap_ended_at = r.started_at FROM assets_sync_units u, assets_sync_runs r
WHERE u.cloud_account_id = ? AND u.resource_type = 'instance' AND r.id = ?`, env.row.ID, retry.ID).Scan(&endsAtRetry).Error)
	require.True(t, endsAtRetry)
	require.Equal(t, []string{"missing_sweep:b"}, env.changeKeys(retry.ID))
}

func TestPartialUnitWritesNoChanges(t *testing.T) {
	env := newSettleEnv(t)
	env.record(true)
	first := env.seed("a", "b")
	env.ids, env.partial = []string{"a"}, true
	before := env.state()
	requireCode(t, env.run(), errs.CodeAssetsPartial)
	run := unitRun(t, env.gdb, "instance")
	requireStored(t, run, errs.CodeAssetsPartial, "asset snapshot is incomplete")
	require.Zero(t, env.publishes.Load())
	require.Equal(t, before, env.state())
	require.Equal(t, first.ID, env.fenceRunID())
	require.Empty(t, env.changeKeys(run.ID))
	var missing int64
	require.NoError(t, env.gdb.Raw(`SELECT count(*) FROM assets_changes WHERE kind = 'missing_sweep'`).Scan(&missing).Error)
	require.Zero(t, missing)
}

func TestRolloutFirstPublishIsBaseline(t *testing.T) {
	env := newSettleEnv(t)
	// A PR 1 publish: no recorder, so the unit row has no baseline.
	env.states = map[string]string{"a": "running", "b": "running", "c": "running"}
	env.seed("a", "b", "c")
	pre := env.state()
	require.Len(t, pre.Assets, 3)
	require.Nil(t, pre.Unit[0]["change_baseline_at"])
	require.Empty(t, pre.Changes)

	env.record(true)
	env.ids = []string{"a", "b", "d"}
	env.states = map[string]string{"a": "stopped", "b": "running", "d": "running"}
	require.NoError(t, env.run())
	run := unitRun(t, env.gdb, "instance")
	require.Equal(t, []string{"missing_sweep:c", "updated:a"}, env.changeKeys(run.ID), "no first_seen for the rollout interval")
	require.Equal(t, json.Number(strconv.FormatUint(run.ID, 10)), env.unitField("change_baseline_run_id"))
}
