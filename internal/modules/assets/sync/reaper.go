package sync

import (
	"context"
	"log/slog"
	"time"

	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

// ReapInterval is the period of the background reaper.
const ReapInterval = 5 * time.Minute

// newReapTicker is a test seam returning the reaper's tick channel and its
// stop function.
var newReapTicker = func(d time.Duration) (<-chan time.Time, func()) {
	ticker := time.NewTicker(d)
	return ticker.C, ticker.Stop
}

// RunReaper blocks: it runs one reaper pass immediately, then one per tick of
// interval, and returns when ctx is canceled. It owns and stops its ticker.
// The caller runs it in a goroutine registered with its worker group, so
// module start never waits for the first pass and shutdown waits for the
// last one.
func RunReaper(ctx context.Context, engine *Engine, logger *slog.Logger, interval time.Duration) {
	if logger == nil {
		logger = slog.Default()
	}
	if interval <= 0 {
		interval = ReapInterval
	}
	if ctx.Err() != nil {
		return
	}
	ticks, stop := newReapTicker(interval)
	defer stop()
	pass := func() {
		if _, err := engine.reapExpired(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Error("assets.sync.runs.reap_failed")
		}
	}
	pass()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			pass()
		}
	}
}

// ReapExpiredRuns runs one reaper pass (runs.Repo.ReapExpired) and logs one
// assets.sync.runs.reaped count when it changed anything. Errors are the
// safe database error.
func (e *Engine) ReapExpiredRuns(ctx context.Context) (runs.ReapResult, error) {
	return e.reapExpired(ctx, e.logger)
}

func (e *Engine) reapExpired(ctx context.Context, logger *slog.Logger) (runs.ReapResult, error) {
	reap := e.reapFn
	if reap == nil {
		if e.runs == nil {
			return runs.ReapResult{}, safeDatabaseError()
		}
		reap = e.runs.ReapExpired
	}
	result, err := reap(ctx)
	if logger != nil && (result.Runs > 0 || result.Heads > 0) {
		logger.Info("assets.sync.runs.reaped", "runs", result.Runs, "heads", result.Heads)
	}
	if err != nil {
		return result, safeDatabaseError()
	}
	return result, nil
}
