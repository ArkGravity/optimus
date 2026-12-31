package runs

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strconv"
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
// the head references a plan row its statement's snapshot cannot see (the
// row was inserted by the transaction that attached it, committed while
// the statement waited on the head lock).
func stalePlanSQL(a, planCol string) string {
	return "COALESCE(" + a + ".plan_id IS NOT NULL AND " + a + "." + planCol + " IS NULL, FALSE)"
}

// inlinePlanSetSQL is the temporary inline plan SET of the writer; Task 5 removes it.
const inlinePlanSetSQL = "planned_units = ?::text[]"

// insertUnitAttempt is a test seam, nil in production: called after each
// InsertUnit attempt that inserted no row, with the observed stale flag;
// its result replaces the flag (tests force repeated stale results).
var insertUnitAttempt func(attempt int, stale bool) bool
