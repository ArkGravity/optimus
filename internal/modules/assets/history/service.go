package history

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// reader is the injectable seam of the service; *Repo implements it.
type reader interface {
	ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error
	ListChangesTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, f ListFilter) (ChangePage, error)
	TimelineTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, family, key string, p TimelineParams) (TimelinePage, error)
	FactsTx(ctx context.Context, tx *gorm.DB, cfg FactsConfig, asOf time.Time) (HistoryFacts, error)
}

var _ reader = (*Repo)(nil)

// Service serves the change list and the asset timelines. Reads write no
// audit rows.
type Service struct {
	r   reader
	cfg FactsConfig
}

func NewService(r reader, cfg FactsConfig) *Service { return &Service{r: r, cfg: cfg} }

// List returns one page of the change list. Parameters are validated before
// the read transaction opens; the window is completed and checked at the
// transaction's as_of. The caller's grants are read once from ctx.
func (s *Service) List(ctx context.Context, q ListQuery, codes CallerCodes) (*ListResponse, error) {
	f, err := ParseListQuery(q)
	if err != nil {
		return nil, mapError(err)
	}
	g := scope.FromContext(ctx)
	var resp *ListResponse
	err = s.r.ReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		if err := NormalizeWindow(&f, asOf); err != nil {
			return err
		}
		page, err := s.r.ListChangesTx(ctx, tx, g, asOf, f)
		if err != nil {
			return err
		}
		facts, err := s.r.FactsTx(ctx, tx, s.cfg, asOf)
		if err != nil {
			return err
		}
		older, newer := encodedCursors(page)
		resp = &ListResponse{
			AsOf:        Instant(asOf),
			Window:      Window{Since: Instant(f.Since), Until: Instant(f.Until)},
			Items:       toItems(page.Rows, g, codes),
			OlderCursor: older,
			NewerCursor: newer,
			History:     facts,
		}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return resp, nil
}

// Timeline returns one page of the timeline of family/key. The asset is
// resolved exactly as the family detail with include_deleted=true; a hidden
// and an absent asset give the same 40401.
func (s *Service) Timeline(ctx context.Context, family, key string, q TimelineQuery, codes CallerCodes) (*TimelineResponse, error) {
	p, err := ParseTimelineQuery(q)
	if err != nil {
		return nil, mapError(err)
	}
	g := scope.FromContext(ctx)
	var resp *TimelineResponse
	err = s.r.ReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		page, err := s.r.TimelineTx(ctx, tx, g, codes, asOf, family, key, p)
		if err != nil {
			return err
		}
		facts, err := s.r.FactsTx(ctx, tx, s.cfg, asOf)
		if err != nil {
			return err
		}
		older, newer := encodedCursors(page.ChangePage)
		resp = &TimelineResponse{
			AsOf:               Instant(asOf),
			Asset:              page.Asset,
			Items:              toItems(page.Rows, g, codes),
			OlderCursor:        older,
			NewerCursor:        newer,
			History:            facts,
			EarliestRetainedAt: instantPtr(page.EarliestRetainedAt),
			Coverage:           page.Coverage,
		}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return resp, nil
}

// mapError keeps typed validation errors, turns a hidden or absent asset
// into 40401 and every other failure into a generic database error; the
// cause is kept for logs and never reaches the response.
func mapError(err error) error {
	if be, ok := apperr.AsBiz(err); ok && be.Code == apperr.CodeValidation {
		return be
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.New(apperr.CodeNotFound, "common.not_found", "asset not found")
	}
	return apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
}

// encodedCursors returns the page's older_cursor and newer_cursor from its
// boundary rows (or its seek on an empty page), each set only by its flag.
func encodedCursors(p ChangePage) (older, newer *string) {
	first, last := pageBounds(p.Rows)
	return pageCursors(first, last, p.Seek, p.HasNewer, p.HasOlder)
}

// toItems maps change rows to API items. sync is set only on sync rows with
// a complete run reference whose account passes the unit-facts test.
func toItems(rows []ChangeRow, g scope.Grants, codes CallerCodes) []ChangeItem {
	items := make([]ChangeItem, 0, len(rows))
	for _, r := range rows {
		fields := []string(r.ChangedFields)
		if fields == nil {
			fields = []string{}
		}
		item := ChangeItem{
			ID:                 r.ID,
			AssetKey:           resource.AssetKey{Provider: r.Provider, Family: r.Family, ID: r.AssetRowID}.String(),
			Provider:           r.Provider,
			Family:             r.Family,
			NativeID:           r.NativeID,
			Name:               r.Name,
			CloudAccountID:     r.CloudAccountID,
			CloudAccountName:   r.CloudAccountName,
			Region:             r.Region,
			Kind:               r.Kind,
			Evidence:           r.Evidence,
			Source:             r.Source,
			ChangedFields:      fields,
			Before:             rawJSON(r.Before),
			After:              rawJSON(r.After),
			ProjectionVersion:  r.ProjectionVersion,
			ObservedAt:         Instant(r.ObservedAt),
			PreviousObservedAt: instantPtr(r.PreviousObservedAt),
			AssetDeletedAt:     instantPtr(r.AssetDeletedAt),
			AssetDeleted:       r.AssetDeleted,
		}
		if r.Source == "sync" && r.RunID != nil && r.RoundID != nil && r.Trigger != nil &&
			unitFactsReadable(g, codes, r.CloudAccountID, r.Family) {
			item.Sync = &SyncRef{Trigger: *r.Trigger, RunID: *r.RunID, RoundID: *r.RoundID}
		}
		items = append(items, item)
	}
	return items
}

// rawJSON returns nil (JSON null) for an absent value.
func rawJSON(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}
