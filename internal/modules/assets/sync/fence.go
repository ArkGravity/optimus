package sync

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// ErrStaleAttempt rejects an attempt that is not strictly newer than the
// unit's accepted attempt, by both its DB token and its DB sweep time, or
// whose snapshot does not match its own run row.
var ErrStaleAttempt = errors.New("a newer sync of this unit already committed")

// fenceInitObserved is a test seam called inside the publish transaction
// right after the rollout insert, before the fence row is locked.
var fenceInitObserved func(tx *gorm.DB)

func unitSpec(unit Unit) unitspec.Unit {
	return unitspec.Unit{Provider: unit.Scope.Provider, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone}
}

// unitDescriptors returns the tables of a matrix unit. A unit outside the
// matrix cannot be fenced or verified and is a configuration failure.
func unitDescriptors(unit Unit) ([]unitspec.Descriptor, error) {
	spec := unitSpec(unit)
	if unitspec.Validate(spec) != nil {
		return nil, planConfigError()
	}
	ds := unitspec.Descriptors(spec.Provider, spec.ResourceType)
	if len(ds) == 0 {
		return nil, planConfigError()
	}
	return ds, nil
}

func fenceDBError(cause error) error {
	return apperr.Wrap(cause, apperr.CodeDBError, "common.database_error", "asset persistence failed")
}

// typedOutcomes are the failures a persistence boundary passes through
// unchanged: run and fence sentinels, scope changes, cancellation and test
// crashes. Business errors pass through as well.
var typedOutcomes = []error{
	context.Canceled, context.DeadlineExceeded,
	runs.ErrRunNotRunning, runs.ErrRunInterrupted, runs.ErrAttemptMismatch, runs.ErrAdmissionRefused,
	ErrStaleAttempt, ErrIncompleteSnapshot, ErrIdentityVerification, ErrCommitUnknown, ErrSweepIneligible,
	account.ErrScopeIneligible, errSimulatedCrash,
}

// persistenceError classifies a failure crossing a persistence boundary (the
// publish transaction, the planning transaction): typed outcomes keep their
// classification, anything else is a database failure stored as 10002
// "asset persistence failed", never with driver text and never as the
// provider fallback 43208.
func persistenceError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := apperr.AsBiz(err); ok {
		return err
	}
	for _, typed := range typedOutcomes {
		if errors.Is(err, typed) {
			return err
		}
	}
	return fenceDBError(err)
}

// checkFenceTx creates the unit's fence row on first use and accepts the
// attempt only if its token and sweep time are strictly newer than the
// accepted ones and the settlement matches the attempt's own run row, which
// must still be running and unexpired (unit runs always carry the head's
// expires_at, so expired(r, t) reduces to expires_at <= t). A run already
// finalised by the reaper or a failure path can therefore never publish. The
// fence row stays locked until the publish transaction ends.
func checkFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error {
	ds, err := unitDescriptors(unit)
	if err != nil {
		return err
	}
	db := tx.WithContext(ctx)
	// Rollout: a first 1B attempt must be newer than anything a pre-1B writer
	// published, so the initial sweep time is the unit's newest last_seen_at
	// over live rows and tombstones alike. The scan runs only while the unit
	// row is missing; the account lock serialises creation and the conflict
	// clause stays as a backstop.
	maxParts := make([]string, 0, len(ds))
	var args []any
	spec := unitSpec(unit)
	for _, d := range ds {
		where, whereArgs, err := unitspec.LocationPredicate(d, unit.Scope.AccountID, spec)
		if err != nil {
			return planConfigError()
		}
		maxParts = append(maxParts, "SELECT max(last_seen_at) AS m FROM "+d.Table+" WHERE "+where)
		args = append(args, whereArgs...)
	}
	insert := `INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, zone, accepted_sweep_at)
SELECT ?, ?, ?, ?, ?, ?, COALESCE((SELECT max(m) FROM (` + strings.Join(maxParts, " UNION ALL ") + `) AS seen), '-infinity'::timestamptz)
WHERE NOT EXISTS (SELECT 1 FROM assets_sync_units u
                   WHERE u.cloud_account_id = ? AND u.resource_type = ? AND u.location_type = ? AND u.location = ?)
ON CONFLICT (cloud_account_id, resource_type, location_type, location) DO NOTHING`
	insertArgs := append([]any{unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location, unit.Region, unit.Zone}, args...)
	insertArgs = append(insertArgs, unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location)
	if err := db.Exec(insert, insertArgs...).Error; err != nil {
		return fenceDBError(err)
	}
	if fenceInitObserved != nil {
		fenceInitObserved(tx)
	}
	var accepted []bool
	err = db.Raw(`SELECT (?::bigint > COALESCE(u.accepted_attempt, 0)
        AND ?::timestamptz > u.accepted_sweep_at
        AND EXISTS (SELECT 1 FROM assets_sync_runs r
                     WHERE r.id = ? AND r.attempt = ? AND r.started_at = ?::timestamptz
                       AND r.status = 'running' AND r.expires_at > clock_timestamp()
                       AND r.cloud_account_id = u.cloud_account_id AND r.resource_type = u.resource_type
                       AND r.location_type = u.location_type AND r.location = u.location)) AS accepted
FROM assets_sync_units u
WHERE u.cloud_account_id = ? AND u.resource_type = ? AND u.location_type = ? AND u.location = ?
FOR UPDATE OF u`,
		snap.Attempt, snap.SweepAt, s.RunID, s.Attempt, s.SweepAt,
		unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location).Scan(&accepted).Error
	if err != nil {
		return fenceDBError(err)
	}
	if len(accepted) != 1 {
		return fenceDBError(errors.New("unit fence row missing"))
	}
	if !accepted[0] {
		return ErrStaleAttempt
	}
	return nil
}

// verifySweepTx proves the publisher used the fenced sweep time: after the
// publish no live row of the unit may carry another last_seen_at.
func verifySweepTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot) error {
	ds, err := unitDescriptors(unit)
	if err != nil {
		return err
	}
	spec := unitSpec(unit)
	for _, d := range ds {
		where, args, err := unitspec.LocationPredicate(d, unit.Scope.AccountID, spec)
		if err != nil {
			return planConfigError()
		}
		var foreign int64
		err = tx.WithContext(ctx).Raw("SELECT count(*) FROM "+d.Table+" WHERE "+where+" AND deleted_at IS NULL AND last_seen_at <> ?::timestamptz", append(args, snap.SweepAt)...).Scan(&foreign).Error
		if err != nil {
			return fenceDBError(err)
		}
		if foreign != 0 {
			return fenceDBError(errors.New("published rows do not carry the fenced sweep time"))
		}
	}
	return nil
}

// advanceFenceTx records the attempt as the unit's accepted attempt. Empty
// successes advance it too.
func advanceFenceTx(ctx context.Context, tx *gorm.DB, unit Unit, snap Snapshot, s Settlement) error {
	result := tx.WithContext(ctx).Exec(`UPDATE assets_sync_units
SET accepted_attempt = ?, accepted_sweep_at = ?::timestamptz, accepted_run_id = ?, accepted_scope_revision = ?
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		snap.Attempt, snap.SweepAt, s.RunID, unit.Scope.Revision,
		unit.Scope.AccountID, unit.ResourceType, unit.LocationType, unit.Location)
	if result.Error != nil {
		return fenceDBError(result.Error)
	}
	if result.RowsAffected != 1 {
		return fenceDBError(errors.New("unit fence row missing"))
	}
	return nil
}
