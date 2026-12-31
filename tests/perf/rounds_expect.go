package perf

import (
	"slices"
	"strings"
)

// This file has no build tag: the rounds oracle (expectRounds) is pure Go
// and its pinning test runs in `make test`.

var (
	regions       = []string{"us-east-1", "us-west-2", "eu-west-1", "eu-central-1", "ap-southeast-1"}
	resourceTypes = []string{"instance", "network", "database", "security_group"}
)

// roundsPerAcct is the rounds model's head count per account: 96 rounds a
// day over 90 days.
const roundsPerAcct = 96 * 90

// roundModel parameterises the 1B rounds fixture.
type roundModel struct {
	Types  []string // resource types per region, in plan order
	Layout string   // "inline" (planned_units) | "plan_id" (assets_sync_plans)
}

// units is the planned unit count of every planned head.
func (m roundModel) units() int { return len(m.Types) * len(regions) }

// stride is the head-ID stride: the head itself, then its units' children.
func (m roundModel) stride() int { return m.units() + 1 }

// key names the model's shared fixture.
func (m roundModel) key() string { return m.Layout + "|" + strings.Join(m.Types, ",") }

// model20 is the 1B model (20 units per round); model25 adds one
// network_edge unit per region (25 units, the edge-era plan).
// model25PlanID is model25 with every plan stored once in assets_sync_plans
// and referenced by plan_id (the PR 4 layout, the gated arm).
var (
	model20       = roundModel{Types: resourceTypes, Layout: "inline"}
	model25       = roundModel{Types: append(slices.Clone(resourceTypes), "network_edge"), Layout: "inline"}
	model25PlanID = roundModel{Types: model25.Types, Layout: "plan_id"}
)

// roundExpect is the fixture's expected population and read results,
// computed in Go from the generator rules: the head kind per (g, account
// ID), the head ID from the stride, and each child's outcome from the moduli
// on (head ID + unit). Never read back from storage.
type roundExpect struct {
	Heads, PlannedHeads, FailedHeads, OpenHeads, Children, CompletedPlanned int64
	// Filtered totals of the five reads (RoundsFilter semantics of
	// runs/rounds.go: latest picks one head per account before the state
	// filter).
	All, Latest, Partial, LatestComplete int64
	// Latest-head buckets and running progress of RoundSummary.
	Summary  struct{ Complete, Partial, Running, Failed int64 }
	Progress struct{ Succeeded, Planned int64 }
	// Per account: Heads (8,640) and the state of its latest head.
	Accounts map[uint64]accountExpect
}

type accountExpect struct {
	Heads int64
	// Partial is the account's state=partial total over all its heads.
	Partial     int64
	LatestState string // complete | partial | running | planning_failed
}

// Head kinds of the generator (insertRounds): an open round, failed
// planning, or a closed completed round.
const (
	kindRun  = "run"
	kindFail = "fail"
	kindDone = "done"
)

// roundKind mirrors the generator's kind rule for round g (0 = newest) of
// account id.
func roundKind(g int, id uint64) string {
	switch {
	case g == 0 && id%4 == 0:
		return kindRun
	case (uint64(g)+id)%53 == 7:
		return kindFail
	default:
		return kindDone
	}
}

// expectRounds derives the fixture's population and read results for the
// given account IDs. Heads are numbered by row_number() over (g DESC,
// account ID) as the generator does.
func expectRounds(m roundModel, accountIDs []uint64) roundExpect {
	ids := slices.Clone(accountIDs)
	slices.Sort(ids)
	units, stride := uint64(m.units()), uint64(m.stride())
	exp := roundExpect{Accounts: make(map[uint64]accountExpect, len(ids))}
	var rn uint64
	for g := roundsPerAcct - 1; g >= 0; g-- {
		for _, a := range ids {
			headID := rn*stride + 1
			rn++
			kind := roundKind(g, a)
			state := ""
			exp.Heads++
			switch kind {
			case kindFail:
				exp.FailedHeads++
				state = "planning_failed"
			case kindRun:
				exp.PlannedHeads++
				exp.OpenHeads++
				// 10 successful children, one running, the rest pending.
				exp.Children += 11
				state = "running"
			case kindDone:
				exp.PlannedHeads++
				exp.CompletedPlanned++
				exp.Children += int64(units)
				state = "complete"
				for u := uint64(0); u < units; u++ {
					if (headID+u)%97 == 1 || (headID+u)%89 == 3 {
						state = "partial"
						break
					}
				}
			}
			exp.All++
			acc := exp.Accounts[a]
			acc.Heads++
			if state == "partial" {
				exp.Partial++
				acc.Partial++
			}
			if g == 0 {
				acc.LatestState = state
				exp.Latest++
				switch state {
				case "complete":
					exp.LatestComplete++
					exp.Summary.Complete++
				case "partial":
					exp.Summary.Partial++
				case "running":
					exp.Summary.Running++
					exp.Progress.Succeeded += 10
					exp.Progress.Planned += int64(units)
				case "planning_failed":
					exp.Summary.Failed++
				}
			}
			exp.Accounts[a] = acc
		}
	}
	return exp
}
