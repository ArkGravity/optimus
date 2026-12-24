package advisorylock

import (
	"context"

	"gorm.io/gorm"
)

const seedLockNamespace = "optimus:seed:"

func seedLockKey() int64 { return lifecycleLockKey(seedLockNamespace, 0) }

// LockSeed blocks until the transaction owns the seed lock, so concurrent seed
// runs apply one after the other. PostgreSQL releases it on commit or rollback.
func LockSeed(ctx context.Context, tx *gorm.DB) error {
	return lockLifecycle(ctx, tx, seedLockKey(), "seed")
}
