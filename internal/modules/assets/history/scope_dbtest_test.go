//go:build dbtest

package history_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

func TestChangeListEqualsOracle(t *testing.T) {
	w := historyworld.Build(t)
	for _, c := range w.Matrix() {
		t.Run(c.Name, func(t *testing.T) {
			f := w.Window(7)
			f.Family = c.Family
			pages := walk(t, w, c.Grants, f, c.Name)
			denied := c.Name == "none" || c.Name == "action-only" || c.Name == "irrelevant family"
			require.Equal(t, denied, len(pages[0]) == 0, "only the denying shapes read nothing")
			t.Logf("%s: %d pages", c.Name, len(pages))
		})
	}
}

func TestChangeListHidesDeletedAccount(t *testing.T) {
	w := historyworld.Build(t)
	var stored int64
	require.NoError(t, w.DB.Raw("SELECT count(*) FROM assets_changes WHERE cloud_account_id = ? AND observed_at BETWEEN ? AND ?", w.C.ID, w.Since, w.Until).Scan(&stored).Error)
	require.Positive(t, stored, "the deleted account has rows inside the window")
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.C.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}}}}
	for name, g := range map[string]scope.Grants{"system": scope.System(), "whole C": whole} {
		t.Run(name, func(t *testing.T) {
			for _, p := range walk(t, w, g, w.Window(100), name) {
				for _, id := range p {
					require.NotEqual(t, w.C.ID, w.Changes[id].CloudAccountID)
				}
			}
			f := w.Window(100)
			f.AccountID = w.C.ID
			page, _ := list(t, w.DB, g, f)
			require.Empty(t, page.Rows)
			require.False(t, page.HasOlder || page.HasNewer)
		})
	}
}

func TestChangeListFollowsCurrentRowVisibility(t *testing.T) {
	w := historyworld.Build(t)
	target := w.Asset(t, w.A.ID, "web-a-instance-1")
	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance}, TagExact: map[string]string{"env": "prod"}}}}
	f := w.Window(100)
	f.Family = "instance"
	rowsOf := func() []uint64 {
		var out []uint64
		for _, p := range walk(t, w, g, f, "tag grant") {
			for _, id := range p {
				if w.Changes[id].AssetRowID == target.ID {
					out = append(out, id)
				}
			}
		}
		return out
	}
	before := rowsOf()
	require.NotEmpty(t, before, "the tagged instance is readable")
	require.NoError(t, w.DB.Exec(`UPDATE aws_instances SET tags = '{"env":"dev"}' WHERE id = ?`, target.ID).Error)
	require.Empty(t, rowsOf(), "its history follows the current tags")
	require.NoError(t, w.DB.Exec(`UPDATE aws_instances SET tags = '{"env":"prod"}' WHERE id = ?`, target.ID).Error)
	require.Equal(t, before, rowsOf())
}

// historyTables are the names no statement may mention when the scope
// leaves no branch.
func historyTables() []string {
	return append([]string{"assets_changes", "cloud_accounts", "assets_sync_units"}, unitspec.Tables()...)
}

func TestChangeListDenialRunsNoDataStatement(t *testing.T) {
	w := historyworld.Build(t)
	session, logs := captured(w.DB)
	cases := []struct {
		name   string
		grants scope.Grants
		family string
	}{
		{"zero grants", scope.Grants{}, ""},
		{"action-only", scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 1, AllAccounts: true, Action: scope.ActionManage}}}, ""},
		{"irrelevant family", scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyDatabase}}}}, "vpc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logs.take()
			f := w.Window(7)
			f.Family = c.family
			page, _ := list(t, session, c.grants, f)
			require.Empty(t, page.Rows)
			sqls := logs.take()
			require.NotEmpty(t, sqls, "the transaction statements were captured")
			require.Empty(t, naming(sqls, historyTables()...), "no data statement runs")
		})
	}
	t.Run("positive control", func(t *testing.T) {
		logs.take()
		page, _ := list(t, session, scope.System(), w.Window(7))
		require.NotEmpty(t, page.Rows)
		require.NotEmpty(t, naming(logs.take(), "assets_changes"))
	})
}

func familyTables(families ...string) []string {
	var out []string
	for _, p := range []string{"aws", "aliyun", "gcp"} {
		for _, f := range families {
			table, _ := unitspec.TableOf(p, f)
			out = append(out, table)
		}
	}
	return out
}

func TestChangeListSkipsOutOfScopeFamilies(t *testing.T) {
	w := historyworld.Build(t)
	session, logs := captured(w.DB)
	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}}}
	f := w.Window(7)
	page, _ := list(t, session, g, f)
	require.NotEmpty(t, page.Rows)
	f.Cursor = tupleOf(page.Rows[len(page.Rows)-1])
	_, _ = list(t, session, g, f)
	sqls := logs.take()
	require.NotEmpty(t, naming(sqls, familyTables("instance")...))
	require.Empty(t, naming(sqls, familyTables("vpc", "subnet", "firewall", "database")...))
}

// planNode is one node of an EXPLAIN (FORMAT JSON) tree.
type planNode struct {
	NodeType     string     `json:"Node Type"`
	RelationName string     `json:"Relation Name"`
	Filter       string     `json:"Filter"`
	IndexCond    string     `json:"Index Cond"`
	JoinFilter   string     `json:"Join Filter"`
	HashCond     string     `json:"Hash Cond"`
	Plans        []planNode `json:"Plans"`
}

func (n planNode) conditions() string {
	return strings.Join([]string{n.Filter, n.IndexCond, n.JoinFilter, n.HashCond}, " | ")
}

// checkScopedScans walks the plan: every scan of a table in scoped lies, for
// every Limit above it, under a node at or below that Limit whose
// conditions match the table's scope condition. It returns the number of
// checked scans per table.
func checkScopedScans(t *testing.T, root planNode, scoped map[string]*regexp.Regexp, label string) map[string]int {
	t.Helper()
	seen := map[string]int{}
	var visit func(n planNode, path []planNode)
	visit = func(n planNode, path []planNode) {
		path = append(path, n)
		if cond, ok := scoped[n.RelationName]; ok {
			seen[n.RelationName]++
			for i, p := range path {
				if p.NodeType != "Limit" {
					continue
				}
				carried := false
				for _, below := range path[i:] {
					if cond.MatchString(below.conditions()) {
						carried = true
						break
					}
				}
				require.True(t, carried, "%s: the scan of %s under a Limit carries no scope condition %s", label, n.RelationName, cond)
			}
		}
		for _, c := range n.Plans {
			visit(c, path)
		}
	}
	visit(root, nil)
	return seen
}

func explain(t *testing.T, w *historyworld.World, sql string) planNode {
	t.Helper()
	var raw string
	require.NoError(t, w.DB.Raw("EXPLAIN (FORMAT JSON) "+sql).Row().Scan(&raw))
	var out []struct {
		Plan planNode `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	require.Len(t, out, 1)
	return out[0].Plan
}

func TestChangeListPlanScopesEveryBranch(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"eu-west-1"}, TagExact: map[string]string{"env": "prod"}},
		{PolicyID: 2, AccountID: w.B.ID, Families: []scope.Family{scope.FamilyNetwork}},
	}}
	instance := regexp.MustCompile(`eu-west-1.*@>|@>.*eu-west-1`)
	network := regexp.MustCompile(fmt.Sprintf(`cloud_account_id = '?%d\b`, w.B.ID))
	scoped := map[string]*regexp.Regexp{}
	for _, table := range familyTables("instance") {
		scoped[table] = instance
	}
	for _, table := range familyTables("vpc", "subnet") {
		scoped[table] = network
	}
	session, logs := captured(w.DB)
	data := func() []string { return naming(logs.take(), "assets_changes") }

	logs.take()
	f := w.Window(3)
	first, _ := list(t, session, g, f)
	require.NotEmpty(t, first.Rows)
	seek := data()
	require.Len(t, seek, 1, "a first page runs the seek only")

	f.Cursor = tupleOf(first.Rows[len(first.Rows)-1])
	_, _ = list(t, session, g, f)
	paged := data()
	require.Len(t, paged, 2, "a cursor page runs the seek and the probe")

	for i, sql := range append(seek, paged...) {
		label := []string{"first page", "cursor page", "probe"}[i]
		seen := checkScopedScans(t, explain(t, w, sql), scoped, label)
		for _, table := range []string{"aws_instances", "aws_vpcs", "aws_subnets"} {
			require.Positive(t, seen[table], "%s: %s is scanned", label, table)
		}
		for _, table := range familyTables("firewall", "database") {
			require.Zero(t, seen[table], "%s: %s is outside the scope", label, table)
		}
	}
}

func TestChangeListForeignAccountFilterEqualsAbsent(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}}}}
	own := w.Window(7)
	own.AccountID = w.A.ID
	ownPage, _ := list(t, w.DB, g, own)
	require.NotEmpty(t, ownPage.Rows, "the own account is a positive control")
	cursor := tupleOf(ownPage.Rows[len(ownPage.Rows)-1])
	for _, id := range []uint64{w.B.ID, w.C.ID, 999999} {
		for _, c := range []*history.Cursor{nil, cursor} {
			f := w.Window(7)
			f.AccountID, f.Cursor = id, c
			page, _ := list(t, w.DB, g, f)
			require.Equal(t, history.ChangePage{Rows: []history.ChangeRow{}, Seek: c}, page, "account %d", id)
		}
	}
}

func TestChangeListAccountAndProviderNarrow(t *testing.T) {
	w := historyworld.Build(t)
	families := []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	g := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.A.ID, Families: families}, {PolicyID: 2, AccountID: w.B.ID, Families: families}}}
	f := w.Window(7)
	f.AccountID = w.A.ID
	pages := walk(t, w, g, f, "account A")
	tie := 0
	for _, p := range pages {
		for _, id := range p {
			require.Equal(t, w.A.ID, w.Changes[id].CloudAccountID)
			if w.Changes[id].ObservedAt.Equal(w.Tie) {
				tie++
			}
		}
	}
	require.Equal(t, 14, tie, "the A rows of the tie block, interleaved with B rows, all appear")

	f = w.Window(7)
	f.Provider = "gcp"
	pages = walk(t, w, scope.System(), f, "provider gcp")
	require.NotEmpty(t, pages[0])
	for _, p := range pages {
		for _, id := range p {
			require.Equal(t, "gcp", w.Changes[id].Provider)
		}
	}
}

func TestChangeListFilterControls(t *testing.T) {
	w := historyworld.Build(t)
	tagged := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}, TagExact: map[string]string{"env": "prod"}}}}
	instanceOnly := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}}}}
	global := ""
	type control struct {
		grants scope.Grants
		set    func(*history.ListFilter)
	}
	cases := []struct {
		name     string
		positive control
		negative *control
		each     func(id uint64) bool
	}{
		{
			name:     "several kinds",
			positive: control{scope.System(), func(f *history.ListFilter) { f.Kinds = []string{"missing_sweep", "reappeared"} }},
			negative: &control{scope.System(), func(f *history.ListFilter) {
				f.Kinds = []string{"missing_sweep", "reappeared"}
				f.Family = "firewall"
				f.Provider = "aliyun"
				f.Region = ptr("cn-hangzhou")
			}},
			each: func(id uint64) bool {
				k := w.Changes[id].Kind
				return k == "missing_sweep" || k == "reappeared"
			},
		},
		{
			name:     "field status",
			positive: control{scope.System(), func(f *history.ListFilter) { f.Family, f.Field = "instance", "status" }},
			negative: &control{scope.System(), func(f *history.ListFilter) { f.Family, f.Field = "database", "publicly_accessible" }},
			each: func(id uint64) bool {
				c := w.Changes[id]
				return c.Family == "instance" && c.Kind == "updated" && len(c.ChangedFields) == 1 && c.ChangedFields[0] == "status"
			},
		},
		{
			name:     "region global",
			positive: control{scope.System(), func(f *history.ListFilter) { f.Region = &global }},
			negative: &control{scope.System(), func(f *history.ListFilter) { f.Region = &global; f.Family = "instance" }},
			each: func(id uint64) bool {
				c := w.Changes[id]
				return c.Provider == "gcp" && c.Region == "" && (c.Family == "vpc" || c.Family == "firewall")
			},
		},
		{
			name:     "source scope_change",
			positive: control{scope.System(), func(f *history.ListFilter) { f.Source = "scope_change" }},
			negative: &control{tagged, func(f *history.ListFilter) { f.Source = "scope_change" }},
			each:     func(id uint64) bool { return w.Changes[id].Source == "scope_change" },
		},
		{
			name:     "family subnet",
			positive: control{scope.System(), func(f *history.ListFilter) { f.Family = "subnet" }},
			negative: &control{instanceOnly, func(f *history.ListFilter) { f.Family = "subnet" }},
			each:     func(id uint64) bool { return w.Changes[id].Family == "subnet" },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := w.Window(100)
			c.positive.set(&f)
			got := walk(t, w, c.positive.grants, f, c.name)
			require.NotEmpty(t, got[0], "positive control")
			for _, p := range got {
				for _, id := range p {
					require.True(t, c.each(id), "row %d", id)
				}
			}
			n := w.Window(100)
			c.negative.set(&n)
			page, _ := list(t, w.DB, c.negative.grants, n)
			require.Empty(t, page.Rows, "negative control")
			require.Empty(t, historyworld.Oracle(t, w, c.negative.grants, n, time.Now()), "the oracle agrees")
		})
	}

	t.Run("family subnet never leaks colliding vpc rows", func(t *testing.T) {
		f := w.Window(100)
		f.Family = "subnet"
		subnets := map[uint64]bool{}
		for _, p := range walk(t, w, scope.System(), f, "subnet") {
			for _, id := range p {
				subnets[w.Changes[id].AssetRowID] = true
			}
		}
		collided := false
		for _, c := range w.Changes {
			if c.Family == "vpc" && subnets[c.AssetRowID] {
				collided = true
			}
		}
		require.True(t, collided, "a VPC change row shares a returned subnet's row ID")
	})

	t.Run("account deletion rows never match", func(t *testing.T) {
		var stored int64
		require.NoError(t, w.DB.Raw("SELECT count(*) FROM assets_changes WHERE kind = 'account_deleted' AND source = 'account_delete'").Scan(&stored).Error)
		require.Positive(t, stored)
		for _, set := range []func(*history.ListFilter){
			func(f *history.ListFilter) { f.Kinds = []string{"account_deleted"} },
			func(f *history.ListFilter) { f.Source = "account_delete" },
		} {
			f := w.Window(100)
			set(&f)
			page, _ := list(t, w.DB, scope.System(), f)
			require.Empty(t, page.Rows)
			require.False(t, page.HasOlder || page.HasNewer)
		}
	})
}

func ptr(s string) *string { return &s }
