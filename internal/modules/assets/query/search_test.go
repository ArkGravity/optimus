package query

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestEscapeLike(t *testing.T) {
	require.Equal(t, `a\\b\%c\_d`, escapeLike(`a\b%c_d`))
	require.Equal(t, "plain", escapeLike("plain"))
}

// TestSearchPredicateBindsEveryValue: user input never reaches the SQL text,
// and the text predicate uses a single-character escape.
func TestSearchPredicateBindsEveryValue(t *testing.T) {
	hostile := `x' OR 1=1 --%_\`
	for _, family := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		for _, c := range []SearchCriteria{
			{Family: family, Match: MatchText, Text: hostile},
			{Family: family, Match: MatchTagPair, TagPairKey: hostile, TagPairValue: hostile},
		} {
			sql, args, ok := searchPredicate(searchFamilies[family], c)
			require.True(t, ok)
			require.NotContains(t, sql, "1=1")
			require.NotEmpty(t, args)
			if c.Match == MatchText {
				require.Contains(t, sql, `ESCAPE '\'`)
				require.NotContains(t, sql, `ESCAPE '\\'`)
			}
		}
	}
	// Firewalls never match addresses: the predicate refuses before SQL.
	for _, m := range []SearchMatch{MatchIP, MatchCIDR} {
		_, _, ok := searchPredicate(searchFamilies["firewall"], SearchCriteria{Family: "firewall", Match: m, IP: "10.0.0.1", CIDR: "10.0.0.0/8"})
		require.False(t, ok)
	}
	// An asset key of another family resolves to an empty page.
	_, _, ok := searchPredicate(searchFamilies["instance"], SearchCriteria{Family: "instance", Match: MatchAssetKey})
	require.False(t, ok)
}

func TestSearchRejectsUnknownFamilyAndZeroGrantsWithoutDB(t *testing.T) {
	repo := NewRepo(nil)
	_, _, err := repo.Search(context.Background(), scope.System(), SearchCriteria{Family: "bogus", Match: MatchFilters, Filter: Filter{Page: 1, Size: 10, TagKey: "k"}})
	require.Error(t, err)
	// A nil database proves no SQL runs for a zero grant.
	rows, total, err := repo.Search(context.Background(), scope.Grants{}, SearchCriteria{Family: "instance", Match: MatchText, Text: "a", Filter: Filter{Page: 1, Size: 10}})
	require.NoError(t, err)
	require.Empty(t, rows)
	require.NotNil(t, rows)
	require.Zero(t, total)
	_, _, err = repo.Search(context.Background(), scope.System(), SearchCriteria{Family: "instance", Match: MatchText, Text: strings.Repeat("a", 3), Filter: Filter{Page: 0, Size: 10}})
	require.Error(t, err)
}
