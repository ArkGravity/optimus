//go:build dbtest

package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/migrations"
)

var tagsObservedTargets = []string{
	"aws_instances", "aws_vpcs", "aws_subnets", "aws_security_groups", "aws_databases",
	"aliyun_instances", "aliyun_vpcs", "aliyun_vswitches", "aliyun_security_groups", "aliyun_databases",
	"gcp_instances", "gcp_databases",
}

var tagsObservedNotApplicable = []string{"gcp_networks", "gcp_subnets", "gcp_firewalls"}

// rowWithoutTagsObserved returns row JSON with only the tags_observed_at key
// removed, asserting that the key exists and is null.
func rowWithoutTagsObserved(t *testing.T, row string) string {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(row), &decoded))
	value, present := decoded["tags_observed_at"]
	require.True(t, present)
	require.Nil(t, value)
	delete(decoded, "tags_observed_at")
	out, err := json.Marshal(decoded)
	require.NoError(t, err)
	return string(out)
}

// normalizeRowJSON re-encodes row JSON so key order does not matter.
func normalizeRowJSON(t *testing.T, row string) string {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(row), &decoded))
	out, err := json.Marshal(decoded)
	require.NoError(t, err)
	return string(out)
}

func TestMigrateTagsObservedAtUpDown(t *testing.T) {
	database, accountID, _ := nativeAssetDatabase(t)
	goose.SetBaseFS(migrations.FS)
	require.NoError(t, goose.UpTo(database, ".", 25))

	idColumns := map[string]string{
		"aws_instances": "instance_id", "aws_vpcs": "vpc_id", "aws_subnets": "subnet_id", "aws_databases": "db_instance_id", "aws_security_groups": "group_id",
	}
	for _, table := range nativeAssetTables {
		idColumns[table.name] = table.id
	}
	all := append(append([]string{}, tagsObservedTargets...), tagsObservedNotApplicable...)
	snapshots := map[string]map[string]string{}
	for _, table := range all {
		snapshots[table] = map[string]string{}
		for i, state := range []string{"live", "deleted"} {
			id := 8001 + i
			extraColumn, extraValue := "", ""
			if table == "aws_subnets" {
				extraColumn, extraValue = ",vpc_id", ",'vpc-x'"
			}
			deleted := "NULL"
			if state == "deleted" {
				deleted = "now()"
			}
			_, err := database.Exec(fmt.Sprintf(`INSERT INTO %s(id,cloud_account_id,region,%s,last_seen_at,deleted_at%s) VALUES (%d,$1,'region-a',$2,now(),%s%s)`,
				table, idColumns[table], extraColumn, id, deleted, extraValue), accountID, "tags-"+state)
			if err != nil && table[:4] == "gcp_" {
				// GCP tables without a region column or with different keys use their own shape.
				_, err = database.Exec(fmt.Sprintf(`INSERT INTO %s(id,cloud_account_id,%s,last_seen_at,deleted_at%s) VALUES (%d,$1,$2,now(),%s%s)`,
					table, idColumns[table], extraColumn, id, deleted, extraValue), accountID, "tags-"+state)
			}
			require.NoError(t, err, table)
			var row string
			require.NoError(t, database.QueryRow(fmt.Sprintf(`SELECT row_to_json(r)::text FROM %s r WHERE id=%d`, table, id)).Scan(&row))
			snapshots[table][state] = row
		}
	}

	require.NoError(t, goose.UpTo(database, ".", 26))
	for _, table := range tagsObservedTargets {
		var kind, nullable string
		var def *string
		require.NoError(t, database.QueryRow(`SELECT data_type,is_nullable,column_default FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name='tags_observed_at'`, table).Scan(&kind, &nullable, &def), table)
		require.Equal(t, "timestamp with time zone", kind, table)
		require.Equal(t, "YES", nullable, table)
		require.Nil(t, def, table)
		var nonNull int
		require.NoError(t, database.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %s WHERE tags_observed_at IS NOT NULL`, table)).Scan(&nonNull))
		require.Zero(t, nonNull, table)
		var indexes int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND tablename=$1 AND indexdef LIKE '%tags_observed_at%'`, table).Scan(&indexes))
		require.Zero(t, indexes, table)
	}
	for _, table := range tagsObservedNotApplicable {
		var n int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name='tags_observed_at'`, table).Scan(&n))
		require.Zero(t, n, table)
	}

	require.NoError(t, goose.DownTo(database, ".", 25))
	for _, table := range all {
		var n int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name='tags_observed_at'`, table).Scan(&n))
		require.Zero(t, n, table)
		for i, state := range []string{"live", "deleted"} {
			var row string
			require.NoError(t, database.QueryRow(fmt.Sprintf(`SELECT row_to_json(r)::text FROM %s r WHERE id=%d`, table, 8001+i)).Scan(&row))
			require.Equal(t, snapshots[table][state], row, table+"/"+state)
		}
	}
}
