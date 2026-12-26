package runs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// ErrRoundNotFound: the id is not a planning head the caller may read.
var ErrRoundNotFound = errors.New("sync round not found")

// roundsBetweenReads is a test seam called inside the rounds transaction after
// the count and before the page is read.
var roundsBetweenReads func()

type roundsRepository interface {
	Rounds(context.Context, scope.Grants, RoundsFilter) (*RoundsPage, error)
	Round(context.Context, scope.Grants, uint64) (*RoundDetail, error)
	RoundSummary(context.Context, scope.Grants, string) (*RoundSummary, error)
}

// Now returns the database clock (clock_timestamp()), or the injected clock
// when one is set. It is the as_of of responses that read no data.
func (r *Repo) Now(ctx context.Context) (time.Time, error) {
	if r.clock != nil {
		return r.clock(ctx)
	}
	var now time.Time
	err := r.db.WithContext(ctx).Raw(`SELECT clock_timestamp()`).Scan(&now).Error
	return now, err
}

// sqlBuf accumulates SQL text and its positional arguments together, so the
// placeholders of a composed statement stay in order.
type sqlBuf struct {
	b    strings.Builder
	args []any
	// at is the as_of roundsCTE rendered the statement with; roundsDerive
	// reads it from here, so the two always agree (an atClock derivation
	// needs the as_of CTE that only an atClock roundsCTE emits).
	at *sqlAt
}

func (s *sqlBuf) add(text string, args ...any) *sqlBuf {
	s.b.WriteString(text)
	s.args = append(s.args, args...)
	return s
}

func (s *sqlBuf) clone() *sqlBuf {
	c := &sqlBuf{args: append([]any{}, s.args...), at: s.at}
	c.b.WriteString(s.b.String())
	return c
}

// sqlAt is the as_of a statement derives at: a bound value, or the
// statement's own clock read once in an "as_of" CTE.
type sqlAt struct {
	expr string
	args []any
	cte  bool
}

// atValue binds asOf as a parameter.
func atValue(asOf time.Time) sqlAt { return sqlAt{expr: "?::timestamptz", args: []any{asOf}} }

// atClock reads clock_timestamp() once per statement, in a materialised CTE,
// so every reference in the statement sees the same instant.
var atClock = sqlAt{expr: "(SELECT t FROM as_of)", cte: true}

// roundsSource selects the heads a response may derive.
type roundsSource struct {
	readable     string
	readableArgs []any
	accountID    uint64
	accountIDs   []uint64 // when non-nil, only these accounts
	provider     string
	headID       uint64
	headIDs      []uint64 // when non-nil, only these heads
	skipped      bool     // include skipped heads
	latest       bool
	// stateScan selects the heads for the state filter's whole-history
	// scans without joining the accounts: the join would be planned from
	// the state predicate's tiny row estimate (measured in tests/perf).
	stateScan bool
}

// roundsCTE renders the shared head selection, in the spec's query order:
// readable live accounts → account/provider → heads (skips excluded when
// asked) → the latest head per account by admission order. Every head row
// carries expired and expiry evaluated at asOf. The result ends after the
// "src" CTE (heads, or latest heads). heads and src are inlined (NOT
// MATERIALIZED) so each branch of the derivation reads only the columns it
// needs: for heads with stored counts, the rounds index covers them.
func (r *Repo) roundsCTE(at sqlAt, src roundsSource) *sqlBuf {
	q := &sqlBuf{at: &at}
	q.add(`WITH `)
	if at.cte {
		q.add(`as_of AS MATERIALIZED (SELECT clock_timestamp() AS t), `)
	}
	q.add(`acc AS (
  SELECT a.id, a.name, a.provider, a.scope_revision FROM cloud_accounts a
  WHERE a.deleted_at IS NULL AND `+src.readable, src.readableArgs...)
	if src.accountID != 0 {
		q.add(` AND a.id = ?`, src.accountID)
	}
	if src.accountIDs != nil {
		q.add(` AND a.id IN ?`, src.accountIDs)
	}
	if src.provider != "" {
		q.add(` AND a.provider = ?`, src.provider)
	}
	expired, expiredArgs := r.expiredSQL("h", at.expr)
	// The account columns come from acc, or from cloud_accounts ca in the
	// state scan (see below).
	accAlias := "acc"
	if src.stateScan {
		accAlias = "ca"
	}
	q.add(`
), heads AS NOT MATERIALIZED (
  SELECT h.id, h.cloud_account_id, `+accAlias+`.name AS cloud_account_name, `+accAlias+`.provider, h.scope_revision,
    `+accAlias+`.scope_revision AS current_revision, h.trigger, h.started_at, h.finished_at, h.status, h.error_code,
    h.closed_at, h.close_reason, h.round_version,
    h.final_planned, h.final_succeeded, h.final_empty, h.final_failed, h.final_interrupted, h.final_omitted,
    COALESCE(h.expires_at, h.started_at + make_interval(secs => ?)) AS expiry,
    (`+expired+`) AS expired`, r.legacy().Seconds())
	q.args = append(q.args, expiredArgs...)
	q.args = append(q.args, at.args...)
	if src.latest {
		// Admission order: any round head outranks legacy evidence, then the
		// highest id. Timestamps are never compared. The precedence is an
		// explicit COALESCE (newest round head, else newest legacy head),
		// never the order of a set operation's output. Each account probes
		// the rounds index twice at most, then reads one head by primary
		// key, so the cost does not grow with retained history.
		q.add(`
  FROM acc CROSS JOIN LATERAL (
    SELECT * FROM assets_sync_runs h WHERE h.id = COALESCE(
      (SELECT h.id FROM assets_sync_runs h WHERE h.cloud_account_id = acc.id AND `)
		r.headWhere(q, src)
		q.add(` AND h.round_version IS NOT NULL ORDER BY h.id DESC LIMIT 1),
      (SELECT h.id FROM assets_sync_runs h WHERE h.cloud_account_id = acc.id AND `)
		r.headWhere(q, src)
		q.add(` AND h.round_version IS NULL ORDER BY h.id DESC LIMIT 1))
  ) h
), src AS NOT MATERIALIZED (SELECT * FROM heads)`)
		return q
	}
	if src.stateScan {
		// The readable accounts restrict the heads as an index condition
		// (one range of the rounds index per account) instead of a join,
		// and the account columns come from a left join on the primary key,
		// which the planner removes when a statement does not read them.
		q.add(`
  FROM assets_sync_runs h LEFT JOIN cloud_accounts ca ON ca.id = h.cloud_account_id
  WHERE h.cloud_account_id = ANY (ARRAY(SELECT id FROM acc)) AND `)
		r.headWhere(q, src)
		q.add("\n), src AS NOT MATERIALIZED (SELECT * FROM heads)")
		return q
	}
	q.add(`
  FROM assets_sync_runs h JOIN acc ON acc.id = h.cloud_account_id
  WHERE `)
	r.headWhere(q, src)
	q.add("\n), src AS NOT MATERIALIZED (SELECT * FROM heads)")
	return q
}

// headWhere appends the head predicate on alias h: a planning head, skips
// excluded unless asked, optionally one id.
func (r *Repo) headWhere(q *sqlBuf, src roundsSource) {
	q.add(`h.resource_type = 'planning' AND h.parent_run_id IS NULL`)
	if !src.skipped {
		q.add(` AND h.status <> 'skipped'`)
	}
	if src.headID != 0 {
		q.add(` AND h.id = ?`, src.headID)
	}
	if src.headIDs != nil {
		q.add(` AND h.id IN ?`, src.headIDs)
	}
}

// unitsSQL renders the per-planned-identity unit states: one row per
// planned identity of head h with its child, if any. With rel set the heads
// come from rel (alias h); with rel empty, h is an outer (LATERAL) reference.
// h must have id and the columns omittedWhen reads; the plan is read by id,
// so a head relation need not carry planned_units. A missing child reads
// 'omitted' when omittedWhen holds (the head is closed or treated as closed),
// else 'pending'. where, when not empty, filters the rows (an outer-only
// condition gates the whole subquery). Placeholders: the child interruption
// (legacy bound, as_of, interrupted code), then whereArgs.
func (r *Repo) unitsSQL(rel, omittedWhen string, at sqlAt, where string, whereArgs ...any) (string, []any) {
	childInterrupted, args := r.interruptedSQL("c", at)
	from := "FROM "
	if rel != "" {
		from = "FROM " + rel + " h CROSS JOIN LATERAL "
	}
	text := `SELECT h.id AS head_id, p.ord, p.e, c.id AS run_id, c.started_at AS run_started_at, c.finished_at AS run_finished_at,
    c.items_seen AS run_items_seen, c.status AS run_status, c.error_code AS run_error_code,
    CASE WHEN c.id IS NULL THEN CASE WHEN ` + omittedWhen + ` THEN 'omitted' ELSE 'pending' END
         WHEN c.status = 'success' AND c.items_seen > 0 THEN 'ok'
         WHEN c.status = 'success' THEN 'empty'
         WHEN ` + childInterrupted + ` THEN 'interrupted'
         WHEN c.status = 'running' THEN 'running'
         ELSE 'failed' END AS state
  ` + from + `(SELECT hp.planned_units FROM assets_sync_runs hp WHERE hp.id = h.id) hp
  CROSS JOIN LATERAL unnest(COALESCE(hp.planned_units, '{}'::text[])) WITH ORDINALITY AS p(e, ord)
  LEFT JOIN assets_sync_runs c ON c.parent_run_id = h.id
    AND c.resource_type = split_part(p.e, '/', 1) AND c.location_type = split_part(p.e, '/', 2)
    AND c.location = split_part(p.e, '/', 3)`
	if where != "" {
		text += "\n  WHERE " + where
		args = append(args, whereArgs...)
	}
	return text, args
}

// roundCountsSQL aggregates unit rows u into the round counts.
const roundCountsSQL = `count(*) AS planned,
    count(*) FILTER (WHERE u.state IN ('ok', 'empty')) AS succeeded,
    count(*) FILTER (WHERE u.state = 'empty') AS empty,
    count(*) FILTER (WHERE u.state = 'failed') AS failed,
    count(*) FILTER (WHERE u.state = 'running') AS running,
    count(*) FILTER (WHERE u.state = 'interrupted') AS interrupted,
    count(*) FILTER (WHERE u.state = 'pending') AS pending,
    count(*) FILTER (WHERE u.state = 'omitted') AS omitted`

// finalCountsFrom renders "FROM (...) f": per head of ids, its final counts
// as the closing statement stores them (a head being closed reads missing
// children as 'omitted'), plus unsettled, the planned children still
// running. at only matters for running children, and a head with unsettled
// children stores no counts (finalSetSQL), so stored counts never depend on
// time.
func (r *Repo) finalCountsFrom(ids any) (string, []any) {
	units, args := r.unitsSQL("", "TRUE", sqlAt{expr: "clock_timestamp()"}, "")
	return `FROM (
  SELECT h.id AS head_id, n.*
  FROM assets_sync_runs h CROSS JOIN LATERAL (
    SELECT ` + roundCountsSQL + `, count(*) FILTER (WHERE u.run_status = 'running') AS unsettled
    FROM (` + units + `) u) n
  WHERE h.id IN ?) f`, append(args, ids)
}

// finalSetSQL is the SET list storing f's counts on the head being closed,
// or NULL (derive live) while a planned child is still running.
const finalSetSQL = `final_planned = CASE WHEN f.unsettled = 0 THEN f.planned END,
    final_succeeded = CASE WHEN f.unsettled = 0 THEN f.succeeded END,
    final_empty = CASE WHEN f.unsettled = 0 THEN f.empty END,
    final_failed = CASE WHEN f.unsettled = 0 THEN f.failed END,
    final_interrupted = CASE WHEN f.unsettled = 0 THEN f.interrupted END,
    final_omitted = CASE WHEN f.unsettled = 0 THEN f.omitted END`

// finalZeroSQL is the SET list for closing a planning head that has no plan
// (planning failed, interrupted or skipped): all counts are zero. It is a
// no-op on unit runs and on a head that somehow carries a plan (left to the
// live derivation).
const finalZeroSQL = `final_planned = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END,
    final_succeeded = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END,
    final_empty = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END,
    final_failed = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END,
    final_interrupted = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END,
    final_omitted = CASE WHEN resource_type = 'planning' AND planned_units IS NULL THEN 0 END`

// roundsDerive appends the one shared derivation over the relation named
// rel (which must have the heads columns) as CTEs "resolved" and "derived":
// per head the counts, then the round state. A head's counts are its stored
// final counts when present (closed heads, immutable); otherwise they are
// aggregated live from its children. The two sources are two branches of
// one relation (stored heads never run the child aggregation), and both
// feed the same state CASE; expiry at as_of stays evaluated per request.
// rel is read once per branch, so it must not be a materialised CTE of many
// heads (roundsCTE inlines src). Used by the list (both paths), the detail,
// the summary and the account last_round. q must come from roundsCTE: the
// derivation uses the same as_of (q.at).
func (r *Repo) roundsDerive(q *sqlBuf, rel string) {
	if q.at == nil {
		panic("roundsDerive needs a statement started by roundsCTE")
	}
	at := *q.at
	units, unitArgs := r.unitsSQL("", "h.closed_at IS NOT NULL OR h.expired", at, "")
	q.args = append(q.args, unitArgs...)
	// Then the head's interrupted code in the state CASE.
	q.args = append(q.args, int32(apperr.CodeAssetsInterrupted))
	q.add(`, resolved AS (
  SELECT h.*, h.final_planned::bigint AS planned, h.final_succeeded::bigint AS succeeded,
    h.final_empty::bigint AS empty, h.final_failed::bigint AS failed, 0::bigint AS running,
    h.final_interrupted::bigint AS interrupted, 0::bigint AS pending, h.final_omitted::bigint AS omitted
  FROM ` + rel + ` h WHERE h.final_planned IS NOT NULL
  UNION ALL
  SELECT h.*, n.planned, n.succeeded, n.empty, n.failed, n.running, n.interrupted, n.pending, n.omitted
  FROM ` + rel + ` h CROSS JOIN LATERAL (
    SELECT ` + roundCountsSQL + `
    FROM (` + units + `) u) n
  WHERE h.final_planned IS NULL
), derived AS (
  SELECT h.id, h.cloud_account_id, h.cloud_account_name, h.provider, h.scope_revision, h.current_revision,
    h.trigger, h.started_at, h.finished_at, h.status, h.error_code, h.closed_at, h.close_reason,
    h.round_version, h.expiry, h.expired,
    h.planned, h.succeeded, h.empty, h.failed, h.running, h.interrupted, h.pending, h.omitted,
    CASE WHEN h.round_version IS NULL THEN 'legacy'
         WHEN h.status = 'skipped' THEN 'skipped'
         WHEN h.status = 'running' AND NOT h.expired THEN 'planning'
         WHEN h.status = 'running' OR (h.status = 'failed' AND h.error_code = ?) THEN 'planning_interrupted'
         WHEN h.status = 'failed' THEN 'planning_failed'
         WHEN h.closed_at IS NULL AND NOT h.expired THEN 'running'
         WHEN h.planned > 0 AND h.succeeded = h.planned THEN 'complete'
         ELSE 'partial' END AS state
  FROM resolved h
)`)
}

const derivedColumns = `SELECT id, cloud_account_id, cloud_account_name, provider, scope_revision, current_revision,
  trigger, started_at, finished_at, status, error_code, closed_at, close_reason, round_version, expiry, expired,
  state, planned, succeeded, empty, failed, running, interrupted, pending, omitted FROM derived`

// roundHeadRow is one derived head as scanned.
type roundHeadRow struct {
	ID               uint64
	CloudAccountID   uint64
	CloudAccountName string
	Provider         string
	ScopeRevision    int64
	CurrentRevision  int64
	Trigger          string
	StartedAt        time.Time
	FinishedAt       *time.Time
	Status           string
	ErrorCode        int32
	ClosedAt         *time.Time
	CloseReason      *string
	RoundVersion     *int16
	Expiry           time.Time
	Expired          bool
	State            string
	Planned          int64
	Succeeded        int64
	Empty            int64
	Failed           int64
	Running          int64
	Interrupted      int64
	Pending          int64
	Omitted          int64
}

// openExpired: a round head that is neither terminal nor closed and has
// expired; it is displayed as closed 'expired' before the reaper closes it.
func (h roundHeadRow) openExpired() bool {
	return h.RoundVersion != nil && h.ClosedAt == nil && h.Expired && (h.Status == "running" || h.Status == "success")
}

// item renders the display values: finished_at is the head's finished_at for
// skipped and failed (including interrupted) heads, closed_at for closed
// heads, the expiry for open expired heads, otherwise null; legacy successful
// heads keep their factual finished_at.
func (h roundHeadRow) item() RoundItem {
	it := RoundItem{
		RoundID: h.ID, CloudAccountID: h.CloudAccountID, CloudAccountName: h.CloudAccountName, Provider: h.Provider,
		ScopeRevision: h.ScopeRevision, CurrentRevision: h.CurrentRevision, Trigger: h.Trigger, StartedAt: h.StartedAt,
		Planning: RoundPlanning{Status: h.Status, FinishedAt: h.FinishedAt},
		State:    h.State, CloseReason: h.CloseReason,
		Planned: h.Planned, Succeeded: h.Succeeded, Empty: h.Empty, Failed: h.Failed, Running: h.Running,
		Interrupted: h.Interrupted, Pending: h.Pending, Omitted: h.Omitted,
	}
	if h.Status == "failed" {
		code := h.ErrorCode
		it.Planning.ErrorCode = &code
	}
	switch {
	case h.Status == "skipped" || h.Status == "failed":
		it.FinishedAt = h.FinishedAt
	case h.ClosedAt != nil:
		it.FinishedAt = h.ClosedAt
	case h.RoundVersion == nil && h.Status == "success":
		it.FinishedAt = h.FinishedAt
	case h.Expired:
		expiry := h.Expiry
		it.FinishedAt = &expiry
	}
	if h.openExpired() {
		reason := CloseExpired
		it.CloseReason = &reason
	}
	switch h.State {
	case RoundStateRunning, RoundStateComplete, RoundStatePartial:
		if h.Planned > 0 {
			coverage := float64(h.Succeeded) / float64(h.Planned)
			it.Coverage = &coverage
		}
	}
	return it
}

func (r *Repo) readTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error) {
	var asOf time.Time
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// as_of is captured first and bound into every query of the response.
		if err := tx.Raw(`SELECT clock_timestamp()`).Scan(&asOf).Error; err != nil {
			return err
		}
		return fn(tx, asOf)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return asOf, err
}

// roundsJITOff disables JIT for the rest of the current transaction. Rounds
// statements do little work, but the planner's cost estimate for the
// per-account latest-head probe (whose legacy branch rarely runs) passes the
// JIT thresholds, and compilation then dominated (about 40 ms per statement
// on the 3.46 M-child model in tests/perf); search does the same.
const roundsJITOff = `SET LOCAL jit = off`

// roundsReadTx is readTx with JIT disabled for the transaction.
func (r *Repo) roundsReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error) {
	return r.readTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		if err := tx.Exec(roundsJITOff).Error; err != nil {
			return err
		}
		return fn(tx, asOf)
	})
}

// Rounds lists round heads of live accounts that g reads whole, in one
// read-only REPEATABLE READ transaction with one bound as_of. Without a state
// filter a page of heads is selected first and only that page is derived;
// with one, every selected head is derived, then filtered, counted and paged.
// Pages are ordered by id DESC (admission order).
func (r *Repo) Rounds(ctx context.Context, g scope.Grants, f RoundsFilter) (*RoundsPage, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("a.id")
	if readable == "FALSE" {
		now, err := r.Now(ctx)
		if err != nil {
			return nil, err
		}
		return &RoundsPage{AsOf: now, Items: []RoundItem{}}, nil
	}
	src := roundsSource{readable: readable, readableArgs: readableArgs, accountID: f.AccountID, provider: f.Provider, skipped: f.Skipped, latest: f.Latest}
	page := &RoundsPage{Items: []RoundItem{}}
	asOf, err := r.roundsReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		offset := (f.Page - 1) * f.Size
		var rows []roundHeadRow
		if f.State == "" {
			count := r.roundsCTE(atValue(asOf), src).add(` SELECT count(*) FROM src`)
			if err := tx.Raw(count.b.String(), count.args...).Scan(&page.Total).Error; err != nil {
				return err
			}
			if roundsBetweenReads != nil {
				roundsBetweenReads()
			}
			q := r.roundsCTE(atValue(asOf), src).add(`, pg AS (SELECT * FROM src ORDER BY id DESC LIMIT ? OFFSET ?)`, f.Size, offset)
			r.roundsDerive(q, "pg")
			q.add(" " + derivedColumns + ` ORDER BY id DESC`)
			if err := tx.Raw(q.b.String(), q.args...).Scan(&rows).Error; err != nil {
				return err
			}
		} else {
			if err := r.stateRounds(tx, asOf, src, f, &page.Total, &rows); err != nil {
				return err
			}
		}
		for _, row := range rows {
			page.Items = append(page.Items, row.item())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	page.AsOf = asOf
	return page, nil
}

// stateRounds derives every selected head, then filters by state, counts and
// pages it. One statement returns the page's ids with the filtered total
// (a window count over every match), reading only the columns the state
// needs: an index-only scan of the rounds index for heads with stored
// counts, the live-heads index for the rest. The page's heads are then
// derived again, by id, with every column. All statements run in the
// caller's snapshot at one as_of.
func (r *Repo) stateRounds(tx *gorm.DB, asOf time.Time, page roundsSource, f RoundsFilter, total *int64, rows *[]roundHeadRow) error {
	src := page
	src.stateScan = !src.latest
	ids := r.roundsCTE(atValue(asOf), src)
	r.roundsDerive(ids, "src")
	ids.add(` SELECT id, count(*) OVER () AS total FROM derived WHERE state = ? ORDER BY id DESC LIMIT ? OFFSET ?`,
		f.State, f.Size, (f.Page-1)*f.Size)
	var picked []struct {
		ID    uint64
		Total int64
	}
	if err := tx.Raw(ids.b.String(), ids.args...).Scan(&picked).Error; err != nil {
		return err
	}
	if len(picked) == 0 {
		if f.Page == 1 {
			*total = 0
			return nil
		}
		// Past the last page: the window count saw no row, so count apart.
		count := r.roundsCTE(atValue(asOf), src)
		r.roundsDerive(count, "src")
		count.add(` SELECT count(*) FROM derived WHERE state = ?`, f.State)
		return tx.Raw(count.b.String(), count.args...).Scan(total).Error
	}
	*total = picked[0].Total
	if roundsBetweenReads != nil {
		roundsBetweenReads()
	}
	pageIDs := make([]uint64, 0, len(picked))
	for _, p := range picked {
		pageIDs = append(pageIDs, p.ID)
	}
	// The ids already satisfy every filter (including latest); derive them by
	// id at the same as_of.
	page.latest, page.headIDs = false, pageIDs
	q := r.roundsCTE(atValue(asOf), page)
	r.roundsDerive(q, "src")
	q.add(" " + derivedColumns + ` ORDER BY id DESC`)
	return tx.Raw(q.b.String(), q.args...).Scan(rows).Error
}

type roundUnitRow struct {
	E             string
	State         string
	RunID         *uint64
	RunStartedAt  *time.Time
	RunFinishedAt *time.Time
	RunItemsSeen  *int32
	RunStatus     *string
	RunErrorCode  *int32
}

// Round returns one round head of a live account that g reads whole, with its
// units in plan order and child runs outside the plan, all derived at one
// bound as_of. Any other id (a child run, a hidden or missing head) returns
// ErrRoundNotFound.
func (r *Repo) Round(ctx context.Context, g scope.Grants, id uint64) (*RoundDetail, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("a.id")
	if readable == "FALSE" {
		return nil, ErrRoundNotFound
	}
	src := roundsSource{readable: readable, readableArgs: readableArgs, headID: id, skipped: true}
	var detail *RoundDetail
	asOf, err := r.roundsReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		q := r.roundsCTE(atValue(asOf), src)
		r.roundsDerive(q, "src")
		head := q.clone().add(" " + derivedColumns)
		var rows []roundHeadRow
		if err := tx.Raw(head.b.String(), head.args...).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrRoundNotFound
		}
		detail = &RoundDetail{RoundItem: rows[0].item(), Units: []RoundUnit{}, UnplannedRuns: []Summary{}}

		unitsText, unitArgs := r.unitsSQL("src", "h.closed_at IS NOT NULL OR h.expired", atValue(asOf), "")
		q.add(`, units AS (`+unitsText+`)
SELECT e, state, run_id, run_started_at, run_finished_at, run_items_seen, run_status, run_error_code FROM units ORDER BY ord`, unitArgs...)
		var units []roundUnitRow
		if err := tx.Raw(q.b.String(), q.args...).Scan(&units).Error; err != nil {
			return err
		}
		for _, u := range units {
			unit := RoundUnit{Identity: u.E, State: u.State, RunID: u.RunID, StartedAt: u.RunStartedAt, FinishedAt: u.RunFinishedAt, ItemsSeen: u.RunItemsSeen}
			if parsed, err := unitspec.ParseElement(u.E); err == nil {
				unit.Identity, unit.Region, unit.Zone = unitspec.Identity(parsed), parsed.Region, parsed.Zone
			}
			if u.RunStatus != nil && *u.RunStatus == "failed" {
				unit.ErrorCode = u.RunErrorCode
			}
			detail.Units = append(detail.Units, unit)
		}

		var stray []runRow
		state, stateArgs := r.runStateSQL("c", atValue(asOf))
		err := tx.Raw(`SELECT c.*, a.name AS cloud_account_name, `+state+` AS state
FROM assets_sync_runs c
JOIN assets_sync_runs h ON h.id = c.parent_run_id
JOIN cloud_accounts a ON a.id = c.cloud_account_id
WHERE c.parent_run_id = ? AND NOT EXISTS (
  SELECT 1 FROM unnest(COALESCE(h.planned_units, '{}'::text[])) AS p(e)
  WHERE c.resource_type = split_part(p.e, '/', 1) AND c.location_type = split_part(p.e, '/', 2)
    AND c.location = split_part(p.e, '/', 3))
ORDER BY c.id`, append(stateArgs, id)...).Scan(&stray).Error
		if err != nil {
			return err
		}
		for i := range stray {
			detail.UnplannedRuns = append(detail.UnplannedRuns, stray[i].summary())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	detail.AsOf = asOf
	return detail, nil
}
