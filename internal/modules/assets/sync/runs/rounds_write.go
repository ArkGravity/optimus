package runs

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// Close reasons stored on planning heads (ck_assets_sync_run_closed).
const (
	CloseCompleted       = "completed"
	CloseStoppedIdentity = "stopped_identity"
	CloseStoppedDeadline = "stopped_deadline"
	CloseStoppedCanceled = "stopped_canceled"
	CloseStoppedError    = "stopped_error"
	ClosePlanningFailed  = "planning_failed"
	CloseSkipped         = "skipped"
	CloseExpired         = "expired"
)

// StopEvent is the event that broke a round's unit loop. StopNone means the
// loop ran through every planned unit.
type StopEvent string

const (
	StopNone     StopEvent = ""
	StopIdentity StopEvent = "identity"
	StopDeadline StopEvent = "deadline"
	StopCanceled StopEvent = "canceled"
	StopError    StopEvent = "error"
)

type lockedHead struct {
	ResourceType string
	Status       string
	HasPlan      bool
	Closed       bool
	Expired      bool
	Complete     bool
}

// CloseRound is the execution closure of a successful open planning head. It
// never touches planning status or finished_at. Under the head's FOR UPDATE
// lock (which conflicts with the admission guard's FOR SHARE, so a closure
// never races an admission) it decides, in order:
//
//   - already closed → OutcomeAlreadyFinal, nothing written;
//   - expired at clock_timestamp() after the lock → OutcomeInterrupted,
//     nothing written: the reaper closes it 'expired' once children settle;
//   - a stop event → closed 'stopped_<event>';
//   - no stop event and every planned identity has a terminal child →
//     closed 'completed'; otherwise OutcomeDeferred, nothing written.
//
// A head that is missing, not a planning head, or not a successful planned
// head returns ErrRunNotRunning.
func (r *Repo) CloseRound(ctx context.Context, headID uint64, stop StopEvent) (Outcome, error) {
	reason, ok := map[StopEvent]string{StopNone: CloseCompleted, StopIdentity: CloseStoppedIdentity, StopDeadline: CloseStoppedDeadline, StopCanceled: CloseStoppedCanceled, StopError: CloseStoppedError}[stop]
	if !ok {
		return 0, errors.New("unknown round stop event")
	}
	var outcome Outcome
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if beforeGuardedLock != nil {
			beforeGuardedLock(headID)
		}
		// The lock is taken in a statement of its own so that expiry and the
		// child check below are evaluated after any lock wait.
		var ids []uint64
		if err := tx.Raw(`SELECT id FROM assets_sync_runs WHERE id = ? FOR UPDATE`, headID).Scan(&ids).Error; err != nil {
			return err
		}
		if len(ids) != 1 {
			return ErrRunNotRunning
		}
		expired, args := r.expiredSQL("h", "clock_timestamp()")
		var heads []lockedHead
		err := tx.Raw(`SELECT h.resource_type, h.status, h.planned_units IS NOT NULL AS has_plan, h.closed_at IS NOT NULL AS closed,
       (`+expired+`) AS expired,
       NOT EXISTS (
         SELECT 1 FROM unnest(COALESCE(h.planned_units, '{}'::text[])) AS p(e)
         WHERE NOT EXISTS (
           SELECT 1 FROM assets_sync_runs c
           WHERE c.parent_run_id = h.id AND c.status <> 'running'
             AND c.resource_type = split_part(p.e, '/', 1)
             AND c.location_type = split_part(p.e, '/', 2)
             AND c.location = split_part(p.e, '/', 3))) AS complete
FROM assets_sync_runs h WHERE h.id = ?`, append(args, headID)...).Scan(&heads).Error
		if err != nil {
			return err
		}
		if len(heads) != 1 || heads[0].ResourceType != "planning" {
			return ErrRunNotRunning
		}
		head := heads[0]
		switch {
		case head.Closed:
			outcome = OutcomeAlreadyFinal
			return nil
		case head.Status != "success" || !head.HasPlan:
			return ErrRunNotRunning
		case head.Expired:
			outcome = OutcomeInterrupted
			return nil
		case stop == StopNone && !head.Complete:
			outcome = OutcomeDeferred
			return nil
		}
		// The final counts are stored by the closing statement itself: after
		// closure no child is admitted and terminal children never change.
		from, fromArgs := r.finalCountsFrom([]uint64{headID})
		result := tx.Exec(`UPDATE assets_sync_runs h
SET closed_at = clock_timestamp(), close_reason = ?, `+finalSetSQL+`
`+from+`
WHERE h.id = f.head_id AND h.id = ? AND h.resource_type = 'planning' AND h.status = 'success' AND h.planned_units IS NOT NULL AND h.closed_at IS NULL`,
			append(append([]any{reason}, fromArgs...), headID)...)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRunNotRunning
		}
		if afterGuardedUpdate != nil {
			afterGuardedUpdate(headID)
		}
		outcome = OutcomeApplied
		return nil
	})
	return outcome, err
}

// SkipRequest records a scheduled run that found the account lock held.
type SkipRequest struct {
	CloudAccountID uint64
	Provider       string
	ScopeRevision  int64
	Trigger        string
}

// InsertSkippedHead writes a terminal skipped round in one INSERT: one
// clock_timestamp() is started_at, finished_at and closed_at, there is no
// plan and no expiry, so no running window ever exists. Its final counts are
// all zero.
func (r *Repo) InsertSkippedHead(ctx context.Context, req SkipRequest) (uint64, error) {
	var ids []uint64
	err := r.db.WithContext(ctx).Raw(`WITH now AS (SELECT clock_timestamp() AS t)
INSERT INTO assets_sync_runs
  (cloud_account_id, provider, location_type, location, scope_revision, region, resource_type,
   status, trigger, started_at, finished_at, closed_at, close_reason, round_version,
   final_planned, final_succeeded, final_empty, final_failed, final_interrupted, final_omitted)
SELECT ?, ?, 'global', 'global', ?, '', 'planning', 'skipped', ?, now.t, now.t, now.t, ?, 1, 0, 0, 0, 0, 0, 0
FROM now
RETURNING id`, req.CloudAccountID, req.Provider, req.ScopeRevision, req.Trigger, CloseSkipped).Scan(&ids).Error
	if err != nil {
		return 0, err
	}
	if len(ids) != 1 {
		return 0, errors.New("skipped head not returned")
	}
	return ids[0], nil
}
