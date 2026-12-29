//go:build dbtest

package perf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// timingBudgetsEnforced: the instrumentation-free run decides every timing
// budget (spec: if race and plain timings disagree, the plain run decides).
// -race runs report timing breaches without failing; heap and change-count
// checks are enforced in both.
const timingBudgetsEnforced = !raceEnabled

// volumeLimitBytes is the spec's 2 GB change-volume budget, in decimal bytes
// (stricter than 2 GiB).
const volumeLimitBytes = 2_000_000_000

// changeSize is the row count and storage of assets_changes; differences
// between two readings are what a sample added.
type changeSize struct{ Rows, Heap, Toast, Index, Total int64 }

func (c changeSize) minus(o changeSize) changeSize {
	return changeSize{c.Rows - o.Rows, c.Heap - o.Heap, c.Toast - o.Toast, c.Index - o.Index, c.Total - o.Total}
}

func changeSizes(t *testing.T, gdb *gorm.DB) changeSize {
	t.Helper()
	var c changeSize
	require.NoError(t, gdb.Raw(`SELECT (SELECT count(*) FROM assets_changes) AS rows,
  pg_relation_size('assets_changes') AS heap,
  COALESCE((SELECT pg_total_relation_size(reltoastrelid) FROM pg_class WHERE oid = 'assets_changes'::regclass AND reltoastrelid <> 0), 0) AS toast,
  pg_indexes_size('assets_changes') AS index,
  pg_total_relation_size('assets_changes') AS total`).Scan(&c).Error)
	return c
}

// changeKinds counts assets_changes rows by kind.
func changeKinds(t *testing.T, gdb *gorm.DB) map[string]int64 {
	t.Helper()
	var rows []struct {
		Kind string
		N    int64
	}
	require.NoError(t, gdb.Raw(`SELECT kind, count(*) AS n FROM assets_changes GROUP BY kind`).Scan(&rows).Error)
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Kind] = r.N
	}
	return out
}

// seedBaselineUnit writes the unit row with an established baseline, so a
// recording publish compares instead of baselining.
func (e *publishEnv) seedBaselineUnit(resourceType string) {
	at := time.Now().Add(-time.Hour)
	env := &assetstest.Env{DB: e.gdb, Account: &e.acc, Runs: e.repo}
	env.SeedUnit(e.t, unitspec.Unit{Provider: "aws", ResourceType: resourceType, LocationType: "region", Location: publishRegion, Region: publishRegion}, &at, nil, nil)
}

// variantStats aggregates one variant's samples.
type variantStats struct {
	tx50, tx95, w50, w95 time.Duration
	peak                 uint64 // max over samples
	alloc50, wal50       int64
	changes              changeSize // p50 of each component
}

func p50Int(vs []int64) int64 {
	if len(vs) == 0 {
		return 0
	}
	s := append([]int64{}, vs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

func aggregate(samples []publishSample) variantStats {
	var tx, wait []time.Duration
	var allocs, wals, rows, heap, toast, idx, total []int64
	var v variantStats
	for _, s := range samples {
		tx = append(tx, s.tx)
		wait = append(wait, s.wait)
		allocs = append(allocs, int64(s.allocs))
		wals = append(wals, s.wal)
		rows, heap, toast = append(rows, s.changes.Rows), append(heap, s.changes.Heap), append(toast, s.changes.Toast)
		idx, total = append(idx, s.changes.Index), append(total, s.changes.Total)
		v.peak = max(v.peak, s.peak)
	}
	v.tx50, v.tx95 = quantiles(tx)
	v.w50, v.w95 = quantiles(wait)
	v.alloc50, v.wal50 = p50Int(allocs), p50Int(wals)
	v.changes = changeSize{p50Int(rows), p50Int(heap), p50Int(toast), p50Int(idx), p50Int(total)}
	return v
}

// verdicts collects budget results for one report row.
type verdicts struct {
	t    *testing.T
	rep  *report
	over []string
}

// check records a breach: t.Errorf when enforced, otherwise reported only.
func (v *verdicts) check(ok, enforced bool, format string, args ...any) {
	if ok {
		return
	}
	msg := fmt.Sprintf(format, args...)
	if enforced {
		v.t.Errorf("%s", msg)
		v.over = append(v.over, "OVER")
		return
	}
	v.rep.printf("- report-only (race detector): %s", msg)
	v.over = append(v.over, "over (race, report-only)")
}

func (v *verdicts) String() string {
	if len(v.over) == 0 {
		return "within"
	}
	return strings.Join(v.over, ", ")
}

// lockGate: contender p95 ≤ transaction p95 + 100 ms, and ≤ 2 s at 5k.
func (v *verdicts) lockGate(name string, n int, s variantStats) {
	v.check(s.w95 <= s.tx95+100*time.Millisecond, timingBudgetsEnforced,
		"%s: contender lock wait p95 %s exceeds transaction p95 + 100 ms (%s)", name, ms(s.w95), ms(s.tx95+100*time.Millisecond))
	if n == 5_000 {
		v.check(s.w95 <= 2*time.Second, timingBudgetsEnforced, "%s: contender lock wait p95 %s exceeds 2 s at 5k", name, ms(s.w95))
	}
}

// heapGate: heap high-water ≤ 64 MiB above off at 50k (max over samples).
func (v *verdicts) heapGate(name string, n int, off, on variantStats) {
	if n != 50_000 {
		return
	}
	delta := int64(on.peak) - int64(off.peak)
	v.check(delta <= 64<<20, true, "%s: heap high-water %s above off exceeds 64 MiB", name, mib(delta))
}

func changeCols(c changeSize) string {
	return fmt.Sprintf("%d | %s / %s / %s", c.Rows, mib(c.Heap), mib(c.Toast), mib(c.Index))
}

func statsRow(rep *report, name string, n int, variant string, s variantStats, verdict string) {
	rep.printf("| %s | %d | %s | %s / %s | %s / %s | %s | %s | %s | %s | %s |", name, n, variant, ms(s.tx50), ms(s.tx95), ms(s.w50), ms(s.w95),
		mib(int64(s.peak)), mib(s.alloc50), mib(s.wal50), changeCols(s.changes), verdict)
}

const variantHeader = "| scenario | N | recording | tx p50 / p95 | lock wait p50 / p95 | heap high-water (max) | allocations (p50) | WAL (p50) | change rows | change heap / TOAST / index | budgets |"
const variantRule = "|---|---|---|---|---|---|---|---|---|---|---|"

// publishScenario is one publish case with its expected change counts when
// recording is on (off always expects none).
type publishScenario struct {
	name       string
	publish    func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error)
	want       map[string]int64
	zeroChange bool // zero-change overhead budget at 50k
	massChange bool // mass change 50k p95 ≤ 10 s
	baseline   bool // a genuinely new unit: on must establish the baseline
}

// runPublishScenario measures off and on, interleaved (alternating order per
// iteration) after one warm-up each, asserting change counts outside timing.
func (e *publishEnv) runPublishScenario(rep *report, resourceType string, staged []string, n int, sc publishScenario) {
	t := e.t
	sample := func(on bool) publishSample {
		s := e.measurePublish(resourceType, staged, on, sc.publish)
		want := map[string]int64{}
		if on {
			want = sc.want
		}
		require.Equal(t, want, changeKinds(t, e.gdb), "%s N=%d recording=%v: change rows by kind", sc.name, n, on)
		if sc.baseline {
			var established bool
			require.NoError(t, e.gdb.Raw(`SELECT change_baseline_at IS NOT NULL FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ?`, e.acc.ID, resourceType).Scan(&established).Error)
			require.Equal(t, on, established, "%s: baseline established only when recording", sc.name)
		}
		return s
	}
	sample(false) // warm-up
	sample(true)
	var off, on []publishSample
	for i := 0; i < iterations; i++ {
		for _, rec := range []bool{i%2 == 1, i%2 == 0} {
			if rec {
				on = append(on, sample(true))
			} else {
				off = append(off, sample(false))
			}
		}
	}
	offS, onS := aggregate(off), aggregate(on)
	vOff := &verdicts{t: t, rep: rep}
	vOff.lockGate(sc.name+" (off)", n, offS)
	vOn := &verdicts{t: t, rep: rep}
	vOn.lockGate(sc.name+" (on)", n, onS)
	vOn.heapGate(sc.name, n, offS, onS)
	if sc.zeroChange && n == 50_000 {
		allowed := max(offS.tx95*3/10, 500*time.Millisecond)
		vOn.check(onS.tx95-offS.tx95 <= allowed, timingBudgetsEnforced, "%s: zero-change overhead p95 %s exceeds max(30%% of off p95, 500 ms) = %s",
			sc.name, ms(onS.tx95-offS.tx95), ms(allowed))
	}
	if sc.massChange && n == 50_000 {
		vOn.check(onS.tx95 <= 10*time.Second, timingBudgetsEnforced, "%s: mass change p95 %s exceeds 10 s", sc.name, ms(onS.tx95))
	}
	statsRow(rep, sc.name, n, "off", offS, vOff.String())
	statsRow(rep, sc.name, n, "on", onS, vOn.String())
	overhead := onS.tx95 - offS.tx95
	pct := 0.0
	if offS.tx95 > 0 {
		pct = 100 * float64(overhead) / float64(offS.tx95)
	}
	rep.printf("| %s | %d | on − off | %s / %s (%+.0f %% p95) | | %s | %s | | | | |", sc.name, n, ms(onS.tx50-offS.tx50), ms(overhead), pct,
		mib(int64(onS.peak)-int64(offS.peak)), mib(onS.alloc50-offS.alloc50))
}

func instancePublisher(template []models.AWSInstance) func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
	return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
		items := append([]models.AWSInstance(nil), template...)
		deleted, err := assetsync.UpsertInstancesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
		return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
	}
}

func networkPublisher(vpcTemplate []models.AWSVPC, subnetTemplate []models.AWSSubnet) func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
	return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
		vpcs := append([]models.AWSVPC(nil), vpcTemplate...)
		subnets := append([]models.AWSSubnet(nil), subnetTemplate...)
		dv, ds, err := assetsync.UpsertVPCsAndSubnetsTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, vpcs, subnets)
		return assetsync.Stats{Seen: int64(len(vpcs) + len(subnets)), SoftDeleted: dv + ds}, err
	}
}

// TestPerfChangesPublish measures change capture (recording on) against the
// PR 1 publish path (off) on one AWS instance unit and one AWS network unit.
func TestPerfChangesPublish(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "changes-publish")
	rep.printf("## Change capture on publish (recording off vs on; %d iterations each, interleaved, restored outside timing; race detector %v)\n", iterations, raceEnabled)
	rep.printf("%s\n%s", variantHeader, variantRule)
	for _, n := range []int{1_000, 5_000, 50_000} {
		t.Run(fmt.Sprintf("instance N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedInstances(t, e.gdb, e.acc.ID, n)
			e.seedBaselineUnit("instance")
			staged := []string{stageTable(t, e.gdb, "aws_instances"), stageTable(t, e.gdb, "assets_sync_units"), stageTable(t, e.gdb, "assets_changes")}
			e.runPublishScenario(rep, "instance", staged, n, publishScenario{name: "instance zero-change", publish: instancePublisher(instanceZeroChange(n)),
				want: map[string]int64{}, zeroChange: true})
			e.runPublishScenario(rep, "instance", staged, n, publishScenario{name: "instance mass-change", publish: instancePublisher(instanceMassChange(n)),
				want: map[string]int64{
					changes.KindUpdated: int64(n - n/10), changes.KindFirstSeen: int64(n / 10),
					changes.KindMissingSweep: int64(n / 10), changes.KindReappeared: int64(n / 20),
				}, massChange: true})
		})
		t.Run(fmt.Sprintf("network N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedNetwork(t, e.gdb, e.acc.ID, n)
			e.seedBaselineUnit("network")
			staged := []string{stageTable(t, e.gdb, "aws_vpcs"), stageTable(t, e.gdb, "aws_subnets"), stageTable(t, e.gdb, "assets_sync_units"), stageTable(t, e.gdb, "assets_changes")}
			e.runPublishScenario(rep, "network", staged, n, publishScenario{name: "network zero-change", publish: networkPublisher(networkSets(n, false)),
				want: map[string]int64{}, zeroChange: true})
			e.runPublishScenario(rep, "network", staged, n, publishScenario{name: "network lifecycle churn", publish: networkPublisher(networkSets(n, true)),
				want: map[string]int64{changes.KindFirstSeen: int64(n / 10), changes.KindMissingSweep: int64(n / 10)}})
		})
		// Baseline: a genuinely new unit (no unit row, empty tables), N inserts.
		t.Run(fmt.Sprintf("baseline N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			staged := []string{stageTable(t, e.gdb, "aws_instances"), stageTable(t, e.gdb, "aws_vpcs"), stageTable(t, e.gdb, "aws_subnets"),
				stageTable(t, e.gdb, "assets_sync_units"), stageTable(t, e.gdb, "assets_changes")}
			e.runPublishScenario(rep, "instance", staged, n, publishScenario{name: "instance baseline (new unit)", publish: instancePublisher(instanceZeroChange(n)),
				want: map[string]int64{}, baseline: true})
			e.runPublishScenario(rep, "network", staged, n, publishScenario{name: "network baseline (new unit)", publish: networkPublisher(networkSets(n, false)),
				want: map[string]int64{}, baseline: true})
		})
	}
}

// seedSecurityGroups writes n live security groups (ids 1..n) and n
// tombstones (n+1..2n) in the publish region.
func seedSecurityGroups(t *testing.T, gdb *gorm.DB, accountID uint64, n, tombstones int) {
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_security_groups (cloud_account_id, region, group_id, group_name, name, vpc_id, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT ?, ?, 'sg-' || lpad(to_hex(g), 12, '0'), 'sg-' || g, 'sg-' || g, 'vpc-' || lpad(to_hex(g % 50), 12, '0'),
  jsonb_build_object('app', 'app-' || g % 100),
  CASE WHEN g <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  CASE WHEN g <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  now() - interval '30 days', now() - interval '1 hour',
  CASE WHEN g <= ? THEN NULL ELSE now() - interval '2 days' END
FROM generate_series(1, ?) g`, accountID, publishRegion, n, n, n, n+tombstones).Error)
	require.NoError(t, gdb.Exec("ANALYZE aws_security_groups").Error)
}

var cascadeTables = []string{"aws_instances", "aws_vpcs", "aws_subnets", "aws_security_groups"}

// measureCascade restores the staged tables and times one cascade inside a
// service-equivalent transaction: the account row lock (FindByIDForUpdate,
// as account.Service takes it), the post-lock contender start, the cascade
// UPDATE … RETURNING and the change recorder (enabled or the disabled
// kill-switch path). It asserts N exits (on) or none (off) and untouched
// tombstones outside timing.
func (e *publishEnv) measureCascade(staged []string, source string, n int, on bool) publishSample {
	t := e.t
	for _, s := range staged {
		restore(t, e.gdb, s)
	}
	repo := account.NewRepo(e.gdb)
	recorder := changes.NewRecorder(on)
	start := make(chan struct{})
	waited := make(chan time.Duration, 1)
	go func() { waited <- contenderLockWait(t, e.gdb, e.acc.ID, start) }()
	started := false
	release := func() {
		if !started {
			started = true
			close(start)
		}
	}
	var res account.CascadeResult
	sizeBefore := changeSizes(t, e.gdb)
	walBefore := walBytes(t, e.gdb)
	var sample publishSample
	var err error
	ctx := context.Background()
	sample.peak, sample.allocs = heapHighWater(func() {
		begin := time.Now()
		err = repo.Transaction(ctx, func(tx *gorm.DB) error {
			defer release()
			row, err := repo.FindByIDForUpdate(ctx, tx, e.acc.ID)
			if err != nil {
				return err
			}
			release()
			cc := changes.CascadeContext{AccountID: e.acc.ID, Source: source, ScopeRevision: row.ScopeRevision}
			if source == changes.SourceScopeChange {
				cc.ScopeRevision, cc.Regions = row.ScopeRevision+1, []string{publishRegion}
			}
			res, err = repo.CascadeSoftDeleteResourcesReturning(ctx, tx, cc.AccountID, cc.Regions)
			if err != nil {
				return err
			}
			cc.Now = res.Now
			return recorder.RecordCascadeTx(ctx, tx, cc, res.Rows)
		})
		sample.tx = time.Since(begin)
	})
	require.NoError(t, err)
	sample.wait = <-waited
	sample.wal = walBytes(t, e.gdb) - walBefore
	sample.changes = changeSizes(t, e.gdb).minus(sizeBefore)

	require.EqualValues(t, n, res.Total, "cascade soft-deletes every live row")
	kind := changes.KindScopeRemoved
	if source == changes.SourceAccountDelete {
		kind = changes.KindAccountDeleted
	}
	want := map[string]int64{}
	if on {
		want[kind] = int64(n)
	}
	require.Equal(t, want, changeKinds(t, e.gdb), "%s recording=%v: exits by kind", source, on)
	parts := make([]string, 0, len(cascadeTables))
	for _, table := range cascadeTables {
		parts = append(parts, "SELECT deleted_at FROM "+table+" WHERE cloud_account_id = @acc")
	}
	var counts struct{ Exited, Untouched, Live int64 }
	require.NoError(t, e.gdb.Raw(`SELECT count(*) FILTER (WHERE deleted_at = @now) AS exited,
  count(*) FILTER (WHERE deleted_at <> @now) AS untouched, count(*) FILTER (WHERE deleted_at IS NULL) AS live
FROM (`+strings.Join(parts, " UNION ALL ")+`) AS a`, map[string]any{"acc": e.acc.ID, "now": res.Now}).Scan(&counts).Error)
	require.Equal(t, struct{ Exited, Untouched, Live int64 }{int64(n), int64(n), 0}, counts, "exits written once; tombstones untouched")
	return sample
}

// TestPerfChangesCascade measures region removal and account deletion with
// recording on and off. N is the total live rows per cascade: 40 % instances,
// 10 % VPCs, 40 % subnets, 10 % security groups in one region, plus N
// tombstones of the same mix that must stay untouched.
func TestPerfChangesCascade(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "changes-cascade")
	rep.printf("## Account cascades with change records (recording off vs on; %d iterations each, interleaved, restored outside timing; race detector %v)\n", iterations, raceEnabled)
	rep.printf("%s\n%s", variantHeader, variantRule)
	for _, n := range []int{1_000, 5_000, 50_000} {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedInstances(t, e.gdb, e.acc.ID, n*4/10)
			seedNetwork(t, e.gdb, e.acc.ID, n/2) // n/10 VPCs and 4n/10 subnets
			seedSecurityGroups(t, e.gdb, e.acc.ID, n/10, n/10)
			staged := make([]string, 0, len(cascadeTables)+2)
			for _, table := range append(append([]string{}, cascadeTables...), "assets_sync_units", "assets_changes") {
				staged = append(staged, stageTable(t, e.gdb, table))
			}
			for _, c := range []struct{ name, source string }{
				{"region removal", changes.SourceScopeChange},
				{"account deletion", changes.SourceAccountDelete},
			} {
				e.measureCascade(staged, c.source, n, false) // warm-up
				e.measureCascade(staged, c.source, n, true)
				var off, on []publishSample
				for i := 0; i < iterations; i++ {
					for _, rec := range []bool{i%2 == 1, i%2 == 0} {
						if rec {
							on = append(on, e.measureCascade(staged, c.source, n, true))
						} else {
							off = append(off, e.measureCascade(staged, c.source, n, false))
						}
					}
				}
				offS, onS := aggregate(off), aggregate(on)
				vOff := &verdicts{t: t, rep: rep}
				vOff.lockGate(c.name+" (off)", n, offS)
				vOn := &verdicts{t: t, rep: rep}
				vOn.lockGate(c.name+" (on)", n, onS)
				vOn.heapGate(c.name, n, offS, onS)
				if n == 50_000 {
					vOn.check(onS.tx95 <= 10*time.Second, timingBudgetsEnforced, "%s: cascade p95 %s exceeds 10 s", c.name, ms(onS.tx95))
				}
				statsRow(rep, c.name, n, "off", offS, vOff.String())
				statsRow(rep, c.name, n, "on", onS, vOn.String())
			}
		})
	}
}

// configuredRetention is the shipped positive change-retention default: the
// built-in default and configs/config.yaml must agree. Shell OPTIMUS_*
// overrides are cleared first, so neither load can be resized by them.
func configuredRetention(t *testing.T) int {
	t.Helper()
	assetstest.IsolateConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600))
	defaults, err := config.Load(path)
	require.NoError(t, err)
	shipped, err := config.Load(filepath.Join("..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, defaults.Assets.ChangeRetentionDays, shipped.Assets.ChangeRetentionDays, "built-in default and configs/config.yaml agree")
	require.Positive(t, shipped.Assets.ChangeRetentionDays, "change retention default must be positive")
	require.True(t, shipped.Assets.ChangeRecordsEnabled, "effective default: change records enabled")
	require.Equal(t, 180, shipped.Assets.ChangeRetentionDays, "effective default change retention")
	return shipped.Assets.ChangeRetentionDays
}

// seedVolumeFamilies writes n live VPCs, subnets (VPC:subnet 1:1),
// databases and security groups (ids 1..n, no tombstones).
func seedVolumeFamilies(t *testing.T, gdb *gorm.DB, accountID uint64, n int) {
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_vpcs (cloud_account_id, region, vpc_id, name, cidr_block, is_default, state, tags, tags_observed_at, last_seen_at, created_at, updated_at)
SELECT ?, ?, 'vpc-' || lpad(to_hex(v), 12, '0'), 'vpc-' || v, ('10.' || v % 256 || '.0.0/16')::cidr, false, 'available',
  jsonb_build_object('app', 'app-' || v % 100), now() - interval '1 hour', now() - interval '1 hour', now() - interval '30 days', now() - interval '1 hour'
FROM generate_series(1, ?) v`, accountID, publishRegion, n).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_subnets (cloud_account_id, region, subnet_id, vpc_id, cidr_block, availability_zone, name, tags, tags_observed_at, last_seen_at, created_at, updated_at)
SELECT ?, ?, 'subnet-' || lpad(to_hex(s), 12, '0'), 'vpc-' || lpad(to_hex(s), 12, '0'), ('10.' || s % 256 || '.' || (s / 256) % 256 || '.0/24')::cidr,
  ? || 'a', 'subnet-' || s, jsonb_build_object('app', 'app-' || s % 100), now() - interval '1 hour', now() - interval '1 hour', now() - interval '30 days', now() - interval '1 hour'
FROM generate_series(1, ?) s`, accountID, publishRegion, publishRegion, n).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_databases (cloud_account_id, region, db_instance_id, engine, engine_version, instance_class, status, publicly_accessible, tags, tags_observed_at, last_seen_at, created_at, updated_at)
SELECT ?, ?, 'db-' || lpad(to_hex(g), 12, '0'), 'postgres', '16.3', 'db.t3.micro', 'available', false,
  jsonb_build_object('app', 'app-' || g % 100), now() - interval '1 hour', now() - interval '1 hour', now() - interval '30 days', now() - interval '1 hour'
FROM generate_series(1, ?) g`, accountID, publishRegion, n).Error)
	seedSecurityGroups(t, gdb, accountID, n, 0)
	require.NoError(t, gdb.Exec("ANALYZE aws_vpcs; ANALYZE aws_subnets; ANALYZE aws_databases").Error)
}

func volSubnetItem(s int) models.AWSSubnet {
	cidr := fmt.Sprintf("10.%d.%d.0/24", s%256, s/256%256)
	return models.AWSSubnet{SubnetID: fmt.Sprintf("subnet-%012x", s), VPCID: fmt.Sprintf("vpc-%012x", s), CIDRBlock: &cidr,
		AvailabilityZone: publishRegion + "a", Name: fmt.Sprintf("subnet-%d", s), Tags: appTags(s), TagsObserved: true}
}

func volDatabaseItem(g int) models.AWSDatabase {
	return models.AWSDatabase{DBInstanceID: fmt.Sprintf("db-%012x", g), Engine: "postgres", EngineVersion: "16.3", InstanceClass: "db.t3.micro",
		Status: "available", Tags: appTags(g), TagsObserved: true}
}

func volSecurityGroupItem(g int) models.AWSSecurityGroup {
	return models.AWSSecurityGroup{GroupID: fmt.Sprintf("sg-%012x", g), GroupName: fmt.Sprintf("sg-%d", g), Name: fmt.Sprintf("sg-%d", g),
		VPCID: fmt.Sprintf("vpc-%012x", g%50), InboundRules: datatypes.JSON("[]"), OutboundRules: datatypes.JSON("[]"), Tags: appTags(g), TagsObserved: true}
}

// volumeIDs lists one family's ids: 1..n, or for a day 1 %
// deleted (id % 100 == 1) and 1 % created (n/100 ids from from) on distinct rows.
func volumeIDs(n, from int, day bool) []int {
	ids := make([]int, 0, n+n/100)
	for g := 1; g <= n; g++ {
		if day && g%100 == 1 {
			continue
		}
		ids = append(ids, g)
	}
	if day {
		for g := from; g < from+n/100; g++ {
			ids = append(ids, g)
		}
	}
	return ids
}

// volumeInstances: day applies 2 % status changes (id % 50 == 2) and 0.5 %
// address changes (id % 200 == 3) to disjoint survivors, plus the lifecycle
// churn; creates start after the seeded tombstones (2n+1).
func volumeInstances(n int, day bool) []models.AWSInstance {
	var out []models.AWSInstance
	for _, g := range volumeIDs(n, 2*n+1, day) {
		it := instanceItem(g)
		if day && g <= n && g%50 == 2 {
			it.State = "stopped"
		}
		if day && g <= n && g%200 == 3 {
			it.PrivateIP = ipOf(g + 3*n)
		}
		out = append(out, it)
	}
	return out
}

// TestPerfChangesVolume sizes change retention: one simulated day of the
// spec's churn model through real captures at 50,000 live rows per family
// (all five AWS families), projected to the configured retention and to
// 180 days against 2 GB.
func TestPerfChangesVolume(t *testing.T) {
	requirePerf(t)
	retention := configuredRetention(t)
	const n = 50_000
	rep := newReport(t, "changes-volume")
	e := newPublishEnv(t)
	seedInstances(t, e.gdb, e.acc.ID, n) // n live + n tombstones (left alone)
	seedVolumeFamilies(t, e.gdb, e.acc.ID, n)

	type unitCase struct {
		resourceType string
		publish      func(day bool) func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error)
		want         map[string]int64
	}
	lifecycle := func(families int64) map[string]int64 {
		return map[string]int64{changes.KindFirstSeen: families * n / 100, changes.KindMissingSweep: families * n / 100}
	}
	instanceWant := lifecycle(1)
	instanceWant[changes.KindUpdated] = n*2/100 + n*5/1000
	units := []unitCase{
		{"instance", func(day bool) func(context.Context, *gorm.DB, assetsync.Unit) (assetsync.Stats, error) {
			return instancePublisher(volumeInstances(n, day))
		}, instanceWant},
		{"network", func(day bool) func(context.Context, *gorm.DB, assetsync.Unit) (assetsync.Stats, error) {
			var vpcs []models.AWSVPC
			var subnets []models.AWSSubnet
			for _, g := range volumeIDs(n, n+1, day) {
				vpcs, subnets = append(vpcs, vpcItem(g)), append(subnets, volSubnetItem(g))
			}
			return networkPublisher(vpcs, subnets)
		}, lifecycle(2)},
		{"database", func(day bool) func(context.Context, *gorm.DB, assetsync.Unit) (assetsync.Stats, error) {
			var template []models.AWSDatabase
			for _, g := range volumeIDs(n, n+1, day) {
				template = append(template, volDatabaseItem(g))
			}
			return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
				items := append([]models.AWSDatabase(nil), template...)
				deleted, err := assetsync.UpsertDatabasesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
				return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
			}
		}, lifecycle(1)},
		{"security_group", func(day bool) func(context.Context, *gorm.DB, assetsync.Unit) (assetsync.Stats, error) {
			var template []models.AWSSecurityGroup
			for _, g := range volumeIDs(n, n+1, day) {
				template = append(template, volSecurityGroupItem(g))
			}
			return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
				items := append([]models.AWSSecurityGroup(nil), template...)
				deleted, err := assetsync.UpsertSecurityGroupsTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
				return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
			}
		}, lifecycle(1)},
	}

	// Establish every baseline with a recording publish of the unchanged
	// fleet (new units: baseline mode, no rows).
	for _, u := range units {
		e.measurePublish(u.resourceType, nil, true, u.publish(false))
		var established bool
		require.NoError(t, e.gdb.Raw(`SELECT change_baseline_at IS NOT NULL FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ?`, e.acc.ID, u.resourceType).Scan(&established).Error)
		require.True(t, established, "%s baseline established", u.resourceType)
	}
	require.Empty(t, changeKinds(t, e.gdb), "baselines record nothing")

	// One simulated day: a recording publish per unit with the churn model.
	rep.printf("## Change volume (one simulated day at %d live rows per family, five AWS families; race detector %v)\n", n, raceEnabled)
	rep.printf("| unit | tx | change rows |\n|---|---|---|")
	total := map[string]int64{}
	for _, u := range units {
		before := changeKinds(t, e.gdb)
		s := e.measurePublish(u.resourceType, nil, true, u.publish(true))
		after := changeKinds(t, e.gdb)
		delta := map[string]int64{}
		for k, v := range after {
			if d := v - before[k]; d != 0 {
				delta[k] = d
			}
		}
		require.Equal(t, u.want, delta, "%s day changes by kind", u.resourceType)
		for k, v := range delta {
			total[k] += v
		}
		rep.printf("| %s | %s | %d |", u.resourceType, ms(s.tx), s.changes.Rows)
	}
	require.Equal(t, map[string]int64{changes.KindUpdated: 1_250, changes.KindFirstSeen: 2_500, changes.KindMissingSweep: 2_500}, total, "model: 6,250 rows per day")
	var fields []struct {
		Fields string
		N      int64
	}
	require.NoError(t, e.gdb.Raw(`SELECT array_to_string(changed_fields, ',') AS fields, count(*) AS n FROM assets_changes WHERE kind = 'updated' GROUP BY 1 ORDER BY 2 DESC`).Scan(&fields).Error)
	require.Len(t, fields, 2, "each updated row carries exactly one field: status or addresses")
	require.NotContains(t, fields[0].Fields, ",")
	require.NotContains(t, fields[1].Fields, ",")
	require.Equal(t, []int64{1_000, 250}, []int64{fields[0].N, fields[1].N})

	const dayRows = 6_250
	day := changeSizes(t, e.gdb)
	require.EqualValues(t, dayRows, day.Rows)
	perRow := float64(day.Total) / dayRows
	rep.printf("\nOne day: %d rows, heap %s, TOAST %s, indexes %s, total %s (%.0f B/row incl. indexes).", day.Rows, mib(day.Heap), mib(day.Toast), mib(day.Index), mib(day.Total), perRow)

	// Replicate the captured day into `retention` chronological days (oldest
	// first, each day's rows in capture order, timestamps shifted) and measure
	// the real total including indexes and the BRIN.
	require.NoError(t, e.gdb.Exec(`CREATE TABLE vol_day AS SELECT * FROM assets_changes ORDER BY id`).Error)
	require.NoError(t, e.gdb.Exec(`TRUNCATE assets_changes`).Error)
	for k := retention - 1; k >= 0; k-- {
		require.NoError(t, e.gdb.Exec(`INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence,
  changed_fields, before, after, projection_version, previous_observed_at, observed_at, asset_deleted_at, recorded_at, source, scope_revision,
  run_id, round_id, trigger, triggered_by_user_id)
SELECT cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence, changed_fields, before, after, projection_version,
  previous_observed_at - make_interval(days => ?), observed_at - make_interval(days => ?), asset_deleted_at - make_interval(days => ?),
  recorded_at - make_interval(days => ?), source, scope_revision, run_id, round_id, trigger, triggered_by_user_id
FROM vol_day ORDER BY id`, k, k, k, k).Error)
	}
	require.NoError(t, e.gdb.Exec(`VACUUM ANALYZE assets_changes`).Error)
	measured := changeSizes(t, e.gdb)
	require.EqualValues(t, int64(dayRows*retention), measured.Rows)
	linearRetention := int64(perRow * float64(dayRows*retention))
	linear180 := int64(perRow * 1_125_000)
	rep.printf("180-day projection (1,125,000 rows, linear from one day): %s (%.2f GB).", mib(linear180), float64(linear180)/1e9)
	rep.printf("Measured at the configured retention of %d days (%d rows, replicated chronologically, vacuumed): heap %s, TOAST %s, indexes %s, total %s (%.2f GB); linear projection %s.",
		retention, measured.Rows, mib(measured.Heap), mib(measured.Toast), mib(measured.Index), mib(measured.Total), float64(measured.Total)/1e9, mib(linearRetention))
	worst := max(measured.Total, linearRetention)
	if worst > volumeLimitBytes {
		t.Errorf("change volume at the configured retention of %d days is %.2f GB, over the 2 GB budget: shorten the default to the largest positive multiple of 30 days that fits", retention, float64(worst)/1e9)
	} else {
		rep.printf("Budget: %.2f GB ≤ 2 GB at %d days: within.", float64(worst)/1e9, retention)
	}
}
