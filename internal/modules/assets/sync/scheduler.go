package sync

import (
	"context"
	"log/slog"
	"time"

	"github.com/robfig/cron/v3"
)

type Config struct {
	SyncCron          string
	StartupDelay      time.Duration
	RetentionDays     int
	AWSRequestTimeout time.Duration
	// ChangeRetentionDays bounds change records by recorded_at; 0 disables
	// the change prune entry.
	ChangeRetentionDays int
	// PruneChanges deletes change records older than the given days and
	// returns the count; nil disables the change prune entry.
	PruneChanges func(ctx context.Context, retentionDays int) (int64, error)
}

// Scheduled job names, the keys of the registered callbacks.
const (
	jobSync        = "sync"
	jobRunPrune    = "run_prune"
	jobChangePrune = "change_prune"
)

// changePruneCron runs change retention daily, apart from the run prune at
// 03:00 UTC: the two retentions are independent.
const changePruneCron = "30 3 * * *"

func StartScheduler(ctx context.Context, cfg Config, engine *Engine, logger *slog.Logger) *cron.Cron {
	if logger == nil {
		logger = slog.Default()
	}
	scheduler, _, ok := newScheduler(ctx, cfg, engine, logger)
	if !ok {
		return scheduler
	}
	go runScheduler(ctx, scheduler, cfg.StartupDelay, logger)
	return scheduler
}

// newScheduler registers the jobs on a UTC cron and returns their callbacks
// by name. ok is false when the sync cron is invalid; nothing else is then
// registered and the scheduler must not start.
func newScheduler(ctx context.Context, cfg Config, engine *Engine, logger *slog.Logger) (*cron.Cron, map[string]func(), bool) {
	scheduler := cron.New(cron.WithLocation(time.UTC))
	jobs := map[string]func(){}
	jobs[jobSync] = func() {
		if err := engine.RunAll(ctx, "cron"); err != nil {
			logger.Error("assets.sync.cron.failed")
		}
	}
	if _, err := scheduler.AddFunc(cfg.SyncCron, jobs[jobSync]); err != nil {
		logger.Error("assets.sync.cron.invalid")
		return scheduler, map[string]func(){}, false
	}
	jobs[jobRunPrune] = func() {
		count, err := engine.PruneSyncRuns(ctx, cfg.RetentionDays)
		if err != nil {
			logger.Error("assets.sync.prune.failed")
			return
		}
		logger.Info("assets.sync.prune.completed", "deleted", count)
	}
	_, _ = scheduler.AddFunc("0 3 * * *", jobs[jobRunPrune])
	if cfg.ChangeRetentionDays > 0 && cfg.PruneChanges != nil {
		jobs[jobChangePrune] = func() {
			count, err := cfg.PruneChanges(ctx, cfg.ChangeRetentionDays)
			if err != nil {
				logger.Error("assets.changes.prune.failed")
				return
			}
			logger.Info("assets.changes.prune.completed", "deleted", count)
		}
		_, _ = scheduler.AddFunc(changePruneCron, jobs[jobChangePrune])
	}
	return scheduler, jobs, true
}

func runScheduler(ctx context.Context, scheduler *cron.Cron, delay time.Duration, logger *slog.Logger) {
	if delay < 0 {
		delay = 0
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		scheduler.Start()
		logger.Info("assets.sync.scheduler.started")
	}

	<-ctx.Done()
	stopped := scheduler.Stop()
	shutdownTimer := time.NewTimer(30 * time.Second)
	defer shutdownTimer.Stop()
	select {
	case <-stopped.Done():
	case <-shutdownTimer.C:
		logger.Warn("assets.sync.scheduler.shutdown.timeout")
	}
}
