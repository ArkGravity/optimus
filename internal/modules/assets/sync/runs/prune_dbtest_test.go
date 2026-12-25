//go:build dbtest

package runs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// roundRow inserts a round-provenance row; the caller sets its times.
func (f *expiryFixture) roundRow(row models.AssetsSyncRun) uint64 {
	f.t.Helper()
	version := int16(1)
	row.CloudAccountID, row.Provider, row.ScopeRevision, row.Trigger, row.RoundVersion = f.account.ID, f.account.Provider, f.account.ScopeRevision, "cron", &version
	if row.StartedAt.IsZero() {
		row.StartedAt = time.Now()
	}
	require.NoError(f.t, f.gdb.Create(&row).Error)
	return row.ID
}

// closedHead inserts a successful head closed 'completed'.
func (f *expiryFixture) closedHead() uint64 {
	f.t.Helper()
	planned := models.StringArray{elemUSEast}
	reason := CloseCompleted
	now := time.Now()
	return f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		PlannedUnits: &planned, FinishedAt: &now, ClosedAt: &now, CloseReason: &reason})
}

func (f *expiryFixture) childRow(head uint64, status string) uint64 {
	f.t.Helper()
	return f.childIn(head, status, "us-east-1")
}

func (f *expiryFixture) childIn(head uint64, status, region string) uint64 {
	f.t.Helper()
	attempt := int64(1)
	return f.roundRow(models.AssetsSyncRun{LocationType: "region", Location: region, Region: region, ResourceType: "instance", Status: status,
		ParentRunID: &head, Attempt: &attempt})
}

// startedDaysAgo sets started_at relative to the DB clock.
func (f *expiryFixture) startedDaysAgo(id uint64, days float64) {
	f.t.Helper()
	require.NoError(f.t, f.gdb.Exec(`UPDATE assets_sync_runs SET started_at = clock_timestamp() - make_interval(secs => ?) WHERE id = ?`, days*86400, id).Error)
}

func (f *expiryFixture) exists(id uint64) bool {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.gdb.Model(&models.AssetsSyncRun{}).Where("id = ?", id).Count(&n).Error)
	return n == 1
}

func TestPruneRounds(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)

	closedOld := f.closedHead()
	closedOldChild := f.childRow(closedOld, "success")
	f.startedDaysAgo(closedOld, 100)
	f.startedDaysAgo(closedOldChild, 99)

	openOld := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success", PlannedUnits: &models.StringArray{elemUSEast}})
	f.startedDaysAgo(openOld, 100)

	straddling := f.closedHead()
	straddlingOldChild := f.childRow(straddling, "failed")
	straddlingNewChild := f.childIn(straddling, "success", "us-west-2")
	f.startedDaysAgo(straddling, 100)
	f.startedDaysAgo(straddlingOldChild, 100)
	f.startedDaysAgo(straddlingNewChild, 10)

	reversed := f.closedHead()
	reversedChild := f.childRow(reversed, "success")
	f.startedDaysAgo(reversed, 10)
	f.startedDaysAgo(reversedChild, 100)

	runningChildRound := f.closedHead()
	runningChild := f.childRow(runningChildRound, "running")
	f.startedDaysAgo(runningChildRound, 100)
	f.startedDaysAgo(runningChild, 100)

	// A round head that is terminal but unclosed is never a legacy row.
	unclosedV1 := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "failed", ErrorCode: 43208})
	f.startedDaysAgo(unclosedV1, 100)

	boundaryKept := f.closedHead()
	f.startedDaysAgo(boundaryKept, 89.9)
	boundaryGone := f.closedHead()
	f.startedDaysAgo(boundaryGone, 90.1)
	// The account's latest non-skipped head is never pruned (see
	// TestPruneKeepsLatestHead); a recent one makes boundaryGone prunable.
	latest := f.closedHead()

	legacyOld := f.legacyRun("success", 100*24*time.Hour)
	legacyOldHead := f.legacyRun("failed", 100*24*time.Hour)
	legacyRunning := f.legacyRun("running", 100*24*time.Hour)
	legacyRecent := f.legacyRun("success", 10*24*time.Hour)

	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, accepted_attempt, accepted_sweep_at, accepted_run_id)
VALUES (?, 'instance', 'region', 'us-east-1', 'us-east-1', 1, clock_timestamp() - interval '100 days', ?)`, f.account.ID, closedOldChild).Error)
	var fenceText string
	require.NoError(t, f.gdb.Raw(`SELECT u::text FROM assets_sync_units u`).Scan(&fenceText).Error)

	deleted, err := f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.EqualValues(t, 4, deleted, "two closed roots and two legacy rows")

	for _, id := range []uint64{closedOld, closedOldChild, boundaryGone, legacyOld, legacyOldHead} {
		require.False(t, f.exists(id), "pruned %d", id)
	}
	for _, id := range []uint64{openOld, straddling, straddlingOldChild, straddlingNewChild, reversed, reversedChild,
		runningChildRound, runningChild, unclosedV1, boundaryKept, latest, legacyRunning, legacyRecent} {
		require.True(t, f.exists(id), "kept %d", id)
	}
	var fenceAfter string
	require.NoError(t, f.gdb.Raw(`SELECT u::text FROM assets_sync_units u`).Scan(&fenceAfter).Error)
	require.Equal(t, fenceText, fenceAfter, "unit fences are never pruned")

	again, err := f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.Zero(t, again)
	zero, err := f.repo.Prune(ctx, 0)
	require.NoError(t, err)
	require.Zero(t, zero)
}

func TestPruneBatches(t *testing.T) {
	f := newExpiryFixture(t)
	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, closed_at, close_reason, round_version)
SELECT ?, ?, 'global', 'global', ?, '', 'planning', 'skipped', 'cron', t, t, t, 'skipped', 1
FROM generate_series(1, 1001), LATERAL (SELECT clock_timestamp() - interval '100 days' AS t) now`,
		f.account.ID, f.account.Provider, f.account.ScopeRevision).Error)
	var batches []int64
	pruneBatchDeleted = func(branch string, n int64) {
		if branch == "rounds" {
			batches = append(batches, n)
		}
	}
	t.Cleanup(func() { pruneBatchDeleted = nil })
	deleted, err := f.repo.Prune(context.Background(), 90)
	require.NoError(t, err)
	require.EqualValues(t, 1001, deleted)
	require.Equal(t, []int64{500, 500, 1}, batches)
}

// Prune never deletes an account's latest non-skipped head by admission
// order, so retention cannot promote older evidence (Codex I2): A completes
// after B, admitted later, failed planning; A straddles the cutoff and B is
// wholly before it.
func TestPruneKeepsLatestHead(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	sys := scope.System()
	const day = 1.0
	minute := day / 1440

	a := f.account
	headA := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	var childA uint64
	require.NoError(t, f.gdb.Raw(`SELECT id FROM assets_sync_runs WHERE parent_run_id = ?`, headA).Scan(&childA).Error)
	now := time.Now()
	reason := ClosePlanningFailed
	headB := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "failed",
		ErrorCode: 43208, FinishedAt: &now, ClosedAt: &now, CloseReason: &reason})
	require.Greater(t, headB, headA)
	f.startedDaysAgo(headA, 90+4*minute)
	f.startedDaysAgo(headB, 90+2*minute)
	f.startedDaysAgo(childA, 90-1*minute)

	// A legacy-only account: its newest legacy head is its latest head.
	legacyAccount := f.newAccount("prune-legacy")
	legacyOlder := f.legacyHead("success", 0)
	legacyLatest := f.legacyHead("failed", 43208)
	f.startedDaysAgo(legacyOlder, 100)
	f.startedDaysAgo(legacyLatest, 100)
	f.account = a

	check := func(pass string) {
		t.Helper()
		require.Equal(t, want(map[string]int64{"accounts": 2, "failed": 1, "legacy": 1}), buckets(f.summary(sys, "")), pass)
		latest := f.latestRounds(sys, a.ID, legacyAccount.ID)
		require.Equal(t, headB, latest[a.ID].RoundID, pass)
		require.Equal(t, RoundStatePlanningFailed, latest[a.ID].State, pass)
		require.Equal(t, legacyLatest, latest[legacyAccount.ID].RoundID, pass)
	}
	check("before prune")

	_, err := f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.True(t, f.exists(headB), "latest head kept")
	require.True(t, f.exists(headA), "straddling round kept")
	require.True(t, f.exists(legacyLatest), "latest legacy head kept")
	require.False(t, f.exists(legacyOlder), "older legacy head pruned")
	check("first pass")

	// Both rounds leave retention: A goes, B stays as the latest outcome.
	f.startedDaysAgo(childA, 91)
	deleted, err := f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.False(t, f.exists(headA))
	require.False(t, f.exists(childA))
	require.True(t, f.exists(headB))
	check("second pass")

	// A newer non-skipped head releases B; a newer skip does not.
	f.skipHead()
	f.startedDaysAgo(headB, 100)
	deleted, err = f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.Zero(t, deleted, "a skip never supersedes the latest outcome")
	newer := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	deleted, err = f.repo.Prune(ctx, 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.False(t, f.exists(headB))
	require.Equal(t, newer, f.latestRounds(sys, a.ID)[a.ID].RoundID)
}

// The cascade locks a pruned root's children; lock_timeout bounds the wait
// on a child someone else holds, and the batch rolls back.
func TestPruneLockTimeout(t *testing.T) {
	f := newExpiryFixture(t)
	root := f.closedHead()
	child := f.childRow(root, "success")
	f.startedDaysAgo(root, 100)
	f.startedDaysAgo(child, 100)
	f.closedHead() // the account's latest head
	release := holdRowLock(t, f.gdb, child)
	started := time.Now()
	_, err := f.repo.Prune(context.Background(), 90)
	require.Error(t, err)
	require.Less(t, time.Since(started), 10*time.Second)
	release()
	require.True(t, f.exists(root))
	deleted, err := f.repo.Prune(context.Background(), 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
}
