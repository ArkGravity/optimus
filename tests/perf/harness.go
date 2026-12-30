//go:build dbtest

// Package perf holds the opt-in Phase 1B performance harness. Every test
// skips unless OPTIMUS_PERF=1; results are logged and, when OPTIMUS_PERF_OUT
// names a directory, written there as Markdown. Timings are measurements,
// not unit tests: budgets are reported with t.Errorf only where the spec
// sets one.
package perf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"sort"
	"strconv"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
)

// iterations is the number of timed runs per case: 30 per the spec.
// OPTIMUS_PERF_ITERATIONS overrides it for quick local runs only; published
// numbers use the default.
var iterations = func() int {
	if n, err := strconv.Atoi(os.Getenv("OPTIMUS_PERF_ITERATIONS")); err == nil && n > 0 {
		return n
	}
	return 30
}()

var (
	regions       = []string{"us-east-1", "us-west-2", "eu-west-1", "eu-central-1", "ap-southeast-1"}
	resourceTypes = []string{"instance", "network", "database", "security_group"}
)

// requirePerf skips the test unless the harness is enabled.
func requirePerf(t *testing.T) {
	t.Helper()
	if os.Getenv("OPTIMUS_PERF") != "1" {
		t.Skip("set OPTIMUS_PERF=1 to run the performance harness")
	}
}

// startDB boots a migrated PostgreSQL 17 instance with a quiet logger.
func startDB(t *testing.T) *gorm.DB {
	t.Helper()
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(teardown)
	return gdb.Session(&gorm.Session{Logger: logger.Discard})
}

// timeIt runs fn n times and returns the p50 and p95 durations.
func timeIt(t *testing.T, n int, fn func()) (p50, p95 time.Duration) {
	t.Helper()
	ds := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		start := time.Now()
		fn()
		ds = append(ds, time.Since(start))
	}
	return quantiles(ds)
}

// quantiles returns the p50 and p95 of ds: p50 is the upper median
// (s[n/2], the 16th of 30 samples), p95 the nearest rank.
func quantiles(ds []time.Duration) (p50, p95 time.Duration) {
	if len(ds) == 0 {
		return 0, 0
	}
	s := append([]time.Duration{}, ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2], s[min(len(s)-1, len(s)*95/100)]
}

// stageTable copies target into staged ("stage_<target>") once, so restore
// can rebuild an identical starting state.
func stageTable(t *testing.T, gdb *gorm.DB, target string) string {
	t.Helper()
	staged := "stage_" + target
	require.NoError(t, gdb.Exec("DROP TABLE IF EXISTS "+staged).Error)
	require.NoError(t, gdb.Exec("CREATE TABLE "+staged+" AS SELECT * FROM "+target).Error)
	return staged
}

// restore rebuilds the staged table's target ("stage_<target>") outside any
// timing: truncate, INSERT … SELECT from the staged copy, then ANALYZE.
func restore(t *testing.T, gdb *gorm.DB, staged string) {
	t.Helper()
	target := strings.TrimPrefix(staged, "stage_")
	require.NotEqual(t, staged, target, "staged tables are named stage_<target>")
	require.NoError(t, gdb.Exec("TRUNCATE "+target).Error)
	require.NoError(t, gdb.Exec("INSERT INTO "+target+" SELECT * FROM "+staged).Error)
	require.NoError(t, gdb.Exec("ANALYZE "+target).Error)
}

// contenderLockWait blocks until start is closed (the publish transaction
// then holds the account lock), updates the account row and returns how long
// that UPDATE waited. Callers run it in their own goroutine; it reports
// failures with t.Errorf, which is safe off the test goroutine.
func contenderLockWait(t *testing.T, gdb *gorm.DB, accountID uint64, start <-chan struct{}) time.Duration {
	<-start
	begin := time.Now()
	if err := gdb.Exec(`UPDATE cloud_accounts SET updated_at = updated_at WHERE id = ?`, accountID).Error; err != nil {
		t.Errorf("contender update: %v", err)
	}
	return time.Since(begin)
}

// heapHighWater samples the live heap every 1 ms while fn runs and returns
// the peak above the starting heap, and the bytes allocated during fn.
func heapHighWater(fn func()) (peak uint64, allocs uint64) {
	runtime.GC()
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(samples)
	base, allocBase := samples[0].Value.Uint64(), samples[1].Value.Uint64()
	var mu gosync.Mutex
	high := base
	stop := make(chan struct{})
	var wg gosync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		local := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				metrics.Read(local)
				mu.Lock()
				high = max(high, local[0].Value.Uint64())
				mu.Unlock()
			}
		}
	}()
	fn()
	close(stop)
	wg.Wait()
	metrics.Read(samples)
	mu.Lock()
	defer mu.Unlock()
	high = max(high, samples[0].Value.Uint64())
	return high - base, samples[1].Value.Uint64() - allocBase
}

// walBytes reads the cluster's WAL insert position in bytes. Deltas around
// a call on an otherwise idle instance are the WAL it wrote. pg_stat_wal's
// wal_bytes is flushed by backends asynchronously (up to a second late), so
// it under-reports short calls; the insert LSN is exact.
func walBytes(t *testing.T, gdb *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, gdb.Raw(`SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '0/0')::bigint`).Scan(&n).Error)
	return n
}

// explain returns EXPLAIN (ANALYZE, BUFFERS) of sql run inside a transaction
// that is rolled back, so plans of mutating statements leave no trace.
func explain(t *testing.T, gdb *gorm.DB, sql string, args ...any) string {
	t.Helper()
	var plan []string
	tx := gdb.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Raw("EXPLAIN (ANALYZE, BUFFERS) "+sql, args...).Scan(&plan).Error)
	return strings.Join(plan, "\n")
}

// explainTx returns EXPLAIN (ANALYZE, BUFFERS) of sql run on the supplied
// transaction, which must be the read transaction the statement ran in (its
// isolation, read-only mode, JIT setting and as_of). The bound SQL and its
// typed arguments go straight to the transaction's connection, bypassing
// GORM's placeholder rewriting, so a captured statement replays exactly.
func explainTx(t *testing.T, tx *gorm.DB, sql string, args ...any) string {
	t.Helper()
	rows, err := tx.Statement.ConnPool.QueryContext(bg, "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	return strings.Join(plan, "\n")
}

// report collects one test's Markdown output.
type report struct {
	t    *testing.T
	name string
	b    strings.Builder
}

func newReport(t *testing.T, name string) *report {
	r := &report{t: t, name: name}
	t.Cleanup(r.flush)
	return r
}

func (r *report) printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	r.t.Log(strings.TrimRight(line, "\n"))
	r.b.WriteString(line)
	if !strings.HasSuffix(line, "\n") {
		r.b.WriteString("\n")
	}
}

func (r *report) plan(title, plan string) {
	r.b.WriteString("\n" + title + "\n\n```\n" + plan + "\n```\n\n")
	r.t.Logf("%s\n%s", title, plan)
}

func (r *report) flush() {
	dir := os.Getenv("OPTIMUS_PERF_OUT")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.t.Logf("perf report: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, r.name+".md"), []byte(r.b.String()), 0o644); err != nil {
		r.t.Logf("perf report: %v", err)
	}
}

func ms(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000) }

func mib(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }

func pgArray(values []string) string { return "{" + strings.Join(values, ",") + "}" }

var bg = context.Background()
