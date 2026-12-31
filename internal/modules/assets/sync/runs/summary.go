package runs

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// RoundProgress sums succeeded and planned units over the running rounds of
// a summary.
type RoundProgress struct {
	Succeeded int64 `json:"succeeded"`
	Planned   int64 `json:"planned"`
}

// RoundSummary classifies every live account the caller reads whole by its
// latest non-skipped round head (admission order), derived at AsOf. Each
// account lands in exactly one bucket, with precedence missing > legacy >
// prior_revision > failed > partial > running > complete. Synced means
// Accounts > 0 and Complete == Accounts.
type RoundSummary struct {
	AsOf             time.Time     `json:"as_of"`
	Accounts         int64         `json:"accounts"`
	Missing          int64         `json:"missing"`
	Legacy           int64         `json:"legacy"`
	PriorRevision    int64         `json:"prior_revision"`
	Failed           int64         `json:"failed"`
	Partial          int64         `json:"partial"`
	Running          int64         `json:"running"`
	Complete         int64         `json:"complete"`
	Progress         RoundProgress `json:"progress"`
	NewestCompleteAt *time.Time    `json:"newest_complete_at"`
	OldestCompleteAt *time.Time    `json:"oldest_complete_at"`
}

// RoundSummaryQuery is the summary's query string.
type RoundSummaryQuery struct {
	Provider string `form:"provider"`
}

// RoundBrief is an account's latest non-skipped round as the account
// payload shows it.
type RoundBrief struct {
	RoundID   uint64
	State     string
	Coverage  *float64
	StartedAt time.Time
}

// summaryBuckets classifies acc rows against their latest derived head. A
// complete round finishes at closed_at, or at its expiry while it is still
// open (displayed as closed 'expired').
const summaryBuckets = `, b AS (
  SELECT d.succeeded, d.planned, COALESCE(d.closed_at, d.expiry) AS complete_at,
    CASE WHEN d.id IS NULL THEN 'missing'
         WHEN d.round_version IS NULL THEN 'legacy'
         WHEN d.scope_revision < acc.scope_revision THEN 'prior_revision'
         WHEN d.state IN ('planning_failed', 'planning_interrupted') THEN 'failed'
         WHEN d.state = 'partial' THEN 'partial'
         WHEN d.state IN ('planning', 'running') THEN 'running'
         WHEN d.state = 'complete' THEN 'complete' END AS bucket
  FROM acc LEFT JOIN derived d ON d.cloud_account_id = acc.id
)
SELECT count(*) AS accounts,
  count(*) FILTER (WHERE bucket = 'missing') AS missing,
  count(*) FILTER (WHERE bucket = 'legacy') AS legacy,
  count(*) FILTER (WHERE bucket = 'prior_revision') AS prior_revision,
  count(*) FILTER (WHERE bucket = 'failed') AS failed,
  count(*) FILTER (WHERE bucket = 'partial') AS partial,
  count(*) FILTER (WHERE bucket = 'running') AS running,
  count(*) FILTER (WHERE bucket = 'complete') AS complete,
  COALESCE(sum(succeeded) FILTER (WHERE bucket = 'running'), 0) AS progress_succeeded,
  COALESCE(sum(planned) FILTER (WHERE bucket = 'running'), 0) AS progress_planned,
  max(complete_at) FILTER (WHERE bucket = 'complete') AS newest_complete_at,
  min(complete_at) FILTER (WHERE bucket = 'complete') AS oldest_complete_at
FROM b`

// RoundSummary summarises the latest non-skipped round of every live account
// g reads whole (optionally one provider) in one read-only REPEATABLE READ
// transaction with one bound as_of. It uses the list's head selection and
// derivation. Callers who read no account whole get zero counts and the
// database clock as as_of, without any data query.
func (r *Repo) RoundSummary(ctx context.Context, g scope.Grants, provider string) (*RoundSummary, error) {
	if readable, _ := g.WholeAccountReadPredicate("a.id"); readable == "FALSE" {
		now, err := r.Now(ctx)
		if err != nil {
			return nil, err
		}
		return &RoundSummary{AsOf: now}, nil
	}
	var out *RoundSummary
	_, err := r.roundsReadTx(ctx, func(tx *gorm.DB, asOf time.Time) error {
		var err error
		out, err = r.RoundSummaryTx(ctx, tx, g, asOf, provider)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RoundSummaryTx derives the summary on tx at atValue(asOf), so a caller can
// read it inside its own snapshot next to other reads bound to the same
// as_of. Without a whole-account read it returns &RoundSummary{AsOf: asOf}
// and runs no SQL.
func (r *Repo) RoundSummaryTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, provider string) (*RoundSummary, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("a.id")
	if readable == "FALSE" {
		return &RoundSummary{AsOf: asOf}, nil
	}
	src := roundsSource{readable: readable, readableArgs: readableArgs, provider: provider, latest: true}
	var row struct {
		Accounts, Missing, Legacy, PriorRevision, Failed, Partial, Running, Complete int64
		ProgressSucceeded, ProgressPlanned                                           int64
		NewestCompleteAt, OldestCompleteAt                                           *time.Time
	}
	q := r.roundsCTE(atValue(asOf), src)
	r.roundsDerive(q, "src")
	q.add(summaryBuckets)
	if err := tx.WithContext(ctx).Raw(q.b.String(), q.args...).Scan(&row).Error; err != nil {
		return nil, err
	}
	return &RoundSummary{
		AsOf: asOf, Accounts: row.Accounts, Missing: row.Missing, Legacy: row.Legacy, PriorRevision: row.PriorRevision,
		Failed: row.Failed, Partial: row.Partial, Running: row.Running, Complete: row.Complete,
		Progress:         RoundProgress{Succeeded: row.ProgressSucceeded, Planned: row.ProgressPlanned},
		NewestCompleteAt: row.NewestCompleteAt, OldestCompleteAt: row.OldestCompleteAt,
	}, nil
}

// latestRoundsRead is a test seam, nil in production: it runs inside
// LatestRoundsTx's savepoint right after the read.
var latestRoundsRead func(tx *gorm.DB)

// LatestRoundsTx returns, per requested account, the latest non-skipped round
// head by admission order. It runs one statement on the caller's handle (the
// pool or a write transaction): the live-account join and g's whole-account
// predicate are part of the SQL, and the derivation uses one clock read taken
// by the statement itself. Accounts without a visible head are absent. Zero
// grants or no account IDs return an empty map without any SQL.
func (r *Repo) LatestRoundsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, accountIDs []uint64) (map[uint64]RoundBrief, error) {
	out := map[uint64]RoundBrief{}
	readable, readableArgs := g.WholeAccountReadPredicate("a.id")
	if readable == "FALSE" || len(accountIDs) == 0 {
		return out, nil
	}
	src := roundsSource{readable: readable, readableArgs: readableArgs, accountIDs: accountIDs, latest: true}
	q := r.roundsCTE(atClock, src)
	r.roundsDerive(q, "src")
	q.add(" " + derivedColumns)
	var rows []roundHeadRow
	// A savepoint on a caller's transaction, else a transaction of its own:
	// JIT is disabled for this statement only (see roundsJITOff), and the
	// caller's own value is restored before its next statement (a released
	// savepoint keeps SET LOCAL until the outer transaction ends).
	err := tx.WithContext(ctx).Transaction(func(inner *gorm.DB) error {
		var prev string
		if err := inner.Raw(`SELECT current_setting('jit')`).Scan(&prev).Error; err != nil {
			return err
		}
		if err := inner.Exec(roundsJITOff).Error; err != nil {
			return err
		}
		if err := inner.Raw(q.b.String(), q.args...).Scan(&rows).Error; err != nil {
			return err
		}
		if latestRoundsRead != nil {
			latestRoundsRead(inner)
		}
		return inner.Exec(`SELECT set_config('jit', ?, true)`, prev).Error
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		it := row.item()
		out[row.CloudAccountID] = RoundBrief{RoundID: row.ID, State: row.State, Coverage: it.Coverage, StartedAt: row.StartedAt}
	}
	return out, nil
}
