package changes

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// insertBatchSize is the number of change rows per INSERT statement.
const insertBatchSize = 1000

// insertBatchDone is a test seam, nil in production: it observes the rows
// written by each executed INSERT statement.
var insertBatchDone func(n int)

// insertChanges writes buffered change rows in statements of at most
// insertBatchSize rows inside the caller's transaction. No rows, no
// statement. Every read cursor must be closed before it is called.
func insertChanges(ctx context.Context, tx *gorm.DB, rows []models.AssetsChange) error {
	tx = tx.WithContext(ctx)
	for chunk := range slices.Chunk(rows, insertBatchSize) {
		// CreateInBatches with a batch of at most insertBatchSize rows is
		// exactly one INSERT statement, so the seam sees statement sizes.
		if err := tx.CreateInBatches(&chunk, insertBatchSize).Error; err != nil {
			return err
		}
		if insertBatchDone != nil {
			insertBatchDone(len(chunk))
		}
	}
	return nil
}

// bigintArray renders ids as one bigint[] literal ({1,2,3}); a Go slice
// would expand to one bind parameter per element and can overflow the
// protocol's 65,535 parameter limit.
func bigintArray(ids []uint64) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(id, 10))
	}
	b.WriteByte('}')
	return b.String()
}

// timestamptzArray renders times as one timestamptz[] literal in UTC with
// microseconds, the stored precision, so values read back compare equal.
func timestamptzArray(ts []time.Time) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, t := range ts {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(t.UTC().Format("2006-01-02 15:04:05.000000Z07:00"))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// sortedKeys returns the map's IDs in ascending order.
func sortedKeys[V any](m map[uint64]V) []uint64 {
	return slices.Sorted(maps.Keys(m))
}
