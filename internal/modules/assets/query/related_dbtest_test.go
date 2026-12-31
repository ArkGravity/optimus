//go:build dbtest

package query_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/relworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// relCapture keeps the interpolated SQL of every statement.
type relCapture struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *relCapture) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *relCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	s, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, s)
	c.mu.Unlock()
}
func (c *relCapture) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

func captureDB(db *gorm.DB) (*gorm.DB, *relCapture) {
	c := &relCapture{Interface: logger.Discard}
	return db.Session(&gorm.Session{Logger: c}), c
}

var groupStatement = regexp.MustCompile(`^\s*/\* related:(\S+) \*/`)

// groupStatements returns the group IDs of the captured group statements,
// in order.
func groupStatements(sqls []string) []string {
	out := []string{}
	for _, s := range sqls {
		if m := groupStatement.FindStringSubmatch(s); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// assetStatements returns the statements that name an asset or account
// table.
func assetStatements(sqls []string) []string {
	var names []string
	for _, f := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		for _, p := range []string{"aws", "aliyun", "gcp"} {
			names = append(names, relworld.TableOf(p, f))
		}
	}
	names = append(names, "cloud_accounts")
	var out []string
	for _, s := range sqls {
		for _, n := range names {
			if strings.Contains(s, n) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// runRelated calls RelatedTx in one read-only REPEATABLE READ transaction.
func runRelated(db *gorm.DB, g scope.Grants, family, key string) (string, []query.RelatedGroup, error) {
	var assetKey string
	var groups []query.RelatedGroup
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		assetKey, groups, err = query.NewRepo(tx).RelatedTx(context.Background(), tx, g, family, key)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return assetKey, groups, err
}

func familyOf(t *testing.T, key string) string {
	t.Helper()
	parts := strings.Split(key, ":")
	require.Len(t, parts, 3, key)
	return parts[1]
}

func providerOf(key string) string { return strings.SplitN(key, ":", 2)[0] }

// relatedOn asserts that the source resolves and its canonical key is
// echoed, then returns the groups.
func relatedOn(t *testing.T, db *gorm.DB, w *relworld.World, g scope.Grants, name string) []query.RelatedGroup {
	t.Helper()
	key := w.Key(t, name)
	assetKey, groups, err := runRelated(db, g, familyOf(t, key), key)
	require.NoError(t, err, "%s resolves", name)
	require.Equal(t, key, assetKey, "%s: canonical key echoed", name)
	return groups
}

func related(t *testing.T, w *relworld.World, grant, name string) []query.RelatedGroup {
	t.Helper()
	return relatedOn(t, w.DB, w, w.Grants(grant), name)
}

func groupOf(t *testing.T, groups []query.RelatedGroup, id string) query.RelatedGroup {
	t.Helper()
	for _, g := range groups {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("group %s missing from %v", id, groups)
	return query.RelatedGroup{}
}

func itemKeys(items []query.RelatedItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.AssetKey)
	}
	return out
}

func firstN(keys []string, n int) []string {
	if len(keys) > n {
		return keys[:n]
	}
	return keys
}

func requireNotFound(t *testing.T, err error, label string) {
	t.Helper()
	require.True(t, errors.Is(err, gorm.ErrRecordNotFound), "%s: want ErrRecordNotFound, got %v", label, err)
}

func requireTotal(t *testing.T, g query.RelatedGroup, want int64) {
	t.Helper()
	require.NotNil(t, g.Total, "%s total", g.ID)
	require.Equal(t, want, *g.Total, "%s total", g.ID)
}

func TestRelatedGroupsOrderAndShape(t *testing.T) {
	w := relworld.New(t)
	sources := map[string]map[string]string{
		"instance": {"aws": "aw-v20-i01", "aliyun": "al-v20-i01", "gcp": "gc-v20-i01"},
		"vpc":      {"aws": "aw-v20", "aliyun": "al-v20", "gcp": "gc-v20"},
		"subnet":   {"aws": "aw-s20", "aliyun": "al-s20", "gcp": "gc-s20"},
		"firewall": {"aws": "aw-f20", "aliyun": "al-f20", "gcp": "gc-gf20"},
		"database": {"aws": "aw-v20-d01", "aliyun": "al-v20-d01", "gcp": "gc-v20-d01"},
	}
	for family, byProvider := range sources {
		for provider, name := range byProvider {
			groups := related(t, w, "all", name)
			want := query.GroupsFor(family, provider)
			require.Len(t, groups, len(want), "%s %s", family, provider)
			for i := range want {
				require.Equal(t, want[i], groups[i].EdgeGroup, "%s %s group %d", family, provider, i)
				require.Equal(t, resource.RelCap(provider, want[i].Edge), groups[i].Capability, "%s %s", family, want[i].ID)
				require.NotNil(t, groups[i].Items, "%s %s items never nil", family, want[i].ID)
			}
		}
	}
}

// checkForward compares every evaluated source-owned group of a source with
// the forward oracle and returns how many groups it checked.
func checkForward(t *testing.T, w *relworld.World, grant, name string) int {
	t.Helper()
	g := w.Grants(grant)
	key := w.Key(t, name)
	checked := 0
	for _, grp := range related(t, w, grant, name) {
		if grp.Class != query.ClassSourceOwned || grp.Total == nil {
			continue
		}
		refs := w.ForwardRefs(t, grp.ID, key)
		require.Equal(t, int64(len(refs)), *grp.Total, "%s %s total", name, grp.ID)
		require.Len(t, grp.Items, len(refs), "%s %s: every stored ref, no cap", name, grp.ID)
		require.False(t, grp.DrillDown, "%s %s", name, grp.ID)
		for i, ref := range refs {
			it := grp.Items[i]
			target := w.VisibleTarget(t, grp.ID, key, ref, g)
			if target == "" {
				require.Equal(t, query.RelatedItem{Ref: ref}, it, "%s %s placeholder %d", name, grp.ID, i)
				continue
			}
			require.True(t, it.Visible, "%s %s item %d", name, grp.ID, i)
			require.Equal(t, target, it.AssetKey, "%s %s ref %s", name, grp.ID, ref)
			require.Equal(t, w.NativeID(t, target), it.Ref)
			require.NotNil(t, it.LastSeenAt)
			require.True(t, it.LastSeenAt.Equal(w.LastSeen(t, key)), "%s %s: the source row's clock", name, grp.ID)
			require.False(t, it.LastSeenAt.Equal(w.LastSeen(t, target)), "%s %s: clocks differ", name, grp.ID)
		}
		checked++
	}
	return checked
}

func TestRelatedForwardOracle(t *testing.T) {
	w := relworld.New(t)
	aSources := []string{"aw-v20-i01", "aw-ivpc1", "aw-ish-a", "aw-i25", "aw-iph", "aw-s20-i01", "aw-f20-i01", "aw-v20-d01", "aw-s20-d01", "aw-f20-d01"}
	others := []string{
		"al-v20-i01", "gc-v20-i01", "aw-ish-b", "al-s20-i01", "gc-s20-i01", "al-f20-i01", "gc-shr-i", "gc-gi20",
		"aw-v20-s01", "al-v20-s01", "gc-v20-s01", "aw-s20", "al-s20", "gc-s20",
		"aw-f20", "al-f20", "aw-v20-f01", "al-v20-f01", "gc-v20-f01", "gc-gf20",
		"al-v20-d01", "gc-v20-d01", "al-s20-d01", "gc-shr-db1",
	}
	for _, name := range append(append([]string{}, aSources...), others...) {
		require.Positive(t, checkForward(t, w, "all", name), "%s has an evaluated forward group", name)
	}
	for _, name := range aSources {
		require.Positive(t, checkForward(t, w, "aws-hidden-fwd", name), "%s under aws-hidden-fwd", name)
	}

	// I25: 25 refs, 10 visible, no cap and no drill-down.
	r3 := groupOf(t, related(t, w, "all", "aw-i25"), "R3")
	requireTotal(t, r3, 25)
	require.Len(t, r3.Items, 25)
	visible := 0
	for _, it := range r3.Items {
		if it.Visible {
			visible++
		}
	}
	require.Equal(t, 10, visible)
	require.False(t, r3.DrillDown)
	hidden := groupOf(t, related(t, w, "aws-hidden-fwd", "aw-i25"), "R3")
	require.Len(t, hidden.Items, 25)
	for _, it := range hidden.Items {
		require.False(t, it.Visible)
	}

	// The other-region vpc-1 and B's sg-shared never resolve for A sources.
	r1 := groupOf(t, related(t, w, "all", "aw-ivpc1"), "R1")
	require.Equal(t, []string{w.Key(t, "aw-vpc1-r1")}, itemKeys(r1.Items))
	sh := groupOf(t, related(t, w, "all", "aw-ish-a"), "R3")
	require.Equal(t, []string{w.Key(t, "aw-sgsh-a")}, itemKeys(sh.Items))
	shB := groupOf(t, related(t, w, "all", "aw-ish-b"), "R3")
	require.Equal(t, []string{w.Key(t, "aw-sgsh-b")}, itemKeys(shB.Items))
}

// reverseSources are the reverse and inferred sources compared with the
// membership oracle.
var reverseSources = []string{
	"aw-v20", "aw-v21", "aw-vm", "al-v20", "al-v21", "al-vm", "gc-v20", "gc-v21", "gc-vm",
	"aw-s20", "aw-s21", "aw-vm-sub", "al-s20", "al-s21", "al-vm-sub", "gc-s20", "gc-s21", "gc-vm-sub",
	"aw-f20", "aw-f21", "al-f20", "al-f21", "gc-gf20", "gc-gf21", "gc-v20-f01",
	"gc-gi20", "gc-gi21", "gc-tgt-web",
	"aw-v21c", "aw-s21c", "aw-f21c",
	"aw-vpc1-r1", "aw-vpc1-r2", "aw-sgsh-a", "aw-sgsh-b",
	"aw-tdj1", "aw-tdj2", "al-dbt", "aw-glob", "gc-cr2",
}

// checkReverse compares every evaluated reverse or inferred group of a
// source with the membership oracle and returns how many it checked.
func checkReverse(t *testing.T, w *relworld.World, g scope.Grants, name string) int {
	t.Helper()
	key := w.Key(t, name)
	checked := 0
	for _, grp := range relatedOn(t, w.DB, w, g, name) {
		if grp.Class == query.ClassSourceOwned || grp.Total == nil {
			continue
		}
		members := w.Members(t, grp.ID, key, g)
		require.Equal(t, int64(len(members)), *grp.Total, "%s %s total %v", name, grp.ID, w.Names(members))
		require.Equal(t, w.Names(firstN(members, 20)), w.Names(itemKeys(grp.Items)), "%s %s items", name, grp.ID)
		seen := map[string]bool{}
		for _, it := range grp.Items {
			require.False(t, seen[it.AssetKey], "%s %s: distinct items", name, grp.ID)
			seen[it.AssetKey] = true
			require.True(t, it.Visible)
			require.NotNil(t, it.LastSeenAt)
			require.True(t, it.LastSeenAt.Equal(w.LastSeen(t, it.AssetKey)), "%s %s: the target row's clock", name, grp.ID)
		}
		require.Equal(t, len(members) > 20, grp.DrillDown, "%s %s drill-down", name, grp.ID)
		checked++
	}
	return checked
}

func TestRelatedReverseInferredOracle(t *testing.T) {
	w := relworld.New(t)
	g := w.Grants("all")
	for _, name := range reverseSources {
		require.Positive(t, checkReverse(t, w, g, name), "%s has an evaluated reverse group", name)
		// Unrelated sources never turn partial.
		for _, grp := range related(t, w, "all", name) {
			if grp.UnknownCandidates != nil {
				require.Zero(t, *grp.UnknownCandidates, "%s %s", name, grp.ID)
			}
			require.NotEqual(t, query.RelatedStatusPartial, grp.Status, "%s %s", name, grp.ID)
		}
	}
	// sg-shared: each account's group holds only its own instance.
	b := groupOf(t, related(t, w, "all", "aw-sgsh-b"), "R3.rev")
	require.Equal(t, []string{w.Key(t, "aw-ish-b")}, itemKeys(b.Items))
	a := groupOf(t, related(t, w, "all", "aw-sgsh-a"), "R3.rev")
	require.Equal(t, []string{w.Key(t, "aw-ish-a")}, itemKeys(a.Items))
}

func TestRelatedTruncationBoundaries(t *testing.T) {
	w := relworld.New(t)
	check := func(grant string, b relworld.Boundary) {
		for n, name := range map[int]string{20: b.Source20, 21: b.Source21} {
			grp := groupOf(t, related(t, w, grant, name), b.Group)
			requireTotal(t, grp, int64(n))
			require.Len(t, grp.Items, 20, "%s %s %s", grant, name, b.Group)
			require.Equal(t, n == 21, grp.DrillDown, "%s %s %s", grant, name, b.Group)
		}
	}
	for _, b := range relworld.Boundaries() {
		check("all", b)
		if b.Provider == "aws" {
			check("a-conditional-reverse", b)
		}
	}
	// Scope before truncation: the aaa-… rows sort first and would displace
	// members if scope were applied after the limit.
	cond := w.Grants("a-conditional-reverse")
	for name, ids := range relworld.ConditionalSources {
		all := related(t, w, "all", name)
		groups := related(t, w, "a-conditional-reverse", name)
		for _, id := range ids {
			requireTotal(t, groupOf(t, all, id), 24)
			grp := groupOf(t, groups, id)
			requireTotal(t, grp, 21)
			for _, n := range w.Names(itemKeys(grp.Items)) {
				require.False(t, strings.HasPrefix(n, "aaa-"), "%s %s: %s", name, id, n)
			}
			members := w.Members(t, id, w.Key(t, name), cond)
			require.Len(t, members, 21)
			require.Equal(t, members[:20], itemKeys(grp.Items), "%s %s", name, id)
		}
	}
}

func TestRelatedSourceOwnedPlaceholders(t *testing.T) {
	w := relworld.New(t)
	refs := []string{"sg-absent", "sg-deleted", "sg-other", "sg-visible"}
	hidden := groupOf(t, related(t, w, "aws-hidden-fwd", "aw-iph"), "R3")
	requireTotal(t, hidden, 4)
	want := make([]query.RelatedItem, len(refs))
	for i, r := range refs {
		want[i] = query.RelatedItem{Ref: r}
	}
	require.Equal(t, want, hidden.Items)

	all := groupOf(t, related(t, w, "all", "aw-iph"), "R3")
	requireTotal(t, all, 4)
	require.Len(t, all.Items, 4)
	require.Equal(t, want[:3], all.Items[:3])
	require.True(t, all.Items[3].Visible)
	require.Equal(t, w.Key(t, "aw-sg-visible"), all.Items[3].AssetKey)
	require.Equal(t, "sg-visible", all.Items[3].Ref)
}

func TestRelatedHiddenEqualsAbsent(t *testing.T) {
	w := relworld.NewVariants(t)
	type hiddenCase struct {
		name, grant, source, group string
		placeholder                string // "" means empty with total 0
	}
	cases := []hiddenCase{
		{"aws R1", "aws-hidden-fwd", "h-aw-i", "R1", "vpc-h"},
		{"aws R3", "aws-hidden-fwd", "h-aw-i", "R3", "sg-h"},
		{"aliyun R6", "aliyun-hidden-fwd", "h-al-d", "R6", "vsw-h"},
		{"gcp R5", "gcp-hidden-fwd", "h-gc-d", "R5", "global/networks/h-net"},
		{"gcp R3.declared", "gcp-hidden-inferred", "h-gc-i", "R3.declared", ""},
		{"gcp R3.service_accounts", "gcp-hidden-inferred", "h-gc-i", "R3.service_accounts", ""},
		{"r1 vpc hidden by tag", "a-conditional-reverse", "h-aw-cv1", "R1.rev", ""},
		{"r1 sg hidden by tag", "a-conditional-reverse", "h-aw-csg", "R3.rev", ""},
		{"r2 vpc hidden by region", "a-conditional-reverse", "h-aw-cv2", "R1.rev", ""},
	}
	results := map[string]map[relworld.Variant][]query.RelatedGroup{}
	for _, v := range relworld.Variants {
		w.SetVariant(t, v)
		for _, c := range cases {
			groups := related(t, w, c.grant, c.source)
			grp := groupOf(t, groups, c.group)
			if c.placeholder != "" {
				requireTotal(t, grp, 1)
				require.Equal(t, query.RelatedStatusOK, grp.Status, "%s %s", c.name, v)
				require.Equal(t, []query.RelatedItem{{Ref: c.placeholder}}, grp.Items, "%s %s", c.name, v)
			} else {
				requireTotal(t, grp, 0)
				require.Equal(t, query.RelatedStatusEmpty, grp.Status, "%s %s", c.name, v)
				require.NotNil(t, grp.UnknownCandidates)
				require.Zero(t, *grp.UnknownCandidates)
				require.Empty(t, grp.Items)
			}
			if results[c.name] == nil {
				results[c.name] = map[relworld.Variant][]query.RelatedGroup{}
			}
			results[c.name][v] = groups
		}
		if v == relworld.VariantLive {
			// The live targets are real: the whole-account reader sees them.
			for _, c := range cases {
				grp := groupOf(t, related(t, w, "all", c.source), c.group)
				requireTotal(t, grp, 1)
				require.True(t, grp.Items[0].Visible, "%s: live target readable under all", c.name)
			}
		}
	}
	for _, c := range cases {
		live := results[c.name][relworld.VariantLive]
		require.Equal(t, live, results[c.name][relworld.VariantDeleted], "%s: hidden equals soft-deleted", c.name)
		require.Equal(t, live, results[c.name][relworld.VariantAbsent], "%s: hidden equals absent", c.name)
	}
}

func requireOutOfScope(t *testing.T, provider string, grp query.RelatedGroup) {
	t.Helper()
	require.Equal(t, query.RelatedStatusOutOfScope, grp.Status, grp.ID)
	require.Equal(t, resource.RelCap(provider, grp.Edge), grp.Capability, grp.ID)
	require.Nil(t, grp.Total, grp.ID)
	require.Nil(t, grp.UnknownCandidates, grp.ID)
	require.NotNil(t, grp.Items, grp.ID)
	require.Empty(t, grp.Items, grp.ID)
	require.False(t, grp.DrillDown, grp.ID)
}

// precedenceCases are the sources and groups that a grant without the
// target family leaves out of scope.
var precedenceCases = []struct {
	grant, source string
	groups        []string
}{
	{"instance-only", "aw-prec", []string{"R1", "R2", "R3"}},
	{"instance-only", "gc-gi20", []string{"R1", "R2", "R3.declared", "R3.service_accounts"}},
	{"database-only", "al-v20-d01", []string{"R5", "R6", "R7"}},
	{"gcp-firewall-only", "gc-gi20-sa01", []string{"R8", "R3.rev", "R7.rev"}},
}

func TestRelatedPrecedenceWithoutFamilyGrant(t *testing.T) {
	w := relworld.New(t)
	db, logs := captureDB(w.DB)
	for _, c := range precedenceCases {
		logs.take()
		groups := relatedOn(t, db, w, w.Grants(c.grant), c.source)
		require.Len(t, groups, len(c.groups))
		provider := providerOf(w.Key(t, c.source))
		for _, id := range c.groups {
			requireOutOfScope(t, provider, groupOf(t, groups, id))
		}
		require.Empty(t, groupStatements(logs.take()), "%s %s: no group statement", c.grant, c.source)
	}
	// Static capabilities are still reported.
	require.Equal(t, resource.RelNotCollected, groupOf(t, related(t, w, "database-only", "al-v20-d01"), "R7").Capability)
	fw := related(t, w, "gcp-firewall-only", "gc-gi20-sa01")
	require.Equal(t, resource.RelSupported, groupOf(t, fw, "R3.rev").Capability)
	require.Equal(t, resource.RelNotApplicable, groupOf(t, fw, "R7.rev").Capability)
}

func TestRelatedEvidencePartialAndNotCollected(t *testing.T) {
	w := relworld.New(t)
	for _, col := range relworld.EvidenceColumns {
		ev := w.Evidence(col)
		grp := groupOf(t, related(t, w, ev.Grant, ev.Source), ev.Group)
		require.Equal(t, query.RelatedStatusPartial, grp.Status, col)
		requireTotal(t, grp, 0)
		require.NotNil(t, grp.UnknownCandidates, col)
		require.EqualValues(t, 3, *grp.UnknownCandidates, "%s: readable NULL candidates only", col)
		require.Empty(t, grp.Items)

		// The excluded NULL rows exist: the whole-account reader counts
		// them too.
		excluded := int64(1)
		if strings.HasPrefix(col, "aliyun_databases.") {
			excluded = 2
		}
		all := groupOf(t, related(t, w, "all", ev.Source), ev.Group)
		require.EqualValues(t, 3+excluded, *all.UnknownCandidates, col)

		null := groupOf(t, related(t, w, "all", ev.Null), ev.Forward)
		require.Equal(t, query.RelatedStatusNotCollected, null.Status, col)
		require.Equal(t, resource.RelSupported, null.Capability, col)
		require.Nil(t, null.Total, col)
		require.Nil(t, null.UnknownCandidates, col)
		require.Empty(t, null.Items)

		none := groupOf(t, related(t, w, "all", ev.None), ev.Forward)
		require.Equal(t, query.RelatedStatusEmpty, none.Status, col)
		requireTotal(t, none, 0)
	}

	db, logs := captureDB(w.DB)
	g := w.Grants("all")
	logs.take()
	r7 := groupOf(t, relatedOn(t, db, w, g, "al-v20-d01"), "R7")
	require.Equal(t, query.RelatedStatusNotCollected, r7.Status)
	require.Equal(t, resource.RelNotCollected, r7.Capability)
	require.Nil(t, r7.Total)
	require.NotContains(t, groupStatements(logs.take()), "R7")

	gcp := relatedOn(t, db, w, g, "gc-v20-d01")
	for _, id := range []string{"R6", "R7"} {
		grp := groupOf(t, gcp, id)
		require.Equal(t, query.RelatedStatusNotApplicable, grp.Status, id)
		require.Equal(t, resource.RelNotApplicable, grp.Capability, id)
		require.Nil(t, grp.Total, id)
	}
	require.Equal(t, resource.RelSupported, groupOf(t, gcp, "R5").Capability)
	require.Equal(t, query.RelatedStatusOK, groupOf(t, gcp, "R5").Status)
}

func TestRelatedGCPFirewallTargets(t *testing.T) {
	w := relworld.New(t)
	groups := related(t, w, "all", "gc-tgt-web")
	require.Equal(t, []string{"gc-tgt-missing", "gc-tgt-nt", "gc-tgt-null", "gc-tgt-web-in", "gc-tgt-web-multi", "gc-tgt-web-out"},
		w.Names(itemKeys(groupOf(t, groups, "R3.declared").Items)))
	require.Equal(t, []string{"gc-tgt-sa"}, w.Names(itemKeys(groupOf(t, groups, "R3.service_accounts").Items)))

	db, logs := captureDB(w.DB)
	logs.take()
	sa := groupOf(t, relatedOn(t, db, w, w.Grants("all"), "gc-tgt-sa"), "R3.rev")
	require.Equal(t, query.RelatedStatusNotCollected, sa.Status)
	require.Equal(t, resource.RelSupported, sa.Capability, "static capability (Z2)")
	require.Nil(t, sa.Total)
	require.Nil(t, sa.UnknownCandidates)
	require.Empty(t, sa.Items)
	require.NotContains(t, groupStatements(logs.take()), "R3.rev")

	gf := groupOf(t, related(t, w, "all", "gc-gf21"), "R3.rev")
	members := w.Members(t, "R3.rev", w.Key(t, "gc-gf21"), w.Grants("all"))
	requireTotal(t, gf, int64(len(members)))
	require.Equal(t, firstN(members, 20), itemKeys(gf.Items))
}

func TestRelatedAuthorizationMatrix(t *testing.T) {
	w := relworld.New(t)
	exact := func(grant, source, group string, want ...string) {
		t.Helper()
		groups := related(t, w, grant, source)
		grp := groupOf(t, groups, group)
		require.Equal(t, want, w.Names(itemKeys(grp.Items)), "%s %s %s", grant, source, group)
		requireTotal(t, grp, int64(len(want)))
		require.Equal(t, want, w.Names(w.Members(t, group, w.Key(t, source), w.Grants(grant))))
	}
	exact("two-disjoint", "aw-tdj1", "R1.rev", "aw-tdj1-p1", "aw-tdj1-p2")
	exact("two-disjoint", "aw-tdj2", "R1.rev", "web-tdj2-1", "web-tdj2-2")
	exact("aliyun-db-tag", "al-dbt", "R5.rev", "al-dbt-p1", "al-dbt-p2")
	exact("gcp-conditional-r2", "gc-cr2", "R2.rev", "gc-cr2-i1", "gc-cr2-i2")
	require.NotContains(t, fmt.Sprintf("%+v", related(t, w, "gcp-conditional-r2", "gc-cr2")), relworld.ProjectG, "no project ID in the response")
	exact("a-name-glob", "aw-glob", "R1.rev", "app-1", "app-2")

	db, logs := captureDB(w.DB)
	logs.take()
	_, _, err := runRelated(db, w.Grants("manager-only"), "instance", w.Key(t, "aw-ivpc1"))
	requireNotFound(t, err, "manager-only")
	require.Empty(t, assetStatements(logs.take()), "manager-only runs no asset statement")

	for _, name := range []string{"aw-v21", "aw-ivpc1"} {
		require.Equal(t, related(t, w, "a-read", name), related(t, w, "manage-plus-read", name), name)
	}
}

func TestRelatedDeletedAccount(t *testing.T) {
	w := relworld.New(t)
	dKeys := map[string]bool{}
	for _, n := range []string{"aw-d-sgsh", "aw-d-vpc1", "aw-d-ish", "aw-d-iv20", "aw-d-inull", "aw-d-dnull"} {
		dKeys[w.Key(t, n)] = true
	}
	for _, grant := range []string{"system", "all"} {
		g := w.Grants(grant)
		for _, n := range []string{"aw-d-sgsh", "aw-d-vpc1", "aw-d-ish", "aw-d-dnull"} {
			key := w.Key(t, n)
			_, _, err := runRelated(w.DB, g, familyOf(t, key), key)
			requireNotFound(t, err, grant+" "+n)
		}
		for _, name := range []string{"aw-sgsh-a", "aw-ivpc1", "aw-v20", "aw-vpc1-r1", "aw-ish-a"} {
			for _, grp := range relatedOn(t, w.DB, w, g, name) {
				for _, it := range grp.Items {
					require.False(t, dKeys[it.AssetKey], "%s %s %s: D row %s", grant, name, grp.ID, it.AssetKey)
				}
				if grp.UnknownCandidates != nil {
					require.Zero(t, *grp.UnknownCandidates, "%s %s %s", grant, name, grp.ID)
				}
			}
		}
		require.Equal(t, []string{w.Key(t, "aw-ish-a")}, itemKeys(groupOf(t, relatedOn(t, w.DB, w, g, "aw-sgsh-a"), "R3.rev").Items))
		require.Equal(t, []string{w.Key(t, "aw-sgsh-a")}, itemKeys(groupOf(t, relatedOn(t, w.DB, w, g, "aw-ish-a"), "R3").Items))
		require.Equal(t, []string{w.Key(t, "aw-vpc1-r1")}, itemKeys(groupOf(t, relatedOn(t, w.DB, w, g, "aw-ivpc1"), "R1").Items))
		require.Equal(t, []string{w.Key(t, "aw-ivpc1")}, itemKeys(groupOf(t, relatedOn(t, w.DB, w, g, "aw-vpc1-r1"), "R1.rev").Items))
		requireTotal(t, groupOf(t, relatedOn(t, w.DB, w, g, "aw-v20"), "R1.rev"), 20)
	}
}

func TestRelatedReferenceContract(t *testing.T) {
	w := relworld.New(t)
	limited := w.Grants("gcp-ref-limited")
	db1 := relatedOn(t, w.DB, w, limited, "gc-shr-db1")
	require.Equal(t, []query.RelatedItem{{Ref: "global/networks/shared"}}, groupOf(t, db1, "R5").Items)
	full := related(t, w, "all", "gc-shr-db1")
	require.Equal(t, []query.RelatedItem{{Ref: "projects/host-9/global/networks/shared"}}, groupOf(t, full, "R5").Items)
	require.Equal(t, query.RelatedStatusOutOfScope, groupOf(t, db1, "R7").Status, "limited reader has no firewall grant")
	require.Equal(t, query.RelatedStatusNotApplicable, groupOf(t, full, "R7").Status)
	db2 := relatedOn(t, w.DB, w, limited, "gc-shr-db2")
	require.Equal(t, db1, db2, "refs differing only in the project prefix give equal groups")

	for _, g := range []scope.Grants{limited, w.Grants("all")} {
		r1 := groupOf(t, relatedOn(t, w.DB, w, g, "gc-shr-i"), "R1")
		require.Equal(t, []query.RelatedItem{{Ref: "projects/host-9/global/networks/shared"}}, r1.Items, "existing NIC field echoed unchanged")
	}
}

func TestRelatedSourceRules(t *testing.T) {
	w := relworld.New(t)
	all := w.Grants("all")
	_, _, err := runRelated(w.DB, all, "instance", w.Key(t, "aw-del-src"))
	requireNotFound(t, err, "soft-deleted source")
	_, _, err = runRelated(w.DB, all, "instance", "aws:instance:999999")
	requireNotFound(t, err, "absent source")
	_, _, err = runRelated(w.DB, w.Grants("aws-hidden-fwd"), "instance", w.Key(t, "aw-ish-b"))
	requireNotFound(t, err, "hidden source")

	for _, bad := range []struct{ family, key string }{{"instance", "aws:vpc:1"}, {"instance", "aws:instance:01"}, {"eip", "aws:eip:1"}} {
		_, _, err = runRelated(w.DB, all, bad.family, bad.key)
		biz, ok := apperr.AsBiz(err)
		require.True(t, ok, "%v: typed error, got %v", bad, err)
		require.Equal(t, apperr.CodeValidation, biz.Code, "%v", bad)
	}

	db, logs := captureDB(w.DB)
	logs.take()
	_, _, err = runRelated(db, w.Grants("zero"), "instance", w.Key(t, "aw-ivpc1"))
	requireNotFound(t, err, "zero grants")
	require.Empty(t, assetStatements(logs.take()), "zero grants run no asset statement")
}

func TestRelatedStatementCount(t *testing.T) {
	w := relworld.New(t)
	db, logs := captureDB(w.DB)
	sources := []string{"aw-i25", "aw-prec", "al-v20-i01", "gc-gi20", "aw-v21", "al-v20", "gc-v20", "aw-s20", "gc-s20",
		"aw-f20", "al-f20", "gc-gf20", "gc-gi20-sa01", "gc-tgt-sa", "aw-v20-d01", "al-v20-d01", "gc-v20-d01", "aw-ev2-n1"}
	for _, grant := range []string{"all", "instance-only", "database-only", "gcp-firewall-only"} {
		g := w.Grants(grant)
		evaluatedAny := false
		for _, name := range sources {
			key := w.Key(t, name)
			logs.take()
			_, groups, err := runRelated(db, g, familyOf(t, key), key)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			require.NoError(t, err)
			want := []string{}
			for _, grp := range groups {
				if grp.Total != nil {
					want = append(want, grp.ID)
				}
			}
			require.Equal(t, want, groupStatements(logs.take()), "%s %s: one statement per evaluated group", grant, name)
			evaluatedAny = evaluatedAny || len(want) > 0
		}
		if grant == "all" {
			require.True(t, evaluatedAny)
		}
	}
}
