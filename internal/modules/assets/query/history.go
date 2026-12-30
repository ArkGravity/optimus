package query

import (
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// PublicFamilies are the public families that change records cover, in
// branch order.
var PublicFamilies = []string{"instance", "vpc", "subnet", "firewall", "database"}

// publicSources maps each public family to its projection sources.
var publicSources = map[string]map[string]string{
	"instance": instanceSources,
	"vpc":      vpcSources,
	"subnet":   subnetSources,
	"firewall": firewallSources,
	"database": databaseSources,
}

// relationColumns qualify the scope predicate with the derived projection p,
// so it never binds to a column of a table joined to the relation.
var relationColumns = scope.Columns{
	Account:        "p.cloud_account_id",
	Region:         "p.region",
	Name:           "p.name",
	Tags:           "p.tags",
	Provider:       "p.provider",
	TagsObservedAt: "p.tags_observed_at",
}

// ScopedFamilyRelation returns the family projection with the read rule of
// the family detail with include_deleted inside it: the family's grant
// predicate on the current row, live accounts only (the projection joins
// them), and soft-deleted rows only on accounts g reads whole. provider ""
// covers every provider source. ok is false, and no SQL is produced, when the
// predicate is FALSE or the family or provider is unknown.
//
// Columns: id, provider, cloud_account_id, cloud_account_name, name, region,
// zone, deleted_at.
func ScopedFamilyRelation(g scope.Grants, family, provider string) (sql string, args []any, ok bool) {
	sources, known := publicSources[family]
	fam, famOK := scope.FamilyOf(family)
	if !known || !famOK || (provider != "" && sources[provider] == "") {
		return "", nil, false
	}
	where, args := g.PredicateCols(fam, relationColumns)
	if where == "FALSE" {
		return "", nil, false
	}
	whole, wholeArgs := g.WholeAccountReadPredicate("p.cloud_account_id")
	switch whole {
	case "TRUE":
	case "FALSE":
		where += " AND p.deleted_at IS NULL"
	default:
		where += " AND (p.deleted_at IS NULL OR " + whole + ")"
		args = append(args, wholeArgs...)
	}
	return "SELECT p.id, p.provider, p.cloud_account_id, p.cloud_account_name, p.name, p.region, p.zone, p.deleted_at FROM (" +
		union(sources, provider) + ") p WHERE " + where, args, true
}
