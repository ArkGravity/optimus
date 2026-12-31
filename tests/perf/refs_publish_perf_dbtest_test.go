//go:build dbtest

package perf

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/models"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
)

// Phase 2 PR 3 publish overhead (spec §Performance budgets, PR 3 row 2;
// plan Task 9 Step 3, resolution 14). The control arm is a head-28 database
// published by the pinned PR 2 publishers (pr2_control.go); the production
// arm is a head-29 database published by sync.Upsert*Tx with every
// reference populated. Both arms hold the same 50k rows, change recording
// is on through the production observer, and only PublishSnapshot (lock,
// fence, publish, observer, commit) is timed.
const (
	refsRows        = 50_000
	refsControlHead = 28
	refsProdHead    = 29
	refsGateFloor   = 100 * time.Millisecond
	// refsGatePercent is the revised budget (controller ruling after the
	// Task 9 spike, pending operator sign-off): storing the reference
	// columns alone exceeds the spec's 10 %, so the gate is
	// max(40 % of control p95, 100 ms).
	refsGatePercent  = 40
	refsSeedLeadTime = time.Hour
)

// The 8e0957d upsert column lists, as GORM generated them from
// sync.UpsertInstancesTx / sync.UpsertDatabasesTx checked out at that
// revision (DryRun, recorded 2026-12-31): INSERT columns in struct order
// with the zero primary key omitted and the defaulted tags column last, and
// the DO UPDATE SET assignments of sync.instanceConflict /
// sync.databaseConflict.
var (
	pr2InstanceInsertCols = []string{"cloud_account_id", "region", "instance_id", "name", "instance_type", "state", "private_ip", "public_ip",
		"vpc_id", "subnet_id", "availability_zone", "launch_time", "last_seen_at", "tags_observed_at", "created_at", "updated_at", "deleted_at", "tags"}
	pr2InstanceUpdateCols = []string{"name", "instance_type", "state", "private_ip", "public_ip", "vpc_id", "subnet_id", "availability_zone",
		"launch_time", "tags", "tags_observed_at", "last_seen_at", "updated_at", "deleted_at"}
	pr2DatabaseInsertCols = []string{"cloud_account_id", "region", "db_instance_id", "engine", "engine_version", "instance_class", "status",
		"endpoint", "port", "multi_az", "publicly_accessible", "storage_gb", "last_seen_at", "tags_observed_at", "created_at", "updated_at", "deleted_at", "tags"}
	pr2DatabaseUpdateCols = []string{"engine", "engine_version", "instance_class", "status", "endpoint", "port", "multi_az", "publicly_accessible",
		"storage_gb", "tags", "tags_observed_at", "last_seen_at", "updated_at", "deleted_at"}

	pr3InstanceCols = []string{"firewall_refs"}
	pr3DatabaseCols = []string{"network_ref", "subnet_refs", "firewall_refs"}
)

// armDB creates a fresh database on the server behind base, migrates it to
// version with Goose and returns it with a quiet logger. The database is
// dropped at cleanup.
func armDB(t *testing.T, base *gorm.DB, label string, version int64) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("OPTIMUS_TEST_POSTGRES_DSN")
	if dsn == "" {
		d, ok := base.Dialector.(*postgres.Dialector)
		require.True(t, ok && d.DSN != "", "base database exposes its DSN")
		dsn = d.DSN
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	id := make([]byte, 6)
	_, err = rand.Read(id)
	require.NoError(t, err)
	name := fmt.Sprintf("perf_%s_%x", label, id)
	require.NoError(t, base.Exec("CREATE DATABASE "+pgx.Identifier{name}.Sanitize()).Error)
	cfg.Database = name
	sqlDB := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = base.Exec("DROP DATABASE IF EXISTS " + pgx.Identifier{name}.Sanitize() + " WITH (FORCE)").Error
	})
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.UpTo(sqlDB, filepath.Join("..", "..", "migrations"), version))
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	var head int64
	require.NoError(t, gdb.Raw("SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&head).Error)
	require.Equal(t, version, head, "%s arm Goose head", label)
	return gdb
}

// refColumns counts the PR 3 reference columns present on the two tables.
func refColumns(t *testing.T, gdb *gorm.DB) int64 {
	var n int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name IN ('aws_instances', 'aws_databases')
  AND column_name IN ('firewall_refs', 'network_ref', 'subnet_refs')`).Scan(&n).Error)
	return n
}

// refsSGs returns k sorted, distinct security-group references for row g.
func refsSGs(g, k int) models.StringArray {
	out := make(models.StringArray, 0, k)
	for j := 0; j < k; j++ {
		out = append(out, fmt.Sprintf("sg-%012x", g*8+j))
	}
	return out
}

// refsInstance is the production row g: instanceItem with 1–5 SGs.
func refsInstance(g int) models.AWSInstance {
	it := instanceItem(g)
	it.FirewallRefs = refsSGs(g, 1+g%5)
	return it
}

// refsDatabase is the production row g: 2–3 subnets, 1–3 SGs and a VPC.
func refsDatabase(g int) models.AWSDatabase {
	d := volDatabaseItem(g)
	vpc := fmt.Sprintf("vpc-%08x", g%50)
	d.NetworkRef = &vpc
	for j := 0; j < 2+g%2; j++ {
		d.SubnetRefs = append(d.SubnetRefs, fmt.Sprintf("subnet-%012x", g*4+j))
	}
	d.FirewallRefs = refsSGs(g, 1+g%3)
	return d
}

func pr2InstanceOf(m models.AWSInstance) pr2Instance {
	return pr2Instance{InstanceID: m.InstanceID, Name: m.Name, InstanceType: m.InstanceType, State: m.State, PrivateIP: m.PrivateIP,
		PublicIP: m.PublicIP, VPCID: m.VPCID, SubnetID: m.SubnetID, AvailabilityZone: m.AvailabilityZone, LaunchTime: m.LaunchTime,
		Tags: m.Tags, TagsObserved: m.TagsObserved}
}

func pr2DatabaseOf(m models.AWSDatabase) pr2Database {
	return pr2Database{DBInstanceID: m.DBInstanceID, Engine: m.Engine, EngineVersion: m.EngineVersion, InstanceClass: m.InstanceClass,
		Status: m.Status, Endpoint: m.Endpoint, Port: m.Port, MultiAZ: m.MultiAZ, PubliclyAccessible: m.PubliclyAccessible,
		StorageGB: m.StorageGB, Tags: m.Tags, TagsObserved: m.TagsObserved}
}

// refsTemplates are the identical datasets of both arms; diag* are the
// production rows with every reference nil (the secondary diagnostic).
type refsTemplates struct {
	instances, diagInstances []models.AWSInstance
	databases, diagDatabases []models.AWSDatabase
	pr2Instances             []pr2Instance
	pr2Databases             []pr2Database
}

func newRefsTemplates(n int) refsTemplates {
	var r refsTemplates
	for g := 1; g <= n; g++ {
		inst, db := refsInstance(g), refsDatabase(g)
		r.instances, r.databases = append(r.instances, inst), append(r.databases, db)
		r.pr2Instances, r.pr2Databases = append(r.pr2Instances, pr2InstanceOf(inst)), append(r.pr2Databases, pr2DatabaseOf(db))
		inst.FirewallRefs = nil
		db.NetworkRef, db.SubnetRefs, db.FirewallRefs = nil, nil, nil
		r.diagInstances, r.diagDatabases = append(r.diagInstances, inst), append(r.diagDatabases, db)
	}
	return r
}

type publishFn = func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error)

func controlInstances(template []pr2Instance) publishFn {
	return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
		items := slices.Clone(template)
		deleted, err := pr2UpsertInstancesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
		return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
	}
}

func controlDatabases(template []pr2Database) publishFn {
	return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
		items := slices.Clone(template)
		deleted, err := pr2UpsertDatabasesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
		return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
	}
}

func productionDatabases(template []models.AWSDatabase) publishFn {
	return func(ctx context.Context, tx *gorm.DB, unit assetsync.Unit) (assetsync.Stats, error) {
		items := slices.Clone(template)
		deleted, err := assetsync.UpsertDatabasesTx(ctx, tx, unit.Scope.AccountID, unit.Region, unit.SweepAt, items)
		return assetsync.Stats{Seen: int64(len(items)), SoftDeleted: deleted}, err
	}
}

var excludedAssignment = regexp.MustCompile(`"(\w+)"="excluded"\."(\w+)"`)

// upsertColumns runs one upsert under GORM DryRun (no statement reaches the
// database) and returns the INSERT column list and the DO UPDATE SET
// assignments of its INSERT … ON CONFLICT statement.
func upsertColumns(t *testing.T, gdb *gorm.DB, run func(tx *gorm.DB) error) (insert, update []string) {
	t.Helper()
	capture := &captureLogger{Interface: logger.Discard}
	require.NoError(t, run(gdb.Session(&gorm.Session{DryRun: true, Logger: capture})))
	var stmt string
	for _, sql := range capture.take() {
		if strings.HasPrefix(sql, "INSERT INTO") {
			require.Empty(t, stmt, "one INSERT statement")
			stmt = sql
		}
	}
	require.NotEmpty(t, stmt, "the upsert built an INSERT")
	open, values := strings.Index(stmt, "("), strings.Index(stmt, ") VALUES")
	require.True(t, open > 0 && values > open, "INSERT column list in %q", stmt)
	for _, c := range strings.Split(stmt[open+1:values], ",") {
		insert = append(insert, strings.Trim(strings.TrimSpace(c), `"`))
	}
	set := strings.Index(stmt, "ON CONFLICT")
	require.Positive(t, set, "ON CONFLICT clause in %q", stmt)
	require.Contains(t, stmt[set:], "DO UPDATE SET")
	for _, m := range excludedAssignment.FindAllStringSubmatch(stmt[set:], -1) {
		require.Equal(t, m[1], m[2], "assignment from excluded of the same column")
		update = append(update, m[1])
	}
	return insert, update
}

// withoutCols returns cols minus drop, keeping order.
func withoutCols(cols, drop []string) []string {
	return slices.DeleteFunc(slices.Clone(cols), func(c string) bool { return slices.Contains(drop, c) })
}

// assertUpsertSQL checks the generated SQL of both arms before timing: the
// control lists equal the 8e0957d lists (no reference column), and the
// production lists equal them plus the PR 3 columns (appended to DO UPDATE
// SET, in struct position in INSERT).
func assertUpsertSQL(t *testing.T, rep *report, ctl, prod *gorm.DB, tpl refsTemplates) {
	at := time.Now()
	cases := []struct {
		family              string
		wantInsert, wantUpd []string
		pr3                 []string
		control, production func(tx *gorm.DB) error
	}{
		{"instance", pr2InstanceInsertCols, pr2InstanceUpdateCols, pr3InstanceCols,
			func(tx *gorm.DB) error {
				_, err := pr2UpsertInstancesTx(bg, tx, 1, publishRegion, at, slices.Clone(tpl.pr2Instances[:1]))
				return err
			},
			func(tx *gorm.DB) error {
				_, err := assetsync.UpsertInstancesTx(bg, tx, 1, publishRegion, at, slices.Clone(tpl.instances[:1]))
				return err
			}},
		{"database", pr2DatabaseInsertCols, pr2DatabaseUpdateCols, pr3DatabaseCols,
			func(tx *gorm.DB) error {
				_, err := pr2UpsertDatabasesTx(bg, tx, 1, publishRegion, at, slices.Clone(tpl.pr2Databases[:1]))
				return err
			},
			func(tx *gorm.DB) error {
				_, err := assetsync.UpsertDatabasesTx(bg, tx, 1, publishRegion, at, slices.Clone(tpl.databases[:1]))
				return err
			}},
	}
	for _, c := range cases {
		ci, cu := upsertColumns(t, ctl, c.control)
		require.Equal(t, c.wantInsert, ci, "%s control INSERT columns = 8e0957d", c.family)
		require.Equal(t, c.wantUpd, cu, "%s control DO UPDATE SET = 8e0957d", c.family)
		for _, col := range c.pr3 {
			require.NotContains(t, ci, col)
			require.NotContains(t, cu, col)
		}
		pi, pu := upsertColumns(t, prod, c.production)
		require.Equal(t, c.wantInsert, withoutCols(pi, c.pr3), "%s production INSERT columns minus PR 3 = 8e0957d", c.family)
		require.ElementsMatch(t, c.pr3, slices.DeleteFunc(slices.Clone(pi), func(col string) bool { return slices.Contains(c.wantInsert, col) }),
			"%s production INSERT adds exactly the PR 3 columns", c.family)
		require.Equal(t, append(slices.Clone(c.wantUpd), c.pr3...), pu, "%s production DO UPDATE SET = 8e0957d + PR 3", c.family)
		rep.printf("- %s DryRun: control INSERT %d / DO UPDATE SET %d columns (= 8e0957d); production adds %v to both.",
			c.family, len(ci), len(cu), c.pr3)
	}
}

// datasetDigest hashes the common (non-time) columns of a table in key
// order, so both arms can be shown to hold identical rows.
func datasetDigest(t *testing.T, gdb *gorm.DB, table string) string {
	cols := map[string]string{
		"aws_instances": "instance_id, name, instance_type, state, private_ip, public_ip, vpc_id, subnet_id, availability_zone, launch_time, tags, deleted_at IS NULL",
		"aws_databases": "db_instance_id, engine, engine_version, instance_class, status, endpoint, port, multi_az, publicly_accessible, storage_gb, tags, deleted_at IS NULL",
	}[table]
	key := strings.SplitN(cols, ",", 2)[0]
	var digest string
	require.NoError(t, gdb.Raw(fmt.Sprintf(`SELECT md5(string_agg(row(%s)::text, '|' ORDER BY %s COLLATE "C")) || ':' || count(*) FROM %s`, cols, key, table)).
		Scan(&digest).Error)
	return digest
}

// refsArm is one arm's publish environment.
type refsArm struct {
	name string
	e    *publishEnv
}

// seed publishes the baseline (outside any fence or timing) and
// establishes the change baseline of both units.
func (a refsArm) seed(publishInstances, publishDatabases func(tx *gorm.DB, at time.Time) error) {
	t := a.e.t
	at := time.Now().Add(-refsSeedLeadTime)
	require.NoError(t, a.e.gdb.Transaction(func(tx *gorm.DB) error {
		if err := publishInstances(tx, at); err != nil {
			return err
		}
		return publishDatabases(tx, at)
	}))
	a.e.seedBaselineUnit("instance")
	a.e.seedBaselineUnit("database")
	require.NoError(t, a.e.gdb.Exec("VACUUM ANALYZE").Error)
	require.NoError(t, a.e.gdb.Exec("CHECKPOINT").Error)
}

// sample times one recording-on publish without contender or heap sampler
// and asserts it emitted no change row.
func (a refsArm) sample(resourceType string, staged []string, publish publishFn) publishSample {
	s := a.e.measurePublishWith(resourceType, staged, publishOptions{observer: true}, publish)
	require.Zero(a.e.t, s.changes.Rows, "%s %s: zero-change publish emitted change rows", a.name, resourceType)
	require.Empty(a.e.t, changeKinds(a.e.t, a.e.gdb), "%s %s: no change rows", a.name, resourceType)
	return s
}

type armStats struct {
	p50, p95 time.Duration
	wal50    int64
}

func statsOf(samples []publishSample) armStats {
	var tx []time.Duration
	var wal []int64
	for _, s := range samples {
		tx, wal = append(tx, s.tx), append(wal, s.wal)
	}
	p50, p95 := quantiles(tx)
	return armStats{p50: p50, p95: p95, wal50: p50Int(wal)}
}

// refsFamily is one measured family.
type refsFamily struct {
	resourceType, table string
	control, production publishFn
	diagnostic          publishFn
	// diagIndexes are the table's 00029 indexes: dropped for the
	// diagnostic and recreated after it.
	diagIndexes map[string]string
	refCols     []string
}

func TestRefsPublishPerf(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "refs-publish-pr3")
	rep.printf("## Phase 2 PR 3 publish overhead: head-28 PR 2 control vs head-29 production (N = %d zero-change, recording on; "+
		"%d warm samples per arm per family, interleaved; p50 = 16th, p95 = 29th sample; race detector %v)\n", refsRows, iterations, raceEnabled)
	base := startDB(t)
	ctlDB := armDB(t, base, "control", refsControlHead)
	prodDB := armDB(t, base, "production", refsProdHead)
	require.Zero(t, refColumns(t, ctlDB), "control arm has no PR 3 column")
	require.EqualValues(t, 4, refColumns(t, prodDB), "production arm has the four PR 3 columns of these tables")

	tpl := newRefsTemplates(refsRows)
	assertUpsertSQL(t, rep, ctlDB, prodDB, tpl)

	ctl := refsArm{name: "control", e: newPublishEnvOn(t, ctlDB)}
	prod := refsArm{name: "production", e: newPublishEnvOn(t, prodDB)}
	// Heads 28 and 29 predate plan_id: both arms admit with the pinned
	// 084bbba SQL, outside the timer as before.
	ctl.e.admitMode, prod.e.admitMode = "pinned", "pinned"
	ctl.seed(func(tx *gorm.DB, at time.Time) error {
		_, err := pr2UpsertInstancesTx(bg, tx, ctl.e.acc.ID, publishRegion, at, slices.Clone(tpl.pr2Instances))
		return err
	}, func(tx *gorm.DB, at time.Time) error {
		_, err := pr2UpsertDatabasesTx(bg, tx, ctl.e.acc.ID, publishRegion, at, slices.Clone(tpl.pr2Databases))
		return err
	})
	prod.seed(func(tx *gorm.DB, at time.Time) error {
		_, err := assetsync.UpsertInstancesTx(bg, tx, prod.e.acc.ID, publishRegion, at, slices.Clone(tpl.instances))
		return err
	}, func(tx *gorm.DB, at time.Time) error {
		_, err := assetsync.UpsertDatabasesTx(bg, tx, prod.e.acc.ID, publishRegion, at, slices.Clone(tpl.databases))
		return err
	})
	for _, table := range []string{"aws_instances", "aws_databases"} {
		require.Equal(t, datasetDigest(t, ctlDB, table), datasetDigest(t, prodDB, table), "%s: both arms hold identical rows", table)
	}
	var populated struct{ Instances, Databases int64 }
	require.NoError(t, prodDB.Raw(`SELECT (SELECT count(*) FROM aws_instances WHERE cardinality(firewall_refs) BETWEEN 1 AND 5) AS instances,
  (SELECT count(*) FROM aws_databases WHERE network_ref <> '' AND cardinality(subnet_refs) BETWEEN 2 AND 3
     AND cardinality(firewall_refs) BETWEEN 1 AND 3) AS databases`).Scan(&populated).Error)
	require.EqualValues(t, refsRows, populated.Instances, "every production instance carries 1–5 SGs")
	require.EqualValues(t, refsRows, populated.Databases, "every production database carries a VPC, 2–3 subnets and 1–3 SGs")
	rep.printf("- Datasets: %d instances and %d databases per arm, identical in every common column (md5 of the rows in key order).", refsRows, refsRows)

	families := []refsFamily{
		{resourceType: "instance", table: "aws_instances", control: controlInstances(tpl.pr2Instances),
			production: instancePublisher(tpl.instances), diagnostic: instancePublisher(tpl.diagInstances), refCols: pr3InstanceCols,
			diagIndexes: map[string]string{
				"idx_aws_instances_subnet": "CREATE INDEX idx_aws_instances_subnet ON aws_instances (cloud_account_id, region, subnet_id)",
			}},
		{resourceType: "database", table: "aws_databases", control: controlDatabases(tpl.pr2Databases),
			production: productionDatabases(tpl.databases), diagnostic: productionDatabases(tpl.diagDatabases), refCols: pr3DatabaseCols,
			diagIndexes: map[string]string{
				"idx_aws_databases_network_ref": "CREATE INDEX idx_aws_databases_network_ref ON aws_databases (cloud_account_id, region, network_ref)",
			}},
	}
	rep.printf("\n| Family | Arm | publish p50 | publish p95 | WAL (p50) | change rows |\n|---|---|---|---|---|---|")
	type gateRow struct {
		family        string
		ctl, prod     armStats
		allowed       time.Duration
		verdict, diag string
	}
	var gates []gateRow
	for _, f := range families {
		staged := func(e *publishEnv) []string {
			return []string{stageTable(t, e.gdb, f.table), stageTable(t, e.gdb, "assets_sync_units"), stageTable(t, e.gdb, "assets_changes")}
		}
		ctlStaged, prodStaged := staged(ctl.e), staged(prod.e)
		ctl.sample(f.resourceType, ctlStaged, f.control) // warm-up
		prod.sample(f.resourceType, prodStaged, f.production)
		var ctlSamples, prodSamples []publishSample
		for i := 0; i < iterations; i++ {
			if i%2 == 0 {
				ctlSamples = append(ctlSamples, ctl.sample(f.resourceType, ctlStaged, f.control))
				prodSamples = append(prodSamples, prod.sample(f.resourceType, prodStaged, f.production))
			} else {
				prodSamples = append(prodSamples, prod.sample(f.resourceType, prodStaged, f.production))
				ctlSamples = append(ctlSamples, ctl.sample(f.resourceType, ctlStaged, f.control))
			}
		}
		cs, ps := statsOf(ctlSamples), statsOf(prodSamples)
		rep.printf("| %s | control (head 28, pr2Upsert) | %s | %s | %s | 0 |", f.resourceType, ms(cs.p50), ms(cs.p95), mib(cs.wal50))
		rep.printf("| %s | production (head 29, refs populated) | %s | %s | %s | 0 |", f.resourceType, ms(ps.p50), ms(ps.p95), mib(ps.wal50))

		allowed := max(cs.p95*refsGatePercent/100, refsGateFloor)
		v := &verdicts{t: t, rep: rep}
		v.check(ps.p95-cs.p95 <= allowed, timingBudgetsEnforced, "%s: publish overhead p95 %s − %s = %s exceeds max(40 %% of control p95, 100 ms) = %s",
			f.resourceType, ms(ps.p95), ms(cs.p95), ms(ps.p95-cs.p95), ms(allowed))

		// Secondary diagnostic (report only): production on head 29 with
		// the references nil and this table's 00029 indexes dropped, from a
		// baseline whose references are NULL; the indexes are recreated
		// afterwards.
		for name := range f.diagIndexes {
			require.NoError(t, prodDB.Exec("DROP INDEX "+name).Error)
		}
		sets := make([]string, len(f.refCols))
		for i, c := range f.refCols {
			sets[i] = c + " = NULL"
		}
		require.NoError(t, prodDB.Exec("UPDATE "+f.table+" SET "+strings.Join(sets, ", ")).Error)
		require.NoError(t, prodDB.Exec("VACUUM ANALYZE "+f.table).Error)
		require.NoError(t, prodDB.Exec("CHECKPOINT").Error)
		diagStaged := []string{stageTable(t, prodDB, f.table), prodStaged[1], prodStaged[2]}
		prod.sample(f.resourceType, diagStaged, f.diagnostic) // warm-up
		var diagSamples []publishSample
		for i := 0; i < iterations; i++ {
			diagSamples = append(diagSamples, prod.sample(f.resourceType, diagStaged, f.diagnostic))
		}
		ds := statsOf(diagSamples)
		for _, ddl := range f.diagIndexes {
			require.NoError(t, prodDB.Exec(ddl).Error)
		}
		rep.printf("| %s | diagnostic (head 29, refs nil, 00029 indexes dropped) | %s | %s | %s | 0 |", f.resourceType, ms(ds.p50), ms(ds.p95), mib(ds.wal50))
		gates = append(gates, gateRow{family: f.resourceType, ctl: cs, prod: ps, allowed: allowed, verdict: v.String(),
			diag: fmt.Sprintf("%s (diagnostic − control p95)", ms(ds.p95-cs.p95))})
	}
	rep.printf("\n| Family | p95 production − control | Allowed max(40 %%, 100 ms) | Verdict | Report-only diagnostic |\n|---|---|---|---|---|")
	for _, g := range gates {
		rep.printf("| %s | %s | %s | %s | %s |", g.family, ms(g.prod.p95-g.ctl.p95), ms(g.allowed), g.verdict, g.diag)
	}
}
