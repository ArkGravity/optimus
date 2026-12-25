//go:build dbtest

package runs

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestRepoInsertFinishAndPrune(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "runs-key")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "runs-account", "us-east-1")
	repo := NewRepo(gdb)

	head, err := repo.InsertPlanning(context.Background(), PlanningRequest{
		CloudAccountID: account.ID,
		Provider:       "aws",
		ScopeRevision:  1,
		Trigger:        "test",
		Timeout:        15 * time.Minute,
	})
	require.NoError(t, err)
	id := head.ID
	require.NotZero(t, id)

	require.NoError(t, finishForTest(t, gdb, id, FinishRequest{
		Status:           "success",
		ItemsSeen:        2,
		ItemsSoftDeleted: 1,
	}))
	var row models.AssetsSyncRun
	require.NoError(t, gdb.First(&row, id).Error)
	require.NotNil(t, row.FinishedAt)
	require.Equal(t, "success", row.Status)
	require.Equal(t, "aws", row.Provider)
	require.Equal(t, "global", row.LocationType)
	require.Equal(t, "global", row.Location)
	require.EqualValues(t, 1, row.ScopeRevision)
	require.EqualValues(t, 2, row.ItemsSeen)
	require.EqualValues(t, 1, row.ItemsSoftDeleted)
	require.Error(t, finishForTest(t, gdb, id, FinishRequest{Status: "failed"}))
	require.Error(t, finishForTest(t, gdb, id+999, FinishRequest{Status: "failed"}))

	// Only closed rounds are pruned, by DB time.
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET started_at = clock_timestamp() - interval '31 days' WHERE id = ?`, id).Error)
	pruned, err := repo.Prune(context.Background(), 30)
	require.NoError(t, err)
	require.Zero(t, pruned, "an open round is never pruned")
	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET closed_at = clock_timestamp(), close_reason = 'completed' WHERE id = ?`, id).Error)
	pruned, err = repo.Prune(context.Background(), 30)
	require.NoError(t, err)
	require.Zero(t, pruned, "the account's latest head is never pruned")
	_, err = repo.InsertPlanning(context.Background(), PlanningRequest{CloudAccountID: account.ID, Provider: "aws", ScopeRevision: 1, Trigger: "test", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	pruned, err = repo.Prune(context.Background(), 30)
	require.NoError(t, err)
	require.EqualValues(t, 1, pruned)
}

func TestRepoScopeDefaultsUseAuthoritativeDeletedAccountAndFilters(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "scope-default-key")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-default-account", "us-east-1")
	require.NoError(t, gdb.Model(account).Updates(map[string]any{"provider": "aliyun", "scope_revision": 7}).Error)
	repo := NewRepo(gdb)
	head, err := repo.InsertPlanning(context.Background(), PlanningRequest{CloudAccountID: account.ID, Provider: "aliyun", ScopeRevision: 7, Trigger: "test", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	require.NoError(t, finishForTest(t, gdb, head.ID, FinishRequest{Status: "skipped"}))
	page, err := repo.List(context.Background(), scope.System(), ListFilter{Provider: "aliyun", LocationType: "global", Location: "global", Page: 1, Size: 20})
	require.NoError(t, err)
	items, total := page.Items, page.Total
	require.EqualValues(t, 1, total)
	require.Len(t, items, 1)
	require.Equal(t, "aliyun", items[0].Provider)
	require.EqualValues(t, 7, items[0].ScopeRevision)
	// A head can still be written for a deleted account, but reads hide the
	// deleted account's runs. Provider and scope revision are the request's
	// own: their authority is account.CaptureScope in the engine, taken from
	// the row the worker loaded, so the repo no longer reads them back.
	require.NoError(t, gdb.Delete(account).Error)
	late, err := repo.InsertPlanning(context.Background(), PlanningRequest{CloudAccountID: account.ID, Provider: "aliyun", ScopeRevision: 7, Trigger: "test", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	var lateRow models.AssetsSyncRun
	require.NoError(t, gdb.First(&lateRow, late.ID).Error)
	page, err = repo.List(context.Background(), scope.System(), ListFilter{Page: 1, Size: 20})
	require.NoError(t, err)
	items, total = page.Items, page.Total
	require.Zero(t, total)
	require.Empty(t, items)
	require.NoError(t, gdb.Unscoped().Model(account).Update("deleted_at", nil).Error)
	for _, filter := range []ListFilter{{Provider: "aws"}, {LocationType: "region"}, {Location: "other"}} {
		filter.Page, filter.Size = 1, 20
		page, err := repo.List(context.Background(), scope.System(), filter)
		require.NoError(t, err)
		items, total := page.Items, page.Total
		require.Zero(t, total)
		require.Empty(t, items)
	}
}

func TestRepoListFiltersOrdersPaginatesAndJoinsAccountName(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "list-key")
	first := dbtest.SeedCloudAccount(t, gdb, key.ID, "first-account", "us-east-1")
	second := dbtest.SeedCloudAccount(t, gdb, key.ID, "second-account", "eu-west-1")
	base := time.Date(2026, 7, 16, 10, 0, 0, 0, time.UTC)
	rows := []models.AssetsSyncRun{
		{CloudAccountID: first.ID, Region: "us-east-1", Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, ResourceType: "instance", StartedAt: base, Status: "success", Trigger: "cron"},
		{CloudAccountID: first.ID, Region: "us-east-1", Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, ResourceType: "instance", StartedAt: base.Add(time.Minute), Status: "success", ItemsSoftDeleted: 4, Trigger: "manual"},
		{CloudAccountID: first.ID, Region: "us-east-1", Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, ResourceType: "network", StartedAt: base.Add(2 * time.Minute), Status: "failed", Trigger: "cron"},
		{CloudAccountID: second.ID, Region: "eu-west-1", Provider: "aws", LocationType: "region", Location: "eu-west-1", ScopeRevision: 1, ResourceType: "database", StartedAt: base.Add(3 * time.Minute), Status: "running", Trigger: "test"},
	}
	for i := range rows {
		require.NoError(t, gdb.Create(&rows[i]).Error)
	}
	// Same timestamp proves the ID tiebreaker is stable.
	tied := models.AssetsSyncRun{CloudAccountID: first.ID, Region: "us-east-1", Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, ResourceType: "instance", StartedAt: base.Add(time.Minute), Status: "success", Trigger: "cron"}
	require.NoError(t, gdb.Create(&tied).Error)

	repo := NewRepo(gdb)
	startedAfter := base.Add(time.Minute)
	page, err := repo.List(context.Background(), scope.System(), ListFilter{
		AccountID: first.ID, ResourceType: "instance", Status: "success", StartedAfter: &startedAfter, Page: 1, Size: 1,
	})
	require.NoError(t, err)
	items, total := page.Items, page.Total
	require.EqualValues(t, 2, total)
	require.Len(t, items, 1)
	require.Equal(t, tied.ID, items[0].ID)
	require.Equal(t, "first-account", items[0].CloudAccountName)

	filterCases := []struct {
		name   string
		filter ListFilter
		wantID uint64
	}{
		{name: "account", filter: ListFilter{AccountID: second.ID, Page: 1, Size: 20}, wantID: rows[3].ID},
		{name: "resource type", filter: ListFilter{ResourceType: "network", Page: 1, Size: 20}, wantID: rows[2].ID},
		{name: "status", filter: ListFilter{Status: "failed", Page: 1, Size: 20}, wantID: rows[2].ID},
		{name: "started after", filter: ListFilter{StartedAfter: &rows[3].StartedAt, Page: 1, Size: 20}, wantID: rows[3].ID},
	}
	for _, test := range filterCases {
		t.Run(test.name, func(t *testing.T) {
			page, listErr := repo.List(context.Background(), scope.System(), test.filter)
			require.NoError(t, listErr)
			filtered, filteredTotal := page.Items, page.Total
			require.EqualValues(t, 1, filteredTotal)
			require.Len(t, filtered, 1)
			require.Equal(t, test.wantID, filtered[0].ID)
		})
	}

	page, err = repo.List(context.Background(), scope.System(), ListFilter{AccountID: first.ID, Page: 1, Size: 20})
	require.NoError(t, err)
	items, total = page.Items, page.Total
	require.EqualValues(t, 4, total)
	require.Len(t, items, 4)
	require.Equal(t, []uint64{rows[2].ID, tied.ID, rows[1].ID, rows[0].ID}, []uint64{
		items[0].ID, items[1].ID, items[2].ID, items[3].ID,
	})
	require.EqualValues(t, 4, items[2].ItemsSoftDeleted)
}

func TestRepoListHidesSoftDeletedAccountRuns(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "deleted-key")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "deleted-account", "us-east-1")
	repo := NewRepo(gdb)
	head, err := repo.InsertPlanning(context.Background(), PlanningRequest{CloudAccountID: account.ID, Provider: "aws", ScopeRevision: 1, Trigger: "test", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	id := head.ID
	require.NoError(t, gdb.Delete(account).Error)
	page, err := repo.List(context.Background(), scope.System(), ListFilter{Page: 1, Size: 20})
	require.NoError(t, err)
	items, total := page.Items, page.Total
	require.Zero(t, total)
	require.Empty(t, items)
	var count int64
	require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Where("id = ?", id).Count(&count).Error)
	require.EqualValues(t, 1, count, "history rows stay in the table")
}

// The run total and page come from one snapshot: a run committed between the
// count and the page read appears in neither.
func TestRepoListCountAndPageShareSnapshot(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "snap-key")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "snap-account", "us-east-1")
	repo := NewRepo(gdb)
	var fired atomic.Bool
	require.NoError(t, gdb.Callback().Query().After("gorm:query").Register("test:after_first_count", func(tx *gorm.DB) {
		if strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "count(") && fired.CompareAndSwap(false, true) {
			_, err := repo.InsertPlanning(context.Background(), PlanningRequest{
				CloudAccountID: account.ID, Provider: "aws", ScopeRevision: 1, Trigger: "test", Timeout: 15 * time.Minute,
			})
			require.NoError(t, err)
		}
	}))
	page, err := repo.List(context.Background(), scope.System(), ListFilter{Page: 1, Size: 20})
	require.NoError(t, err)
	items, total := page.Items, page.Total
	require.True(t, fired.Load())
	require.Equal(t, int64(len(items)), total, "total and page disagree")
	require.Zero(t, total)
}
