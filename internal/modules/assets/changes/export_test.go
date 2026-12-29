package changes

// Test-only exports for the external changes_test package.

type TableSpec = tableSpec

var (
	SpecsFor  = specsFor
	UnitScope = unitScope
)

func (s tableSpec) LiveQuery(where string) string      { return s.liveQuery(where) }
func (s tableSpec) TombstoneQuery(where string) string { return s.tombstoneQuery(where) }
