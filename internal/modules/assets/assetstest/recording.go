//go:build dbtest

package assetstest

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Change kinds, evidence and source as stored by the sync recorder. They
// mirror the changes package constants; assetstest does not import changes
// so that the changes tests can use it.
const (
	kindMissingSweep = "missing_sweep"
	evidenceSweep    = "sweep"
	sourceSync       = "sync"
	projectionV1     = 1
)

// WantChange is one expected change row of a unit run. Before and After are
// the expected projection JSON ("" means NULL), ChangedFields the expected
// sorted field names (nil means none) and Previous the expected
// previous_observed_at (nil means NULL).
type WantChange struct {
	Kind, Table, NativeID string
	Before, After         string
	ChangedFields         []string
	Previous              *time.Time
}

// LatestRound returns the unit runs of the account's newest round, keyed by
// resource type, and fails unless every one succeeded.
func LatestRound(t *testing.T, db *gorm.DB, accountID uint64) map[string]models.AssetsSyncRun {
	t.Helper()
	out := LatestRoundAnyStatus(t, db, accountID)
	for _, run := range out {
		require.Equal(t, "success", run.Status, "%s run %d", run.ResourceType, run.ID)
	}
	return out
}

// LatestRoundAnyStatus returns the unit runs of the account's newest round,
// keyed by resource type, whatever their status, so a failed round can be
// read.
func LatestRoundAnyStatus(t *testing.T, db *gorm.DB, accountID uint64) map[string]models.AssetsSyncRun {
	t.Helper()
	var head models.AssetsSyncRun
	require.NoError(t, db.Where("cloud_account_id = ? AND parent_run_id IS NULL", accountID).Order("id DESC").First(&head).Error)
	var children []models.AssetsSyncRun
	require.NoError(t, db.Where("parent_run_id = ?", head.ID).Order("id").Find(&children).Error)
	out := map[string]models.AssetsSyncRun{}
	for _, run := range children {
		out[run.ResourceType] = run
	}
	require.Len(t, out, len(children), "one unit per resource type")
	return out
}

// TableText returns every row of table as text, ordered by id, so a failed
// unit can be shown to leave the table byte-identical.
func TableText(t *testing.T, db *gorm.DB, table string) []string {
	t.Helper()
	var out []string
	require.NoError(t, db.Raw(`SELECT t::text FROM `+table+` t ORDER BY id`).Scan(&out).Error)
	return out
}

// RequireRunChanges asserts that run recorded exactly wants, each carrying
// the run's context and pointing at its asset row, and that the run's counts
// reconcile with its rows: missing_sweep rows equal items_softdeleted and
// items_seen equals the unit's live rows after the publish.
func RequireRunChanges(t *testing.T, db *gorm.DB, run models.AssetsSyncRun, wants ...WantChange) {
	t.Helper()
	spec := unitspec.Unit{Provider: run.Provider, ResourceType: run.ResourceType, LocationType: run.LocationType, Location: run.Location, Region: run.Region}
	if run.LocationType == "zone" {
		spec.Zone = run.Location
	}
	tables := unitspec.Descriptors(run.Provider, run.ResourceType)
	require.NotEmpty(t, tables, "unit %s/%s", run.Provider, run.ResourceType)
	byFamily := map[string]unitspec.Descriptor{}
	var live int64
	for _, d := range tables {
		byFamily[d.Family] = d
		pred, args, err := unitspec.LocationPredicate(d, run.CloudAccountID, spec)
		require.NoError(t, err)
		var n int64
		require.NoError(t, db.Table(d.Table).Where(pred+" AND deleted_at IS NULL", args...).Count(&n).Error)
		live += n
	}
	require.EqualValues(t, live, run.ItemsSeen, "items_seen of run %d equals the unit's live rows", run.ID)

	var rows []models.AssetsChange
	require.NoError(t, db.Where("run_id = ?", run.ID).Order("id").Find(&rows).Error)
	key := func(kind, table, nativeID string) string { return kind + " " + table + " " + nativeID }
	got := map[string]models.AssetsChange{}
	gotKeys := make([]string, 0, len(rows))
	missing := 0
	for _, r := range rows {
		d, ok := byFamily[r.Family]
		require.True(t, ok, "family %s outside unit %s", r.Family, run.ResourceType)
		k := key(r.Kind, d.Table, r.NativeID)
		gotKeys = append(gotKeys, k)
		got[k] = r
		if r.Kind == kindMissingSweep {
			missing++
		}
	}
	wantKeys := make([]string, 0, len(wants))
	for _, w := range wants {
		wantKeys = append(wantKeys, key(w.Kind, w.Table, w.NativeID))
	}
	slices.Sort(gotKeys)
	slices.Sort(wantKeys)
	require.Equal(t, wantKeys, gotKeys, "change rows of %s run %d", run.ResourceType, run.ID)
	require.EqualValues(t, missing, run.ItemsSoftDeleted, "missing_sweep rows of run %d equal items_softdeleted", run.ID)

	for _, w := range wants {
		r := got[key(w.Kind, w.Table, w.NativeID)]
		msg := fmt.Sprintf("%s %s %s", w.Kind, w.Table, w.NativeID)
		require.Equal(t, run.CloudAccountID, r.CloudAccountID, msg)
		require.Equal(t, run.Provider, r.Provider, msg)
		require.Equal(t, sourceSync, r.Source, msg)
		require.Equal(t, evidenceSweep, r.Evidence, msg)
		require.EqualValues(t, projectionV1, r.ProjectionVersion, msg)
		require.Equal(t, run.ScopeRevision, r.ScopeRevision, msg)
		require.NotNil(t, r.RunID, msg)
		require.Equal(t, run.ID, *r.RunID, "run_id is the unit run: %s", msg)
		require.NotNil(t, r.RoundID, msg)
		require.NotNil(t, run.ParentRunID, msg)
		require.Equal(t, *run.ParentRunID, *r.RoundID, "round_id is the round head: %s", msg)
		require.NotNil(t, r.Trigger, msg)
		require.Equal(t, run.Trigger, *r.Trigger, msg)
		require.Equal(t, run.TriggeredByUserID, r.TriggeredByUserID, msg)
		require.True(t, run.StartedAt.Equal(r.ObservedAt), "observed_at is the sweep time: %s", msg)

		_, d, ok := unitspec.DescriptorByTable(w.Table)
		require.True(t, ok, msg)
		var asset []struct {
			ID        uint64
			Region    string
			DeletedAt *time.Time
		}
		require.NoError(t, db.Raw("SELECT id, region, deleted_at FROM "+w.Table+" WHERE cloud_account_id = ? AND "+d.NativeIDColumn+" = ?", run.CloudAccountID, w.NativeID).Scan(&asset).Error)
		require.Len(t, asset, 1, msg)
		require.Equal(t, asset[0].ID, r.AssetRowID, "asset_row_id: %s", msg)
		require.Equal(t, asset[0].Region, r.Region, "region: %s", msg)
		if w.Kind == kindMissingSweep {
			require.NotNil(t, asset[0].DeletedAt, msg)
			require.NotNil(t, r.AssetDeletedAt, msg)
			require.True(t, asset[0].DeletedAt.Equal(*r.AssetDeletedAt), "asset_deleted_at: %s", msg)
		} else {
			require.Nil(t, asset[0].DeletedAt, "asset row is live: %s", msg)
			require.Nil(t, r.AssetDeletedAt, msg)
		}

		requireJSONOrNull(t, w.Before, string(r.Before), "before: "+msg)
		requireJSONOrNull(t, w.After, string(r.After), "after: "+msg)
		if w.ChangedFields == nil {
			require.Empty(t, r.ChangedFields, msg)
		} else {
			require.Equal(t, w.ChangedFields, []string(r.ChangedFields), msg)
		}
		if w.Previous == nil {
			require.Nil(t, r.PreviousObservedAt, "previous_observed_at: %s", msg)
		} else {
			require.NotNil(t, r.PreviousObservedAt, "previous_observed_at: %s", msg)
			require.True(t, w.Previous.Equal(*r.PreviousObservedAt), "previous_observed_at want %s got %s: %s", w.Previous, r.PreviousObservedAt, msg)
		}
	}
}

func requireJSONOrNull(t *testing.T, want, got, msg string) {
	t.Helper()
	if want == "" {
		require.Empty(t, got, msg)
		return
	}
	require.JSONEq(t, want, got, msg)
}
