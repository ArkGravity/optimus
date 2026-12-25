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

// PublishDeps carries the run finisher and the optional observer. Observer is
// nil until change recording exists; Runs is not yet used inside the
// transaction (success is still finished by the engine afterwards).
type PublishDeps struct {
	Runs     UnitSettler
	Observer PublishObserver
}

// PublishSnapshot commits one unit's snapshot in a single transaction:
// scope lock, attempt fence check, publisher, sweep verification and fence
// advance. Any failure rolls everything back, including a new fence row.
func PublishSnapshot(ctx context.Context, db *gorm.DB, deps PublishDeps, unit Unit, snapshot Snapshot, s Settlement) (Stats, error) {
	if !snapshot.Complete || snapshot.Publish == nil {
		return Stats{}, ErrIncompleteSnapshot
	}
	if unit.Attempt <= 0 || unit.Attempt != snapshot.Attempt || unit.Attempt != s.Attempt ||
		unit.SweepAt.IsZero() || !unit.SweepAt.Equal(snapshot.SweepAt) || !unit.SweepAt.Equal(s.SweepAt) {
		return Stats{}, ErrStaleAttempt
	}
	var stats Stats
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := account.LockScopeTx(ctx, tx, unit.Scope, unitLocation(unit)); err != nil {
			return err
		}
		if err := checkFenceTx(ctx, tx, unit, snapshot, s); err != nil {
			return err
		}
		if deps.Observer != nil {
			if err := deps.Observer.BeforePublish(ctx, tx, unit); err != nil {
				return err
			}
		}
		var err error
		if stats, err = snapshot.Publish(ctx, tx); err != nil {
			return err
		}
		if err := verifySweepTx(ctx, tx, unit, snapshot); err != nil {
			return err
		}
		if deps.Observer != nil {
			if err := deps.Observer.AfterPublish(ctx, tx, unit, stats); err != nil {
				return err
			}
		}
		return advanceFenceTx(ctx, tx, unit, snapshot, s)
	})
	if err != nil {
		return Stats{}, err
	}
	return stats, nil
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
