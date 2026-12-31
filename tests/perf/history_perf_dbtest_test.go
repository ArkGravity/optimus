//go:build dbtest

package perf

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// History model (spec §Performance budgets, PR 1): 20 AWS accounts × 5
// regions; histLive (50,000) live rows in each of the five AWS family tables;
// 180 days × 6,250 change rows per day (the 1B churn model) plus 1,000
// cascade exits on one account. seedHistoryN takes the live count as a
// parameter (PR 2 also seeds 5,000); the change model does not depend on it.
const (
	histAccounts   = 20
	histLive       = 50_000
	histDays       = 180
	histPerDay     = 6_250
	histChurn      = histDays * histPerDay // 1,125,000
	histExits      = 1_000
	histDeleted    = histDays * 500 // missing_sweep tombstones per family
	histStepMicros = 86_400_000_000 / histPerDay
	histTimelineID = 1     // the 500-change instance (A1, R1, env=prod, live)
	histEmptyVPCID = 1     // a live VPC without change rows
	histRecentDay  = 149   // first churn day (from the oldest) inside the last 31 days
	histMinRecent  = 1_100 // conditional updated rows required in the 31-day window

	budgetFirstPage = 300 * time.Millisecond
	budgetDeepPage  = 500 * time.Millisecond
	budgetTimeline  = 50 * time.Millisecond
	budgetFacts     = 20 * time.Millisecond
)

var histTables = []string{"aws_instances", "aws_vpcs", "aws_subnets", "aws_security_groups", "aws_databases"}

// historyModel is the seeded history model.
type historyModel struct {
	gdb      *gorm.DB
	live     int      // live rows per AWS family table
	accounts []uint64 // A1 … A20
	t0       time.Time
	unit     struct {
		baselineAt, gapEndedAt time.Time
		runID                  uint64
	}
}

// seedHistory writes the PR 1 model: seedHistoryN with 50,000 live rows.
func seedHistory(t *testing.T, gdb *gorm.DB) *historyModel {
	return seedHistoryN(t, gdb, histLive)
}

// seedHistoryN writes the model with live rows per family table (a multiple
// of 100). Asset rows: ids 1..live live in every family table and
// live+1..live+90,000 soft-deleted (the missing_sweep exits);
// row g belongs to account (g-1) % 20 and region ((g-1) / 20) % 5, so
// A1/R1 holds the ids g ≡ 1 (mod 100), all tagged env=prod. Change rows
// are written oldest first (ids follow time), 13.824 s apart, every
// observed_at carrying a sub-millisecond part (…456 µs). Each 25-row group
// holds 4 status and 1 address `updated` rows on live instances, and per
// family 2 `first_seen` and 2 `missing_sweep` rows: per day 1,000 + 250
// updated, 2,500 first_seen and 2,500 missing_sweep. Updated rows with
// K % 450 = 7 (K the global updated index) go to the timeline instance
// (exactly 500); inside the last 31 days one in 30 per day goes to another
// A1/R1 instance (concentration without changing the per-day totals); no
// other row touches the timeline instance or VPC 1. The 1,000 scope_removed
// exits are instances of A2 in R5, soft-deleted 10 days ago. Every bound
// derives from live: updated rows reference live ids 2..live only (the
// general modulus live − 1, the concentrated A1/R1 ids 101 … live − 99 with
// modulus live/100 − 1), missing_sweep rows the deleted ids, and the cascade
// exits follow the deleted ids. The first_seen modulus stays PR 1's rule,
// live + histDeleted − 1 (139,999 at 50k), so some first sightings point at
// now-deleted assets. At 50,000 the model is exactly PR 1's.
func seedHistoryN(t *testing.T, gdb *gorm.DB, live int) *historyModel {
	require.Zero(t, live%100, "live is a multiple of 100")
	require.GreaterOrEqual(t, live, 200, "the A1/R1 concentration needs at least two A1/R1 ids")
	m := &historyModel{gdb: gdb, live: live, t0: time.Now().UTC().Truncate(time.Second).Add(-2 * time.Minute)}
	key := dbtest.SeedCloudKey(t, gdb, "perf-history-key")
	for i := 0; i < histAccounts; i++ {
		m.accounts = append(m.accounts, dbtest.SeedCloudAccount(t, gdb, key.ID, fmt.Sprintf("perf-history-%02d", i+1), regions...).ID)
	}
	accts := "{" + joinIDs(m.accounts) + "}"
	regs := pgArray(regions)
	const owner = `(?::bigint[])[(g - 1) % 20 + 1], (?::text[])[((g - 1) / 20) % 5 + 1]`
	const deleted = `CASE WHEN g > ? THEN ?::timestamptz - interval '1 day' END`
	const stamps = `?::timestamptz - interval '1 hour', ?::timestamptz - interval '1 hour', ?::timestamptz - interval '200 days', ?::timestamptz - interval '1 hour'`
	tables := map[string]string{
		"aws_instances": `INSERT INTO aws_instances (id, cloud_account_id, region, instance_id, name, instance_type, state, private_ip, vpc_id, subnet_id,
  availability_zone, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ` + owner + `, 'i-' || lpad(to_hex(g), 12, '0'), 'web-' || g, 't3.micro', 'running',
  ('10.' || (g / 65536) % 256 || '.' || (g / 256) % 256 || '.' || g % 256)::inet,
  'vpc-' || lpad(to_hex(g % 50), 8, '0'), 'subnet-' || lpad(to_hex(g % 200), 8, '0'), (?::text[])[((g - 1) / 20) % 5 + 1] || 'a',
  jsonb_build_object('env', CASE WHEN (g - 1) % 100 = 0 OR g % 3 = 0 THEN 'prod' ELSE 'dev' END, 'app', 'app-' || g % 100),
  ` + stamps + `, ` + deleted + ` FROM generate_series(1, ?::int) g`,
		"aws_vpcs": `INSERT INTO aws_vpcs (id, cloud_account_id, region, vpc_id, name, cidr_block, is_default, state, tags, tags_observed_at,
  last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ` + owner + `, 'vpc-' || lpad(to_hex(g), 12, '0'), 'vpc-' || g, ('10.' || g % 256 || '.0.0/16')::cidr, false, 'available',
  jsonb_build_object('app', 'app-' || g % 100), ` + stamps + `, ` + deleted + ` FROM generate_series(1, ?::int) g`,
		"aws_subnets": `INSERT INTO aws_subnets (id, cloud_account_id, region, subnet_id, vpc_id, cidr_block, availability_zone, name, tags,
  tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ` + owner + `, 'subnet-' || lpad(to_hex(g), 12, '0'), 'vpc-' || lpad(to_hex(g), 12, '0'),
  ('10.' || g % 256 || '.' || (g / 256) % 256 || '.0/24')::cidr, (?::text[])[((g - 1) / 20) % 5 + 1] || 'a', 'subnet-' || g,
  jsonb_build_object('app', 'app-' || g % 100), ` + stamps + `, ` + deleted + ` FROM generate_series(1, ?::int) g`,
		"aws_security_groups": `INSERT INTO aws_security_groups (id, cloud_account_id, region, group_id, group_name, name, vpc_id, tags,
  tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ` + owner + `, 'sg-' || lpad(to_hex(g), 12, '0'), 'sg-' || g, 'sg-' || g, 'vpc-' || lpad(to_hex(g % 50), 12, '0'),
  jsonb_build_object('app', 'app-' || g % 100), ` + stamps + `, ` + deleted + ` FROM generate_series(1, ?::int) g`,
		"aws_databases": `INSERT INTO aws_databases (id, cloud_account_id, region, db_instance_id, engine, engine_version, instance_class, status,
  publicly_accessible, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ` + owner + `, 'db-' || lpad(to_hex(g), 12, '0'), 'postgres', '16.3', 'db.t3.micro', 'available', false,
  jsonb_build_object('app', 'app-' || g % 100), ` + stamps + `, ` + deleted + ` FROM generate_series(1, ?::int) g`,
	}
	for _, table := range histTables {
		args := []any{accts, regs}
		if table == "aws_instances" || table == "aws_subnets" {
			args = append(args, regs)
		}
		args = append(args, m.t0, m.t0, m.t0, m.t0, live, m.t0, live+histDeleted)
		require.NoError(t, gdb.Exec(tables[table], args...).Error, table)
	}
	// The cascade exits: 1,000 instances of A2 in R5, removed 10 days ago.
	exitAt := m.t0.Add(-10*24*time.Hour + 456*time.Microsecond)
	require.NoError(t, gdb.Exec(`INSERT INTO aws_instances (id, cloud_account_id, region, instance_id, name, instance_type, state, private_ip,
  availability_zone, tags, tags_observed_at, last_seen_at, created_at, updated_at, deleted_at)
SELECT g, ?, ?, 'i-' || lpad(to_hex(g), 12, '0'), 'web-' || g, 't3.micro', 'running', ('10.200.' || (g / 256) % 256 || '.' || g % 256)::inet,
  ? || 'a', jsonb_build_object('env', 'dev'), ?::timestamptz - interval '11 days', ?::timestamptz - interval '11 days',
  ?::timestamptz - interval '200 days', ?::timestamptz, ?::timestamptz
FROM generate_series(?::int, ?::int) g`, m.accounts[1], regions[4], regions[4], m.t0, m.t0, m.t0, exitAt, exitAt,
		live+histDeleted+1, live+histDeleted+histExits).Error)

	require.NoError(t, gdb.Exec(`
WITH b AS (
  SELECT r, r / 6250 AS d, (r % 6250) / 25 AS g, r % 25 AS s FROM generate_series(0, ?::int - 1) r
), k AS (
  SELECT b.*,
    CASE WHEN s < 5 THEN 'instance' ELSE (ARRAY['instance','vpc','subnet','firewall','database'])[(s - 5) / 4 + 1] END AS family,
    CASE WHEN s < 5 THEN 'updated' WHEN (s - 5) % 4 < 2 THEN 'first_seen' ELSE 'missing_sweep' END AS kind,
    g * 5 + s AS u, d * 1250 + g * 5 + s AS uk, d * 500 + g * 2 + (s - 5) % 2 AS n
  FROM b
), a AS (
  SELECT k.*, (CASE
    WHEN kind = 'updated' AND uk % 450 = 7 THEN ?
    WHEN kind = 'updated' AND d >= ? AND u % 30 = 0 THEN 101 + 100 * ((uk / 30) % ?::int)
    WHEN kind = 'updated' THEN 2 + uk % ?::int
    WHEN kind = 'first_seen' THEN 2 + n % ?::int
    ELSE ? + 1 + n END)::bigint AS asset_id,
    ?::timestamptz - ((? - r)::bigint * ? - ((r % 997) * 1000 + 456)) * interval '1 microsecond' AS at
  FROM k
), p AS (
  SELECT a.*, CASE family
    WHEN 'instance' THEN jsonb_build_object('status', 'running', 'addresses', jsonb_build_array('10.0.' || asset_id % 256 || '.1'))
    WHEN 'database' THEN '{"engine_version":"16.3","publicly_accessible":false}'::jsonb END AS proj
  FROM a
)
INSERT INTO assets_changes (id, cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence, changed_fields,
  before, after, projection_version, previous_observed_at, observed_at, asset_deleted_at, recorded_at, source, scope_revision,
  run_id, round_id, trigger)
SELECT r + 1, (?::bigint[])[(asset_id - 1) % 20 + 1], 'aws', family, asset_id,
  CASE family WHEN 'instance' THEN 'i-' WHEN 'vpc' THEN 'vpc-' WHEN 'subnet' THEN 'subnet-' WHEN 'firewall' THEN 'sg-' ELSE 'db-' END
    || lpad(to_hex(asset_id), 12, '0'),
  (?::text[])[((asset_id - 1) / 20) % 5 + 1], kind, 'sweep',
  CASE WHEN kind <> 'updated' THEN '{}' WHEN s < 4 THEN '{status}' ELSE '{addresses}' END::text[],
  CASE WHEN kind = 'updated' AND s < 4 THEN '{"status":"running"}'::jsonb
       WHEN kind = 'updated' THEN jsonb_build_object('addresses', jsonb_build_array('10.0.' || asset_id % 256 || '.1'))
       WHEN kind = 'missing_sweep' THEN proj END,
  CASE WHEN kind = 'updated' AND s < 4 THEN '{"status":"stopped"}'::jsonb
       WHEN kind = 'updated' THEN jsonb_build_object('addresses', jsonb_build_array('10.0.' || asset_id % 256 || '.2'))
       WHEN kind = 'first_seen' THEN proj END,
  1, CASE WHEN kind = 'updated' THEN at - interval '1 day' END, at, CASE WHEN kind = 'missing_sweep' THEN at END, at,
  'sync', 1, 1000000 + d * 20 + (asset_id - 1) % 20, d + 1, 'cron'
FROM p ORDER BY r`, histChurn, histTimelineID, histRecentDay, live/100-1, live-1, live+histDeleted-1, live, m.t0, histChurn, histStepMicros,
		accts, regs).Error)
	require.NoError(t, gdb.Exec(`INSERT INTO assets_changes (id, cloud_account_id, provider, family, asset_row_id, native_id, region, kind, evidence,
  before, projection_version, observed_at, asset_deleted_at, recorded_at, source, scope_revision)
SELECT ? + g - ?, ?, 'aws', 'instance', g, 'i-' || lpad(to_hex(g), 12, '0'), ?, 'scope_removed', 'local_scope',
  jsonb_build_object('status', 'running', 'addresses', jsonb_build_array('10.200.0.1')), 1, ?, ?, ?, 'scope_change', 2
FROM generate_series(?::int, ?::int) g ORDER BY g`, histChurn+1, live+histDeleted+1, m.accounts[1], regions[4], exitAt, exitAt, exitAt,
		live+histDeleted+1, live+histDeleted+histExits).Error)

	// The timeline instance's unit, with exact recording facts.
	u, err := unitspec.UnitFor("aws", "aws_instances", regions[0], "")
	require.NoError(t, err)
	m.unit.baselineAt = m.t0.Add(-190*24*time.Hour + 123456*time.Microsecond)
	m.unit.gapEndedAt = m.t0.Add(-40*24*time.Hour + 654321*time.Microsecond)
	m.unit.runID = 424242
	require.NoError(t, gdb.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, zone,
  accepted_sweep_at, change_baseline_at, change_baseline_run_id, change_gap_ended_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.accounts[0], u.ResourceType, u.LocationType, u.Location, u.Region, u.Zone, m.t0.Add(-15*time.Minute),
		m.unit.baselineAt, m.unit.runID, m.unit.gapEndedAt).Error)

	for _, seq := range append(slices.Clone(histTables), "assets_changes") {
		require.NoError(t, gdb.Exec(fmt.Sprintf(`SELECT setval('%[1]s_id_seq', (SELECT max(id) FROM %[1]s))`, seq)).Error)
	}
	require.NoError(t, gdb.Exec("VACUUM ANALYZE").Error)
	// Flush the seed load so its checkpoint does not land inside timings.
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
	return m
}

func joinIDs(ids []uint64) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatUint(id, 10)
	}
	return strings.Join(s, ",")
}

// assertModel checks the seeded shape before any timing.
func (m *historyModel) assertModel(t *testing.T, rep *report) {
	for _, table := range histTables {
		var live int64
		require.NoError(t, m.gdb.Raw("SELECT count(*) FROM "+table+" WHERE deleted_at IS NULL").Scan(&live).Error)
		require.EqualValues(t, m.live, live, "%s live rows after tombstones", table)
	}
	kinds := changeKinds(t, m.gdb)
	require.Equal(t, map[string]int64{"updated": 225_000, "first_seen": 450_000, "missing_sweep": 450_000, "scope_removed": histExits}, kinds)
	var fields []struct {
		Fields string
		N      int64
	}
	require.NoError(t, m.gdb.Raw(`SELECT array_to_string(changed_fields, ',') AS fields, count(*) AS n FROM assets_changes
WHERE kind = 'updated' GROUP BY 1 ORDER BY 2 DESC`).Scan(&fields).Error)
	require.Len(t, fields, 2)
	require.Equal(t, []int64{180_000, 45_000}, []int64{fields[0].N, fields[1].N}, "1,000 status and 250 address updates per day")
	var perDay []int64
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes WHERE source = 'sync'
GROUP BY floor(extract(epoch FROM (?::timestamptz - observed_at)) / 86400) ORDER BY 1`, m.t0).Scan(&perDay).Error)
	require.Len(t, perDay, histDays)
	for _, n := range perDay {
		require.EqualValues(t, histPerDay, n, "6,250 churn rows per day")
	}
	var exitAccounts int64
	require.NoError(t, m.gdb.Raw(`SELECT count(DISTINCT cloud_account_id) FROM assets_changes WHERE kind = 'scope_removed'`).Scan(&exitAccounts).Error)
	require.EqualValues(t, 1, exitAccounts, "exits on one account")
	var timeline int64
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes WHERE provider = 'aws' AND family = 'instance' AND asset_row_id = ?`, histTimelineID).Scan(&timeline).Error)
	require.EqualValues(t, 500, timeline, "the timeline asset has 500 rows")
	var asset struct {
		CloudAccountID uint64
		Region         string
		Prod           bool
		Live           bool
	}
	require.NoError(t, m.gdb.Raw(`SELECT cloud_account_id, region, tags @> '{"env":"prod"}' AS prod, deleted_at IS NULL AS live
FROM aws_instances WHERE id = ?`, histTimelineID).Scan(&asset).Error)
	require.Equal(t, m.accounts[0], asset.CloudAccountID)
	require.Equal(t, regions[0], asset.Region)
	require.True(t, asset.Prod && asset.Live, "the timeline asset is a live A1/R1 env=prod instance")
	var emptyVPC int64
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes WHERE family = 'vpc' AND asset_row_id = ?`, histEmptyVPCID).Scan(&emptyVPC).Error)
	require.Zero(t, emptyVPC, "VPC 1 has no change rows")
	// Model integrity at every size: each change row joins a current asset
	// row (live or soft-deleted) of its own account, updated rows reference
	// live instances only, and the A1/R1 concentration holds in the last 31
	// days (timeline instance excluded).
	var orphans, deadUpdates, concentrated int64
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes c
LEFT JOIN aws_instances i ON c.family = 'instance' AND i.id = c.asset_row_id AND i.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_vpcs v ON c.family = 'vpc' AND v.id = c.asset_row_id AND v.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_subnets s ON c.family = 'subnet' AND s.id = c.asset_row_id AND s.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_security_groups f ON c.family = 'firewall' AND f.id = c.asset_row_id AND f.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_databases d ON c.family = 'database' AND d.id = c.asset_row_id AND d.cloud_account_id = c.cloud_account_id
WHERE COALESCE(i.id, v.id, s.id, f.id, d.id) IS NULL`).Scan(&orphans).Error)
	require.Zero(t, orphans, "every change row joins a current asset row")
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes c
JOIN aws_instances i ON i.id = c.asset_row_id AND i.cloud_account_id = c.cloud_account_id
WHERE c.kind = 'updated' AND c.family = 'instance' AND i.deleted_at IS NOT NULL`).Scan(&deadUpdates).Error)
	require.Zero(t, deadUpdates, "updated rows reference live instances only")
	require.NoError(t, m.gdb.Raw(`SELECT count(*) FROM assets_changes c
JOIN aws_instances i ON i.id = c.asset_row_id AND i.cloud_account_id = c.cloud_account_id
WHERE c.family = 'instance' AND c.kind = 'updated' AND c.asset_row_id <> ? AND c.observed_at >= ?::timestamptz - interval '31 days'
  AND i.cloud_account_id = ? AND i.region = ? AND i.tags @> '{"env":"prod"}' AND i.deleted_at IS NULL`,
		histTimelineID, m.t0, m.accounts[0], regions[0]).Scan(&concentrated).Error)
	require.GreaterOrEqual(t, concentrated, int64(histMinRecent), "A1/R1 concentration in the last 31 days")
	s := changeSizes(t, m.gdb)
	rep.printf("Model: %d accounts × %d regions; %d live rows per AWS family table (%d tombstones each, %d more instance exits); "+
		"%d change rows (updated %d, first_seen %d, missing_sweep %d, scope_removed %d); assets_changes heap %s, indexes %s.",
		histAccounts, len(regions), m.live, histDeleted, histExits, s.Rows, kinds["updated"], kinds["first_seen"], kinds["missing_sweep"],
		kinds["scope_removed"], mib(s.Heap), mib(s.Index))
}

// histScope is one PR 1 reader.
type histScope struct {
	name  string
	g     scope.Grants
	codes history.CallerCodes
	whole bool // reads every family of every account, deleted rows included
	sync  bool // passes the unit-facts test on A1
}

func (m *historyModel) scopes() []histScope {
	all := []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	both := history.CallerCodes{SyncRead: true, ResourceRead: true}
	allAccounts := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: all}}}
	return []histScope{
		{name: "System()", g: scope.System(), codes: both, whole: true, sync: true},
		{name: "all accounts, both codes", g: allAccounts, codes: both, whole: true, sync: true},
		{name: "all accounts, resource only", g: allAccounts, codes: history.CallerCodes{ResourceRead: true}, whole: true},
		{name: "A1 conditional (R1 + env=prod instance, network)", g: scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 2, AccountID: m.accounts[0], Families: []scope.Family{scope.FamilyInstance}, Regions: []string{regions[0]}, TagExact: map[string]string{"env": "prod"}},
			{PolicyID: 3, AccountID: m.accounts[0], Families: []scope.Family{scope.FamilyNetwork}},
		}}, codes: both},
	}
}

// oracle lists the readable change rows of the window in display order. It
// applies the read rule by hand in plain SQL, sharing nothing with the
// change-list read: live account; for a whole reader any current asset row,
// deleted or not; for the conditional reader an A1/R1 env=prod live
// instance, or a live A1 VPC or subnet.
func (m *historyModel) oracle(t *testing.T, sc histScope, since, until time.Time, kind string) []history.Cursor {
	rule := `COALESCE(i.id, v.id, s.id, f.id, d.id) IS NOT NULL`
	args := []any{since, until}
	if !sc.whole {
		rule = `((c.family = 'instance' AND i.cloud_account_id = ? AND i.region = ? AND i.tags @> '{"env":"prod"}' AND i.deleted_at IS NULL)
  OR (c.family = 'vpc' AND v.cloud_account_id = ? AND v.deleted_at IS NULL)
  OR (c.family = 'subnet' AND s.cloud_account_id = ? AND s.deleted_at IS NULL))`
		args = append(args, m.accounts[0], regions[0], m.accounts[0], m.accounts[0])
	}
	filter := ""
	if kind != "" {
		filter = " AND c.kind = ?"
		args = append(args, kind)
	}
	var out []history.Cursor
	require.NoError(t, m.gdb.Raw(`SELECT c.id, c.observed_at FROM assets_changes c
JOIN cloud_accounts a ON a.id = c.cloud_account_id AND a.deleted_at IS NULL
LEFT JOIN aws_instances i ON c.family = 'instance' AND i.id = c.asset_row_id AND i.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_vpcs v ON c.family = 'vpc' AND v.id = c.asset_row_id AND v.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_subnets s ON c.family = 'subnet' AND s.id = c.asset_row_id AND s.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_security_groups f ON c.family = 'firewall' AND f.id = c.asset_row_id AND f.cloud_account_id = c.cloud_account_id
LEFT JOIN aws_databases d ON c.family = 'database' AND d.id = c.asset_row_id AND d.cloud_account_id = c.cloud_account_id
WHERE c.provider = 'aws' AND c.observed_at >= ? AND c.observed_at <= ? AND `+rule+filter+`
ORDER BY c.observed_at DESC, c.id DESC`, args...).Scan(&out).Error)
	return out
}

func cursorIDs(cs []history.Cursor) []uint64 {
	out := make([]uint64, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out
}

// stmtCapture keeps the bound SQL and typed arguments of every statement
// GORM executes while enabled: after the raw (Exec), query (Find) and row
// (Raw…Scan) callbacks, copied before GORM resets the statement. The
// logger's rendered SQL is never used: it formats time.Time to
// milliseconds.
type stmtCapture struct {
	on    atomic.Bool
	mu    gosync.Mutex
	stmts []capturedStmt
}

type capturedStmt struct {
	sql  string
	vars []any
}

func installCapture(t *testing.T, gdb *gorm.DB) *stmtCapture {
	c := &stmtCapture{}
	keep := func(tx *gorm.DB) {
		if !c.on.Load() || tx.Statement == nil || tx.Statement.SQL.Len() == 0 {
			return
		}
		s := capturedStmt{sql: tx.Statement.SQL.String(), vars: append([]any(nil), tx.Statement.Vars...)}
		c.mu.Lock()
		c.stmts = append(c.stmts, s)
		c.mu.Unlock()
	}
	cb := gdb.Callback()
	require.NoError(t, cb.Raw().After("gorm:raw").Register("perf:capture_raw", keep))
	require.NoError(t, cb.Query().After("gorm:query").Register("perf:capture_query", keep))
	require.NoError(t, cb.Row().After("gorm:row").Register("perf:capture_row", keep))
	return c
}

// record runs fn with capture enabled and returns its data statements.
func (c *stmtCapture) record(fn func()) []capturedStmt {
	c.mu.Lock()
	c.stmts = nil
	c.mu.Unlock()
	c.on.Store(true)
	fn()
	c.on.Store(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []capturedStmt
	for _, s := range c.stmts {
		head := strings.ToUpper(strings.TrimSpace(s.sql))
		// As dataStatements: SELECT/WITH only, without the as_of clock read
		// (SET LOCAL, SAVEPOINT and RELEASE are not SELECTs).
		if (strings.HasPrefix(head, "SELECT") || strings.HasPrefix(head, "WITH")) && !strings.Contains(head, "SELECT CLOCK_TIMESTAMP()") {
			out = append(out, s)
		}
	}
	return out
}

// stmtRole names a captured history statement.
func stmtRole(sql string) string {
	switch {
	case strings.Contains(sql, "goose_db_version"):
		return "facts"
	case strings.Contains(sql, "assets_sync_units"):
		return "coverage"
	case strings.HasPrefix(sql, "SELECT EXISTS"):
		return "probe"
	case strings.HasPrefix(sql, "SELECT c.observed_at FROM assets_changes"):
		return "oldest"
	case strings.Contains(sql, "assets_changes"):
		return "page"
	}
	return "lookup"
}

func roles(stmts []capturedStmt) map[string]int {
	out := map[string]int{}
	for _, s := range stmts {
		out[stmtRole(s.sql)]++
	}
	return out
}

// replayIDs runs a captured page statement on tx with its typed arguments,
// straight on the transaction's connection, and returns its id column.
func replayIDs(t *testing.T, tx *gorm.DB, s capturedStmt) []uint64 {
	rows, err := tx.Statement.ConnPool.QueryContext(bg, s.sql, s.vars...)
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	idCol := slices.Index(cols, "id")
	require.GreaterOrEqual(t, idCol, 0, "page statement selects id")
	var ids []uint64
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		id, ok := vals[idCol].(int64)
		require.True(t, ok, "id is bigint, got %T", vals[idCol])
		ids = append(ids, uint64(id))
	}
	require.NoError(t, rows.Err())
	return ids
}

// histCase is one timed production call.
type histCase struct {
	row      string // budget row
	scope    string
	budget   time.Duration
	required []string // statement roles the call must run
	size     int
	newer    bool
	timeline bool
	call     func() []uint64
	want     []uint64
}

type histResult struct {
	row, scope string
	p50, p95   time.Duration
	budget     time.Duration
	verdict    string
	note       string
}

type historyBench struct {
	t       *testing.T
	m       *historyModel
	rep     *report
	capture *stmtCapture
	repo    *history.Repo
	results []histResult
	plans   int
}

// inspect replays a call's captured statements inside a fresh read
// transaction (REPEATABLE READ, read-only, JIT off, capture disabled): the
// page statement's IDs must equal the service result, then every data
// statement is explained on that transaction. It returns a plan note.
func (b *historyBench) inspect(title string, stmts []capturedStmt, required []string, ids []uint64, size int, newer, timeline bool) string {
	t := b.t
	got := roles(stmts)
	for _, r := range required {
		require.Positive(t, got[r], "%s: %s statement captured (have %v)", title, r, got)
	}
	if slices.Contains(required, "page") {
		require.Equal(t, 1, got["page"], "%s: one page statement", title)
	}
	var note []string
	require.NoError(t, b.repo.ReadTx(bg, func(tx *gorm.DB, _ time.Time) error {
		var iso, ro, jit string
		require.NoError(t, tx.Statement.ConnPool.QueryRowContext(bg,
			`SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), current_setting('jit')`).Scan(&iso, &ro, &jit))
		require.Equal(t, []string{"repeatable read", "on", "off"}, []string{iso, ro, jit}, "replay transaction settings")
		for _, s := range stmts {
			role := stmtRole(s.sql)
			if role == "page" && ids != nil {
				replayed := replayIDs(t, tx, s)
				replayed = replayed[:min(size, len(replayed))]
				if newer {
					slices.Reverse(replayed)
				}
				require.Equal(t, ids, replayed, "%s: replayed page equals the service result", title)
			}
			plan := explainTx(t, tx, s.sql, s.vars...)
			b.plans++
			b.rep.plan(fmt.Sprintf("%s — %s", title, role), plan)
			if role == "page" || role == "oldest" || role == "probe" {
				idx := "seq/other"
				for _, name := range []string{"idx_assets_changes_asset", "idx_assets_changes_account"} {
					if strings.Contains(plan, name) {
						idx = name
						break
					}
				}
				note = append(note, role+": "+idx+" ("+execTime(plan)+")")
				if timeline && role == "page" {
					require.Contains(t, plan, "idx_assets_changes_asset", "%s: the timeline page uses idx_assets_changes_asset", title)
				}
			}
		}
		return nil
	}))
	return strings.Join(note, "; ")
}

// execTime extracts "Execution Time" from an EXPLAIN ANALYZE plan.
func execTime(plan string) string {
	for _, line := range strings.Split(plan, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Execution Time:") {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Execution Time:"))
		}
	}
	return "?"
}

func (b *historyBench) run(c histCase) {
	t := b.t
	title := c.row + " / " + c.scope
	var ids []uint64
	stmts := b.capture.record(func() { ids = c.call() }) // warm-up; captures the statements
	if c.want != nil {
		require.Equal(t, c.want, ids, "%s: expected IDs", title)
	} else {
		require.Len(t, ids, c.size, "%s: populated page", title)
	}
	p50, p95 := timeIt(t, iterations, func() { c.call() })
	note := b.inspect(title, stmts, c.required, ids, c.size, c.newer, c.timeline)
	v := &verdicts{t: t, rep: b.rep}
	v.check(p95 <= c.budget, timingBudgetsEnforced, "%s: p95 %s exceeds %s", title, ms(p95), ms(c.budget))
	b.results = append(b.results, histResult{row: c.row, scope: c.scope, p50: p50, p95: p95, budget: c.budget, verdict: v.String(), note: note})
}

func strp(s string) *string { return &s }

func TestPerfHistory(t *testing.T) {
	requirePerf(t)
	gdb := startDB(t)
	rep := newReport(t, "history-pr1")
	start := time.Now()
	m := seedHistory(t, gdb)
	rep.printf("## Phase 2 PR 1 change reads (race detector %v; %d iterations; p50 = 16th, p95 = 29th sample)\n", raceEnabled, iterations)
	rep.printf("Seeded in %s.", time.Since(start).Round(time.Second))
	m.assertModel(t, rep)

	b := &historyBench{t: t, m: m, rep: rep, capture: installCapture(t, gdb), repo: history.NewRepo(gdb)}
	svc := history.NewService(b.repo, history.FactsConfig{RecordingEnabled: true, RetentionDays: 180})
	list := func(sc histScope, q history.ListQuery) func() *history.ListResponse {
		ctx := scope.WithGrants(context.Background(), sc.g)
		return func() *history.ListResponse {
			resp, err := svc.List(ctx, q, sc.codes)
			require.NoError(t, err)
			return resp
		}
	}
	itemIDs := func(items []history.ChangeItem) []uint64 {
		out := make([]uint64, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		return out
	}
	timelineKey := resource.AssetKey{Provider: "aws", Family: "instance", ID: histTimelineID}.String()
	var timelineWant []uint64
	require.NoError(t, gdb.Raw(`SELECT id FROM assets_changes WHERE provider = 'aws' AND family = 'instance' AND asset_row_id = ?
ORDER BY observed_at DESC, id DESC LIMIT 20`, histTimelineID).Scan(&timelineWant).Error)

	until := m.t0
	since := until.Add(-31 * 24 * time.Hour)
	untilRaw, sinceRaw := until.Format(time.RFC3339Nano), since.Format(time.RFC3339Nano)

	for _, sc := range m.scopes() {
		// 7-day first page (default window: until = as_of).
		now := time.Now().UTC()
		first := cursorIDs(m.oracle(t, sc, now.Add(-7*24*time.Hour), now, ""))
		require.Greater(t, len(first), 50, "%s: 7-day window populated", sc.name)
		call := list(sc, history.ListQuery{})
		b.run(histCase{row: "7-day first page (50)", scope: sc.name, budget: budgetFirstPage, required: []string{"page", "facts"}, size: 50,
			want: first[:50], call: func() []uint64 { return itemIDs(call().Items) }})

		// 31-day page 20 and its newer neighbour.
		kind := "missing_sweep"
		if !sc.whole {
			kind = "updated"
		}
		all := m.oracle(t, sc, since, until, kind)
		if !sc.whole {
			require.GreaterOrEqual(t, len(all), histMinRecent, "%s: conditional updated rows in the 31-day window", sc.name)
		}
		require.Greater(t, len(all), 1000, "%s: page 20 is full with an older row", sc.name)
		rep.printf("- %s: oracle 7-day window %d readable rows; 31-day kind=%s %d readable rows", sc.name, len(first), kind, len(all))
		seek := all[949] // page 19's older_cursor
		require.NotZero(t, seek.ObservedAt.Nanosecond()%int(time.Millisecond), "%s: cursor has a sub-millisecond part", sc.name)
		pageQuery := history.ListQuery{Since: strp(sinceRaw), Until: strp(untilRaw), Kind: strp(kind), Cursor: strp(history.EncodeCursor(seek))}
		page20 := list(sc, pageQuery)
		warm := page20()
		require.Equal(t, cursorIDs(all[950:1000]), itemIDs(warm.Items), "%s: page 20", sc.name)
		require.NotNil(t, warm.NewerCursor)
		require.NotNil(t, warm.OlderCursor)
		require.Equal(t, history.EncodeCursor(all[950]), *warm.NewerCursor)
		row := fmt.Sprintf("31-day kind=%s page 20", kind)
		b.run(histCase{row: row, scope: sc.name, budget: budgetDeepPage, required: []string{"page", "probe", "facts"}, size: 50,
			want: cursorIDs(all[950:1000]), call: func() []uint64 { return itemIDs(page20().Items) }})
		newerQuery := pageQuery
		newerQuery.Cursor, newerQuery.Direction = warm.NewerCursor, strp("newer")
		page19 := list(sc, newerQuery)
		b.run(histCase{row: "newer from the page-20 cursor (" + kind + ")", scope: sc.name, budget: budgetDeepPage,
			required: []string{"page", "probe", "facts"}, size: 50, newer: true,
			want: cursorIDs(all[900:950]), call: func() []uint64 { return itemIDs(page19().Items) }})

		// Timeline first page of the 500-row asset.
		ctx := scope.WithGrants(context.Background(), sc.g)
		required := []string{"lookup", "page", "oldest", "facts"}
		if sc.sync {
			required = append(required, "coverage")
		}
		b.run(histCase{row: "timeline first page (20), 500-row asset", scope: sc.name, budget: budgetTimeline, required: required,
			size: 20, timeline: true, want: timelineWant, call: func() []uint64 {
				resp, err := svc.Timeline(ctx, "instance", timelineKey, history.TimelineQuery{}, sc.codes)
				require.NoError(t, err)
				require.NotNil(t, resp.EarliestRetainedAt)
				require.Equal(t, sc.sync, resp.Coverage != nil, "coverage only for the unit-facts test")
				return itemIDs(resp.Items)
			}})
	}

	// AssetFactsTx: oldest entry plus coverage, timed as the repository call
	// on an open read transaction (the transaction is reported separately).
	var oldest time.Time
	require.NoError(t, gdb.Raw(`SELECT min(observed_at) FROM assets_changes WHERE provider = 'aws' AND family = 'instance' AND asset_row_id = ?`,
		histTimelineID).Scan(&oldest).Error)
	for _, sc := range m.scopes() {
		facts := func() (time.Duration, time.Duration) {
			begin := time.Now()
			var inner time.Duration
			require.NoError(t, b.repo.ReadTx(bg, func(tx *gorm.DB, asOf time.Time) error {
				callStart := time.Now()
				earliest, cov, err := b.repo.AssetFactsTx(bg, tx, sc.g, sc.codes, asOf, "instance", timelineKey)
				inner = time.Since(callStart)
				require.NoError(t, err)
				require.NotNil(t, earliest, "oldest entry")
				require.True(t, earliest.Equal(oldest))
				if sc.sync {
					require.NotNil(t, cov, "%s: coverage", sc.name)
					require.True(t, cov.UnitKnown)
					require.True(t, time.Time(*cov.BaselineAt).Equal(m.unit.baselineAt))
					require.Equal(t, m.unit.runID, *cov.BaselineRunID)
					require.Nil(t, cov.GapOpenSince)
					require.True(t, time.Time(*cov.PreviousGapEndedAt).Equal(m.unit.gapEndedAt))
				} else {
					require.Nil(t, cov, "%s: coverage hidden", sc.name)
				}
				return nil
			}))
			return inner, time.Since(begin)
		}
		required := []string{"lookup", "oldest"}
		if sc.sync {
			required = append(required, "coverage")
		}
		stmts := b.capture.record(func() { facts() })
		var innerDs, outerDs []time.Duration
		for i := 0; i < iterations; i++ {
			in, out := facts()
			innerDs, outerDs = append(innerDs, in), append(outerDs, out)
		}
		p50, p95 := quantiles(innerDs)
		tx50, tx95 := quantiles(outerDs)
		title := "AssetFactsTx / " + sc.name
		note := b.inspect(title, stmts, required, nil, 0, false, false)
		got := roles(stmts)
		if !sc.sync {
			require.Zero(t, got["coverage"], "%s: no assets_sync_units statement", title)
		}
		v := &verdicts{t: t, rep: rep}
		v.check(p95 <= budgetFacts, timingBudgetsEnforced, "%s: p95 %s exceeds %s", title, ms(p95), ms(budgetFacts))
		reader := "resource-only reader (coverage nil)"
		if sc.sync {
			reader = "sync reader (coverage set)"
		}
		b.results = append(b.results, histResult{row: "AssetFactsTx (oldest + coverage), " + reader, scope: sc.name, p50: p50, p95: p95,
			budget: budgetFacts, verdict: v.String(), note: fmt.Sprintf("%s; with its read transaction %s / %s", note, ms(tx50), ms(tx95))})
	}

	rep.printf("\n| Case | Scope | p50 | p95 | Budget | Verdict | Plans (EXPLAIN ANALYZE execution) |\n|---|---|---|---|---|---|---|")
	for _, r := range b.results {
		rep.printf("| %s | %s | %s | %s | ≤ %s | %s | %s |", r.row, r.scope, ms(r.p50), ms(r.p95), ms(r.budget), r.verdict, r.note)
	}

	// Denied and empty cases: timed separately, never positive results.
	rep.printf("\n### Denied and empty cases (report only)\n")
	rep.printf("| Case | p50 | p95 | Result | Data statements |\n|---|---|---|---|---|")
	timeCase := func(name string, fn func() string) {
		var result string
		stmts := b.capture.record(func() { result = fn() })
		p50, p95 := timeIt(t, iterations, func() { fn() })
		rep.printf("| %s | %s | %s | %s | %v |", name, ms(p50), ms(p95), result, roles(stmts))
	}
	denied := histScope{name: "zero grants", codes: history.CallerCodes{SyncRead: true, ResourceRead: true}}
	deniedList := list(denied, history.ListQuery{})
	timeCase("7-day first page, zero grants", func() string {
		resp := deniedList()
		require.Empty(t, resp.Items)
		return "0 items"
	})
	deniedCtx := scope.WithGrants(context.Background(), scope.Grants{})
	timeCase("timeline, zero grants", func() string {
		_, err := svc.Timeline(deniedCtx, "instance", timelineKey, history.TimelineQuery{}, denied.codes)
		be, ok := apperr.AsBiz(err)
		require.True(t, ok)
		require.Equal(t, apperr.CodeNotFound, be.Code)
		return "40401"
	})
	sys := m.scopes()[0]
	emptyList := list(sys, history.ListQuery{Since: strp(sinceRaw), Until: strp(untilRaw), Kind: strp("reappeared")})
	timeCase("31-day kind=reappeared, System() (no such rows)", func() string {
		require.Empty(t, emptyList().Items)
		return "0 items"
	})
	sysCtx := scope.WithGrants(context.Background(), sys.g)
	emptyKey := resource.AssetKey{Provider: "aws", Family: "vpc", ID: histEmptyVPCID}.String()
	timeCase("timeline of a live VPC without rows, System()", func() string {
		resp, err := svc.Timeline(sysCtx, "vpc", emptyKey, history.TimelineQuery{}, sys.codes)
		require.NoError(t, err)
		require.Empty(t, resp.Items)
		require.Nil(t, resp.EarliestRetainedAt)
		return "0 items, earliest null"
	})
	rep.printf("\n%d plans captured (EXPLAIN (ANALYZE, BUFFERS) on the replayed read transaction).", b.plans)
}
