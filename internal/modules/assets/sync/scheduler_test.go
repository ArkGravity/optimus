package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStartSchedulerRegistersJobsAndStopsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	scheduler := StartScheduler(ctx, Config{
		SyncCron:      "@every 1h",
		StartupDelay:  time.Hour,
		RetentionDays: 90,
	}, &Engine{}, logger)
	require.NotNil(t, scheduler)
	require.Len(t, scheduler.Entries(), 2)
	require.Equal(t, time.UTC, scheduler.Location())
	cancel()
}

func TestStartSchedulerRejectsInvalidCronWithoutStarting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scheduler := StartScheduler(ctx, Config{SyncCron: "not-a-cron"}, &Engine{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NotNil(t, scheduler)
	require.Empty(t, scheduler.Entries())
}

func TestSchedulerRegistersChangePruneOnlyWhenEnabled(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	prune := func(context.Context, int) (int64, error) { return 0, nil }
	for _, tc := range []struct {
		name    string
		days    int
		prune   func(context.Context, int) (int64, error)
		entries int
	}{
		{"disabled", 0, prune, 2},
		{"enabled", 180, prune, 3},
		{"no pruner", 180, nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scheduler, jobs, ok := newScheduler(ctx, Config{SyncCron: "@every 1h", RetentionDays: 90,
				ChangeRetentionDays: tc.days, PruneChanges: tc.prune}, &Engine{}, logger)
			require.True(t, ok)
			require.Len(t, scheduler.Entries(), tc.entries)
			require.Len(t, jobs, tc.entries)
			require.Contains(t, jobs, jobRunPrune, "the run prune entry is unaffected")
			_, has := jobs[jobChangePrune]
			require.Equal(t, tc.entries == 3, has)
			// Daily schedules: run prune at 03:00 UTC, change prune at 03:30.
			from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			var daily []time.Time
			for _, e := range scheduler.Entries() {
				if next := e.Schedule.Next(from); next.Sub(from) > time.Hour {
					daily = append(daily, next)
				}
			}
			want := []time.Time{from.Add(3 * time.Hour)}
			if has {
				want = append(want, from.Add(3*time.Hour+30*time.Minute))
			}
			require.ElementsMatch(t, want, daily)
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scheduler := StartScheduler(ctx, Config{SyncCron: "@every 1h", StartupDelay: time.Hour, RetentionDays: 90,
		ChangeRetentionDays: 180, PruneChanges: prune}, &Engine{}, logger)
	require.Len(t, scheduler.Entries(), 3)
}

func TestSchedulerChangePruneCallbackUsesConfiguredRetention(t *testing.T) {
	for _, days := range []int{180, 45} {
		for _, fail := range []bool{false, true} {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			var calls []int
			ctx, cancel := context.WithCancel(context.Background())
			_, jobs, ok := newScheduler(ctx, Config{SyncCron: "@every 1h", RetentionDays: 90, ChangeRetentionDays: days,
				PruneChanges: func(_ context.Context, d int) (int64, error) {
					calls = append(calls, d)
					if fail {
						return 0, errors.New("boom")
					}
					return 7, nil
				}}, &Engine{}, logger)
			require.True(t, ok)
			jobs[jobChangePrune]()
			cancel()
			require.Equal(t, []int{days}, calls)

			var rec map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), "exactly one log line")
			if fail {
				require.Equal(t, "assets.changes.prune.failed", rec["msg"])
				require.NotContains(t, buf.String(), "boom", "no raw error text")
			} else {
				require.Equal(t, "assets.changes.prune.completed", rec["msg"])
				require.EqualValues(t, 7, rec["deleted"])
			}
		}
	}
}
