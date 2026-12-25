package runs

import (
	"context"

	"gorm.io/gorm"
)

// Resolution is the outcome of a publish whose commit failed or whose
// acknowledgement was lost, read from the attempt's own run row.
type Resolution int

const (
	// ResolvedCommitted: the row is success with this attempt. Settlement is
	// atomic with the snapshot, so the publish committed.
	ResolvedCommitted Resolution = iota
	// ResolvedNotCommitted: the row is still running with this attempt.
	ResolvedNotCommitted
	// ResolvedTerminal: the row is terminal with another status (for example
	// reaped); it stays as stored.
	ResolvedTerminal
	// ResolvedIndeterminate: the row is missing, unreadable or names another
	// attempt; nothing may be written.
	ResolvedIndeterminate
)

// Terminal is the stored outcome of a ResolvedTerminal row.
type Terminal struct {
	Status    string
	ErrorCode int32
}

// ResolveUnitOutcome reads the run row with SELECT … FOR UPDATE, so any
// transaction still in flight on it has finished, and classifies it. Only the
// run row is consulted: a unit fence advanced since by a later attempt is
// compatible with this attempt's success. The stored status and error code
// are returned for ResolvedTerminal. A read error is returned with ResolvedIndeterminate. The
// lock is released at once; nothing is written.
func (r *Repo) ResolveUnitOutcome(ctx context.Context, runID uint64, attempt int64) (Resolution, Terminal, error) {
	resolution, terminal := ResolvedIndeterminate, Terminal{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, ok, err := lockRunTx(tx, runID)
		if err != nil {
			return err
		}
		if !ok || locked.ResourceType == "planning" || locked.Attempt == nil || *locked.Attempt != attempt {
			return nil
		}
		switch locked.Status {
		case "success":
			resolution = ResolvedCommitted
		case "running":
			resolution = ResolvedNotCommitted
		default:
			resolution, terminal = ResolvedTerminal, Terminal{Status: locked.Status, ErrorCode: locked.ErrorCode}
		}
		return nil
	})
	if err != nil {
		return ResolvedIndeterminate, Terminal{}, err
	}
	return resolution, terminal, nil
}
