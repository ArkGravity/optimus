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
// plan is its plan row's units, else its inline planned_units: heads
// written before the plan writer (and the inline regression fixtures) keep
// an inline plan, every other planned head references a plan row.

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
