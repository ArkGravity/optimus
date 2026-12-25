//go:build dbtest

package aliyun

import (
	"context"
	"net/http"
	"testing"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/stretchr/testify/require"
)

// TestAliyunRDSTagsAcrossSyncs drives the real Fetch → PublishSnapshot path
// through four sweeps of one 60-instance region (two tag batches).
func TestAliyunRDSTagsAcrossSyncs(t *testing.T) {
	gdb, row := setupPersistence(t)
	row.ExternalAccountID = "1234567890123456"
	require.NoError(t, gdb.Model(&row).Update("external_account_id", row.ExternalAccountID).Error)
	unit := fixtureUnit("database")
	unit.Scope = account.CaptureScope(row)

	mode := "tagged"
	transport, _ := manyDatabasesFixture(t, 60, func(_ int, call tagCall, w http.ResponseWriter) {
		second := call.IDs[0] == "rm-50"
		switch {
		case mode == "tagged":
			entries := []map[string]any{}
			for _, id := range call.IDs {
				entries = append(entries, tagEntry(id, "env", "prod-"+id))
			}
			writeTagPage(w, "", entries...)
		case mode == "denied" && second:
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"Code":"Forbidden.RAM","Message":"synthetic-secret"}`))
		case mode == "denied":
			writeTagPage(w, "", tagEntry(call.IDs[0], "leak", "first-batch"))
		case mode == "throttled" && second:
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"Code":"Throttling.User","Message":"synthetic-secret"}`))
		default:
			writeTagPage(w, "")
		}
	})
	provider := New(Options{Transport: transport})
	sweep := func() (assetsync.Snapshot, error) {
		admitted, settlement := admitUnit(t, gdb, unit)
		snapshot, err := provider.Fetch(context.Background(), admitted, fixtureKey())
		if err != nil {
			return snapshot, err
		}
		_, err = assetsync.PublishSnapshot(context.Background(), gdb, assetsync.PublishDeps{Runs: runs.NewRepo(gdb)}, admitted, snapshot, settlement)
		return snapshot, err
	}
	load := func() []models.AliyunDatabase {
		var rows []models.AliyunDatabase
		require.NoError(t, gdb.Unscoped().Order("database_id").Find(&rows).Error)
		require.Len(t, rows, 60)
		return rows
	}

	// 1. Tagged success: every row carries its tags and the sweep time.
	snapshot, err := sweep()
	require.NoError(t, err)
	require.Empty(t, snapshot.Warnings)
	tagged := load()
	for _, item := range tagged {
		require.JSONEq(t, `{"env":"prod-`+item.DatabaseID+`"}`, string(item.Tags))
		require.NotNil(t, item.TagsObservedAt)
		require.False(t, item.DeletedAt.Valid)
	}
	t1 := *tagged[0].TagsObservedAt

	// 2. Second batch denied: the whole unit degrades and the old time is cleared.
	time.Sleep(5 * time.Millisecond)
	mode = "denied"
	snapshot, err = sweep()
	require.NoError(t, err)
	require.Equal(t, []assetsync.SafeWarning{{Code: "43202", NativeCode: "Forbidden.RAM", Site: rdsTagSite}}, snapshot.Warnings)
	degraded := load()
	for _, item := range degraded {
		require.JSONEq(t, `{}`, string(item.Tags), "no first-batch tag leaks into a degraded unit")
		require.Nil(t, item.TagsObservedAt)
		require.False(t, item.DeletedAt.Valid)
	}

	// 3. Empty success: same tags as the degraded row, but now with evidence.
	time.Sleep(5 * time.Millisecond)
	mode = "empty"
	snapshot, err = sweep()
	require.NoError(t, err)
	require.Empty(t, snapshot.Warnings)
	empty := load()
	for i, item := range empty {
		require.NotNil(t, item.TagsObservedAt)
		require.True(t, item.TagsObservedAt.After(t1))
		// Sweep bookkeeping aside, the rows differ only in tags_observed_at.
		before := degraded[i]
		item.TagsObservedAt, item.LastSeenAt, item.UpdatedAt = nil, time.Time{}, time.Time{}
		before.LastSeenAt, before.UpdatedAt = time.Time{}, time.Time{}
		require.Equal(t, before, item)
	}
	observed := load()

	// 4. Throttled: the unit fails, nothing is published or pruned.
	mode = "throttled"
	snapshot, err = sweep()
	biz, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, errs.CodeAssetsThrottled, biz.Code)
	require.False(t, snapshot.Complete)
	require.Nil(t, snapshot.Publish)
	require.Equal(t, observed, load())
}
