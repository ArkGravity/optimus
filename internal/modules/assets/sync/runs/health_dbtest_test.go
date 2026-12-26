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
	page := f.healthPage(g, filter)
	return page.Items, page.Total, page.Planning
}

func (f *healthFixture) healthPage(g scope.Grants, filter HealthFilter) *HealthPage {
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.Size == 0 {
		filter.Size = 20
	}
	page, err := f.repo.Health(context.Background(), g, filter)
	require.NoError(f.t, err)
	require.NotNil(f.t, page.Items)
	require.NotNil(f.t, page.Planning)
	require.False(f.t, page.AsOf.IsZero())
	return page
}

// expiresIn sets a run's expires_at relative to the database clock.
func (f *healthFixture) expiresIn(id uint64, d time.Duration) time.Time {
	var at time.Time
	require.NoError(f.t, f.gdb.Raw(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() + make_interval(secs => ?) WHERE id = ? RETURNING expires_at`, d.Seconds(), id).Scan(&at).Error)
	return at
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
	// The account's latest planning head is retained whatever its age.
	require.Len(t, planning, 1)

	// Once a newer planning head exists, the old one is pruned too.
	f.run(a, runSpec{rt: "planning", started: time.Now(), status: "failed", errorCode: 43208})
	_, err = f.repo.Prune(context.Background(), 90)
	require.NoError(t, err)
	_, _, planning = f.health(scope.System(), HealthFilter{})
	require.Len(t, planning, 1)
	require.Equal(t, "failed", planning[0].Status)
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

func TestSyncHealthExpiryBoundary(t *testing.T) {
	f := newHealthFixture(t)
	var now time.Time
	require.NoError(t, f.gdb.Raw("SELECT clock_timestamp()").Scan(&now).Error)
	before := f.account("expiry-before")
	after := f.account("expiry-after")
	reaped := f.account("expiry-reaped")
	legacyIn := f.account("expiry-legacy-in")
	legacyOut := f.account("expiry-legacy-out")
	skipped := f.account("expiry-skipped")
	const interrupted = int32(43211)

	var beforeIDs []uint64
	for _, rt := range []string{"instance", "planning"} {
		beforeIDs = append(beforeIDs, f.run(before, runSpec{rt: rt, started: now, status: "running"}).ID)
		f.expiresIn(f.run(after, runSpec{rt: rt, started: now, status: "running"}).ID, -time.Second)
		f.run(reaped, runSpec{rt: rt, started: now, status: "failed", errorCode: interrupted})
		// Legacy rows (no expires_at) expire at started_at + sync_timeout + 5 min.
		const margin = 30 * time.Second
		f.run(legacyIn, runSpec{rt: rt, started: now.Add(-healthBound + margin), status: "running"})
		f.run(legacyOut, runSpec{rt: rt, started: now.Add(-healthBound - margin), status: "running"})
		f.run(skipped, runSpec{rt: rt, started: now.Add(-time.Minute), status: "success", seen: 1})
		f.run(skipped, runSpec{rt: rt, started: now, status: "skipped"})
	}
	// Set last, with headroom for a loaded -race runner before the read.
	var beforeExpiry time.Time
	for _, id := range beforeIDs {
		if at := f.expiresIn(id, 5*time.Second); beforeExpiry.IsZero() {
			beforeExpiry = at
		}
	}

	page := f.healthPage(scope.System(), HealthFilter{})
	require.True(t, page.AsOf.Before(beforeExpiry), "as_of %v must precede expiry %v", page.AsOf, beforeExpiry)
	want := map[uint64]string{before.ID: "running", after.ID: "interrupted", reaped.ID: "interrupted",
		legacyIn.ID: "running", legacyOut.ID: "interrupted", skipped.ID: "ok"}
	units := map[uint64]string{}
	for _, it := range page.Items {
		units[it.CloudAccountID] = it.State
	}
	require.Equal(t, want, units)
	want[skipped.ID] = "planned"
	plans := map[uint64]string{}
	for _, p := range page.Planning {
		plans[p.CloudAccountID] = p.State
		if p.CloudAccountID == reaped.ID {
			require.Equal(t, "failed", p.Status, "the raw status stays factual")
			require.NotNil(t, p.ErrorCode)
			require.EqualValues(t, interrupted, *p.ErrorCode)
		}
	}
	require.Equal(t, want, plans)

	_, total, _ := f.health(scope.System(), HealthFilter{State: "interrupted"})
	require.EqualValues(t, 3, total)
}

// One as_of per response: a head expiring between the page read and the
// planning read is running in both.
func TestSyncHealthExpiryBetweenReads(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("expiry-between")
	var now time.Time
	require.NoError(t, f.gdb.Raw("SELECT clock_timestamp()").Scan(&now).Error)
	unit := f.run(a, runSpec{rt: "instance", started: now, status: "running"})
	head := f.run(a, runSpec{rt: "planning", started: now, status: "running"})
	// The window leaves headroom before the first read; the seam sleeps past
	// it so the second read of the same request runs after the expiry.
	f.expiresIn(unit.ID, 3*time.Second)
	expiry := f.expiresIn(head.ID, 3*time.Second)
	healthBetweenReads = func() {
		var now time.Time
		require.NoError(t, f.gdb.Raw("SELECT clock_timestamp()").Scan(&now).Error)
		time.Sleep(expiry.Sub(now) + 500*time.Millisecond)
	}
	t.Cleanup(func() { healthBetweenReads = nil })
	page := f.healthPage(scope.System(), HealthFilter{})
	healthBetweenReads = nil
	require.True(t, page.AsOf.Before(expiry))
	require.Len(t, page.Items, 1)
	require.Equal(t, "running", page.Items[0].State)
	require.Len(t, page.Planning, 1)
	require.Equal(t, "running", page.Planning[0].State)

	// The next request derives at its own as_of.
	page = f.healthPage(scope.System(), HealthFilter{})
	require.Equal(t, "interrupted", page.Items[0].State)
	require.Equal(t, "interrupted", page.Planning[0].State)
}

// expires_at equal to as_of reads expired: interrupted in both health reads
// and in the run state (T10 minor 3).
func TestSyncHealthExpiryEqualsAsOf(t *testing.T) {
	f := newHealthFixture(t)
	a := f.account("expiry-equal")
	var now time.Time
	require.NoError(t, f.gdb.Raw("SELECT date_trunc('microseconds', clock_timestamp())").Scan(&now).Error)
	unit := f.run(a, runSpec{rt: "instance", started: now, status: "running"})
	head := f.run(a, runSpec{rt: "planning", started: now, status: "running"})
	// One instant for both rows (clock_timestamp() is evaluated per row).
	var at time.Time
	require.NoError(t, f.gdb.Raw(`SELECT date_trunc('microseconds', clock_timestamp()) + interval '1 hour'`).Scan(&at).Error)
	require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET expires_at = ? WHERE id IN (?, ?)`, at, unit.ID, head.ID).Error)
	accountSQL, accountArgs := "a.deleted_at IS NULL AND a.id = ?", []any{a.ID}
	for _, tc := range []struct {
		asOf time.Time
		want string
	}{{at.Add(-time.Microsecond), "running"}, {at, "interrupted"}} {
		items, _, err := f.repo.healthUnits(f.gdb, accountSQL, accountArgs, HealthFilter{Page: 1, Size: 20}, atValue(tc.asOf))
		require.NoError(t, err)
		require.Len(t, items, 1)
		require.Equal(t, tc.want, items[0].State, "unit at %v", tc.asOf)
		planning, err := f.repo.healthPlanning(f.gdb, accountSQL, accountArgs, atValue(tc.asOf))
		require.NoError(t, err)
		require.Len(t, planning, 1)
		require.Equal(t, tc.want, planning[0].State, "planning at %v", tc.asOf)
		state, args := f.repo.runStateSQL("r", atValue(tc.asOf))
		var got string
		require.NoError(t, f.gdb.Raw("SELECT "+state+" FROM assets_sync_runs r WHERE r.id = ?", append(args, unit.ID)...).Scan(&got).Error)
		require.Equal(t, tc.want, got, "run state at %v", tc.asOf)
	}
}
