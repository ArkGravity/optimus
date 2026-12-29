package changes

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// pruneBatchDone is a test seam, nil in production: it is called after each
// committed, non-empty prune batch with the rows that batch deleted.
var pruneBatchDone func(deleted int64)

// pruneBatchSQL deletes the oldest 10,000 rows recorded before the
// database-clock cutoff; only the day count is bound.
const pruneBatchSQL = `DELETE FROM assets_changes WHERE id IN (SELECT id FROM assets_changes WHERE recorded_at < clock_timestamp() - make_interval(days => ?) ORDER BY recorded_at LIMIT 10000)`

// Prune deletes change records whose recorded_at is older than
// retentionDays against the database clock, in batches of 10,000 rows,
// each batch its own transaction, until a batch deletes nothing. It never
// touches runs, resources or unit rows, and is independent of run
// retention. retentionDays <= 0 disables pruning and issues no SQL. The
// count is the total rows deleted, including batches committed before an
// error.
func Prune(ctx context.Context, db *gorm.DB, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	if db == nil {
		return 0, errors.New("change prune has no database")
	}
	var total int64
	for {
		var n int64
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Exec(pruneBatchSQL, retentionDays)
			n = res.RowsAffected
			return res.Error
		})
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, nil
		}
		total += n
		if pruneBatchDone != nil {
			pruneBatchDone(n)
		}
	}
}
