package changes

import (
	"fmt"

	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// tableSpec binds one descriptor to its projector columns.
type tableSpec struct {
	Provider string
	unitspec.Descriptor
	rawColumns string // SELECT list producing Raw for the family; "" for lifecycle-only
}

// baseColumns are read by every projector query, after id and the native ID.
const baseColumns = "region, last_seen_at, deleted_at"

// rawColumnsFor is the SELECT list that produces Raw, in field order: the
// instance status and addresses, or the database exposure and version.
// vpc, subnet and firewall are lifecycle-only and read no fields.
func rawColumnsFor(provider, family string) string {
	switch family {
	case "instance":
		if provider == "aws" {
			return "state, COALESCE(host(private_ip), ''), COALESCE(host(public_ip), '')"
		}
		return "native_status, network_interfaces"
	case "database":
		return "publicly_accessible, engine_version"
	}
	return ""
}

// specsFor returns the projector specs of one matrix unit, derived from
// unitspec.Descriptors in descriptor order; ErrInvalid outside the matrix.
func specsFor(provider, resourceType string) ([]tableSpec, error) {
	ds := unitspec.Descriptors(provider, resourceType)
	if len(ds) == 0 {
		return nil, fmt.Errorf("changes: no projector for %s/%s: %w", provider, resourceType, unitspec.ErrInvalid)
	}
	out := make([]tableSpec, 0, len(ds))
	for _, d := range ds {
		out = append(out, tableSpec{Provider: provider, Descriptor: d, rawColumns: rawColumnsFor(provider, d.Family)})
	}
	return out, nil
}

// unitScope is the only predicate source of a projector read: the unit's
// publisher prune scope, bound from the canonical unit by unitspec.
func unitScope(d unitspec.Descriptor, accountID uint64, u unitspec.Unit) (string, []any, error) {
	return unitspec.LocationPredicate(d, accountID, u)
}

// liveQuery selects the live rows in where with the family's Raw columns.
func (s tableSpec) liveQuery(where string) string {
	cols := "id, " + s.NativeIDColumn + ", " + baseColumns
	if s.rawColumns != "" {
		cols += ", " + s.rawColumns
	}
	return "SELECT " + cols + " FROM " + s.Table + " WHERE (" + where + ") AND deleted_at IS NULL ORDER BY id"
}

// tombstoneQuery selects the tombstoned rows in where; every tombstone is
// read (no max-ID shortcut).
func (s tableSpec) tombstoneQuery(where string) string {
	return "SELECT id, " + s.NativeIDColumn + ", " + baseColumns + " FROM " + s.Table + " WHERE (" + where + ") AND deleted_at IS NOT NULL ORDER BY id"
}
