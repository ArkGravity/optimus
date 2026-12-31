package perf

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// OverviewVariant is how GET /overview carries counts and tag gaps: inline
// in the one-transaction response, or separate (read per family).
type OverviewVariant string

const (
	OverviewInline   OverviewVariant = "inline"
	OverviewSeparate OverviewVariant = "separate"
)

// Overview budgets (spec §Performance, PR 2): p95 of the plain run, per
// scope. The 5k budget is a gate without fallback; a 50k breach (after SQL
// tuning) selects the per-family fallback, never a relaxed budget.
const (
	OverviewBudget5k  = 300 * time.Millisecond
	OverviewBudget50k = 1500 * time.Millisecond
)

// DecideOverviewVariant applies the PR 2 decision rule to the plain run's
// p95 per scope: any 5k p95 above 300 ms is a failed gate (an error); the
// maximum 50k p95 above 1.5 s selects "separate"; otherwise "inline".
func DecideOverviewVariant(p95By5k, p95By50k map[string]time.Duration) (OverviewVariant, error) {
	if len(p95By5k) == 0 || len(p95By50k) == 0 {
		return "", errors.New("overview decision needs p95 results at both 5k and 50k")
	}
	var failed []string
	for _, name := range sortedKeys(p95By5k) {
		if p := p95By5k[name]; p > OverviewBudget5k {
			failed = append(failed, fmt.Sprintf("%s p95 %s > %s", name, p, OverviewBudget5k))
		}
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("overview 5k gate failed: %s", strings.Join(failed, "; "))
	}
	var worst time.Duration
	for _, p := range p95By50k {
		worst = max(worst, p)
	}
	if worst > OverviewBudget50k {
		return OverviewSeparate, nil
	}
	return OverviewInline, nil
}

func sortedKeys(m map[string]time.Duration) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
