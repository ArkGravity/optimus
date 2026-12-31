package runs

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// Round plans are stored once per distinct element list in assets_sync_plans
// (00030) and referenced by planning heads through plan_id. The row is found
// by plan_hash; the stored units are always compared before reuse.

var (
	errPlanEmpty        = errors.New("round plan is empty")
	errPlanEmptyElement = errors.New("round plan has an empty element")
	errPlanDuplicate    = errors.New("round plan has a duplicate element")
)

// CanonicalPlan returns a sorted (byte order) copy of units. It fails on
// an empty list, an empty element or a duplicate.
func CanonicalPlan(units []string) ([]string, error) {
	if len(units) == 0 {
		return nil, errPlanEmpty
	}
	canonical := slices.Clone(units)
	slices.Sort(canonical)
	for i, unit := range canonical {
		if unit == "" {
			return nil, errPlanEmptyElement
		}
		if i > 0 && canonical[i-1] == unit {
			return nil, errPlanDuplicate
		}
	}
	return canonical, nil
}

// PlanHash is SHA-256 over, per element in order: decimal UTF-8 byte
// length, ':', the element bytes (ruling 4). The 00030 backfill computes
// the same. The length prefix keeps element boundaries unambiguous, so
// {"ab","c"} and {"a","bc"} never collide. It hashes the order it is given
// and never sorts: callers pass CanonicalPlan output.
func PlanHash(canonical []string) []byte {
	h := sha256.New()
	for _, unit := range canonical {
		h.Write([]byte(strconv.Itoa(len(unit))))
		h.Write([]byte{':'})
		h.Write([]byte(unit))
	}
	return h.Sum(nil)
}

// The fragments below are the only place SQL names the plan columns and
// the plan table (TestPlanColumnsOnlyThroughFragment). A head's effective
// plan is its plan row's units, else its inline planned_units. Migration
// 00030 moves every existing planned head to a plan row and the writer only
// writes plan rows, so inline is a supported compatibility layout (rows
// restored or written inline, and the inline regression fixtures), not
// the state existing heads are left in.

// effectivePlanSQL renders the effective plan (text[] or NULL) of the head
// with alias a: COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = a.plan_id), a.planned_units).
// The correlated primary-key lookup fits every statement shape (unnest, ANY,
// UPDATE … FROM) without changing its FROM clause; the inner alias p is
// scoped to the lookup.
func effectivePlanSQL(a string) string {
	return "COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = " + a + ".plan_id), " + a + ".planned_units)"
}

// hasPlanSQL renders "(a.planned_units IS NOT NULL OR a.plan_id IS NOT NULL)";
// a == "" renders unqualified columns (SET lists). The order matches the
// open-head index predicate of 00030, so the index stays usable.
func hasPlanSQL(a string) string {
	if a != "" {
		a += "."
	}
	return "(" + a + "planned_units IS NOT NULL OR " + a + "plan_id IS NOT NULL)"
}

// planColumnsSQL is the head column list a locking CTE must carry for the
// fragments: "plan_id, planned_units".
const planColumnsSQL = "plan_id, planned_units"

// stalePlanSQL renders "COALESCE(a.plan_id IS NOT NULL AND a.<planCol> IS NULL, FALSE)":
// the head references a plan row the statement's snapshot cannot see. The
// plan row was committed after the snapshot was taken (by the attaching
// transaction, or by another planner whose row it reused), while the
// statement waited on the head lock.
func stalePlanSQL(a, planCol string) string {
	return "COALESCE(" + a + ".plan_id IS NOT NULL AND " + a + "." + planCol + " IS NULL, FALSE)"
}

// insertUnitAttempt is a test seam, nil in production: called after each
// InsertUnit attempt that inserted no row, with the observed stale flag;
// its result replaces the flag (tests force repeated stale results).
var insertUnitAttempt func(attempt int, stale bool) bool

// ErrPlanHashMismatch: the plan row found under the canonical plan's hash
// stores other units (ruling 8). The row is never reused; the planning
// boundary stores it as 10002 and no unit text is ever part of the error.
var ErrPlanHashMismatch = errors.New("stored round plan differs from its hash")

// ErrPlanUnavailable: every get-or-create attempt lost its plan row, to a
// concurrent prune between the conflict and the lock or to a foreign-key
// failure at attachment.
var ErrPlanUnavailable = errors.New("round plan could not be created or locked")

// planAttempts bounds get-or-create attempts in total, shared by
// missing-row lookups and foreign-key failures.
const planAttempts = 3

// planStage is a test seam, nil in production, called with
// "after_conflict" (ON CONFLICT returned no row), "after_lock" (FOR KEY
// SHARE row read) and "before_attach" (just before the head UPDATE). db
// is the planner's own transaction.
var planStage func(stage string, db *gorm.DB)

// The plan row is created, or found by hash and locked FOR KEY SHARE, in
// the planner's transaction. ON CONFLICT DO NOTHING takes no lock on the
// existing row, so a prune may still delete it before the lookup. FOR KEY
// SHARE blocks deletion (and any key change) until the planner commits,
// without conflicting with other planners' key-share locks. GORM expands a
// []byte placeholder that directly follows "(", so the hash is bound in a
// SELECT list, never in VALUES (…).
const (
	insertPlanSQL = `INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[]
ON CONFLICT (plan_hash) DO NOTHING RETURNING id`
	lockPlanSQL = `SELECT id, units FROM assets_sync_plans WHERE plan_hash = ? FOR KEY SHARE`
)

// getOrCreatePlanTx returns the plan ID for canonical, created or reused
// and locked FOR KEY SHARE in db's transaction. ok=false means the
// conflicting row vanished (prune) and the attempt is spent. A reused row
// whose units differ from canonical is ErrPlanHashMismatch. A row created
// here is the transaction's own and invisible to every other session until
// commit, so it needs no lock.
func getOrCreatePlanTx(db *gorm.DB, canonical []string, hash []byte) (id uint64, ok bool, err error) {
	err = db.Raw(insertPlanSQL, hash, models.StringArray(canonical)).Row().Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if planStage != nil {
		planStage("after_conflict", db)
	}
	var units models.StringArray
	err = db.Raw(lockPlanSQL, hash).Row().Scan(&id, &units)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if planStage != nil {
		planStage("after_lock", db)
	}
	if !slices.Equal([]string(units), canonical) {
		return 0, false, ErrPlanHashMismatch
	}
	return id, true, nil
}

// attachPlanTx is the guarded head update: status success, finished_at,
// plan_id; rows affected 1 or ErrRunInterrupted. The guard is the head
// still running and not expired at its own clock_timestamp().
func (r *Repo) attachPlanTx(db *gorm.DB, headID, planID uint64) error {
	if planStage != nil {
		planStage("before_attach", db)
	}
	expired, args := r.expiredSQL("r", "clock_timestamp()")
	result := db.Exec(`UPDATE assets_sync_runs r
SET status = 'success', finished_at = clock_timestamp(), plan_id = ?
WHERE r.id = ? AND r.status = 'running' AND NOT (`+expired+`)`,
		append([]any{planID, headID}, args...)...)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunInterrupted
	}
	return nil
}

// isForeignKeyViolation reports a 23503: the plan row an attempt created
// or locked was deleted before the head referenced it.
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// Unreferenced plans are swept by Prune after its round branches, one
// batch of PruneBatch per transaction. A plan is unreferenced when no head
// names it, whichever prune (or none) removed its heads, so every call also
// collects plans left behind by an earlier skipped batch. The candidates
// are taken FOR UPDATE SKIP LOCKED: a planner's FOR KEY SHARE (reuse) or
// own uncommitted insert keeps a row out of the batch, and the sweep never
// waits on a plan lock. The ON DELETE RESTRICT check may still find a head
// that referenced the row after the statement's snapshot (23503) or wait on
// a locked head row until lock_timeout (55P03); either skips the batch.
const planSweepSQL = `WITH dead AS (
  SELECT p.id FROM assets_sync_plans p
  WHERE NOT EXISTS (SELECT 1 FROM assets_sync_runs h WHERE h.plan_id = p.id)
  ORDER BY p.id LIMIT ? FOR UPDATE OF p SKIP LOCKED)
DELETE FROM assets_sync_plans d USING dead WHERE d.id = dead.id`

// planSweepSavepoint guards the sweep statement inside its batch
// transaction.
const planSweepSavepoint = "plan_sweep"

// planSweepStage is a test seam, nil in production, called with the batch
// transaction after the savepoint and just before the sweep statement.
var planSweepStage func(tx *gorm.DB)

// sweepPlansTx runs one sweep batch in tx: SET LOCAL lock_timeout = '2s',
// a checked SAVEPOINT plan_sweep, then planSweepSQL. On 23503 or 55P03 it
// runs a checked ROLLBACK TO SAVEPOINT plan_sweep and returns skipped=true,
// so the batch deletes nothing and the caller ends the sweep; a failed
// rollback or any other error is returned. Savepoints use checked Exec
// because the pinned driver's SavePoint/RollbackTo discard errors.
func sweepPlansTx(tx *gorm.DB) (deleted int64, skipped bool, err error) {
	if err := tx.Exec(`SET LOCAL lock_timeout = '2s'`).Error; err != nil {
		return 0, false, err
	}
	if err := tx.Exec("SAVEPOINT " + planSweepSavepoint).Error; err != nil {
		return 0, false, err
	}
	if planSweepStage != nil {
		planSweepStage(tx)
	}
	result := tx.Exec(planSweepSQL, PruneBatch)
	if result.Error == nil {
		return result.RowsAffected, false, nil
	}
	if !isForeignKeyViolation(result.Error) && !isLockNotAvailable(result.Error) {
		return 0, false, result.Error
	}
	if err := tx.Exec("ROLLBACK TO SAVEPOINT " + planSweepSavepoint).Error; err != nil {
		return 0, false, err
	}
	return 0, true, nil
}

// isLockNotAvailable reports a 55P03: lock_timeout expired.
func isLockNotAvailable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}
