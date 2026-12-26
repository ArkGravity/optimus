//go:build dbtest && !race

package perf

// raceEnabled reports a -race build; see writeBudgetEnforced.
const raceEnabled = false
