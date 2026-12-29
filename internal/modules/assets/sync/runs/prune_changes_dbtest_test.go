//go:build dbtest

package runs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// changeRowsText is every change row as text, ordered by id.
func (f *expiryFixture) changeRowsText() string {
	f.t.Helper()
	var s string
	require.NoError(f.t, f.gdb.Raw(`SELECT COALESCE(string_agg(c::text, E'\n' ORDER BY id), '') FROM assets_changes c`).Scan(&s).Error)
	return s
}

// Acceptance "Run prune … change rows untouched": run_id and round_id carry
// no foreign key, so pruning a round leaves the change rows that name it.
func TestRunPruneLeavesChangeRows(t *testing.T) {
	f := newExpiryFixture(t)
	oldHead := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	var oldChild uint64
	require.NoError(t, f.gdb.Raw(`SELECT id FROM assets_sync_runs WHERE parent_run_id = ?`, oldHead).Scan(&oldChild).Error)
	require.NotZero(t, oldChild)
	f.startedDaysAgo(oldHead, 100)
	f.startedDaysAgo(oldChild, 100)
	// A newer non-skipped head, so the latest-head exception does not keep
	// the old round.
	newer := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)

	require.NoError(t, f.gdb.Exec(`INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, kind, evidence,
  projection_version, observed_at, recorded_at, source, scope_revision, run_id, round_id)
SELECT ?, 'aws', 'instance', g, 'i-' || g, 'first_seen', 'sweep', 1,
  clock_timestamp() - interval '100 days', clock_timestamp() - interval '100 days', 'sync', 1, ?, ?
FROM generate_series(1, 3) g`, f.account.ID, oldChild, oldHead).Error)
	before := f.changeRowsText()
	require.NotEmpty(t, before)

	deleted, err := f.repo.Prune(context.Background(), 90)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.False(t, f.exists(oldHead), "old head pruned")
	require.False(t, f.exists(oldChild), "old child pruned")
	require.True(t, f.exists(newer), "newer head kept")
	require.Equal(t, before, f.changeRowsText(), "change rows untouched")
}
