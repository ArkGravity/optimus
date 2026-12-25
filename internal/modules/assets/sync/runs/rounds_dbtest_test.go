//go:build dbtest

package runs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

const elemEUWest = "instance/region/eu-west-1/eu-west-1"

func (f *expiryFixture) roundsSvc() *Service { return NewService(f.repo).WithRounds(f.repo) }

func (f *expiryFixture) rounds(g scope.Grants, q RoundsQuery) *RoundsPage {
	f.t.Helper()
	page, err := f.roundsSvc().Rounds(scope.WithGrants(context.Background(), g), q)
	require.NoError(f.t, err)
	require.False(f.t, page.AsOf.IsZero())
	require.NotNil(f.t, page.Items)
	return page
}

func (f *expiryFixture) round(id uint64) *RoundDetail {
	f.t.Helper()
	d, err := f.roundsSvc().Round(scope.WithGrants(context.Background(), scope.System()), id)
	require.NoError(f.t, err)
	require.False(f.t, d.AsOf.IsZero())
	require.NotNil(f.t, d.Units)
	require.NotNil(f.t, d.UnplannedRuns)
	return d
}

func requireNotFound(t *testing.T, err error) {
	t.Helper()
	var ae *apperr.BizError
	require.True(t, errors.As(err, &ae), "%v", err)
	require.Equal(t, apperr.CodeNotFound, ae.Code)
}

// legacyHead inserts a planning row without round provenance.
func (f *expiryFixture) legacyHead(status string, code int32) uint64 {
	f.t.Helper()
	now := time.Now()
	row := models.AssetsSyncRun{CloudAccountID: f.account.ID, Provider: f.account.Provider, LocationType: "global", Location: "global",
		ScopeRevision: f.account.ScopeRevision, ResourceType: "planning", Status: status, ErrorCode: code, Trigger: "cron", StartedAt: now.Add(-time.Hour)}
	if status != "running" {
		row.FinishedAt = &now
	}
	require.NoError(f.t, f.gdb.Create(&row).Error)
	return row.ID
}

// closedRound inserts a closed successful head planning the elements; ok
// lists the elements that get a successful child with items.
func (f *expiryFixture) closedRound(reason string, planned []string, ok ...string) uint64 {
	f.t.Helper()
	p := models.StringArray(planned)
	now := time.Now()
	head := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		PlannedUnits: &p, FinishedAt: &now, ClosedAt: &now, CloseReason: &reason})
	for _, e := range ok {
		f.childFor(head, e, "success", 1, 0)
	}
	return head
}

// childFor inserts a terminal or running child for an element.
func (f *expiryFixture) childFor(head uint64, element, status string, items, code int32) uint64 {
	f.t.Helper()
	parts := strings.Split(element, "/")
	attempt := int64(1)
	row := models.AssetsSyncRun{ResourceType: parts[0], LocationType: parts[1], Location: parts[2], Region: parts[3], Status: status,
		ParentRunID: &head, Attempt: &attempt, ItemsSeen: items, ErrorCode: code}
	if status != "running" {
		now := time.Now()
		row.FinishedAt = &now
	}
	return f.roundRow(row)
}

func (f *expiryFixture) finishUnit(id uint64, items int32) {
	f.t.Helper()
	require.NoError(f.t, finishForTest(f.t, f.gdb, id, FinishRequest{Status: "success", ItemsSeen: items}))
}

func TestRoundStates(t *testing.T) {
	ctx := context.Background()
	type want struct {
		state    string
		coverage *float64
		reason   string
	}
	cov := func(v float64) *float64 { return &v }
	check := func(t *testing.T, f *expiryFixture, id uint64, w want) *RoundDetail {
		t.Helper()
		d := f.round(id)
		require.Equal(t, w.state, d.State)
		if w.coverage == nil {
			require.Nil(t, d.Coverage)
		} else {
			require.NotNil(t, d.Coverage)
			require.InDelta(t, *w.coverage, *d.Coverage, 1e-9)
		}
		if w.reason == "" {
			require.Nil(t, d.CloseReason)
		} else {
			require.NotNil(t, d.CloseReason)
			require.Equal(t, w.reason, *d.CloseReason)
		}
		return d
	}

	t.Run("legacy", func(t *testing.T) {
		f := newExpiryFixture(t)
		for _, c := range []struct {
			status string
			code   int32
		}{{"success", 0}, {"failed", 43208}, {"failed", 43211}, {"running", 0}} {
			d := check(t, f, f.legacyHead(c.status, c.code), want{state: RoundStateLegacy})
			require.Equal(t, c.status, d.Planning.Status, "the factual planning status stays visible")
			require.Zero(t, d.Planned)
		}
	})
	t.Run("skipped", func(t *testing.T) {
		f := newExpiryFixture(t)
		id, err := f.repo.InsertSkippedHead(ctx, SkipRequest{CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision, Trigger: "cron"})
		require.NoError(t, err)
		check(t, f, id, want{state: RoundStateSkipped, reason: CloseSkipped})
	})
	t.Run("planning", func(t *testing.T) {
		f := newExpiryFixture(t)
		check(t, f, f.planning(15*time.Minute).ID, want{state: RoundStatePlanning})
	})
	t.Run("planning expired then reaped", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planning(15 * time.Minute)
		f.expire(head.ID)
		d := check(t, f, head.ID, want{state: RoundStatePlanningInterrupted, reason: CloseExpired})
		require.Equal(t, "running", d.Planning.Status)
		require.Equal(t, ReapResult{Runs: 1}, f.reap())
		d = check(t, f, head.ID, want{state: RoundStatePlanningInterrupted, reason: CloseExpired})
		require.Equal(t, "failed", d.Planning.Status)
		require.NotNil(t, d.Planning.ErrorCode)
		require.EqualValues(t, 43211, *d.Planning.ErrorCode)
	})
	t.Run("planning failed", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planning(15 * time.Minute)
		_, err := f.repo.FinishPlanningFailed(ctx, head.ID, FinishRequest{Status: "failed", Error: "x", ErrorCode: 43208})
		require.NoError(t, err)
		d := check(t, f, head.ID, want{state: RoundStatePlanningFailed, reason: ClosePlanningFailed})
		require.EqualValues(t, 43208, *d.Planning.ErrorCode)
	})
	t.Run("running with progress", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast, elemUSWest)
		f.finishUnit(f.unit(head).ID, 2)
		d := check(t, f, head.ID, want{state: RoundStateRunning, coverage: cov(0.5)})
		require.Nil(t, d.FinishedAt)
		require.EqualValues(t, 1, d.Pending)
	})
	t.Run("running head after expiry", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast, elemUSWest)
		f.finishUnit(f.unit(head).ID, 2)
		f.expire(head.ID)
		d := check(t, f, head.ID, want{state: RoundStatePartial, coverage: cov(0.5), reason: CloseExpired})
		require.EqualValues(t, 0, d.Pending)
		require.EqualValues(t, 1, d.Omitted)
	})
	t.Run("closed complete", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast, elemUSWest)
		f.finishUnit(f.unit(head).ID, 2)
		west, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "us-west-2"))
		require.NoError(t, err)
		f.finishUnit(west.ID, 0)
		outcome, err := f.repo.CloseRound(ctx, head.ID, StopNone)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		d := check(t, f, head.ID, want{state: RoundStateComplete, coverage: cov(1), reason: CloseCompleted})
		require.EqualValues(t, 1, d.Empty)
		require.EqualValues(t, 2, d.Succeeded)
	})
	t.Run("open expired all ok", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast)
		f.finishUnit(f.unit(head).ID, 2)
		f.expire(head.ID)
		d := check(t, f, head.ID, want{state: RoundStateComplete, coverage: cov(1), reason: CloseExpired})
		require.NotNil(t, d.FinishedAt, "an open expired head finishes at its expiry")
		require.True(t, f.row(head.ID).ExpiresAt.Equal(*d.FinishedAt))
	})
}

func TestRoundOneThirdExample(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	head := f.openHead(elemEUWest, elemUSEast, elemUSWest)
	east := f.unit(head)
	f.finishUnit(east.ID, 0)
	west, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "us-west-2"))
	require.NoError(t, err)
	_, err = f.repo.FinishUnitFailed(ctx, west.ID, west.Attempt, FinishRequest{Status: "failed", Error: "x", ErrorCode: 43208})
	require.NoError(t, err)
	_, err = f.repo.CloseRound(ctx, head.ID, StopIdentity)
	require.NoError(t, err)

	d := f.round(head.ID)
	require.Equal(t, RoundStatePartial, d.State)
	require.Equal(t, CloseStoppedIdentity, *d.CloseReason)
	require.InDelta(t, 1.0/3, *d.Coverage, 1e-9)
	require.EqualValues(t, 3, d.Planned)
	require.EqualValues(t, 1, d.Empty)
	require.EqualValues(t, 1, d.Succeeded)
	require.EqualValues(t, 1, d.Failed)
	require.EqualValues(t, 1, d.Omitted)
	page := f.rounds(scope.System(), RoundsQuery{})
	require.Len(t, page.Items, 1)
	require.Equal(t, d.RoundItem, page.Items[0], "list item and detail agree")
	page = f.rounds(scope.System(), RoundsQuery{State: RoundStatePartial})
	require.Len(t, page.Items, 1)
	require.Equal(t, d.RoundItem, page.Items[0], "the state path derives the same item")
}

func TestRoundsPendingVsOmitted(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	unitState := func(id uint64, identity string) string {
		for _, u := range f.round(id).Units {
			if u.Identity == identity {
				return u.State
			}
		}
		t.Fatalf("no unit %s", identity)
		return ""
	}
	open := f.openHead(elemUSEast, elemUSWest)
	f.finishUnit(f.unit(open).ID, 1)
	require.Equal(t, "pending", unitState(open.ID, "instance/region/us-west-2"))
	_, err := f.repo.CloseRound(ctx, open.ID, StopDeadline)
	require.NoError(t, err)
	require.Equal(t, "omitted", unitState(open.ID, "instance/region/us-west-2"))

	expired := f.openHead(elemUSEast)
	f.expire(expired.ID)
	require.Equal(t, "omitted", unitState(expired.ID, "instance/region/us-east-1"), "open expired before reaping")
}

func TestRoundsDroppedUnitNotInCoverage(t *testing.T) {
	f := newExpiryFixture(t)
	n := f.closedRound(CloseCompleted, []string{elemUSEast, elemUSWest}, elemUSEast, elemUSWest)
	next := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, accepted_attempt, accepted_sweep_at, accepted_run_id)
VALUES (?, 'instance', 'region', 'us-west-2', 'us-west-2', 1, clock_timestamp(), ?)`, f.account.ID, n).Error)
	var fenceBefore string
	require.NoError(t, f.gdb.Raw(`SELECT u::text FROM assets_sync_units u`).Scan(&fenceBefore).Error)
	var runsBefore int64
	require.NoError(t, f.gdb.Model(&models.AssetsSyncRun{}).Count(&runsBefore).Error)

	d := f.round(next)
	require.EqualValues(t, 1, d.Planned, "the dropped unit is outside round N+1")
	require.Equal(t, RoundStateComplete, d.State)
	require.InDelta(t, 1.0, *d.Coverage, 1e-9)
	require.EqualValues(t, 2, f.round(n).Planned)

	var fenceAfter string
	require.NoError(t, f.gdb.Raw(`SELECT u::text FROM assets_sync_units u`).Scan(&fenceAfter).Error)
	require.Equal(t, fenceBefore, fenceAfter, "fence unchanged")
	var runsAfter int64
	require.NoError(t, f.gdb.Model(&models.AssetsSyncRun{}).Count(&runsAfter).Error)
	require.Equal(t, runsBefore, runsAfter, "rows not pruned")
}

// sqlRecorder records every statement the gorm instance runs.
type sqlRecorder struct {
	mu   sync.Mutex
	sqls []string
}

func (r *sqlRecorder) install(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	record := func(db *gorm.DB) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.sqls = append(r.sqls, db.Statement.SQL.String())
	}
	require.NoError(t, gdb.Callback().Query().After("gorm:query").Register("test:rec_query", record))
	require.NoError(t, gdb.Callback().Row().After("gorm:row").Register("test:rec_row", record))
	require.NoError(t, gdb.Callback().Raw().After("gorm:raw").Register("test:rec_raw", record))
}

func (r *sqlRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.sqls
	r.sqls = nil
	return out
}

func TestRoundsWholeAccountTruthTable(t *testing.T) {
	f := newExpiryFixture(t)
	a := f.account
	headA := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	key := dbtest.SeedCloudKey(t, f.gdb, "rounds-b-key")
	b := dbtest.SeedCloudAccount(t, f.gdb, key.ID, "rounds-b", "us-east-1")
	require.NoError(t, f.gdb.First(b, b.ID).Error)
	f.account = b
	headB := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	f.account = a
	// headB carries stored final counts (as its closure would), headA does
	// not: state reads cover both derivation branches.
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET final_planned = 1, final_succeeded = 1, final_empty = 0,
  final_failed = 0, final_interrupted = 0, final_omitted = 0 WHERE id = ?`, headB).Error)

	rec := &sqlRecorder{}
	rec.install(t, f.gdb)
	svc := f.roundsSvc()

	// Zero grants: one clock read, no data SQL, a real as_of.
	ctx := scope.WithGrants(context.Background(), scope.Grants{})
	rec.take()
	page, err := svc.Rounds(ctx, RoundsQuery{})
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.Zero(t, page.Total)
	require.False(t, page.AsOf.IsZero())
	sqls := rec.take()
	require.Len(t, sqls, 1, "%v", sqls)
	require.Contains(t, sqls[0], "clock_timestamp()")
	require.NotContains(t, sqls[0], "assets_sync_runs")
	_, err = svc.Round(ctx, headA)
	requireNotFound(t, err)
	require.Empty(t, rec.take(), "detail with zero grants runs no SQL")

	cases := []struct {
		name    string
		grants  scope.Grants
		account uint64
		want    []uint64
		detail  []uint64 // visible details when they differ from want
	}{
		{"partial grant", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}}}, 0, nil, nil},
		{"partial grants not merged", scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall}},
			{PolicyID: 2, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		}}, 0, nil, nil},
		{"action only", scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionOperate}}}, 0, nil, nil},
		{"manage only", scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionManage}}}, 0, nil, nil},
		{"unreadable account_id", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}}, b.ID, nil, []uint64{headA}},
		{"whole account", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}}, 0, []uint64{headA}, nil},
		{"all accounts", scope.Grants{Read: []scope.ReadGrant{{AllAccounts: true, Families: allFamilies}}}, 0, []uint64{headB, headA}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := f.rounds(tc.grants, RoundsQuery{AccountID: tc.account})
			ids := []uint64{}
			for _, it := range page.Items {
				ids = append(ids, it.RoundID)
			}
			require.Equal(t, append([]uint64{}, tc.want...), ids)
			require.EqualValues(t, len(tc.want), page.Total)
			latest := f.rounds(tc.grants, RoundsQuery{AccountID: tc.account, Latest: true, State: RoundStateComplete})
			require.EqualValues(t, len(tc.want), latest.Total)
			// The state filter without latest selects heads apart from the
			// list (stateScan); the same grants apply.
			state := f.rounds(tc.grants, RoundsQuery{AccountID: tc.account, State: RoundStateComplete})
			require.Equal(t, append([]uint64{}, tc.want...), roundIDs(state))
			require.EqualValues(t, len(tc.want), state.Total)
			require.Empty(t, roundIDs(f.rounds(tc.grants, RoundsQuery{AccountID: tc.account, State: RoundStatePartial})))

			gctx := scope.WithGrants(context.Background(), tc.grants)
			detail := tc.want
			if tc.detail != nil {
				detail = tc.detail
			}
			for _, id := range []uint64{headA, headB} {
				visible := false
				for _, w := range detail {
					visible = visible || w == id
				}
				d, err := f.roundsSvc().Round(gctx, id)
				if visible {
					require.NoError(t, err)
					require.Equal(t, id, d.RoundID)
				} else {
					requireNotFound(t, err)
				}
			}
		})
	}

	t.Run("deleted account", func(t *testing.T) {
		require.NoError(t, f.gdb.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, b.ID).Error)
		all := scope.Grants{Read: []scope.ReadGrant{{AllAccounts: true, Families: allFamilies}}}
		page := f.rounds(all, RoundsQuery{})
		require.EqualValues(t, 1, page.Total)
		require.Equal(t, headA, page.Items[0].RoundID)
		for _, g := range []scope.Grants{all, scope.System()} {
			state := f.rounds(g, RoundsQuery{State: RoundStateComplete})
			require.Equal(t, []uint64{headA}, roundIDs(state), "a deleted account's heads are absent from state reads")
			require.EqualValues(t, 1, state.Total)
			require.Empty(t, roundIDs(f.rounds(g, RoundsQuery{AccountID: b.ID, State: RoundStateComplete})))
		}
		_, err := f.roundsSvc().Round(scope.WithGrants(context.Background(), scope.System()), headB)
		requireNotFound(t, err)
	})
}

func roundIDs(page *RoundsPage) []uint64 {
	ids := []uint64{}
	for _, it := range page.Items {
		ids = append(ids, it.RoundID)
	}
	return ids
}

func TestRoundsStateFilterAcrossPages(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	var partial []uint64
	for i := 0; i < 9; i++ {
		if i%2 == 0 {
			partial = append(partial, f.closedRound(CloseStoppedIdentity, []string{elemUSEast}))
		} else {
			f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		}
	}
	skip, err := f.repo.InsertSkippedHead(ctx, SkipRequest{CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision, Trigger: "cron"})
	require.NoError(t, err)
	// Ties on started_at never decide order.
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET started_at = '2026-12-01T00:00:00Z' WHERE parent_run_id IS NULL`).Error)

	key := dbtest.SeedCloudKey(t, f.gdb, "pages-b-key")
	b := dbtest.SeedCloudAccount(t, f.gdb, key.ID, "pages-b", "us-east-1")
	require.NoError(t, f.gdb.First(b, b.ID).Error)
	a := f.account
	f.account = b
	bPartial := f.closedRound(CloseStoppedIdentity, []string{elemUSEast})
	bLatest := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	f.account = a

	sys := scope.System()
	p1 := f.rounds(sys, RoundsQuery{AccountID: a.ID, State: RoundStatePartial, Page: 1, Size: 2})
	p2 := f.rounds(sys, RoundsQuery{AccountID: a.ID, State: RoundStatePartial, Page: 2, Size: 2})
	p3 := f.rounds(sys, RoundsQuery{AccountID: a.ID, State: RoundStatePartial, Page: 3, Size: 2})
	require.Equal(t, []uint64{partial[4], partial[3]}, roundIDs(p1))
	require.Equal(t, []uint64{partial[2], partial[1]}, roundIDs(p2))
	require.Equal(t, []uint64{partial[0]}, roundIDs(p3))
	for _, p := range []*RoundsPage{p1, p2, p3} {
		require.EqualValues(t, 5, p.Total)
	}

	all := f.rounds(sys, RoundsQuery{State: RoundStatePartial, Size: 200})
	require.Equal(t, []uint64{bPartial, partial[4], partial[3], partial[2], partial[1], partial[0]}, roundIDs(all))

	// latest includes skips by default; skipped=false excludes them first.
	latest := f.rounds(sys, RoundsQuery{Latest: true})
	require.Equal(t, []uint64{bLatest, skip}, roundIDs(latest))
	no := false
	latest = f.rounds(sys, RoundsQuery{Latest: true, Skipped: &no})
	require.Equal(t, []uint64{bLatest, partial[4]}, roundIDs(latest))
	latest = f.rounds(sys, RoundsQuery{Latest: true, Skipped: &no, State: RoundStatePartial})
	require.Equal(t, []uint64{partial[4]}, roundIDs(latest))
	require.EqualValues(t, 1, latest.Total)
	latest = f.rounds(sys, RoundsQuery{Latest: true, State: RoundStatePartial})
	require.Empty(t, roundIDs(latest), "the latest head of a is the skip")

	noSkips := f.rounds(sys, RoundsQuery{AccountID: a.ID, Skipped: &no, Size: 200})
	require.EqualValues(t, 9, noSkips.Total)
	require.NotContains(t, roundIDs(noSkips), skip)
	withSkips := f.rounds(sys, RoundsQuery{AccountID: a.ID, Size: 3, Page: 1})
	require.EqualValues(t, 10, withSkips.Total)
	require.Equal(t, skip, withSkips.Items[0].RoundID)
}

func TestRoundsLatestPrefersRoundProvenance(t *testing.T) {
	f := newExpiryFixture(t)
	newer := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	legacy := f.legacyHead("success", 0)
	require.Greater(t, legacy, newer)
	page := f.rounds(scope.System(), RoundsQuery{Latest: true})
	require.Equal(t, []uint64{newer}, roundIDs(page), "any round head outranks legacy evidence")
}

func TestRoundsExpiryCrossingSameAsOf(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + interval '400 milliseconds' WHERE id = ?`, head.ID).Error)
	roundsBetweenReads = func() { time.Sleep(600 * time.Millisecond) }
	t.Cleanup(func() { roundsBetweenReads = nil })
	page := f.rounds(scope.System(), RoundsQuery{State: RoundStateRunning})
	roundsBetweenReads = nil
	require.EqualValues(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	require.Equal(t, RoundStateRunning, page.Items[0].State)
	require.Nil(t, page.Items[0].CloseReason)

	page = f.rounds(scope.System(), RoundsQuery{})
	require.Equal(t, RoundStatePartial, page.Items[0].State, "the next request sees the expiry")
	require.EqualValues(t, 1, page.Items[0].Omitted)
	require.True(t, page.AsOf.After(*page.Items[0].FinishedAt) || page.AsOf.Equal(*page.Items[0].FinishedAt))
}

func TestRoundsExpiryCrossingWithoutState(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast)
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + interval '400 milliseconds' WHERE id = ?`, head.ID).Error)
	roundsBetweenReads = func() { time.Sleep(600 * time.Millisecond) }
	t.Cleanup(func() { roundsBetweenReads = nil })
	page := f.rounds(scope.System(), RoundsQuery{})
	roundsBetweenReads = nil
	require.Equal(t, RoundStateRunning, page.Items[0].State)
	require.EqualValues(t, 1, page.Items[0].Pending)
}

func TestRoundDetailUnits(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	const zoneElem = "instance/zone/us-central1-a/us-central1"
	const netElem = "network/global/global/"
	planned := models.StringArray{elemUSEast, zoneElem, netElem}
	head := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		PlannedUnits: &planned, ExpiresAt: ptrTime(time.Now().Add(time.Hour))})
	zone := f.childFor(head, zoneElem, "success", 5, 0)
	net := f.childFor(head, netElem, "failed", 0, 43208)
	for _, id := range []uint64{zone, net} {
		require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = (SELECT expires_at FROM assets_sync_runs WHERE id = ?) WHERE id = ?`, head, id).Error)
	}

	d := f.round(head)
	require.Equal(t, RoundStateRunning, d.State)
	require.Len(t, d.Units, 3)
	east, z, n := d.Units[0], d.Units[1], d.Units[2]
	require.Equal(t, RoundUnit{Identity: "instance/region/us-east-1", Region: "us-east-1", State: "pending"}, east)

	require.Equal(t, "instance/zone/us-central1-a", z.Identity)
	require.Equal(t, "us-central1", z.Region)
	require.Equal(t, "us-central1-a", z.Zone)
	require.Equal(t, "ok", z.State)
	require.Equal(t, zone, *z.RunID)
	require.NotNil(t, z.StartedAt)
	require.NotNil(t, z.FinishedAt)
	require.EqualValues(t, 5, *z.ItemsSeen)
	require.Nil(t, z.ErrorCode)

	require.Equal(t, "network/global/global", n.Identity)
	require.Equal(t, "", n.Region)
	require.Equal(t, "", n.Zone)
	require.Equal(t, "failed", n.State)
	require.Equal(t, net, *n.RunID)
	require.EqualValues(t, 43208, *n.ErrorCode)
	require.Empty(t, d.UnplannedRuns)
	require.EqualValues(t, 1, d.Succeeded)
	require.EqualValues(t, 1, d.Failed)
	require.EqualValues(t, 1, d.Pending)

	svc := f.roundsSvc()
	sys := scope.WithGrants(ctx, scope.System())
	_, err := svc.Round(sys, zone)
	requireNotFound(t, err)

	key := dbtest.SeedCloudKey(t, f.gdb, "detail-b-key")
	b := dbtest.SeedCloudAccount(t, f.gdb, key.ID, "detail-b", "us-east-1")
	skip, err := f.repo.InsertSkippedHead(ctx, SkipRequest{CloudAccountID: b.ID, Provider: "aws", ScopeRevision: 1, Trigger: "cron"})
	require.NoError(t, err)
	onlyA := scope.WithGrants(ctx, scope.Grants{Read: []scope.ReadGrant{{AccountID: f.account.ID, Families: allFamilies}}})
	_, err = svc.Round(onlyA, skip)
	requireNotFound(t, err)
	_, err = svc.Round(sys, skip)
	require.NoError(t, err)
	onlyB := scope.WithGrants(ctx, scope.Grants{Read: []scope.ReadGrant{{AccountID: b.ID, Families: allFamilies}}})
	_, err = svc.Round(onlyB, head)
	requireNotFound(t, err)
	_, err = svc.Round(sys, 999999)
	requireNotFound(t, err)
}

func TestRoundDetailUnplannedRuns(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	stray := f.childFor(head, elemUSWest, "success", 1, 0)
	d := f.round(head)
	require.EqualValues(t, 1, d.Planned)
	require.Len(t, d.UnplannedRuns, 1)
	require.Equal(t, stray, d.UnplannedRuns[0].ID)
	require.Equal(t, RoundStateComplete, d.State)
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestRoundsMultiProcessHeads(t *testing.T) {
	f := newExpiryFixture(t)
	h1 := f.openHead(elemUSEast)
	c1 := f.unit(h1)
	h2 := f.openHead(elemUSEast)
	c2 := f.unit(h2)
	page := f.rounds(scope.System(), RoundsQuery{})
	require.Equal(t, []uint64{h2.ID, h1.ID}, roundIDs(page))
	for _, it := range page.Items {
		require.EqualValues(t, 1, it.Running)
		require.Equal(t, RoundStateRunning, it.State)
	}
	require.Equal(t, c1.ID, *f.round(h1.ID).Units[0].RunID)
	require.Equal(t, c2.ID, *f.round(h2.ID).Units[0].RunID)
}

func TestRoundsProcessStopped(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.openHead(elemUSEast, elemUSWest)
	child := f.unit(head)
	f.expire(head.ID)
	f.expire(child.ID)

	before := f.round(head.ID)
	require.Equal(t, RoundStatePartial, before.State)
	require.Equal(t, CloseExpired, *before.CloseReason)
	require.EqualValues(t, 1, before.Interrupted)
	require.EqualValues(t, 1, before.Omitted)
	require.InDelta(t, 0, *before.Coverage, 1e-9)

	require.Equal(t, ReapResult{Runs: 1, Heads: 1}, f.reap())
	after := f.round(head.ID)
	require.Equal(t, RoundStatePartial, after.State)
	require.Equal(t, CloseExpired, *after.CloseReason)
	require.EqualValues(t, 1, after.Interrupted)
	require.EqualValues(t, 1, after.Omitted)
	require.True(t, f.row(head.ID).ClosedAt.Equal(*after.FinishedAt), "a closed head finishes at closed_at")
}
