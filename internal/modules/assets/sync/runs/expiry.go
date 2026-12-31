package runs

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

// ExpiryMargin is added to the writer's account timeout when a planning head
// is inserted, and subtracted again from the engine's round deadline. It
// covers failure finalisation and commit.
const ExpiryMargin = 60 * time.Second

// DefaultLegacyBound is the expiry of rows without expires_at (written before
// rounds): DefaultAccountTimeout + 5 min, the sync health bound.
const DefaultLegacyBound = 20 * time.Minute

// interruptedText is the stored text of the interruption transition.
const interruptedText = "sync run interrupted"

// Outcome reports which transition a guarded finalisation applied.
type Outcome int

const (
	// OutcomeApplied: the requested transition was written.
	OutcomeApplied Outcome = iota
	// OutcomeInterrupted: the run had expired; the interruption was written.
	OutcomeInterrupted
	// OutcomeAlreadyFinal: the run was terminal; nothing was written.
	OutcomeAlreadyFinal
	// OutcomeDeferred: reserved for transitions left to the reaper.
	OutcomeDeferred
)

var (
	ErrRunInterrupted  = errors.New("sync run expired before finalisation")
	ErrAttemptMismatch = errors.New("sync run belongs to another attempt")
)

// Test seams, nil in production: beforeGuardedLock runs inside the
// transaction before the target row is locked, afterGuardedUpdate right after
// the guarded update while the transaction is still open. Tests that set
// them must not run in parallel.
var beforeGuardedLock, afterGuardedUpdate func(id uint64)

// WithLegacyBound returns a copy of the repo that expires legacy rows at
// started_at + d. Each process applies its own configured bound.
func (r *Repo) WithLegacyBound(d time.Duration) *Repo {
	c := *r
	c.legacyBound = d
	return &c
}

func (r *Repo) legacy() time.Duration {
	if r.legacyBound <= 0 {
		return DefaultLegacyBound
	}
	return r.legacyBound
}

// expiredSQL renders expired(alias, at): the one expiry boundary shared by
// display, reaping, admission, settlement, closure and failure finalisation.
// at is an SQL expression; mutations pass clock_timestamp() evaluated after
// the target row is locked.
func (r *Repo) expiredSQL(alias, at string) (string, []any) {
	return fmt.Sprintf("COALESCE(%[1]s.expires_at, %[1]s.started_at + make_interval(secs => ?)) <= %[2]s", alias, at),
		[]any{r.legacy().Seconds()}
}

// interruptedSQL renders "the run reads interrupted at at": a running run
// past its expiry, or a failure stored as the interruption transition
// (43211). It is the one interruption rule of every derived run state.
func (r *Repo) interruptedSQL(alias string, at sqlAt) (string, []any) {
	expired, args := r.expiredSQL(alias, at.expr)
	args = append(args, at.args...)
	args = append(args, int32(apperr.CodeAssetsInterrupted))
	return fmt.Sprintf("((%[1]s.status = 'running' AND %[2]s) OR (%[1]s.status = 'failed' AND %[1]s.error_code = ?))", alias, expired), args
}

// runStateSQL renders a run's derived state at at:
// running | interrupted | success | failed | skipped.
func (r *Repo) runStateSQL(alias string, at sqlAt) (string, []any) {
	interrupted, args := r.interruptedSQL(alias, at)
	return "CASE WHEN " + interrupted + " THEN 'interrupted' ELSE " + alias + ".status END", args
}

type lockedRun struct {
	Status       string
	ResourceType string
	Attempt      *int64
	ErrorCode    int32
}

// lockRunTx locks the target row. ok is false when the row does not exist.
func lockRunTx(tx *gorm.DB, id uint64) (lockedRun, bool, error) {
	if beforeGuardedLock != nil {
		beforeGuardedLock(id)
	}
	var rows []lockedRun
	if err := tx.Raw(`SELECT status, resource_type, attempt, error_code FROM assets_sync_runs WHERE id = ? FOR UPDATE`, id).Scan(&rows).Error; err != nil {
		return lockedRun{}, false, err
	}
	if len(rows) != 1 {
		return lockedRun{}, false, nil
	}
	return rows[0], true, nil
}

// interruptSetSQL is the SET list of the interruption transition, shared by
// interruptTx and the reaper; interruptArgs binds its placeholders. It is a
// var because finalZeroSQL is built at init.
var interruptSetSQL = `status = 'failed', finished_at = clock_timestamp(), error_code = ?, error = ?,
    closed_at = CASE WHEN resource_type = 'planning' THEN clock_timestamp() END,
    close_reason = CASE WHEN resource_type = 'planning' THEN 'expired' END,
    ` + finalZeroSQL

func interruptArgs() []any {
	return []any{int32(apperr.CodeAssetsInterrupted), interruptedText}
}

// interruptTx writes the interruption transition of a running run, identical
// for the reaper and every finaliser: failed, 43211, "sync run interrupted";
// a planning head is also closed 'expired' with zero final counts (a running
// head has no plan yet). The caller holds the row lock
// and has established expiry.
func (r *Repo) interruptTx(tx *gorm.DB, id uint64) error {
	result := tx.Exec(`UPDATE assets_sync_runs SET `+interruptSetSQL+`
WHERE id = ? AND status = 'running'`, append(interruptArgs(), id)...)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunNotRunning
	}
	return nil
}

// finishFailedTx applies the expiry precedence to a failure: terminal → no
// change; expired at clock_timestamp() after the lock → interruption (even
// for another attempt's token); attempt mismatch (units) → no change;
// otherwise the failure, exactly one row. The failure update keeps its own
// expiry guard, so expiry reached between the two statements still wins.
// closeReason is set on planning heads only.
func (r *Repo) finishFailedTx(tx *gorm.DB, id uint64, attempt *int64, planning bool, req FinishRequest) (Outcome, error) {
	locked, ok, err := lockRunTx(tx, id)
	if err != nil {
		return 0, err
	}
	if !ok || (locked.ResourceType == "planning") != planning {
		return 0, ErrRunNotRunning
	}
	if locked.Status != "running" {
		return OutcomeAlreadyFinal, nil
	}
	expired, args := r.expiredSQL("r", "clock_timestamp()")
	// Spec N2: expiry outranks the attempt check, so an expired running row
	// is interrupted whoever reaches it.
	var isExpired []bool
	if err := tx.Raw(`SELECT `+expired+` FROM assets_sync_runs r WHERE r.id = ?`, append(args, id)...).Scan(&isExpired).Error; err != nil {
		return 0, err
	}
	if len(isExpired) == 1 && isExpired[0] {
		if err := r.interruptTx(tx, id); err != nil {
			return 0, err
		}
		if afterGuardedUpdate != nil {
			afterGuardedUpdate(id)
		}
		return OutcomeInterrupted, nil
	}
	if attempt != nil && (locked.Attempt == nil || *locked.Attempt != *attempt) {
		return 0, ErrAttemptMismatch
	}
	closeSQL := ""
	if planning {
		closeSQL = ", closed_at = clock_timestamp(), close_reason = 'planning_failed', " + finalZeroSQL
	}
	result := tx.Exec(`UPDATE assets_sync_runs r
SET status = 'failed', finished_at = clock_timestamp(), items_seen = ?, items_softdeleted = ?, error = ?, error_code = ?`+closeSQL+`
WHERE r.id = ? AND r.status = 'running' AND NOT (`+expired+`)`,
		append([]any{req.ItemsSeen, req.ItemsSoftDeleted, req.Error, req.ErrorCode, id}, args...)...)
	if result.Error != nil {
		return 0, result.Error
	}
	outcome := OutcomeApplied
	if result.RowsAffected != 1 {
		// Locked, running and matching: only expiry refuses the update.
		if err := r.interruptTx(tx, id); err != nil {
			return 0, err
		}
		outcome = OutcomeInterrupted
	}
	if afterGuardedUpdate != nil {
		afterGuardedUpdate(id)
	}
	return outcome, nil
}
