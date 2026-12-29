package changes

// Test-only exports for the external changes_test package.

type TableSpec = tableSpec

var (
	SpecsFor  = specsFor
	UnitScope = unitScope
)

func (s tableSpec) LiveQuery(where string) string      { return s.liveQuery(where) }
func (s tableSpec) TombstoneQuery(where string) string { return s.tombstoneQuery(where) }

// SetInsertBatchDone installs the insert-statement seam; the returned
// function restores the previous one.
func SetInsertBatchDone(f func(n int)) (restore func()) {
	prev := insertBatchDone
	insertBatchDone = f
	return func() { insertBatchDone = prev }
}

// SetPruneBatchDone installs the prune-batch seam; the returned function
// restores the previous one.
func SetPruneBatchDone(f func(deleted int64)) (restore func()) {
	prev := pruneBatchDone
	pruneBatchDone = f
	return func() { pruneBatchDone = prev }
}
