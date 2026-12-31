//go:build dbtest

package main

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

const edgeDownMessage = "populated edge schema: restore from backup"

// edgeSnapshotTables are the tables whose rows 00030 Down must leave intact.
// assets_sync_runs is rendered by runSnapshot, assets_sync_plans only while
// it exists.
var edgeSnapshotTables = []string{"assets_sync_units", "assets_changes", "assets_sync_plans"}

// edgeDatabaseAt29 returns a database at head 29 with one legacy-family round
// (closed head planning only a network element, its child and unit row).
func edgeDatabaseAt29(t *testing.T) (*sql.DB, int64, int64, int64) {
	t.Helper()
	database, accountID := syncRoundsDatabaseAtHead(t)
	head, child := seedRoundAt27(t, database, accountID)
	require.NoError(t, goose.UpTo(database, ".", 29))
	return database, accountID, head, child
}

func plansTableExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var exists bool
	require.NoError(t, db.QueryRow(`SELECT to_regclass('assets_sync_plans') IS NOT NULL`).Scan(&exists))
	return exists
}

// runSnapshot renders every assets_sync_runs row without its plan storage
// columns, plus its effective plan under the key "effective_plan". It is
// comparable across heads 29 and 30: the inline and plan-ID layouts of one
// plan render identically.
func runSnapshot(t *testing.T, db *sql.DB) map[int64]string {
	t.Helper()
	row := `(to_jsonb(r) - 'planned_units') || jsonb_build_object('effective_plan', r.planned_units)`
	if plansTableExists(t, db) {
		row = `(to_jsonb(r) - 'planned_units' - 'plan_id') || jsonb_build_object('effective_plan',
			COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = r.plan_id), r.planned_units))`
	}
	rows, err := db.Query(fmt.Sprintf(`SELECT r.id, (%s)::text FROM assets_sync_runs r`, row))
	require.NoError(t, err)
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var text string
		require.NoError(t, rows.Scan(&id, &text))
		out[id] = text
	}
	require.NoError(t, rows.Err())
	return out
}

// edgeSnapshots renders every row of the snapshot tables, in a stable order.
func edgeSnapshots(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{"assets_sync_runs": fmt.Sprint(runSnapshot(t, db))}
	for _, table := range edgeSnapshotTables {
		if table == "assets_sync_plans" && !plansTableExists(t, db) {
			continue
		}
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
	delete(want, "assets_sync_plans") // dropped by Down; effective plans are in the runs snapshot

	require.NoError(t, goose.DownTo(database, ".", 29))
	requireVersion(t, database, 29)
	_, err := insertChild(database, accountID, head, "network_edge", "success")
	requirePostgresCode(t, err, "23514")
	requirePostgresCode(t, insertChange(database, accountID, child, head, map[string]string{"family": "'eip'"}), "23514")
	require.Equal(t, want, edgeSnapshots(t, database))

	require.NoError(t, goose.UpTo(database, ".", 30))
	requireVersion(t, database, 30)
}

// Plans of TestMigration00030PlanBackfill. P2 is the Review Focus 1 plan;
// P3 aliases under a naive encoding and holds a multi-byte element.
var (
	backfillP1 = []string{"instance/region/region-a/region-a", "network/region/region-a/region-a"}
	backfillP2 = []string{"database/region/region-a/region-a", "instance/region/region-a/region-a", "network/region/region-a/region-a",
		"security_group/region/region-a/region-a", "subnet/region/region-a/region-a"}
	backfillP3 = []string{"1:a/x/y/z", "a/é/y/z"}
)

// openHeadsPredicate is the spec's open-head index predicate after 00030.
const openHeadsPredicate = `resource_type = 'planning' AND (planned_units IS NOT NULL OR plan_id IS NOT NULL) AND closed_at IS NULL`

func sqlTextArray(units []string) string {
	quoted := make([]string, len(units))
	for i, u := range units {
		quoted[i] = "'" + strings.ReplaceAll(u, "'", "''") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}

func insertPlannedHead(t *testing.T, db *sql.DB, accountID int64, units []string, open bool) int64 {
	t.Helper()
	extra := map[string]string{"planned_units": sqlTextArray(units), "round_version": "1", "expires_at": "now()+interval '1 hour'"}
	if !open {
		extra["closed_at"] = "now()"
		extra["close_reason"] = "'completed'"
	}
	head, err := insertSyncRun(db, accountID, "planning", "global", "global", "success", extra)
	require.NoError(t, err)
	return head
}

// backfillWorld is the head-29 population of TestMigration00030PlanBackfill.
type backfillWorld struct {
	db         *sql.DB
	a, b       int64
	planned    map[int64][]string // head -> inline plan at head 29
	failedHead int64
}

func backfillDatabaseAt29(t *testing.T) backfillWorld {
	t.Helper()
	database, a, b := nativeAssetDatabase(t)
	require.NoError(t, goose.UpTo(database, ".", 29))
	var encoding string
	require.NoError(t, database.QueryRow(`SHOW server_encoding`).Scan(&encoding))
	require.Equal(t, "UTF8", encoding)
	w := backfillWorld{db: database, a: a, b: b, planned: map[int64][]string{}}
	w.planned[insertPlannedHead(t, database, a, backfillP1, false)] = backfillP1
	w.planned[insertPlannedHead(t, database, b, backfillP1, false)] = backfillP1
	open := insertPlannedHead(t, database, a, backfillP2, true)
	w.planned[open] = backfillP2
	for rt, status := range map[string]string{"instance": "success", "network": "success", "database": "running"} {
		_, err := insertChild(database, a, open, rt, status)
		require.NoError(t, err)
	}
	w.planned[insertPlannedHead(t, database, b, backfillP3, false)] = backfillP3
	var err error
	w.failedHead, err = insertSyncRun(database, a, "planning", "global", "global", "failed",
		map[string]string{"round_version": "1", "finished_at": "now()", "closed_at": "now()", "close_reason": "'planning_failed'"})
	require.NoError(t, err)
	// Legacy rows: a pre-round unit run and a pre-round planning-free run.
	_, err = insertSyncRun(database, a, "instance", "region", "region-a", "success", nil)
	require.NoError(t, err)
	_, err = insertSyncRun(database, b, "network", "region", "region-a", "failed", nil)
	require.NoError(t, err)
	return w
}

// roundCounts are the head, child, planned, open and distinct-plan counts,
// computed through the effective plan at either head.
func roundCounts(t *testing.T, db *sql.DB) [5]int {
	t.Helper()
	plan, has := "h.planned_units", "h.planned_units IS NOT NULL"
	if plansTableExists(t, db) {
		plan = "COALESCE((SELECT p.units FROM assets_sync_plans p WHERE p.id = h.plan_id), h.planned_units)"
		has = "(h.planned_units IS NOT NULL OR h.plan_id IS NOT NULL)"
	}
	var c [5]int
	require.NoError(t, db.QueryRow(fmt.Sprintf(`SELECT
		count(*) FILTER (WHERE h.resource_type = 'planning'),
		count(*) FILTER (WHERE h.parent_run_id IS NOT NULL),
		count(*) FILTER (WHERE %[2]s),
		count(*) FILTER (WHERE %[2]s AND h.closed_at IS NULL),
		count(DISTINCT %[1]s)
		FROM assets_sync_runs h`, plan, has)).Scan(&c[0], &c[1], &c[2], &c[3], &c[4]))
	return c
}

// schemaDefinition returns the deparsed definition of an index or a
// constraint of assets_sync_runs / assets_changes, or "" when absent.
func schemaDefinition(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var def string
	require.NoError(t, db.QueryRow(`SELECT coalesce(
		(SELECT pg_get_indexdef(to_regclass($1))),
		(SELECT pg_get_constraintdef(c.oid) FROM pg_constraint c WHERE c.conname = $1
		   AND c.conrelid IN ('assets_sync_runs'::regclass, 'assets_changes'::regclass)), '')`, name).Scan(&def))
	return def
}

// planSchemaNames are the definitions 00030 replaces or must leave intact.
var planSchemaNames = []string{"ck_assets_sync_run_planned", "idx_assets_sync_runs_open_heads",
	"idx_assets_sync_runs_live_heads", "ck_assets_sync_run_resource_type", "ck_assets_changes_family"}

func planSchemaDefinitions(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range planSchemaNames {
		out[name] = schemaDefinition(t, db, name)
		require.NotEmpty(t, out[name], name)
	}
	return out
}

func planIDColumnExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_name='assets_sync_runs' AND column_name='plan_id'`).Scan(&n))
	return n == 1
}

type storedPlan struct {
	id    int64
	hash  []byte
	units []string
}

func storedPlans(t *testing.T, db *sql.DB) []storedPlan {
	t.Helper()
	rows, err := db.Query(`SELECT id, plan_hash, units FROM assets_sync_plans ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []storedPlan
	for rows.Next() {
		var p storedPlan
		var units pq.StringArray
		require.NoError(t, rows.Scan(&p.id, &p.hash, &units))
		p.units = units
		out = append(out, p)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestMigration00030PlanBackfill(t *testing.T) {
	w := backfillDatabaseAt29(t)
	db := w.db
	counts := roundCounts(t, db)
	require.Equal(t, [5]int{5, 3, 4, 1, 3}, counts)
	runs29 := runSnapshot(t, db)

	require.NoError(t, goose.UpTo(db, ".", 30))
	requireVersion(t, db, 30)

	plans := storedPlans(t, db)
	require.Len(t, plans, 3)
	var units [][]string
	for _, p := range plans {
		units = append(units, p.units)
		require.Equal(t, runs.PlanHash(p.units), p.hash, "ruling 4 parity for %q", p.units)
	}
	require.ElementsMatch(t, [][]string{backfillP1, backfillP2, backfillP3}, units)

	for head, want := range w.planned {
		var inline sql.NullString
		var planUnits pq.StringArray
		require.NoError(t, db.QueryRow(`SELECT r.planned_units::text, p.units FROM assets_sync_runs r JOIN assets_sync_plans p ON p.id = r.plan_id WHERE r.id = $1`, head).Scan(&inline, &planUnits))
		require.False(t, inline.Valid, "head %d keeps an inline plan", head)
		require.Equal(t, want, []string(planUnits))
	}
	var failedNulls int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE id = $1 AND planned_units IS NULL AND plan_id IS NULL`, w.failedHead).Scan(&failedNulls))
	require.Equal(t, 1, failedNulls)
	var nonHeadPlans int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM assets_sync_runs WHERE resource_type <> 'planning' AND (planned_units IS NOT NULL OR plan_id IS NOT NULL)`).Scan(&nonHeadPlans))
	require.Zero(t, nonHeadPlans)

	require.Equal(t, counts, roundCounts(t, db))
	require.Equal(t, runs29, runSnapshot(t, db))

	// The spec's predicate, deparsed by the server from the spec text on a
	// rolled-back reference index, is the index's predicate.
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`CREATE INDEX spec_open_heads_ref ON assets_sync_runs(id) WHERE ` + openHeadsPredicate)
	require.NoError(t, err)
	var ref string
	require.NoError(t, tx.QueryRow(`SELECT pg_get_indexdef('spec_open_heads_ref'::regclass)`).Scan(&ref))
	require.NoError(t, tx.Rollback())
	require.Equal(t, strings.Replace(ref, "spec_open_heads_ref", "idx_assets_sync_runs_open_heads", 1),
		schemaDefinition(t, db, "idx_assets_sync_runs_open_heads"))
	_, keys, _, pred := indexShape(t, db, "idx_assets_sync_runs_plan")
	require.Equal(t, []string{"plan_id"}, keys)
	require.Equal(t, "(plan_id IS NOT NULL)", pred)
	// The live-heads index keeps its 00027 keys and predicate and covers
	// the columns the derived state reads (indkey lists the INCLUDE columns
	// after the keys; indoption covers keys only).
	unique, keys, desc, livePred := indexShape(t, db, "idx_assets_sync_runs_live_heads")
	require.False(t, unique)
	require.Equal(t, []string{"cloud_account_id", "id", "status", "error_code", "round_version", "started_at", "expires_at", "closed_at"}, keys)
	require.Equal(t, []bool{false, true}, desc)
	tx, err = db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`CREATE INDEX spec_live_heads_ref ON assets_sync_runs(id) WHERE resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL`)
	require.NoError(t, err)
	_, _, _, wantPred := indexShape(t, tx, "spec_live_heads_ref")
	require.NoError(t, tx.Rollback())
	require.Equal(t, wantPred, livePred)
}

func TestMigration00030Atomic(t *testing.T) {
	w := backfillDatabaseAt29(t)
	db := w.db
	defs29 := planSchemaDefinitions(t, db)
	_, err := db.Exec(`CREATE INDEX idx_assets_sync_runs_plan ON cloud_accounts(id)`)
	require.NoError(t, err)
	want := edgeSnapshots(t, db)

	err = goose.UpTo(db, ".", 30)
	require.ErrorContains(t, err, `relation "idx_assets_sync_runs_plan" already exists`)
	requireVersion(t, db, 29)
	require.Equal(t, want, edgeSnapshots(t, db))
	require.Equal(t, defs29, planSchemaDefinitions(t, db))
	require.False(t, plansTableExists(t, db))
	require.False(t, planIDColumnExists(t, db))
	// The value CHECKs are still the pre-00030 ones.
	_, err = insertChild(db, w.a, w.failedHead, "network_edge", "running")
	requirePostgresCode(t, err, "23514")

	_, err = db.Exec(`DROP INDEX idx_assets_sync_runs_plan`)
	require.NoError(t, err)
	require.NoError(t, goose.UpTo(db, ".", 30))
	requireVersion(t, db, 30)
	require.Len(t, storedPlans(t, db), 3)
}

func insertPlan(db *sql.DB, units []string) (int64, error) {
	var id int64
	err := db.QueryRow(`INSERT INTO assets_sync_plans(plan_hash, units) VALUES ($1, $2) RETURNING id`, runs.PlanHash(units), pq.StringArray(units)).Scan(&id)
	return id, err
}

func insertPlanIDHead(db *sql.DB, accountID, planID int64, open bool) (int64, error) {
	extra := map[string]string{"plan_id": fmt.Sprint(planID), "round_version": "1", "expires_at": "now()+interval '1 hour'"}
	if !open {
		extra["closed_at"] = "now()"
		extra["close_reason"] = "'completed'"
	}
	return insertSyncRun(db, accountID, "planning", "global", "global", "success", extra)
}

func TestMigration00030PlanConstraints(t *testing.T) {
	database, accountID, head, _ := edgeDatabaseAt29(t)
	require.NoError(t, goose.UpTo(database, ".", 30))
	planID, err := insertPlan(database, backfillP1)
	require.NoError(t, err)

	_, err = insertSyncRun(database, accountID, "planning", "global", "global", "success",
		map[string]string{"plan_id": fmt.Sprint(planID), "planned_units": sqlTextArray(backfillP1), "round_version": "1"})
	requirePostgresCode(t, err, "23514")
	_, err = insertSyncRun(database, accountID, "network", "region", "region-a", "running",
		map[string]string{"plan_id": fmt.Sprint(planID), "parent_run_id": fmt.Sprint(head), "attempt": "nextval('assets_sync_attempt_seq')", "round_version": "1", "expires_at": "now()+interval '1 hour'"})
	requirePostgresCode(t, err, "23514")
	_, err = insertSyncRun(database, accountID, "planning", "global", "global", "success",
		map[string]string{"planned_units": "'{}'::text[]", "round_version": "1"})
	requirePostgresCode(t, err, "23514")
	_, err = database.Exec(`INSERT INTO assets_sync_plans(plan_hash, units) VALUES ($1, '{}')`, runs.PlanHash([]string{"x"}))
	requirePostgresCode(t, err, "23514")
	_, err = insertPlan(database, backfillP1)
	requirePostgresCode(t, err, "23505")

	_, err = insertPlanIDHead(database, accountID, planID, false)
	require.NoError(t, err)
	_, err = database.Exec(`DELETE FROM assets_sync_plans WHERE id = $1`, planID)
	requirePostgresCode(t, err, "23503")
	// The inline regression shape is still accepted.
	insertPlannedHead(t, database, accountID, backfillP2, true)
}

func TestMigration00030PlanDown(t *testing.T) {
	w := backfillDatabaseAt29(t)
	db := w.db
	defs29 := planSchemaDefinitions(t, db)
	require.NoError(t, goose.UpTo(db, ".", 30))
	// Heads written at head 30: a plan-ID head on a new plan, one on a
	// backfilled plan, an inline head and an unreferenced plan.
	fresh := []string{"firewall/region/region-a/region-a"}
	freshID, err := insertPlan(db, fresh)
	require.NoError(t, err)
	_, err = insertPlanIDHead(db, w.a, freshID, false)
	require.NoError(t, err)
	_, err = insertPlanIDHead(db, w.b, storedPlans(t, db)[0].id, true)
	require.NoError(t, err)
	inline := insertPlannedHead(t, db, w.b, []string{"subnet/region/region-a/region-a"}, false)
	_, err = insertPlan(db, []string{"unreferenced/region/region-a/region-a"})
	require.NoError(t, err)
	runs30 := runSnapshot(t, db)
	counts := roundCounts(t, db)

	require.NoError(t, goose.DownTo(db, ".", 29))
	requireVersion(t, db, 29)
	require.Equal(t, runs30, runSnapshot(t, db))
	require.Equal(t, counts, roundCounts(t, db))
	var inlineUnits pq.StringArray
	require.NoError(t, db.QueryRow(`SELECT planned_units FROM assets_sync_runs WHERE id = $1`, inline).Scan(&inlineUnits))
	require.Equal(t, []string{"subnet/region/region-a/region-a"}, []string(inlineUnits))
	require.False(t, plansTableExists(t, db))
	require.False(t, planIDColumnExists(t, db))
	require.False(t, regclassExists(t, db, "idx_assets_sync_runs_plan"))
	var foreignKeys int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid = 'assets_sync_runs'::regclass AND contype = 'f' AND conname LIKE '%plan%'`).Scan(&foreignKeys))
	require.Zero(t, foreignKeys)
	require.Equal(t, defs29, planSchemaDefinitions(t, db))

	require.NoError(t, goose.UpTo(db, ".", 30))
	var units [][]string
	for _, p := range storedPlans(t, db) {
		units = append(units, p.units)
		require.Equal(t, runs.PlanHash(p.units), p.hash)
	}
	require.ElementsMatch(t, [][]string{backfillP1, backfillP2, backfillP3, fresh, {"subnet/region/region-a/region-a"}}, units)
	require.Equal(t, runs30, runSnapshot(t, db))
	require.Equal(t, counts, roundCounts(t, db))

	t.Run("plan-ID head with a route element is refused", func(t *testing.T) {
		database, accountID, _, _ := edgeDatabaseAt29(t)
		require.NoError(t, goose.UpTo(database, ".", 30))
		planID, err := insertPlan(database, []string{"route/global/global/"})
		require.NoError(t, err)
		_, err = insertPlanIDHead(database, accountID, planID, false)
		require.NoError(t, err)
		want := edgeSnapshots(t, database)
		require.Contains(t, want, "assets_sync_plans")

		err = goose.DownTo(database, ".", 29)
		require.ErrorContains(t, err, edgeDownMessage)
		requireVersion(t, database, 30)
		require.Equal(t, want, edgeSnapshots(t, database))
	})
}
