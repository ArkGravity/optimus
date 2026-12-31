//go:build dbtest

package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/ory/dockertest/v3"
	"github.com/ory/dockertest/v3/docker"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	testdb "github.com/ArkGravity/optimus/internal/infra/db"
)

func TestRunGoose_UpAppliesAllMigrations(t *testing.T) {
	db, teardown := startRawPostgres(t)
	defer teardown()

	require.NoError(t, runGoose(db, "up"))

	var maxVersion int64
	require.NoError(t,
		db.QueryRow("SELECT MAX(version_id) FROM goose_db_version").Scan(&maxVersion))
	require.Equal(t, int64(30), maxVersion, "current schema must end at 00030")

	rows, err := db.Query("SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' ORDER BY table_name")
	require.NoError(t, err)
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Err())
	require.ElementsMatch(t, []string{
		"users", "roles", "permissions", "user_roles", "role_permissions", "menus", "refresh_tokens", "audit_logs",
		"credentials_ssh_keys", "credentials_kubeconfigs", "credentials_cloud_keys", "clusters",
		"apps_chart_repos", "apps_applications", "goose_db_version", "docker_hosts", "credentials_git_repos", "docker_compose_apps", "docker_compose_deployments",
		"cloud_accounts", "aws_instances", "aws_vpcs", "aws_subnets", "aws_databases", "assets_sync_runs", "aws_security_groups",
		"aliyun_instances", "aliyun_vpcs", "aliyun_vswitches", "aliyun_databases", "aliyun_security_groups",
		"gcp_instances", "gcp_networks", "gcp_subnets", "gcp_databases", "gcp_firewalls",
		"user_groups", "user_group_members", "asset_access_policies", "assets_sync_units", "assets_changes",
		"assets_sync_plans",
	}, tables)

}

// relationRefColumns are the columns 00029 adds, per table.
var relationRefColumns = map[string][]string{
	"aws_instances":    {"firewall_refs"},
	"aliyun_instances": {"firewall_refs"},
	"aws_databases":    {"network_ref", "subnet_refs", "firewall_refs"},
	"aliyun_databases": {"network_ref", "subnet_refs"},
	"gcp_databases":    {"network_ref"},
}

var relationRefConstraints = []string{"ck_aws_instances_firewall_refs", "ck_aliyun_instances_firewall_refs", "ck_aws_databases_refs", "ck_aliyun_databases_refs"}

var relationRefIndexes = []string{"idx_aws_instances_subnet", "idx_aws_databases_network_ref", "idx_aliyun_databases_network_ref", "idx_gcp_databases_network_ref"}

// droppedRelationRefIndexes were in the spec's 00029 text; the Phase 2 PR 3
// measurements removed them (reverse firewall reads use the account/region
// key-tuple prefix).
var droppedRelationRefIndexes = []string{"idx_aws_instances_firewall_refs", "idx_aliyun_instances_firewall_refs", "idx_aws_databases_firewall_refs"}

// relationRefTables maps each 00029 table to its native-id column.
var relationRefTables = map[string]string{
	"aws_instances": "instance_id", "aliyun_instances": "instance_id", "aws_databases": "db_instance_id",
	"aliyun_databases": "database_id", "gcp_databases": "database_id",
}

func insertRelationRefRow(db *sql.DB, accountID int64, table, nativeID, column, literal string) error {
	columns, values := "cloud_account_id,region,"+relationRefTables[table]+",last_seen_at", "$1,'region-a',$2,now()"
	if column != "" {
		columns += "," + column
		values += "," + literal
	}
	_, err := db.Exec(fmt.Sprintf(`INSERT INTO %s(%s) VALUES (%s)`, table, columns, values), accountID, nativeID)
	return err
}

// rowWithoutRelationRefs returns row JSON without the 00029 columns of table,
// requiring each to be present and NULL. Tables 00029 does not touch pass
// through re-encoded.
func rowWithoutRelationRefs(t *testing.T, table, row string) string {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(row), &decoded))
	for _, column := range relationRefColumns[table] {
		value, present := decoded[column]
		require.True(t, present, "%s.%s", table, column)
		require.Nil(t, value, "%s.%s", table, column)
		delete(decoded, column)
	}
	out, err := json.Marshal(decoded)
	require.NoError(t, err)
	return string(out)
}

func columnExists(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, db.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name=$2)`, table, column).Scan(&exists))
	return exists
}

func TestMigration00029RelationRefs(t *testing.T) {
	database, accountID := syncRoundsDatabaseAtHead(t)
	require.NoError(t, goose.UpTo(database, ".", 28))
	for table := range relationRefTables {
		require.NoError(t, insertRelationRefRow(database, accountID, table, "legacy", "", ""), table)
	}

	require.NoError(t, goose.UpTo(database, ".", 29))
	for table, columns := range relationRefColumns {
		for _, column := range columns {
			var isNull bool
			require.NoError(t, database.QueryRow(fmt.Sprintf(`SELECT %s IS NULL FROM %s WHERE %s='legacy'`, column, table, relationRefTables[table])).Scan(&isNull))
			require.True(t, isNull, "%s.%s", table, column)
		}
	}

	checked := []struct{ table, column string }{
		{"aws_instances", "firewall_refs"}, {"aliyun_instances", "firewall_refs"},
		{"aws_databases", "subnet_refs"}, {"aws_databases", "firewall_refs"}, {"aliyun_databases", "subnet_refs"},
	}
	// The CHECKs bound the array shape only: one dimension from index 1 and
	// no NULL element. Byte order, uniqueness and the 128-character bound
	// are collector rules (resource.TestCanonicalRefs), so such rows are
	// accepted here.
	long := "ARRAY['" + strings.Repeat("x", 129) + "']"
	for _, tc := range checked {
		name := tc.table + "." + tc.column
		for i, literal := range []string{"'{}'", "'{a,b}'", "'{b,a}'", "'{a,a}'", long} {
			require.NoError(t, insertRelationRefRow(database, accountID, tc.table, fmt.Sprintf("%s-ok-%d", tc.column, i), tc.column, literal), name)
		}
		for i, literal := range []string{"ARRAY[NULL]::text[]", "ARRAY['a', NULL]::text[]", "'{{a,b},{c,d}}'::text[]", "'[0:1]={a,b}'::text[]"} {
			err := insertRelationRefRow(database, accountID, tc.table, fmt.Sprintf("%s-bad-%d", tc.column, i), tc.column, literal)
			requirePostgresCode(t, err, "23514")
		}
	}
	for _, index := range relationRefIndexes {
		var count int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexname=$1`, index).Scan(&count))
		require.Equal(t, 1, count, index)
	}
	for _, index := range droppedRelationRefIndexes {
		require.False(t, regclassExists(t, database, index), index)
	}

	require.NoError(t, goose.DownTo(database, ".", 28))
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 28, version)
	for table, columns := range relationRefColumns {
		for _, column := range columns {
			require.False(t, columnExists(t, database, table, column), "%s.%s", table, column)
		}
	}
	for _, index := range relationRefIndexes {
		require.False(t, regclassExists(t, database, index), index)
	}
	for _, constraint := range relationRefConstraints {
		var count int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conname=$1`, constraint).Scan(&count))
		require.Zero(t, count, constraint)
	}
	require.NoError(t, goose.UpTo(database, ".", 29))
}

func TestRunGoose_UpIsIdempotent(t *testing.T) {
	db, teardown := startRawPostgres(t)
	defer teardown()

	require.NoError(t, runGoose(db, "up"))
	// Second invocation must succeed without changing anything.
	require.NoError(t, runGoose(db, "up"))
}

func TestRunGoose_RejectsUnknownDirection(t *testing.T) {
	// No DB needed — runGoose returns the error before touching the DB.
	err := runGoose(nil, "sideways")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown direction")
}

// startRawPostgres boots a clean Postgres container with NO migrations
// pre-applied. Distinct from internal/infra/db.StartTestPostgres which
// auto-migrates — we explicitly want a virgin DB so runGoose has work to do.
func startRawPostgres(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	if dsn := os.Getenv("OPTIMUS_TEST_POSTGRES_DSN"); dsn != "" {
		return testdb.StartSharedTestDatabase(t, dsn)
	}
	pool, err := dockertest.NewPool("")
	require.NoError(t, err)

	res, err := pool.RunWithOptions(&dockertest.RunOptions{
		Repository: "postgres",
		Tag:        "17-alpine",
		Env: []string{
			"POSTGRES_USER=test",
			"POSTGRES_PASSWORD=test",
			"POSTGRES_DB=test",
		},
	}, func(hc *docker.HostConfig) {
		hc.AutoRemove = true
		hc.RestartPolicy = docker.RestartPolicy{Name: "no"}
	})
	require.NoError(t, err)

	dsn := fmt.Sprintf(
		"host=localhost port=%s user=test password=test dbname=test sslmode=disable",
		res.GetPort("5432/tcp"),
	)
	pool.MaxWait = 60 * time.Second

	var db *sql.DB
	require.NoError(t, pool.Retry(func() error {
		var openErr error
		db, openErr = sql.Open("pgx", dsn)
		if openErr != nil {
			return openErr
		}
		return db.Ping()
	}))

	return db, func() {
		_ = db.Close()
		_ = pool.Purge(res)
	}
}
