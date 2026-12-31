//go:build dbtest

package overview_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/overview"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// ---- shared fixture helpers (snapshot and route tests) ----

// captureLogger records every statement of a session.
type captureLogger struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *captureLogger) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}

func (c *captureLogger) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

// captured returns a session of gdb whose statements land in the logger.
func captured(gdb *gorm.DB) (*gorm.DB, *captureLogger) {
	c := &captureLogger{Interface: logger.Discard}
	return gdb.Session(&gorm.Session{Logger: c}), c
}

func countContaining(sqls []string, needle string) int {
	n := 0
	for _, s := range sqls {
		if strings.Contains(s, needle) {
			n++
		}
	}
	return n
}

var (
	allFamilies = []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	bothCodes   = history.CallerCodes{SyncRead: true, ResourceRead: true}
	providers   = []string{"aws", "aliyun", "gcp"}
	runSeq      uint64
	runSeqMu    sync.Mutex
)

// seedAsset seeds one live asset row on acc and records it in w.Assets.
func seedAsset(t *testing.T, w *historyworld.World, acc *models.CloudAccount, family, name, region, tags string) historyworld.Asset {
	t.Helper()
	table, ok := unitspec.TableOf(acc.Provider, family)
	require.True(t, ok)
	raw := map[string]any{"tags": tags}
	if table != "aws_databases" {
		raw["name"] = name
	}
	row := w.SeedFor(t, acc.ID, assetstest.Row{Table: table, NativeID: name, Region: region, Raw: raw})[0]
	a := historyworld.Asset{Provider: acc.Provider, Family: family, Table: table, AccountID: acc.ID, ID: row.ID, Name: name, Region: region, Tagged: tags != "{}"}
	w.Assets = append(w.Assets, a)
	return a
}

// newChange builds a change row of a in a real 00028 shape. Sync rows carry
// a run and a round; scope_removed rows are local scope changes.
func newChange(a historyworld.Asset, kind string, at time.Time) models.AssetsChange {
	c := models.AssetsChange{CloudAccountID: a.AccountID, Provider: a.Provider, Family: a.Family, AssetRowID: a.ID, NativeID: a.Name,
		Region: a.Region, Kind: kind, ProjectionVersion: 1, ObservedAt: at.UTC().Truncate(time.Microsecond), ScopeRevision: 1}
	if kind == "scope_removed" {
		c.Evidence, c.Source = "local_scope", "scope_change"
		c.AssetDeletedAt = &c.ObservedAt
		return c
	}
	c.Evidence, c.Source = "sweep", "sync"
	runSeqMu.Lock()
	runSeq++
	run := 70000 + runSeq
	runSeqMu.Unlock()
	round, trigger := uint64(60000), "cron"
	c.RunID, c.RoundID, c.Trigger = &run, &round, &trigger
	switch kind {
	case "updated":
		c.ChangedFields = models.StringArray{"status"}
		c.Before, c.After = datatypes.JSON(`{"status":"before"}`), datatypes.JSON(`{"status":"after"}`)
		prev := c.ObservedAt.Add(-time.Hour)
		c.PreviousObservedAt = &prev
	case "missing_sweep":
		c.AssetDeletedAt = &c.ObservedAt
	}
	return c
}

// addChange inserts a change row of a and records it in w.Changes.
func addChange(t *testing.T, w *historyworld.World, a historyworld.Asset, kind string, at time.Time) models.AssetsChange {
	t.Helper()
	c := w.InsertChange(t, newChange(a, kind, at))
	w.Changes[c.ID] = c
	return c
}

// closedRound inserts a closed successful round head on acc planning one
// region unit; complete adds the unit's successful child, otherwise the
// round derives partial.
func closedRound(t *testing.T, gdb *gorm.DB, accountID uint64, region string, complete bool) uint64 {
	t.Helper()
	var acc models.CloudAccount
	require.NoError(t, gdb.Unscoped().First(&acc, accountID).Error)
	version, attempt := int16(1), int64(1)
	now := time.Now()
	planned := models.StringArray{"instance/region/" + region + "/" + region}
	reason := runs.CloseCompleted
	base := func(row models.AssetsSyncRun) models.AssetsSyncRun {
		row.CloudAccountID, row.Provider, row.ScopeRevision, row.Trigger, row.RoundVersion = acc.ID, acc.Provider, acc.ScopeRevision, "cron", &version
		row.StartedAt, row.FinishedAt = now, &now
		return row
	}
	head := base(models.AssetsSyncRun{LocationType: "global", Location: "global", ResourceType: "planning", Status: "success",
		PlannedUnits: &planned, ClosedAt: &now, CloseReason: &reason})
	require.NoError(t, gdb.Create(&head).Error)
	if complete {
		child := base(models.AssetsSyncRun{ResourceType: "instance", LocationType: "region", Location: region, Region: region,
			Status: "success", ParentRunID: &head.ID, Attempt: &attempt, ItemsSeen: 1})
		require.NoError(t, gdb.Create(&child).Error)
	}
	return head.ID
}

// find reports whether the family detail admits key under g (live rows only).
func find(t *testing.T, repo *query.Repo, g scope.Grants, family, key string) bool {
	t.Helper()
	ctx := context.Background()
	var err error
	switch family {
	case "instance":
		_, err = repo.FindInstance(ctx, g, key, false)
	case "vpc":
		_, err = repo.FindVPC(ctx, g, key, false)
	case "subnet":
		_, err = repo.FindSubnet(ctx, g, key, false)
	case "firewall":
		_, err = repo.FindFirewall(ctx, g, key, false)
	case "database":
		_, err = repo.FindDatabase(ctx, g, key, false)
	default:
		t.Fatalf("unknown family %q", family)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false
	}
	require.NoError(t, err, key)
	return true
}

// expectTiles is the counts and tag-gaps oracle. It shares no code with the
// overview read: it loads every live row of live accounts in plain SQL,
// keeps a row when its family detail admits it under g, and groups in Go.
func expectTiles(t *testing.T, gdb *gorm.DB, g scope.Grants, provider string) ([]overview.CountRow, []overview.TagGapRow) {
	t.Helper()
	repo := query.NewRepo(gdb)
	counts := []overview.CountRow{}
	gaps := []overview.TagGapRow{}
	for _, family := range query.PublicFamilies {
		for _, p := range providers {
			if provider != "" && p != provider {
				continue
			}
			table, ok := unitspec.TableOf(p, family)
			require.True(t, ok)
			supported := resource.Capability(p, family) == resource.TagSupported
			evidence := "false AS unobserved, false AS untagged"
			if supported {
				evidence = "t.tags_observed_at IS NULL AS unobserved, (t.tags_observed_at IS NOT NULL AND t.tags = '{}'::jsonb) AS untagged"
			}
			var rows []struct {
				ID         uint64
				Region     string
				Unobserved bool
				Untagged   bool
			}
			require.NoError(t, gdb.Raw(fmt.Sprintf(`SELECT t.id, t.region, %s FROM %s t
JOIN cloud_accounts a ON a.id = t.cloud_account_id AND a.deleted_at IS NULL WHERE t.deleted_at IS NULL`, evidence, table)).Scan(&rows).Error)
			byRegion := map[string]int64{}
			var live, unknown, untagged int64
			for _, r := range rows {
				if !find(t, repo, g, family, resource.AssetKey{Provider: p, Family: family, ID: r.ID}.String()) {
					continue
				}
				byRegion[r.Region]++
				live++
				if r.Unobserved {
					unknown++
				}
				if r.Untagged {
					untagged++
				}
			}
			if live == 0 {
				continue
			}
			regions := make([]string, 0, len(byRegion))
			for region := range byRegion {
				regions = append(regions, region)
			}
			slices.Sort(regions)
			for _, region := range regions {
				counts = append(counts, overview.CountRow{Family: family, Provider: p, Region: region, Live: byRegion[region]})
			}
			gap := overview.TagGapRow{Family: family, Provider: p, Capability: string(resource.Capability(p, family)), Live: live}
			if supported {
				gap.Unknown, gap.Untagged = &unknown, &untagged
			}
			gaps = append(gaps, gap)
		}
	}
	return counts, gaps
}

// expectRecent is the recent-changes oracle: the newest ten readable IDs of
// [asOf − 24h, asOf] and the per-kind tally of every readable row in it.
func expectRecent(t *testing.T, w *historyworld.World, g scope.Grants, provider string, asOf time.Time) ([]uint64, map[string]int64) {
	t.Helper()
	until := asOf.UTC().Truncate(time.Microsecond)
	since := until.Add(-24 * time.Hour)
	f := history.ListFilter{SinceRaw: &since, UntilRaw: &until, Provider: provider, Direction: history.DirectionOlder, Size: 10}
	all := historyworld.Oracle(t, w, g, f, asOf)
	byKind := map[string]int64{"first_seen": 0, "updated": 0, "missing_sweep": 0, "reappeared": 0, "scope_removed": 0}
	if len(all) > 0 {
		var kinds []string
		require.NoError(t, w.DB.Raw("SELECT kind FROM assets_changes WHERE id IN ?", all).Scan(&kinds).Error)
		require.Len(t, kinds, len(all))
		for _, k := range kinds {
			byKind[k]++
		}
	}
	return all[:min(10, len(all))], byKind
}

// liveAccounts counts the live accounts among ids (all live accounts when
// ids is nil), optionally of one provider, in plain SQL.
func liveAccounts(t *testing.T, gdb *gorm.DB, ids []uint64, provider string) int64 {
	t.Helper()
	q := gdb.Model(&models.CloudAccount{})
	if ids != nil {
		q = q.Where("id IN ?", ids)
	}
	if provider != "" {
		q = q.Where("provider = ?", provider)
	}
	var n int64
	require.NoError(t, q.Count(&n).Error)
	return n
}

func itemIDs(items []history.ChangeItem) []uint64 {
	out := make([]uint64, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

func buckets(s *runs.RoundSummary) map[string]int64 {
	if s == nil {
		return nil
	}
	return map[string]int64{"accounts": s.Accounts, "missing": s.Missing, "legacy": s.Legacy, "prior_revision": s.PriorRevision,
		"failed": s.Failed, "partial": s.Partial, "running": s.Running, "complete": s.Complete}
}

func wantBuckets(m map[string]int64) map[string]int64 {
	out := map[string]int64{"accounts": 0, "missing": 0, "legacy": 0, "prior_revision": 0, "failed": 0, "partial": 0, "running": 0, "complete": 0}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ---- snapshot tests ----

// accountsProbe decorates Deps.Accounts: after the inner read it checks the
// transaction mode and, once, runs commit from another connection.
type accountsProbe struct {
	t      *testing.T
	inner  *overview.Repo
	commit func(tx *gorm.DB)
	done   bool
	calls  int
}

func (p *accountsProbe) ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error) {
	n, err := p.inner.ReadAccountsTx(ctx, tx, g, provider)
	p.calls++
	var iso, ro string
	require.NoError(p.t, tx.Raw("SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')").Row().Scan(&iso, &ro))
	require.Equal(p.t, "repeatable read", iso)
	require.Equal(p.t, "on", ro)
	if !p.done {
		p.done = true
		p.commit(tx)
	}
	return n, err
}

func newService(gdb *gorm.DB, accounts overview.Deps) *overview.Service {
	hist := history.NewRepo(gdb)
	accounts.Snapshot = hist
	accounts.Counts = query.NewRepo(gdb)
	accounts.Rounds = runs.NewRepo(gdb)
	accounts.History = hist
	accounts.Facts = history.FactsConfig{RecordingEnabled: true, RetentionDays: 180}
	return overview.NewService(accounts)
}

func TestOverviewSnapshot(t *testing.T) {
	w := historyworld.Build(t)
	closedRound(t, w.DB, w.A.ID, "eu-west-1", false) // A is partial
	now := time.Now()
	webA := w.Asset(t, w.A.ID, "web-a-instance-1")
	dbA := w.Asset(t, w.A.ID, "db-a-database-1")
	webL := w.Asset(t, w.L.ID, "web-l-instance-1")
	addChange(t, w, webA, "updated", now.Add(-3*time.Hour))
	addChange(t, w, dbA, "updated", now.Add(-4*time.Hour))
	addChange(t, w, webL, "reappeared", now.Add(-5*time.Hour))

	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: allFamilies}}}
	ctx := scope.WithGrants(context.Background(), g)
	session, logs := captured(w.DB)

	// Pre-written expected values of the first read.
	counts1, gaps1 := expectTiles(t, w.DB, g, "")
	recent1, byKind1 := expectRecent(t, w, g, "", time.Now())
	require.Len(t, recent1, 3)
	require.EqualValues(t, 2, byKind1["updated"])
	require.EqualValues(t, 1, byKind1["reappeared"])

	var backdated models.AssetsChange
	var newAccount *models.CloudAccount
	probe := &accountsProbe{t: t, inner: overview.NewRepo(session)}
	probe.commit = func(tx *gorm.DB) {
		var txNow time.Time
		require.NoError(t, tx.Raw("SELECT now()").Scan(&txNow).Error)
		// Every write below commits on another connection of the pool.
		seedAsset(t, w, w.A, "instance", "late-a-instance", "eu-west-1", "{}")
		backdated = addChange(t, w, webA, "updated", txNow.Add(-time.Hour))
		closedRound(t, w.DB, w.A.ID, "eu-west-1", true)
		newAccount = w.AddAccount(t, "aws", "ap-northeast-1")
		seedAsset(t, w, newAccount, "instance", "late-n-instance", "ap-northeast-1", `{"env":"prod"}`)
	}
	svc := newService(session, overview.Deps{Accounts: probe})

	logs.take()
	first, err := svc.Get(ctx, overview.Query{}, bothCodes)
	require.NoError(t, err)
	sqls := logs.take()
	require.NotEmpty(t, sqls)
	require.Contains(t, sqls[0], "clock_timestamp()", "the clock is the first statement")
	require.Contains(t, sqls[1], "SET LOCAL jit = off")
	require.Equal(t, 1, countContaining(sqls, "clock_timestamp()"), "one clock per Get")
	require.Equal(t, 1, countContaining(sqls, "SET LOCAL"), "one SET LOCAL per Get")

	require.Equal(t, "inline", first.CountsMode)
	require.Equal(t, counts1, first.Counts)
	require.Equal(t, gaps1, first.TagGaps)
	require.EqualValues(t, 4, first.Accounts.InReadScope)
	require.NotNil(t, first.Sync)
	require.EqualValues(t, 4, first.Sync.WholeAccountAccounts)
	require.Equal(t, wantBuckets(map[string]int64{"accounts": 4, "partial": 1, "missing": 3}), buckets(first.Sync.Summary))
	require.Equal(t, recent1, itemIDs(first.RecentChanges.Items))
	require.Equal(t, byKind1, first.RecentChanges.ByKind)
	require.True(t, time.Time(first.AsOf).Equal(first.Sync.Summary.AsOf))

	// The writes committed: the oracle now sees them.
	counts2, gaps2 := expectTiles(t, w.DB, g, "")
	require.NotEqual(t, counts1, counts2)
	require.Contains(t, counts2, overview.CountRow{Family: "instance", Provider: "aws", Region: "ap-northeast-1", Live: 1})
	recent2 := append([]uint64{backdated.ID}, recent1...)
	byKind2 := map[string]int64{}
	for k, v := range byKind1 {
		byKind2[k] = v
	}
	byKind2["updated"]++

	second, err := svc.Get(ctx, overview.Query{}, bothCodes)
	require.NoError(t, err)
	require.Equal(t, 2, probe.calls)
	require.Equal(t, counts2, second.Counts)
	require.Equal(t, gaps2, second.TagGaps)
	require.EqualValues(t, 5, second.Accounts.InReadScope)
	require.EqualValues(t, 5, second.Sync.WholeAccountAccounts)
	require.Equal(t, wantBuckets(map[string]int64{"accounts": 5, "complete": 1, "missing": 4}), buckets(second.Sync.Summary))
	require.Equal(t, recent2, itemIDs(second.RecentChanges.Items))
	require.Equal(t, byKind2, second.RecentChanges.ByKind)
	require.NotNil(t, newAccount)
}

// TestOverviewSystemHidesDeletedAccount: under System() nothing of the
// soft-deleted account C appears in any tile, although C still has live
// rows, a recent change and a complete round.
func TestOverviewSystemHidesDeletedAccount(t *testing.T) {
	w := historyworld.Build(t)
	now := time.Now()
	cAsset := w.Asset(t, w.C.ID, "web-c-instance-1")
	cChange := addChange(t, w, cAsset, "updated", now.Add(-2*time.Hour))
	aChange := addChange(t, w, w.Asset(t, w.A.ID, "web-a-instance-1"), "updated", now.Add(-3*time.Hour))
	closedRound(t, w.DB, w.C.ID, "eu-west-1", true)
	closedRound(t, w.DB, w.A.ID, "eu-west-1", true)
	var cLive int64
	require.NoError(t, w.DB.Raw("SELECT count(*) FROM aws_instances WHERE cloud_account_id = ? AND deleted_at IS NULL", w.C.ID).Scan(&cLive).Error)
	require.Positive(t, cLive, "C keeps live rows")

	ctx := scope.WithGrants(context.Background(), scope.System())
	resp, err := newService(w.DB, overview.Deps{Accounts: overview.NewRepo(w.DB)}).Get(ctx, overview.Query{}, bothCodes)
	require.NoError(t, err)

	counts, gaps := expectTiles(t, w.DB, scope.System(), "")
	require.Equal(t, counts, resp.Counts)
	require.Equal(t, gaps, resp.TagGaps)
	// The C rows share A's and B's regions; the AWS instance totals equal
	// A and B alone.
	var awsLive int64
	for _, c := range resp.Counts {
		if c.Family == "instance" && c.Provider == "aws" {
			awsLive += c.Live
		}
	}
	var abLive int64
	require.NoError(t, w.DB.Raw("SELECT count(*) FROM aws_instances WHERE cloud_account_id IN ? AND deleted_at IS NULL", []uint64{w.A.ID, w.B.ID}).Scan(&abLive).Error)
	require.Equal(t, abLive, awsLive)

	require.Equal(t, liveAccounts(t, w.DB, nil, ""), resp.Accounts.InReadScope)
	require.EqualValues(t, 4, resp.Accounts.InReadScope)
	require.NotNil(t, resp.Sync)
	require.Equal(t, wantBuckets(map[string]int64{"accounts": 4, "complete": 1, "missing": 3}), buckets(resp.Sync.Summary))
	for _, it := range resp.RecentChanges.Items {
		require.NotEqual(t, w.C.ID, it.CloudAccountID, "change %d", it.ID)
	}
	ids := itemIDs(resp.RecentChanges.Items)
	require.Contains(t, ids, aChange.ID, "positive control")
	require.NotContains(t, ids, cChange.ID)
	require.Equal(t, int64(1), resp.RecentChanges.ByKind["updated"])
}
