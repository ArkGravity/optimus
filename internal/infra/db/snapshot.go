package db

import (
	"context"
	"database/sql"
	"time"

	"gorm.io/gorm"
)

// snapshotTxOptions make every statement of a response observe one snapshot.
var snapshotTxOptions = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}

// SnapshotTx runs fn in one read-only REPEATABLE READ transaction. Its first
// statement captures as_of = clock_timestamp(), which fn binds into every
// query of the response. With jitOff, SET LOCAL jit = off follows the clock:
// the planner's cost estimates of the scoped reads pass the JIT thresholds,
// and compiling then costs far more than the short scans themselves.
func SnapshotTx(ctx context.Context, gdb *gorm.DB, jitOff bool, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error) {
	var asOf time.Time
	err := gdb.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT clock_timestamp()`).Scan(&asOf).Error; err != nil {
			return err
		}
		if jitOff {
			if err := tx.Exec(`SET LOCAL jit = off`).Error; err != nil {
				return err
			}
		}
		return fn(tx, asOf)
	}, snapshotTxOptions)
	return asOf, err
}
