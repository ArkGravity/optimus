//go:build dbtest

package runs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

var focusFamilies = []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}

func wholeAccount(ids ...uint64) scope.Grants {
	g := scope.Grants{}
	for _, id := range ids {
		g.Read = append(g.Read, scope.ReadGrant{AccountID: id, Families: focusFamilies})
	}
	return g
}

var focusT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// insertHead writes a closed, successful round head started at startedAt.
func insertHead(t *testing.T, db *gorm.DB, accountID uint64, startedAt time.Time) uint64 {
	t.Helper()
	var id uint64
	require.NoError(t, db.Raw(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, planned_units, closed_at, close_reason, round_version)
VALUES (?, 'aws', 'global', 'global', 1, '', 'planning', 'success', 'cron', ?, ?, '{x}', ?, 'completed', 1)
RETURNING id`, accountID, startedAt, startedAt.Add(time.Second), startedAt.Add(time.Second)).Scan(&id).Error)
	return id
}

// insertChild writes a terminal unit run of head at location loc.
func insertChild(t *testing.T, db *gorm.DB, accountID, head uint64, loc, status string, startedAt time.Time) uint64 {
	t.Helper()
	var id uint64
	require.NoError(t, db.Raw(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, parent_run_id, attempt, round_version)
VALUES (?, 'aws', 'region', ?, 1, ?, 'instance', ?, 'cron', ?, ?, ?, 1, 1)
RETURNING id`, accountID, loc, loc, status, startedAt, startedAt.Add(time.Second), head).Scan(&id).Error)
	return id
}

func list(t *testing.T, repo *runs.Repo, g scope.Grants, f runs.ListFilter) *runs.ListPage {
	t.Helper()
	if f.Page == 0 {
		f.Page = 1
	}
	if f.Size == 0 {
		f.Size = 20
	}
	page, err := repo.List(context.Background(), g, f)
	require.NoError(t, err)
	return page
}

func ids(p *runs.ListPage) []uint64 {
	out := make([]uint64, 0, len(p.Items))
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func focused(p *runs.ListPage) bool {
	return p.Focused != nil && *p.Focused
}

func TestFocusRunPageTwoChildOfRound(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	head := insertHead(t, env.DB, a, focusT0)
	for i := 1; i <= 25; i++ {
		insertChild(t, env.DB, a, head, fmt.Sprintf("r-%02d", i), "success", focusT0.Add(time.Duration(i)*time.Second))
	}
	sys := scope.System()
	all := list(t, env.Runs, sys, runs.ListFilter{Size: 200})
	require.Len(t, all.Items, 26)
	target := all.Items[21].ID // the 22nd row in display order

	unfocused := list(t, env.Runs, sys, runs.ListFilter{Page: 2})
	require.Equal(t, 2, unfocused.Page)
	require.Nil(t, unfocused.Focused)

	got := list(t, env.Runs, sys, runs.ListFilter{FocusRun: target, HasFocus: true})
	require.Equal(t, 2, got.Page)
	require.True(t, focused(got))
	require.EqualValues(t, 26, got.Total)
	require.Equal(t, unfocused.Items, got.Items)
	require.Contains(t, ids(got), target)

	// The requested page is ignored while focusing; the round filter keeps it.
	got = list(t, env.Runs, sys, runs.ListFilter{FocusRun: target, HasFocus: true, Page: 1, HasRoundID: true, RoundID: head})
	require.Equal(t, 2, got.Page)
	require.True(t, focused(got))
	require.Equal(t, unfocused.Items, got.Items)
}

func TestFocusRunTiedStartedAt(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	head := insertHead(t, env.DB, a, focusT0)
	for i := 1; i <= 25; i++ {
		insertChild(t, env.DB, a, head, fmt.Sprintf("r-%02d", i), "success", focusT0)
	}
	sys := scope.System()
	all := list(t, env.Runs, sys, runs.ListFilter{Size: 200})
	require.Len(t, all.Items, 26)
	const size = 7
	for _, it := range all.Items {
		got := list(t, env.Runs, sys, runs.ListFilter{FocusRun: it.ID, HasFocus: true, Size: size})
		require.True(t, focused(got), "run %d", it.ID)
		require.Contains(t, ids(got), it.ID, "run %d in its page", it.ID)
		want := list(t, env.Runs, sys, runs.ListFilter{Page: got.Page, Size: size})
		require.Equal(t, want.Items, got.Items, "run %d", it.ID)
	}
}

func TestFocusRunUnavailableCases(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	h1 := insertHead(t, env.DB, a, focusT0)
	var okChild uint64
	for i := 1; i <= 4; i++ {
		status := "failed"
		if i%2 == 0 {
			status = "success"
		}
		id := insertChild(t, env.DB, a, h1, fmt.Sprintf("r-%02d", i), status, focusT0.Add(time.Duration(i)*time.Second))
		if status == "success" {
			okChild = id
		}
	}
	h2 := insertHead(t, env.DB, a, focusT0.Add(time.Minute))
	otherRound := insertChild(t, env.DB, a, h2, "r-01", "success", focusT0.Add(time.Minute+time.Second))
	purged := insertChild(t, env.DB, a, h2, "r-02", "success", focusT0.Add(time.Minute+2*time.Second))
	require.NoError(t, env.DB.Exec(`DELETE FROM assets_sync_runs WHERE id = ?`, purged).Error)
	b := env.AddAccount(t, "aws", "us-east-1")
	hb := insertHead(t, env.DB, b.ID, focusT0.Add(2*time.Minute))
	deletedAccountRun := insertChild(t, env.DB, b.ID, hb, "r-01", "success", focusT0.Add(2*time.Minute+time.Second))
	require.NoError(t, env.DB.Exec(`UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?`, b.ID).Error)

	sys := scope.System()
	cases := []struct {
		name   string
		focus  uint64
		filter runs.ListFilter
	}{
		{"purged", purged, runs.ListFilter{}},
		{"other round", otherRound, runs.ListFilter{HasRoundID: true, RoundID: h1}},
		{"filtered by status", okChild, runs.ListFilter{Status: "failed"}},
		{"deleted account", deletedAccountRun, runs.ListFilter{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := c.filter
			base.Size = 2
			want := list(t, env.Runs, sys, base)
			require.NotEmpty(t, want.Items)
			f := base
			f.FocusRun, f.HasFocus, f.Page = c.focus, true, 2
			got := list(t, env.Runs, sys, f)
			require.Equal(t, 1, got.Page)
			require.NotNil(t, got.Focused)
			require.False(t, *got.Focused)
			require.Equal(t, want.Items, got.Items)
			require.Equal(t, want.Total, got.Total)
			require.NotContains(t, ids(got), c.focus)
		})
	}
}

// focusLogger records every statement a session runs.
type focusLogger struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (l *focusLogger) LogMode(logger.LogLevel) logger.Interface { return l }
func (l *focusLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.mu.Lock()
	l.sqls = append(l.sqls, sql)
	l.mu.Unlock()
}

func (l *focusLogger) runSQL() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, s := range l.sqls {
		if strings.Contains(s, "assets_sync_runs") || strings.Contains(s, "cloud_accounts") {
			out = append(out, s)
		}
	}
	return out
}

func capturedService(env *assetstest.Env) (*runs.Service, *focusLogger) {
	l := &focusLogger{Interface: logger.Discard}
	return runs.NewService(runs.NewRepo(env.DB.Session(&gorm.Session{Logger: l}))), l
}

func listJSON(t *testing.T, svc *runs.Service, g scope.Grants, q runs.ListQuery) map[string]any {
	t.Helper()
	resp, err := svc.List(scope.WithGrants(context.Background(), g), q)
	require.NoError(t, err)
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func strPtr(s string) *string { return &s }

func TestFocusRunLossOfLastGrant(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	run := insertChild(t, env.DB, a, insertHead(t, env.DB, a, focusT0), "r-01", "success", focusT0)
	svc, l := capturedService(env)
	partial := scope.Grants{Read: []scope.ReadGrant{{AccountID: a, Families: []scope.Family{scope.FamilyInstance}}}}
	for name, g := range map[string]scope.Grants{"zero": {}, "partial": partial} {
		t.Run(name, func(t *testing.T) {
			got := listJSON(t, svc, g, runs.ListQuery{FocusRun: strPtr(strconv.FormatUint(run, 10)), Page: 3})
			require.EqualValues(t, 1, got["page"])
			require.Equal(t, false, got["focused"])
			require.Equal(t, []any{}, got["items"])
			require.EqualValues(t, 0, got["total"])
			require.Empty(t, l.runSQL())
		})
	}
}

func TestEarlyReturnEchoesPage(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	insertChild(t, env.DB, a, insertHead(t, env.DB, a, focusT0), "r-01", "success", focusT0)
	svc, l := capturedService(env)
	got := listJSON(t, svc, scope.Grants{}, runs.ListQuery{Page: 3})
	require.EqualValues(t, 3, got["page"])
	require.NotContains(t, got, "focused")
	require.Equal(t, []any{}, got["items"])
	require.Empty(t, l.runSQL())
}

func TestFocusRunLossOfAWithBVisible(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	runA := insertChild(t, env.DB, a, insertHead(t, env.DB, a, focusT0), "r-01", "success", focusT0)
	b := env.AddAccount(t, "aws", "us-east-1").ID
	hb := insertHead(t, env.DB, b, focusT0)
	for i := 1; i <= 3; i++ {
		insertChild(t, env.DB, b, hb, fmt.Sprintf("r-%02d", i), "success", focusT0.Add(time.Duration(i)*time.Second))
	}
	g := wholeAccount(b)
	want := list(t, env.Runs, g, runs.ListFilter{})
	require.Len(t, want.Items, 4)
	got := list(t, env.Runs, g, runs.ListFilter{FocusRun: runA, HasFocus: true, Page: 2})
	require.Equal(t, 1, got.Page)
	require.NotNil(t, got.Focused)
	require.False(t, *got.Focused)
	require.Equal(t, want.Items, got.Items)
}

func TestFocusHiddenEqualsMissing(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	ha := insertHead(t, env.DB, a, focusT0)
	hidden := insertChild(t, env.DB, a, ha, "r-01", "failed", focusT0.Add(time.Second))
	b := env.AddAccount(t, "aws", "us-east-1").ID
	hb := insertHead(t, env.DB, b, focusT0)
	for i := 1; i <= 5; i++ {
		status := "success"
		if i%2 == 0 {
			status = "failed"
		}
		insertChild(t, env.DB, b, hb, fmt.Sprintf("r-%02d", i), status, focusT0.Add(time.Duration(i)*time.Second))
	}
	var maxID uint64
	require.NoError(t, env.DB.Raw(`SELECT max(id) FROM assets_sync_runs`).Scan(&maxID).Error)
	missing := maxID + 1000

	svc := runs.NewService(env.Runs)
	g := wholeAccount(b)
	query := func(id uint64) runs.ListQuery {
		return runs.ListQuery{FocusRun: strPtr(strconv.FormatUint(id, 10)), Page: 2, Size: 2, Provider: "aws"}
	}
	gotHidden := listJSON(t, svc, g, query(hidden))
	gotMissing := listJSON(t, svc, g, query(missing))
	require.Contains(t, gotHidden, "as_of")
	delete(gotHidden, "as_of")
	delete(gotMissing, "as_of")
	require.Equal(t, gotMissing, gotHidden)
	require.Equal(t, false, gotHidden["focused"])
	require.EqualValues(t, 1, gotHidden["page"])
	require.Len(t, gotHidden["items"], 2)
}

func TestRoundZeroPreserved(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "us-east-1")
	a := env.Account.ID
	run := insertChild(t, env.DB, a, insertHead(t, env.DB, a, focusT0), "r-01", "success", focusT0)
	sys := scope.System()
	got := list(t, env.Runs, sys, runs.ListFilter{HasRoundID: true, RoundID: 0})
	require.Empty(t, got.Items)
	require.Zero(t, got.Total)
	require.Equal(t, 1, got.Page)
	require.Nil(t, got.Focused)

	got = list(t, env.Runs, sys, runs.ListFilter{HasRoundID: true, RoundID: 0, FocusRun: run, HasFocus: true})
	require.Empty(t, got.Items)
	require.Equal(t, 1, got.Page)
	require.NotNil(t, got.Focused)
	require.False(t, *got.Focused)
}
