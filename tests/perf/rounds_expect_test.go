package perf

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestExpectRounds pins the rounds oracle to the reviewer's independent
// recalculation from the generator rules, for account IDs 1–20.
func TestExpectRounds(t *testing.T) {
	ids := make([]uint64, 0, 20)
	for i := uint64(1); i <= 20; i++ {
		ids = append(ids, i)
	}
	cases := []struct {
		name                                           string
		m                                              roundModel
		units                                          int
		all, latest, partial, latestComplete           int64
		sumComplete, sumPartial, sumRunning, sumFailed int64
		// star is A* (the lowest account with a complete latest round) and
		// starPartial its state=partial total, as measured in Task 1.
		star        uint64
		starPartial int64
	}{
		{"model20", model20, 20, 172_800, 20, 65_195, 10, 10, 4, 5, 1, 2, 3_259},
		{"model25", model25, 25, 172_800, 20, 79_031, 9, 9, 5, 5, 1, 1, 3_951},
		{"model25PlanID", model25PlanID, 25, 172_800, 20, 79_031, 9, 9, 5, 5, 1, 1, 3_951},
	}
	// Each model seeds its own shared fixture, keyed by layout and types.
	require.Equal(t, "inline|instance,network,database,security_group", model20.key())
	require.Equal(t, "inline|instance,network,database,security_group,network_edge", model25.key())
	require.Equal(t, "plan_id|instance,network,database,security_group,network_edge", model25PlanID.key())
	require.Equal(t, resourceTypes, model20.Types, "model25 must not alias resourceTypes")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.units, c.m.units())
			exp := expectRounds(c.m, ids)
			require.Equal(t, c.all, exp.All)
			require.Equal(t, c.latest, exp.Latest)
			require.Equal(t, c.partial, exp.Partial)
			require.Equal(t, c.latestComplete, exp.LatestComplete)
			require.Equal(t, c.sumComplete, exp.Summary.Complete)
			require.Equal(t, c.sumPartial, exp.Summary.Partial)
			require.Equal(t, c.sumRunning, exp.Summary.Running)
			require.Equal(t, c.sumFailed, exp.Summary.Failed)
			require.Equal(t, exp.Heads, exp.PlannedHeads+exp.FailedHeads)
			require.Equal(t, exp.Heads, exp.All)
			require.Equal(t, c.m.units()+1, c.m.stride())
			require.Equal(t, c.sumRunning*10, exp.Progress.Succeeded)
			require.Equal(t, c.sumRunning*int64(c.m.units()), exp.Progress.Planned)

			require.Len(t, exp.Accounts, 20)
			states := map[string]int64{}
			var partial int64
			star := uint64(0)
			for _, id := range ids {
				a, ok := exp.Accounts[id]
				require.True(t, ok, "account %d", id)
				require.Equal(t, int64(8_640), a.Heads, "account %d", id)
				states[a.LatestState]++
				partial += a.Partial
				if a.LatestState == "complete" && star == 0 {
					star = id
				}
			}
			require.Equal(t, exp.Partial, partial, "per-account partial totals sum to the whole")
			require.Equal(t, c.star, star, "A*")
			require.Equal(t, c.starPartial, exp.Accounts[star].Partial, "A* partial")
			var sum int64
			for _, n := range states {
				sum += n
			}
			require.Equal(t, int64(20), sum)
			require.Equal(t, map[string]int64{
				"complete": c.sumComplete, "partial": c.sumPartial, "running": c.sumRunning, "planning_failed": c.sumFailed,
			}, states)
		})
	}
}
