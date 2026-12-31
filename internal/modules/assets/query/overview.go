package query

import (
	"context"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// FamilyRegionCount is the number of live rows of one public family in one
// provider and region that the caller reads. Global rows have Region "".
// Unknown counts rows without tag evidence (tags_observed_at IS NULL);
// Untagged counts observed rows whose tags are empty. Both are meaningful
// only for pairs whose tag capability is supported.
type FamilyRegionCount struct {
	Family, Provider, Region string
	Live, Unknown, Untagged  int64
}

// overviewOrder sorts by the explicit provider rank, then region.
const overviewOrder = "array_position(ARRAY['aws','aliyun','gcp']::text[], provider), region"

// OverviewCountsTx returns the scoped live counts of every public family, in
// PublicFamilies order, on the caller's snapshot transaction tx. provider ""
// covers every provider. A family whose predicate is FALSE runs no statement
// and is absent, as are groups without rows.
func (r *Repo) OverviewCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) ([]FamilyRegionCount, error) {
	if !validProvider(provider) {
		return nil, invalid("invalid asset provider")
	}
	out := []FamilyRegionCount{}
	for _, family := range PublicFamilies {
		rows, err := r.OverviewFamilyCountsTx(ctx, tx, g, family, provider)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// OverviewFamilyCountsTx is OverviewCountsTx for one public family: one
// statement grouped by provider and region, filtered by the family's own
// policy predicate (network covers vpc and subnet). Rows of deleted accounts
// are excluded by the projection for every caller, System() included.
func (r *Repo) OverviewFamilyCountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, provider string) ([]FamilyRegionCount, error) {
	sources, known := publicSources[family]
	fam, famOK := scope.FamilyOf(family)
	if !known || !famOK {
		return nil, invalid("invalid asset family")
	}
	if !validProvider(provider) {
		return nil, invalid("invalid asset provider")
	}
	out := []FamilyRegionCount{}
	pred, args := g.Predicate(fam)
	if pred == "FALSE" {
		return out, nil
	}
	// The family, provider and sources are static literals checked above;
	// only the predicate arguments are bound.
	statement := "SELECT provider, region, count(*) AS live," +
		" count(*) FILTER (WHERE tags_observed_at IS NULL) AS unknown," +
		" count(*) FILTER (WHERE tags_observed_at IS NOT NULL AND tags = '{}'::jsonb) AS untagged" +
		" FROM (" + union(sources, provider) + ") assets" +
		" WHERE deleted_at IS NULL AND " + pred +
		" GROUP BY provider, region ORDER BY " + overviewOrder
	var rows []FamilyRegionCount
	if err := tx.WithContext(ctx).Raw(statement, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Family = family
	}
	return append(out, rows...), nil
}

func validProvider(provider string) bool {
	switch provider {
	case "", "aws", "aliyun", "gcp":
		return true
	}
	return false
}
