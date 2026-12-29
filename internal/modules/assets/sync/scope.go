package sync

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

const DefaultAccountTimeout = 15 * time.Minute
const defaultRequestTimeout = 30 * time.Second

var unitKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,255}$`)

var ErrIncompleteSnapshot = errors.New("incomplete asset snapshot")

// Settlement names the run row an attempt settles: its ID and the DB token
// and sweep time returned when the attempt was admitted.
type Settlement struct {
	RunID   uint64
	Attempt int64
	SweepAt time.Time
}

// PublishObserver hooks change recording into the publish transaction.
type PublishObserver interface {
	BeforePublish(ctx context.Context, tx *gorm.DB, unit Unit) error
	AfterPublish(ctx context.Context, tx *gorm.DB, unit Unit, stats Stats) error
}

// UnitSettler finishes a unit run inside the publish transaction.
type UnitSettler interface {
	FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error
}

// PublishDeps carries the run finisher and the optional observer. Runs is
// required: the guarded unit success is the last statement of the publish
// transaction. Observer is nil when no change recorder is wired (tests).
type PublishDeps struct {
	Runs     UnitSettler
	Observer PublishObserver
}

// ErrCommitUnknown reports that the publish transaction reached its commit
// but the outcome is not known to the caller: the commit failed or its
// acknowledgement was lost. The caller resolves it from the run row and never
// republishes.
var ErrCommitUnknown = errors.New("publish commit outcome unknown")

// publishFailpoint is a test seam, nil in production. "after_prune" and
// "at_guarded_update" run inside the transaction (after the publisher and
// right before the guarded success); an error there is an ordinary rollback.
// "before_commit" runs after the guarded success: an error rolls the
// transaction back explicitly and returns ErrCommitUnknown. "after_commit"
// runs after a successful commit: an error returns ErrCommitUnknown.
var publishFailpoint func(stage string, runID uint64) error

func publishStage(stage string, runID uint64) error {
	if publishFailpoint == nil {
		return nil
	}
	return publishFailpoint(stage, runID)
}

// PublishSnapshot commits one unit's snapshot in a single transaction:
// scope lock, attempt fence check, publisher, sweep verification, fence
// advance and the guarded unit success. Any failure before commit rolls
// everything back, including a new fence row, and leaves the run running for
// the caller's failure path. A failed or unacknowledged commit returns
// ErrCommitUnknown.
func PublishSnapshot(ctx context.Context, db *gorm.DB, deps PublishDeps, unit Unit, snapshot Snapshot, s Settlement) (Stats, error) {
	if deps.Runs == nil {
		return Stats{}, errors.New("publish requires a unit settler")
	}
	if !snapshot.Complete || snapshot.Publish == nil {
		return Stats{}, ErrIncompleteSnapshot
	}
	if unit.Attempt <= 0 || unit.Attempt != snapshot.Attempt || unit.Attempt != s.Attempt ||
		unit.SweepAt.IsZero() || !unit.SweepAt.Equal(snapshot.SweepAt) || !unit.SweepAt.Equal(s.SweepAt) {
		return Stats{}, ErrStaleAttempt
	}
	tx := db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return Stats{}, fenceDBError(tx.Error)
	}
	done := false
	defer func() {
		// Covers panics and every early return; a no-op after commit.
		if !done {
			tx.Rollback()
		}
	}()
	stats, err := publishTx(ctx, tx, deps, unit, snapshot, s)
	if err != nil {
		done = true
		tx.Rollback()
		// A provider publisher returns raw driver errors from its writes.
		return Stats{}, persistenceError(err)
	}
	if err := publishStage("before_commit", s.RunID); err != nil {
		done = true
		tx.Rollback()
		return Stats{}, ErrCommitUnknown
	}
	done = true
	if err := tx.Commit().Error; err != nil {
		return Stats{}, ErrCommitUnknown
	}
	if err := publishStage("after_commit", s.RunID); err != nil {
		return Stats{}, ErrCommitUnknown
	}
	return stats, nil
}

func publishTx(ctx context.Context, tx *gorm.DB, deps PublishDeps, unit Unit, snapshot Snapshot, s Settlement) (Stats, error) {
	if _, err := account.LockScopeTx(ctx, tx, unit.Scope, unitLocation(unit)); err != nil {
		return Stats{}, err
	}
	if err := checkFenceTx(ctx, tx, unit, snapshot, s); err != nil {
		return Stats{}, err
	}
	if deps.Observer != nil {
		if err := deps.Observer.BeforePublish(ctx, tx, unit); err != nil {
			return Stats{}, err
		}
	}
	stats, err := snapshot.Publish(ctx, tx)
	if err != nil {
		return Stats{}, err
	}
	if err := publishStage("after_prune", s.RunID); err != nil {
		return Stats{}, fenceDBError(err)
	}
	if err := verifySweepTx(ctx, tx, unit, snapshot); err != nil {
		return Stats{}, err
	}
	if deps.Observer != nil {
		if err := deps.Observer.AfterPublish(ctx, tx, unit, stats); err != nil {
			return Stats{}, err
		}
	}
	if err := advanceFenceTx(ctx, tx, unit, snapshot, s); err != nil {
		return Stats{}, err
	}
	if err := publishStage("at_guarded_update", s.RunID); err != nil {
		return Stats{}, fenceDBError(err)
	}
	if err := deps.Runs.FinishUnitSuccessTx(ctx, tx, s.RunID, s.Attempt, saturatingInt32(stats.Seen), saturatingInt32(stats.SoftDeleted)); err != nil {
		return Stats{}, settlementError(err)
	}
	return stats, nil
}

// settlementError keeps the guarded-success sentinels for classification and
// turns any other failure into the safe database error.
func settlementError(err error) error {
	if errors.Is(err, runs.ErrRunNotRunning) || errors.Is(err, runs.ErrRunInterrupted) || errors.Is(err, runs.ErrAttemptMismatch) {
		return err
	}
	return fenceDBError(err)
}

func unitLocation(unit Unit) resource.Location {
	return resource.Location{Type: unit.LocationType, Name: unit.Location, Region: unit.Region, Zone: unit.Zone}
}

func validatePlan(row models.CloudAccount, plan Plan) error {
	if len(plan.Units) == 0 || len(row.EnabledRegions) == 0 {
		return planConfigError()
	}
	keys := make(map[string]bool, len(plan.Units))
	scopes := make(map[string]bool, len(plan.Units))
	for _, unit := range plan.Units {
		spec := unitspec.Unit{Provider: row.Provider, ResourceType: unit.ResourceType, LocationType: unit.LocationType, Location: unit.Location, Region: unit.Region, Zone: unit.Zone}
		if !unitKeyPattern.MatchString(unit.Key) || keys[unit.Key] || unit.Budget <= 0 || unit.Budget > DefaultAccountTimeout {
			return planConfigError()
		}
		keys[unit.Key] = true
		// The shared matrix owns type, location and region/zone rules.
		if unitspec.Validate(spec) != nil {
			return planConfigError()
		}
		if unit.LocationType != "global" && !slices.Contains([]string(row.EnabledRegions), unit.Region) {
			return planConfigError()
		}
		scopeKey := unitspec.Identity(spec)
		if scopes[scopeKey] {
			return planConfigError()
		}
		scopes[scopeKey] = true
	}
	return nil
}

func boundedPlanBudget(plan Plan, ceiling time.Duration) time.Duration {
	var total time.Duration
	for _, unit := range plan.Units {
		if unit.Budget >= ceiling-total {
			return ceiling
		}
		total += unit.Budget
	}
	return total
}

func planConfigError() *apperr.BizError {
	return apperr.New(errs.CodeAssetsConfig, errs.KeyConfig, "invalid asset collection configuration")
}
