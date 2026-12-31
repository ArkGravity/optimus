//go:build dbtest

package history_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// recentFixture is a history world plus rows around a fixed instant T.
type recentFixture struct {
	w *historyworld.World
	// T is the bound as_of every read passes: the database clock read
	// before seeding, truncated to µs.
	T time.Time
	// Inside are the inclusive endpoint rows on A (T − 24h, T); Outside the
	// rows just beyond them (T − 24h − 1µs, T + 1µs).
	Inside, Outside []uint64
}

// add inserts one change row on the asset and records it in w.Changes.
func (r *recentFixture) add(t *testing.T, a historyworld.Asset, kind string, at time.Time) uint64 {
	t.Helper()
	c := models.AssetsChange{CloudAccountID: a.AccountID, Provider: a.Provider, Family: a.Family, AssetRowID: a.ID, NativeID: a.Name,
		Region: a.Region, Kind: kind, ProjectionVersion: 1, ObservedAt: at, ScopeRevision: 1}
	switch kind {
	case "scope_removed":
		c.Evidence, c.Source = "local_scope", "scope_change"
	case "account_deleted":
		c.Evidence, c.Source = "local_scope", "account_delete"
	default:
		run, round, trigger := uint64(9000), uint64(9001), "cron"
		c.Evidence, c.Source, c.RunID, c.RoundID, c.Trigger = "sweep", "sync", &run, &round, &trigger
	}
	switch kind {
	case "missing_sweep", "scope_removed", "account_deleted":
		c.AssetDeletedAt = &c.ObservedAt
	case "updated":
		c.ChangedFields = models.StringArray{"status"}
		c.Before, c.After = datatypes.JSON(`{"status":"before"}`), datatypes.JSON(`{"status":"after"}`)
	}
	c = r.w.InsertChange(t, c)
	r.w.Changes[c.ID] = c
	return c.ID
}

func newRecentFixture(t *testing.T) *recentFixture {
	t.Helper()
	w := historyworld.Build(t)
	var now time.Time
	require.NoError(t, w.DB.Raw(`SELECT clock_timestamp()`).Scan(&now).Error)
	r := &recentFixture{w: w, T: now.UTC().Truncate(time.Microsecond)}
	T, h := r.T, time.Hour
	asset := func(acc *models.CloudAccount, name string) historyworld.Asset { return w.Asset(t, acc.ID, name) }

	// 14 rows strictly inside (T − 24h, T) on A, L and G, every offered kind.
	r.add(t, asset(w.A, "web-a-instance-1"), "updated", T.Add(-30*time.Minute))
	// Three rows share one observed_at across accounts.
	r.add(t, asset(w.A, "db-a-instance-2"), "first_seen", T.Add(-h))
	r.add(t, asset(w.L, "web-l-instance-1"), "updated", T.Add(-h))
	r.add(t, asset(w.G, "web-g-instance-1"), "reappeared", T.Add(-h))
	r.add(t, asset(w.A, "web-a-firewall-gone"), "scope_removed", T.Add(-2*h))
	r.add(t, asset(w.A, "web-a-subnet-gone"), "missing_sweep", T.Add(-3*h))
	r.add(t, asset(w.A, "web-a-vpc-1"), "reappeared", T.Add(-4*h))
	r.add(t, asset(w.L, "web-l-vpc-gone"), "missing_sweep", T.Add(-5*h))
	r.add(t, asset(w.L, "db-l-database-1"), "first_seen", T.Add(-6*h))
	r.add(t, asset(w.L, "web-l-firewall-1"), "updated", T.Add(-7*h))
	r.add(t, asset(w.G, "web-g-subnet-1"), "first_seen", T.Add(-8*h))
	r.add(t, asset(w.G, "web-g-firewall-gone"), "scope_removed", T.Add(-9*h))
	r.add(t, asset(w.G, "db-g-database-2"), "updated", T.Add(-10*h))
	r.add(t, asset(w.A, "web-a-database-1"), "updated", T.Add(-23*h))

	// The endpoints on A. Each boundary row has a kind of its own in the
	// histogram delta: inside rows add missing_sweep and reappeared, an
	// outside row would add first_seen or scope_removed.
	r.Inside = []uint64{
		r.add(t, asset(w.A, "web-a-instance-gone"), "missing_sweep", T.Add(-24*h)),
		r.add(t, asset(w.A, "db-a-vpc-1"), "reappeared", T),
	}
	r.Outside = []uint64{
		r.add(t, asset(w.A, "db-a-database-2"), "first_seen", T.Add(-24*h-time.Microsecond)),
		r.add(t, asset(w.A, "web-a-firewall-gone"), "scope_removed", T.Add(time.Microsecond)),
	}
	// A hidden row of the deleted account inside the window.
	r.add(t, w.Asset(t, w.C.ID, "web-c-instance-1"), "account_deleted", T.Add(-2*h))
	return r
}

// recent runs RecentTx at the fixture's T inside a later read transaction.
func (r *recentFixture) recent(t *testing.T, gdb *gorm.DB, g scope.Grants, provider string) history.RecentChanges {
	t.Helper()
	repo := history.NewRepo(gdb)
	var got history.RecentChanges
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, at time.Time) error {
		require.False(t, at.Before(r.T), "the transaction starts after T")
		var err error
		got, err = repo.RecentTx(context.Background(), tx, g, history.CallerCodes{}, r.T, provider)
		return err
	}))
	require.NotNil(t, got.Items)
	return got
}

// oracle is the full readable list in the 24-hour window ending at T.
func (r *recentFixture) oracle(t *testing.T, g scope.Grants, provider string) []uint64 {
	t.Helper()
	since, until := r.T.Add(-history.RecentWindow), r.T
	f := history.ListFilter{SinceRaw: &since, UntilRaw: &until, Provider: provider, Direction: history.DirectionOlder, Size: history.RecentSize}
	return historyworld.Oracle(t, r.w, g, f, r.T)
}

// tally counts ids per offered kind, zeros included.
func (r *recentFixture) tally(t *testing.T, ids []uint64) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, k := range history.OfferedKinds {
		out[k] = 0
	}
	for _, id := range ids {
		c, ok := r.w.Changes[id]
		require.True(t, ok, "change %d is recorded", id)
		_, offered := out[c.Kind]
		require.True(t, offered, "kind %q is offered", c.Kind)
		out[c.Kind]++
	}
	return out
}

func recentIDs(items []history.ChangeItem) []uint64 {
	out := make([]uint64, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

func TestRecentMatchesOracle(t *testing.T) {
	r := newRecentFixture(t)
	require.Equal(t, []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed"}, history.OfferedKinds)
	for _, c := range r.w.Matrix() {
		t.Run(c.Name, func(t *testing.T) {
			// RecentTx has no family filter: c.Family is ignored.
			all := r.oracle(t, c.Grants, "")
			got := r.recent(t, r.w.DB, c.Grants, "")
			require.Equal(t, all[:min(history.RecentSize, len(all))], recentIDs(got.Items))
			require.Equal(t, r.tally(t, all), got.ByKind)
			require.Len(t, got.ByKind, 5)
			if c.Name == "system" {
				require.Greater(t, len(all), history.RecentSize, "System() reads more than one page")
			}
		})
	}

	t.Run("tie order", func(t *testing.T) {
		got := r.recent(t, r.w.DB, scope.System(), "")
		tie := r.T.Add(-time.Hour)
		var tied []uint64
		for _, it := range got.Items {
			if time.Time(it.ObservedAt).Equal(tie) {
				tied = append(tied, it.ID)
			}
		}
		require.Len(t, tied, 3, "the three tied rows are inside the top ten")
		require.Greater(t, tied[0], tied[1])
		require.Greater(t, tied[1], tied[2], "ties are ordered by id descending")
	})

	t.Run("inclusive endpoints by histogram delta", func(t *testing.T) {
		var whole scope.Grants
		for _, c := range r.w.Matrix() {
			if c.Name == "whole account" {
				whole = c.Grants
			}
		}
		require.NotEmpty(t, whole.Read)
		with := r.recent(t, r.w.DB, whole, "")
		require.Equal(t, r.Inside[1], with.Items[0].ID, "the row at exactly T is the newest item")
		require.NotContains(t, recentIDs(with.Items), r.Outside[1])

		// The second fixture: the same world and T without the four
		// boundary rows.
		boundary := append(append([]uint64{}, r.Inside...), r.Outside...)
		require.NoError(t, r.w.DB.Exec("DELETE FROM assets_changes WHERE id IN ?", boundary).Error)
		for _, id := range boundary {
			delete(r.w.Changes, id)
		}
		without := r.recent(t, r.w.DB, whole, "")
		delta := map[string]int64{}
		for _, k := range history.OfferedKinds {
			delta[k] = with.ByKind[k] - without.ByKind[k]
		}
		require.Equal(t, map[string]int64{"first_seen": 0, "updated": 0, "missing_sweep": 1, "reappeared": 1, "scope_removed": 0}, delta,
			"both inclusive endpoints count, neither outside row does")
		all := r.oracle(t, whole, "")
		require.Equal(t, all[:min(history.RecentSize, len(all))], recentIDs(without.Items))
	})
}

func TestRecentProviderNarrows(t *testing.T) {
	r := newRecentFixture(t)
	got := r.recent(t, r.w.DB, scope.System(), "aliyun")
	require.NotEmpty(t, got.Items)
	for _, it := range got.Items {
		require.Equal(t, "aliyun", it.Provider)
	}
	all := r.oracle(t, scope.System(), "aliyun")
	for _, id := range all {
		require.Equal(t, "aliyun", r.w.Changes[id].Provider)
	}
	require.Equal(t, all[:min(history.RecentSize, len(all))], recentIDs(got.Items))
	require.Equal(t, r.tally(t, all), got.ByKind)
	require.Positive(t, got.ByKind["updated"])
}

func TestRecentZeroGrantsNoStatement(t *testing.T) {
	r := newRecentFixture(t)
	session, logs := captured(r.w.DB)
	repo := history.NewRepo(session)
	var got history.RecentChanges
	var inside []string
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, _ time.Time) error {
		logs.take()
		var err error
		got, err = repo.RecentTx(context.Background(), tx, scope.Grants{}, history.CallerCodes{}, r.T, "")
		inside = logs.take()
		return err
	}))
	require.Empty(t, naming(inside, "assets_changes", "cloud_accounts"), "zero grants run no data statement")
	require.Equal(t, map[string]int64{"first_seen": 0, "updated": 0, "missing_sweep": 0, "reappeared": 0, "scope_removed": 0}, got.ByKind)
	require.NotNil(t, got.Items)
	require.Empty(t, got.Items)
	require.Equal(t, 24, got.WindowHours)

	// Positive control: the same capture sees both reads for System().
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, _ time.Time) error {
		logs.take()
		_, err := repo.RecentTx(context.Background(), tx, scope.System(), history.CallerCodes{}, r.T, "")
		inside = logs.take()
		return err
	}))
	require.Len(t, naming(inside, "assets_changes"), 2, "the page and the histogram")
}

func TestRecentWindowEcho(t *testing.T) {
	r := newRecentFixture(t)
	got := r.recent(t, r.w.DB, scope.System(), "")
	require.Equal(t, 24, got.WindowHours)
	require.True(t, r.T.Equal(time.Time(got.Window.Until)), "until is T")
	require.True(t, r.T.Add(-24*time.Hour).Equal(time.Time(got.Window.Since)), "since is T − 24h")
}
