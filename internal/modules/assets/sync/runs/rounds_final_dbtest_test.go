//go:build dbtest

package runs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// finalCounts reads a head's stored final counts (nil when not stored).
func (f *expiryFixture) finalCounts(id uint64) []int32 {
	f.t.Helper()
	var row struct {
		FinalPlanned, FinalSucceeded, FinalEmpty, FinalFailed, FinalInterrupted, FinalOmitted *int32
	}
	require.NoError(f.t, f.gdb.Raw(`SELECT final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted
FROM assets_sync_runs WHERE id = ?`, id).Scan(&row).Error)
	if row.FinalPlanned == nil {
		for _, v := range []*int32{row.FinalSucceeded, row.FinalEmpty, row.FinalFailed, row.FinalInterrupted, row.FinalOmitted} {
			require.Nil(f.t, v)
		}
		return nil
	}
	return []int32{*row.FinalPlanned, *row.FinalSucceeded, *row.FinalEmpty, *row.FinalFailed, *row.FinalInterrupted, *row.FinalOmitted}
}

// roundsView is every rounds read of the fixture, without as_of, for
// comparing two derivations.
type roundsView struct {
	Lists   map[string]*RoundsPage
	Details map[uint64]*RoundDetail
	Summary *RoundSummary
	Latest  map[uint64]RoundBrief
}

func (f *expiryFixture) roundsView(heads []uint64, accounts []uint64) roundsView {
	f.t.Helper()
	states := []string{"", RoundStateLegacy, RoundStateSkipped, RoundStatePlanning, RoundStatePlanningInterrupted,
		RoundStatePlanningFailed, RoundStateRunning, RoundStateComplete, RoundStatePartial}
	v := roundsView{Lists: map[string]*RoundsPage{}, Details: map[uint64]*RoundDetail{}}
	for _, state := range states {
		for _, latest := range []bool{false, true} {
			page := f.rounds(scope.System(), RoundsQuery{State: state, Latest: latest, Page: 1, Size: 200})
			page.AsOf = time.Time{} // as_of differs between reads
			v.Lists[state+"/"+map[bool]string{false: "all", true: "latest"}[latest]] = page
		}
	}
	// A restricted grant, an account filter, skipped=false and a second
	// state page (ids and total from one statement, heads derived by id).
	restricted := scope.Grants{Read: []scope.ReadGrant{
		{AccountID: accounts[1], Families: allFamilies}, {AccountID: accounts[2], Families: allFamilies},
		{AccountID: accounts[3], Families: []scope.Family{scope.FamilyInstance}}, // partial: not whole-account
	}}
	no := false
	for key, c := range map[string]struct {
		g scope.Grants
		q RoundsQuery
	}{
		"restricted/all":     {restricted, RoundsQuery{Page: 1, Size: 200}},
		"restricted/partial": {restricted, RoundsQuery{State: RoundStatePartial, Page: 1, Size: 200}},
		"account/partial":    {scope.System(), RoundsQuery{AccountID: accounts[1], State: RoundStatePartial, Page: 1, Size: 200}},
		"noskip/latest":      {scope.System(), RoundsQuery{Latest: true, Skipped: &no, Page: 1, Size: 200}},
		"partial/page2":      {scope.System(), RoundsQuery{State: RoundStatePartial, Page: 2, Size: 2}},
		"complete/page2":     {scope.System(), RoundsQuery{State: RoundStateComplete, Page: 2, Size: 1}},
	} {
		page := f.rounds(c.g, c.q)
		page.AsOf = time.Time{}
		v.Lists[key] = page
	}
	for _, id := range heads {
		d := f.round(id)
		d.AsOf = time.Time{}
		v.Details[id] = d
	}
	v.Summary = f.summary(scope.System(), "")
	v.Summary.AsOf = time.Time{}
	v.Latest = f.latestRounds(scope.System(), accounts...)
	return v
}

// TestRoundsStoredCountsMatchLiveDerivation builds every head shape through
// the production write paths, one account per shape so latest covers each,
// and asserts that reads using the stored final counts equal reads deriving
// every head live (stored counts cleared), for every state filter, with and
// without latest, the detail, the summary and last_round.
func TestRoundsStoredCountsMatchLiveDerivation(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	var heads, accounts []uint64
	add := func(id uint64) uint64 {
		heads = append(heads, id)
		return id
	}
	account := func(name string) {
		accounts = append(accounts, f.newAccount(name).ID)
	}
	finishSuccess := func(run UnitRun, items int32) {
		require.NoError(t, f.gdb.Transaction(func(tx *gorm.DB) error {
			return f.repo.FinishUnitSuccessTx(ctx, tx, run.ID, run.Attempt, items, 0)
		}))
	}
	closeRound := func(head Head, stop StopEvent) {
		outcome, err := f.repo.CloseRound(ctx, head.ID, stop)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
	}
	insertUnit := func(head Head, region string) UnitRun {
		run, err := f.repo.InsertUnit(ctx, f.unitRequest(head, region))
		require.NoError(t, err)
		return run
	}

	// Closed complete (normal closure): one ok, one empty.
	account("final-complete")
	complete := f.openHead(elemEUWest, elemUSEast)
	add(complete.ID)
	finishSuccess(insertUnit(complete, "us-east-1"), 3)
	finishSuccess(insertUnit(complete, "eu-west-1"), 0)
	closeRound(complete, StopNone)

	// Closed partial: one failed, one never admitted (omitted); an older
	// complete round in the same account.
	account("final-partial")
	older := f.openHead(elemUSEast)
	add(older.ID)
	finishSuccess(insertUnit(older, "us-east-1"), 1)
	closeRound(older, StopNone)
	partial := f.openHead(elemEUWest, elemUSEast)
	add(partial.ID)
	failed := insertUnit(partial, "us-east-1")
	_, err := f.repo.FinishUnitFailed(ctx, failed.ID, failed.Attempt, FinishRequest{Status: "failed", ErrorCode: 43204, Error: "fetch failed"})
	require.NoError(t, err)
	closeRound(partial, StopError)

	// Closed with an interrupted child: completed, state partial.
	account("final-interrupted")
	withInterrupted := f.openHead(elemEUWest, elemUSEast)
	add(withInterrupted.ID)
	interrupted := insertUnit(withInterrupted, "us-east-1")
	finishSuccess(insertUnit(withInterrupted, "eu-west-1"), 2)
	f.expire(interrupted.ID)
	require.Equal(t, int64(1), f.reap().Runs)
	closeRound(withInterrupted, StopNone)

	// Expired and closed 'expired' by the reaper once children settled.
	account("final-expired")
	expired := f.openHead(elemEUWest, elemUSEast)
	add(expired.ID)
	finishSuccess(insertUnit(expired, "us-east-1"), 4)
	f.expire(expired.ID)
	require.Equal(t, int64(1), f.reap().Heads)

	// Planning interrupted (reaped), planning failed, skipped.
	account("final-planning-interrupted")
	planningInterrupted := f.planning(15 * time.Minute)
	add(planningInterrupted.ID)
	f.expire(planningInterrupted.ID)
	require.Equal(t, int64(1), f.reap().Runs)
	account("final-planning-failed")
	planningFailed := f.planning(15 * time.Minute)
	add(planningFailed.ID)
	_, err = f.repo.FinishPlanningFailed(ctx, planningFailed.ID, FinishRequest{Status: "failed", ErrorCode: 43208, Error: "planning failed"})
	require.NoError(t, err)
	account("final-skipped")
	add(f.skipHead())

	// Live only: open running, planning, open expired (child still running),
	// closed while a planned child was running, legacy.
	account("final-open")
	open := f.openHead(elemEUWest, elemUSEast)
	add(open.ID)
	finishSuccess(insertUnit(open, "us-east-1"), 1)
	account("final-planning")
	add(f.planning(15 * time.Minute).ID)
	account("final-open-expired")
	openExpired := f.openHead(elemEUWest, elemUSEast)
	add(openExpired.ID)
	insertUnit(openExpired, "us-east-1")
	f.expire(openExpired.ID)
	account("final-closed-running")
	closedRunning := f.openHead(elemEUWest, elemUSEast)
	add(closedRunning.ID)
	insertUnit(closedRunning, "us-east-1")
	closeRound(closedRunning, StopError)
	account("final-legacy")
	add(f.legacyHead("success", 0))

	// Prior revision: the complete account's scope changes after its round.
	require.NoError(t, f.gdb.Exec(`UPDATE cloud_accounts SET scope_revision = scope_revision + 1 WHERE id = ?`, accounts[0]).Error)

	// Stored counts: planned, succeeded, empty, failed, interrupted, omitted.
	require.Equal(t, []int32{2, 2, 1, 0, 0, 0}, f.finalCounts(complete.ID))
	require.Equal(t, []int32{1, 1, 0, 0, 0, 0}, f.finalCounts(older.ID))
	require.Equal(t, []int32{2, 0, 0, 1, 0, 1}, f.finalCounts(partial.ID))
	require.Equal(t, []int32{2, 1, 0, 0, 1, 0}, f.finalCounts(withInterrupted.ID))
	require.Equal(t, []int32{2, 1, 0, 0, 0, 1}, f.finalCounts(expired.ID))
	require.Equal(t, []int32{0, 0, 0, 0, 0, 0}, f.finalCounts(planningInterrupted.ID))
	require.Equal(t, []int32{0, 0, 0, 0, 0, 0}, f.finalCounts(planningFailed.ID))
	require.Equal(t, []int32{0, 0, 0, 0, 0, 0}, f.finalCounts(heads[7]))
	for _, id := range heads[8:] {
		require.Nil(t, f.finalCounts(id), "head %d derives live", id)
	}
	var unitRows int64
	require.NoError(t, f.gdb.Raw(`SELECT count(*) FROM assets_sync_runs WHERE resource_type <> 'planning' AND final_planned IS NOT NULL`).Scan(&unitRows).Error)
	require.Zero(t, unitRows, "unit runs never carry final counts")

	stored := f.roundsView(heads, accounts)
	states := map[string]bool{}
	for _, it := range stored.Lists["/all"].Items {
		states[it.State] = true
	}
	require.Len(t, states, 8, "every round state is covered: %v", states)
	require.Equal(t, int64(1), stored.Summary.PriorRevision)
	require.Len(t, stored.Lists["partial/page2"].Items, 2, "the second state page is not empty")
	require.Greater(t, stored.Lists["partial/page2"].Total, int64(4))
	require.Len(t, stored.Lists["restricted/all"].Items, 3, "only the two whole-account grants' heads")
	// A state page past the end still reports the filtered total.
	partials := stored.Lists[RoundStatePartial+"/all"]
	require.Len(t, partials.Items, int(partials.Total))
	beyond := f.rounds(scope.System(), RoundsQuery{State: RoundStatePartial, Page: 3, Size: int(partials.Total)})
	require.Equal(t, partials.Total, beyond.Total)
	require.Empty(t, beyond.Items)

	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET final_planned = NULL, final_succeeded = NULL, final_empty = NULL,
  final_failed = NULL, final_interrupted = NULL, final_omitted = NULL`).Error)
	live := f.roundsView(heads, accounts)
	for key, page := range stored.Lists {
		require.Equal(t, live.Lists[key], page, "list %s", key)
	}
	for id, d := range stored.Details {
		require.Equal(t, live.Details[id], d, "detail %d", id)
	}
	require.Equal(t, live.Summary, stored.Summary)
	require.Equal(t, live.Latest, stored.Latest)

	// Reads use stored counts when present: a stored value wins over the
	// children.
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET final_planned = 2, final_succeeded = 1, final_empty = 0,
  final_failed = 0, final_interrupted = 0, final_omitted = 1 WHERE id = ?`, complete.ID).Error)
	require.Equal(t, RoundStatePartial, f.round(complete.ID).State)
}
