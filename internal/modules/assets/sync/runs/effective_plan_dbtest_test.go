//go:build dbtest

package runs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
)

const (
	parityDB  = "database/region/us-east-1/us-east-1"
	parityNet = "network/region/us-east-1/us-east-1"
	paritySG  = "security_group/region/us-east-1/us-east-1"
)

// parityPlan is the three-unit plan of every parity shape (canonical order).
var parityPlan = []string{parityDB, elemUSEast, parityNet}

// planLayout is how a head stores its plan: inline planned_units (the
// preserved pre-PR-4 regression fixture) or a shared assets_sync_plans row.
type planLayout string

const (
	layoutInline planLayout = "inline"
	layoutPlanID planLayout = "plan_id"
)

var planLayouts = []planLayout{layoutInline, layoutPlanID}

// sharedPlan returns the plan row of units (canonical), inserting it when
// missing. It never updates a plan row.
func sharedPlan(t *testing.T, gdb *gorm.DB, units []string) uint64 {
	t.Helper()
	canonical, err := CanonicalPlan(units)
	require.NoError(t, err)
	require.Equal(t, units, canonical, "test plans are written in canonical order")
	hash := PlanHash(canonical)
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[] ON CONFLICT (plan_hash) DO NOTHING`,
		hash, models.StringArray(canonical)).Error)
	var id uint64
	var stored models.StringArray
	require.NoError(t, gdb.Raw(`SELECT id, units FROM assets_sync_plans WHERE plan_hash = ?`, hash).Row().Scan(&id, &stored))
	require.NotZero(t, id)
	require.Equal(t, models.StringArray(canonical), stored)
	return id
}

// attachPlan stores units on head id in layout l, by raw SQL.
func attachPlan(t *testing.T, gdb *gorm.DB, id uint64, l planLayout, units []string) {
	t.Helper()
	var res *gorm.DB
	switch l {
	case layoutInline:
		res = gdb.Exec(`UPDATE assets_sync_runs SET planned_units = ?::text[] WHERE id = ?`, models.StringArray(units), id)
	case layoutPlanID:
		res = gdb.Exec(`UPDATE assets_sync_runs SET plan_id = ? WHERE id = ?`, sharedPlan(t, gdb, units), id)
	default:
		t.Fatalf("unknown layout %q", l)
	}
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
}

// parityWorld is one database with an inline-layout account and a
// plan-ID-layout account; f.account is switched by use.
type parityWorld struct {
	f        *expiryFixture
	accounts map[planLayout]*models.CloudAccount
}

func newParityWorld(t *testing.T) *parityWorld {
	f := newExpiryFixture(t)
	inline := f.account
	planID := f.newAccount("parity-plan-id")
	f.account = inline
	return &parityWorld{f: f, accounts: map[planLayout]*models.CloudAccount{layoutInline: inline, layoutPlanID: planID}}
}

func (w *parityWorld) use(l planLayout) *expiryFixture {
	w.f.account = w.accounts[l]
	return w.f
}

// openHead inserts a successful, open, unexpired round head of l's account
// whose plan is stored in layout l.
func (w *parityWorld) openHead(l planLayout, units []string) uint64 {
	f := w.use(l)
	now := time.Now()
	expires := now.Add(15 * time.Minute)
	id := f.roundRow(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		FinishedAt: &now, ExpiresAt: &expires})
	attachPlan(f.t, f.gdb, id, l, units)
	return id
}

const parityFailedCode = 10002

// build seeds shape on l's account and returns its head. Children are
// identical across layouts.
func (w *parityWorld) build(shape string, l planLayout) uint64 {
	f := w.use(l)
	t := f.t
	switch shape {
	case "closed_completed":
		head := w.openHead(l, parityPlan)
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "success", 2, 0)
		f.childFor(head, parityNet, "success", 0, 0)
		require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET closed_at = clock_timestamp(), close_reason = 'completed',
  final_planned = 3, final_succeeded = 3, final_empty = 1, final_failed = 0, final_interrupted = 0, final_omitted = 0 WHERE id = ?`, head).Error)
		return head
	case "closed_running_child":
		head := w.openHead(l, parityPlan)
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "running", 0, 0)
		require.NoError(t, f.gdb.Exec(`UPDATE assets_sync_runs SET closed_at = clock_timestamp(), close_reason = 'stopped_error' WHERE id = ?`, head).Error)
		return head
	case "open_settled":
		head := w.openHead(l, parityPlan)
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "success", 0, 0)
		f.childFor(head, parityNet, "failed", 0, parityFailedCode)
		return head
	case "open_incomplete", "open_pending":
		head := w.openHead(l, parityPlan)
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "success", 2, 0)
		return head
	case "expired_open":
		head := w.openHead(l, parityPlan)
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "failed", 0, parityFailedCode)
		f.expire(head)
		return head
	case "stray":
		head := w.openHead(l, []string{parityDB, elemUSEast})
		f.childFor(head, parityDB, "success", 5, 0)
		f.childFor(head, elemUSEast, "success", 2, 0)
		f.childFor(head, parityNet, "success", 1, 0)
		return head
	}
	t.Fatalf("unknown shape %q", shape)
	return 0
}

// parityView is the stable part of a round read: no IDs, times or account.
type parityView struct {
	State, CloseReason string
	// Counts: planned, succeeded, empty, failed, running, interrupted,
	// pending, omitted.
	Counts    [8]int64
	Units     []string // identity|state, in plan order
	Unplanned []string // resource_type/location of each unplanned run
}

func itemView(it RoundItem) parityView {
	v := parityView{State: it.State, Counts: [8]int64{it.Planned, it.Succeeded, it.Empty, it.Failed, it.Running, it.Interrupted, it.Pending, it.Omitted}}
	if it.CloseReason != nil {
		v.CloseReason = *it.CloseReason
	}
	return v
}

func detailView(d *RoundDetail) parityView {
	v := itemView(d.RoundItem)
	v.Units, v.Unplanned = []string{}, []string{}
	for _, u := range d.Units {
		v.Units = append(v.Units, u.Identity+"|"+u.State)
	}
	for _, s := range d.UnplannedRuns {
		v.Unplanned = append(v.Unplanned, s.ResourceType+"/"+s.Location)
	}
	return v
}

// pageViews reads Rounds for l's account with q and renders its items.
func (w *parityWorld) pageViews(l planLayout, q RoundsQuery) []parityView {
	acc := w.accounts[l]
	q.AccountID = acc.ID
	page := w.f.rounds(wholeGrant(acc.ID), q)
	out := []parityView{}
	for _, it := range page.Items {
		out = append(out, itemView(it))
	}
	return out
}

// summaryView is the summary without its time fields.
func (w *parityWorld) summaryView(l planLayout) RoundSummary {
	s := *w.f.summary(wholeGrant(w.accounts[l].ID), "")
	s.AsOf, s.NewestCompleteAt, s.OldestCompleteAt = time.Time{}, nil, nil
	return s
}

// twins runs read on both layouts, requires each to equal want, then the
// two to equal each other.
func twins[T any](t *testing.T, want T, read func(l planLayout) T) {
	t.Helper()
	got := map[planLayout]T{}
	for _, l := range planLayouts {
		got[l] = read(l)
		require.Equal(t, want, got[l], "%s twin against its explicit expectation", l)
	}
	require.Equal(t, got[layoutInline], got[layoutPlanID], "inline and plan-ID twins")
}

func units(pairs ...string) []string { return pairs }

func TestEffectivePlanParity(t *testing.T) {
	ctx := context.Background()
	const (
		uDB   = "database/region/us-east-1"
		uInst = "instance/region/us-east-1"
		uNet  = "network/region/us-east-1"
	)
	completed := parityView{State: RoundStateComplete, CloseReason: CloseCompleted, Counts: [8]int64{3, 3, 1, 0, 0, 0, 0, 0},
		Units: units(uDB+"|ok", uInst+"|ok", uNet+"|empty"), Unplanned: []string{}}
	running := parityView{State: RoundStatePartial, CloseReason: CloseStoppedError, Counts: [8]int64{3, 1, 0, 0, 1, 0, 0, 1},
		Units: units(uDB+"|ok", uInst+"|running", uNet+"|omitted"), Unplanned: []string{}}

	t.Run("closed_completed", func(t *testing.T) {
		w := newParityWorld(t)
		heads := map[planLayout]uint64{}
		for _, l := range planLayouts {
			heads[l] = w.build("closed_completed", l)
		}
		twins(t, completed, func(l planLayout) parityView { return detailView(w.f.round(heads[l])) })
		listed := completed
		listed.Units, listed.Unplanned = nil, nil
		twins(t, []parityView{listed}, func(l planLayout) []parityView { return w.pageViews(l, RoundsQuery{State: RoundStateComplete}) })
		twins(t, []int32{3, 3, 1, 0, 0, 0}, func(l planLayout) []int32 { return w.f.finalCounts(heads[l]) })
	})

	t.Run("closed_running_child", func(t *testing.T) {
		w := newParityWorld(t)
		heads := map[planLayout]uint64{}
		for _, l := range planLayouts {
			heads[l] = w.build("closed_running_child", l)
		}
		twins(t, running, func(l planLayout) parityView { return detailView(w.f.round(heads[l])) })
		listed := running
		listed.Units, listed.Unplanned = nil, nil
		twins(t, []parityView{listed}, func(l planLayout) []parityView { return w.pageViews(l, RoundsQuery{}) })
		twins(t, RoundSummary{Accounts: 1, Partial: 1}, func(l planLayout) RoundSummary { return w.summaryView(l) })
		twins(t, []int32(nil), func(l planLayout) []int32 { return w.f.finalCounts(heads[l]) })
	})

	t.Run("open_settled", func(t *testing.T) {
		w := newParityWorld(t)
		twins(t, OutcomeApplied, func(l planLayout) Outcome {
			head := w.build("open_settled", l)
			outcome, err := w.f.repo.CloseRound(ctx, head, StopNone)
			require.NoError(t, err)
			require.Equal(t, []int32{3, 2, 1, 1, 0, 0}, w.f.finalCounts(head))
			require.Equal(t, CloseCompleted, *w.f.row(head).CloseReason)
			return outcome
		})
	})

	t.Run("open_incomplete", func(t *testing.T) {
		w := newParityWorld(t)
		twins(t, OutcomeDeferred, func(l planLayout) Outcome {
			head := w.build("open_incomplete", l)
			before := w.f.rowText(head)
			outcome, err := w.f.repo.CloseRound(ctx, head, StopNone)
			require.NoError(t, err)
			require.Equal(t, before, w.f.rowText(head), "a deferred closure writes nothing")
			return outcome
		})
	})

	t.Run("open_pending", func(t *testing.T) {
		w := newParityWorld(t)
		twins(t, [2]int64{3, 3}, func(l planLayout) [2]int64 {
			head := w.build("open_pending", l)
			f := w.use(l)
			req := f.unitRequest(Head{ID: head}, "us-east-1")
			req.ResourceType = "network"
			run, err := f.repo.InsertUnit(ctx, req)
			require.NoError(t, err)
			require.Equal(t, head, *f.row(run.ID).ParentRunID)
			admitted := f.children(head)
			unplanned := req
			unplanned.ResourceType = "security_group"
			_, err = f.repo.InsertUnit(ctx, unplanned)
			require.ErrorIs(t, err, ErrAdmissionRefused)
			return [2]int64{admitted, f.children(head)}
		})
	})

	t.Run("expired_open", func(t *testing.T) {
		w := newParityWorld(t)
		heads := map[planLayout]uint64{}
		for _, l := range planLayouts {
			heads[l] = w.build("expired_open", l)
		}
		require.Equal(t, ReapResult{Heads: 2}, w.f.reap())
		twins(t, []int32{3, 1, 0, 1, 0, 1}, func(l planLayout) []int32 {
			row := w.f.row(heads[l])
			require.Equal(t, CloseExpired, *row.CloseReason)
			require.Equal(t, "success", row.Status)
			return w.f.finalCounts(heads[l])
		})
	})

	t.Run("stray", func(t *testing.T) {
		w := newParityWorld(t)
		heads := map[planLayout]uint64{}
		for _, l := range planLayouts {
			heads[l] = w.build("stray", l)
		}
		want := parityView{State: RoundStateRunning, Counts: [8]int64{2, 2, 0, 0, 0, 0, 0, 0},
			Units: units(uDB+"|ok", uInst+"|ok"), Unplanned: []string{"network/us-east-1"}}
		twins(t, want, func(l planLayout) parityView { return detailView(w.f.round(heads[l])) })
	})

	// Heads without a plan have no storage twin: both columns stay NULL and
	// they close with zero final counts.
	t.Run("planless", func(t *testing.T) {
		f := newExpiryFixture(t)
		failed := f.planning(15 * time.Minute)
		outcome, err := f.repo.FinishPlanningFailed(ctx, failed.ID, FinishRequest{Status: "failed", Error: "planning failed", ErrorCode: 43208})
		require.NoError(t, err)
		require.Equal(t, OutcomeApplied, outcome)
		skipped := f.skipHead()
		for id, state := range map[uint64]string{failed.ID: RoundStatePlanningFailed, skipped: RoundStateSkipped} {
			var stored struct{ Inline, PlanID bool }
			require.NoError(t, f.gdb.Raw(`SELECT planned_units IS NOT NULL AS inline, plan_id IS NOT NULL AS plan_id FROM assets_sync_runs WHERE id = ?`, id).Scan(&stored).Error)
			require.False(t, stored.Inline)
			require.False(t, stored.PlanID)
			require.Equal(t, []int32{0, 0, 0, 0, 0, 0}, f.finalCounts(id))
			first := detailView(f.round(id))
			require.Equal(t, state, first.State)
			require.Equal(t, [8]int64{}, first.Counts)
			require.Empty(t, first.Units)
			require.Equal(t, first, detailView(f.round(id)), "the read is unchanged")
		}
	})
}

// TestEffectivePlanInFlightUpgrade is Review Focus 1: a round open at head 29
// (inline plan) keeps admitting and is closed by the reaper after 00030
// moves its plan into assets_sync_plans.
func TestEffectivePlanInFlightUpgrade(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "..", "..", "..", "migrations")
	sqlDB := rawDatabase(t)
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.UpTo(sqlDB, dir, 29))

	var keyID, accountID uint64
	var revision int64
	require.NoError(t, sqlDB.QueryRow(`INSERT INTO credentials_cloud_keys(name,provider,access_key_id_enc,secret_access_key_enc) VALUES ('inflight','aws',$1,$2) RETURNING id`,
		[]byte{0, 1}, []byte{1, 0}).Scan(&keyID))
	require.NoError(t, sqlDB.QueryRow(`INSERT INTO cloud_accounts(name,provider,cloudkey_id,enabled_regions) VALUES ('inflight','aws',$1,ARRAY['region-a']) RETURNING id, scope_revision`,
		keyID).Scan(&accountID, &revision))
	plan := []string{"database/region/region-a/region-a", "instance/region/region-a/region-a", "network/region/region-a/region-a",
		"security_group/region/region-a/region-a", "subnet/region/region-a/region-a"}
	var head uint64
	require.NoError(t, sqlDB.QueryRow(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   started_at, finished_at, expires_at, round_version, planned_units)
VALUES ($1, 'aws', 'global', 'global', $2, '', 'planning', 'success', 'cron', now(), now(), now() + interval '1 hour', 1, $3::text[])
RETURNING id`, accountID, revision, models.StringArray(plan)).Scan(&head))
	child := func(resourceType, status string, items int) uint64 {
		var id uint64
		require.NoError(t, sqlDB.QueryRow(`INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type, status, trigger,
   parent_run_id, attempt, started_at, finished_at, expires_at, round_version, items_seen)
VALUES ($1, 'aws', 'region', 'region-a', $2, 'region-a', $3, $4::text, 'cron', $5, nextval('assets_sync_attempt_seq'), now(),
  CASE WHEN $4::text = 'running' THEN NULL ELSE now() END, now() + interval '1 hour', 1, $6)
RETURNING id`, accountID, revision, resourceType, status, head, items).Scan(&id))
		return id
	}
	child("instance", "success", 4)
	child("network", "success", 2)
	running := child("database", "running", 0)

	require.NoError(t, goose.UpTo(sqlDB, dir, 30))
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	var stored struct {
		Inline bool
		PlanID *uint64
	}
	require.NoError(t, gdb.Raw(`SELECT planned_units IS NOT NULL AS inline, plan_id FROM assets_sync_runs WHERE id = ?`, head).Scan(&stored).Error)
	require.False(t, stored.Inline, "00030 moved the plan out of the head")
	require.NotNil(t, stored.PlanID)
	repo := NewRepo(gdb)

	admitted, err := repo.InsertUnit(ctx, UnitRequest{ParentRunID: head, CloudAccountID: accountID, Provider: "aws", ScopeRevision: revision,
		ResourceType: "security_group", LocationType: "region", Location: "region-a", Region: "region-a", Trigger: "cron"})
	require.NoError(t, err)
	var runningCount int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM assets_sync_runs WHERE parent_run_id = ? AND status = 'running'`, head).Scan(&runningCount).Error)
	require.EqualValues(t, 2, runningCount)

	require.NoError(t, gdb.Exec(`UPDATE assets_sync_runs SET expires_at = clock_timestamp() - interval '1 second' WHERE id IN ?`,
		[]uint64{head, running, admitted.ID}).Error)
	res, err := repo.ReapExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, ReapResult{Runs: 2, Heads: 1}, res)

	var closed struct {
		Status      string
		CloseReason *string
	}
	require.NoError(t, gdb.Raw(`SELECT status, close_reason FROM assets_sync_runs WHERE id = ?`, head).Scan(&closed).Error)
	require.Equal(t, "success", closed.Status)
	require.NotNil(t, closed.CloseReason)
	require.Equal(t, CloseExpired, *closed.CloseReason)
	f := &expiryFixture{t: t, gdb: gdb, repo: repo}
	got := f.finalCounts(head)
	require.Equal(t, []int32{5, 2, 0, 0, 2, 1}, got)
}

// rawDatabase returns an empty database (no migrations) on the test server:
// the shared server when configured, otherwise a sibling of a fresh
// container's database.
func rawDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := testServerDSN(t)
	raw, _ := db.StartSharedTestDatabase(t, dsn)
	return raw
}

func testServerDSN(t *testing.T) string {
	t.Helper()
	if dsn := os.Getenv("OPTIMUS_TEST_POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	d, ok := gdb.Dialector.(*postgres.Dialector)
	require.True(t, ok && d.DSN != "", "the container database exposes its DSN")
	return d.DSN
}

// admissionCall is one insertUnitAttempt observation.
type admissionCall struct {
	Attempt int
	Stale   bool
}

// recordAdmission installs the insertUnitAttempt seam; act, when set, runs
// first and may replace the flag.
func recordAdmission(t *testing.T, act func(attempt int, stale bool) bool) *[]admissionCall {
	t.Helper()
	calls := &[]admissionCall{}
	insertUnitAttempt = func(attempt int, stale bool) bool {
		*calls = append(*calls, admissionCall{attempt, stale})
		if act != nil {
			return act(attempt, stale)
		}
		return stale
	}
	t.Cleanup(func() { insertUnitAttempt = nil })
	return calls
}

// dedicatedRepo is a repository on one pinned connection, so the admission
// worker's backend PID is known (ruling Z20; a single sql.Conn is the
// one-connection pool).
func dedicatedRepo(t *testing.T, gdb *gorm.DB) (*Repo, int64) {
	t.Helper()
	pool, err := gdb.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	wdb, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	var pid int64
	require.NoError(t, wdb.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error)
	return NewRepo(wdb), pid
}

// planIDHead returns a committed, successful, open plan-ID head of units.
func (f *expiryFixture) planIDHead(units ...string) Head {
	f.t.Helper()
	head := f.planning(15 * time.Minute)
	plan := sharedPlan(f.t, f.gdb, units)
	require.NoError(f.t, f.gdb.Exec(`UPDATE assets_sync_runs SET status = 'success', finished_at = clock_timestamp(), plan_id = ? WHERE id = ?`, plan, head.ID).Error)
	return head
}

// attachRace runs one admission of us-east-1 while session P attaches a
// newly inserted plan to the running head under its row lock, committing
// only once the worker waits on P. It returns the admission's error.
func attachRace(t *testing.T, f *expiryFixture) (Head, error) {
	t.Helper()
	head := f.planning(15 * time.Minute)
	worker, workerPID := dedicatedRepo(t, f.gdb)

	p := f.gdb.Begin()
	require.NoError(t, p.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			p.Rollback()
		}
	})
	var pPID int64
	require.NoError(t, p.Raw(`SELECT pg_backend_pid()`).Scan(&pPID).Error)
	require.NotEqual(t, workerPID, pPID, "distinct sessions")
	canonical, err := CanonicalPlan([]string{elemUSEast})
	require.NoError(t, err)
	var plan uint64
	require.NoError(t, p.Raw(`INSERT INTO assets_sync_plans (plan_hash, units) SELECT ?::bytea, ?::text[] RETURNING id`,
		PlanHash(canonical), models.StringArray(canonical)).Scan(&plan).Error)
	res := p.Exec(`UPDATE assets_sync_runs SET status = 'success', finished_at = clock_timestamp(), plan_id = ? WHERE id = ? AND status = 'running'`, plan, head.ID)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)

	done := make(chan error, 1)
	joined := false
	go func() {
		_, err := worker.InsertUnit(context.Background(), f.unitRequest(head, "us-east-1"))
		done <- err
	}()
	// Join the worker on any failure: P's rollback releases it.
	t.Cleanup(func() {
		if !committed {
			p.Rollback()
		}
		if !joined {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		}
	})

	deadline := time.After(10 * time.Second)
	for blocked := false; !blocked; {
		var pollerPID int64
		require.NoError(t, f.gdb.Raw(`SELECT pg_backend_pid()`).Scan(&pollerPID).Error)
		require.NotEqual(t, workerPID, pollerPID)
		require.NotEqual(t, pPID, pollerPID)
		require.NoError(t, f.gdb.Raw(`SELECT pg_blocking_pids(?::int) @> ARRAY[?::int]`, workerPID, pPID).Scan(&blocked).Error)
		if blocked {
			break
		}
		select {
		case <-deadline:
			t.Fatal("admission worker never waited on the attaching session")
		case <-time.After(10 * time.Millisecond):
		}
	}
	require.NoError(t, p.Commit().Error)
	committed = true
	select {
	case err := <-done:
		joined = true
		return head, err
	case <-time.After(10 * time.Second):
		t.Fatal("admission worker did not return")
	}
	return head, nil
}

func TestInsertUnitAdmissionRetry(t *testing.T) {
	ctx := context.Background()

	t.Run("concurrent_attach", func(t *testing.T) {
		f := newExpiryFixture(t)
		calls := recordAdmission(t, nil)
		head, err := attachRace(t, f)
		require.NoError(t, err)
		require.Equal(t, []admissionCall{{1, true}}, *calls, "exactly one re-run")
		require.EqualValues(t, 1, f.children(head.ID))
	})

	// The seams below run on the worker goroutine: they report failures
	// with t.Errorf, never FailNow.
	between := func(t *testing.T, change string) {
		f := newExpiryFixture(t)
		calls := recordAdmission(t, func(attempt int, stale bool) bool {
			if attempt == 1 {
				if err := f.gdb.Exec(`UPDATE assets_sync_runs SET `+change+`
WHERE resource_type = 'planning' AND closed_at IS NULL AND cloud_account_id = ?`, f.account.ID).Error; err != nil {
					t.Errorf("change the head between attempts: %v", err)
				}
			}
			return stale
		})
		head, err := attachRace(t, f)
		require.ErrorIs(t, err, ErrAdmissionRefused)
		require.Equal(t, []admissionCall{{1, true}, {2, false}}, *calls)
		require.Zero(t, f.children(head.ID))
	}
	t.Run("closed_between", func(t *testing.T) {
		between(t, `closed_at = clock_timestamp(), close_reason = 'stopped_error'`)
	})
	t.Run("expired_between", func(t *testing.T) {
		between(t, `expires_at = clock_timestamp() - interval '1 second'`)
	})

	t.Run("repeated_stale", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planIDHead(elemUSEast)
		calls := recordAdmission(t, func(int, bool) bool { return true })
		_, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "eu-west-1"))
		require.Error(t, err)
		require.False(t, errors.Is(err, ErrAdmissionRefused))
		require.EqualError(t, err, "round plan not visible after head lock")
		require.Equal(t, []admissionCall{{1, false}, {2, false}}, *calls)
		require.Zero(t, f.children(head.ID))
	})

	t.Run("missing_head", func(t *testing.T) {
		f := newExpiryFixture(t)
		calls := recordAdmission(t, nil)
		req := f.unitRequest(Head{ID: 1 << 40}, "us-east-1")
		_, err := f.repo.InsertUnit(ctx, req)
		require.ErrorIs(t, err, ErrAdmissionRefused)
		require.Equal(t, []admissionCall{{1, false}}, *calls, "no re-run")
	})

	t.Run("unplanned", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planIDHead(elemUSEast)
		calls := recordAdmission(t, nil)
		_, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "eu-west-1"))
		require.ErrorIs(t, err, ErrAdmissionRefused)
		require.Equal(t, []admissionCall{{1, false}}, *calls)
		require.Zero(t, f.children(head.ID))
	})

	t.Run("duplicate", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planIDHead(elemUSEast)
		f.unit(head)
		recordAdmission(t, nil)
		_, err := f.repo.InsertUnit(ctx, f.unitRequest(head, "us-east-1"))
		require.ErrorIs(t, err, ErrAdmissionRefused)
		require.EqualValues(t, 1, f.children(head.ID))
	})

	// The seam sees only no-row attempts: an admitted plan-ID unit calls it
	// never.
	t.Run("admitted_without_seam_call", func(t *testing.T) {
		f := newExpiryFixture(t)
		head := f.planIDHead(elemUSEast)
		calls := recordAdmission(t, nil)
		f.unit(head)
		require.Empty(t, *calls)
		require.EqualValues(t, 1, f.children(head.ID))
	})
}
