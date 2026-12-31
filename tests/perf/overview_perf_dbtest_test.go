//go:build dbtest

package perf

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/overview"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

// Combined overview model (spec §Performance, PR 2): the history model at
// N live rows per AWS family table (seedHistoryN) plus the 1B rounds model
// on the same 20 accounts, vacuumed, analysed and checkpointed. Each N runs
// on its own database.
var overviewSizes = []int{5_000, 50_000}

// overviewFamilyTables maps each AWS source table to its public family; the
// family scans are classified by the projection's "FROM <table> r".
var overviewFamilyTables = map[string]string{
	"aws_instances":       "instance",
	"aws_vpcs":            "vpc",
	"aws_subnets":         "subnet",
	"aws_security_groups": "firewall",
	"aws_databases":       "database",
}

// overviewRole names a captured overview statement: one family scan per
// in-scope family ("family:<name>"), the account count, the round summary,
// the recent page, the recent-changes histogram and the history facts.
// Anything else is "unknown" and fails the inventory.
func overviewRole(sql string) string {
	switch {
	case strings.Contains(sql, "goose_db_version"):
		return "facts"
	case strings.Contains(sql, "assets_sync_runs"):
		return "summary"
	case strings.Contains(sql, "GROUP BY u.kind"):
		return "histogram"
	case strings.Contains(sql, "assets_changes"):
		return "page"
	case strings.HasPrefix(sql, "SELECT count(*) FROM cloud_accounts a"):
		return "accounts"
	case strings.Contains(sql, " AS untagged"):
		var found []string
		for table, family := range overviewFamilyTables {
			if strings.Contains(sql, " FROM "+table+" r ") {
				found = append(found, family)
			}
		}
		if len(found) == 1 {
			return "family:" + found[0]
		}
	}
	return "unknown"
}

func overviewRoles(stmts []capturedStmt) map[string]int {
	out := map[string]int{}
	for _, s := range stmts {
		out[overviewRole(s.sql)]++
	}
	return out
}

// overviewFamilies are the public families a scope reads, in
// PublicFamilies order.
func overviewFamilies(sc histScope) []string {
	if sc.whole {
		return slices.Clone(query.PublicFamilies)
	}
	return []string{"instance", "vpc", "subnet"}
}

// expectedRoles is the exact statement inventory of one Get.
func expectedRoles(sc histScope) map[string]int {
	want := map[string]int{"accounts": 1, "page": 1, "histogram": 1, "facts": 1}
	for _, f := range overviewFamilies(sc) {
		want["family:"+f] = 1
	}
	if whole, _ := sc.g.WholeAccountReadPredicate("a.id"); sc.codes.SyncRead && sc.codes.ResourceRead && whole != "FALSE" {
		want["summary"] = 1
	}
	return want
}

// countKey identifies one counts row.
type countKey struct{ family, provider, region string }

type countVal struct{ live, unknown, untagged int64 }

// countsOracle evaluates the counts tile in plain SQL, sharing nothing with
// the projection: live rows of live accounts per AWS family table, filtered
// by the scope's read rule written by hand (whole readers: every row; the
// conditional reader: A1/R1 env=prod instances and A1 VPCs and subnets).
func (m *historyModel) countsOracle(t *testing.T, sc histScope) map[countKey]countVal {
	out := map[countKey]countVal{}
	for table, family := range overviewFamilyTables {
		rule, args := "TRUE", []any{}
		if !sc.whole {
			switch family {
			case "instance":
				rule, args = `r.cloud_account_id = ? AND r.region = ? AND r.tags @> '{"env":"prod"}'`, []any{m.accounts[0], regions[0]}
			case "vpc", "subnet":
				rule, args = `r.cloud_account_id = ?`, []any{m.accounts[0]}
			default:
				continue
			}
		}
		var rows []struct {
			Region                  string
			Live, Unknown, Untagged int64
		}
		require.NoError(t, m.gdb.Raw(`SELECT r.region, count(*) AS live,
  count(*) FILTER (WHERE r.tags_observed_at IS NULL) AS unknown,
  count(*) FILTER (WHERE r.tags_observed_at IS NOT NULL AND r.tags = '{}'::jsonb) AS untagged
FROM `+table+` r JOIN cloud_accounts a ON a.id = r.cloud_account_id AND a.deleted_at IS NULL
WHERE r.deleted_at IS NULL AND `+rule+` GROUP BY r.region`, args...).Scan(&rows).Error)
		for _, r := range rows {
			out[countKey{family, "aws", r.Region}] = countVal{r.Live, r.Unknown, r.Untagged}
		}
	}
	return out
}

// kindsOracle tallies the oracle's readable rows of the window by kind,
// with every offered kind present.
func kindsOracle(t *testing.T, m *historyModel, sc histScope, since, until time.Time) (map[string]int64, []uint64) {
	rows := m.oracle(t, sc, since, until, "")
	ids := cursorIDs(rows)
	out := map[string]int64{}
	for _, k := range history.OfferedKinds {
		out[k] = 0
	}
	if len(ids) == 0 {
		return out, ids
	}
	var tally []struct {
		Kind string
		N    int64
	}
	require.NoError(t, m.gdb.Raw(`SELECT kind, count(*) AS n FROM assets_changes WHERE id = ANY(?::bigint[]) GROUP BY kind`,
		"{"+joinIDs(ids)+"}").Scan(&tally).Error)
	for _, k := range tally {
		out[k.Kind] = k.N
	}
	return out, ids
}

// assertOverview checks one response against the scope's exact expected
// values and the plain-SQL oracles evaluated at the response's own window.
// It returns a short description of the populated result.
func assertOverview(t *testing.T, m *historyModel, sc histScope, resp *overview.Response) string {
	n := int64(m.live)
	require.Equal(t, "inline", resp.CountsMode)
	asOf := time.Time(resp.AsOf)
	until, since := time.Time(resp.RecentChanges.Window.Until), time.Time(resp.RecentChanges.Window.Since)
	require.True(t, until.Equal(asOf.Truncate(time.Microsecond)), "%s: window until = as_of", sc.name)
	require.True(t, since.Equal(until.Add(-24*time.Hour)), "%s: window since = until − 24 h", sc.name)
	require.Equal(t, 24, resp.RecentChanges.WindowHours)

	perFamily := map[string]int64{}
	var total int64
	for _, c := range resp.Counts {
		perFamily[c.Family] += c.Live
		total += c.Live
	}
	both := sc.codes.SyncRead && sc.codes.ResourceRead
	if sc.whole {
		require.EqualValues(t, histAccounts, resp.Accounts.InReadScope, "%s: read accounts", sc.name)
		require.Equal(t, 5*n, total, "%s: 5N live rows", sc.name)
		for _, f := range query.PublicFamilies {
			require.Equal(t, n, perFamily[f], "%s: %s live rows", sc.name, f)
		}
		if both {
			require.NotNil(t, resp.Sync, "%s: sync tile", sc.name)
			require.NotNil(t, resp.Sync.Summary, "%s: sync summary", sc.name)
			require.EqualValues(t, histAccounts, resp.Sync.Summary.Accounts, "%s: sync.summary.accounts", sc.name)
			require.EqualValues(t, histAccounts, resp.Sync.WholeAccountAccounts, "%s: whole-account accounts", sc.name)
		} else {
			require.Nil(t, resp.Sync, "%s: sync is null without both codes", sc.name)
			for _, it := range resp.RecentChanges.Items {
				require.Nil(t, it.Sync, "%s: item %d carries no sync", sc.name, it.ID)
			}
		}
	} else {
		require.EqualValues(t, 1, resp.Accounts.InReadScope, "%s: one read account", sc.name)
		require.Equal(t, map[string]int64{"instance": n / 100, "vpc": n / 20, "subnet": n / 20}, perFamily, "%s: families", sc.name)
		require.True(t, both, "the conditional scope holds both codes")
		require.Equal(t, &overview.SyncTile{}, resp.Sync, "%s: sync {0, null}", sc.name)
	}

	// Counts and tag gaps against the plain-SQL oracle.
	want := m.countsOracle(t, sc)
	got := map[countKey]countVal{}
	for _, c := range resp.Counts {
		got[countKey{c.Family, c.Provider, c.Region}] = countVal{live: c.Live}
	}
	wantLive := map[countKey]countVal{}
	gapWant := map[[2]string]countVal{}
	for k, v := range want {
		wantLive[k] = countVal{live: v.live}
		g := gapWant[[2]string{k.family, k.provider}]
		gapWant[[2]string{k.family, k.provider}] = countVal{g.live + v.live, g.unknown + v.unknown, g.untagged + v.untagged}
	}
	require.Equal(t, wantLive, got, "%s: counts equal the oracle", sc.name)
	gapGot := map[[2]string]countVal{}
	for _, g := range resp.TagGaps {
		require.Equal(t, string(resource.TagSupported), g.Capability, "%s: aws %s tags are supported", sc.name, g.Family)
		require.NotNil(t, g.Unknown, "%s: %s unknown present", sc.name, g.Family)
		require.NotNil(t, g.Untagged, "%s: %s untagged present", sc.name, g.Family)
		gapGot[[2]string{g.Family, g.Provider}] = countVal{g.Live, *g.Unknown, *g.Untagged}
	}
	require.Equal(t, gapWant, gapGot, "%s: tag gaps equal the oracle", sc.name)

	// Recent changes at the response's window.
	byKind, ids := kindsOracle(t, m, sc, since, until)
	require.GreaterOrEqual(t, len(ids), history.RecentSize, "%s: recent window populated", sc.name)
	gotIDs := make([]uint64, len(resp.RecentChanges.Items))
	for i, it := range resp.RecentChanges.Items {
		gotIDs[i] = it.ID
	}
	require.Equal(t, ids[:history.RecentSize], gotIDs, "%s: the 10 newest readable rows", sc.name)
	require.Equal(t, byKind, resp.RecentChanges.ByKind, "%s: by_kind", sc.name)
	require.NotNil(t, resp.History.SchemaInstalledOn, "%s: history facts", sc.name)
	return fmt.Sprintf("%d count rows, %d live; %d readable changes in 24 h %v", len(resp.Counts), total, len(ids), byKind)
}

// stmtResult is one replayed statement: its role, EXPLAIN execution time and
// replay timings.
type stmtResult struct {
	role     string
	exec     string
	execMS   float64
	p50, p95 time.Duration
}

// replayRows runs a captured statement with its typed arguments straight on
// the transaction's connection and decodes every row by column name.
func replayRows(t *testing.T, tx *gorm.DB, s capturedStmt) []map[string]any {
	rows, err := tx.Statement.ConnPool.QueryContext(bg, s.sql, s.vars...)
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			row[c] = vals[i]
		}
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

// asInt decodes a bigint column, or a numeric one (sum() of bigint), which
// the driver returns as its text form.
func asInt(t *testing.T, v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		require.NoError(t, err, "integral numeric column")
		return n
	}
	t.Fatalf("integer column, got %T", v)
	return 0
}

// compareReplay checks one replayed statement's decoded result against the
// service response.
func compareReplay(t *testing.T, title, role string, rows []map[string]any, resp *overview.Response) {
	switch {
	case strings.HasPrefix(role, "family:"):
		family := strings.TrimPrefix(role, "family:")
		var want []overview.CountRow
		for _, c := range resp.Counts {
			if c.Family == family {
				want = append(want, c)
			}
		}
		got := make([]overview.CountRow, 0, len(rows))
		var unknown, untagged int64
		for _, r := range rows {
			got = append(got, overview.CountRow{Family: family, Provider: r["provider"].(string), Region: r["region"].(string), Live: asInt(t, r["live"])})
			unknown += asInt(t, r["unknown"])
			untagged += asInt(t, r["untagged"])
		}
		require.Equal(t, want, got, "%s: replayed %s rows equal the response", title, role)
		for _, g := range resp.TagGaps {
			if g.Family == family {
				require.Equal(t, []int64{*g.Unknown, *g.Untagged}, []int64{unknown, untagged}, "%s: replayed %s tag evidence", title, role)
			}
		}
	case role == "accounts":
		require.Len(t, rows, 1)
		require.Equal(t, resp.Accounts.InReadScope, asInt(t, rows[0]["count"]), "%s: replayed account count", title)
	case role == "summary":
		require.Len(t, rows, 1)
		s := resp.Sync.Summary
		r := rows[0]
		require.Equal(t,
			[]int64{s.Accounts, s.Missing, s.Legacy, s.PriorRevision, s.Failed, s.Partial, s.Running, s.Complete, s.Progress.Succeeded, s.Progress.Planned},
			[]int64{asInt(t, r["accounts"]), asInt(t, r["missing"]), asInt(t, r["legacy"]), asInt(t, r["prior_revision"]), asInt(t, r["failed"]),
				asInt(t, r["partial"]), asInt(t, r["running"]), asInt(t, r["complete"]), asInt(t, r["progress_succeeded"]), asInt(t, r["progress_planned"])},
			"%s: replayed summary", title)
	case role == "page":
		var ids []uint64
		for _, r := range rows {
			ids = append(ids, uint64(asInt(t, r["id"])))
		}
		ids = ids[:min(history.RecentSize, len(ids))]
		want := make([]uint64, len(resp.RecentChanges.Items))
		for i, it := range resp.RecentChanges.Items {
			want[i] = it.ID
		}
		require.Equal(t, want, ids, "%s: replayed page equals the items", title)
	case role == "histogram":
		got := map[string]int64{}
		for _, r := range rows {
			got[r["kind"].(string)] = asInt(t, r["n"])
		}
		want := map[string]int64{}
		for k, n := range resp.RecentChanges.ByKind {
			if n != 0 {
				want[k] = n
			}
		}
		require.Equal(t, want, got, "%s: replayed histogram equals by_kind", title)
	case role == "facts":
		require.Len(t, rows, 1)
		require.Equal(t, *resp.History.SchemaInstalledOn, rows[0]["to_char"], "%s: replayed facts", title)
	default:
		t.Fatalf("%s: unexpected role %s", title, role)
	}
}

// execMillis parses an EXPLAIN ANALYZE "Execution Time" value.
func execMillis(s string) float64 {
	var v float64
	_, _ = fmt.Sscanf(s, "%f ms", &v)
	return v
}

type overviewBench struct {
	t       *testing.T
	m       *historyModel
	rep     *report
	capture *stmtCapture
	repo    *history.Repo
	plans   int
}

// inspect requires the exact statement inventory, then replays every
// statement with its captured variables (the original as_of included) in a
// fresh read transaction (REPEATABLE READ, read-only, JIT off; capture is
// off), compares the decoded results with the response, times each replay
// and explains it on that transaction.
func (b *overviewBench) inspect(title string, sc histScope, stmts []capturedStmt, resp *overview.Response) []stmtResult {
	t := b.t
	require.Equal(t, expectedRoles(sc), overviewRoles(stmts), "%s: statement inventory", title)
	var out []stmtResult
	require.NoError(t, b.repo.ReadTx(bg, func(tx *gorm.DB, _ time.Time) error {
		var iso, ro, jit string
		require.NoError(t, tx.Statement.ConnPool.QueryRowContext(bg,
			`SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), current_setting('jit')`).Scan(&iso, &ro, &jit))
		require.Equal(t, []string{"repeatable read", "on", "off"}, []string{iso, ro, jit}, "replay transaction settings")
		for _, s := range stmts {
			role := overviewRole(s.sql)
			compareReplay(t, title, role, replayRows(t, tx, s), resp)
			p50, p95 := timeIt(t, iterations, func() { replayRows(t, tx, s) })
			plan := explainTx(t, tx, s.sql, s.vars...)
			b.plans++
			b.rep.plan(fmt.Sprintf("%s — %s", title, role), plan)
			e := execTime(plan)
			out = append(out, stmtResult{role: role, exec: e, execMS: execMillis(e), p50: p50, p95: p95})
		}
		return nil
	}))
	return out
}

func byReplayP95(a, b stmtResult) int { return cmp.Compare(a.p95, b.p95) }

// overviewResult is one timed scope at one size.
type overviewResult struct {
	n           int
	scope       string
	p50, p95    time.Duration
	budget      time.Duration
	verdict     string
	populated   string
	stmts       []stmtResult
	slowestRole string
}

func overviewService(gdb *gorm.DB, repo *history.Repo) *overview.Service {
	return overview.NewService(overview.Deps{
		Snapshot: repo,
		Counts:   query.NewRepo(gdb),
		Accounts: overview.NewRepo(gdb),
		Rounds:   runs.NewRepo(gdb),
		History:  repo,
		Facts:    history.FactsConfig{RecordingEnabled: true, RetentionDays: 180},
	})
}

// shortScope trims a scope name for tables.
func shortScope(name string) string {
	if i := strings.Index(name, " ("); i > 0 {
		return name[:i]
	}
	return name
}

// runOverviewSize seeds the combined model at n on its own database and
// times Service.Get under every scope.
func runOverviewSize(t *testing.T, n int) []overviewResult {
	gdb := startDB(t)
	rep := newReport(t, fmt.Sprintf("overview-pr2-%dk", n/1000))
	start := time.Now()
	m := seedHistoryN(t, gdb, n)
	insertRounds(t, gdb, model20, m.accounts)
	require.NoError(t, gdb.Exec("VACUUM ANALYZE").Error)
	require.NoError(t, gdb.Exec("CHECKPOINT").Error)
	rep.printf("## Phase 2 PR 2 overview, combined model N = %d (race detector %v; %d iterations; p50 = 16th, p95 = 29th sample)\n",
		n, raceEnabled, iterations)
	rep.printf("Seeded in %s.", time.Since(start).Round(time.Second))
	m.assertModel(t, rep)
	s := runSizes(t, gdb)
	rep.printf("Rounds: %d heads, %d children on the same %d accounts.", s.Heads, s.Children, histAccounts)

	repo := history.NewRepo(gdb)
	b := &overviewBench{t: t, m: m, rep: rep, capture: installCapture(t, gdb), repo: repo}
	svc := overviewService(gdb, repo)
	budget := OverviewBudget5k
	if n == 50_000 {
		budget = OverviewBudget50k
	}

	var results []overviewResult
	for _, sc := range m.scopes() {
		ctx := scope.WithGrants(context.Background(), sc.g)
		call := func() *overview.Response {
			resp, err := svc.Get(ctx, overview.Query{}, sc.codes)
			require.NoError(t, err)
			return resp
		}
		title := fmt.Sprintf("N=%d / %s", n, sc.name)
		var resp *overview.Response
		stmts := b.capture.record(func() { resp = call() }) // warm-up; captures the statements
		populated := assertOverview(t, m, sc, resp)
		p50, p95 := timeIt(t, iterations, func() { call() })
		st := b.inspect(title, sc, stmts, resp)
		slowest := slices.MaxFunc(st, byReplayP95)
		v := &verdicts{t: t, rep: rep}
		v.check(p95 <= budget, timingBudgetsEnforced, "%s: p95 %s exceeds %s", title, ms(p95), ms(budget))
		rep.printf("- %s: %s", sc.name, populated)
		results = append(results, overviewResult{n: n, scope: sc.name, p50: p50, p95: p95, budget: budget, verdict: v.String(),
			populated: populated, stmts: st, slowestRole: slowest.role})
	}

	rep.printf("\n| Scope | p50 | p95 | Budget | Verdict | Slowest statement (replay p95) |\n|---|---|---|---|---|---|")
	for _, r := range results {
		slow := slices.MaxFunc(r.stmts, byReplayP95)
		rep.printf("| %s | %s | %s | ≤ %s | %s | %s (%s) |", r.scope, ms(r.p50), ms(r.p95), ms(r.budget), r.verdict, slow.role, ms(slow.p95))
	}
	rep.printf("\n### Statements (replayed on the read transaction; EXPLAIN ANALYZE execution)\n")
	rep.printf("| Scope | Statement | Replay p50 | Replay p95 | EXPLAIN execution |\n|---|---|---|---|---|")
	for _, r := range results {
		for _, s := range r.stmts {
			rep.printf("| %s | %s | %s | %s | %s |", shortScope(r.scope), s.role, ms(s.p50), ms(s.p95), s.exec)
		}
	}

	// Zero grants: timed and reported separately, never a positive case.
	zero := histScope{name: "zero grants", codes: history.CallerCodes{SyncRead: true, ResourceRead: true}}
	zctx := scope.WithGrants(context.Background(), scope.Grants{})
	zcall := func() *overview.Response {
		resp, err := svc.Get(zctx, overview.Query{}, zero.codes)
		require.NoError(t, err)
		return resp
	}
	var zresp *overview.Response
	zstmts := b.capture.record(func() { zresp = zcall() })
	require.Zero(t, zresp.Accounts.InReadScope)
	require.Empty(t, zresp.Counts)
	require.Empty(t, zresp.TagGaps)
	require.Equal(t, &overview.SyncTile{}, zresp.Sync)
	require.Empty(t, zresp.RecentChanges.Items)
	for _, k := range history.OfferedKinds {
		require.Zero(t, zresp.RecentChanges.ByKind[k])
	}
	require.Equal(t, map[string]int{"facts": 1}, overviewRoles(zstmts), "zero grants run only the Goose read")
	z50, z95 := timeIt(t, iterations, func() { zcall() })
	rep.printf("\n### Zero grants (report only)\n\n| Case | p50 | p95 | Data statements |\n|---|---|---|---|")
	rep.printf("| zero grants, both codes | %s | %s | %v |", ms(z50), ms(z95), overviewRoles(zstmts))
	rep.printf("\n%d plans captured (EXPLAIN (ANALYZE, BUFFERS) on the replayed read transaction).", b.plans)
	return results
}

func TestPerfOverview(t *testing.T) {
	requirePerf(t)
	rep := newReport(t, "overview-pr2")
	p95 := map[int]map[string]time.Duration{}
	var all []overviewResult
	for _, n := range overviewSizes {
		var results []overviewResult
		// A failed size still lets the other size run; the decision then
		// fails on the missing results.
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) { results = runOverviewSize(t, n) })
		p95[n] = map[string]time.Duration{}
		for _, r := range results {
			p95[n][r.scope] = r.p95
		}
		all = append(all, results...)
	}

	rep.printf("## Phase 2 PR 2 GET /overview (race detector %v; %d iterations; p50 = 16th, p95 = 29th sample)\n", raceEnabled, iterations)
	rep.printf("| N | Scope | p50 | p95 | Budget | Verdict | Slowest statement |\n|---|---|---|---|---|---|---|")
	for _, r := range all {
		rep.printf("| %d | %s | %s | %s | ≤ %s | %s | %s |", r.n, r.scope, ms(r.p50), ms(r.p95), ms(r.budget), r.verdict, r.slowestRole)
	}
	variant, err := DecideOverviewVariant(p95[5_000], p95[50_000])
	var worst time.Duration
	for _, d := range p95[50_000] {
		worst = max(worst, d)
	}
	switch {
	case raceEnabled:
		rep.printf("\nVariant rule on this run (race detector, report only): %s, err %v; max 50k p95 %s.", variant, err, ms(worst))
	case err != nil:
		t.Errorf("overview decision: %v", err)
		rep.printf("\nDecision: 5k gate failed: %v", err)
	default:
		rep.printf("\nDecision (plain run): counts_mode %q; max 50k p95 %s against %s.", variant, ms(worst), ms(OverviewBudget50k))
	}
	keys := slices.Collect(maps.Keys(p95[5_000]))
	sort.Strings(keys)
	t.Logf("overview variant %s (err %v) over scopes %v", variant, err, keys)
}
