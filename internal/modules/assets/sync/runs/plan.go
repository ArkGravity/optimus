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
