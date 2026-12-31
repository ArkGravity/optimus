//go:build dbtest

package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lib/pq"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/migrations"
)

// syncRoundColumns are the thirteen assets_sync_runs columns added by 00027.
var syncRoundColumns = []string{"parent_run_id", "planned_units", "attempt", "expires_at", "closed_at", "close_reason", "round_version",
	"final_planned", "final_succeeded", "final_empty", "final_failed", "final_interrupted", "final_omitted"}

var syncRoundConstraints = []string{"ck_assets_sync_run_parent", "ck_assets_sync_run_planned", "ck_assets_sync_run_closed", "ck_assets_sync_run_version", "ck_assets_sync_run_final"}

var syncRoundIndexes = []string{"uq_assets_sync_runs_child_unit", "idx_assets_sync_runs_rounds", "idx_assets_sync_runs_running", "idx_assets_sync_runs_open_heads", "idx_assets_sync_runs_live_heads"}

// insertSyncRun inserts one assets_sync_runs row; extra maps column to a SQL
// literal appended to the legacy required columns.
func insertSyncRun(db *sql.DB, accountID int64, resourceType, locationType, location, status string, extra map[string]string) (int64, error) {
	columns := "cloud_account_id,region,resource_type,started_at,status,trigger,provider,location_type,location,scope_revision"
	values := "$1,$2,$3,now(),$4,'cron','aws',$5,$6,1"
	for column, literal := range extra {
		columns += "," + column
		values += "," + literal
	}
	region := location
	if locationType == "global" {
		region = ""
	}
	var id int64
	err := db.QueryRow(fmt.Sprintf(`INSERT INTO assets_sync_runs(%s) VALUES (%s) RETURNING id`, columns, values),
		accountID, region, resourceType, status, locationType, location).Scan(&id)
	return id, err
}

func syncRoundsDatabaseAt26(t *testing.T) (*sql.DB, int64) {
	t.Helper()
	database, accountID, _ := nativeAssetDatabase(t)
	goose.SetBaseFS(migrations.FS)
	require.NoError(t, goose.UpTo(database, ".", 26))
	return database, accountID
}

func syncRoundsDatabaseAtHead(t *testing.T) (*sql.DB, int64) {
	t.Helper()
	database, accountID := syncRoundsDatabaseAt26(t)
	require.NoError(t, goose.UpTo(database, ".", 27))
	return database, accountID
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// indexShape reads an index from the catalog: uniqueness, key columns in
// indkey order, per-key DESC flags from indoption and the deparsed predicate.
func indexShape(t *testing.T, db queryRower, name string) (bool, []string, []bool, string) {
	t.Helper()
	var unique bool
	var keys pq.StringArray
	var desc pq.BoolArray
	var pred string
	require.NoError(t, db.QueryRowContext(context.Background(), `
SELECT i.indisunique,
       (SELECT array_agg(a.attname::text ORDER BY k.ord) FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
          JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum),
       (SELECT array_agg((o.opt & 1) = 1 ORDER BY o.ord) FROM unnest(i.indoption::int2[]) WITH ORDINALITY o(opt, ord)),
       coalesce(pg_get_expr(i.indpred, i.indrelid), '')
  FROM pg_index i WHERE i.indexrelid = to_regclass($1)`, name).Scan(&unique, &keys, &desc, &pred), name)
	return unique, []string(keys), []bool(desc), pred
}

func regclassExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, db.QueryRow(`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists))
	return exists
}

func TestMigrateSyncRoundsUpgradeFrom26(t *testing.T) {
	database, accountID := syncRoundsDatabaseAt26(t)
	for _, row := range []struct{ rt, lt, loc, status string }{
		{"planning", "global", "global", "running"},
		{"planning", "global", "global", "success"},
		{"network", "region", "region-a", "running"},
		{"network", "region", "region-a", "success"},
		{"instance", "region", "region-b", "skipped"},
	} {
		_, err := insertSyncRun(database, accountID, row.rt, row.lt, row.loc, row.status, nil)
		require.NoError(t, err)
	}

	require.NoError(t, goose.UpTo(database, ".", 27))
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 27, version)

	var total, legacy int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs`).Scan(&total))
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE round_version IS NULL AND expires_at IS NULL AND closed_at IS NULL AND close_reason IS NULL AND parent_run_id IS NULL AND planned_units IS NULL AND attempt IS NULL AND final_planned IS NULL`).Scan(&legacy))
	require.Equal(t, 5, total)
	require.Equal(t, total, legacy)

	require.True(t, regclassExists(t, database, "assets_sync_units"))
	var pk string
	require.NoError(t, database.QueryRow(`SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid='assets_sync_units'::regclass AND contype='p'`).Scan(&pk))
	require.Equal(t, "PRIMARY KEY (cloud_account_id, resource_type, location_type, location)", pk)

	// Compare predicates against reference indexes on a LIKE copy so the
	// expected text comes from the server's own deparser.
	ctx := context.Background()
	conn, err := database.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `CREATE TEMP TABLE ref (LIKE assets_sync_runs)`)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, ref, where string
		unique           bool
		keys             []string
		desc             []bool
	}{
		{"uq_assets_sync_runs_child_unit", "ref_child_unit", "parent_run_id IS NOT NULL", true,
			[]string{"parent_run_id", "resource_type", "location_type", "location"}, []bool{false, false, false, false}},
		// indkey lists the INCLUDE column after the keys; indoption covers keys only.
		{"idx_assets_sync_runs_rounds", "ref_rounds", "resource_type = 'planning' AND parent_run_id IS NULL", false,
			[]string{"cloud_account_id", "id", "status", "error_code", "round_version", "started_at", "expires_at", "closed_at", "final_planned", "final_succeeded"}, []bool{false, true}},
		{"idx_assets_sync_runs_running", "ref_running", "status = 'running'", false,
			[]string{"expires_at", "id"}, []bool{false, false}},
		{"idx_assets_sync_runs_live_heads", "ref_live_heads", "resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL", false,
			[]string{"cloud_account_id", "id"}, []bool{false, true}},
		{"idx_assets_sync_runs_open_heads", "ref_open_heads", "resource_type = 'planning' AND planned_units IS NOT NULL AND closed_at IS NULL", false,
			[]string{"id"}, []bool{false}},
	} {
		unique, keys, desc, pred := indexShape(t, conn, tc.name)
		require.Equal(t, tc.unique, unique, tc.name)
		require.Equal(t, tc.keys, keys, tc.name)
		require.Equal(t, tc.desc, desc, tc.name)
		_, err = conn.ExecContext(ctx, fmt.Sprintf(`CREATE INDEX %s ON ref(id) WHERE %s`, tc.ref, tc.where))
		require.NoError(t, err)
		_, _, _, want := indexShape(t, conn, "pg_temp."+tc.ref)
		require.NotEmpty(t, want)
		require.Equal(t, want, pred, tc.name)
	}

	var kind string
	require.NoError(t, database.QueryRow(`SELECT relkind::text FROM pg_class WHERE relname='assets_sync_attempt_seq'`).Scan(&kind))
	require.Equal(t, "S", kind)
	var first, second int64
	require.NoError(t, database.QueryRow(`SELECT nextval('assets_sync_attempt_seq')`).Scan(&first))
	require.NoError(t, database.QueryRow(`SELECT nextval('assets_sync_attempt_seq')`).Scan(&second))
	require.Greater(t, second, first)
}

func TestMigrateSyncRoundsConstraints(t *testing.T) {
	database, accountID := syncRoundsDatabaseAtHead(t)
	head, err := insertSyncRun(database, accountID, "planning", "global", "global", "success",
		map[string]string{"planned_units": "ARRAY['network/region/region-a/region-a']", "round_version": "1", "expires_at": "now()+interval '1 hour'"})
	require.NoError(t, err)
	parent := fmt.Sprint(head)
	_, err = insertSyncRun(database, accountID, "network", "region", "region-a", "running",
		map[string]string{"parent_run_id": parent, "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1", "expires_at": "now()+interval '1 hour'"})
	require.NoError(t, err)

	cases := []struct {
		name, rt, lt, loc string
		extra             map[string]string
		constraint        string
	}{
		{"parent on planning", "planning", "global", "global", map[string]string{"parent_run_id": parent}, "ck_assets_sync_run_parent"},
		{"duplicate child unit", "network", "region", "region-a", map[string]string{"parent_run_id": parent}, "uq_assets_sync_runs_child_unit"},
		{"planned units on unit run", "network", "region", "region-b", map[string]string{"planned_units": "ARRAY['network/region/region-b/region-b']"}, "ck_assets_sync_run_planned"},
		{"empty planned units", "planning", "global", "global", map[string]string{"planned_units": "'{}'"}, "ck_assets_sync_run_planned"},
		{"closed without reason", "planning", "global", "global", map[string]string{"closed_at": "now()"}, "ck_assets_sync_run_closed"},
		{"reason without closed", "planning", "global", "global", map[string]string{"close_reason": "'completed'"}, "ck_assets_sync_run_closed"},
		{"unknown reason", "planning", "global", "global", map[string]string{"closed_at": "now()", "close_reason": "'done'"}, "ck_assets_sync_run_closed"},
		{"closed unit run", "network", "region", "region-b", map[string]string{"closed_at": "now()", "close_reason": "'completed'"}, "ck_assets_sync_run_closed"},
		{"round version two", "planning", "global", "global", map[string]string{"round_version": "2"}, "ck_assets_sync_run_version"},
		{"round version zero", "planning", "global", "global", map[string]string{"round_version": "0"}, "ck_assets_sync_run_version"},
		{"final counts on open head", "planning", "global", "global", map[string]string{"final_planned": "0", "final_succeeded": "0", "final_empty": "0", "final_failed": "0", "final_interrupted": "0", "final_omitted": "0"}, "ck_assets_sync_run_final"},
		{"partial final counts", "planning", "global", "global", map[string]string{"closed_at": "now()", "close_reason": "'completed'", "final_planned": "1"}, "ck_assets_sync_run_final"},
		{"final counts on unit run", "network", "region", "region-b", map[string]string{"final_planned": "0", "final_succeeded": "0", "final_empty": "0", "final_failed": "0", "final_interrupted": "0", "final_omitted": "0"}, "ck_assets_sync_run_final"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := insertSyncRun(database, accountID, tc.rt, tc.lt, tc.loc, "failed", tc.extra)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.constraint)
		})
	}

	// Valid shapes: a second child for another unit, every close reason, a
	// terminal skipped head without plan or expiry.
	_, err = insertSyncRun(database, accountID, "network", "region", "region-b", "success",
		map[string]string{"parent_run_id": parent, "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1"})
	require.NoError(t, err)
	for _, reason := range []string{"completed", "stopped_identity", "stopped_deadline", "stopped_canceled", "stopped_error", "planning_failed", "skipped", "expired"} {
		_, err = insertSyncRun(database, accountID, "planning", "global", "global", "skipped",
			map[string]string{"closed_at": "now()", "close_reason": "'" + reason + "'", "round_version": "1"})
		require.NoError(t, err, reason)
	}
	// A closed head carries all six final counts.
	_, err = insertSyncRun(database, accountID, "planning", "global", "global", "success",
		map[string]string{"planned_units": "ARRAY['network/region/region-a/region-a']", "round_version": "1", "closed_at": "now()", "close_reason": "'completed'",
			"final_planned": "1", "final_succeeded": "1", "final_empty": "0", "final_failed": "0", "final_interrupted": "0", "final_omitted": "0"})
	require.NoError(t, err)
	// The same unit under a different head is not a duplicate.
	other, err := insertSyncRun(database, accountID, "planning", "global", "global", "running",
		map[string]string{"planned_units": "ARRAY['network/region/region-a/region-a']", "round_version": "1"})
	require.NoError(t, err)
	_, err = insertSyncRun(database, accountID, "network", "region", "region-a", "running",
		map[string]string{"parent_run_id": fmt.Sprint(other), "round_version": "1"})
	require.NoError(t, err)

	_, err = database.Exec(`DELETE FROM assets_sync_runs WHERE id=$1`, head)
	require.NoError(t, err)
	var children int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE parent_run_id=$1`, head).Scan(&children))
	require.Zero(t, children)
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE parent_run_id=$1`, other).Scan(&children))
	require.Equal(t, 1, children)
}

func TestSyncRunModelWritesNulls(t *testing.T) {
	// Head 30: the model carries plan_id (00030), so GORM inserts it.
	database, accountID := syncRoundsDatabaseAtHead(t)
	require.NoError(t, goose.UpTo(database, ".", 30))
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: database}), &gorm.Config{})
	require.NoError(t, err)
	run := models.AssetsSyncRun{
		CloudAccountID: uint64(accountID), Provider: "aws", LocationType: "region", Location: "region-a",
		ScopeRevision: 1, Region: "region-a", ResourceType: "network", StartedAt: time.Now(), Status: "running", Trigger: "cron",
	}
	require.NoError(t, gdb.Create(&run).Error)
	var nulls int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE id=$1 AND planned_units IS NULL AND plan_id IS NULL AND attempt IS NULL AND round_version IS NULL AND parent_run_id IS NULL AND expires_at IS NULL AND closed_at IS NULL AND close_reason IS NULL AND final_planned IS NULL AND final_omitted IS NULL`, run.ID).Scan(&nulls))
	require.Equal(t, 1, nulls)

	planned := models.StringArray{"network/region/region-a/region-a"}
	version := int16(1)
	head := models.AssetsSyncRun{
		CloudAccountID: uint64(accountID), Provider: "aws", LocationType: "global", Location: "global",
		ScopeRevision: 1, ResourceType: "planning", StartedAt: time.Now(), Status: "success", Trigger: "cron",
		PlannedUnits: &planned, RoundVersion: &version,
	}
	require.NoError(t, gdb.Create(&head).Error)
	var loaded models.AssetsSyncRun
	require.NoError(t, gdb.First(&loaded, head.ID).Error)
	require.NotNil(t, loaded.PlannedUnits)
	require.Equal(t, planned, *loaded.PlannedUnits)
	require.Equal(t, &version, loaded.RoundVersion)
	require.Nil(t, loaded.Attempt)

	unit := models.AssetsSyncUnit{
		CloudAccountID: uint64(accountID), ResourceType: "network", LocationType: "region", Location: "region-a",
		Region: "region-a", AcceptedSweepAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}
	require.NoError(t, gdb.Create(&unit).Error)
	var unitNulls int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_units WHERE cloud_account_id=$1 AND zone='' AND accepted_attempt IS NULL AND accepted_run_id IS NULL AND accepted_scope_revision IS NULL AND change_baseline_at IS NULL AND change_baseline_run_id IS NULL AND change_gap_started_at IS NULL AND change_gap_ended_at IS NULL`, accountID).Scan(&unitNulls))
	require.Equal(t, 1, unitNulls)
}

func TestSyncUnitModelInfinityRoundTrip(t *testing.T) {
	database, accountID := syncRoundsDatabaseAtHead(t)
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: database}), &gorm.Config{})
	require.NoError(t, err)
	_, err = database.Exec(`INSERT INTO assets_sync_units(cloud_account_id,resource_type,location_type,location,region,accepted_sweep_at) VALUES ($1,'network','region','region-a','region-a','-infinity')`, accountID)
	require.NoError(t, err)

	var unit models.AssetsSyncUnit
	require.NoError(t, gdb.Where("cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?", accountID, "network", "region", "region-a").First(&unit).Error)
	require.True(t, unit.AcceptedSweepAt.Valid)
	require.Equal(t, pgtype.NegativeInfinity, unit.AcceptedSweepAt.InfinityModifier)

	finite := time.Date(2026, 12, 25, 10, 11, 12, 345678000, time.UTC)
	unit.AcceptedSweepAt = pgtype.Timestamptz{Time: finite, Valid: true}
	require.NoError(t, gdb.Save(&unit).Error)
	var stored time.Time
	var isFinite bool
	require.NoError(t, database.QueryRow(`SELECT accepted_sweep_at, isfinite(accepted_sweep_at) FROM assets_sync_units WHERE cloud_account_id=$1`, accountID).Scan(&stored, &isFinite))
	require.True(t, isFinite)
	require.True(t, finite.Equal(stored), "stored %s", stored)
	var count int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_units`).Scan(&count))
	require.Equal(t, 1, count)
}

func TestMigrateSyncRoundsDownPopulated(t *testing.T) {
	database, accountID := syncRoundsDatabaseAt26(t)
	legacyID, err := insertSyncRun(database, accountID, "instance", "region", "region-a", "success", nil)
	require.NoError(t, err)
	var snapshot string
	require.NoError(t, database.QueryRow(`SELECT row_to_json(r)::text FROM assets_sync_runs r WHERE id=$1`, legacyID).Scan(&snapshot))

	require.NoError(t, goose.UpTo(database, ".", 27))
	head, err := insertSyncRun(database, accountID, "planning", "global", "global", "success",
		map[string]string{"planned_units": "ARRAY['network/region/region-a/region-a']", "round_version": "1", "closed_at": "now()", "close_reason": "'completed'"})
	require.NoError(t, err)
	_, err = insertSyncRun(database, accountID, "network", "region", "region-a", "success",
		map[string]string{"parent_run_id": fmt.Sprint(head), "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1", "expires_at": "now()"})
	require.NoError(t, err)
	_, err = database.Exec(`INSERT INTO assets_sync_units(cloud_account_id,resource_type,location_type,location,region,accepted_attempt,accepted_sweep_at,accepted_run_id,accepted_scope_revision) VALUES ($1,'network','region','region-a','region-a',1,now(),$2,1)`, accountID, head)
	require.NoError(t, err)

	require.NoError(t, goose.DownTo(database, ".", 26))
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 26, version)
	require.False(t, regclassExists(t, database, "assets_sync_units"))
	require.False(t, regclassExists(t, database, "assets_sync_attempt_seq"))
	for _, index := range syncRoundIndexes {
		require.False(t, regclassExists(t, database, index), index)
	}
	var n int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conname = ANY($1)`, "{"+strings.Join(syncRoundConstraints, ",")+"}").Scan(&n))
	require.Zero(t, n)
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='assets_sync_runs' AND column_name = ANY($1)`, "{"+strings.Join(syncRoundColumns, ",")+"}").Scan(&n))
	require.Zero(t, n)
	// Legacy columns and rows survive; rows written by 1B remain as legacy-shaped rows.
	var actual string
	require.NoError(t, database.QueryRow(`SELECT row_to_json(r)::text FROM assets_sync_runs r WHERE id=$1`, legacyID).Scan(&actual))
	require.Equal(t, snapshot, actual)
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_runs`).Scan(&n))
	require.Equal(t, 3, n)
	require.NoError(t, goose.UpTo(database, ".", 27))
}
