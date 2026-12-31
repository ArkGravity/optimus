package runs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

type Repo struct {
	db          *gorm.DB
	legacyBound time.Duration
	// clock, when set, replaces the database clock in Now (tests).
	clock func(context.Context) (time.Time, error)
}

var ErrRunNotRunning = errors.New("sync run is missing or no longer running")

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

// List returns runs of live accounts that g reads in whole. Runs reveal an
// account's sync activity across all families, so partial-grant holders and
// action-only holders see none; their empty page carries the database clock
// as as_of without any data query. Otherwise the count and the page are read
// in one read-only REPEATABLE READ transaction with one bound as_of, so the
// total matches the page and every derived state uses the same instant.
//
// Both paths return the requested page with Focused unset. A requested focus
// replaces it: the focused run's page with Focused true, or page 1 with
// Focused false when the run is not in the scoped, filtered list (purged,
// out of scope, filtered out, in another round). The early return never
// finds the run, so it answers page 1 and false without any run SQL.
func (r *Repo) List(ctx context.Context, g scope.Grants, filter ListFilter) (*ListPage, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("r.cloud_account_id")
	if readable == "FALSE" {
		now, err := r.Now(ctx)
		if err != nil {
			return nil, err
		}
		page := &ListPage{Items: []Summary{}, AsOf: now, Page: filter.Page}
		if filter.HasFocus {
			page.Page, page.Focused = 1, new(bool)
		}
		return page, nil
	}
	var page *ListPage
	asOf, err := r.readTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		var err error
		page, err = r.list(tx, readable, readableArgs, filter, atValue(asOf))
		return err
	})
	if err != nil {
		return nil, err
	}
	page.AsOf = asOf
	return page, nil
}

// listBase is the scoped, filtered relation every list statement starts
// from; each call builds a fresh statement on db.
func listBase(db *gorm.DB, readable string, readableArgs []any, filter ListFilter) *gorm.DB {
	query := db.Table("assets_sync_runs AS r").
		Joins("JOIN cloud_accounts ON cloud_accounts.id = r.cloud_account_id AND cloud_accounts.deleted_at IS NULL").
		Where(readable, readableArgs...)
	if filter.Provider != "" {
		query = query.Where("r.provider = ?", filter.Provider)
	}
	if filter.LocationType != "" {
		query = query.Where("r.location_type = ?", filter.LocationType)
	}
	if filter.Location != "" {
		query = query.Where("r.location = ?", filter.Location)
	}
	if filter.AccountID != 0 {
		query = query.Where("r.cloud_account_id = ?", filter.AccountID)
	}
	if filter.ResourceType != "" {
		query = query.Where("r.resource_type = ?", filter.ResourceType)
	}
	if filter.Status != "" {
		query = query.Where("r.status = ?", filter.Status)
	}
	if filter.StartedAfter != nil {
		query = query.Where("r.started_at >= ?", *filter.StartedAfter)
	}
	if filter.HasRoundID {
		// The id must name a planning head (zero never does); it shares the account of r, so it
		// is visible exactly when r is.
		query = query.Where(`(r.id = ? OR r.parent_run_id = ?) AND EXISTS (
  SELECT 1 FROM assets_sync_runs h WHERE h.id = ? AND h.resource_type = 'planning'
    AND h.parent_run_id IS NULL AND h.cloud_account_id = r.cloud_account_id)`, filter.RoundID, filter.RoundID, filter.RoundID)
	}
	return query
}

// focusTarget is the display-order key of a focused run.
type focusTarget struct {
	StartedAt time.Time `gorm:"column:started_at"`
	ID        uint64    `gorm:"column:id"`
}

// list reads the total, the focus position when requested, and the page, as
// independent statements over listBase inside the caller's transaction.
// Display order is started_at DESC, id DESC, so the rows ahead of a run are
// those with a greater (started_at, id).
func (r *Repo) list(db *gorm.DB, readable string, readableArgs []any, filter ListFilter, at sqlAt) (*ListPage, error) {
	base := func() *gorm.DB { return listBase(db, readable, readableArgs, filter) }
	page := &ListPage{Items: []Summary{}, Page: filter.Page}

	if err := base().Count(&page.Total).Error; err != nil {
		return nil, err
	}

	if filter.HasFocus {
		var targets []focusTarget
		if err := base().Select("r.started_at, r.id").Where("r.id = ?", filter.FocusRun).Limit(1).Scan(&targets).Error; err != nil {
			return nil, err
		}
		found := len(targets) == 1
		page.Page, page.Focused = 1, &found
		if found {
			var ahead int64
			if err := base().Where("(r.started_at, r.id) > (?, ?)", targets[0].StartedAt, targets[0].ID).Count(&ahead).Error; err != nil {
				return nil, err
			}
			page.Page = int(ahead/int64(filter.Size)) + 1
		}
	}

	state, stateArgs := r.runStateSQL("r", at)
	var rows []runRow
	err := base().
		Select("r.*, cloud_accounts.name AS cloud_account_name, "+state+" AS state", stateArgs...).
		Order("r.started_at DESC, r.id DESC").
		Offset((page.Page - 1) * filter.Size).
		Limit(filter.Size).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	page.Items = make([]Summary, len(rows))
	for i := range rows {
		page.Items[i] = rows[i].summary()
	}
	return page, nil
}

// runRow is a run as scanned with its account name and derived state.
type runRow struct {
	models.AssetsSyncRun
	CloudAccountName string `gorm:"column:cloud_account_name"`
	State            string `gorm:"column:state"`
}

func (row runRow) summary() Summary {
	return Summary{
		ID: row.ID, ParentRunID: row.ParentRunID, CloudAccountID: row.CloudAccountID, CloudAccountName: row.CloudAccountName,
		Provider: row.Provider, LocationType: row.LocationType, Location: row.Location, ScopeRevision: row.ScopeRevision,
		Region: row.Region, ResourceType: row.ResourceType, StartedAt: row.StartedAt,
		FinishedAt: row.FinishedAt, Status: row.Status, State: row.State, ItemsSeen: row.ItemsSeen,
		ItemsSoftDeleted: row.ItemsSoftDeleted, Error: row.Error, ErrorCode: row.ErrorCode,
		Trigger: row.Trigger, TriggeredByUserID: row.TriggeredByUserID,
	}
}

// UnitRequest admits one unit attempt under a planning head.
type UnitRequest struct {
	ParentRunID, CloudAccountID                                 uint64
	Provider                                                    string
	ScopeRevision                                               int64
	ResourceType, LocationType, Location, Region, Zone, Trigger string
	TriggeredByUserID                                           *uint64
}

// UnitRun is the admitted attempt. StartedAt is DB time at microsecond
// precision and is the unit's sweep time.
type UnitRun struct {
	ID        uint64
	Attempt   int64
	StartedAt time.Time
	ExpiresAt *time.Time
}

var ErrAdmissionRefused = errors.New("round head refused the unit")

// errPlanNotVisible: the re-run still could not see the head's plan row.
var errPlanNotVisible = errors.New("round plan not visible after head lock")

// admitRow is one admission attempt's result: the inserted child, or NULL
// columns and whether the locked head's plan row was invisible.
type admitRow struct {
	ID        *uint64
	Attempt   *int64
	StartedAt *time.Time
	ExpiresAt *time.Time
	StalePlan bool
}

// InsertUnit admits a unit run in one statement: the attempt token comes from
// the sequence, the sweep time from the DB clock and the expiry from the head.
// The head is locked FOR SHARE first (conflicting with the closure's FOR
// UPDATE and with the plan attach UPDATE), and no row is written unless,
// evaluated on the locked head row, the head is a successful, open,
// unexpired planning head of the same account, provider and scope revision
// whose effective plan (plan row, else inline plan) names this unit. A
// second child for the same identity is refused by the partial unique index.
//
// Ruling 3 (a spec clarification awaiting operator sign-off: the spec says
// the head's FOR UPDATE; what it requires is that membership is evaluated
// against the head as it stands after the lock wait). Under READ COMMITTED
// a statement that waited on the lock sees the head's new plan_id, which
// may name a plan row the statement's snapshot cannot see (committed after
// the snapshot by the attaching transaction, or by another planner whose
// row it reused), so the plan reads NULL
// and nothing is admitted; the statement then reports stale_plan. A stale
// attempt re-runs the whole locking statement once: the fresh snapshot sees
// the immutable plan row and rechecks every guard, so a closure or expiry
// committed in between still wins. A second stale attempt is an error, not
// a refusal.
func (r *Repo) InsertUnit(ctx context.Context, req UnitRequest) (UnitRun, error) {
	element := unitspec.Element(unitspec.Unit{Provider: req.Provider, ResourceType: req.ResourceType, LocationType: req.LocationType, Location: req.Location, Region: req.Region, Zone: req.Zone})
	expired, expiredArgs := r.expiredSQL("e", "clock_timestamp()")
	args := []any{req.ParentRunID,
		req.CloudAccountID, req.Provider, req.LocationType, req.Location, req.ScopeRevision, req.Region, req.ResourceType,
		req.Trigger, req.TriggeredByUserID,
		req.CloudAccountID, req.Provider, req.ScopeRevision, element}
	args = append(args, expiredArgs...)
	stmt := `WITH h AS MATERIALIZED (
  SELECT id, resource_type, status, closed_at, expires_at, started_at, cloud_account_id, provider, scope_revision, ` + planColumnsSQL + `
  FROM assets_sync_runs WHERE id = ? FOR SHARE),
e AS MATERIALIZED (SELECT h.*, ` + effectivePlanSQL("h") + ` AS plan FROM h),
ins AS (INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type,
   status, trigger, triggered_by_user_id, parent_run_id, attempt, started_at, expires_at, round_version)
  SELECT ?, ?, ?, ?, ?, ?, ?, 'running', ?, ?, e.id,
         nextval('assets_sync_attempt_seq'), date_trunc('microseconds', clock_timestamp()), e.expires_at, 1
  FROM e
  WHERE e.resource_type = 'planning' AND e.status = 'success' AND e.closed_at IS NULL
    AND e.cloud_account_id = ? AND e.provider = ? AND e.scope_revision = ?
    AND ?::text = ANY(e.plan)
    AND NOT (` + expired + `)
  RETURNING id, attempt, started_at, expires_at)
SELECT ins.id, ins.attempt, ins.started_at, ins.expires_at,
       COALESCE((SELECT ` + stalePlanSQL("e", "plan") + ` FROM e), FALSE) AS stale_plan
FROM (SELECT 1) one LEFT JOIN ins ON TRUE`
	for attempt := 1; ; attempt++ {
		var rows []admitRow
		err := r.db.WithContext(ctx).Raw(stmt, args...).Scan(&rows).Error
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return UnitRun{}, ErrAdmissionRefused
			}
			return UnitRun{}, err
		}
		if len(rows) != 1 {
			return UnitRun{}, errors.New("admission returned no result row")
		}
		row := rows[0]
		if row.ID != nil {
			if row.Attempt == nil || row.StartedAt == nil {
				return UnitRun{}, errors.New("admission returned an incomplete row")
			}
			return UnitRun{ID: *row.ID, Attempt: *row.Attempt, StartedAt: *row.StartedAt, ExpiresAt: row.ExpiresAt}, nil
		}
		stale := row.StalePlan
		if insertUnitAttempt != nil {
			stale = insertUnitAttempt(attempt, stale)
		}
		if !stale {
			return UnitRun{}, ErrAdmissionRefused
		}
		if attempt == 2 {
			return UnitRun{}, errPlanNotVisible
		}
	}
}

// PlanningRequest opens a round. Timeout is the writer's own account timeout.
type PlanningRequest struct {
	CloudAccountID    uint64
	Provider          string
	ScopeRevision     int64
	Trigger           string
	TriggeredByUserID *uint64
	Timeout           time.Duration
}

// Head is a round head as written: both times are DB values.
type Head struct {
	ID                   uint64
	StartedAt, ExpiresAt time.Time
}

// InsertPlanning inserts a running planning head. started_at and expires_at
// come from one DB instant: expires_at = started_at + Timeout + ExpiryMargin.
func (r *Repo) InsertPlanning(ctx context.Context, req PlanningRequest) (Head, error) {
	if req.Timeout <= 0 {
		return Head{}, errors.New("planning timeout must be positive")
	}
	var rows []Head
	err := r.db.WithContext(ctx).Raw(`WITH now AS (SELECT clock_timestamp() AS t)
INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type,
   status, trigger, triggered_by_user_id, started_at, expires_at, round_version)
SELECT ?, ?, 'global', 'global', ?, '', 'planning', 'running', ?, ?, now.t, now.t + make_interval(secs => ?), 1
FROM now
RETURNING id, started_at, expires_at`,
		req.CloudAccountID, req.Provider, req.ScopeRevision, req.Trigger, req.TriggeredByUserID, (req.Timeout + ExpiryMargin).Seconds()).Scan(&rows).Error
	if err != nil {
		return Head{}, err
	}
	if len(rows) != 1 {
		return Head{}, errors.New("planning head not returned")
	}
	return rows[0], nil
}

// FinishUnitFailed finalises a unit run as failed under the expiry
// precedence; the attempt is verified under the row lock.
func (r *Repo) FinishUnitFailed(ctx context.Context, runID uint64, attempt int64, req FinishRequest) (Outcome, error) {
	var outcome Outcome
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		outcome, err = r.finishFailedTx(tx, runID, &attempt, false, req)
		return err
	})
	return outcome, err
}

// FinishPlanningFailed finalises a planning head as failed and closes it
// 'planning_failed' in the same statement, or interrupts it and closes it
// 'expired' when it has expired.
func (r *Repo) FinishPlanningFailed(ctx context.Context, headID uint64, req FinishRequest) (Outcome, error) {
	var outcome Outcome
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		outcome, err = r.finishFailedTx(tx, headID, nil, true, req)
		return err
	})
	return outcome, err
}

// planSavepoint is the planner's savepoint, taken once before the first
// plan attempt; ROLLBACK TO keeps it, so later attempts reuse it.
const planSavepoint = "round_plan"

// FinishPlanningSuccessTx records planning success inside the caller's
// transaction (the identity pin's): the head references the deduplicated
// plan row of the canonical plan, which is created or reused by
// get-or-create (getOrCreatePlanTx). A reused row is locked FOR KEY SHARE
// and its units are compared with the canonical plan (ErrPlanHashMismatch
// on a difference); the lock is held through the attachment
// (attachPlanTx) and until the caller commits, so a prune cannot delete the
// row in between.
//
// Lock order: account (the pin), running head (FOR UPDATE here), plan row.
// Prune locks only closed heads and unreferenced plans (SKIP LOCKED), so
// planning never waits on prune's head locks.
//
// Attempts (at most planAttempts in total) run under one savepoint, taken
// before the first with a checked Exec on the caller's transaction (the
// pinned driver's SavePoint/RollbackTo discard errors). A conflicting row
// gone before its lock (a prune) spends an attempt. A 23503 from either
// step (the row deleted before the head referenced it) rolls back to the
// savepoint with a checked ROLLBACK TO and spends an attempt; a failed
// ROLLBACK TO is returned at once. Any other error returns at once, so no
// further SQL is sent in an aborted transaction. Exhaustion is
// ErrPlanUnavailable.
//
// An expired head returns ErrRunInterrupted and a missing or terminal one
// ErrRunNotRunning; neither attaches anything, and the caller's rollback
// undoes the pin and any created plan, while its failure path records the
// outcome.
func (r *Repo) FinishPlanningSuccessTx(ctx context.Context, tx *gorm.DB, headID uint64, planned []string) error {
	canonical, err := CanonicalPlan(planned)
	if err != nil {
		return err
	}
	hash := PlanHash(canonical)
	db := tx.WithContext(ctx)
	locked, ok, err := lockRunTx(db, headID)
	if err != nil {
		return err
	}
	if !ok || locked.ResourceType != "planning" || locked.Status != "running" {
		return ErrRunNotRunning
	}
	if err := db.Exec("SAVEPOINT " + planSavepoint).Error; err != nil {
		return err
	}
	for attempt := 1; attempt <= planAttempts; attempt++ {
		planID, found, err := getOrCreatePlanTx(db, canonical, hash)
		if err == nil && !found {
			continue
		}
		if err == nil {
			err = r.attachPlanTx(db, headID, planID)
		}
		if err == nil {
			if afterGuardedUpdate != nil {
				afterGuardedUpdate(headID)
			}
			return nil
		}
		if !isForeignKeyViolation(err) {
			return err
		}
		if err := db.Exec("ROLLBACK TO SAVEPOINT " + planSavepoint).Error; err != nil {
			return err
		}
	}
	return ErrPlanUnavailable
}

type FinishRequest struct {
	Status           string
	ItemsSeen        int32
	ItemsSoftDeleted int32
	Error            string
	ErrorCode        int32
}

// FinishUnitSuccessTx records unit success inside the caller's publish
// transaction, after the snapshot and the fence advance. It locks the run row
// and then decides: missing or terminal → ErrRunNotRunning; expired at
// clock_timestamp() after the lock → ErrRunInterrupted (expiry outranks the
// attempt check, spec N2); another attempt → ErrAttemptMismatch; otherwise
// success with the counts, exactly one row. No error path writes anything, so
// the caller's rollback discards the snapshot and its failure path records
// the outcome. The success is durable only when the caller commits.
//
// The guarded update runs right after the lock and carries both guards
// (attempt, not expired at its own clock_timestamp()), so the common path is
// two statements; only a refused update reads expiry again to classify the
// refusal, expiry first. Measured in tests/perf (settlement < 1 ms). Because
// expiry is read after the refused update, an attempt mismatch whose expiry
// passes between the update and that read reports ErrRunInterrupted rather
// than ErrAttemptMismatch; expiry outranks the attempt check either way (N2)
// and neither outcome writes anything.
func (r *Repo) FinishUnitSuccessTx(ctx context.Context, tx *gorm.DB, runID uint64, attempt int64, seen, softDeleted int32) error {
	db := tx.WithContext(ctx)
	locked, ok, err := lockRunTx(db, runID)
	if err != nil {
		return err
	}
	if !ok || locked.ResourceType == "planning" || locked.Status != "running" {
		return ErrRunNotRunning
	}
	expired, args := r.expiredSQL("r", "clock_timestamp()")
	result := db.Exec(`UPDATE assets_sync_runs r
SET status = 'success', finished_at = clock_timestamp(), items_seen = ?, items_softdeleted = ?
WHERE r.id = ? AND r.status = 'running' AND r.attempt = ? AND NOT (`+expired+`)`,
		append([]any{seen, softDeleted, runID, attempt}, args...)...)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		// Locked and running: only expiry or another attempt refuses the
		// update. Expiry outranks the attempt check.
		var isExpired []bool
		if err := db.Raw(`SELECT `+expired+` FROM assets_sync_runs r WHERE r.id = ?`, append(args, runID)...).Scan(&isExpired).Error; err != nil {
			return err
		}
		if len(isExpired) == 1 && !isExpired[0] && (locked.Attempt == nil || *locked.Attempt != attempt) {
			return ErrAttemptMismatch
		}
		return ErrRunInterrupted
	}
	if afterGuardedUpdate != nil {
		afterGuardedUpdate(runID)
	}
	return nil
}

// PruneBatch is the most roots one prune transaction deletes.
const PruneBatch = 500

// pruneBatchDeleted is a test seam, nil in production, called after each
// non-empty prune batch with its branch ("rounds", "legacy" or "plans").
var pruneBatchDeleted func(branch string, n int64)

// newerRoundHead finds a non-skipped round head admitted after round head h
// on the same account (rounds index, index-only).
const newerRoundHead = `SELECT 1 FROM assets_sync_runs n
      WHERE n.cloud_account_id = h.cloud_account_id AND n.resource_type = 'planning' AND n.parent_run_id IS NULL
        AND n.status <> 'skipped' AND n.round_version IS NOT NULL AND n.id > h.id`

// newerLegacyHead finds a non-skipped head that outranks legacy head l by
// admission order: any round head, or a newer legacy head.
const newerLegacyHead = `SELECT 1 FROM assets_sync_runs n
      WHERE n.cloud_account_id = l.cloud_account_id AND n.resource_type = 'planning' AND n.parent_run_id IS NULL
        AND n.status <> 'skipped' AND (n.round_version IS NOT NULL OR n.id > l.id)`

// Prune deletes whole rounds by their newest run, against a database cutoff
// (clock_timestamp() - retentionDays). Round branch: closed planning heads
// with no running child whose GREATEST(head.started_at,
// max(child.started_at)) is before the cutoff; their children go with them
// (ON DELETE CASCADE). Legacy branch: rows without round provenance
// (round_version IS NULL) started before the cutoff and not running. Open
// rounds, straddling rounds and round rows outside a closed root are kept;
// unit fences are never touched. Neither branch deletes an account's latest
// non-skipped planning head by admission order (the order LatestRoundsTx and
// the summary use), whatever its age: otherwise retention could promote an
// older, more successful head into the latest outcome. A skipped head never
// supersedes it. Each batch of PruneBatch roots is its own transaction
// with lock_timeout 2s. The count is roots and legacy rows deleted, not cascaded
// children or plans.
//
// Plans branch: after the heads and their children are gone, every call
// sweeps unreferenced plan rows (sweepPlansTx), PruneBatch per transaction,
// until a batch deletes nothing, is skipped or fails. The sweep is never
// derived from the heads this call deleted: it selects every plan no head
// references (NOT EXISTS), so plans left by an earlier skipped batch, or
// never referenced, go too, and a plan another account still references
// stays. Candidates are taken FOR UPDATE SKIP LOCKED, so a plan a planner
// has locked FOR KEY SHARE for reuse is skipped. The DELETE runs under a
// checked SAVEPOINT plan_sweep: a 23503 (a head referenced the row after
// the snapshot) or a 55P03 (the RESTRICT check waited on a locked head past
// lock_timeout) rolls back to it, ends the sweep and is not an error; a
// failed rollback or any other error is returned, with the committed round
// batches kept.
//
// Planning and prune cannot deadlock. The round branches lock only closed
// heads (SKIP LOCKED) and their children, never a planner's running head.
// The sweep never waits on a plan lock (SKIP LOCKED); its only possible
// wait is the RESTRICT check on head rows, bounded by lock_timeout and
// turned into a skipped batch. A planner (account → running head → plan)
// can wait on a plan row only while one sweep statement holds it, and then
// finds the row gone and spends a get-or-create attempt.
func (r *Repo) Prune(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	if r.db == nil {
		return 0, errors.New("sync run repository has no database")
	}
	// The rounds branch repeats the cutoff on h.started_at (implied by the
	// GREATEST condition) so the per-head child subquery runs only for heads
	// that started before the cutoff (measured in tests/perf).
	branches := []struct {
		name, sql string
		args      []any
	}{
		{"rounds", `WITH roots AS (
  SELECT h.id FROM assets_sync_runs h
  WHERE h.resource_type = 'planning' AND h.parent_run_id IS NULL AND h.closed_at IS NOT NULL AND h.round_version IS NOT NULL
    AND h.started_at < clock_timestamp() - make_interval(days => ?)
    AND NOT EXISTS (SELECT 1 FROM assets_sync_runs c WHERE c.parent_run_id = h.id AND c.status = 'running')
    AND GREATEST(h.started_at, (SELECT max(c.started_at) FROM assets_sync_runs c WHERE c.parent_run_id = h.id))
        < clock_timestamp() - make_interval(days => ?)
    AND (h.status = 'skipped' OR EXISTS (` + newerRoundHead + `))
  ORDER BY h.id LIMIT ? FOR UPDATE OF h SKIP LOCKED)
DELETE FROM assets_sync_runs d USING roots WHERE d.id = roots.id`, []any{retentionDays, retentionDays, PruneBatch}},
		{"legacy", `WITH old AS (
  SELECT l.id FROM assets_sync_runs l
  WHERE l.round_version IS NULL AND l.status <> 'running'
    AND l.started_at < clock_timestamp() - make_interval(days => ?)
    AND NOT (l.resource_type = 'planning' AND l.parent_run_id IS NULL AND l.status <> 'skipped'
      AND NOT EXISTS (` + newerLegacyHead + `))
  ORDER BY l.id LIMIT ? FOR UPDATE OF l SKIP LOCKED)
DELETE FROM assets_sync_runs d USING old WHERE d.id = old.id`, []any{retentionDays, PruneBatch}},
	}
	var total int64
	for _, branch := range branches {
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			// The roots are taken SKIP LOCKED, but the cascade locks their
			// children and could wait: lock_timeout bounds that, as in the
			// reaper.
			var n int64
			err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL lock_timeout = '2s'`).Error; err != nil {
					return err
				}
				result := tx.Exec(branch.sql, branch.args...)
				n = result.RowsAffected
				return result.Error
			})
			if err != nil {
				return total, err
			}
			if n == 0 {
				break
			}
			total += n
			if pruneBatchDeleted != nil {
				pruneBatchDeleted(branch.name, n)
			}
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n int64
		var skipped bool
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			n, skipped, err = sweepPlansTx(tx)
			return err
		})
		if err != nil {
			return total, err
		}
		if n > 0 && pruneBatchDeleted != nil {
			pruneBatchDeleted("plans", n)
		}
		if n == 0 || skipped {
			return total, nil
		}
	}
}
