package history

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// CallerCodes are the caller's function codes that gate sync-only facts,
// resolved once per request.
type CallerCodes struct{ SyncRead, ResourceRead bool }

// unitFactsReadable is the unit-facts test shared by change sync metadata
// and timeline coverage: both codes, and one single grant passing the test
// of the family's units on the account. In PR 1 every family has legacy
// units only, whose test is a whole-account read of the account; an unknown
// family fails closed.
func unitFactsReadable(g scope.Grants, codes CallerCodes, accountID uint64, family string) bool {
	if !codes.SyncRead || !codes.ResourceRead {
		return false
	}
	if _, ok := scope.FamilyOf(family); !ok {
		return false
	}
	return g.WholeAccountRead(accountID)
}

// TimelinePage is one page of an asset's timeline: the keyset page (with
// the change-list cursor rule), the asset it belongs to, its oldest
// retained entry and, for callers passing the unit-facts test, the coverage
// of its unit.
type TimelinePage struct {
	ChangePage
	Asset              TimelineAsset
	EarliestRetainedAt *time.Time
	Coverage           *UnitCoverage // nil unless unitFactsReadable
}

// timelineAsset is the current asset row a timeline is bound to. It never
// leaves this package's read methods.
type timelineAsset struct {
	family string
	query.Base
}

// resolveAsset resolves family/key exactly as the family detail with
// include_deleted=true, on tx (query's own transaction becomes a
// savepoint). Malformed and wrong-family keys keep query's typed 40002; a
// hidden or absent asset is gorm.ErrRecordNotFound.
func resolveAsset(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (timelineAsset, error) {
	repo := query.NewRepo(tx)
	var base query.Base
	var err error
	switch family {
	case "instance":
		var v *query.Instance
		if v, err = repo.FindInstance(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "vpc":
		var v *query.VPC
		if v, err = repo.FindVPC(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "subnet":
		var v *query.Subnet
		if v, err = repo.FindSubnet(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "firewall":
		var v *query.Firewall
		if v, err = repo.FindFirewall(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "database":
		var v *query.Database
		if v, err = repo.FindDatabase(ctx, g, key, true); err == nil {
			base = v.Base
		}
	default:
		return timelineAsset{}, validation("invalid asset family")
	}
	if err != nil {
		return timelineAsset{}, err
	}
	return timelineAsset{family: family, Base: base}, nil
}

// bound is the predicate every timeline statement carries: the resolved
// account, provider, family and row ID (idx_assets_changes_asset).
func (a timelineAsset) bound() (string, []any) {
	return "c.provider = ? AND c.family = ? AND c.asset_row_id = ? AND c.cloud_account_id = ?",
		[]any{a.Provider, a.family, a.ID, a.CloudAccountID}
}

// statement selects the asset's change rows for seekPage.
func (a timelineAsset) statement(cursor *Cursor, older bool, limit int) (string, []any) {
	order, seek := "DESC", "<"
	if !older {
		order, seek = "ASC", ">"
	}
	where, args := a.bound()
	sql := "SELECT " + storedColumns + " FROM assets_changes c WHERE " + where
	if cursor != nil {
		sql += " AND (c.observed_at, c.id) " + seek + " (?, ?)"
		args = append(args, cursor.ObservedAt, cursor.ID)
	}
	return sql + " ORDER BY c.observed_at " + order + ", c.id " + order + " LIMIT ?", append(args, limit)
}

// TimelineTx reads one timeline page of family/key on tx: it
// resolves the asset as the detail with include_deleted=true, then reads
// the page, its probe, the oldest entry and (when unitFactsReadable) the
// unit coverage, every statement bound to the resolved account, provider,
// family and row ID. Name, AssetDeleted, CloudAccountName and Zone of each
// row come from the current asset row. Malformed or wrong-family keys and
// an invalid size are a typed 40002; a hidden or absent asset is
// gorm.ErrRecordNotFound, and a denied caller runs no data statement. The
// as_of argument keeps the shared read-helper signature: a timeline has no
// window, so the snapshot alone bounds it.
func (r *Repo) TimelineTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, _ time.Time, family, key string, p TimelineParams) (TimelinePage, error) {
	if p.Size < 1 || p.Size > maxSize {
		return TimelinePage{}, validation("invalid size")
	}
	a, err := resolveAsset(ctx, tx, g, family, key)
	if err != nil {
		return TimelinePage{}, err
	}
	page, err := seekPage(ctx, tx, p.Cursor, p.Direction, p.Size, a.statement)
	if err != nil {
		return TimelinePage{}, err
	}
	for i := range page.Rows {
		row := &page.Rows[i]
		row.Name, row.AssetDeleted, row.CloudAccountName, row.Zone = a.Name, a.Deleted, a.CloudAccountName, a.Zone
	}
	earliest, coverage, err := assetFactsTx(ctx, tx, g, codes, a)
	if err != nil {
		return TimelinePage{}, err
	}
	return TimelinePage{
		ChangePage:         page,
		Asset:              TimelineAsset{AssetKey: a.AssetKey, Name: a.Name, Deleted: a.Deleted},
		EarliestRetainedAt: earliest,
		Coverage:           coverage,
	}, nil
}

// AssetFactsTx is the TimelineTx resolution followed by only the oldest
// entry and the coverage.
func (r *Repo) AssetFactsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, _ time.Time, family, key string) (*time.Time, *UnitCoverage, error) {
	a, err := resolveAsset(ctx, tx, g, family, key)
	if err != nil {
		return nil, nil, err
	}
	return assetFactsTx(ctx, tx, g, codes, a)
}

// assetFactsTx reads the oldest retained observed_at of the asset (one
// probe of idx_assets_changes_asset) and, only when unitFactsReadable
// holds, the coverage of its unit; otherwise no assets_sync_units
// statement runs.
func assetFactsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, a timelineAsset) (*time.Time, *UnitCoverage, error) {
	where, args := a.bound()
	var oldest []time.Time
	if err := tx.WithContext(ctx).Raw("SELECT c.observed_at FROM assets_changes c WHERE "+where+
		" ORDER BY c.observed_at ASC, c.id ASC LIMIT 1", args...).Scan(&oldest).Error; err != nil {
		return nil, nil, err
	}
	var earliest *time.Time
	if len(oldest) > 0 {
		earliest = &oldest[0]
	}
	if !unitFactsReadable(g, codes, a.CloudAccountID, a.family) {
		return earliest, nil, nil
	}
	coverage, err := coverageTx(ctx, tx, a)
	if err != nil {
		return nil, nil, err
	}
	return earliest, coverage, nil
}

// coverageTx reads the recording state of the asset's unit, derived from
// the current row's provider, table, region and zone. A unit without a row
// is unit_known false with null facts.
func coverageTx(ctx context.Context, tx *gorm.DB, a timelineAsset) (*UnitCoverage, error) {
	table, ok := unitspec.TableOf(a.Provider, a.family)
	if !ok {
		return nil, unitUnavailable(fmt.Errorf("history: no table for %s %s", a.Provider, a.family))
	}
	u, err := unitspec.UnitFor(a.Provider, table, a.Region, a.Zone)
	if err != nil {
		return nil, unitUnavailable(fmt.Errorf("history: unit of %s: %w", a.AssetKey, err))
	}
	cov := &UnitCoverage{Unit: UnitRef{ResourceType: u.ResourceType, LocationType: u.LocationType, Location: u.Location}}
	var rows []struct {
		ChangeBaselineAt    *time.Time
		ChangeBaselineRunID *uint64
		ChangeGapStartedAt  *time.Time
		ChangeGapEndedAt    *time.Time
	}
	if err := tx.WithContext(ctx).Raw(`SELECT change_baseline_at, change_baseline_run_id, change_gap_started_at, change_gap_ended_at
FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		a.CloudAccountID, u.ResourceType, u.LocationType, u.Location).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return cov, nil
	}
	row := rows[0]
	cov.UnitKnown = true
	cov.BaselineAt = instantPtr(row.ChangeBaselineAt)
	cov.BaselineRunID = row.ChangeBaselineRunID
	cov.GapOpenSince = instantPtr(row.ChangeGapStartedAt)
	cov.PreviousGapEndedAt = instantPtr(row.ChangeGapEndedAt)
	return cov, nil
}

// unitUnavailable is the typed error of an asset whose sync unit cannot be
// derived; the cause stays for logs and never reaches a response.
func unitUnavailable(cause error) error {
	return apperr.Wrap(cause, apperr.CodeInternal, "common.internal_error", "sync unit unavailable")
}
