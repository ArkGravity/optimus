//go:build dbtest

package main

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

const edgeDownMessage = "populated edge schema: restore from backup"

// edgeSnapshotTables are the tables whose rows 00030 Down must leave intact.
var edgeSnapshotTables = []string{"assets_sync_runs", "assets_sync_units", "assets_changes"}

// edgeDatabaseAt29 returns a database at head 29 with one legacy-family round
// (closed head planning only a network element, its child and unit row).
func edgeDatabaseAt29(t *testing.T) (*sql.DB, int64, int64, int64) {
	t.Helper()
	database, accountID := syncRoundsDatabaseAtHead(t)
	head, child := seedRoundAt27(t, database, accountID)
	require.NoError(t, goose.UpTo(database, ".", 29))
	return database, accountID, head, child
}

// edgeSnapshots renders every row of the snapshot tables, in a stable order.
func edgeSnapshots(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range edgeSnapshotTables {
		var text string
		require.NoError(t, db.QueryRow(fmt.Sprintf(
			`SELECT coalesce(string_agg(row_to_json(t)::text, E'\n' ORDER BY row_to_json(t)::text), '') FROM %s t`, table)).Scan(&text))
		out[table] = text
	}
	return out
}

func requireVersion(t *testing.T, db *sql.DB, want int64) {
	t.Helper()
	version, err := goose.GetDBVersion(db)
	require.NoError(t, err)
	require.EqualValues(t, want, version)
}

// insertLegacyHead inserts a planning head whose inline plan holds only a
// legacy element; open leaves it unclosed and unexpired.
func insertLegacyHead(t *testing.T, db *sql.DB, accountID int64, plan string, open bool) int64 {
	t.Helper()
	extra := map[string]string{"planned_units": "ARRAY['" + plan + "']", "round_version": "1", "expires_at": "now()+interval '1 hour'"}
	if !open {
		extra["closed_at"] = "now()"
		extra["close_reason"] = "'completed'"
	}
	head, err := insertSyncRun(db, accountID, "planning", "global", "global", "success", extra)
	require.NoError(t, err)
	return head
}

func insertChild(db *sql.DB, accountID, head int64, resourceType, status string) (int64, error) {
	return insertSyncRun(db, accountID, resourceType, "region", "region-a", status,
		map[string]string{"parent_run_id": fmt.Sprint(head), "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1", "expires_at": "now()+interval '1 hour'"})
}

func TestMigration00030Checks(t *testing.T) {
	database, accountID, head, child := edgeDatabaseAt29(t)
	open := insertLegacyHead(t, database, accountID, "instance/region/region-a/region-a", true)
	_, err := insertChild(database, accountID, open, "network_edge", "running")
	requirePostgresCode(t, err, "23514")
	requirePostgresCode(t, insertChange(database, accountID, child, head, map[string]string{"family": "'eip'"}), "23514")

	require.NoError(t, goose.UpTo(database, ".", 30))
	requireVersion(t, database, 30)
	for _, rt := range []string{"network_edge", "route"} {
		_, err := insertChild(database, accountID, open, rt, "running")
		require.NoError(t, err, rt)
	}
	for _, family := range []string{"eip", "nat_gateway", "route_table"} {
		require.NoError(t, insertChange(database, accountID, child, head, map[string]string{"family": "'" + family + "'"}), family)
	}
	_, err = insertChild(database, accountID, open, "bogus", "running")
	requirePostgresCode(t, err, "23514")
	requirePostgresCode(t, insertChange(database, accountID, child, head, map[string]string{"family": "'bogus'"}), "23514")
}

func TestMigration00030DownRefused(t *testing.T) {
	legacyPlan := "instance/region/region-a/region-a"
	cases := []struct {
		name     string
		populate func(t *testing.T, db *sql.DB, accountID, head, child int64)
	}{
		{"successful round with a network_edge child", func(t *testing.T, db *sql.DB, accountID, _, _ int64) {
			edgeHead := insertLegacyHead(t, db, accountID, legacyPlan, false)
			_, err := insertChild(db, accountID, edgeHead, "network_edge", "success")
			require.NoError(t, err)
		}},
		{"round whose network_edge child failed", func(t *testing.T, db *sql.DB, accountID, _, _ int64) {
			edgeHead := insertLegacyHead(t, db, accountID, legacyPlan, false)
			_, err := insertChild(db, accountID, edgeHead, "network_edge", "failed")
			require.NoError(t, err)
		}},
		{"open head before first admission", func(t *testing.T, db *sql.DB, accountID, _, _ int64) {
			insertLegacyHead(t, db, accountID, "network_edge/region/region-a/region-a", true)
		}},
		{"route unit row", func(t *testing.T, db *sql.DB, accountID, _, _ int64) {
			_, err := db.Exec(`INSERT INTO assets_sync_units(cloud_account_id,resource_type,location_type,location,region,accepted_attempt,accepted_sweep_at,accepted_run_id,accepted_scope_revision) VALUES ($1,'route','region','region-a','region-a',1,now(),1,1)`, accountID)
			require.NoError(t, err)
		}},
		{"eip change row", func(t *testing.T, db *sql.DB, accountID, head, child int64) {
			require.NoError(t, insertChange(db, accountID, child, head, map[string]string{"family": "'eip'"}))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database, accountID, head, child := edgeDatabaseAt29(t)
			require.NoError(t, goose.UpTo(database, ".", 30))
			requireVersion(t, database, 30)
			tc.populate(t, database, accountID, head, child)
			want := edgeSnapshots(t, database)

			err := goose.DownTo(database, ".", 29)
			require.ErrorContains(t, err, edgeDownMessage)
			requireVersion(t, database, 30)
			require.Equal(t, want, edgeSnapshots(t, database))

			require.NoError(t, goose.Up(database, "."))
			requireVersion(t, database, 30)
			require.Equal(t, want, edgeSnapshots(t, database))
		})
	}
}

func TestMigration00030EmptyEdgeRollback(t *testing.T) {
	database, accountID, head, child := edgeDatabaseAt29(t)
	for _, overrides := range validChangeRows {
		require.NoError(t, insertChange(database, accountID, child, head, overrides))
	}
	require.NoError(t, goose.UpTo(database, ".", 30))
	requireVersion(t, database, 30)
	want := edgeSnapshots(t, database)

	require.NoError(t, goose.DownTo(database, ".", 29))
	requireVersion(t, database, 29)
	_, err := insertChild(database, accountID, head, "network_edge", "success")
	requirePostgresCode(t, err, "23514")
	requirePostgresCode(t, insertChange(database, accountID, child, head, map[string]string{"family": "'eip'"}), "23514")
	require.Equal(t, want, edgeSnapshots(t, database))

	require.NoError(t, goose.UpTo(database, ".", 30))
	requireVersion(t, database, 30)
}
