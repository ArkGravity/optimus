//go:build dbtest

package changes_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// capEnv is one migrated database with an account and an acting user.
type capEnv struct {
	*assetstest.Env
	actor *uint64
}

func newCapEnv(t *testing.T, provider string, regions ...string) *capEnv {
	t.Helper()
	env := assetstest.NewEnv(t, provider, regions...)
	user := models.User{Username: "capture", Email: "capture@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, env.DB.Create(&user).Error)
	return &capEnv{Env: env, actor: &user.ID}
}

// admit admits one unit run and returns its publish context; SweepAt is the
// run's DB start time.
func (e *capEnv) admit(t *testing.T, u unitspec.Unit) changes.PublishContext {
	t.Helper()
	adm := e.Admit(t, u, "manual", e.actor)
	var revision int64
	require.NoError(t, e.DB.Raw("SELECT scope_revision FROM cloud_accounts WHERE id = ?", e.Account.ID).Scan(&revision).Error)
	return changes.PublishContext{AccountID: e.Account.ID, Unit: u, ScopeRevision: revision, RunID: adm.RunID, RoundID: adm.HeadID,
		Trigger: "manual", ActorID: e.actor, SweepAt: adm.SweepAt}
}

// begin opens the publish transaction and locks the unit row as the fence
// does. The transaction is rolled back at cleanup unless committed.
func (e *capEnv) begin(t *testing.T, u unitspec.Unit) *gorm.DB {
	t.Helper()
	tx := e.DB.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	var n int64
	require.NoError(t, tx.Raw(`SELECT count(*) FROM (SELECT 1 FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ? FOR UPDATE) l`,
		e.Account.ID, u.ResourceType, u.LocationType, u.Location).Scan(&n).Error)
	require.EqualValues(t, 1, n, "unit row must exist")
	return tx
}

// state is the full state an "unchanged" assertion compares: the unit's
// asset rows, its unit row and the account's change rows.
func (e *capEnv) state(t *testing.T, u unitspec.Unit) assetstest.State {
	t.Helper()
	s := e.Snapshot(t, u)
	s.Runs = nil // account-wide; capture never writes runs
	return s
}

func ptr[T any](v T) *T { return &v }

// requiredColumns returns the NOT NULL columns without a default of table
// with a zero SQL literal each, excluding the named ones.
func requiredColumns(t *testing.T, db *gorm.DB, table string, exclude ...string) (names, literals []string) {
	t.Helper()
	var rows []struct{ ColumnName, DataType string }
	require.NoError(t, db.Raw(`SELECT column_name, data_type FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = ? AND is_nullable = 'NO' AND column_default IS NULL ORDER BY column_name`, table).Scan(&rows).Error)
	for _, r := range rows {
		if r.ColumnName == "id" || slices.Contains(exclude, r.ColumnName) {
			continue
		}
		lit := map[string]string{"text": "''", "character varying": "''", "bigint": "0", "integer": "0", "smallint": "0",
			"boolean": "false", "jsonb": "'{}'", "ARRAY": "'{}'", "timestamp with time zone": "now()"}[r.DataType]
		require.NotEmpty(t, lit, "no zero literal for %s.%s (%s)", table, r.ColumnName, r.DataType)
		names, literals = append(names, r.ColumnName), append(literals, lit)
	}
	return names, literals
}

// publisher simulates a unit publisher on one regional table at sweepAt
// inside tx: kept and reactivated IDs are upserted (extra columns set),
// new rows inserted, then the rest of the scope is soft-deleted with the
// database clock.
type publisher struct {
	e       *capEnv
	tx      *gorm.DB
	table   string
	region  string
	sweepAt time.Time
}

func (e *capEnv) publisher(tx *gorm.DB, table, region string, sweepAt time.Time) *publisher {
	return &publisher{e: e, tx: tx, table: table, region: region, sweepAt: sweepAt}
}

// keep re-observes id (reactivating a tombstone) with optional column values.
func (p *publisher) keep(t *testing.T, id uint64, set map[string]any) {
	t.Helper()
	parts, args := []string{"last_seen_at = ?", "deleted_at = NULL"}, []any{p.sweepAt}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		parts, args = append(parts, k+" = ?"), append(args, set[k])
	}
	res := p.tx.Exec("UPDATE "+p.table+" SET "+strings.Join(parts, ", ")+" WHERE id = ?", append(args, id)...)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
}

// insert adds one new row and returns its ID.
func (p *publisher) insert(t *testing.T, nativeID string, set map[string]any) uint64 {
	t.Helper()
	_, d, ok := unitspec.DescriptorByTable(p.table)
	require.True(t, ok)
	names := []string{"cloud_account_id", d.NativeIDColumn, "region", "last_seen_at"}
	values := []string{"?", "?", "?", "?"}
	args := []any{p.e.Account.ID, nativeID, p.region, p.sweepAt}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		names, values, args = append(names, k), append(values, "?"), append(args, set[k])
	}
	zn, zl := requiredColumns(t, p.tx, p.table, names...)
	names, values = append(names, zn...), append(values, zl...)
	var id uint64
	require.NoError(t, p.tx.Raw(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING id", p.table, strings.Join(names, ", "), strings.Join(values, ", ")), args...).Scan(&id).Error)
	return id
}

// prune soft-deletes every live scope row not seen at sweepAt.
func (p *publisher) prune(t *testing.T) int64 {
	t.Helper()
	res := p.tx.Exec("UPDATE "+p.table+" SET deleted_at = clock_timestamp() WHERE cloud_account_id = ? AND region = ? AND last_seen_at < ? AND deleted_at IS NULL",
		p.e.Account.ID, p.region, p.sweepAt)
	require.NoError(t, res.Error)
	return res.RowsAffected
}

// bulkSeed inserts n live rows ("<prefix>-<i>") in one statement.
func (e *capEnv) bulkSeed(t *testing.T, table, region, prefix string, n int, lastSeenAt time.Time, set map[string]string) {
	t.Helper()
	_, d, ok := unitspec.DescriptorByTable(table)
	require.True(t, ok)
	names := []string{"cloud_account_id", d.NativeIDColumn, "region", "last_seen_at"}
	values := []string{"?", "?::text || g", "?", "?"}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		names, values = append(names, k), append(values, set[k])
	}
	zn, zl := requiredColumns(t, e.DB, table, names...)
	names, values = append(names, zn...), append(values, zl...)
	require.NoError(t, e.DB.Exec(fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM generate_series(1, ?) g", table, strings.Join(names, ", "), strings.Join(values, ", ")),
		e.Account.ID, prefix+"-", region, lastSeenAt, n).Error)
}

// exitRow inserts a prior exit record of one asset.
func (e *capEnv) exitRow(t *testing.T, provider, family, kind string, rowID uint64, deletedAt, observedAt time.Time) {
	t.Helper()
	source, evidence := "sync", "sweep"
	var runID, roundID *uint64
	switch kind {
	case changes.KindMissingSweep:
		runID, roundID = ptr(uint64(900001)), ptr(uint64(900000))
	case changes.KindScopeRemoved:
		source, evidence = "scope_change", "local_scope"
	case changes.KindAccountDeleted:
		source, evidence = "account_delete", "local_scope"
	}
	require.NoError(t, e.DB.Exec(`INSERT INTO assets_changes (cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence,
  projection_version, observed_at, asset_deleted_at, source, scope_revision, run_id, round_id)
VALUES (?, ?, ?, ?, 'prior', '', ?, ?, 1, ?, ?, ?, 1, ?, ?)`,
		e.Account.ID, provider, family, rowID, kind, evidence, observedAt, deletedAt, source, runID, roundID).Error)
}

// change is one stored change row as SQL text, for shape assertions.
type change struct {
	Family, Kind, Evidence, NativeID, Region string
	AssetRowID                               uint64
	ChangedFields                            string // text[]::text
	Before, After                            *string
	PreviousObservedAt, AssetDeletedAt       *time.Time
	ObservedAt                               time.Time
	Source                                   string
	ScopeRevision                            int64
	RunID, RoundID, TriggeredByUserID        *uint64
	Trigger                                  *string
	ProjectionVersion                        int16
}

func (e *capEnv) changesFor(t *testing.T, runID uint64) []change {
	t.Helper()
	var out []change
	require.NoError(t, e.DB.Raw(`SELECT family, kind, evidence, native_id, region, asset_row_id, changed_fields::text AS changed_fields,
  before::text AS before, after::text AS after, previous_observed_at, asset_deleted_at, observed_at, source, scope_revision,
  run_id, round_id, triggered_by_user_id, trigger, projection_version
FROM assets_changes WHERE run_id = ? ORDER BY family, asset_row_id, id`, runID).Scan(&out).Error)
	return out
}

func byRow(cs []change) map[string]change {
	out := map[string]change{}
	for _, c := range cs {
		out[fmt.Sprintf("%s:%d", c.Family, c.AssetRowID)] = c
	}
	return out
}

func (e *capEnv) countChanges(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes").Scan(&n).Error)
	return n
}

func (e *capEnv) deletedAt(t *testing.T, table string, id uint64) time.Time {
	t.Helper()
	var at *time.Time
	require.NoError(t, e.DB.Raw("SELECT deleted_at FROM "+table+" WHERE id = ?", id).Scan(&at).Error)
	require.NotNil(t, at)
	return *at
}

type unitState struct {
	ChangeBaselineAt    *time.Time
	ChangeBaselineRunID *uint64
	ChangeGapStartedAt  *time.Time
	ChangeGapEndedAt    *time.Time
}

func (e *capEnv) unitState(t *testing.T, u unitspec.Unit) unitState {
	t.Helper()
	var s []unitState
	require.NoError(t, e.DB.Raw(`SELECT change_baseline_at, change_baseline_run_id, change_gap_started_at, change_gap_ended_at FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`, e.Account.ID, u.ResourceType, u.LocationType, u.Location).Scan(&s).Error)
	require.Len(t, s, 1)
	return s[0]
}

func sameTime(t *testing.T, want time.Time, got *time.Time, msg string) {
	t.Helper()
	require.NotNil(t, got, msg)
	require.True(t, want.Equal(*got), "%s: want %s got %s", msg, want, *got)
}

const (
	awsRegion    = "us-east-1"
	aliyunRegion = "cn-hangzhou"
)

var (
	awsInstanceTable = models.AWSInstance{}.TableName()
	awsVPCTable      = models.AWSVPC{}.TableName()
	awsSubnetTable   = models.AWSSubnet{}.TableName()
	awsSGTable       = models.AWSSecurityGroup{}.TableName()
)

// run executes BeginTx, the publish callback and FinishTx in one tx and
// commits; it returns the summary.
func (e *capEnv) run(t *testing.T, r *changes.Recorder, pc changes.PublishContext, publish func(tx *gorm.DB) (seen, softDeleted int64)) changes.Summary {
	t.Helper()
	ctx := context.Background()
	tx := e.begin(t, pc.Unit)
	c, err := r.BeginTx(ctx, tx, pc)
	require.NoError(t, err)
	seen, softDeleted := publish(tx)
	sum, err := c.FinishTx(ctx, tx, seen, softDeleted)
	require.NoError(t, err)
	require.NoError(t, tx.Commit().Error)
	return sum
}

func TestCaptureKinds(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, ptr(pc.SweepAt.Add(-2*time.Hour)), nil, nil)
	rows := e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: old, Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-b", Region: awsRegion, LastSeenAt: old, Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-c", Region: awsRegion, LastSeenAt: old.Add(time.Minute), Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-d", Region: awsRegion, LastSeenAt: old, DeletedAt: ptr(old.Add(time.Second)), Raw: map[string]any{"state": "running"}},
	)
	a, b, c, d := rows[0], rows[1], rows[2], rows[3]
	var eID uint64
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
		p.keep(t, a.ID, map[string]any{"state": "stopped"})
		p.keep(t, b.ID, nil)
		p.keep(t, d.ID, nil)
		eID = p.insert(t, "i-e", map[string]any{"state": "pending"})
		return 4, p.prune(t)
	})
	require.Equal(t, changes.Summary{FirstSeen: 1, Updated: 1, MissingSweep: 1, Reappeared: 1}, sum)

	got := e.changesFor(t, pc.RunID)
	require.Len(t, got, 4)
	m := byRow(got)
	_, hasB := m[fmt.Sprintf("instance:%d", b.ID)]
	require.False(t, hasB, "unchanged row must not be recorded")

	ra := m[fmt.Sprintf("instance:%d", a.ID)]
	require.Equal(t, "updated", ra.Kind)
	require.Equal(t, "{status}", ra.ChangedFields)
	require.Equal(t, `{"status": "running"}`, *ra.Before)
	require.Equal(t, `{"status": "stopped"}`, *ra.After)
	sameTime(t, old, ra.PreviousObservedAt, "updated previous_observed_at")
	require.Nil(t, ra.AssetDeletedAt)

	rc := m[fmt.Sprintf("instance:%d", c.ID)]
	require.Equal(t, "missing_sweep", rc.Kind)
	sameTime(t, e.deletedAt(t, awsInstanceTable, c.ID), rc.AssetDeletedAt, "missing asset_deleted_at")
	sameTime(t, old.Add(time.Minute), rc.PreviousObservedAt, "missing previous_observed_at")

	rd := m[fmt.Sprintf("instance:%d", d.ID)]
	require.Equal(t, "reappeared", rd.Kind)
	require.Nil(t, rd.PreviousObservedAt)

	re := m[fmt.Sprintf("instance:%d", eID)]
	require.Equal(t, "first_seen", re.Kind)
	require.Nil(t, re.PreviousObservedAt)
	require.Equal(t, "i-e", re.NativeID)

	for _, r := range got {
		require.Equal(t, "sync", r.Source)
		require.Equal(t, "sweep", r.Evidence)
		require.Equal(t, awsRegion, r.Region)
		require.True(t, pc.SweepAt.Equal(r.ObservedAt))
		require.Equal(t, pc.RunID, *r.RunID)
		require.Equal(t, pc.RoundID, *r.RoundID)
		require.Equal(t, "manual", *r.Trigger)
		require.Equal(t, *e.actor, *r.TriggeredByUserID)
		require.Equal(t, pc.ScopeRevision, r.ScopeRevision)
		require.EqualValues(t, 1, r.ProjectionVersion)
	}
}

func TestCaptureStoredProjectionShapes(t *testing.T) {
	t.Run("database", func(t *testing.T) {
		e := newCapEnv(t, "aliyun", aliyunRegion)
		table := models.AliyunDatabase{}.TableName()
		u := regional("aliyun", "database", aliyunRegion)
		pc := e.admit(t, u)
		old := pc.SweepAt.Add(-time.Hour)
		e.SeedUnit(t, u, ptr(old), nil, nil)
		rows := e.Seed(t,
			assetstest.Row{Table: table, NativeID: "db-x", Region: aliyunRegion, LastSeenAt: old, Raw: map[string]any{"engine_version": "8.0.35"}},
			assetstest.Row{Table: table, NativeID: "db-gone", Region: aliyunRegion, LastSeenAt: old, Raw: map[string]any{"engine_version": "5.7", "publicly_accessible": true}},
			assetstest.Row{Table: table, NativeID: "db-back", Region: aliyunRegion, LastSeenAt: old, DeletedAt: ptr(old), Raw: map[string]any{"engine_version": "14"}},
		)
		x, gone, back := rows[0], rows[1], rows[2]
		var fresh uint64
		e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
			p := e.publisher(tx, table, aliyunRegion, pc.SweepAt)
			p.keep(t, x.ID, map[string]any{"publicly_accessible": false, "engine_version": "8.0.36"})
			p.keep(t, back.ID, nil)
			fresh = p.insert(t, "db-new", map[string]any{"engine_version": "16"})
			return 3, p.prune(t)
		})
		type shape struct {
			Kind, ChangedFields                          string
			BeforeText, AfterText, BeforeKeys, AfterKeys *string
			PublicType                                   *string
		}
		read := func(id uint64) shape {
			var s shape
			require.NoError(t, e.DB.Raw(`SELECT kind, changed_fields::text AS changed_fields, before::text AS before_text, after::text AS after_text,
  (SELECT array_agg(k ORDER BY k)::text FROM jsonb_object_keys(before) k) AS before_keys,
  (SELECT array_agg(k ORDER BY k)::text FROM jsonb_object_keys(after) k) AS after_keys,
  jsonb_typeof(before->'publicly_accessible') AS public_type
FROM assets_changes WHERE run_id = ? AND asset_row_id = ?`, pc.RunID, id).Scan(&s).Error)
			return s
		}
		up := read(x.ID)
		require.Equal(t, "updated", up.Kind)
		require.Equal(t, "{engine_version,publicly_accessible}", up.ChangedFields)
		require.Equal(t, `{"engine_version": "8.0.35", "publicly_accessible": null}`, *up.BeforeText)
		require.Equal(t, "null", *up.PublicType)
		require.Equal(t, `{"engine_version": "8.0.36", "publicly_accessible": false}`, *up.AfterText)

		ms := read(gone.ID)
		require.Equal(t, "missing_sweep", ms.Kind)
		require.Nil(t, ms.AfterText)
		require.Equal(t, `{"engine_version": "5.7", "publicly_accessible": true}`, *ms.BeforeText)
		require.Equal(t, "{}", ms.ChangedFields)

		for id, kind := range map[uint64]string{fresh: "first_seen", back.ID: "reappeared"} {
			s := read(id)
			require.Equal(t, kind, s.Kind)
			require.Nil(t, s.BeforeText, kind)
			require.Equal(t, "{engine_version,publicly_accessible}", *s.AfterKeys, kind)
			require.Equal(t, "{}", s.ChangedFields)
		}
	})

	t.Run("instance", func(t *testing.T) {
		e := newCapEnv(t, "aliyun", aliyunRegion)
		table := models.AliyunInstance{}.TableName()
		u := regional("aliyun", "instance", aliyunRegion)
		pc := e.admit(t, u)
		old := pc.SweepAt.Add(-time.Hour)
		e.SeedUnit(t, u, ptr(old), nil, nil)
		nics := `[{"private_ipv4":["10.0.0.5"],"public_ipv4":["203.0.113.5"]}]`
		rows := e.Seed(t, assetstest.Row{Table: table, NativeID: "i-x", Region: aliyunRegion, LastSeenAt: old,
			Raw: map[string]any{"native_status": "Running", "network_interfaces": nics}})
		var fresh uint64
		e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
			p := e.publisher(tx, table, aliyunRegion, pc.SweepAt)
			p.keep(t, rows[0].ID, map[string]any{"native_status": "Stopped"})
			fresh = p.insert(t, "i-new", map[string]any{"native_status": "Running", "network_interfaces": nics})
			return 2, p.prune(t)
		})
		var s struct {
			Kind, Before, After string
			HasAddresses        bool
		}
		require.NoError(t, e.DB.Raw(`SELECT kind, before::text AS before, after::text AS after, (before->'addresses' IS NOT NULL OR after->'addresses' IS NOT NULL) AS has_addresses
FROM assets_changes WHERE run_id = ? AND asset_row_id = ?`, pc.RunID, rows[0].ID).Scan(&s).Error)
		require.Equal(t, "updated", s.Kind)
		require.Equal(t, `{"status": "Running"}`, s.Before)
		require.Equal(t, `{"status": "Stopped"}`, s.After)
		require.False(t, s.HasAddresses)
		var first struct {
			BeforeNull bool
			After      string
		}
		require.NoError(t, e.DB.Raw(`SELECT before IS NULL AS before_null, after::text AS after FROM assets_changes WHERE run_id = ? AND asset_row_id = ?`, pc.RunID, fresh).Scan(&first).Error)
		require.True(t, first.BeforeNull)
		require.Equal(t, `{"status": "Running", "addresses": ["10.0.0.5", "203.0.113.5"]}`, first.After)
	})

	// Fieldless families store SQL NULL on both sides for every kind.
	fieldless := func(t *testing.T, provider, region, resourceType string, tables ...string) {
		e := newCapEnv(t, provider, region)
		u := regional(provider, resourceType, region)
		pc := e.admit(t, u)
		old := pc.SweepAt.Add(-time.Hour)
		e.SeedUnit(t, u, ptr(old), nil, nil)
		var seen int64
		type ids struct{ renamed, gone, back uint64 }
		seeded := map[string]ids{}
		for _, table := range tables {
			rows := e.Seed(t,
				assetstest.Row{Table: table, NativeID: "keep", Region: region, LastSeenAt: old},
				assetstest.Row{Table: table, NativeID: "gone", Region: region, LastSeenAt: old},
				assetstest.Row{Table: table, NativeID: "back", Region: region, LastSeenAt: old, DeletedAt: ptr(old)},
			)
			seeded[table] = ids{rows[0].ID, rows[1].ID, rows[2].ID}
		}
		e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
			var pruned int64
			for _, table := range tables {
				p := e.publisher(tx, table, region, pc.SweepAt)
				p.keep(t, seeded[table].renamed, map[string]any{"name": "renamed"}) // not a governed field
				p.keep(t, seeded[table].back, nil)
				p.insert(t, "new", nil)
				seen += 3
				pruned += p.prune(t)
			}
			return seen, pruned
		})
		var rows []struct {
			Family, Kind string
			Shape        bool
		}
		require.NoError(t, e.DB.Raw(`SELECT family, kind, (before IS NULL AND after IS NULL AND changed_fields = '{}') AS shape
FROM assets_changes WHERE run_id = ? ORDER BY family, kind`, pc.RunID).Scan(&rows).Error)
		require.Len(t, rows, 3*len(tables))
		for _, r := range rows {
			require.True(t, r.Shape, "%s %s must store NULL before/after and no fields", r.Family, r.Kind)
			require.NotEqual(t, "updated", r.Kind)
		}
	}
	t.Run("aliyun network", func(t *testing.T) {
		fieldless(t, "aliyun", aliyunRegion, "network", models.AliyunVPC{}.TableName(), models.AliyunVSwitch{}.TableName())
	})
	t.Run("aliyun security_group", func(t *testing.T) {
		fieldless(t, "aliyun", aliyunRegion, "security_group", models.AliyunSecurityGroup{}.TableName())
	})
	t.Run("aws network", func(t *testing.T) {
		fieldless(t, "aws", awsRegion, "network", awsVPCTable, awsSubnetTable)
	})
	t.Run("aws security_group", func(t *testing.T) {
		fieldless(t, "aws", awsRegion, "security_group", awsSGTable)
	})
}

func TestCaptureMalformedAddedElementsNoUpdate(t *testing.T) {
	e := newCapEnv(t, "aliyun", aliyunRegion)
	table := models.AliyunInstance{}.TableName()
	u := regional("aliyun", "instance", aliyunRegion)
	clean := `[{"private_ipv4":["10.0.0.5"],"public_ipv4":["203.0.113.5"]}]`
	malformed := `[{"private_ipv4":["10.0.0.5", 7, null, "not-an-ip", {"x": 1}],"public_ipv4":["203.0.113.5", true],"private_ipv6":"oops"},` +
		`"garbage", {"private_ipv4": 5, "public_ipv6": {"a": "b"}}, null]`
	// Round 1 stores the clean NICs.
	pc1 := e.admit(t, u)
	e.SeedUnit(t, u, ptr(pc1.SweepAt.Add(-time.Hour)), nil, nil)
	var id uint64
	e.run(t, changes.NewRecorder(true), pc1, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, table, aliyunRegion, pc1.SweepAt)
		id = p.insert(t, "i-x", map[string]any{"native_status": "Running", "network_interfaces": clean})
		return 1, p.prune(t)
	})
	require.Len(t, e.changesFor(t, pc1.RunID), 1)
	// Round 2 stores the same NICs plus malformed elements and NICs.
	pc2 := e.admit(t, u)
	sum := e.run(t, changes.NewRecorder(true), pc2, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, table, aliyunRegion, pc2.SweepAt)
		p.keep(t, id, map[string]any{"network_interfaces": malformed})
		return 1, p.prune(t)
	})
	require.Equal(t, changes.Summary{}, sum)
	require.Empty(t, e.changesFor(t, pc2.RunID))
}

func TestCaptureZeroDiffWritesNothing(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	e.SeedUnit(t, u, nil, nil, nil)
	rows := e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour), Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-b", Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour), Raw: map[string]any{"state": "stopped"}},
	)
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
		p.keep(t, rows[0].ID, map[string]any{"name": "cosmetic"})
		p.keep(t, rows[1].ID, nil)
		return 2, p.prune(t)
	})
	require.Equal(t, changes.Summary{}, sum)
	require.Zero(t, e.countChanges(t))
	st := e.unitState(t, u)
	sameTime(t, pc.SweepAt, st.ChangeBaselineAt, "baseline")
	require.Equal(t, pc.RunID, *st.ChangeBaselineRunID)
}

func TestCaptureBaselineSuppressesOnlyFirstSeen(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, nil, nil, nil)
	rows := e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: old, Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-c", Region: awsRegion, LastSeenAt: old},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-d", Region: awsRegion, LastSeenAt: old, DeletedAt: ptr(old)},
	)
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
		p.keep(t, rows[0].ID, map[string]any{"state": "stopped"})
		p.keep(t, rows[2].ID, nil)
		p.insert(t, "i-new-1", nil)
		p.insert(t, "i-new-2", nil)
		return 4, p.prune(t)
	})
	require.Equal(t, changes.Summary{Updated: 1, MissingSweep: 1, Reappeared: 1}, sum)
	kinds := []string{}
	for _, c := range e.changesFor(t, pc.RunID) {
		kinds = append(kinds, c.Kind)
	}
	slices.Sort(kinds)
	require.Equal(t, []string{"missing_sweep", "reappeared", "updated"}, kinds)
	st := e.unitState(t, u)
	sameTime(t, pc.SweepAt, st.ChangeBaselineAt, "baseline")
	require.Equal(t, pc.RunID, *st.ChangeBaselineRunID)
}

func TestCaptureEmptyFirstSuccessSetsBaseline(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	e.SeedUnit(t, u, nil, nil, nil)
	sum := e.run(t, changes.NewRecorder(true), pc, func(*gorm.DB) (int64, int64) { return 0, 0 })
	require.Equal(t, changes.Summary{}, sum)
	require.Zero(t, e.countChanges(t))
	st := e.unitState(t, u)
	sameTime(t, pc.SweepAt, st.ChangeBaselineAt, "baseline")
	require.Equal(t, pc.RunID, *st.ChangeBaselineRunID)
}

func TestCaptureRolledBackFirstPublishKeepsBaselineNull(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	e.SeedUnit(t, u, nil, nil, nil)
	rows := e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour), Raw: map[string]any{"state": "running"}})
	before := e.state(t, u)
	ctx := context.Background()
	tx := e.begin(t, u)
	c, err := changes.NewRecorder(true).BeginTx(ctx, tx, pc)
	require.NoError(t, err)
	p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
	p.keep(t, rows[0].ID, map[string]any{"state": "stopped"})
	_, err = c.FinishTx(ctx, tx, 1, p.prune(t))
	require.NoError(t, err)
	require.NoError(t, tx.Rollback().Error)
	require.Equal(t, before, e.state(t, u))
	require.Nil(t, e.unitState(t, u).ChangeBaselineAt)
}

func TestCaptureTombstoneReappearanceUsesScopedTombstones(t *testing.T) {
	const sibling = "us-west-2"
	e := newCapEnv(t, "aws", awsRegion, sibling)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, ptr(old), nil, nil)
	high := e.Seed(t, assetstest.Row{Table: awsInstanceTable, ID: 10_000_000, NativeID: "i-high", Region: awsRegion, LastSeenAt: old, DeletedAt: ptr(old)})[0]
	e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-shared", Region: sibling, LastSeenAt: old, DeletedAt: ptr(old)})
	top := e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-shared", Region: awsRegion, LastSeenAt: old, DeletedAt: ptr(old)})[0]
	var maxID uint64
	require.NoError(t, e.DB.Raw("SELECT max(id) FROM "+awsInstanceTable).Scan(&maxID).Error)
	require.Equal(t, top.ID, maxID, "the reactivated row has the highest ID in the table")
	siblingU := regional("aws", "instance", sibling)
	siblingBefore := e.Snapshot(t, siblingU).Assets

	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
		p.keep(t, top.ID, nil)
		p.keep(t, high.ID, nil)
		return 2, p.prune(t)
	})
	require.Equal(t, changes.Summary{Reappeared: 2}, sum)
	got := e.changesFor(t, pc.RunID)
	require.Len(t, got, 2)
	for _, c := range got {
		require.Equal(t, "reappeared", c.Kind)
		require.Equal(t, awsRegion, c.Region)
	}
	require.ElementsMatch(t, []uint64{high.ID, top.ID}, []uint64{got[0].AssetRowID, got[1].AssetRowID})
	require.Equal(t, siblingBefore, e.Snapshot(t, siblingU).Assets)
}

func TestCaptureOverlappingIDsAcrossNetworkTables(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "network", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, ptr(old), nil, nil)
	for _, table := range []string{awsVPCTable, awsSubnetTable} {
		e.Seed(t,
			assetstest.Row{Table: table, ID: 7, NativeID: "gone-7", Region: awsRegion, LastSeenAt: old},
			assetstest.Row{Table: table, ID: 9, NativeID: "back-9", Region: awsRegion, LastSeenAt: old, DeletedAt: ptr(old)},
		)
	}
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		var pruned int64
		for _, table := range []string{awsVPCTable, awsSubnetTable} {
			p := e.publisher(tx, table, awsRegion, pc.SweepAt)
			p.keep(t, 9, nil)
			pruned += p.prune(t)
		}
		return 2, pruned
	})
	require.Equal(t, changes.Summary{MissingSweep: 2, Reappeared: 2}, sum)
	m := byRow(e.changesFor(t, pc.RunID))
	require.Len(t, m, 4)
	require.Equal(t, "missing_sweep", m["vpc:7"].Kind)
	require.Equal(t, "missing_sweep", m["subnet:7"].Kind)
	require.Equal(t, "reappeared", m["vpc:9"].Kind)
	require.Equal(t, "reappeared", m["subnet:9"].Kind)
	sameTime(t, e.deletedAt(t, awsVPCTable, 7), m["vpc:7"].AssetDeletedAt, "vpc tombstone")
	sameTime(t, e.deletedAt(t, awsSubnetTable, 7), m["subnet:7"].AssetDeletedAt, "subnet tombstone")
}

func TestCaptureValidEmptySweep(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, ptr(old), nil, nil)
	e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: old},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-b", Region: awsRegion, LastSeenAt: old},
	)
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		return 0, e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt).prune(t)
	})
	require.Equal(t, changes.Summary{MissingSweep: 2}, sum)
	for _, c := range e.changesFor(t, pc.RunID) {
		require.Equal(t, "missing_sweep", c.Kind)
	}
}

func TestCaptureReconciliationMismatchRollsBack(t *testing.T) {
	regions := []string{"us-east-1", "us-east-2", "us-west-1"}
	e := newCapEnv(t, "aws", regions...)
	cases := []struct {
		name, region string
		physical     bool // physically DELETE the dropped row
		seen, sd     func(seen, sd int64) (int64, int64)
		want         changes.InconsistentError
	}{
		{name: "seen off by one", region: regions[0],
			seen: func(s, d int64) (int64, int64) { return s + 1, d },
			want: changes.InconsistentError{PostLive: 2, Seen: 3, Missing: 1, SoftDeleted: 1}},
		{name: "soft deleted falsified", region: regions[1],
			seen: func(s, d int64) (int64, int64) { return s, d - 1 },
			want: changes.InconsistentError{PostLive: 2, Seen: 2, Missing: 1, SoftDeleted: 0}},
		{name: "pre-live key physically removed", region: regions[2], physical: true,
			seen: func(s, _ int64) (int64, int64) { return s, 1 },
			want: changes.InconsistentError{PostLive: 2, Seen: 2, Missing: 0, SoftDeleted: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := regional("aws", "instance", tc.region)
			pc := e.admit(t, u)
			old := pc.SweepAt.Add(-time.Hour)
			e.SeedUnit(t, u, ptr(old), nil, nil)
			rows := e.Seed(t,
				assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: tc.region, LastSeenAt: old, Raw: map[string]any{"state": "running"}},
				assetstest.Row{Table: awsInstanceTable, NativeID: "i-b", Region: tc.region, LastSeenAt: old},
				assetstest.Row{Table: awsInstanceTable, NativeID: "i-c", Region: tc.region, LastSeenAt: old},
			)
			before := e.state(t, u)
			ctx := context.Background()
			tx := e.begin(t, u)
			c, err := changes.NewRecorder(true).BeginTx(ctx, tx, pc)
			require.NoError(t, err)
			p := e.publisher(tx, awsInstanceTable, tc.region, pc.SweepAt)
			p.keep(t, rows[0].ID, map[string]any{"state": "stopped"})
			p.keep(t, rows[1].ID, nil)
			var sd int64
			if tc.physical {
				require.NoError(t, tx.Exec("DELETE FROM "+awsInstanceTable+" WHERE id = ?", rows[2].ID).Error)
			} else {
				sd = p.prune(t)
			}
			seen, sd := tc.seen(2, sd)
			_, err = c.FinishTx(ctx, tx, seen, sd)
			require.ErrorIs(t, err, changes.ErrInconsistent)
			var ie *changes.InconsistentError
			require.True(t, errors.As(err, &ie))
			require.Equal(t, tc.want, *ie)
			require.NoError(t, tx.Rollback().Error)
			require.Equal(t, before, e.state(t, u))
			require.Empty(t, e.changesFor(t, pc.RunID))
		})
	}
}

// pairing seeds one tombstoned instance X (deleted_at d) in a unit with the
// given recording state, lets prior run exit rows be inserted, reactivates
// X and returns its reappeared row.
type pairing struct {
	e   *capEnv
	u   unitspec.Unit
	pc  changes.PublishContext
	ids []uint64
	d   time.Time // the tombstones' stored deleted_at
}

func newPairing(t *testing.T, n int, state func(sweepAt time.Time) (baseline, gapStarted, gapEnded *time.Time)) *pairing {
	t.Helper()
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	b, gs, ge := state(pc.SweepAt)
	e.SeedUnit(t, u, b, gs, ge)
	d := pc.SweepAt.Add(-30*time.Minute + 123456*time.Microsecond)
	p := &pairing{e: e, u: u, pc: pc, d: d}
	for i := range n {
		row := e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: fmt.Sprintf("i-x%d", i), Region: awsRegion, LastSeenAt: pc.SweepAt.Add(-time.Hour), DeletedAt: ptr(d)})[0]
		p.ids = append(p.ids, row.ID)
	}
	return p
}

func (p *pairing) exit(t *testing.T, i int, kind string, deletedAt, observedAt time.Time) {
	t.Helper()
	p.e.exitRow(t, "aws", "instance", kind, p.ids[i], deletedAt, observedAt)
}

// reactivate publishes all X rows (plus extra new rows) and returns the
// reappeared rows by index.
func (p *pairing) reactivate(t *testing.T, newRows int) ([]change, changes.Summary) {
	t.Helper()
	sum := p.e.run(t, changes.NewRecorder(true), p.pc, func(tx *gorm.DB) (int64, int64) {
		pub := p.e.publisher(tx, awsInstanceTable, awsRegion, p.pc.SweepAt)
		for _, id := range p.ids {
			pub.keep(t, id, nil)
		}
		for i := range newRows {
			pub.insert(t, fmt.Sprintf("i-new%d", i), nil)
		}
		return int64(len(p.ids) + newRows), pub.prune(t)
	})
	m := byRow(p.e.changesFor(t, p.pc.RunID))
	out := make([]change, len(p.ids))
	for i, id := range p.ids {
		c, ok := m[fmt.Sprintf("instance:%d", id)]
		require.True(t, ok)
		require.Equal(t, "reappeared", c.Kind)
		out[i] = c
	}
	return out, sum
}

func baselined(sweepAt time.Time) (*time.Time, *time.Time, *time.Time) {
	return ptr(sweepAt.Add(-3 * time.Hour)), nil, nil
}

func TestPairingCurrentCycleOnly(t *testing.T) {
	p := newPairing(t, 1, baselined)
	older := p.d.Add(-time.Hour)
	p.exit(t, 0, changes.KindMissingSweep, older, older.Add(-time.Minute))
	p.exit(t, 0, changes.KindMissingSweep, p.d, p.d.Add(-time.Second))
	got, _ := p.reactivate(t, 0)
	sameTime(t, p.d.Add(-time.Second), got[0].PreviousObservedAt, "bound to the current cycle")
	require.Equal(t, "sweep", got[0].Evidence)
}

func TestPairingRepeatedTimestampsNull(t *testing.T) {
	p := newPairing(t, 1, baselined)
	p.exit(t, 0, changes.KindMissingSweep, p.d, p.d.Add(-2*time.Second))
	p.exit(t, 0, changes.KindMissingSweep, p.d, p.d.Add(-time.Second))
	got, _ := p.reactivate(t, 0)
	require.Nil(t, got[0].PreviousObservedAt)
	require.Equal(t, "sweep", got[0].Evidence)
}

func TestPairingRecoveryRejectsPreGapExits(t *testing.T) {
	p := newPairing(t, 1, func(sweepAt time.Time) (*time.Time, *time.Time, *time.Time) {
		return ptr(sweepAt.Add(-3 * time.Hour)), ptr(sweepAt.Add(-10 * time.Minute)), nil
	})
	p.exit(t, 0, changes.KindMissingSweep, p.d, p.d.Add(-time.Second))
	got, sum := p.reactivate(t, 2)
	require.Nil(t, got[0].PreviousObservedAt)
	require.Equal(t, "sweep", got[0].Evidence)
	require.Zero(t, sum.FirstSeen, "the recovery publish is a baseline for new IDs")
	require.Len(t, p.e.changesFor(t, p.pc.RunID), 1)
	st := p.e.unitState(t, p.u)
	sameTime(t, p.pc.SweepAt, st.ChangeGapEndedAt, "gap end")
	require.Nil(t, st.ChangeGapStartedAt)
	sameTime(t, p.pc.SweepAt.Add(-3*time.Hour), st.ChangeBaselineAt, "existing baseline kept")
}

func TestPairingAfterGapEndUsesLaterExitOnly(t *testing.T) {
	var gapEnd time.Time
	p := newPairing(t, 2, func(sweepAt time.Time) (*time.Time, *time.Time, *time.Time) {
		gapEnd = sweepAt.Add(-20 * time.Minute)
		return ptr(sweepAt.Add(-3 * time.Hour)), nil, &gapEnd
	})
	p.exit(t, 0, changes.KindMissingSweep, p.d, gapEnd.Add(-time.Minute))
	p.exit(t, 1, changes.KindMissingSweep, p.d, gapEnd.Add(time.Minute))
	got, _ := p.reactivate(t, 0)
	require.Nil(t, got[0].PreviousObservedAt, "exit before the gap end never binds")
	require.Equal(t, "sweep", got[0].Evidence)
	sameTime(t, gapEnd.Add(time.Minute), got[1].PreviousObservedAt, "exit after the gap end binds")
	require.Equal(t, "sweep", got[1].Evidence)
}

func TestPairingPrunedHistoryNull(t *testing.T) {
	p := newPairing(t, 1, baselined)
	got, sum := p.reactivate(t, 0)
	require.Equal(t, changes.Summary{Reappeared: 1}, sum)
	require.Nil(t, got[0].PreviousObservedAt)
	require.Equal(t, "sweep", got[0].Evidence)
}

func TestPairingAfterScopeRemovedIsLocalScope(t *testing.T) {
	p := newPairing(t, 1, baselined)
	p.exit(t, 0, changes.KindScopeRemoved, p.d, p.d)
	got, _ := p.reactivate(t, 0)
	sameTime(t, p.d, got[0].PreviousObservedAt, "scope_removed exit binds")
	require.Equal(t, "local_scope", got[0].Evidence)
}

// clockPublish runs one enabled publish of the pairing unit under a fresh
// run with SweepAt seeded directly (a database clock that stepped back or
// caught up, without touching the host clock). It re-observes keep and
// returns the run's change rows by row.
func (p *pairing) clockPublish(t *testing.T, sweepAt time.Time, keep ...uint64) map[string]change {
	t.Helper()
	pc := p.e.admit(t, p.u)
	pc.SweepAt = sweepAt
	p.e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		pub := p.e.publisher(tx, awsInstanceTable, awsRegion, sweepAt)
		for _, id := range keep {
			pub.keep(t, id, nil)
		}
		return int64(len(keep)), pub.prune(t)
	})
	return byRow(p.e.changesFor(t, pc.RunID))
}

// requireOrderedIntervals fails on any change row whose bound is not
// strictly before its own observation.
func requireOrderedIntervals(t *testing.T, e *capEnv) {
	t.Helper()
	var inverted int64
	require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes WHERE previous_observed_at >= observed_at AND kind = 'reappeared'").Scan(&inverted).Error)
	require.Zero(t, inverted, "no reappeared interval is inverted")
}

func (p *pairing) reappeared(t *testing.T, got map[string]change, i int) change {
	t.Helper()
	c, ok := got[fmt.Sprintf("instance:%d", p.ids[i])]
	require.True(t, ok)
	require.Equal(t, changes.KindReappeared, c.Kind)
	return c
}

// A clock step back after a region removal leaves a matching scope_removed
// exit dated after the next sweep; it never binds (strict upper bound), nor
// does one dated exactly at the sweep.
func TestPairingFutureExitWithoutGap(t *testing.T) {
	p := newPairing(t, 2, baselined)
	s := p.pc.SweepAt
	p.exit(t, 0, changes.KindScopeRemoved, p.d, s.Add(10*time.Minute))
	p.exit(t, 1, changes.KindScopeRemoved, p.d, s)
	got := p.clockPublish(t, s, p.ids...)
	for i := range p.ids {
		x := p.reappeared(t, got, i)
		require.Nil(t, x.PreviousObservedAt, "an exit at or after this sweep never binds")
		require.Equal(t, "sweep", x.Evidence)
	}
	requireOrderedIntervals(t, p.e)
}

// Delayed reactivation without a gap: once the clock has caught up past the
// removal, the exit binds and the interval is ordered.
func TestPairingFutureExitDelayedReactivationWithoutGap(t *testing.T) {
	p := newPairing(t, 1, baselined)
	s := p.pc.SweepAt
	exitAt := s.Add(10 * time.Minute)
	p.exit(t, 0, changes.KindScopeRemoved, p.d, exitAt)
	require.Empty(t, p.clockPublish(t, s), "X stays tombstoned while the clock is behind")
	got := p.clockPublish(t, s.Add(20*time.Minute), p.ids[0])
	x := p.reappeared(t, got, 0)
	sameTime(t, exitAt, x.PreviousObservedAt, "bound once a later sweep follows the exit")
	require.Equal(t, "local_scope", x.Evidence)
	requireOrderedIntervals(t, p.e)
}

// With a gap, a future-dated pre-gap exit is pushed behind the gap end by
// the recovery publish: neither the recovery nor a delayed reactivation
// after the clock catches up binds it. Each cascade tombstone carries its
// exit's observation; the row that stays deleted holds the unique latest
// in-unit exit, so a lookup over live rows only would miss it, and a later
// exit outside the unit must not count.
func TestPairingFutureExitAcrossGap(t *testing.T) {
	var s time.Time
	p := newPairing(t, 2, func(sweepAt time.Time) (*time.Time, *time.Time, *time.Time) {
		s = sweepAt
		return ptr(sweepAt.Add(-3 * time.Hour)), ptr(sweepAt.Add(-time.Minute)), nil
	})
	exit0, exit1 := s.Add(10*time.Minute), s.Add(15*time.Minute+654321*time.Microsecond)
	for i, at := range []time.Time{exit0, exit1} {
		require.NoError(t, p.e.DB.Exec("UPDATE "+awsInstanceTable+" SET deleted_at = ? WHERE id = ?", at, p.ids[i]).Error)
		p.exit(t, i, changes.KindScopeRemoved, at, at)
	}
	// Out-of-unit control: a later exit of a row in another region.
	other := p.e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-other", Region: "us-west-2", LastSeenAt: s.Add(-time.Hour), DeletedAt: ptr(s.Add(time.Hour))})[0]
	p.e.exitRow(t, "aws", "instance", changes.KindScopeRemoved, other.ID, s.Add(time.Hour), s.Add(time.Hour))
	// Recovery at S restores X0 and leaves X1 tombstoned.
	got := p.clockPublish(t, s, p.ids[0])
	x0 := p.reappeared(t, got, 0)
	require.Nil(t, x0.PreviousObservedAt, "the recovery publish pairs nothing")
	require.Equal(t, "sweep", x0.Evidence)
	st := p.e.unitState(t, p.u)
	require.Nil(t, st.ChangeGapStartedAt)
	sameTime(t, exit1, st.ChangeGapEndedAt, "gap end is the latest in-unit exit, of the still-deleted row")
	// The clock catches up; X1 returns after its exit.
	got = p.clockPublish(t, s.Add(20*time.Minute), p.ids[0], p.ids[1])
	x1 := p.reappeared(t, got, 1)
	require.Nil(t, x1.PreviousObservedAt, "a pre-gap exit never binds across the gap")
	require.Equal(t, "sweep", x1.Evidence)
	requireOrderedIntervals(t, p.e)
}

// Two retained exits share the stored deletion time D: an older
// missing_sweep at D-2m and the current scope_removed at D. A re-add sweep
// at or before D (clock stepped back) must see the ambiguity, not bind the
// older cycle once the upper bound hides the current exit.
func TestPairingRepeatedTimestampStraddlesSweep(t *testing.T) {
	for name, offset := range map[string]time.Duration{"S=D-1m": -time.Minute, "S=D": 0} {
		t.Run(name, func(t *testing.T) {
			p := newPairing(t, 1, baselined)
			d := p.d
			p.exit(t, 0, changes.KindMissingSweep, d, d.Add(-2*time.Minute))
			p.exit(t, 0, changes.KindScopeRemoved, d, d)
			got := p.clockPublish(t, d.Add(offset), p.ids[0])
			x := p.reappeared(t, got, 0)
			require.Nil(t, x.PreviousObservedAt, "two matching exits: NULL, never the older cycle")
			require.Equal(t, "sweep", x.Evidence)
		})
	}
}

// The recovery publish records a disappearance at its own sweep; the next
// sweep reactivates the row, and the recovery's own exit (observed at G)
// never binds under the strict lower bound.
func TestPairingRecoveryOwnExitNeverBinds(t *testing.T) {
	var s time.Time
	p := newPairing(t, 0, func(sweepAt time.Time) (*time.Time, *time.Time, *time.Time) {
		s = sweepAt
		return ptr(sweepAt.Add(-3 * time.Hour)), ptr(sweepAt.Add(-time.Minute)), nil
	})
	x := p.e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-live", Region: awsRegion, LastSeenAt: s.Add(-time.Hour)})[0]
	p.ids = []uint64{x.ID}
	got := p.clockPublish(t, s)
	exit, ok := got[fmt.Sprintf("instance:%d", x.ID)]
	require.True(t, ok)
	require.Equal(t, changes.KindMissingSweep, exit.Kind)
	require.True(t, s.Equal(exit.ObservedAt))
	sameTime(t, s, p.e.unitState(t, p.u).ChangeGapEndedAt, "gap end is the recovery sweep")
	got = p.clockPublish(t, s.Add(time.Minute), x.ID)
	r := p.reappeared(t, got, 0)
	require.Nil(t, r.PreviousObservedAt, "the recovery's own exit is at G, not after it")
	require.Equal(t, "sweep", r.Evidence)
	requireOrderedIntervals(t, p.e)
}

func TestReappearedPairsOnStoredDeletedAt(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc1 := e.admit(t, u)
	e.SeedUnit(t, u, ptr(pc1.SweepAt.Add(-time.Hour)), nil, nil)
	x := e.Seed(t, assetstest.Row{Table: awsInstanceTable, NativeID: "i-x", Region: awsRegion, LastSeenAt: pc1.SweepAt.Add(-time.Hour)})[0]
	// Sweep 1 tombstones X through the GORM soft delete (host clock value).
	sum := e.run(t, changes.NewRecorder(true), pc1, func(tx *gorm.DB) (int64, int64) {
		res := tx.Where("cloud_account_id = ? AND region = ? AND last_seen_at < ?", e.Account.ID, awsRegion, pc1.SweepAt).Delete(&models.AWSInstance{})
		require.NoError(t, res.Error)
		return 0, res.RowsAffected
	})
	require.Equal(t, changes.Summary{MissingSweep: 1}, sum)
	var micros int64
	require.NoError(t, e.DB.Raw("SELECT (extract(microseconds FROM deleted_at)::bigint % 1000000) FROM "+awsInstanceTable+" WHERE id = ?", x.ID).Scan(&micros).Error)
	require.NotZero(t, micros, "the GORM tombstone carries a sub-second part")

	pc2 := e.admit(t, u)
	sum = e.run(t, changes.NewRecorder(true), pc2, func(tx *gorm.DB) (int64, int64) {
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc2.SweepAt)
		p.keep(t, x.ID, nil)
		return 1, p.prune(t)
	})
	require.Equal(t, changes.Summary{Reappeared: 1}, sum)
	got := e.changesFor(t, pc2.RunID)
	require.Len(t, got, 1)
	sameTime(t, pc1.SweepAt, got[0].PreviousObservedAt, "paired with sweep 1's missing_sweep")
	require.Equal(t, "sweep", got[0].Evidence)
}

// seed1001 seeds 1,001 running instances and returns the unit and context.
func seed1001(t *testing.T, e *capEnv) (unitspec.Unit, changes.PublishContext) {
	t.Helper()
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	e.SeedUnit(t, u, ptr(pc.SweepAt.Add(-time.Hour)), nil, nil)
	e.bulkSeed(t, awsInstanceTable, awsRegion, "i", 1001, pc.SweepAt.Add(-time.Hour), map[string]string{"state": "'running'"})
	return u, pc
}

// flipAll re-observes every instance of the unit as stopped.
func flipAll(t *testing.T, e *capEnv, tx *gorm.DB, sweepAt time.Time) int64 {
	t.Helper()
	res := tx.Exec("UPDATE "+awsInstanceTable+" SET state = 'stopped', last_seen_at = ? WHERE cloud_account_id = ? AND region = ? AND deleted_at IS NULL", sweepAt, e.Account.ID, awsRegion)
	require.NoError(t, res.Error)
	return res.RowsAffected
}

// sqlLog records every SQL statement run through a session.
type sqlLog struct {
	logger.Interface
	mu   stdsync.Mutex
	sqls []string
}

func newSQLLog() *sqlLog { return &sqlLog{Interface: logger.Discard} }

func (l *sqlLog) LogMode(logger.LogLevel) logger.Interface { return l }

func (l *sqlLog) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sqls = append(l.sqls, sql)
}

func (l *sqlLog) matching(substr string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.sqls {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

func TestCaptureBatchBoundary1001(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u, pc := seed1001(t, e)
	var batches []int
	restore := changes.SetInsertBatchDone(func(n int) { batches = append(batches, n) })
	t.Cleanup(restore)
	ctx := context.Background()
	tx := e.begin(t, u)
	log := newSQLLog()
	session := tx.Session(&gorm.Session{Logger: log})
	c, err := changes.NewRecorder(true).BeginTx(ctx, session, pc)
	require.NoError(t, err)
	seen := flipAll(t, e, tx, pc.SweepAt)
	require.EqualValues(t, 1001, seen)
	sum, err := c.FinishTx(ctx, session, seen, 0)
	require.NoError(t, err)
	require.NoError(t, tx.Commit().Error)
	require.Equal(t, changes.Summary{Updated: 1001}, sum)
	require.Equal(t, []int{1000, 1}, batches)
	require.Equal(t, 2, log.matching(`INSERT INTO "assets_changes"`), "one statement per batch")
	var stats struct{ Total, Distinct, Updated int64 }
	require.NoError(t, e.DB.Raw(`SELECT count(*) AS total, count(DISTINCT asset_row_id) AS distinct, count(*) FILTER (WHERE kind = 'updated') AS updated
FROM assets_changes WHERE run_id = ?`, pc.RunID).Scan(&stats).Error)
	require.Equal(t, struct{ Total, Distinct, Updated int64 }{1001, 1001, 1001}, stats)
}

func TestCaptureSecondBatchFailureRollsBackAll(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u, pc := seed1001(t, e)
	before := e.state(t, u)
	t.Run("second statement fails", func(t *testing.T) {
		assetstest.FailChangeInserts(t, e.DB, 1000)
		ctx := context.Background()
		tx := e.begin(t, u)
		c, err := changes.NewRecorder(true).BeginTx(ctx, tx, pc)
		require.NoError(t, err)
		seen := flipAll(t, e, tx, pc.SweepAt)
		_, err = c.FinishTx(ctx, tx, seen, 0)
		require.ErrorContains(t, err, assetstest.FailChangeInsertsMessage)
		require.NoError(t, tx.Rollback().Error)
	})
	require.Equal(t, before, e.state(t, u))
	require.Zero(t, e.countChanges(t))
}

func TestCaptureClosesCursorsBeforeNextQuery(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	sqlDB, err := e.DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1) // every query of the capture shares one pgx connection
	u := regional("aws", "instance", awsRegion)
	pc := e.admit(t, u)
	old := pc.SweepAt.Add(-time.Hour)
	e.SeedUnit(t, u, ptr(old), nil, nil)
	e.bulkSeed(t, awsInstanceTable, awsRegion, "live", 1200, old, map[string]string{"state": "'running'"})
	e.bulkSeed(t, awsInstanceTable, awsRegion, "tomb", 1100, old, map[string]string{"state": "'running'", "deleted_at": "now()"})
	// Give every tombstone one known stored deleted_at.
	d := old.Add(time.Minute)
	require.NoError(t, e.DB.Exec("UPDATE "+awsInstanceTable+" SET deleted_at = ? WHERE instance_id LIKE 'tomb-%'", d).Error)
	var tombIDs []uint64
	require.NoError(t, e.DB.Raw("SELECT id FROM "+awsInstanceTable+" WHERE instance_id LIKE 'tomb-%' ORDER BY id").Scan(&tombIDs).Error)
	for _, id := range tombIDs[:5] {
		e.exitRow(t, "aws", "instance", changes.KindMissingSweep, id, d, d)
	}
	sum := e.run(t, changes.NewRecorder(true), pc, func(tx *gorm.DB) (int64, int64) {
		// Flip 1,100 live rows, leave 100 to go missing, reactivate all tombstones.
		res := tx.Exec("UPDATE "+awsInstanceTable+" SET state = 'stopped', last_seen_at = ? WHERE instance_id LIKE 'live-%' AND substring(instance_id from 6)::int <= 1100", pc.SweepAt)
		require.NoError(t, res.Error)
		seen := res.RowsAffected
		res = tx.Exec("UPDATE "+awsInstanceTable+" SET deleted_at = NULL, last_seen_at = ? WHERE instance_id LIKE 'tomb-%'", pc.SweepAt)
		require.NoError(t, res.Error)
		seen += res.RowsAffected
		return seen, e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt).prune(t)
	})
	require.Equal(t, changes.Summary{Updated: 1100, MissingSweep: 100, Reappeared: 1100}, sum)
	var bound int64
	require.NoError(t, e.DB.Raw("SELECT count(*) FROM assets_changes WHERE run_id = ? AND kind = 'reappeared' AND previous_observed_at IS NOT NULL", pc.RunID).Scan(&bound).Error)
	require.EqualValues(t, 5, bound)
}

func TestCaptureDisabledOnlyMarksGap(t *testing.T) {
	e := newCapEnv(t, "aws", awsRegion)
	u := regional("aws", "instance", awsRegion)
	pc1 := e.admit(t, u)
	e.SeedUnit(t, u, nil, nil, nil)
	rows := e.Seed(t,
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-a", Region: awsRegion, LastSeenAt: pc1.SweepAt.Add(-time.Hour), Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: awsInstanceTable, NativeID: "i-b", Region: awsRegion, LastSeenAt: pc1.SweepAt.Add(-time.Hour)},
	)
	disabled := changes.NewRecorder(false)
	require.False(t, disabled.Enabled())
	publish := func(pc changes.PublishContext) *sqlLog {
		ctx := context.Background()
		tx := e.begin(t, u)
		log := newSQLLog()
		session := tx.Session(&gorm.Session{Logger: log})
		c, err := disabled.BeginTx(ctx, session, pc)
		require.NoError(t, err)
		p := e.publisher(tx, awsInstanceTable, awsRegion, pc.SweepAt)
		p.keep(t, rows[0].ID, map[string]any{"state": "stopped"})
		sum, err := c.FinishTx(ctx, session, 1, p.prune(t))
		require.NoError(t, err)
		require.Equal(t, changes.Summary{}, sum)
		require.NoError(t, tx.Commit().Error)
		return log
	}
	log := publish(pc1)
	require.Zero(t, log.matching(awsInstanceTable), "a disabled capture reads no asset table")
	require.Zero(t, log.matching("assets_changes"), "a disabled capture writes no change rows")
	require.Zero(t, e.countChanges(t))
	st := e.unitState(t, u)
	sameTime(t, pc1.SweepAt, st.ChangeGapStartedAt, "gap start")
	require.Nil(t, st.ChangeBaselineAt)
	require.Nil(t, st.ChangeGapEndedAt)

	pc2 := e.admit(t, u)
	publish(pc2)
	st = e.unitState(t, u)
	sameTime(t, pc1.SweepAt, st.ChangeGapStartedAt, "the first gap start is kept")
	require.Nil(t, st.ChangeBaselineAt)
	require.Zero(t, e.countChanges(t))
}
