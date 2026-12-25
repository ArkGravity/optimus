//go:build dbtest

package runs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func (f *expiryFixture) list(g scope.Grants, filter ListFilter) *ListPage {
	f.t.Helper()
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.Size == 0 {
		filter.Size = 20
	}
	page, err := f.repo.List(context.Background(), g, filter)
	require.NoError(f.t, err)
	require.NotNil(f.t, page.Items)
	require.False(f.t, page.AsOf.IsZero())
	return page
}

func pageIDs(p *ListPage) []uint64 {
	ids := make([]uint64, 0, len(p.Items))
	for _, it := range p.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestRunsRoundIDFilter(t *testing.T) {
	f := newExpiryFixture(t)
	sys := scope.System()
	head := f.closedRound(CloseCompleted, []string{elemUSEast, elemEUWest})
	ok := f.childFor(head, elemUSEast, "success", 2, 0)
	failed := f.childFor(head, elemEUWest, "failed", 0, 43208)
	other := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	legacy := f.legacyRun("success", time.Hour)

	p := f.list(sys, ListFilter{HasRoundID: true, RoundID: head})
	require.EqualValues(t, 3, p.Total)
	require.ElementsMatch(t, []uint64{head, ok, failed}, pageIDs(p))
	require.NotContains(t, pageIDs(p), legacy)
	require.NotContains(t, pageIDs(p), other)

	// Combined with status.
	p = f.list(sys, ListFilter{HasRoundID: true, RoundID: head, Status: "failed"})
	require.EqualValues(t, 1, p.Total)
	require.Equal(t, []uint64{failed}, pageIDs(p))

	// A child id names no planning head: empty.
	p = f.list(sys, ListFilter{HasRoundID: true, RoundID: ok})
	require.Zero(t, p.Total)
	require.Empty(t, p.Items)

	// A head the caller may not read whole: empty.
	partial := scope.Grants{Read: []scope.ReadGrant{{AccountID: f.account.ID, Families: []scope.Family{scope.FamilyInstance}}}}
	p = f.list(partial, ListFilter{HasRoundID: true, RoundID: head})
	require.Zero(t, p.Total)
	require.Empty(t, p.Items)

	// A head of a deleted account: empty.
	require.NoError(t, f.gdb.Delete(f.account).Error)
	p = f.list(sys, ListFilter{HasRoundID: true, RoundID: head})
	require.Zero(t, p.Total)
	require.Empty(t, p.Items)
}

func TestRunsDerivedState(t *testing.T) {
	f := newExpiryFixture(t)
	sys := scope.System()
	open := f.openHead(elemUSEast, elemEUWest)
	live := f.unit(open)
	head := f.closedRound(CloseExpired, []string{elemUSEast, elemEUWest})
	expired := f.childFor(head, elemUSEast, "running", 0, 0)
	f.expire(expired)
	reaped := f.childFor(head, elemEUWest, "failed", 0, int32(apperr.CodeAssetsInterrupted))
	ordinary := f.legacyRun("failed", time.Hour)
	legacyExpired := f.legacyRun("running", time.Hour)
	skip := f.skipHead()

	p := f.list(sys, ListFilter{})
	byID := map[uint64]Summary{}
	for _, it := range p.Items {
		byID[it.ID] = it
	}
	want := map[uint64][2]string{ // status, state
		open.ID:       {"success", "success"},
		live.ID:       {"running", "running"},
		head:          {"success", "success"},
		expired:       {"running", "interrupted"},
		reaped:        {"failed", "interrupted"},
		ordinary:      {"failed", "failed"},
		legacyExpired: {"running", "interrupted"},
		skip:          {"skipped", "skipped"},
	}
	for id, w := range want {
		require.Contains(t, byID, id)
		require.Equal(t, w[0], byID[id].Status, "status of %d", id)
		require.Equal(t, w[1], byID[id].State, "state of %d", id)
	}
	require.Nil(t, byID[head].ParentRunID, "heads have no parent")
	require.Nil(t, byID[skip].ParentRunID)
	require.NotNil(t, byID[expired].ParentRunID)
	require.Equal(t, head, *byID[expired].ParentRunID)
	require.Equal(t, open.ID, *byID[live.ID].ParentRunID)

	// as_of is a database instant taken during the request.
	var before, after time.Time
	require.NoError(t, f.gdb.Raw(`SELECT clock_timestamp()`).Scan(&before).Error)
	p = f.list(sys, ListFilter{})
	require.NoError(t, f.gdb.Raw(`SELECT clock_timestamp()`).Scan(&after).Error)
	require.False(t, p.AsOf.Before(before))
	require.False(t, p.AsOf.After(after))

	// The service returns as_of and filters by round.
	resp, err := NewService(f.repo).List(scope.WithGrants(context.Background(), sys), ListQuery{RoundID: &head})
	require.NoError(t, err)
	require.False(t, resp.AsOf.IsZero())
	require.EqualValues(t, 3, resp.Total)

	// Unplanned runs of a round detail carry the same derived state.
	planned := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	stray := f.childFor(planned, elemEUWest, "running", 0, 0)
	f.expire(stray)
	d := f.round(planned)
	require.Len(t, d.UnplannedRuns, 1)
	require.Equal(t, stray, d.UnplannedRuns[0].ID)
	require.Equal(t, "interrupted", d.UnplannedRuns[0].State)
	require.Equal(t, planned, *d.UnplannedRuns[0].ParentRunID)
}

// The mounted route tells an omitted round_id from an explicit one: zero
// names no head, so it yields the empty page with as_of (Codex M2).
func TestRunsRoundIDRoute(t *testing.T) {
	f := newExpiryFixture(t)
	head := f.closedRound(CloseCompleted, []string{elemUSEast}, elemUSEast)
	var child uint64
	require.NoError(t, f.gdb.Raw(`SELECT id FROM assets_sync_runs WHERE parent_run_id = ?`, head).Scan(&child).Error)
	f.legacyRun("success", time.Hour)

	router := gin.New()
	group := router.Group("/api/v1/assets", func(c *gin.Context) {
		c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), scope.System()))
		c.Next()
	})
	NewHandler(NewService(f.repo)).Mount(group, func(string) gin.HandlerFunc { return func(c *gin.Context) { c.Next() } })
	get := func(query string) (total int64, ids []uint64) {
		t.Helper()
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/assets/sync-runs"+query, nil))
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var body struct {
			Data struct {
				Items []struct {
					ID uint64 `json:"id"`
				} `json:"items"`
				Total int64      `json:"total"`
				AsOf  *time.Time `json:"as_of"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		require.NotNil(t, body.Data.AsOf, query)
		require.NotNil(t, body.Data.Items, query)
		for _, it := range body.Data.Items {
			ids = append(ids, it.ID)
		}
		return body.Data.Total, ids
	}
	total, _ := get("")
	require.EqualValues(t, 3, total, "omitted: every readable run")
	total, ids := get("?round_id=0")
	require.Zero(t, total, "explicit zero names no head")
	require.Empty(t, ids)
	total, ids = get(fmt.Sprintf("?round_id=%d", child))
	require.Zero(t, total)
	require.Empty(t, ids)
	total, ids = get(fmt.Sprintf("?round_id=%d", head))
	require.EqualValues(t, 2, total)
	require.ElementsMatch(t, []uint64{head, child}, ids)
}
