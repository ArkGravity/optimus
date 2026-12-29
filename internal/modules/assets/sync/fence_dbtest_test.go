//go:build dbtest

package sync

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// admitTestUnit admits unit under its own successful planning head, as the
// engine does, and returns the unit carrying its DB token and sweep time.
func admitTestUnit(t *testing.T, gdb *gorm.DB, unit Unit) (Unit, Settlement) {
	t.Helper()
	ctx := context.Background()
	repo := runs.NewRepo(gdb)
	head, err := repo.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: unit.Scope.AccountID, Provider: unit.Scope.Provider, ScopeRevision: unit.Scope.Revision, Trigger: "manual", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	element := unitspec.Element(unitspec.Unit{Provider: unit.Scope.Provider, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone})
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		return repo.FinishPlanningSuccessTx(ctx, tx, head.ID, []string{element})
	}))
	run, err := repo.InsertUnit(ctx, runs.UnitRequest{ParentRunID: head.ID, CloudAccountID: unit.Scope.AccountID, Provider: unit.Scope.Provider, ScopeRevision: unit.Scope.Revision, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone, Trigger: "manual"})
	require.NoError(t, err)
	require.Positive(t, run.Attempt)
	unit.Attempt, unit.SweepAt = run.Attempt, run.StartedAt
	return unit, Settlement{RunID: run.ID, Attempt: run.Attempt, SweepAt: run.StartedAt}
}

// instanceSnapshot publishes ids through the real AWS instance publisher at
// the unit's fenced sweep time.
func instanceSnapshot(unit Unit, ids ...string) Snapshot {
	return statefulInstanceSnapshot(unit, nil, ids...)
}

// statefulInstanceSnapshot is instanceSnapshot with a native state per ID, so
// a publish can produce a recorded update.
func statefulInstanceSnapshot(unit Unit, states map[string]string, ids ...string) Snapshot {
	return Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
		items := make([]models.AWSInstance, len(ids))
		for i, id := range ids {
			items[i] = models.AWSInstance{InstanceID: id, State: states[id]}
		}
		deleted, err := UpsertInstancesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
		return Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
	}}
}

type fenceState struct {
	AcceptedAttempt       *int64
	AcceptedSweep         string
	AcceptedRunID         *uint64
	AcceptedScopeRevision *int64
}

// readFence returns the unit's fence row, or nil when none exists. The sweep
// time is read as text so -infinity survives.
func readFence(t *testing.T, db *gorm.DB, unit Unit) *fenceState {
	t.Helper()
	var rows []fenceState
	require.NoError(t, db.Raw(`SELECT accepted_attempt, accepted_sweep_at::text AS accepted_sweep, accepted_run_id, accepted_scope_revision
FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location).Scan(&rows).Error)
	if len(rows) == 0 {
		return nil
	}
	return &rows[0]
}

func fenceSweepEquals(t *testing.T, db *gorm.DB, unit Unit, at time.Time) bool {
	t.Helper()
	var equal bool
	require.NoError(t, db.Raw(`SELECT accepted_sweep_at = ?::timestamptz FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		at, unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location).Scan(&equal).Error)
	return equal
}

type instanceState struct {
	InstanceID string
	LastSeen   string
	Deleted    bool
}

func instanceStates(t *testing.T, db *gorm.DB) []instanceState {
	t.Helper()
	var rows []instanceState
	require.NoError(t, db.Raw(`SELECT instance_id, last_seen_at::text AS last_seen, deleted_at IS NOT NULL AS deleted FROM aws_instances ORDER BY instance_id`).Scan(&rows).Error)
	return rows
}

func dbNow(t *testing.T, db *gorm.DB) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, db.Raw(`SELECT date_trunc('microseconds', clock_timestamp())`).Scan(&now).Error)
	return now
}

func awsFenceAccount(t *testing.T) (*gorm.DB, *models.CloudAccount, Unit) {
	t.Helper()
	gdb, row := setupScopedAccount(t)
	unit := regionUnit("instance", "us-east-1")
	unit.Scope = account.CaptureScope(*row)
	return gdb, row, unit
}

func setFenceInitObserved(t *testing.T, fn func(tx *gorm.DB)) {
	t.Helper()
	fenceInitObserved = fn
	t.Cleanup(func() { fenceInitObserved = nil })
}

func TestFenceStaleAttemptRejected(t *testing.T) {
	for _, winner := range []string{"empty", "non-empty"} {
		t.Run(winner, func(t *testing.T) {
			gdb, row, unit := awsFenceAccount(t)
			require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: row.ID, Region: "us-east-1", InstanceID: "old", LastSeenAt: time.Now().Add(-time.Hour)}).Error)
			a, sa := admitTestUnit(t, gdb, unit)
			b, sb := admitTestUnit(t, gdb, unit)
			require.Greater(t, b.Attempt, a.Attempt)
			var ids []string
			if winner == "non-empty" {
				ids = []string{"b-row"}
			}
			_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, b, instanceSnapshot(b, ids...), sb)
			require.NoError(t, err)
			rowsBefore, fenceBefore := instanceStates(t, gdb), readFence(t, gdb, unit)
			require.NotNil(t, fenceBefore)
			require.Equal(t, b.Attempt, *fenceBefore.AcceptedAttempt)
			require.Equal(t, sb.RunID, *fenceBefore.AcceptedRunID)

			// The older fetch would revive "old" and add its own row.
			_, err = PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, a, instanceSnapshot(a, "old", "a-row"), sa)
			require.ErrorIs(t, err, ErrStaleAttempt)
			require.Equal(t, rowsBefore, instanceStates(t, gdb))
			require.Equal(t, fenceBefore, readFence(t, gdb, unit))
		})
	}
}

// TestStaleWinnerMatrix: with the change observer wired (recorder enabled or
// disabled), an older attempt behind an accepted fence is rejected before the
// observer runs and leaves the full state, gaps and the winner's change rows
// unchanged.
func TestStaleWinnerMatrix(t *testing.T) {
	for _, winner := range []string{"empty", "non-empty"} {
		for _, enabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/recording=%t", winner, enabled), func(t *testing.T) {
				gdb, row, unit := awsFenceAccount(t)
				fx := &assetstest.Env{DB: gdb, Account: row, Runs: runs.NewRepo(gdb)}
				recorder := changes.NewRecorder(enabled)
				require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: row.ID, Region: "us-east-1", InstanceID: "old", LastSeenAt: time.Now().Add(-time.Hour)}).Error)
				a, sa := admitTestUnit(t, gdb, unit)
				b, sb := admitTestUnit(t, gdb, unit)
				var ids []string
				if winner == "non-empty" {
					ids = []string{"b-row"}
				}
				_, err := PublishSnapshot(context.Background(), gdb, observedDeps(t, gdb, recorder, b, sb), b, instanceSnapshot(b, ids...), sb)
				require.NoError(t, err)
				spec := unitSpec(unit)
				before := fx.Snapshot(t, spec)
				require.Len(t, before.Unit, 1)
				if enabled {
					require.Nil(t, before.Unit[0]["change_gap_started_at"])
					require.Equal(t, []string{"missing_sweep:old"}, changeKeysOf(fx.ChangesForRun(t, sb.RunID)))
				} else {
					require.NotNil(t, before.Unit[0]["change_gap_started_at"], "the disabled recorder still marks the gap")
					require.Empty(t, fx.ChangesForRun(t, sb.RunID))
				}

				_, err = PublishSnapshot(context.Background(), gdb, observedDeps(t, gdb, recorder, a, sa), a, instanceSnapshot(a, "old", "a-row"), sa)
				require.ErrorIs(t, err, ErrStaleAttempt)
				require.Equal(t, errs.CodeAssetsSyncBusy, safeProviderError(err).Code)
				require.Equal(t, before, fx.Snapshot(t, spec))
				require.Empty(t, fx.ChangesForRun(t, sa.RunID))
			})
		}
	}
}

func TestFenceOrderedAttemptsBothSucceed(t *testing.T) {
	gdb, _, unit := awsFenceAccount(t)
	a, sa := admitTestUnit(t, gdb, unit)
	b, sb := admitTestUnit(t, gdb, unit)
	require.True(t, b.SweepAt.After(a.SweepAt))
	_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, a, instanceSnapshot(a, "x"), sa)
	require.NoError(t, err)
	_, err = PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, b, instanceSnapshot(b, "x"), sb)
	require.NoError(t, err)
	fence := readFence(t, gdb, unit)
	require.Equal(t, b.Attempt, *fence.AcceptedAttempt)
	require.Equal(t, sb.RunID, *fence.AcceptedRunID)
	require.True(t, fenceSweepEquals(t, gdb, unit, b.SweepAt))
}

func TestFenceEqualOrReversedSweepRejected(t *testing.T) {
	for name, offset := range map[string]string{"equal": "0 seconds", "reversed": "1 second"} {
		t.Run(name, func(t *testing.T) {
			gdb, _, unit := awsFenceAccount(t)
			b, sb := admitTestUnit(t, gdb, unit)
			// A lower accepted token with the same or a later sweep time: the DB
			// clock stepped back, so the order is ambiguous.
			require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, accepted_attempt, accepted_sweep_at)
VALUES (?, ?, ?, ?, ?, ?, ?::timestamptz + ?::interval)`, unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location, unit.Region, b.Attempt-1, b.SweepAt, offset).Error)
			before := readFence(t, gdb, unit)
			_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, b, instanceSnapshot(b, "x"), sb)
			require.ErrorIs(t, err, ErrStaleAttempt)
			require.Equal(t, before, readFence(t, gdb, unit))
			require.Empty(t, instanceStates(t, gdb))
		})
	}
}

func TestFencePruneBoundaryMovesForward(t *testing.T) {
	gdb, _, unit := awsFenceAccount(t)
	a, sa := admitTestUnit(t, gdb, unit)
	_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, a, instanceSnapshot(a, "kept", "gone"), sa)
	require.NoError(t, err)
	b, sb := admitTestUnit(t, gdb, unit)
	stats, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, b, instanceSnapshot(b, "kept"), sb)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.SoftDeleted)
	states := instanceStates(t, gdb)
	require.Len(t, states, 2)
	require.Equal(t, "gone", states[0].InstanceID)
	require.True(t, states[0].Deleted, "a row last seen at A's sweep is pruned by B when absent")
	require.Equal(t, "kept", states[1].InstanceID)
	require.False(t, states[1].Deleted)
}

// gcpFenceAccount turns the scoped account into a GCP project with two regions
// and seeds a second GCP account for neighbour rows.
func gcpFenceAccount(t *testing.T) (*gorm.DB, *models.CloudAccount, uint64) {
	t.Helper()
	gdb, row := setupScopedAccount(t)
	require.NoError(t, gdb.Model(row).Updates(map[string]any{"provider": "gcp", "project_id": "fence-project", "enabled_regions": models.StringArray{"us-central1", "europe-west1"}}).Error)
	require.NoError(t, gdb.First(row, row.ID).Error)
	key := dbtest.SeedCloudKey(t, gdb, "neighbour-key-"+t.Name())
	other := dbtest.SeedCloudAccount(t, gdb, key.ID, "neighbour-account-"+t.Name(), "us-central1")
	require.NoError(t, gdb.Model(other).Updates(map[string]any{"provider": "gcp", "project_id": "other-project"}).Error)
	return gdb, row, other.ID
}

// seedNeighbours writes rows far in the future that share a table, account,
// region or zone family with the tested units but belong to other units.
func seedNeighbours(t *testing.T, gdb *gorm.DB, accountID, otherAccountID uint64, at time.Time) {
	t.Helper()
	require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: accountID, Region: "us-central1", Zone: "us-central1-b", InstanceID: "sibling-zone", LastSeenAt: at}).Error)
	require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: accountID, Region: "europe-west1", Zone: "europe-west1-b", InstanceID: "other-region", LastSeenAt: at}).Error)
	require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: otherAccountID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "other-account", LastSeenAt: at}).Error)
	require.NoError(t, gdb.Create(&models.GCPNetwork{CloudAccountID: otherAccountID, NetworkID: "other-account-network", LastSeenAt: at}).Error)
	// A regional subnet must not move the global network unit's boundary.
	require.NoError(t, gdb.Create(&models.GCPSubnet{CloudAccountID: accountID, Region: "us-central1", SubnetID: "regional-subnet", LastSeenAt: at}).Error)
}

func zoneInstanceUnit(row *models.CloudAccount) Unit {
	return Unit{Key: "instance/us-central1-a", ResourceType: "instance", LocationType: "zone", Location: "us-central1-a", Region: "us-central1", Zone: "us-central1-a", Budget: time.Second, Scope: account.CaptureScope(*row)}
}

// zonePruneSnapshot mimics the GCP zone publisher's prune for an empty sweep.
func zonePruneSnapshot(unit Unit) Snapshot {
	return Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
		result := tx.WithContext(ctx).Where("cloud_account_id = ? AND zone = ? AND last_seen_at < ?", unit.Scope.AccountID, unit.Zone, unit.SweepAt).Delete(&models.GCPInstance{})
		return Stats{SoftDeleted: result.RowsAffected}, result.Error
	}}
}

func TestFenceRolloutInitFromLastSeen(t *testing.T) {
	t.Run("sweep not newer than pre-1B rows is rejected and leaves no fence row", func(t *testing.T) {
		gdb, row, other := gcpFenceAccount(t)
		now := dbNow(t, gdb)
		latest := now.Add(2 * time.Hour)
		require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: row.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "live", LastSeenAt: now.Add(time.Hour)}).Error)
		tomb := models.GCPInstance{CloudAccountID: row.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "tomb", LastSeenAt: latest}
		require.NoError(t, gdb.Create(&tomb).Error)
		require.NoError(t, gdb.Delete(&tomb).Error)
		seedNeighbours(t, gdb, row.ID, other, now.Add(5*time.Hour))
		unit, settlement := admitTestUnit(t, gdb, zoneInstanceUnit(row))
		observed := false
		setFenceInitObserved(t, func(tx *gorm.DB) {
			observed = true
			require.True(t, fenceSweepEquals(t, tx, unit, latest), "tombstones count and neighbours do not")
		})
		_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, unit, zonePruneSnapshot(unit), settlement)
		require.ErrorIs(t, err, ErrStaleAttempt)
		require.True(t, observed)
		require.Nil(t, readFence(t, gdb, unit), "the rollout insert rolls back with the rejected attempt")
	})
	t.Run("newer sweep is accepted and overwrites the initial value", func(t *testing.T) {
		gdb, row, other := gcpFenceAccount(t)
		now := dbNow(t, gdb)
		latest := now.Add(-time.Hour)
		require.NoError(t, gdb.Create(&models.GCPInstance{CloudAccountID: row.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "live", LastSeenAt: latest}).Error)
		tomb := models.GCPInstance{CloudAccountID: row.ID, Region: "us-central1", Zone: "us-central1-a", InstanceID: "tomb", LastSeenAt: latest.Add(-time.Hour)}
		require.NoError(t, gdb.Create(&tomb).Error)
		require.NoError(t, gdb.Delete(&tomb).Error)
		// Future neighbours would reject the attempt if they leaked into T.
		seedNeighbours(t, gdb, row.ID, other, now.Add(5*time.Hour))
		unit, settlement := admitTestUnit(t, gdb, zoneInstanceUnit(row))
		setFenceInitObserved(t, func(tx *gorm.DB) {
			require.True(t, fenceSweepEquals(t, tx, unit, latest))
		})
		stats, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, unit, zonePruneSnapshot(unit), settlement)
		require.NoError(t, err)
		require.EqualValues(t, 1, stats.SoftDeleted)
		require.True(t, fenceSweepEquals(t, gdb, unit, unit.SweepAt))
		require.Equal(t, unit.Attempt, *readFence(t, gdb, unit).AcceptedAttempt)
	})
	t.Run("empty unit starts at -infinity", func(t *testing.T) {
		gdb, row, other := gcpFenceAccount(t)
		seedNeighbours(t, gdb, row.ID, other, dbNow(t, gdb).Add(5*time.Hour))
		network := Unit{Key: "network/global", ResourceType: "network", LocationType: "global", Location: "global", Budget: time.Second, Scope: account.CaptureScope(*row)}
		unit, settlement := admitTestUnit(t, gdb, network)
		setFenceInitObserved(t, func(tx *gorm.DB) {
			fence := readFence(t, tx, unit)
			require.NotNil(t, fence)
			require.Equal(t, "-infinity", fence.AcceptedSweep)
			require.Nil(t, fence.AcceptedAttempt)
			var model models.AssetsSyncUnit
			require.NoError(t, tx.Where("cloud_account_id = ? AND resource_type = ?", row.ID, "network").First(&model).Error)
			require.Equal(t, pgtype.NegativeInfinity, model.AcceptedSweepAt.InfinityModifier)
		})
		_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, unit, Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(context.Context, *gorm.DB) (Stats, error) { return Stats{}, nil }}, settlement)
		require.NoError(t, err)
		require.True(t, fenceSweepEquals(t, gdb, unit, unit.SweepAt))
	})
}

// TestSyncUnitGormWritesNegativeInfinity proves a fence row created through
// gorm with a -infinity sentinel is stored as -infinity and accepts a first
// attempt.
func TestSyncUnitGormWritesNegativeInfinity(t *testing.T) {
	gdb, _, unit := awsFenceAccount(t)
	require.NoError(t, gdb.Create(&models.AssetsSyncUnit{CloudAccountID: unit.Scope.AccountID, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region,
		AcceptedSweepAt: pgtype.Timestamptz{Valid: true, InfinityModifier: pgtype.NegativeInfinity}}).Error)
	require.Equal(t, "-infinity", readFence(t, gdb, unit).AcceptedSweep)
	admitted, settlement := admitTestUnit(t, gdb, unit)
	_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, admitted, instanceSnapshot(admitted), settlement)
	require.NoError(t, err)
	require.True(t, fenceSweepEquals(t, gdb, unit, admitted.SweepAt))
}

func TestFenceSettlementMismatch(t *testing.T) {
	type mutate func(unit *Unit, snap *Snapshot, s *Settlement, other Settlement)
	cases := map[string]mutate{
		"snapshot token differs from unit": func(_ *Unit, snap *Snapshot, _ *Settlement, _ Settlement) { snap.Attempt++ },
		"consistent tokens differ from the run row": func(u *Unit, snap *Snapshot, s *Settlement, _ Settlement) {
			u.Attempt += 1000
			snap.Attempt, s.Attempt = u.Attempt, u.Attempt
		},
		"matching token with wrong sweep time": func(u *Unit, snap *Snapshot, s *Settlement, _ Settlement) {
			u.SweepAt = u.SweepAt.Add(time.Microsecond)
			snap.SweepAt, s.SweepAt = u.SweepAt, u.SweepAt
		},
		"snapshot sweep time differs from unit": func(_ *Unit, snap *Snapshot, _ *Settlement, _ Settlement) {
			snap.SweepAt = snap.SweepAt.Add(time.Microsecond)
		},
		"settlement names another run": func(_ *Unit, _ *Snapshot, s *Settlement, other Settlement) { s.RunID = other.RunID },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			gdb, _, unit := awsFenceAccount(t)
			first, sFirst := admitTestUnit(t, gdb, unit)
			_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, first, instanceSnapshot(first, "x"), sFirst)
			require.NoError(t, err)
			database := regionUnit("database", "us-east-1")
			database.Scope = unit.Scope
			_, sOther := admitTestUnit(t, gdb, database)
			admitted, settlement := admitTestUnit(t, gdb, unit)
			published := false
			snap := Snapshot{Complete: true, Attempt: admitted.Attempt, SweepAt: admitted.SweepAt, Publish: func(context.Context, *gorm.DB) (Stats, error) {
				published = true
				return Stats{}, nil
			}}
			change(&admitted, &snap, &settlement, sOther)
			rowsBefore, fenceBefore := instanceStates(t, gdb), readFence(t, gdb, unit)
			_, err = PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, admitted, snap, settlement)
			require.ErrorIs(t, err, ErrStaleAttempt)
			require.False(t, published)
			require.Equal(t, rowsBefore, instanceStates(t, gdb))
			require.Equal(t, fenceBefore, readFence(t, gdb, unit))
		})
	}
}

func TestVerifySweepRejectsForeignTimestamp(t *testing.T) {
	gdb, row, unit := awsFenceAccount(t)
	unit, settlement := admitTestUnit(t, gdb, unit)
	_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, unit, Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (Stats, error) {
		// A publisher consulting the host clock instead of the fenced sweep time.
		err := tx.WithContext(ctx).Create(&models.AWSInstance{CloudAccountID: row.ID, Region: unit.Region, InstanceID: "host-clock", LastSeenAt: time.Now()}).Error
		return Stats{Seen: 1}, err
	}}, settlement)
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrStaleAttempt))
	biz, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeDBError, biz.Code)
	require.Empty(t, instanceStates(t, gdb))
	require.Nil(t, readFence(t, gdb, unit))
}

func TestFenceEmptySuccessAdvances(t *testing.T) {
	gdb, row, unit := awsFenceAccount(t)
	first, sFirst := admitTestUnit(t, gdb, unit)
	_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, first, instanceSnapshot(first, "x"), sFirst)
	require.NoError(t, err)
	next, sNext := admitTestUnit(t, gdb, unit)
	stats, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, next, instanceSnapshot(next), sNext)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.SoftDeleted)
	fence := readFence(t, gdb, unit)
	require.Equal(t, next.Attempt, *fence.AcceptedAttempt)
	require.Equal(t, sNext.RunID, *fence.AcceptedRunID)
	require.Equal(t, row.ScopeRevision, *fence.AcceptedScopeRevision)
	require.True(t, fenceSweepEquals(t, gdb, unit, next.SweepAt))
}

// TestFenceRowIsNotLiveScope: fence rows outlive account soft deletion and
// region removal, but the scope lock runs first, so a stale fence row never
// lets a publish through and is left untouched.
func TestFenceRowIsNotLiveScope(t *testing.T) {
	for _, change := range []string{"account deleted", "region removed"} {
		t.Run(change, func(t *testing.T) {
			gdb, row, unit := awsFenceAccount(t)
			first, sFirst := admitTestUnit(t, gdb, unit)
			_, err := PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, first, instanceSnapshot(first, "x"), sFirst)
			require.NoError(t, err)
			next, sNext := admitTestUnit(t, gdb, unit)
			switch change {
			case "account deleted":
				require.NoError(t, gdb.Delete(row).Error)
			case "region removed":
				require.NoError(t, gdb.Model(row).Update("enabled_regions", models.StringArray{"us-west-2"}).Error)
			}
			before := readFence(t, gdb, unit)
			require.NotNil(t, before)
			_, err = PublishSnapshot(context.Background(), gdb, PublishDeps{Runs: runs.NewRepo(gdb)}, next, instanceSnapshot(next), sNext)
			require.ErrorIs(t, err, account.ErrScopeIneligible)
			require.Equal(t, before, readFence(t, gdb, unit))
		})
	}
}
