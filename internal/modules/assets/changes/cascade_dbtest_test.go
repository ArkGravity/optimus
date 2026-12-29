//go:build dbtest

package changes_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// cascadeEnv is a GCP account in two regions with four unit rows, each
// with a baseline: a global unit, a removed-region regional and zone unit,
// and a kept-region regional unit.
type cascadeEnv struct {
	*capEnv
	global, removed, removedZone, kept unitspec.Unit
	baselineAt                         time.Time
	rows                               []changes.ExitRow
}

func newCascadeEnv(t *testing.T) *cascadeEnv {
	t.Helper()
	e := &cascadeEnv{
		capEnv:      newCapEnv(t, "gcp", "us-central1", "europe-west1"),
		global:      unitspec.Unit{Provider: "gcp", ResourceType: "network", LocationType: "global", Location: "global"},
		removed:     unitspec.Unit{Provider: "gcp", ResourceType: "subnet", LocationType: "region", Location: "us-central1", Region: "us-central1"},
		removedZone: unitspec.Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: "us-central1-a", Region: "us-central1", Zone: "us-central1-a"},
		kept:        unitspec.Unit{Provider: "gcp", ResourceType: "subnet", LocationType: "region", Location: "europe-west1", Region: "europe-west1"},
		baselineAt:  time.Date(2026, 12, 1, 8, 0, 0, 123456000, time.UTC),
	}
	for _, u := range e.units() {
		e.SeedUnit(t, u, &e.baselineAt, nil, nil)
	}
	require.NoError(t, e.DB.Exec("UPDATE assets_sync_units SET change_baseline_run_id = 77 WHERE cloud_account_id = ?", e.Account.ID).Error)
	lastSeen := time.Date(2026, 12, 20, 9, 30, 0, 654321000, time.UTC)
	seeded := e.Seed(t,
		assetstest.Row{Table: "gcp_subnets", NativeID: "subnet-a", Region: "us-central1", LastSeenAt: lastSeen},
		assetstest.Row{Table: "gcp_instances", NativeID: "vm-a", Region: "us-central1", Zone: "us-central1-a", LastSeenAt: lastSeen.Add(time.Minute)},
	)
	for _, r := range seeded {
		e.rows = append(e.rows, changes.ExitRow{Table: r.Table, AssetRowID: r.ID, NativeID: r.NativeID, Region: r.Region, LastSeenAt: r.LastSeenAt})
	}
	return e
}

func (e *cascadeEnv) units() []unitspec.Unit {
	return []unitspec.Unit{e.global, e.removed, e.removedZone, e.kept}
}

// unitRows returns the unit rows of every seeded unit, as stored.
func (e *cascadeEnv) unitRows(t *testing.T) map[string][]map[string]any {
	t.Helper()
	out := map[string][]map[string]any{}
	for _, u := range e.units() {
		out[unitspec.Identity(u)] = e.Snapshot(t, u).Unit
	}
	return out
}

type unitChangeState struct {
	ChangeBaselineAt    *time.Time
	ChangeBaselineRunID *uint64
	ChangeGapStartedAt  *time.Time
	ChangeGapEndedAt    *time.Time
}

func (e *cascadeEnv) unitState(t *testing.T, u unitspec.Unit) unitChangeState {
	t.Helper()
	var rows []unitChangeState
	require.NoError(t, e.DB.Raw(`SELECT change_baseline_at, change_baseline_run_id, change_gap_started_at, change_gap_ended_at FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		e.Account.ID, u.ResourceType, u.LocationType, u.Location).Scan(&rows).Error)
	require.Len(t, rows, 1)
	return rows[0]
}

// dbNow reads the database clock, as a cascade does.
func dbNow(t *testing.T, db *gorm.DB) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, db.Raw("SELECT clock_timestamp()").Scan(&now).Error)
	return now
}

// record runs one cascade write in its own committed transaction.
func (e *cascadeEnv) record(t *testing.T, r *changes.Recorder, cc changes.CascadeContext, rows []changes.ExitRow) error {
	t.Helper()
	return e.DB.Transaction(func(tx *gorm.DB) error { return r.RecordCascadeTx(context.Background(), tx, cc, rows) })
}

// requireExits asserts the cascade rows: one per exit row, the M3 NULL
// projection and the scalar context.
func (e *cascadeEnv) requireExits(t *testing.T, kind, source string, revision int64, now time.Time) {
	t.Helper()
	var shaped int64
	require.NoError(t, e.DB.Raw(`SELECT count(*) FROM assets_changes WHERE cloud_account_id = ?
  AND kind = ? AND source = ? AND evidence = 'local_scope'
  AND before IS NULL AND after IS NULL AND changed_fields = '{}'
  AND run_id IS NULL AND round_id IS NULL AND trigger IS NULL
  AND triggered_by_user_id = ? AND scope_revision = ? AND projection_version = 1
  AND observed_at = ? AND asset_deleted_at = ?`,
		e.Account.ID, kind, source, *e.actor, revision, now, now).Scan(&shaped).Error)
	require.EqualValues(t, len(e.rows), shaped)
	var all int64
	require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes WHERE cloud_account_id = ?", e.Account.ID).Scan(&all).Error)
	require.EqualValues(t, len(e.rows), all, "no other change rows")
	for _, r := range e.rows {
		var got []change
		require.NoError(t, e.DB.Raw(`SELECT family, kind, evidence, native_id, region, asset_row_id, changed_fields::text AS changed_fields,
  before::text AS before, after::text AS after, previous_observed_at, asset_deleted_at, observed_at, source, scope_revision,
  run_id, round_id, triggered_by_user_id, trigger, projection_version
FROM assets_changes WHERE cloud_account_id = ? AND provider = 'gcp' AND asset_row_id = ? AND native_id = ?`, e.Account.ID, r.AssetRowID, r.NativeID).Scan(&got).Error)
		require.Len(t, got, 1, r.NativeID)
		_, d, ok := unitspec.DescriptorByTable(r.Table)
		require.True(t, ok)
		require.Equal(t, d.Family, got[0].Family)
		require.Equal(t, r.Region, got[0].Region)
		require.NotNil(t, got[0].PreviousObservedAt)
		require.True(t, r.LastSeenAt.Equal(*got[0].PreviousObservedAt), "previous_observed_at = last_seen_at")
		require.True(t, now.Equal(got[0].ObservedAt))
	}
}

func TestCascadeWriterScopeRemoved(t *testing.T) {
	e := newCascadeEnv(t)
	before := e.unitRows(t)
	now := dbNow(t, e.DB)
	require.NoError(t, e.record(t, changes.NewRecorder(true), changes.CascadeContext{
		AccountID: e.Account.ID, Source: changes.SourceScopeChange, ScopeRevision: 4, ActorID: e.actor,
		Regions: []string{"us-central1"}, Now: now,
	}, e.rows))
	e.requireExits(t, changes.KindScopeRemoved, changes.SourceScopeChange, 4, now)
	after := e.unitRows(t)
	// Only the removed region's units reset their baseline; gaps untouched.
	for _, u := range []unitspec.Unit{e.removed, e.removedZone} {
		require.Equal(t, unitChangeState{}, e.unitState(t, u), unitspec.Identity(u))
	}
	for _, u := range []unitspec.Unit{e.global, e.kept} {
		require.Equal(t, before[unitspec.Identity(u)], after[unitspec.Identity(u)], unitspec.Identity(u))
	}
}

func TestCascadeWriterAccountDeleted(t *testing.T) {
	e := newCascadeEnv(t)
	before := e.unitRows(t)
	now := dbNow(t, e.DB)
	require.NoError(t, e.record(t, changes.NewRecorder(true), changes.CascadeContext{
		AccountID: e.Account.ID, Source: changes.SourceAccountDelete, ScopeRevision: 3, ActorID: e.actor, Now: now,
	}, e.rows))
	e.requireExits(t, changes.KindAccountDeleted, changes.SourceAccountDelete, 3, now)
	require.Equal(t, before, e.unitRows(t), "deletion changes no unit row")
}

func TestCascadeWriterDisabled(t *testing.T) {
	countChanges := func(t *testing.T, e *cascadeEnv) int64 {
		var n int64
		require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes WHERE cloud_account_id = ?", e.Account.ID).Scan(&n).Error)
		return n
	}
	t.Run("removal", func(t *testing.T) {
		e := newCascadeEnv(t)
		before := e.unitRows(t)
		now := dbNow(t, e.DB)
		require.NoError(t, e.record(t, changes.NewRecorder(false), changes.CascadeContext{
			AccountID: e.Account.ID, Source: changes.SourceScopeChange, ScopeRevision: 4, ActorID: e.actor,
			Regions: []string{"us-central1"}, Now: now,
		}, e.rows))
		require.Zero(t, countChanges(t, e))
		for _, u := range []unitspec.Unit{e.removed, e.removedZone} {
			s := e.unitState(t, u)
			require.Nil(t, s.ChangeBaselineAt)
			require.Nil(t, s.ChangeBaselineRunID)
			require.NotNil(t, s.ChangeGapStartedAt)
			require.True(t, now.Equal(*s.ChangeGapStartedAt))
			require.Nil(t, s.ChangeGapEndedAt)
		}
		after := e.unitRows(t)
		for _, u := range []unitspec.Unit{e.global, e.kept} {
			require.Equal(t, before[unitspec.Identity(u)], after[unitspec.Identity(u)], unitspec.Identity(u))
		}
	})
	t.Run("deletion", func(t *testing.T) {
		e := newCascadeEnv(t)
		now := dbNow(t, e.DB)
		require.NoError(t, e.record(t, changes.NewRecorder(false), changes.CascadeContext{
			AccountID: e.Account.ID, Source: changes.SourceAccountDelete, ScopeRevision: 3, ActorID: e.actor, Now: now,
		}, e.rows))
		require.Zero(t, countChanges(t, e))
		for _, u := range e.units() {
			s := e.unitState(t, u)
			require.Nil(t, s.ChangeBaselineAt, unitspec.Identity(u))
			require.Nil(t, s.ChangeBaselineRunID, unitspec.Identity(u))
			require.NotNil(t, s.ChangeGapStartedAt, unitspec.Identity(u))
			require.True(t, now.Equal(*s.ChangeGapStartedAt), unitspec.Identity(u))
		}
	})
	t.Run("zero_rows", func(t *testing.T) {
		for _, cc := range []func(e *cascadeEnv, now time.Time) changes.CascadeContext{
			func(e *cascadeEnv, now time.Time) changes.CascadeContext {
				return changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceScopeChange, ScopeRevision: 4, Regions: []string{"us-central1"}, Now: now}
			},
			func(e *cascadeEnv, now time.Time) changes.CascadeContext {
				return changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceAccountDelete, ScopeRevision: 4, Now: now}
			},
		} {
			e := newCascadeEnv(t)
			now := dbNow(t, e.DB)
			require.NoError(t, e.record(t, changes.NewRecorder(false), cc(e, now), nil))
			require.Zero(t, countChanges(t, e))
			for _, u := range []unitspec.Unit{e.removed, e.removedZone} {
				s := e.unitState(t, u)
				require.Nil(t, s.ChangeBaselineAt, "units reset even when nothing was soft-deleted")
				require.NotNil(t, s.ChangeGapStartedAt)
				require.True(t, now.Equal(*s.ChangeGapStartedAt))
			}
		}
	})
	t.Run("rows_not_built", func(t *testing.T) {
		e := newCascadeEnv(t)
		now := dbNow(t, e.DB)
		// An unknown table fails only the enabled recorder: the disabled one
		// returns before building rows.
		require.NoError(t, e.record(t, changes.NewRecorder(false), changes.CascadeContext{
			AccountID: e.Account.ID, Source: changes.SourceAccountDelete, ScopeRevision: 4, Now: now,
		}, []changes.ExitRow{{Table: "cloud_accounts", AssetRowID: 1}}))
		require.Zero(t, countChanges(t, e))
	})
	t.Run("existing_gap_kept", func(t *testing.T) {
		e := newCascadeEnv(t)
		gap := time.Date(2026, 12, 10, 1, 2, 3, 456789000, time.UTC)
		e.SeedUnit(t, e.removed, &e.baselineAt, &gap, nil)
		now := dbNow(t, e.DB)
		for _, cc := range []changes.CascadeContext{
			{AccountID: e.Account.ID, Source: changes.SourceScopeChange, ScopeRevision: 4, ActorID: e.actor, Regions: []string{"us-central1"}, Now: now},
			{AccountID: e.Account.ID, Source: changes.SourceAccountDelete, ScopeRevision: 4, ActorID: e.actor, Now: now},
		} {
			require.NoError(t, e.record(t, changes.NewRecorder(false), cc, e.rows))
			s := e.unitState(t, e.removed)
			require.NotNil(t, s.ChangeGapStartedAt)
			require.True(t, gap.Equal(*s.ChangeGapStartedAt), "COALESCE keeps the open gap start")
			require.Nil(t, s.ChangeBaselineAt)
		}
		require.Zero(t, countChanges(t, e))
	})
}

func TestCascadeWriterRejectsInvalidContext(t *testing.T) {
	e := newCascadeEnv(t)
	before := e.unitRows(t)
	now := dbNow(t, e.DB)
	for name, tc := range map[string]struct {
		cc   changes.CascadeContext
		rows []changes.ExitRow
		// enabledOnly: the disabled recorder builds no rows, so it never
		// inspects them.
		enabledOnly bool
	}{
		"unknown source":         {cc: changes.CascadeContext{AccountID: e.Account.ID, Source: "sync", Now: now}, rows: e.rows},
		"removal without region": {cc: changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceScopeChange, Now: now}, rows: e.rows},
		"deletion with regions":  {cc: changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceAccountDelete, Regions: []string{"us-central1"}, Now: now}, rows: e.rows},
		"zero time":              {cc: changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceAccountDelete}, rows: e.rows},
		"unknown table":          {cc: changes.CascadeContext{AccountID: e.Account.ID, Source: changes.SourceAccountDelete, Now: now}, rows: []changes.ExitRow{{Table: "cloud_accounts", AssetRowID: 1}}, enabledOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, enabled := range []bool{true, false} {
				if enabled || !tc.enabledOnly {
					require.Error(t, e.record(t, changes.NewRecorder(enabled), tc.cc, tc.rows))
				}
			}
		})
	}
	var n int64
	require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes").Scan(&n).Error)
	require.Zero(t, n)
	require.Equal(t, before, e.unitRows(t))
}
