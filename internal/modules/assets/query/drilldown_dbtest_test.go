//go:build dbtest

package query_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/relworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// drillTarget is the target list family of each drillable group.
var drillTarget = map[string]string{
	"R1.rev": "instance", "R2.rev": "instance", "R3.rev": "instance",
	"R5.rev": "database", "R6.rev": "database", "R7.rev": "database",
	"R9.rev": "subnet", "R8.rev": "firewall",
	"R3.declared": "firewall", "R3.service_accounts": "firewall",
}

// relatedFilter parses a drill-down the way the services do.
func relatedFilter(t *testing.T, sourceKey, group string) *query.RelatedFilter {
	t.Helper()
	rf, err := query.ParseRelationParams(&sourceKey, &group, drillTarget[group])
	require.NoError(t, err, "%s %s", group, sourceKey)
	require.NotNil(t, rf)
	return rf
}

// listPage reads one page of the target list of f.Related.
func listPage(t *testing.T, db *gorm.DB, g scope.Grants, f query.Filter) ([]string, int64) {
	t.Helper()
	ctx, repo := context.Background(), query.NewRepo(db)
	var keys []string
	var total int64
	var err error
	switch f.Related.Group.Target {
	case "instance":
		var rows []query.Instance
		rows, total, err = repo.ListInstances(ctx, g, f)
		for _, r := range rows {
			keys = append(keys, r.AssetKey)
		}
	case "database":
		var rows []query.Database
		rows, total, err = repo.ListDatabases(ctx, g, f)
		for _, r := range rows {
			keys = append(keys, r.AssetKey)
		}
	case "subnet":
		var rows []query.Subnet
		rows, total, err = repo.ListSubnets(ctx, g, f)
		for _, r := range rows {
			keys = append(keys, r.AssetKey)
		}
	case "firewall":
		var rows []query.Firewall
		rows, total, err = repo.ListFirewalls(ctx, g, f)
		for _, r := range rows {
			keys = append(keys, r.AssetKey)
		}
	default:
		t.Fatalf("no list for %q", f.Related.Group.Target)
	}
	require.NoError(t, err)
	if keys == nil {
		keys = []string{}
	}
	return keys, total
}

// listAll pages through the drill-down with the given page size and
// returns every key in list order, plus the total of each page.
func listAll(t *testing.T, db *gorm.DB, g scope.Grants, f query.Filter, size int) ([]string, int64) {
	t.Helper()
	var all []string
	var total int64 = -1
	for page := 1; ; page++ {
		f.Page, f.Size = page, size
		keys, tot := listPage(t, db, g, f)
		if total >= 0 {
			require.Equal(t, total, tot, "total is stable across pages")
		}
		total = tot
		all = append(all, keys...)
		if len(keys) < size {
			break
		}
	}
	return all, total
}

func sortedCopy(keys []string) []string {
	out := slices.Clone(keys)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return out
}

func requireDistinct(t *testing.T, keys []string, label string) {
	t.Helper()
	seen := map[string]bool{}
	for _, k := range keys {
		require.False(t, seen[k], "%s: %s listed twice", label, k)
		seen[k] = true
	}
}

// relatedTotal returns the Related card's total of group on sourceKey.
func relatedTotal(t *testing.T, db *gorm.DB, g scope.Grants, sourceKey, group string) int64 {
	t.Helper()
	_, groups, err := runRelated(db, g, familyOf(t, sourceKey), sourceKey)
	require.NoError(t, err)
	grp := groupOf(t, groups, group)
	require.NotNil(t, grp.Total, "%s on %s has a total", group, sourceKey)
	return *grp.Total
}

func TestDrillDownTotalsEqualGroup(t *testing.T) {
	w := relworld.New(t)
	type run struct{ grant, group, source string }
	var runs []run
	for _, b := range relworld.Boundaries() {
		runs = append(runs, run{"all", b.Group, b.Source21})
		if b.Provider == "aws" {
			runs = append(runs, run{"a-conditional-reverse", b.Group, b.Source21})
		}
	}
	runs = append(runs, run{"a-conditional-reverse", "R1.rev", "aw-v21c"}, run{"a-conditional-reverse", "R3.rev", "aw-f21c"})
	for _, r := range runs {
		t.Run(r.grant+"/"+r.group+"/"+r.source, func(t *testing.T) {
			g := w.Grants(r.grant)
			key := w.Key(t, r.source)
			want := w.Members(t, r.group, key, g)
			require.NotEmpty(t, want)
			keys, total := listAll(t, w.DB, g, query.Filter{Related: relatedFilter(t, key, r.group)}, 7)
			require.Equal(t, int64(len(want)), total, "list total equals the oracle")
			require.Equal(t, relatedTotal(t, w.DB, g, key, r.group), total, "list total equals the Related total")
			requireDistinct(t, keys, r.source)
			require.Equal(t, sortedCopy(want), sortedCopy(keys), "pages yield exactly the members: %v", w.Names(keys))
		})
	}
	// B's sg-shared yields only B's instance, never A's or D's.
	keys, total := listAll(t, w.DB, w.Grants("all"), query.Filter{Related: relatedFilter(t, w.Key(t, "aw-sgsh-b"), "R3.rev")}, 20)
	require.Equal(t, []string{w.Key(t, "aw-ish-b")}, keys)
	require.EqualValues(t, 1, total)
}

// regionOf reads a seeded row's region.
func regionOf(t *testing.T, w *relworld.World, key string) string {
	t.Helper()
	k, err := resource.ParseAssetKey(key, familyOf(t, key))
	require.NoError(t, err)
	var region string
	require.NoError(t, w.DB.Raw("SELECT region FROM "+relworld.TableOf(k.Provider, k.Family)+" WHERE id = ?", k.ID).Scan(&region).Error)
	return region
}

func filterKeys(keys []string, keep func(string) bool) []string {
	out := []string{}
	for _, k := range keys {
		if keep(k) {
			out = append(out, k)
		}
	}
	return out
}

func TestDrillDownCombinesFilters(t *testing.T) {
	w := relworld.New(t)
	gnet := relworld.NetRef("gcp", "gc-v21")
	// GCP members span regions: the network is global.
	for _, n := range []string{"gc-v21-r2a", "gc-v21-r2b"} {
		w.Add(t, "instance", relworld.R{Acct: "G", Region: relworld.GCPR2, Name: n, NICs: []relworld.NIC{{Network: gnet}}})
	}
	// Deleted matches on the drilled networks.
	delI := w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-v21-idel", Net: relworld.NetRef("aws", "aw-v21"), Deleted: true})
	delD := w.Add(t, "database", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-v21-ddel", Net: relworld.NetRef("aws", "aw-v21"), Deleted: true})
	all := w.Grants("all")
	ctxKey := func(name string) string { return w.Key(t, name) }

	t.Run("region", func(t *testing.T) {
		key := ctxKey("gc-v21")
		members := w.Members(t, "R1.rev", key, all)
		for _, region := range []string{relworld.GCPR1, relworld.GCPR2} {
			want := filterKeys(members, func(k string) bool { return regionOf(t, w, k) == region })
			require.NotEmpty(t, want)
			require.Less(t, len(want), len(members))
			keys, total := listAll(t, w.DB, all, query.Filter{Region: region, Related: relatedFilter(t, key, "R1.rev")}, 20)
			require.Equal(t, sortedCopy(want), sortedCopy(keys), region)
			require.EqualValues(t, len(want), total, region)
		}
	})

	t.Run("q", func(t *testing.T) {
		for _, c := range []struct{ source, group, q string }{
			{"aw-v21", "R1.rev", "V21-I0"},
			{"al-v21", "R5.rev", "d1"},
			{"gc-v21", "R9.rev", "s2"},
			{"aw-v21", "R8.rev", "f0"},
		} {
			key := ctxKey(c.source)
			members := w.Members(t, c.group, key, all)
			names := w.Names(members)
			var want []string
			for i, k := range members {
				if strings.Contains(strings.ToLower(names[i]), strings.ToLower(c.q)) {
					want = append(want, k)
				}
			}
			require.NotEmpty(t, want, c)
			require.Less(t, len(want), len(members), c)
			keys, total := listAll(t, w.DB, all, query.Filter{Q: c.q, Related: relatedFilter(t, key, c.group)}, 20)
			require.Equal(t, sortedCopy(want), sortedCopy(keys), "%v: %v", c, w.Names(keys))
			require.EqualValues(t, len(want), total, c)
		}
	})

	t.Run("conflicting provider", func(t *testing.T) {
		key := ctxKey("aw-v21")
		for _, p := range []string{"aliyun", "gcp"} {
			keys, total := listPage(t, w.DB, all, query.Filter{Provider: p, Page: 1, Size: 20, Related: relatedFilter(t, key, "R1.rev")})
			require.Empty(t, keys, p)
			require.Zero(t, total, p)
		}
		keys, total := listAll(t, w.DB, all, query.Filter{Provider: "aws", Related: relatedFilter(t, key, "R1.rev")}, 20)
		require.Equal(t, sortedCopy(w.Members(t, "R1.rev", key, all)), sortedCopy(keys))
		require.EqualValues(t, 21, total)
	})

	t.Run("include_deleted ignored", func(t *testing.T) {
		key := ctxKey("aw-v21")
		for _, grant := range []string{"all", "system"} {
			g := w.Grants(grant)
			for group, deleted := range map[string]string{"R1.rev": delI, "R5.rev": delD} {
				want := w.Members(t, group, key, g)
				require.Len(t, want, 21)
				keys, total := listAll(t, w.DB, g, query.Filter{IncludeDeleted: true, Related: relatedFilter(t, key, group)}, 20)
				require.NotContains(t, keys, deleted)
				require.Equal(t, sortedCopy(want), sortedCopy(keys), grant+" "+group)
				require.EqualValues(t, 21, total)
			}
		}
		// Live only is normalized before the target predicate is built: the
		// outer list filter itself keeps deleted rows out.
		db, capture := captureDB(w.DB)
		listPage(t, db, all, query.Filter{IncludeDeleted: true, Page: 1, Size: 20, Related: relatedFilter(t, key, "R1.rev")})
		stmts := targetStatements(capture.take())
		require.Len(t, stmts, 2, "count and page")
		for _, s := range stmts {
			outer := s[strings.LastIndex(s, ") assets WHERE "):]
			require.Contains(t, outer, "TRUE AND deleted_at IS NULL", "outer live filter")
		}
		// Without the drill-down, include_deleted still reveals the row to a
		// whole-account reader.
		var rows []query.Instance
		rows, _, err := query.NewRepo(w.DB).ListInstances(context.Background(), all, query.Filter{IncludeDeleted: true, Q: "aw-v21-idel", Page: 1, Size: 20})
		require.NoError(t, err)
		require.Len(t, rows, 1)
	})

	t.Run("project_id", func(t *testing.T) {
		key := ctxKey("gc-v21")
		members := w.Members(t, "R1.rev", key, all)
		keys, total := listAll(t, w.DB, all, query.Filter{ProjectID: relworld.ProjectG, Related: relatedFilter(t, key, "R1.rev")}, 20)
		require.Equal(t, sortedCopy(members), sortedCopy(keys))
		require.EqualValues(t, len(members), total)
		keys, total = listPage(t, w.DB, all, query.Filter{ProjectID: relworld.ProjectG2, Page: 1, Size: 20, Related: relatedFilter(t, key, "R1.rev")})
		require.Empty(t, keys)
		require.Zero(t, total)

		// A reader without account detail gets the existing empty result,
		// with no statement, though the plain drill-down is not empty.
		limited := w.Grants("gcp-ref-limited")
		plain, plainTotal := listAll(t, w.DB, limited, query.Filter{Related: relatedFilter(t, key, "R1.rev")}, 20)
		require.NotEmpty(t, plain)
		require.EqualValues(t, len(w.Members(t, "R1.rev", key, limited)), plainTotal)
		db, capture := captureDB(w.DB)
		keys, total = listPage(t, db, limited, query.Filter{ProjectID: relworld.ProjectG, Page: 1, Size: 20, Related: relatedFilter(t, key, "R1.rev")})
		require.Empty(t, keys)
		require.Zero(t, total)
		require.Empty(t, assetStatements(capture.take()))
	})

	t.Run("prefix-only shared VPC", func(t *testing.T) {
		// Two networks in G whose references differ only by the project
		// prefix; their public forms are equal for a caller without detail.
		h9 := w.Add(t, "vpc", relworld.R{Acct: "G", Name: "gc-shr-h9", Ref: "projects/host-9/global/networks/shared"})
		h8 := w.Add(t, "vpc", relworld.R{Acct: "G", Name: "gc-shr-h8", Ref: "projects/host-8/global/networks/shared"})
		w.Add(t, "database", relworld.R{Acct: "G", Region: relworld.GCPR1, Name: "gc-shr-db3", Net: "projects/host-9/global/networks/shared"})
		for _, grant := range []string{"all", "gcp-ref-limited"} {
			g := w.Grants(grant)
			for key, want := range map[string]int{h9: 2, h8: 1} {
				members := w.Members(t, "R5.rev", key, g)
				require.Len(t, members, want, grant)
				keys, total := listAll(t, w.DB, g, query.Filter{Related: relatedFilter(t, key, "R5.rev")}, 20)
				require.Equal(t, sortedCopy(members), sortedCopy(keys), grant)
				require.EqualValues(t, want, total, grant)
				require.Equal(t, relatedTotal(t, w.DB, g, key, "R5.rev"), total, grant)
			}
		}
	})
}

// targetStatements returns the drill-down target count and page statements.
func targetStatements(sqls []string) []string {
	var out []string
	for _, s := range sqls {
		if strings.Contains(s, "assets.id IN (SELECT p.id") {
			out = append(out, s)
		}
	}
	return out
}

func TestDrillDownSourceGone(t *testing.T) {
	w := relworld.New(t)
	gone := w.Add(t, "vpc", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-gone-vpc", Ref: "vpc-gone", Deleted: true})
	w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-gone-i1", Net: "vpc-gone"})
	db, capture := captureDB(w.DB)
	empty := func(t *testing.T, g scope.Grants, key, group string) []string {
		t.Helper()
		capture.take()
		keys, total := listPage(t, db, g, query.Filter{Page: 1, Size: 20, Related: relatedFilter(t, key, group)})
		require.Empty(t, keys)
		require.Zero(t, total)
		sqls := capture.take()
		require.Empty(t, targetStatements(sqls), "no target count or page statement")
		return sqls
	}
	all := w.Grants("all")
	t.Run("soft-deleted", func(t *testing.T) { empty(t, all, gone, "R1.rev") })
	t.Run("hidden", func(t *testing.T) {
		// a-read reads A's networks and instances, not B's firewalls.
		empty(t, w.Grants("a-read"), w.Key(t, "aw-sgsh-b"), "R3.rev")
		// The positive control: the same drill-down is not empty under all.
		keys, _ := listPage(t, w.DB, all, query.Filter{Page: 1, Size: 20, Related: relatedFilter(t, w.Key(t, "aw-sgsh-b"), "R3.rev")})
		require.Len(t, keys, 1)
	})
	t.Run("absent", func(t *testing.T) { empty(t, all, "aws:vpc:9223372036854775807", "R1.rev") })
	t.Run("gcp service-account firewall", func(t *testing.T) {
		key := w.Key(t, "gc-tgt-sa")
		empty(t, all, key, "R3.rev")
		// A no-target firewall on the same network drills normally.
		keys, total := listPage(t, w.DB, all, query.Filter{Page: 1, Size: 20, Related: relatedFilter(t, w.Key(t, "gc-tgt-nt"), "R3.rev")})
		require.Equal(t, []string{w.Key(t, "gc-tgt-web")}, keys)
		require.EqualValues(t, 1, total)
	})
	t.Run("zero grants", func(t *testing.T) {
		sqls := empty(t, w.Grants("zero"), w.Key(t, "aw-v21"), "R1.rev")
		require.Empty(t, assetStatements(sqls), "zero grants run no asset statement")
	})
	t.Run("deleted account", func(t *testing.T) {
		for _, grant := range []string{"all", "system"} {
			g := w.Grants(grant)
			// A source in D is gone.
			empty(t, g, w.Key(t, "aw-d-vpc1"), "R1.rev")
			empty(t, g, w.Key(t, "aw-d-sgsh"), "R3.rev")
			// A's sources never return D's rows.
			for _, c := range [][3]string{{"aw-v20", "R1.rev", "aw-d-iv20"}, {"aw-sgsh-a", "R3.rev", "aw-d-ish"}, {"aw-vpc1-r1", "R1.rev", "aw-d-ish"}} {
				keys, total := listAll(t, w.DB, g, query.Filter{Related: relatedFilter(t, w.Key(t, c[0]), c[1])}, 20)
				require.NotContains(t, keys, w.Key(t, c[2]), grant)
				require.Equal(t, sortedCopy(w.Members(t, c[1], w.Key(t, c[0]), g)), sortedCopy(keys), grant+" "+c[0])
				require.EqualValues(t, len(keys), total)
			}
		}
	})
}

func TestDrillDownOneSnapshot(t *testing.T) {
	w := relworld.New(t)
	all := w.Grants("all")
	key := w.Key(t, "aw-v21")
	rf := relatedFilter(t, key, "R1.rev")
	page1 := query.Filter{Page: 1, Size: 20, Related: rf}
	oldPage, oldTotal := listPage(t, w.DB, all, page1)
	require.EqualValues(t, 21, oldTotal)
	require.Len(t, oldPage, 20)
	oldAll, _ := listAll(t, w.DB, all, query.Filter{Related: rf}, 200)
	deleted := oldPage[5]
	deletedID, err := resource.ParseAssetKey(deleted, "instance")
	require.NoError(t, err)

	type stmt struct {
		kind string
		pool gorm.ConnPool
	}
	var seen []stmt
	armed, fired := true, false
	var added []string
	require.NoError(t, w.DB.Callback().Row().After("gorm:row").Register("drilldown:snapshot", func(tx *gorm.DB) {
		if !armed {
			return
		}
		sql := tx.Statement.SQL.String()
		kind := ""
		switch {
		case strings.Contains(sql, "AS target_service_accounts"):
			kind = "source"
		case strings.Contains(sql, "assets.id IN (SELECT p.id") && strings.HasPrefix(sql, "SELECT count(*)"):
			kind = "count"
		case strings.Contains(sql, "assets.id IN (SELECT p.id"):
			kind = "page"
		default:
			return
		}
		seen = append(seen, stmt{kind, tx.Statement.ConnPool})
		if kind != "source" || fired {
			return
		}
		fired = true
		// Commit on a second connection after the source lookup: two new
		// members sorting onto page one and one page-one member deleted.
		armed = false
		net := relworld.NetRef("aws", "aw-v21")
		for _, n := range []string{"aaa-new-1", "aaa-new-2"} {
			added = append(added, w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: n, Net: net}))
		}
		require.NoError(t, w.DB.Exec("UPDATE aws_instances SET deleted_at = now() WHERE id = ?", deletedID.ID).Error)
		armed = true
	}))
	inflight, inflightTotal := listPage(t, w.DB, all, page1)
	armed = false
	require.True(t, fired)
	require.Equal(t, []string{"source", "count", "page"}, []string{seen[0].kind, seen[1].kind, seen[2].kind})
	require.Len(t, seen, 3)
	require.NotNil(t, seen[0].pool)
	require.True(t, seen[0].pool == seen[1].pool && seen[1].pool == seen[2].pool, "source, count and page share one transaction")
	require.EqualValues(t, 21, inflightTotal, "in flight: the old total")
	require.Equal(t, oldPage, inflight, "in flight: the old page-one keys")

	fresh, freshTotal := listPage(t, w.DB, all, page1)
	require.EqualValues(t, 22, freshTotal)
	want := []string{added[1], added[0]}
	for _, k := range oldAll {
		if k != deleted && len(want) < 20 {
			want = append(want, k)
		}
	}
	require.Equal(t, want, fresh, "fresh: the new page-one keys")
	require.NotContains(t, fresh, deleted)
}
