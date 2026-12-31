//go:build dbtest

package query_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

var overviewProviders = []string{"", "aws", "aliyun", "gcp"}

// overview runs OverviewCountsTx inside one snapshot transaction of gdb.
func overview(t *testing.T, gdb *gorm.DB, g scope.Grants, provider string) []query.FamilyRegionCount {
	t.Helper()
	repo := query.NewRepo(gdb)
	var out []query.FamilyRegionCount
	_, err := db.SnapshotTx(context.Background(), gdb, true, func(tx *gorm.DB, _ time.Time) error {
		var err error
		out, err = repo.OverviewCountsTx(context.Background(), tx, g, provider)
		return err
	})
	require.NoError(t, err)
	return out
}

// listTotal is the total of the family's list read with the provider filter.
func listTotal(t *testing.T, repo *query.Repo, g scope.Grants, family, provider string) int64 {
	t.Helper()
	ctx := context.Background()
	f := query.Filter{Provider: provider, Page: 1, Size: 1}
	var total int64
	var err error
	switch family {
	case "instance":
		_, total, err = repo.ListInstances(ctx, g, f)
	case "vpc":
		_, total, err = repo.ListVPCs(ctx, g, f)
	case "subnet":
		_, total, err = repo.ListSubnets(ctx, g, f)
	case "firewall":
		_, total, err = repo.ListFirewalls(ctx, g, f)
	case "database":
		_, total, err = repo.ListDatabases(ctx, g, f)
	default:
		t.Fatalf("unknown family %q", family)
	}
	require.NoError(t, err)
	return total
}

// TestOverviewCountsEqualListTotals: per family, the summed live counts equal
// the list total for every grant shape and provider; a family the grants do
// not cover is absent.
func TestOverviewCountsEqualListTotals(t *testing.T) {
	w := historyworld.Build(t)
	repo := query.NewRepo(w.DB)
	for _, c := range w.Matrix() {
		for _, provider := range overviewProviders {
			counts := overview(t, w.DB, c.Grants, provider)
			sums := map[string]int64{}
			for _, row := range counts {
				require.NotEmpty(t, row.Family)
				if provider != "" {
					require.Equal(t, provider, row.Provider, "%s/%q", c.Name, provider)
				}
				require.Positive(t, row.Live, "%s/%q: zero-row groups are absent", c.Name, provider)
				sums[row.Family] += row.Live
			}
			for _, family := range query.PublicFamilies {
				require.Equal(t, listTotal(t, repo, c.Grants, family, provider), sums[family], "%s/%q/%s", c.Name, provider, family)
				fam, ok := scope.FamilyOf(family)
				require.True(t, ok)
				if pred, _ := c.Grants.Predicate(fam); pred == "FALSE" {
					_, present := sums[family]
					require.False(t, present, "%s/%q: %s has a FALSE predicate", c.Name, provider, family)
				}
			}
		}
	}
}

// TestOverviewCountsRegions: GCP global rows group under "", GCP zonal
// instances under their region, and the order follows the public family
// order, then the provider rank, then the region.
func TestOverviewCountsRegions(t *testing.T) {
	w := historyworld.Build(t)
	counts := overview(t, w.DB, scope.System(), "")
	byPair := map[[2]string][]query.FamilyRegionCount{}
	for _, row := range counts {
		k := [2]string{row.Family, row.Provider}
		byPair[k] = append(byPair[k], row)
	}
	for _, family := range []string{"vpc", "firewall"} {
		require.Equal(t, []query.FamilyRegionCount{{Family: family, Provider: "gcp", Region: "", Live: 4, Unknown: 4}},
			byPair[[2]string{family, "gcp"}], "GCP %s rows are global", family)
	}
	gcpInstances := byPair[[2]string{"instance", "gcp"}]
	require.Len(t, gcpInstances, 2)
	require.Equal(t, "europe-west1", gcpInstances[0].Region)
	require.Equal(t, "us-central1", gcpInstances[1].Region)
	require.EqualValues(t, 2, gcpInstances[0].Live)

	awsInstances := byPair[[2]string{"instance", "aws"}]
	require.Len(t, awsInstances, 2, "two AWS regions give two rows")
	require.Equal(t, "eu-west-1", awsInstances[0].Region)
	require.Equal(t, "us-east-1", awsInstances[1].Region)
	require.EqualValues(t, 4, awsInstances[0].Live, "A and B, the deleted account C hidden")

	rank := map[string]int{}
	for i, f := range query.PublicFamilies {
		rank[f] = i * 10
	}
	providerRank := map[string]int{"aws": 0, "aliyun": 1, "gcp": 2}
	for i := 1; i < len(counts); i++ {
		a, b := counts[i-1], counts[i]
		ka, kb := rank[a.Family]+providerRank[a.Provider], rank[b.Family]+providerRank[b.Provider]
		require.True(t, ka < kb || (ka == kb && a.Region < b.Region), "order at %d: %+v before %+v", i, a, b)
	}
}

// TestOverviewCountsTagEvidence: on an account and region of their own, an
// observed {} row is untagged, unobserved rows (stale tags or {}) are unknown
// and an observed tagged row is neither. A soft-deleted row and a row of the
// deleted account C change no count.
func TestOverviewCountsTagEvidence(t *testing.T) {
	w := historyworld.Build(t)
	before := overview(t, w.DB, scope.System(), "")

	acc := w.AddAccount(t, "aws", "ap-south-1")
	observed := time.Now().UTC().Add(-time.Hour)
	row := func(name, tags string, observedAt *time.Time) assetstest.Row {
		raw := map[string]any{"name": name, "tags": tags}
		if observedAt != nil {
			raw["tags_observed_at"] = *observedAt
		}
		return assetstest.Row{Table: "aws_instances", NativeID: name, Region: "ap-south-1", Raw: raw}
	}
	w.SeedFor(t, acc.ID,
		row("ev-observed-empty", `{}`, &observed),
		row("ev-unobserved", `{"a":"b"}`, nil),
		row("ev-unobserved-empty", `{}`, nil),
		row("ev-observed-tagged", `{"a":"b"}`, &observed))
	gone := row("ev-deleted", `{}`, &observed)
	deletedAt := observed
	gone.DeletedAt = &deletedAt
	w.SeedFor(t, acc.ID, gone)
	w.SeedFor(t, w.C.ID, row("ev-deleted-account", `{}`, &observed))

	after := overview(t, w.DB, scope.System(), "")
	var rest []query.FamilyRegionCount
	var got []query.FamilyRegionCount
	for _, r := range after {
		if r.Provider == "aws" && r.Region == "ap-south-1" {
			got = append(got, r)
			continue
		}
		rest = append(rest, r)
	}
	require.Equal(t, []query.FamilyRegionCount{{Family: "instance", Provider: "aws", Region: "ap-south-1", Live: 4, Unknown: 2, Untagged: 1}}, got)
	require.Equal(t, before, rest, "the deleted row and the row of C change no other count")
}

// TestOverviewCountsZeroGrants: zero grants give an empty result and run no
// statement.
func TestOverviewCountsZeroGrants(t *testing.T) {
	w := historyworld.Build(t)
	rec := &statementRecorder{Interface: logger.Discard}
	session := w.DB.Session(&gorm.Session{Logger: rec})
	repo := query.NewRepo(session)
	for _, provider := range overviewProviders {
		var got []query.FamilyRegionCount
		var inside []string
		_, err := db.SnapshotTx(context.Background(), session, true, func(tx *gorm.DB, _ time.Time) error {
			rec.mu.Lock()
			rec.sqls = nil
			rec.mu.Unlock()
			var err error
			got, err = repo.OverviewCountsTx(context.Background(), tx, scope.Grants{}, provider)
			rec.mu.Lock()
			inside = append([]string{}, rec.sqls...)
			rec.mu.Unlock()
			return err
		})
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Empty(t, got)
		require.Empty(t, inside, "zero grants run no statement")
	}

	// Positive control: System() runs one statement per family.
	var inside []string
	_, err := db.SnapshotTx(context.Background(), session, true, func(tx *gorm.DB, _ time.Time) error {
		rec.mu.Lock()
		rec.sqls = nil
		rec.mu.Unlock()
		_, err := repo.OverviewCountsTx(context.Background(), tx, scope.System(), "")
		rec.mu.Lock()
		inside = append([]string{}, rec.sqls...)
		rec.mu.Unlock()
		return err
	})
	require.NoError(t, err)
	require.Len(t, inside, len(query.PublicFamilies))
}

// TestOverviewFamilyCountsRejectsUnknown: an unknown family or provider is a
// validation error before any statement.
func TestOverviewFamilyCountsRejectsUnknown(t *testing.T) {
	w := historyworld.Build(t)
	repo := query.NewRepo(w.DB)
	_, err := db.SnapshotTx(context.Background(), w.DB, true, func(tx *gorm.DB, _ time.Time) error {
		_, err := repo.OverviewFamilyCountsTx(context.Background(), tx, scope.System(), "network", "")
		require.Error(t, err)
		_, err = repo.OverviewFamilyCountsTx(context.Background(), tx, scope.System(), "vpc", "azure")
		require.Error(t, err)
		_, err = repo.OverviewCountsTx(context.Background(), tx, scope.System(), "azure")
		require.Error(t, err)
		return nil
	})
	require.NoError(t, err)
}
