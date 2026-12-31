//go:build dbtest

package perf

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

const publishRegion = "us-east-1"

// publishEnv is one account with one region, ready for fenced publishes.
type publishEnv struct {
	t    *testing.T
	gdb  *gorm.DB
	repo *runs.Repo
	acc  models.CloudAccount
	// beforeAdmit, when set, runs after the staged tables are restored and
	// before the attempt is admitted (for example to open a gap).
	beforeAdmit func()
	// admitMode selects the admission: "production" (the default, "" too:
	// assetstest.Env.Admit) or "pinned" (pinnedAdmit, SQL valid at heads
	// 28–29 for the historical refs arms).
	admitMode string
}

func newPublishEnv(t *testing.T) *publishEnv {
	return newPublishEnvOn(t, startDB(t))
}

// newPublishEnvOn seeds the publish account on an existing database.
func newPublishEnvOn(t *testing.T, gdb *gorm.DB) *publishEnv {
	key := dbtest.SeedCloudKey(t, gdb, "perf-publish-key")
	acc := dbtest.SeedCloudAccount(t, gdb, key.ID, "perf-publish", publishRegion)
	return &publishEnv{t: t, gdb: gdb, repo: runs.NewRepo(gdb), acc: *acc}
}

// admit opens a round planning only this unit and admits its run, as the
// engine does, outside any timing; it also returns the real planning head ID
// (the round ID a change observer records).
func (e *publishEnv) admit(resourceType string) (assetsync.Unit, assetsync.Settlement, uint64) {
	spec := unitspec.Unit{Provider: "aws", ResourceType: resourceType, LocationType: "region", Location: publishRegion, Region: publishRegion}
	var a assetstest.Admitted
	switch e.admitMode {
	case "", "production":
		env := &assetstest.Env{DB: e.gdb, Account: &e.acc, Runs: e.repo}
		a = env.Admit(e.t, spec, "manual", nil)
	case "pinned":
		a = pinnedAdmit(e.t, e.gdb, e.acc, spec, "manual")
	default:
		e.t.Fatalf("unknown admit mode %q", e.admitMode)
	}
	unit := assetsync.Unit{Key: resourceType + "/" + publishRegion, ResourceType: resourceType, LocationType: "region", Location: publishRegion, Region: publishRegion,
		Scope: account.CaptureScope(e.acc), Attempt: a.Attempt, SweepAt: a.SweepAt}
	return unit, assetsync.Settlement{RunID: a.RunID, Attempt: a.Attempt, SweepAt: a.SweepAt}, a.HeadID
}

type publishSample struct {
	tx, wait     time.Duration
	wal          int64
	peak, allocs uint64
	changes      changeSize // added to assets_changes by the sample
}

// startObserver is the post-lock contender hook: PublishSnapshot calls
// BeforePublish after LockScopeTx and checkFenceTx and before any pre-read,
// so closing start there begins the contender at the same point whether
// recording is on (next is the change observer) or off (next is nil, the PR 1
// nil-observer path).
type startObserver struct {
	start chan struct{}
	next  assetsync.PublishObserver
}

func (o *startObserver) BeforePublish(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) error {
	close(o.start)
	if o.next == nil {
		return nil
	}
	return o.next.BeforePublish(ctx, tx, unit)
}

func (o *startObserver) AfterPublish(ctx context.Context, tx *gorm.DB, unit assetsync.Unit, stats assetsync.Stats) error {
	if o.next == nil {
		return nil
	}
	return o.next.AfterPublish(ctx, tx, unit, stats)
}

// publishOptions select what measurePublishWith adds around the fenced
// publish. observer delegates to the production change observer with
// recording enabled (false is the PR 1 nil-observer path); contender starts
// a contender UPDATE of the account row from the post-lock hook; heap wraps
// the publish in the heap high-water sampler.
type publishOptions struct {
	observer, contender, heap bool
}

// measurePublish restores the staged tables, admits a fresh attempt and
// times one fenced publish of the snapshot written by publish. A contender
// UPDATE of the account row starts from the post-lock hook (startObserver)
// and the heap sampler runs around the publish.
func (e *publishEnv) measurePublish(resourceType string, staged []string, observer bool, publish func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error)) publishSample {
	return e.measurePublishWith(resourceType, staged, publishOptions{observer: observer, contender: true, heap: true}, publish)
}

// measurePublishWith is measurePublish with explicit options. Restore,
// admission, the WAL and change-size readings and (when enabled) the
// contender wait stay outside the timer, which covers only the
// PublishSnapshot call: lock, fence, publish, observer and commit.
func (e *publishEnv) measurePublishWith(resourceType string, staged []string, opts publishOptions, publish func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error)) publishSample {
	t := e.t
	for _, s := range staged {
		restore(t, e.gdb, s)
	}
	if e.beforeAdmit != nil {
		e.beforeAdmit()
	}
	unit, settlement, headID := e.admit(resourceType)
	hook := &startObserver{start: make(chan struct{})}
	if opts.observer {
		hook.next = assetsync.NewChangeObserver(changes.NewRecorder(true), unit, settlement, headID, "manual", nil, nil)
	}
	var waited chan time.Duration
	if opts.contender {
		waited = make(chan time.Duration, 1)
		go func() { waited <- contenderLockWait(t, e.gdb, e.acc.ID, hook.start) }()
	}
	snap := assetsync.Snapshot{Complete: true, Attempt: unit.Attempt, SweepAt: unit.SweepAt, Publish: func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
		return publish(ctx, tx, unit)
	}}
	sizeBefore := changeSizes(t, e.gdb)
	walBefore := walBytes(t, e.gdb)
	var sample publishSample
	var err error
	run := func() {
		begin := time.Now()
		_, err = assetsync.PublishSnapshot(context.Background(), e.gdb, assetsync.PublishDeps{Runs: e.repo, Observer: hook}, unit, snap, settlement)
		sample.tx = time.Since(begin)
	}
	if opts.heap {
		sample.peak, sample.allocs = heapHighWater(run)
	} else {
		run()
	}
	require.NoError(t, err)
	if opts.contender {
		sample.wait = <-waited
	}
	sample.wal = walBytes(t, e.gdb) - walBefore
	sample.changes = changeSizes(t, e.gdb).minus(sizeBefore)
	return sample
}

// summarise reports one scenario and enforces the lock-wait gate:
// contender p95 ≤ transaction p95 + 100 ms, and ≤ 2 s at 5k.
func summarise(t *testing.T, rep *report, name string, n int, samples []publishSample) {
	t.Helper()
	var tx, wait []time.Duration
	var wals []time.Duration // WAL bytes reuse the duration quantile helper
	var peak uint64
	var allocs []time.Duration
	for _, s := range samples {
		tx = append(tx, s.tx)
		wait = append(wait, s.wait)
		wals = append(wals, time.Duration(s.wal))
		allocs = append(allocs, time.Duration(s.allocs))
		peak = max(peak, s.peak)
	}
	tx50, tx95 := quantiles(tx)
	w50, w95 := quantiles(wait)
	wal50, _ := quantiles(wals)
	alloc50, _ := quantiles(allocs)
	gate := tx95 + 100*time.Millisecond
	verdict := "within"
	if w95 > gate {
		verdict = "OVER"
		t.Errorf("%s: contender lock wait p95 %s exceeds transaction p95 + 100 ms (%s)", name, ms(w95), ms(gate))
	}
	if n == 5_000 && w95 > 2*time.Second {
		verdict = "OVER"
		t.Errorf("%s: contender lock wait p95 %s exceeds 2 s at 5k", name, ms(w95))
	}
	rep.printf("| %s | %d | %s | %s | %s | %s | %s | %s | %s | %s |", name, n, ms(tx50), ms(tx95), ms(w50), ms(w95), verdict,
		mib(int64(peak)), mib(int64(alloc50)), mib(int64(wal50)))
}

// seedInstances writes n live instances (ids 1..n) and n tombstones
// (n+1..2n) in the publish region. Field formulas match instanceItem.
func seedInstances(t *testing.T, gdb *gorm.DB, accountID uint64, n int) {
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_instances (cloud_account_id, region, instance_id, name, instance_type, state, private_ip, vpc_id, subnet_id,
  availability_zone, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT ?, ?, 'i-' || lpad(to_hex(g), 12, '0'), 'web-' || g, 't3.micro', 'running',
  ('10.' || (g / 65536) % 256 || '.' || (g / 256) % 256 || '.' || g % 256)::inet,
  'vpc-' || lpad(to_hex(g % 50), 8, '0'), 'subnet-' || lpad(to_hex(g % 200), 8, '0'), ? || 'a',
  jsonb_build_object('env', CASE WHEN g % 3 = 0 THEN 'prod' ELSE 'dev' END, 'app', 'app-' || g % 100),
  CASE WHEN g <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  CASE WHEN g <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  now() - interval '30 days', now() - interval '1 hour',
  CASE WHEN g <= ? THEN NULL ELSE now() - interval '2 days' END
FROM generate_series(1, ?) g`, accountID, publishRegion, publishRegion, n, n, n, 2*n).Error)
	require.NoError(t, gdb.Exec("ANALYZE aws_instances").Error)
}

func instanceTags(g int) datatypes.JSON {
	env := "dev"
	if g%3 == 0 {
		env = "prod"
	}
	b, _ := json.Marshal(map[string]string{"env": env, "app": fmt.Sprintf("app-%d", g%100)})
	return b
}

func ipOf(g int) *net.IP {
	ip := net.IPv4(10, byte(g/65536%256), byte(g/256%256), byte(g%256))
	return &ip
}

func instanceItem(g int) models.AWSInstance {
	return models.AWSInstance{
		InstanceID: fmt.Sprintf("i-%012x", g), Name: fmt.Sprintf("web-%d", g), InstanceType: "t3.micro", State: "running",
		PrivateIP: ipOf(g), VPCID: fmt.Sprintf("vpc-%08x", g%50), SubnetID: fmt.Sprintf("subnet-%08x", g%200),
		AvailabilityZone: publishRegion + "a", Tags: instanceTags(g), TagsObserved: true,
	}
}

// instanceZeroChange is the live set exactly as stored.
func instanceZeroChange(n int) []models.AWSInstance {
	out := make([]models.AWSInstance, 0, n)
	for g := 1; g <= n; g++ {
		out = append(out, instanceItem(g))
	}
	return out
}

// instanceMassChange: every live row flips status, 10% change address, 10%
// are missing, 10% new rows are inserted and 5% of tombstones reactivate.
func instanceMassChange(n int) []models.AWSInstance {
	out := make([]models.AWSInstance, 0, n+n/5)
	for g := 1; g <= n; g++ {
		if g%10 == 1 {
			continue // missing
		}
		it := instanceItem(g)
		it.State = "stopped"
		if g%10 == 0 {
			it.PrivateIP = ipOf(g + 3*n)
		}
		out = append(out, it)
	}
	for g := n + 1; g <= 2*n; g++ {
		if g%20 == 0 {
			out = append(out, instanceItem(g)) // tombstone reactivated
		}
	}
	for g := 2*n + 1; g <= 2*n+n/10; g++ {
		out = append(out, instanceItem(g)) // inserted
	}
	return out
}

// seedNetwork writes n live network rows (VPC:subnet 1:4) and as many
// tombstones. VPC v owns subnets 4v-3..4v.
func seedNetwork(t *testing.T, gdb *gorm.DB, accountID uint64, n int) {
	vpcs := n / 5
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_vpcs (cloud_account_id, region, vpc_id, name, cidr_block, is_default, state, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT ?, ?, 'vpc-' || lpad(to_hex(v), 12, '0'), 'vpc-' || v, ('10.' || v % 256 || '.0.0/16')::cidr, false, 'available',
  jsonb_build_object('app', 'app-' || v % 100),
  CASE WHEN v <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  CASE WHEN v <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  now() - interval '30 days', now() - interval '1 hour',
  CASE WHEN v <= ? THEN NULL ELSE now() - interval '2 days' END
FROM generate_series(1, ?) v`, accountID, publishRegion, vpcs, vpcs, vpcs, 2*vpcs).Error)
	require.NoError(t, gdb.Exec(`
INSERT INTO aws_subnets (cloud_account_id, region, subnet_id, vpc_id, cidr_block, availability_zone, name, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT ?, ?, 'subnet-' || lpad(to_hex(s), 12, '0'), 'vpc-' || lpad(to_hex((s + 3) / 4), 12, '0'),
  ('10.' || ((s + 3) / 4) % 256 || '.' || s % 4 || '.0/24')::cidr, ? || 'a', 'subnet-' || s,
  jsonb_build_object('app', 'app-' || s % 100),
  CASE WHEN s <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  CASE WHEN s <= ? THEN now() - interval '1 hour' ELSE now() - interval '2 days' END,
  now() - interval '30 days', now() - interval '1 hour',
  CASE WHEN s <= ? THEN NULL ELSE now() - interval '2 days' END
FROM generate_series(1, ?) s`, accountID, publishRegion, publishRegion, 4*vpcs, 4*vpcs, 4*vpcs, 8*vpcs).Error)
	require.NoError(t, gdb.Exec("ANALYZE aws_vpcs; ANALYZE aws_subnets").Error)
}

func appTags(i int) datatypes.JSON {
	b, _ := json.Marshal(map[string]string{"app": fmt.Sprintf("app-%d", i%100)})
	return b
}

func vpcItem(v int) models.AWSVPC {
	cidr := fmt.Sprintf("10.%d.0.0/16", v%256)
	return models.AWSVPC{VPCID: fmt.Sprintf("vpc-%012x", v), Name: fmt.Sprintf("vpc-%d", v), CIDRBlock: &cidr, State: "available", Tags: appTags(v), TagsObserved: true}
}

func subnetItem(s int) models.AWSSubnet {
	v := (s + 3) / 4
	cidr := fmt.Sprintf("10.%d.%d.0/24", v%256, s%4)
	return models.AWSSubnet{SubnetID: fmt.Sprintf("subnet-%012x", s), VPCID: fmt.Sprintf("vpc-%012x", v), CIDRBlock: &cidr,
		AvailabilityZone: publishRegion + "a", Name: fmt.Sprintf("subnet-%d", s), Tags: appTags(s), TagsObserved: true}
}

// networkSets returns the VPCs and subnets of a snapshot. churn drops 10% of
// live rows (missing) and adds 10% new ones (inserted); new subnets belong
// to new VPCs.
func networkSets(n int, churn bool) ([]models.AWSVPC, []models.AWSSubnet) {
	vpcCount := n / 5
	var vpcs []models.AWSVPC
	var subnets []models.AWSSubnet
	for v := 1; v <= vpcCount; v++ {
		if churn && v%10 == 1 {
			continue
		}
		vpcs = append(vpcs, vpcItem(v))
		for s := 4*v - 3; s <= 4*v; s++ {
			subnets = append(subnets, subnetItem(s))
		}
	}
	if churn {
		for v := 2*vpcCount + 1; v <= 2*vpcCount+vpcCount/10; v++ {
			vpcs = append(vpcs, vpcItem(v))
			for s := 4*v - 3; s <= 4*v; s++ {
				subnets = append(subnets, subnetItem(s))
			}
		}
	}
	return vpcs, subnets
}

func TestPerfPublishBaseline(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "publish-baseline")
	rep.printf("## Publish baseline (PR 1, fenced, no change observer; %d iterations, restored outside timing)\n", iterations)
	rep.printf("| scenario | N | tx p50 | tx p95 | lock wait p50 | lock wait p95 | lock gate | heap high-water (max) | allocations (p50) | WAL (p50) |")
	rep.printf("|---|---|---|---|---|---|---|---|---|---|")
	for _, n := range []int{1_000, 5_000, 50_000} {
		t.Run(fmt.Sprintf("instance N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedInstances(t, e.gdb, e.acc.ID, n)
			staged := []string{stageTable(t, e.gdb, "aws_instances")}
			for _, sc := range []struct {
				name  string
				items func(int) []models.AWSInstance
			}{{"instance zero-change", instanceZeroChange}, {"instance mass-change", instanceMassChange}} {
				template := sc.items(n)
				publish := func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
					items := append([]models.AWSInstance(nil), template...)
					deleted, err := assetsync.UpsertInstancesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
					return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
				}
				e.measurePublish("instance", staged, false, publish) // warm-up
				samples := make([]publishSample, 0, iterations)
				for i := 0; i < iterations; i++ {
					samples = append(samples, e.measurePublish("instance", staged, false, publish))
				}
				summarise(t, rep, sc.name, n, samples)
			}
		})
		t.Run(fmt.Sprintf("network N=%d", n), func(t *testing.T) {
			e := newPublishEnv(t)
			seedNetwork(t, e.gdb, e.acc.ID, n)
			staged := []string{stageTable(t, e.gdb, "aws_vpcs"), stageTable(t, e.gdb, "aws_subnets")}
			for _, sc := range []struct {
				name  string
				churn bool
			}{{"network zero-change", false}, {"network lifecycle churn", true}} {
				vpcTemplate, subnetTemplate := networkSets(n, sc.churn)
				publish := func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
					vpcs := append([]models.AWSVPC(nil), vpcTemplate...)
					subnets := append([]models.AWSSubnet(nil), subnetTemplate...)
					dv, ds, err := assetsync.UpsertVPCsAndSubnetsTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, vpcs, subnets)
					return assetsync.Stats{Seen: int64(len(vpcs) + len(subnets)), SoftDeleted: dv + ds}, err
				}
				e.measurePublish("network", staged, false, publish) // warm-up
				samples := make([]publishSample, 0, iterations)
				for i := 0; i < iterations; i++ {
					samples = append(samples, e.measurePublish("network", staged, false, publish))
				}
				summarise(t, rep, sc.name, n, samples)
			}
		})
	}
}
