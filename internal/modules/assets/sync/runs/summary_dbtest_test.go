//go:build dbtest

package runs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func (f *expiryFixture) summary(g scope.Grants, provider string) *RoundSummary {
	f.t.Helper()
	s, err := f.roundsSvc().RoundSummary(scope.WithGrants(context.Background(), g), RoundSummaryQuery{Provider: provider})
	require.NoError(f.t, err)
	require.False(f.t, s.AsOf.IsZero())
	return s
}

func (f *expiryFixture) latestRounds(g scope.Grants, ids ...uint64) map[uint64]RoundBrief {
	f.t.Helper()
	got, err := f.repo.LatestRoundsTx(context.Background(), f.gdb, g, ids)
	require.NoError(f.t, err)
	require.NotNil(f.t, got)
	return got
}

// newAccount seeds another live account and makes it the fixture's account.
func (f *expiryFixture) newAccount(name string) *models.CloudAccount {
	f.t.Helper()
	key := dbtest.SeedCloudKey(f.t, f.gdb, name+"-key")
	a := dbtest.SeedCloudAccount(f.t, f.gdb, key.ID, name, "us-east-1")
	require.NoError(f.t, f.gdb.First(a, a.ID).Error)
	f.account = a
	return a
}

// failedHead inserts a round head whose planning failed (43208).
func (f *expiryFixture) failedHead(startedAt time.Time) uint64 {
	f.t.Helper()
	now := time.Now()
	return f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "failed",
		ErrorCode: 43208, StartedAt: startedAt, FinishedAt: &now})
}

func (f *expiryFixture) skipHead() uint64 {
	f.t.Helper()
	id, err := f.repo.InsertSkippedHead(context.Background(), SkipRequest{CloudAccountID: f.account.ID, Provider: f.account.Provider, ScopeRevision: f.account.ScopeRevision, Trigger: "cron"})
	require.NoError(f.t, err)
	return id
}

// buckets renders the summary's counts for one comparison.
func buckets(s *RoundSummary) map[string]int64 {
	return map[string]int64{"accounts": s.Accounts, "missing": s.Missing, "legacy": s.Legacy, "prior_revision": s.PriorRevision,
		"failed": s.Failed, "partial": s.Partial, "running": s.Running, "complete": s.Complete}
}

func want(counts map[string]int64) map[string]int64 {
	out := map[string]int64{"accounts": 0, "missing": 0, "legacy": 0, "prior_revision": 0, "failed": 0, "partial": 0, "running": 0, "complete": 0}
	for k, v := range counts {
		out[k] = v
	}
	return out
}

func TestLatestHeadAdmissionOrder(t *testing.T) {
	f := newExpiryFixture(t)
	sys := scope.System()

	// a: a later-admitted failed head started before an earlier complete head.
	a := f.account
	aComplete := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	aFailed := f.failedHead(time.Now().Add(-24 * time.Hour))
	require.Greater(t, aFailed, aComplete)

	// b: a future-dated legacy head, then a current round.
	b := f.newAccount("latest-b")
	bLegacy := f.legacyHead("success", 0)
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET started_at = clock_timestamp() + interval '1 day' WHERE id = ?`, bLegacy).Error)
	bCurrent := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)

	// c: a legacy head with an explicitly higher id than a round head.
	c := f.newAccount("latest-c")
	cRound := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	now := time.Now()
	cLegacy := models.AssetsSyncRun{ID: cRound + 100000, CloudAccountID: c.ID, Provider: "aws", LocationType: "global", Location: "global",
		ScopeRevision: c.ScopeRevision, ResourceType: "planning", Status: "failed", ErrorCode: 43208, Trigger: "cron", StartedAt: now, FinishedAt: &now}
	require.NoError(t, f.gdb.Create(&cLegacy).Error)
	require.Greater(t, cLegacy.ID, cRound)

	// d: a newer skip after a complete round.
	d := f.newAccount("latest-d")
	dComplete := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	dSkip := f.skipHead()
	f.account = a

	// The list with latest=true includes skips; without skips d's complete
	// round is its latest.
	require.Equal(t, []uint64{dSkip, cRound, bCurrent, aFailed}, roundIDs(f.rounds(sys, RoundsQuery{Latest: true})))
	no := false
	require.Equal(t, []uint64{dComplete, cRound, bCurrent, aFailed}, roundIDs(f.rounds(sys, RoundsQuery{Latest: true, Skipped: &no})))

	failed := f.rounds(sys, RoundsQuery{Latest: true, State: RoundStatePlanningFailed})
	require.Equal(t, []uint64{aFailed}, roundIDs(failed))
	require.EqualValues(t, 1, failed.Total)
	complete := f.rounds(sys, RoundsQuery{Latest: true, State: RoundStateComplete})
	require.Equal(t, []uint64{cRound, bCurrent}, roundIDs(complete))
	require.EqualValues(t, 2, complete.Total)
	complete = f.rounds(sys, RoundsQuery{Latest: true, Skipped: &no, State: RoundStateComplete, Size: 1, Page: 2})
	require.Equal(t, []uint64{cRound}, roundIDs(complete))
	require.EqualValues(t, 3, complete.Total)

	// The summary and the account payload ignore skips.
	require.Equal(t, want(map[string]int64{"accounts": 4, "failed": 1, "complete": 3}), buckets(f.summary(sys, "")))
	latest := f.latestRounds(sys, a.ID, b.ID, c.ID, d.ID)
	require.Len(t, latest, 4)
	require.Equal(t, aFailed, latest[a.ID].RoundID)
	require.Equal(t, RoundStatePlanningFailed, latest[a.ID].State)
	require.Nil(t, latest[a.ID].Coverage)
	require.Equal(t, bCurrent, latest[b.ID].RoundID)
	require.Equal(t, cRound, latest[c.ID].RoundID)
	require.Equal(t, dComplete, latest[d.ID].RoundID)
	require.Equal(t, RoundStateComplete, latest[d.ID].State)
	require.InDelta(t, 1, *latest[d.ID].Coverage, 1e-9)
	require.False(t, latest[d.ID].StartedAt.IsZero())
}

func TestRoundSummaryCases(t *testing.T) {
	sys := scope.System()
	t.Run("zero readable accounts", func(t *testing.T) {
		f := newExpiryFixture(t)
		f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		other := scope.Grants{Read: []scope.ReadGrant{{AccountID: f.account.ID + 1000, Families: allFamilies}}}
		s := f.summary(other, "")
		require.Equal(t, want(nil), buckets(s))
		require.Equal(t, RoundProgress{}, s.Progress)
		require.Nil(t, s.NewestCompleteAt)
		require.Nil(t, s.OldestCompleteAt)
	})
	t.Run("no runs", func(t *testing.T) {
		f := newExpiryFixture(t)
		require.Equal(t, want(map[string]int64{"accounts": 1, "missing": 1}), buckets(f.summary(sys, "")))
	})
	t.Run("only skips", func(t *testing.T) {
		f := newExpiryFixture(t)
		f.skipHead()
		f.skipHead()
		require.Equal(t, want(map[string]int64{"accounts": 1, "missing": 1}), buckets(f.summary(sys, "")))
	})
	t.Run("scope edit after a complete round", func(t *testing.T) {
		f := newExpiryFixture(t)
		f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		require.NoError(t, f.gdb.Exec(`UPDATE cloud_accounts SET scope_revision = scope_revision + 1 WHERE id = ?`, f.account.ID).Error)
		s := f.summary(sys, "")
		require.Equal(t, want(map[string]int64{"accounts": 1, "prior_revision": 1}), buckets(s))
		require.Nil(t, s.NewestCompleteAt)
	})
	t.Run("mixed legacy and current", func(t *testing.T) {
		f := newExpiryFixture(t)
		f.legacyHead("failed", 43208)
		f.newAccount("mixed-b")
		f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		require.Equal(t, want(map[string]int64{"accounts": 2, "legacy": 1, "complete": 1}), buckets(f.summary(sys, "")))
	})
	t.Run("201 accounts, oldest failed", func(t *testing.T) {
		f := newExpiryFixture(t)
		first := f.account
		f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		f.failedHead(time.Now())
		key := dbtest.SeedCloudKey(t, f.gdb, "many-key")
		require.NoError(t, f.gdb.Exec(`INSERT INTO cloud_accounts (name, provider, cloudkey_id, enabled_regions)
SELECT 'many-' || g, 'aws', ?, ARRAY['us-east-1'] FROM generate_series(1, 200) g`, key.ID).Error)
		var ids []uint64
		require.NoError(t, f.gdb.Raw(`SELECT id FROM cloud_accounts WHERE id <> ? ORDER BY id`, first.ID).Scan(&ids).Error)
		require.Len(t, ids, 200)
		for _, id := range ids {
			require.Less(t, first.ID, id)
			f.account = &models.CloudAccount{ID: id, Provider: "aws", ScopeRevision: 1}
			f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		}
		require.Equal(t, want(map[string]int64{"accounts": 201, "failed": 1, "complete": 200}), buckets(f.summary(sys, "")))
	})
	t.Run("running", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast, elemUSWest)
		f.finishUnit(f.unit(head).ID, 3)
		f.newAccount("running-b")
		f.planning(15 * time.Minute)
		s := f.summary(sys, "")
		require.Equal(t, want(map[string]int64{"accounts": 2, "running": 2}), buckets(s))
		require.Equal(t, RoundProgress{Succeeded: 1, Planned: 2}, s.Progress)
	})
	t.Run("complete timestamps over complete accounts only", func(t *testing.T) {
		f := newExpiryFixture(t)
		c1 := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		f.newAccount("ts-b")
		c2 := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
		f.newAccount("ts-c")
		p := f.closedRound(CloseStoppedIdentity, []string{elemUSEast})
		t1 := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
		t2 := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
		t3 := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)
		for id, at := range map[uint64]time.Time{c1: t1, c2: t2, p: t3} {
			require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET closed_at = ? WHERE id = ?`, at, id).Error)
		}
		s := f.summary(sys, "")
		require.Equal(t, want(map[string]int64{"accounts": 3, "complete": 2, "partial": 1}), buckets(s))
		require.True(t, t2.Equal(*s.NewestCompleteAt), "%v", s.NewestCompleteAt)
		require.True(t, t1.Equal(*s.OldestCompleteAt), "%v", s.OldestCompleteAt)
	})
	t.Run("process stopped", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.openHead(elemUSEast, elemUSWest)
		child := f.unit(head)
		f.expire(head.ID)
		f.expire(child.ID)
		require.Equal(t, want(map[string]int64{"accounts": 1, "partial": 1}), buckets(f.summary(sys, "")))
		require.Equal(t, ReapResult{Runs: 1, Heads: 1}, f.reap())
		require.Equal(t, want(map[string]int64{"accounts": 1, "partial": 1}), buckets(f.summary(sys, "")))
	})
	t.Run("restart", func(t *testing.T) {
		ctx := context.Background()
		f := newExpiryFixture(t)
		h1 := f.openHead(elemUSEast)
		f.expire(h1.ID)
		h2 := f.openHead(elemUSEast)
		child := f.unit(h2)
		require.NoError(t, finishForTest(t, f.gdb, child.ID, FinishRequest{Status: "success", ItemsSeen: 1}))
		outcome, err := f.repo.CloseRound(ctx, h2.ID, StopNone)
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		require.Equal(t, want(map[string]int64{"accounts": 1, "complete": 1}), buckets(f.summary(sys, "")))
		require.Equal(t, h2.ID, f.latestRounds(sys, f.account.ID)[f.account.ID].RoundID)
		require.Equal(t, ReapResult{Heads: 1}, f.reap())
		s := f.summary(sys, "")
		require.Equal(t, want(map[string]int64{"accounts": 1, "complete": 1}), buckets(s))
		require.True(t, f.row(h2.ID).ClosedAt.Equal(*s.NewestCompleteAt))
	})
}

func TestRoundSummaryScope(t *testing.T) {
	f := newExpiryFixture(t)
	a := f.account
	f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	b := f.newAccount("scope-b")
	f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	f.account = a

	rec := &sqlRecorder{}
	rec.install(t, f.gdb)
	rec.take()
	s := f.summary(scope.Grants{}, "")
	require.Equal(t, want(nil), buckets(s))
	sqls := rec.take()
	require.Len(t, sqls, 1, "%v", sqls)
	require.Contains(t, sqls[0], "clock_timestamp()")
	require.NotContains(t, sqls[0], "assets_sync_runs")
	got, err := f.repo.LatestRoundsTx(context.Background(), f.gdb, scope.Grants{}, []uint64{a.ID})
	require.NoError(t, err)
	require.Empty(t, got)
	require.Empty(t, rec.take(), "LatestRoundsTx with zero grants runs no SQL")

	for name, g := range map[string]scope.Grants{
		"partial grant": {Read: []scope.ReadGrant{{AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}}},
		"action only":   {Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionOperate}}},
		"manage only":   {Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionManage}}},
	} {
		require.Equal(t, want(nil), buckets(f.summary(g, "")), name)
		require.Empty(t, f.latestRounds(g, a.ID), name)
	}
	onlyA := scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}}
	require.Equal(t, want(map[string]int64{"accounts": 1, "complete": 1}), buckets(f.summary(onlyA, "")))
	require.Equal(t, []uint64{a.ID}, keys(f.latestRounds(onlyA, a.ID, b.ID)))

	all := scope.Grants{Read: []scope.ReadGrant{{AllAccounts: true, Families: allFamilies}}}
	require.Equal(t, want(map[string]int64{"accounts": 2, "complete": 2}), buckets(f.summary(all, "aws")))
	require.Equal(t, want(nil), buckets(f.summary(all, "gcp")))
	_, err = f.roundsSvc().RoundSummary(scope.WithGrants(context.Background(), all), RoundSummaryQuery{Provider: "azure"})
	var ae *apperr.BizError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apperr.CodeValidation, ae.Code)

	require.NoError(t, f.gdb.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, b.ID).Error)
	require.Equal(t, want(map[string]int64{"accounts": 1, "complete": 1}), buckets(f.summary(all, "")))
	require.Empty(t, f.latestRounds(scope.System(), b.ID), "unit rows of a deleted account are never live scope")
}

func keys(m map[uint64]RoundBrief) []uint64 {
	out := []uint64{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// LatestRoundsTx disables JIT for its own statement only: inside a caller's
// transaction the setting is back to the default afterwards, and the caller's
// transaction stays usable.
func TestLatestRoundsTxScopesJITOff(t *testing.T) {
	f := newExpiryFixture(t)
	f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	var inside []string
	latestRoundsRead = func(tx *gorm.DB) {
		var v string
		require.NoError(t, tx.Raw(`SHOW jit`).Scan(&v).Error)
		inside = append(inside, v)
	}
	t.Cleanup(func() { latestRoundsRead = nil })
	// The caller's own value is restored, whether it is the default or a
	// value the caller set itself.
	for _, callerSetting := range []string{"", "on", "off"} {
		tx := f.gdb.Begin()
		require.NoError(t, tx.Error)
		if callerSetting != "" {
			require.NoError(t, tx.Exec(`SET LOCAL jit = `+callerSetting).Error)
		}
		var before, after string
		require.NoError(t, tx.Raw(`SHOW jit`).Scan(&before).Error)
		got, err := f.repo.LatestRoundsTx(context.Background(), tx, scope.System(), []uint64{f.account.ID})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.NoError(t, tx.Raw(`SHOW jit`).Scan(&after).Error)
		require.Equal(t, before, after, "caller setting %q", callerSetting)
		require.NoError(t, tx.Commit().Error)
	}
	// On the pool the read runs in a transaction of its own.
	got, err := f.repo.LatestRoundsTx(context.Background(), f.gdb, scope.System(), []uint64{f.account.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, []string{"off", "off", "off", "off"}, inside, "JIT is off inside every read")
}

// summaryTx derives the summary inside its own snapshot at the explicit asOf.
func (f *expiryFixture) summaryTx(g scope.Grants, asOf time.Time, provider string) *RoundSummary {
	f.t.Helper()
	var s *RoundSummary
	_, err := db.SnapshotTx(context.Background(), f.gdb, true, func(tx *gorm.DB, _ time.Time) error {
		var err error
		s, err = f.repo.RoundSummaryTx(context.Background(), tx, g, asOf, provider)
		return err
	})
	require.NoError(f.t, err)
	require.NotNil(f.t, s)
	require.True(f.t, asOf.Equal(s.AsOf), "the summary echoes the bound as_of")
	return s
}

func wholeGrant(ids ...uint64) scope.Grants {
	g := scope.Grants{}
	for _, id := range ids {
		g.Read = append(g.Read, scope.ReadGrant{PolicyID: id, AccountID: id, Families: allFamilies})
	}
	return g
}

// The bound as_of decides expiry exactly: expired is "expiry <= as_of".
func TestRoundSummaryTxExpiryBoundary(t *testing.T) {
	f := newExpiryFixture(t)
	a := f.account
	head := f.openHead(elemUSEast)
	f.unit(head) // one unfinished unit
	expiry := *f.row(head.ID).ExpiresAt
	b := f.newAccount("boundary-b")
	planning := f.planning(15 * time.Minute)
	planningExpiry := *f.row(planning.ID).ExpiresAt

	s := f.summaryTx(wholeGrant(a.ID), expiry.Add(-time.Microsecond), "")
	require.Equal(t, want(map[string]int64{"accounts": 1, "running": 1}), buckets(s))
	require.Equal(t, RoundProgress{Succeeded: 0, Planned: 1}, s.Progress)
	s = f.summaryTx(wholeGrant(a.ID), expiry, "")
	require.Equal(t, want(map[string]int64{"accounts": 1, "partial": 1}), buckets(s))
	s = f.summaryTx(wholeGrant(b.ID), planningExpiry, "")
	require.Equal(t, want(map[string]int64{"accounts": 1, "failed": 1}), buckets(s), "an interrupted planning head at its expiry")
}

func TestRoundSummaryTxScopes(t *testing.T) {
	f := newExpiryFixture(t)
	a := f.account
	f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	b := f.newAccount("scopes-b")
	f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	l := f.newAccount("scopes-l")
	require.NoError(t, f.gdb.Exec(`UPDATE cloud_accounts SET provider = 'aliyun', enabled_regions = ARRAY['cn-hangzhou'] WHERE id = ?`, l.ID).Error)
	f.account = a
	asOf := time.Now().UTC().Truncate(time.Microsecond)

	require.Equal(t, want(map[string]int64{"accounts": 3, "complete": 2, "missing": 1}), buckets(f.summaryTx(scope.System(), asOf, "")))
	require.Equal(t, want(map[string]int64{"accounts": 2, "complete": 2}), buckets(f.summaryTx(wholeGrant(a.ID, b.ID), asOf, "")))
	require.Equal(t, want(map[string]int64{"accounts": 1, "missing": 1}), buckets(f.summaryTx(scope.System(), asOf, "aliyun")))

	// Split grants cover A, yet no single grant reads it whole: no SQL.
	split := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		{PolicyID: 2, AccountID: a.ID, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyDatabase}},
	}}
	rec := &sqlRecorder{}
	rec.install(t, f.gdb)
	var s *RoundSummary
	var inside []string
	_, err := db.SnapshotTx(context.Background(), f.gdb, true, func(tx *gorm.DB, _ time.Time) error {
		rec.take()
		var err error
		s, err = f.repo.RoundSummaryTx(context.Background(), tx, split, asOf, "")
		inside = rec.take()
		return err
	})
	require.NoError(t, err)
	require.Equal(t, &RoundSummary{AsOf: asOf}, s)
	require.Empty(t, inside, "zero whole accounts run no statement")
}
