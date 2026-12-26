package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

// logRecords returns the JSON log records with the given message.
func logRecords(t *testing.T, logs *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record["msg"] == msg {
			out = append(out, record)
		}
	}
	return out
}

// syncBuffer is a bytes.Buffer safe for a logger goroutine and the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func newSyncBuffer() *syncBuffer { return &syncBuffer{} }

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) snapshot() *bytes.Buffer {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.NewBuffer(append([]byte(nil), b.buf.Bytes()...))
}

func TestRunReaperLoop(t *testing.T) {
	results := []runs.ReapResult{{Runs: 2, Heads: 1}, {}, {Heads: 3}}
	var calls atomic.Int32
	passed := make(chan struct{}, 8)
	engine := &Engine{reapFn: func(context.Context) (runs.ReapResult, error) {
		n := calls.Add(1)
		defer func() { passed <- struct{}{} }()
		if int(n) > len(results) {
			return runs.ReapResult{}, errors.New("secret raw database failure")
		}
		return results[n-1], nil
	}}
	ticks := make(chan time.Time)
	var interval time.Duration
	var stopped atomic.Bool
	newReapTicker = func(d time.Duration) (<-chan time.Time, func()) {
		interval = d
		return ticks, func() { stopped.Store(true) }
	}
	t.Cleanup(func() {
		newReapTicker = func(d time.Duration) (<-chan time.Time, func()) {
			ticker := time.NewTicker(d)
			return ticker.C, ticker.Stop
		}
	})
	logs := newSyncBuffer()
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		RunReaper(ctx, engine, logger, 7*time.Second)
		close(done)
	}()
	waitPass := func() {
		t.Helper()
		select {
		case <-passed:
		case <-time.After(5 * time.Second):
			t.Fatal("reaper pass did not run")
		}
	}
	waitPass()
	require.EqualValues(t, 1, calls.Load(), "one pass at start, before any tick")
	for range 3 {
		ticks <- time.Now()
		waitPass()
	}
	require.EqualValues(t, 4, calls.Load(), "one pass per tick")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not return after cancellation")
	}
	require.Equal(t, 7*time.Second, interval)
	require.True(t, stopped.Load(), "the reaper stops its ticker")

	snapshot := logs.snapshot()
	reaped := logRecords(t, snapshot, "assets.sync.runs.reaped")
	require.Len(t, reaped, 2, "one log per pass that reaped something")
	require.EqualValues(t, 2, reaped[0]["runs"])
	require.EqualValues(t, 1, reaped[0]["heads"])
	require.EqualValues(t, 0, reaped[1]["runs"])
	require.EqualValues(t, 3, reaped[1]["heads"])
	require.Len(t, logRecords(t, snapshot, "assets.sync.runs.reap_failed"), 1)
	require.NotContains(t, snapshot.String(), "secret")
}

func TestRunReaperCanceledBeforeStart(t *testing.T) {
	var calls atomic.Int32
	engine := &Engine{reapFn: func(context.Context) (runs.ReapResult, error) {
		calls.Add(1)
		return runs.ReapResult{}, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	RunReaper(ctx, engine, nil, time.Hour)
	require.Zero(t, calls.Load())
}

func TestPruneReapsFirst(t *testing.T) {
	var calls []string
	engine := &Engine{
		reapFn: func(context.Context) (runs.ReapResult, error) {
			calls = append(calls, "reap")
			return runs.ReapResult{Runs: 1}, nil
		},
		pruneFn: func(_ context.Context, days int) (int64, error) {
			calls = append(calls, "prune")
			require.Equal(t, 90, days)
			return 4, nil
		},
	}
	deleted, err := engine.PruneSyncRuns(context.Background(), 90)
	require.NoError(t, err)
	require.EqualValues(t, 4, deleted)
	require.Equal(t, []string{"reap", "prune"}, calls)

	calls = nil
	engine.reapFn = func(context.Context) (runs.ReapResult, error) {
		calls = append(calls, "reap")
		return runs.ReapResult{}, errors.New("secret raw database failure")
	}
	_, err = engine.PruneSyncRuns(context.Background(), 90)
	biz, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeDBError, biz.Code)
	require.NotContains(t, err.Error(), "secret")
	require.Equal(t, []string{"reap"}, calls, "nothing is pruned when the reaper fails")
}
