package sync

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
)

// changeObserver adapts one fenced unit publish to a changes.Capture. It is
// single-use: BeforePublish begins the capture, AfterPublish finishes and
// drops it.
type changeObserver struct {
	recorder *changes.Recorder
	pc       changes.PublishContext
	logger   *slog.Logger
	capture  *changes.Capture
}

// errCaptureNotBegun guards against AfterPublish without a BeforePublish on
// the same observer; persistenceError stores it as 10002.
var errCaptureNotBegun = errors.New("change capture was not begun")

// NewChangeObserver adapts one unit publish to a Capture; Before/After map to
// BeginTx/FinishTx. An inconsistency logs assets.sync.changes.inconsistent
// (run_id, counts) and returns it for persistenceError → 10002.
func NewChangeObserver(r *changes.Recorder, unit Unit, s Settlement, roundID uint64, trigger string, actor *uint64, logger *slog.Logger) PublishObserver {
	return &changeObserver{recorder: r, logger: logger, pc: changes.PublishContext{
		AccountID:     unit.Scope.AccountID,
		Unit:          unitSpec(unit),
		ScopeRevision: unit.Scope.Revision,
		RunID:         s.RunID,
		RoundID:       roundID,
		Trigger:       trigger,
		ActorID:       actor,
		// The DB returned the sweep time; truncation keeps it at the
		// database's microsecond precision so stored times compare exactly.
		SweepAt: s.SweepAt.Truncate(time.Microsecond),
	}}
}

// BeforePublish runs after the fence check, with the unit row locked.
func (o *changeObserver) BeforePublish(ctx context.Context, tx *gorm.DB, _ Unit) error {
	capture, err := o.recorder.BeginTx(ctx, tx, o.pc)
	if err != nil {
		return err
	}
	o.capture = capture
	return nil
}

// AfterPublish reconciles and writes the change rows on the same
// transaction. Every error rolls the publish back.
func (o *changeObserver) AfterPublish(ctx context.Context, tx *gorm.DB, _ Unit, stats Stats) error {
	capture := o.capture
	o.capture = nil
	if capture == nil {
		return errCaptureNotBegun
	}
	_, err := capture.FinishTx(ctx, tx, stats.Seen, stats.SoftDeleted)
	var inconsistent *changes.InconsistentError
	if errors.As(err, &inconsistent) && o.logger != nil {
		o.logger.Warn("assets.sync.changes.inconsistent", "run_id", o.pc.RunID,
			"post_live", inconsistent.PostLive, "seen", inconsistent.Seen,
			"missing", inconsistent.Missing, "soft_deleted", inconsistent.SoftDeleted)
	}
	return err
}

// SetChangeRecorder wires change capture into every unit publish. A nil
// recorder means no observer (tests only); production always passes one,
// enabled or disabled.
func (e *Engine) SetChangeRecorder(r *changes.Recorder) { e.changeRecorder = r }

// observer builds a fresh publish observer for one unit attempt, or nil when
// no recorder is wired.
func (e *Engine) observer(unit Unit, s Settlement, roundID uint64, trigger string, actor *uint64) PublishObserver {
	if e.changeRecorder == nil {
		return nil
	}
	o := NewChangeObserver(e.changeRecorder, unit, s, roundID, trigger, actor, e.logger)
	if e.wrapObserver != nil {
		o = e.wrapObserver(o)
	}
	return o
}
