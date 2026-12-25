//go:build dbtest

// Package explain records query plans for the inventory search and sync
// health reads at fixed data sizes. It is a measurement harness, not a gate:
// it runs only with OPTIMUS_EXPLAIN=1 and writes EXPLAIN (ANALYZE, BUFFERS)
// output to OPTIMUS_EXPLAIN_OUT (default: test log only).
package explain_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

const (
	accounts   = 20
	iterations = 30
	bound      = 20 * time.Minute
)

var (
	regions       = []string{"us-east-1", "us-west-2", "eu-west-1", "eu-central-1", "ap-southeast-1"}
	resourceTypes = []string{"instance", "network", "database", "security_group"}
)

// captureLogger keeps the interpolated SQL of every statement.
type captureLogger struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *captureLogger) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}
func (c *captureLogger) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

func TestExplainSearchAndHealth(t *testing.T) {
	if os.Getenv("OPTIMUS_EXPLAIN") != "1" {
		t.Skip("set OPTIMUS_EXPLAIN=1 to record query plans")
	}
	for _, rows := range []int{5_000, 50_000} {
		t.Run(fmt.Sprintf("rows=%d", rows), func(t *testing.T) { measure(t, rows) })
	}
}

func measure(t *testing.T, rows int) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(teardown)
	seed(t, gdb, rows)

	capture := &captureLogger{Interface: logger.Discard}
	traced := gdb.Session(&gorm.Session{Logger: capture})
	ctx := context.Background()
	healthRepo := runs.NewRepo(traced)
	searchRepo := query.NewRepo(traced)
	var firstAccount uint64
	require.NoError(t, gdb.Raw("SELECT min(id) FROM cloud_accounts").Scan(&firstAccount).Error)

	cases := []struct {
		name string
		call func() error
	}{
		{"health all accounts page 1", func() error {
			_, _, _, err := healthRepo.Health(ctx, scope.System(), runs.HealthFilter{Page: 1, Size: 20}, bound)
			return err
		}},
		{"health one account", func() error {
			_, _, _, err := healthRepo.Health(ctx, scope.System(), runs.HealthFilter{AccountID: firstAccount, Page: 1, Size: 20}, bound)
			return err
		}},
		{"health state=failed", func() error {
			_, _, _, err := healthRepo.Health(ctx, scope.System(), runs.HealthFilter{State: "failed", Page: 1, Size: 20}, bound)
			return err
		}},
		{"search instance text", func() error {
			_, _, err := searchRepo.Search(ctx, scope.System(), query.SearchCriteria{Family: "instance", Match: query.MatchText, Text: "web-4242", Filter: query.Filter{Page: 1, Size: 10}})
			return err
		}},
		{"search instance ip", func() error {
			_, _, err := searchRepo.Search(ctx, scope.System(), query.SearchCriteria{Family: "instance", Match: query.MatchIP, IP: "10.0.16.146", Filter: query.Filter{Page: 1, Size: 10}})
			return err
		}},
		{"search instance tag pair", func() error {
			_, _, err := searchRepo.Search(ctx, scope.System(), query.SearchCriteria{Family: "instance", Match: query.MatchTagPair, TagPairKey: "app", TagPairValue: "app-42", Filter: query.Filter{Page: 1, Size: 10}})
			return err
		}},
	}

	var report strings.Builder
	fmt.Fprintf(&report, "# rows=%d (aws_instances=%d, assets_sync_runs=%d)\n\n", rows, rows, countRuns(t, gdb))
	for _, c := range cases {
		require.NoError(t, c.call()) // warm-up; also captures the statements
		statements := capture.take()
		durations := make([]time.Duration, 0, iterations)
		for i := 0; i < iterations; i++ {
			start := time.Now()
			require.NoError(t, c.call())
			durations = append(durations, time.Since(start))
		}
		capture.take()
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		p50, p95 := durations[iterations/2], durations[iterations*95/100]
		fmt.Fprintf(&report, "## %s\nrepository call over %d runs: p50 %s, p95 %s\n\n", c.name, iterations, p50.Round(10*time.Microsecond), p95.Round(10*time.Microsecond))
		for _, sql := range statements {
			head := strings.ToUpper(strings.TrimSpace(sql))
			if !strings.HasPrefix(head, "SELECT") && !strings.HasPrefix(head, "WITH") {
				continue
			}
			var plan []string
			require.NoError(t, gdb.Raw("EXPLAIN (ANALYZE, BUFFERS) "+sql).Scan(&plan).Error)
			fmt.Fprintf(&report, "```\n%s\n```\n\n", strings.Join(plan, "\n"))
		}
		t.Logf("%s: p50 %s p95 %s", c.name, p50, p95)
	}
	if dir := os.Getenv("OPTIMUS_EXPLAIN_OUT"); dir != "" {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("explain-%d.md", rows)), []byte(report.String()), 0o644))
	}
}

// seed creates accounts, rows aws_instances and about rows sync runs: 400
// units (20 accounts x 5 regions x 4 types) plus one planning run per account
// per cycle, every 15 minutes, a share of them empty or failed.
func seed(t *testing.T, gdb *gorm.DB, rows int) {
	key := dbtest.SeedCloudKey(t, gdb, "explain-key")
	for i := 0; i < accounts; i++ {
		dbtest.SeedCloudAccount(t, gdb, key.ID, fmt.Sprintf("explain-account-%02d", i), regions...)
	}
	perUnit := rows / (accounts*len(regions)*len(resourceTypes) + accounts)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (cloud_account_id, provider, location_type, location, region, scope_revision, resource_type, started_at, finished_at, status, items_seen, error_code, trigger)
SELECT a.id, 'aws', 'region', r.region, r.region, a.scope_revision, rt.rt,
       now() - g * interval '15 minutes', now() - g * interval '15 minutes' + interval '2 seconds',
       CASE WHEN g % 17 = 0 THEN 'failed' ELSE 'success' END,
       CASE WHEN g % 5 = 0 THEN 0 ELSE 10 END,
       CASE WHEN g % 17 = 0 THEN 43204 ELSE 0 END, 'cron'
FROM cloud_accounts a
CROSS JOIN unnest(?::text[]) r(region)
CROSS JOIN unnest(?::text[]) rt(rt)
CROSS JOIN generate_series(1, ?) g`, pgArray(regions), pgArray(resourceTypes), perUnit).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO assets_sync_runs (cloud_account_id, provider, location_type, location, region, scope_revision, resource_type, started_at, finished_at, status, trigger)
SELECT a.id, 'aws', 'global', '', '', a.scope_revision, 'planning',
       now() - g * interval '15 minutes' - interval '5 seconds', now() - g * interval '15 minutes', 'success', 'cron'
FROM cloud_accounts a CROSS JOIN generate_series(1, ?) g`, perUnit).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_instances (cloud_account_id, region, instance_id, name, state, private_ip, availability_zone, tags, tags_observed_at, last_seen_at)
SELECT (SELECT min(id) FROM cloud_accounts) + g % ?, (?::text[])[1 + g % ?], 'i-' || lpad(to_hex(g), 12, '0'), 'web-' || g, 'running',
       ('10.' || (g / 65536) % 256 || '.' || (g / 256) % 256 || '.' || g % 256)::inet, (?::text[])[1 + g % ?] || 'a',
       jsonb_build_object('env', CASE WHEN g % 3 = 0 THEN 'prod' ELSE 'dev' END, 'app', 'app-' || g % 100), now(), now()
FROM generate_series(1, ?) g`, accounts, pgArray(regions), len(regions), pgArray(regions), len(regions), rows).Error)
	require.NoError(t, gdb.Exec("ANALYZE assets_sync_runs; ANALYZE aws_instances; ANALYZE cloud_accounts").Error)
}

func countRuns(t *testing.T, gdb *gorm.DB) int64 {
	var n int64
	require.NoError(t, gdb.Raw("SELECT count(*) FROM assets_sync_runs").Scan(&n).Error)
	return n
}

func pgArray(values []string) string { return "{" + strings.Join(values, ",") + "}" }
