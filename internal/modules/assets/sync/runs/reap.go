package runs

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// ReapBatch is the most rows one reaper transaction locks and updates.
const ReapBatch = 500

// ReapResult counts one ReapExpired call: Runs are running rows given the
// interruption transition (unit runs and planning heads still planning),
// Heads are open successful heads closed 'expired'.
type ReapResult struct{ Runs, Heads int64 }

// finalCountsMarker stands for the per-batch FROM clause of the closing pass,
// substituted literally (never as a format string).
const finalCountsMarker = "/*final_counts_from*/"

const (
	reapRunning = 1
	reapHeads   = 2
)

// openHead selects the open successful planned heads of pass 2 (alias r).
// Its has-plan condition is the open-head index predicate of 00030, so the
// index stays usable.
var openHead = `r.resource_type = 'planning' AND r.status = 'success' AND ` + hasPlanSQL("r") + ` AND r.closed_at IS NULL`

// reapBatchLocked is a test seam, nil in production: it runs inside a reaper
// batch transaction after a non-empty batch is locked and before it is
// updated.
var reapBatchLocked func(pass int, ids []uint64)

// ReapExpired settles expired rows in two passes, each repeated in batches of
// ReapBatch until a batch selects nothing:
//
//  1. running rows with expired(r, clock_timestamp()) get the interruption
//     transition (a planning head is also closed 'expired');
//  2. open successful planning heads that have expired and have no running
//     child are closed 'expired', planning status preserved, with their
//     final counts stored. Heads whose
//     children are not settled wait for a later call.
//
// Each batch is its own transaction with lock_timeout 2s and locks its rows
// FOR UPDATE SKIP LOCKED, so a row held by an in-flight transaction (a
// publish, a finaliser, the pin) is skipped, never waited for. The reaper
// locks no account row and never waits for a row lock, so it cannot form a
// lock cycle with transactions that lock account, then head, then run.
// Terminal rows are never changed and no audit rows are written.
func (r *Repo) ReapExpired(ctx context.Context) (ReapResult, error) {
	if r.db == nil {
		return ReapResult{}, errors.New("sync run repository has no database")
	}
	var result ReapResult
	for _, pass := range []int{reapRunning, reapHeads} {
		for {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			n, selected, err := r.reapBatch(ctx, pass)
			if err != nil {
				return result, err
			}
			if pass == reapRunning {
				result.Runs += n
			} else {
				result.Heads += n
			}
			// Stop on a batch that selected nothing: pass 2's update
			// re-checks settled and can update none of a non-empty batch.
			// A head that fails the re-check has a running child, so it
			// fails the next SELECT too and the loop still ends.
			if selected == 0 {
				break
			}
		}
	}
	return result, nil
}

func (r *Repo) reapBatch(ctx context.Context, pass int) (updated int64, selected int, err error) {
	expired, expiredArgs := r.expiredSQL("r", "clock_timestamp()")
	var selectSQL, updateSQL string
	var updateArgs []any
	switch pass {
	case reapRunning:
		selectSQL = `SELECT r.id FROM assets_sync_runs r
WHERE r.status = 'running' AND (` + expired + `)
ORDER BY r.id LIMIT ? FOR UPDATE OF r SKIP LOCKED`
		updateSQL = `UPDATE assets_sync_runs r SET ` + interruptSetSQL + `
WHERE r.id IN ? AND r.status = 'running' AND (` + expired + `)`
		updateArgs = interruptArgs()
	case reapHeads:
		const settled = `NOT EXISTS (SELECT 1 FROM assets_sync_runs c WHERE c.parent_run_id = r.id AND c.status = 'running')`
		selectSQL = `SELECT r.id FROM assets_sync_runs r
WHERE ` + openHead + ` AND (` + expired + `) AND ` + settled + `
ORDER BY r.id LIMIT ? FOR UPDATE OF r SKIP LOCKED`
		// The update re-checks every condition in its own, later snapshot.
		// The final counts are stored with the closure; settled guarantees no
		// running child, so they are always written here.
		updateSQL = `UPDATE assets_sync_runs r SET closed_at = clock_timestamp(), close_reason = ?, ` + finalSetSQL + `
` + finalCountsMarker + `
WHERE r.id = f.head_id AND r.id IN ? AND ` + openHead + ` AND (` + expired + `) AND ` + settled
		updateArgs = []any{CloseExpired}
	default:
		return 0, 0, errors.New("unknown reaper pass")
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL lock_timeout = '2s'`).Error; err != nil {
			return err
		}
		var ids []uint64
		if err := tx.Raw(selectSQL, append(append([]any{}, expiredArgs...), ReapBatch)...).Scan(&ids).Error; err != nil {
			return err
		}
		selected = len(ids)
		if len(ids) == 0 {
			return nil
		}
		if reapBatchLocked != nil {
			reapBatchLocked(pass, ids)
		}
		args := append([]any{}, updateArgs...)
		stmt := updateSQL
		if pass == reapHeads {
			from, fromArgs := r.finalCountsFrom(ids)
			stmt = strings.Replace(updateSQL, finalCountsMarker, from, 1)
			args = append(args, fromArgs...)
		}
		args = append(append(args, ids), expiredArgs...)
		result := tx.Exec(stmt, args...)
		if result.Error != nil {
			return result.Error
		}
		updated = result.RowsAffected
		return nil
	})
	return updated, selected, err
}
