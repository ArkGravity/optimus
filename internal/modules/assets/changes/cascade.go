package changes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Cascade sources stored in assets_changes.
const (
	SourceScopeChange   = "scope_change"
	SourceAccountDelete = "account_delete"
)

// ExitRow is one asset row an account cascade soft-deleted, as returned by
// its UPDATE … RETURNING.
type ExitRow struct {
	Table      string
	AssetRowID uint64
	NativeID   string
	Region     string
	LastSeenAt time.Time
}

// CascadeContext is the scalar context of one account cascade.
type CascadeContext struct {
	AccountID     uint64
	Source        string // SourceScopeChange | SourceAccountDelete
	ScopeRevision int64
	ActorID       *uint64
	Regions       []string // removal only; nil = whole account
	Now           time.Time
}

// errInvalidCascade rejects a cascade context outside the two shapes.
var errInvalidCascade = errors.New("changes: invalid cascade context")

// RecordCascadeTx runs inside the account transaction after every cascade
// cursor is closed. Enabled: one exit per row (scope_removed or
// account_deleted, evidence local_scope, no projection), and a region
// removal resets the baseline of the removed regions' units. Disabled: no
// rows; the affected units (removed regions, or the whole account) open a
// gap at Now unless one is open and reset their baseline.
func (r *Recorder) RecordCascadeTx(ctx context.Context, tx *gorm.DB, cc CascadeContext, rows []ExitRow) error {
	kind, err := cascadeKind(cc)
	if err != nil {
		return err
	}
	tx = tx.WithContext(ctx)
	if !r.Enabled() {
		// No rows are built; the units are reset even when nothing was
		// soft-deleted.
		return resetUnitsTx(tx, cc, true)
	}
	out := make([]models.AssetsChange, 0, len(rows))
	for _, row := range rows {
		provider, d, ok := unitspec.DescriptorByTable(row.Table)
		if !ok {
			return fmt.Errorf("%w: table %q", errInvalidCascade, row.Table)
		}
		out = append(out, models.AssetsChange{
			CloudAccountID:     cc.AccountID,
			Provider:           provider,
			Family:             d.Family,
			AssetRowID:         row.AssetRowID,
			NativeID:           row.NativeID,
			Region:             row.Region,
			Kind:               kind,
			Evidence:           EvidenceLocalScope,
			ChangedFields:      models.StringArray{},
			ProjectionVersion:  ProjectionVersion,
			PreviousObservedAt: timePtr(row.LastSeenAt),
			ObservedAt:         cc.Now,
			AssetDeletedAt:     timePtr(cc.Now),
			Source:             cc.Source,
			ScopeRevision:      cc.ScopeRevision,
			TriggeredByUserID:  cc.ActorID,
		})
	}
	if err := insertChanges(ctx, tx, out); err != nil {
		return err
	}
	if cc.Source == SourceScopeChange {
		return resetUnitsTx(tx, cc, false)
	}
	return nil
}

// cascadeKind validates the context and returns the exit kind of its source.
func cascadeKind(cc CascadeContext) (string, error) {
	if cc.Now.IsZero() {
		return "", fmt.Errorf("%w: no cascade time", errInvalidCascade)
	}
	switch {
	case cc.Source == SourceScopeChange && len(cc.Regions) > 0:
		return KindScopeRemoved, nil
	case cc.Source == SourceAccountDelete && len(cc.Regions) == 0:
		return KindAccountDeleted, nil
	}
	return "", fmt.Errorf("%w: source %q with %d regions", errInvalidCascade, cc.Source, len(cc.Regions))
}

// resetUnitsTx resets the baseline of the cascade's units (the removed
// regions' located units, or every unit of the account) and, for a gap,
// opens one at Now unless one is already open. Global units have no region
// and are never affected by a region removal.
func resetUnitsTx(tx *gorm.DB, cc CascadeContext, gap bool) error {
	set := "change_baseline_at = NULL, change_baseline_run_id = NULL"
	args := []any{}
	if gap {
		set += ", change_gap_started_at = COALESCE(change_gap_started_at, ?::timestamptz)"
		args = append(args, cc.Now)
	}
	where := "cloud_account_id = ?"
	args = append(args, cc.AccountID)
	if len(cc.Regions) > 0 {
		where += " AND location_type <> 'global' AND region = ANY(?::text[])"
		args = append(args, models.StringArray(cc.Regions))
	}
	return tx.Exec("UPDATE assets_sync_units SET "+set+" WHERE "+where, args...).Error
}
