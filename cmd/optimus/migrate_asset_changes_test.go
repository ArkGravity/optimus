//go:build dbtest

package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

var assetChangeIndexes = []string{"idx_assets_changes_asset", "idx_assets_changes_account", "idx_assets_changes_recorded_brin"}

// seedRoundAt27 writes a PR 1 round (closed planning head, one unit child)
// and the child's accepted unit row; it returns the head and child IDs.
func seedRoundAt27(t *testing.T, db *sql.DB, accountID int64) (int64, int64) {
	t.Helper()
	head, err := insertSyncRun(db, accountID, "planning", "global", "global", "success",
		map[string]string{"planned_units": "ARRAY['network/region/region-a/region-a']", "round_version": "1", "closed_at": "now()", "close_reason": "'completed'"})
	require.NoError(t, err)
	child, err := insertSyncRun(db, accountID, "network", "region", "region-a", "success",
		map[string]string{"parent_run_id": fmt.Sprint(head), "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1", "expires_at": "now()"})
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO assets_sync_units(cloud_account_id,resource_type,location_type,location,region,accepted_attempt,accepted_sweep_at,accepted_run_id,accepted_scope_revision) VALUES ($1,'network','region','region-a','region-a',1,now(),$2,1)`, accountID, child)
	require.NoError(t, err)
	return head, child
}

// insertChange inserts one assets_changes row from a valid sync first_seen
// base; overrides maps column to a SQL literal (or "NULL") and replaces the
// base value.
func insertChange(db *sql.DB, accountID, runID, roundID int64, overrides map[string]string) error {
	values := map[string]string{
		"cloud_account_id": fmt.Sprint(accountID), "provider": "'aws'", "family": "'instance'", "asset_row_id": "1",
		"native_id": "'i-1'", "region": "'region-a'", "kind": "'first_seen'", "evidence": "'sweep'",
		"projection_version": "1", "observed_at": "now()", "source": "'sync'", "scope_revision": "1",
		"run_id": fmt.Sprint(runID), "round_id": fmt.Sprint(roundID), "trigger": "'cron'",
	}
	for column, literal := range overrides {
		values[column] = literal
	}
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	literals := make([]string, 0, len(columns))
	for _, column := range columns {
		literals = append(literals, values[column])
	}
	_, err := db.Exec(fmt.Sprintf(`INSERT INTO assets_changes(%s) VALUES (%s)`, strings.Join(columns, ","), strings.Join(literals, ",")))
	return err
}

// validChangeRows holds one valid row shape per kind.
var validChangeRows = map[string]map[string]string{
	"first_seen":    {"after": `'{"status":"running"}'`},
	"updated":       {"kind": "'updated'", "changed_fields": "ARRAY['status']", "before": `'{"status":"stopped"}'`, "after": `'{"status":"running"}'`, "previous_observed_at": "now()"},
	"missing_sweep": {"kind": "'missing_sweep'", "asset_deleted_at": "now()", "before": `'{"status":"running"}'`, "previous_observed_at": "now()"},
	"reappeared":    {"kind": "'reappeared'", "after": `'{"status":"running"}'`},
	"scope_removed": {"kind": "'scope_removed'", "source": "'scope_change'", "evidence": "'local_scope'", "run_id": "NULL", "round_id": "NULL", "trigger": "NULL",
		"asset_deleted_at": "now()", "scope_revision": "2"},
	"account_deleted": {"kind": "'account_deleted'", "source": "'account_delete'", "evidence": "'local_scope'", "run_id": "NULL", "round_id": "NULL", "trigger": "NULL",
		"asset_deleted_at": "now()"},
}

func assetChangesDatabaseAtHead(t *testing.T) (*sql.DB, int64, int64, int64) {
	t.Helper()
	database, accountID := syncRoundsDatabaseAtHead(t)
	head, child := seedRoundAt27(t, database, accountID)
	require.NoError(t, goose.UpTo(database, ".", 28))
	return database, accountID, head, child
}

func TestMigrateAssetChangesUpFrom27(t *testing.T) {
	database, accountID := syncRoundsDatabaseAtHead(t)
	seedRoundAt27(t, database, accountID)

	require.NoError(t, goose.UpTo(database, ".", 28))
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 28, version)
	require.True(t, regclassExists(t, database, "assets_changes"))
	var units int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_sync_units`).Scan(&units))
	require.Equal(t, 1, units)

	ctx := context.Background()
	for _, tc := range []struct {
		name string
		keys []string
		desc []bool
	}{
		{"idx_assets_changes_asset", []string{"provider", "family", "asset_row_id", "observed_at", "id"}, []bool{false, false, false, true, true}},
		{"idx_assets_changes_account", []string{"cloud_account_id", "observed_at", "id"}, []bool{false, true, true}},
	} {
		unique, keys, desc, pred := indexShape(t, database, tc.name)
		require.False(t, unique, tc.name)
		require.Equal(t, tc.keys, keys, tc.name)
		require.Equal(t, tc.desc, desc, tc.name)
		require.Empty(t, pred, tc.name)
	}
	var method string
	require.NoError(t, database.QueryRowContext(ctx, `SELECT am.amname FROM pg_class c JOIN pg_am am ON am.oid = c.relam WHERE c.oid = to_regclass('idx_assets_changes_recorded_brin')`).Scan(&method))
	require.Equal(t, "brin", method)
	_, keys, _, _ := indexShape(t, database, "idx_assets_changes_recorded_brin")
	require.Equal(t, []string{"recorded_at"}, keys)
}

func TestMigrateAssetChangesConstraints(t *testing.T) {
	database, accountID, head, child := assetChangesDatabaseAtHead(t)
	cases := []struct {
		name       string
		overrides  map[string]string
		constraint string
	}{
		{"unknown provider", map[string]string{"provider": "'azure'"}, "ck_assets_changes_provider"},
		{"unknown family", map[string]string{"family": "'bucket'"}, "ck_assets_changes_family"},
		{"unknown kind", map[string]string{"kind": "'deleted'"}, "ck_assets_changes_kind"},
		{"sync without run", map[string]string{"run_id": "NULL"}, "ck_assets_changes_source"},
		{"sync with scope_removed", map[string]string{"kind": "'scope_removed'", "asset_deleted_at": "now()"}, "ck_assets_changes_source"},
		{"scope change with sweep evidence", map[string]string{"kind": "'scope_removed'", "source": "'scope_change'", "evidence": "'sweep'", "run_id": "NULL", "round_id": "NULL", "asset_deleted_at": "now()"}, "ck_assets_changes_source"},
		{"account delete with run", map[string]string{"kind": "'account_deleted'", "source": "'account_delete'", "evidence": "'local_scope'", "round_id": "NULL", "asset_deleted_at": "now()"}, "ck_assets_changes_source"},
		{"exit without tombstone", map[string]string{"kind": "'missing_sweep'"}, "ck_assets_changes_exit"},
		{"updated without fields", map[string]string{"kind": "'updated'", "changed_fields": "'{}'"}, "ck_assets_changes_updated"},
		{"unknown actor", map[string]string{"triggered_by_user_id": "999999"}, "assets_changes_triggered_by_user_id_fkey"},
		{"unknown account", map[string]string{"cloud_account_id": "999999"}, "assets_changes_cloud_account_id_fkey"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := insertChange(database, accountID, child, head, tc.overrides)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.constraint)
		})
	}

	for kind, overrides := range validChangeRows {
		require.NoError(t, insertChange(database, accountID, child, head, overrides), kind)
	}
	// run_id and round_id carry no foreign key.
	require.NoError(t, insertChange(database, accountID, 999999, 999998, nil))
	var nullRecorded int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_changes WHERE recorded_at IS NULL`).Scan(&nullRecorded))
	require.Zero(t, nullRecorded)
	var total int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_changes`).Scan(&total))
	require.Equal(t, len(validChangeRows)+1, total)
}

func TestAssetsChangeModelWritesNulls(t *testing.T) {
	database, accountID, head, child := assetChangesDatabaseAtHead(t)
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: database}), &gorm.Config{})
	require.NoError(t, err)
	runID, roundID := uint64(child), uint64(head)
	deletedAt := time.Now()
	sync := models.AssetsChange{
		CloudAccountID: uint64(accountID), Provider: "aws", Family: "vpc", AssetRowID: 7, NativeID: "vpc-1", Region: "region-a",
		Kind: "first_seen", Evidence: "sweep", ProjectionVersion: 1, ObservedAt: time.Now(), Source: "sync", ScopeRevision: 1,
		RunID: &runID, RoundID: &roundID,
	}
	require.NoError(t, gdb.Create(&sync).Error)
	require.NotZero(t, sync.ID)
	cascade := models.AssetsChange{
		CloudAccountID: uint64(accountID), Provider: "gcp", Family: "firewall", AssetRowID: 8, NativeID: "fw-1",
		Kind: "account_deleted", Evidence: "local_scope", ProjectionVersion: 1, ObservedAt: time.Now(), AssetDeletedAt: &deletedAt,
		Source: "account_delete", ScopeRevision: 3,
	}
	require.NoError(t, gdb.Create(&cascade).Error)

	var nulls int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_changes WHERE id=$1 AND before IS NULL AND after IS NULL AND trigger IS NULL AND changed_fields = '{}' AND previous_observed_at IS NULL AND asset_deleted_at IS NULL AND triggered_by_user_id IS NULL AND recorded_at IS NOT NULL`, sync.ID).Scan(&nulls))
	require.Equal(t, 1, nulls)
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM assets_changes WHERE id=$1 AND run_id IS NULL AND round_id IS NULL AND before IS NULL AND after IS NULL AND changed_fields = '{}'`, cascade.ID).Scan(&nulls))
	require.Equal(t, 1, nulls)

	var loaded models.AssetsChange
	require.NoError(t, gdb.First(&loaded, sync.ID).Error)
	require.False(t, loaded.RecordedAt.IsZero())
	require.Equal(t, &runID, loaded.RunID)
	require.Nil(t, loaded.Trigger)
	require.Empty(t, loaded.ChangedFields)
}

func TestMigrateAssetChangesDownPopulated(t *testing.T) {
	database, accountID, head, child := assetChangesDatabaseAtHead(t)
	var unitSnapshot string
	require.NoError(t, database.QueryRow(`SELECT row_to_json(u)::text FROM assets_sync_units u`).Scan(&unitSnapshot))
	for kind, overrides := range validChangeRows {
		require.NoError(t, insertChange(database, accountID, child, head, overrides), kind)
	}

	require.NoError(t, goose.DownTo(database, ".", 27))
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 27, version)
	require.False(t, regclassExists(t, database, "assets_changes"))
	for _, index := range assetChangeIndexes {
		require.False(t, regclassExists(t, database, index), index)
	}
	var actual string
	require.NoError(t, database.QueryRow(`SELECT row_to_json(u)::text FROM assets_sync_units u`).Scan(&actual))
	require.Equal(t, unitSnapshot, actual)
	require.NoError(t, goose.UpTo(database, ".", 28))
}
