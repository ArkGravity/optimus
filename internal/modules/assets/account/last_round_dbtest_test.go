//go:build dbtest

package account

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

const elemEast = "instance/region/us-east-1/us-east-1"
const elemWest = "instance/region/eu-west-1/eu-west-1"

// roundsReader adapts runs.Repo like the module wiring does and counts calls.
type roundsReader struct {
	repo  *runs.Repo
	calls atomic.Int64
	fail  atomic.Bool
}

func (r *roundsReader) read(ctx context.Context, db *gorm.DB, g scope.Grants, ids []uint64) (map[uint64]LastRound, error) {
	r.calls.Add(1)
	if r.fail.Load() {
		return nil, errors.New("rounds read failed")
	}
	briefs, err := r.repo.LatestRoundsTx(ctx, db, g, ids)
	if err != nil {
		return nil, err
	}
	out := map[uint64]LastRound{}
	for id, b := range briefs {
		out[id] = LastRound{RoundID: b.RoundID, State: b.State, Coverage: b.Coverage, StartedAt: b.StartedAt}
	}
	return out, nil
}

// seedPartialRound inserts a closed round planning east and west at the
// account's revision; only east succeeded.
func seedPartialRound(t *testing.T, gdb *gorm.DB, a *models.CloudAccount) uint64 {
	t.Helper()
	version := int16(1)
	planned := models.StringArray{elemEast, elemWest}
	now := time.Now()
	reason := runs.CloseStoppedIdentity
	head := models.AssetsSyncRun{CloudAccountID: a.ID, Provider: a.Provider, LocationType: "global", Location: "global", ScopeRevision: a.ScopeRevision,
		ResourceType: "planning", StartedAt: now, FinishedAt: &now, Status: "success", Trigger: "cron", RoundVersion: &version,
		PlannedUnits: &planned, ClosedAt: &now, CloseReason: &reason}
	require.NoError(t, gdb.Create(&head).Error)
	attempt := int64(1)
	require.NoError(t, gdb.Create(&models.AssetsSyncRun{CloudAccountID: a.ID, Provider: a.Provider, LocationType: "region", Location: "us-east-1", Region: "us-east-1",
		ScopeRevision: a.ScopeRevision, ResourceType: "instance", StartedAt: now, FinishedAt: &now, Status: "success", ItemsSeen: 2, Trigger: "cron",
		RoundVersion: &version, ParentRunID: &head.ID, Attempt: &attempt}).Error)
	return head.ID
}

func decodeData(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.Zero(t, body.Code, rec.Body.String())
	return body.Data
}

func listItem(t *testing.T, data map[string]any, id uint64) map[string]any {
	t.Helper()
	for _, it := range data["items"].([]any) {
		item := it.(map[string]any)
		if uint64(item["id"].(float64)) == id {
			return item
		}
	}
	t.Fatalf("account %d not listed", id)
	return nil
}

func TestAccountLastRoundGating(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "last-round-a", key)
	headID := seedPartialRound(t, gdb, a)
	reader := &roundsReader{repo: runs.NewRepo(gdb)}
	svc.SetLastRoundReader(reader.read)

	allCodes := []string{"assets:account:read", "assets:account:write", "assets:sync:read", "assets:resource:read"}
	manageAll := scope.ActionGrant{AllAccounts: true, Action: scope.ActionManage}
	wholeAll := scope.ReadGrant{AllAccounts: true, Families: allFamilies}
	router := func(g scope.Grants, codes ...string) *gin.Engine {
		h := NewHandler(svc)
		h.SetPermissionLookup(staticPermissions(codes...))
		r := gin.New()
		mw := withGrants(7, g)
		r.GET("/accounts", mw, h.List)
		r.GET("/accounts/:id", mw, h.Get)
		r.POST("/accounts", mw, h.Create)
		r.PUT("/accounts/:id", mw, h.Update)
		return r
	}
	path := "/accounts/" + strconv.FormatUint(a.ID, 10)
	requireRound := func(t *testing.T, obj map[string]any) {
		t.Helper()
		lr, ok := obj["last_round"].(map[string]any)
		require.True(t, ok, "%v", obj)
		require.EqualValues(t, headID, lr["round_id"])
		require.Equal(t, "partial", lr["state"])
		require.InDelta(t, 0.5, lr["coverage"], 1e-9)
		require.NotEmpty(t, lr["started_at"])
		require.Len(t, lr, 4)
	}

	t.Run("whole reader with both codes", func(t *testing.T) {
		r := router(scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, allCodes...)
		requireRound(t, listItem(t, decodeData(t, serve(r, http.MethodGet, "/accounts", nil)), a.ID))
		requireRound(t, decodeData(t, serve(r, http.MethodGet, path, nil)))
		name := "last-round-a2"
		requireRound(t, decodeData(t, serve(r, http.MethodPut, path, UpdateRequest{Name: &name})))
		created := decodeData(t, serve(r, http.MethodPost, "/accounts", CreateRequest{Name: "last-round-new", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: []string{"us-east-1"}}))
		require.Contains(t, created, "cloudkey_id")
		require.NotContains(t, created, "last_round", "a new account has no rounds yet")
	})

	absent := []struct {
		name   string
		grants scope.Grants
		codes  []string
	}{
		{"missing sync read", scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, []string{"assets:account:read", "assets:account:write", "assets:resource:read"}},
		{"missing resource read", scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, []string{"assets:account:read", "assets:account:write", "assets:sync:read"}},
		{"account codes only", scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, []string{"assets:account:read", "assets:account:write"}},
		{"partial grant", scope.Grants{Read: []scope.ReadGrant{{AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}}, Actions: []scope.ActionGrant{manageAll}}, allCodes},
		{"no read grant", scope.Grants{Actions: []scope.ActionGrant{manageAll}}, allCodes},
	}
	for _, tc := range absent {
		t.Run(tc.name, func(t *testing.T) {
			reader.calls.Store(0)
			r := router(tc.grants, tc.codes...)
			item := listItem(t, decodeData(t, serve(r, http.MethodGet, "/accounts", nil)), a.ID)
			require.Contains(t, item, "cloudkey_id")
			require.NotContains(t, item, "last_round")
			require.NotContains(t, decodeData(t, serve(r, http.MethodGet, path, nil)), "last_round")
			desc := "d-" + tc.name
			updated := decodeData(t, serve(r, http.MethodPut, path, UpdateRequest{Description: &desc}))
			require.Contains(t, updated, "cloudkey_id")
			require.NotContains(t, updated, "last_round")
			require.Zero(t, reader.calls.Load(), "the reader is not called when no row qualifies")
		})
	}

	t.Run("zero grants", func(t *testing.T) {
		reader.calls.Store(0)
		r := router(scope.Grants{}, allCodes...)
		data := decodeData(t, serve(r, http.MethodGet, "/accounts", nil))
		require.Empty(t, data["items"])
		require.Zero(t, reader.calls.Load())
	})

	t.Run("limited rows keep six fields", func(t *testing.T) {
		reader.calls.Store(0)
		r := router(scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionOperate}}}, allCodes...)
		item := listItem(t, decodeData(t, serve(r, http.MethodGet, "/accounts", nil)), a.ID)
		keys := []string{}
		for k := range item {
			keys = append(keys, k)
		}
		require.ElementsMatch(t, []string{"id", "name", "provider", "limited", "can_sync", "can_manage"}, keys)
		require.Zero(t, reader.calls.Load())
	})

	t.Run("id only response", func(t *testing.T) {
		reader.calls.Store(0)
		r := router(scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, "assets:account:write", "assets:sync:read", "assets:resource:read")
		desc := "id-only"
		require.Equal(t, map[string]any{"id": float64(a.ID)}, decodeData(t, serve(r, http.MethodPut, path, UpdateRequest{Description: &desc})))
		require.Zero(t, reader.calls.Load())
	})

	t.Run("failing reader rolls a qualifying update back", func(t *testing.T) {
		var before models.CloudAccount
		require.NoError(t, gdb.First(&before, a.ID).Error)
		reader.fail.Store(true)
		t.Cleanup(func() { reader.fail.Store(false) })
		r := router(scope.Grants{Read: []scope.ReadGrant{wholeAll}, Actions: []scope.ActionGrant{manageAll}}, allCodes...)
		desc := "rolled-back"
		rec := serve(r, http.MethodPut, path, UpdateRequest{Description: &desc})
		require.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotContains(t, rec.Body.String(), "rounds read failed")
		var after models.CloudAccount
		require.NoError(t, gdb.First(&after, a.ID).Error)
		require.True(t, before.UpdatedAt.Equal(after.UpdatedAt))
		require.Equal(t, before.Description, after.Description)
	})

	t.Run("service options", func(t *testing.T) {
		ctx := grantsCtx(scope.Grants{Read: []scope.ReadGrant{wholeAll}})
		d, err := svc.Get(ctx, a.ID)
		require.NoError(t, err)
		require.Nil(t, d.LastRound, "no round access option, no last_round")
		d, err = svc.Get(ctx, a.ID, WithRoundAccess(true, true))
		require.NoError(t, err)
		require.NotNil(t, d.LastRound)
		require.Equal(t, headID, d.LastRound.RoundID)
	})
}

func TestAccountLastRoundProcessStopped(t *testing.T) {
	svc, repo, _, key := setupSvc(t)
	gdb := repo.DB()
	a := seedScopedAccount(t, gdb, "stopped-a", key)
	runsRepo := runs.NewRepo(gdb)
	reader := &roundsReader{repo: runsRepo}
	svc.SetLastRoundReader(reader.read)
	ctx := context.Background()

	head, err := runsRepo.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: a.ID, Provider: a.Provider, ScopeRevision: a.ScopeRevision, Trigger: "manual", Timeout: 15 * time.Minute})
	require.NoError(t, err)
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		return runsRepo.FinishPlanningSuccessTx(ctx, tx, head.ID, []string{elemEast, elemWest})
	}))
	child, err := runsRepo.InsertUnit(ctx, runs.UnitRequest{ParentRunID: head.ID, CloudAccountID: a.ID, Provider: a.Provider, ScopeRevision: a.ScopeRevision,
		ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-east-1", Trigger: "manual"})
	require.NoError(t, err)
	for _, id := range []uint64{head.ID, child.ID} {
		require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id = ?`, id).Error)
	}

	gctx := grantsCtx(scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}})
	check := func() {
		t.Helper()
		list, err := svc.List(gctx, ListQuery{Page: 1, Size: 20}, WithRoundAccess(true, true))
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		d, err := svc.Get(gctx, a.ID, WithRoundAccess(true, true))
		require.NoError(t, err)
		for _, lr := range []*LastRound{list.Items[0].LastRound, d.LastRound} {
			require.NotNil(t, lr)
			require.Equal(t, head.ID, lr.RoundID)
			require.Equal(t, "partial", lr.State)
			require.NotNil(t, lr.Coverage)
			require.Less(t, *lr.Coverage, 1.0)
		}
	}
	check()
	res, err := runsRepo.ReapExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, runs.ReapResult{Runs: 1, Heads: 1}, res)
	check()
}
