package history

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// RecentWindow and RecentSize bound the recent-changes snapshot: the newest
// RecentSize readable rows of the RecentWindow ending at as_of.
const (
	RecentWindow = 24 * time.Hour
	RecentSize   = 10
)

// OfferedKinds are the kinds the recent-changes histogram reports, in
// canonical order. account_deleted rows belong to deleted accounts, which
// are hidden for everyone.
var OfferedKinds = []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed"}

// RecentChanges is the recent-changes snapshot: the inclusive window
// [as_of − 24h, as_of], the per-kind count of every readable row in it (no
// page limit) and its newest RecentSize rows.
type RecentChanges struct {
	WindowHours int              `json:"window_hours"`
	Window      Window           `json:"window"`
	ByKind      map[string]int64 `json:"by_kind"`
	Items       []ChangeItem     `json:"items"` // never null
}

// RecentTx reads the recent-changes snapshot on tx at asOf under g, narrowed
// to provider when it is set. Both reads share one relation: the page as
// ListChangesTx reads it and an unlimited count grouped by kind. A scope
// that leaves no branch or no readable account gives zeros without any
// statement.
func (r *Repo) RecentTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, asOf time.Time, provider string) (RecentChanges, error) {
	until := asOf.UTC().Truncate(time.Microsecond)
	since := until.Add(-RecentWindow)
	f := ListFilter{SinceRaw: &since, UntilRaw: &until, Provider: provider, Direction: DirectionOlder, Size: RecentSize}
	if err := NormalizeWindow(&f, asOf); err != nil {
		return RecentChanges{}, err
	}
	out := RecentChanges{
		WindowHours: int(RecentWindow / time.Hour),
		Window:      Window{Since: Instant(f.Since), Until: Instant(f.Until)},
		ByKind:      make(map[string]int64, len(OfferedKinds)),
		Items:       []ChangeItem{},
	}
	for _, k := range OfferedKinds {
		out.ByKind[k] = 0
	}
	rel, ok := newChangeRelation(g, f)
	if !ok {
		return out, nil
	}
	page, err := r.ListChangesTx(ctx, tx, g, asOf, f)
	if err != nil {
		return RecentChanges{}, err
	}
	out.Items = toItems(page.Rows, g, codes)
	var counts []struct {
		Kind string
		N    int64
	}
	sql, args := rel.kindCountStatement()
	if err := tx.WithContext(ctx).Raw(sql, args...).Scan(&counts).Error; err != nil {
		return RecentChanges{}, err
	}
	for _, c := range counts {
		if _, offered := out.ByKind[c.Kind]; offered {
			out.ByKind[c.Kind] = c.N
		}
	}
	return out, nil
}
