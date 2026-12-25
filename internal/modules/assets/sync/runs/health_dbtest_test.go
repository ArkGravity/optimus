//go:build dbtest

package runs

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

const healthBound = 20 * time.Minute

var allFamilies = []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}

type healthFixture struct {
	t    *testing.T
	gdb  *gorm.DB
	repo *Repo
	key  uint64
}

func newHealthFixture(t *testing.T) *healthFixture {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "health-key")
	return &healthFixture{t: t, gdb: gdb, repo: NewRepo(gdb), key: key.ID}
}

func (f *healthFixture) account(name string) *models.CloudAccount {
	a := dbtest.SeedCloudAccount(f.t, f.gdb, f.key, name, "us-east-1")
	require.NoError(f.t, f.gdb.First(a, a.ID).Error)
	return a
}

func (f *healthFixture) bumpRevision(a *models.CloudAccount) {
	require.NoError(f.t, f.gdb.Model(a).Update("scope_revision", gorm.Expr("scope_revision + 1")).Error)
	require.NoError(f.t, f.gdb.First(a, a.ID).Error)
}

type runSpec struct {
	rt, loc   string
	started   time.Time
	status    string
	seen      int32
	errorCode int32
	revision  int64
}

func (f *healthFixture) run(a *models.CloudAccount, s runSpec) models.AssetsSyncRun {
	rev := s.revision
	if rev == 0 {
		rev = a.ScopeRevision
	}
	loc := s.loc
	if loc == "" {
		loc = "us-east-1"
	}
	row := models.AssetsSyncRun{
		CloudAccountID: a.ID, Provider: a.Provider, LocationType: "region", Location: loc, Region: loc,
		ScopeRevision: rev, ResourceType: s.rt, StartedAt: s.started, Status: s.status,
		ItemsSeen: s.seen, Error: "secret detail must not leak", ErrorCode: s.errorCode, Trigger: "cron",
	}
	if s.status != "running" {
		finished := s.started.Add(time.Second)
		row.FinishedAt = &finished
	}
	require.NoError(f.t, f.gdb.Create(&row).Error)
	return row
}

func (f *healthFixture) health(g scope.Grants, filter HealthFilter) ([]HealthItem, int64, []PlanningItem) {
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.Size == 0 {
		filter.Size = 20
	}
	items, total, planning, err := f.repo.Health(context.Background(), g, filter, healthBound)
	require.NoError(f.t, err)
	require.NotNil(f.t, items)
	require.NotNil(f.t, planning)
	return items, total, planning
}

func unitByType(t *testing.T, items []HealthItem, rt string) HealthItem {
	t.Helper()
	for _, it := range items {
		if it.ResourceType == rt {
			return it
		}
	}
	t.Fatalf("unit %s missing from %+v", rt, items)
	return HealthItem{}
}

func TestSyncHealthUnitStates(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-a")
	base := time.Now().Add(-time.Hour)

	f.run(a, runSpec{rt: "planning", started: base, status: "success"})
	f.run(a, runSpec{rt: "instance", started: base, status: "success", seen: 4})
	// Genuine empty sweep.
	f.run(a, runSpec{rt: "network", started: base, status: "success", seen: 0})
	// Empty success then failure keeps the success.
	emptyOK := f.run(a, runSpec{rt: "database", started: base, status: "success", seen: 0})
	dbFail := f.run(a, runSpec{rt: "database", started: base.Add(time.Minute), status: "failed", errorCode: 43202})
	// First attempt failed.
	f.run(a, runSpec{rt: "subnet", started: base, status: "failed", errorCode: 43001})
	// A skipped run never forms or overrides a unit.
	f.run(a, runSpec{rt: "instance", started: base.Add(2 * time.Minute), status: "skipped"})
	f.run(a, runSpec{rt: "firewall", started: base, status: "skipped"})

	items, total, planning := f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 4, total)
	require.Len(t, items, 4)
	for _, it := range items {
		require.NotEqual(t, "planning", it.ResourceType)
		require.NotEqual(t, "firewall", it.ResourceType)
	}

	inst := unitByType(t, items, "instance")
	require.Equal(t, "ok", inst.State)
	require.Equal(t, "success", inst.LastAttempt.Status)
	require.NotNil(t, inst.LastSuccess)
	require.EqualValues(t, 4, inst.LastSuccess.ItemsSeen)
	require.Nil(t, inst.LastAttempt.ErrorCode)
	require.Equal(t, "health-a", inst.CloudAccountName)
	require.Equal(t, "aws", inst.Provider)
	require.Equal(t, "us-east-1", inst.Region)
	require.Equal(t, "region", inst.LocationType)

	require.Equal(t, "empty", unitByType(t, items, "network").State)

	dbUnit := unitByType(t, items, "database")
	require.Equal(t, "failed", dbUnit.State)
	require.Equal(t, dbFail.ID, dbUnit.LastAttempt.RunID)
	require.NotNil(t, dbUnit.LastAttempt.ErrorCode)
	require.EqualValues(t, 43202, *dbUnit.LastAttempt.ErrorCode)
	require.NotNil(t, dbUnit.LastSuccess)
	require.Equal(t, emptyOK.ID, dbUnit.LastSuccess.RunID)

	sub := unitByType(t, items, "subnet")
	require.Equal(t, "failed", sub.State)
	require.Nil(t, sub.LastSuccess)

	require.Len(t, planning, 1)
	require.Equal(t, "planned", planning[0].State)
	require.Equal(t, "success", planning[0].Status)
	require.Nil(t, planning[0].ErrorCode)
	require.NotNil(t, planning[0].FinishedAt)

	// State filter counts only matching units.
	items, total, _ = f.health(scope.System(), HealthFilter{State: "failed"})
	require.EqualValues(t, 2, total)
	require.Len(t, items, 2)
}

func TestSyncHealthTieBrokenByHigherID(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-tie")
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	f.run(a, runSpec{rt: "instance", started: at, status: "failed", errorCode: 1})
	later := f.run(a, runSpec{rt: "instance", started: at, status: "success", seen: 1})
	items, _, _ := f.health(scope.System(), HealthFilter{})
	require.Len(t, items, 1)
	require.Equal(t, later.ID, items[0].LastAttempt.RunID)
	require.Equal(t, "ok", items[0].State)
}

func TestSyncHealthRunningBound(t *testing.T) {
	f := newHealthFixture(t)
	inside := f.account("health-inside")
	outside := f.account("health-outside")
	// Seed relative to the database clock, which computes the state; the
	// host clock may drift from the Colima VM.
	var now time.Time
	require.NoError(t, f.gdb.Raw("SELECT now()").Scan(&now).Error)
	const margin = 30 * time.Second
	f.run(inside, runSpec{rt: "instance", started: now.Add(-healthBound + margin), status: "running"})
	f.run(inside, runSpec{rt: "planning", started: now.Add(-healthBound + margin), status: "running"})
	f.run(outside, runSpec{rt: "instance", started: now.Add(-healthBound - margin), status: "running"})
	f.run(outside, runSpec{rt: "planning", started: now.Add(-healthBound - margin), status: "running"})

	items, total, planning := f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 2, total)
	states := map[uint64]string{}
	for _, it := range items {
		states[it.CloudAccountID] = it.State
		require.Nil(t, it.LastAttempt.FinishedAt)
		require.Nil(t, it.LastSuccess)
	}
	require.Equal(t, map[uint64]string{inside.ID: "running", outside.ID: "interrupted"}, states)
	require.Len(t, planning, 2)
	pstates := map[uint64]string{}
	for _, p := range planning {
		pstates[p.CloudAccountID] = p.State
		require.Equal(t, "running", p.Status)
		require.Nil(t, p.FinishedAt)
		require.Nil(t, p.ErrorCode)
	}
	require.Equal(t, map[uint64]string{inside.ID: "running", outside.ID: "interrupted"}, pstates)
}

func TestSyncHealthCurrentRevisionOnly(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-rev")
	base := time.Now().Add(-time.Hour)
	f.run(a, runSpec{rt: "planning", started: base, status: "success"})
	f.run(a, runSpec{rt: "instance", loc: "us-east-1", started: base, status: "success", seen: 1})

	// Region added: the edit restarts the unit list until the new revision runs.
	f.bumpRevision(a)
	items, total, planning := f.health(scope.System(), HealthFilter{})
	require.Zero(t, total)
	require.Empty(t, items)
	require.Empty(t, planning, "re-scoped account has no current-revision planning")

	f.run(a, runSpec{rt: "planning", started: base.Add(time.Minute), status: "success"})
	f.run(a, runSpec{rt: "instance", loc: "us-east-1", started: base.Add(time.Minute), status: "success", seen: 1})
	f.run(a, runSpec{rt: "instance", loc: "eu-west-1", started: base.Add(time.Minute), status: "success", seen: 2})
	items, total, planning = f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 2, total)
	require.Len(t, items, 2)
	require.Len(t, planning, 1)

	// Region removed: only the remaining region's unit survives.
	f.bumpRevision(a)
	f.run(a, runSpec{rt: "instance", loc: "us-east-1", started: base.Add(2 * time.Minute), status: "success", seen: 1})
	items, total, planning = f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 1, total)
	require.Equal(t, "us-east-1", items[0].Location)
	require.Equal(t, a.ScopeRevision, items[0].ScopeRevision)
	require.Empty(t, planning)
}

func TestSyncHealthPrunedRunsVanish(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-pruned")
	old := time.Now().AddDate(0, 0, -100)
	f.run(a, runSpec{rt: "planning", started: old, status: "success"})
	f.run(a, runSpec{rt: "instance", started: old, status: "success", seen: 1})
	_, total, planning := f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 1, total)
	require.Len(t, planning, 1)

	_, err := f.repo.Prune(context.Background(), 90)
	require.NoError(t, err)
	items, total, planning := f.health(scope.System(), HealthFilter{})
	require.Zero(t, total)
	require.Empty(t, items)
	require.Empty(t, planning)
}

func TestSyncHealthPlanningFiltersAndSnapshot(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-plan-a")
	b := f.account("health-plan-b")
	fresh := f.account("health-plan-new")
	require.NoError(t, f.gdb.Model(b).Update("provider", "aliyun").Error)
	require.NoError(t, f.gdb.First(b, b.ID).Error)
	base := time.Now().Add(-time.Hour)
	// Planning failed before any unit ran: a failed planning entry with total 0.
	f.run(a, runSpec{rt: "planning", started: base, status: "failed", errorCode: 43010})
	f.run(b, runSpec{rt: "planning", started: base, status: "success"})
	f.run(b, runSpec{rt: "instance", started: base, status: "success", seen: 1})

	items, total, planning := f.health(scope.System(), HealthFilter{AccountID: a.ID})
	require.Zero(t, total)
	require.Empty(t, items)
	require.Len(t, planning, 1)
	require.Equal(t, a.ID, planning[0].CloudAccountID)
	require.Equal(t, "failed", planning[0].State)
	require.NotNil(t, planning[0].ErrorCode)
	require.EqualValues(t, 43010, *planning[0].ErrorCode)

	_, _, planning = f.health(scope.System(), HealthFilter{})
	require.Len(t, planning, 2, "the new account without runs is absent")
	for _, p := range planning {
		require.NotEqual(t, fresh.ID, p.CloudAccountID)
	}

	_, total, planning = f.health(scope.System(), HealthFilter{Provider: "aliyun"})
	require.EqualValues(t, 1, total)
	require.Len(t, planning, 1)
	require.Equal(t, b.ID, planning[0].CloudAccountID)
	require.Equal(t, "aliyun", planning[0].Provider)

	// resource_type, state and paging never narrow planning.
	for _, filter := range []HealthFilter{
		{ResourceType: "database"},
		{State: "interrupted"},
		{Page: 5, Size: 1},
	} {
		items, total, planning = f.health(scope.System(), filter)
		require.Len(t, planning, 2, "%+v", filter)
		if filter.Page == 5 {
			require.Empty(t, items)
			require.EqualValues(t, 1, total)
		} else {
			require.Zero(t, total)
		}
	}

	// A planning run committed between the page read and the planning read
	// is invisible: both read one snapshot.
	healthBetweenReads = func() {
		f.run(fresh, runSpec{rt: "planning", started: time.Now(), status: "success"})
	}
	t.Cleanup(func() { healthBetweenReads = nil })
	_, _, planning = f.health(scope.System(), HealthFilter{})
	require.Len(t, planning, 2)
	healthBetweenReads = nil
	_, _, planning = f.health(scope.System(), HealthFilter{})
	require.Len(t, planning, 3)
}

func TestSyncHealthWholeAccountReadOnly(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-scope-a")
	b := f.account("health-scope-b")
	gone := f.account("health-scope-gone")
	base := time.Now().Add(-time.Hour)
	for _, acct := range []*models.CloudAccount{a, b, gone} {
		f.run(acct, runSpec{rt: "planning", started: base, status: "success"})
		f.run(acct, runSpec{rt: "instance", started: base, status: "success", seen: 1})
	}
	require.NoError(t, f.gdb.Delete(gone).Error)

	empty := []struct {
		name   string
		grants scope.Grants
		filter HealthFilter
	}{
		{"zero", scope.Grants{}, HealthFilter{}},
		{"partial grant", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance}}}}, HealthFilter{}},
		{"partials not merged", scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 1, AccountID: a.ID, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall}},
			{PolicyID: 2, AccountID: a.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		}}, HealthFilter{}},
		{"conditioned", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies, NamePattern: "x-*"}}}, HealthFilter{}},
		{"action only", scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionOperate}}}, HealthFilter{}},
		{"manage only", scope.Grants{Actions: []scope.ActionGrant{{AccountID: a.ID, Action: scope.ActionManage}}}, HealthFilter{}},
		{"deleted account", scope.Grants{Read: []scope.ReadGrant{{AccountID: gone.ID, Families: allFamilies}}}, HealthFilter{}},
		{"unreadable account_id", scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}}, HealthFilter{AccountID: b.ID}},
	}
	for _, tc := range empty {
		t.Run(tc.name, func(t *testing.T) {
			items, total, planning := f.health(tc.grants, tc.filter)
			require.Empty(t, items)
			require.Empty(t, planning)
			require.Zero(t, total)
		})
	}

	items, total, planning := f.health(scope.Grants{Read: []scope.ReadGrant{{AccountID: a.ID, Families: allFamilies}}}, HealthFilter{})
	require.EqualValues(t, 1, total)
	require.Equal(t, a.ID, items[0].CloudAccountID)
	require.Len(t, planning, 1)
	require.Equal(t, a.ID, planning[0].CloudAccountID)

	_, total, planning = f.health(scope.System(), HealthFilter{})
	require.EqualValues(t, 2, total, "deleted accounts are hidden even from system scope")
	require.Len(t, planning, 2)
}

func TestSyncHealthTotalAcrossPages(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("health-page-a")
	b := f.account("health-page-b")
	base := time.Now().Add(-time.Hour)
	for _, acct := range []*models.CloudAccount{a, b} {
		for _, rt := range []string{"instance", "network", "database"} {
			f.run(acct, runSpec{rt: rt, started: base, status: "success", seen: 1})
		}
	}
	g := scope.Grants{Read: []scope.ReadGrant{{AccountID: b.ID, Families: allFamilies}, {AccountID: a.ID, Families: allFamilies}}}
	seen := map[string]bool{}
	var order []string
	for page := 1; page <= 3; page++ {
		items, total, _ := f.health(g, HealthFilter{Page: page, Size: 2})
		require.EqualValues(t, 6, total)
		require.Len(t, items, 2)
		for _, it := range items {
			k := it.CloudAccountName + "/" + it.ResourceType
			require.False(t, seen[k])
			seen[k] = true
			order = append(order, k)
		}
	}
	require.Equal(t, []string{
		"health-page-a/database", "health-page-a/instance", "health-page-a/network",
		"health-page-b/database", "health-page-b/instance", "health-page-b/network",
	}, order)
	items, total, _ := f.health(g, HealthFilter{Page: 4, Size: 2})
	require.EqualValues(t, 6, total)
	require.Empty(t, items)
}
