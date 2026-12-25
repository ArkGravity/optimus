package search

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func requireValidation(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "%v", err)
	require.Equal(t, apperr.CodeValidation, be.Code)
}

func TestResolveQuery(t *testing.T) {
	cases := []struct {
		q, family string
		match     query.SearchMatch
		check     func(t *testing.T, c query.SearchCriteria)
	}{
		{"aws:instance:12", "instance", query.MatchAssetKey, func(t *testing.T, c query.SearchCriteria) {
			require.Equal(t, "aws", c.KeyProvider)
			require.EqualValues(t, 12, c.KeyID)
		}},
		{"aws:vpc:12", "instance", query.MatchAssetKey, func(t *testing.T, c query.SearchCriteria) {
			// Another family's key yields an empty page: no ID is kept.
			require.Zero(t, c.KeyID)
			require.Empty(t, c.KeyProvider)
		}},
		{"gcp:subnet:7", "subnet", query.MatchAssetKey, func(t *testing.T, c query.SearchCriteria) {
			require.Equal(t, "gcp", c.KeyProvider)
			require.EqualValues(t, 7, c.KeyID)
		}},
		{"10.0.0.5", "instance", query.MatchIP, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "10.0.0.5", c.IP) }},
		{"::ffff:10.0.0.5", "instance", query.MatchIP, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "10.0.0.5", c.IP) }},
		{"2001:db8::1", "instance", query.MatchIP, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "2001:db8::1", c.IP) }},
		{"10.0.0.0/24", "vpc", query.MatchCIDR, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "10.0.0.0/24", c.CIDR) }},
		{"::ffff:10.128.0.0/120", "instance", query.MatchCIDR, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "10.128.0.0/24", c.CIDR) }},
		{"::ffff:0:0/96", "instance", query.MatchCIDR, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "0.0.0.0/0", c.CIDR) }},
		{"2001:db8::/32", "vpc", query.MatchCIDR, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "2001:db8::/32", c.CIDR) }},
		{"env=prod", "instance", query.MatchTagPair, func(t *testing.T, c query.SearchCriteria) {
			require.Equal(t, "env", c.TagPairKey)
			require.Equal(t, "prod", c.TagPairValue)
		}},
		{"12345", "instance", query.MatchText, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "12345", c.Text) }},
		{"a=b=c", "instance", query.MatchText, nil},
		{"=prod", "instance", query.MatchText, nil},
		{"aws:instance:012", "instance", query.MatchText, nil},
		{"aws:instance", "instance", query.MatchText, nil},
		{"web%_1", "instance", query.MatchText, func(t *testing.T, c query.SearchCriteria) { require.Equal(t, "web%_1", c.Text) }},
	}
	for _, tc := range cases {
		t.Run(tc.q, func(t *testing.T) {
			c, err := ResolveQuery(tc.q, "", tc.family)
			require.NoError(t, err)
			require.Equal(t, tc.match, c.Match)
			require.Equal(t, tc.family, c.Family)
			if tc.check != nil {
				tc.check(t, c)
			}
			auto, err := ResolveQuery(tc.q, "auto", tc.family)
			require.NoError(t, err)
			require.Equal(t, c, auto)
			// q_mode=text skips detection on every input.
			text, err := ResolveQuery(tc.q, "text", tc.family)
			require.NoError(t, err)
			require.Equal(t, query.MatchText, text.Match)
			require.Equal(t, tc.q, text.Text)
		})
	}

	_, err := ResolveQuery("10.0.0.5/24", "", "vpc")
	requireValidation(t, err)
	text, err := ResolveQuery("10.0.0.5/24", "text", "vpc")
	require.NoError(t, err)
	require.Equal(t, query.MatchText, text.Match)
	_, err = ResolveQuery("x", "fuzzy", "vpc")
	requireValidation(t, err)
	_, err = ResolveQuery(strings.Repeat("长", 129), "", "vpc")
	requireValidation(t, err)
	_, err = ResolveQuery(strings.Repeat("长", 128), "", "vpc")
	require.NoError(t, err)
}

func TestCriteriaRules(t *testing.T) {
	ok := func(q SearchQuery) query.SearchCriteria {
		t.Helper()
		c, err := criteria(q)
		require.NoError(t, err)
		return c
	}
	bad := func(q SearchQuery) {
		t.Helper()
		_, err := criteria(q)
		requireValidation(t, err)
	}
	// Defaults: page 1, size 10.
	c := ok(SearchQuery{Family: "instance", Q: " web "})
	require.Equal(t, query.MatchText, c.Match)
	require.Equal(t, "web", c.Text)
	require.Equal(t, 1, c.Filter.Page)
	require.Equal(t, 10, c.Filter.Size)
	require.Empty(t, c.Filter.Q)

	// A whitespace-only q is absent; without tag_key it is refused.
	bad(SearchQuery{Family: "instance", Q: "   "})
	bad(SearchQuery{Family: "instance"})
	c = ok(SearchQuery{Family: "instance", Q: "  ", TagKey: " env "})
	require.Equal(t, query.MatchFilters, c.Match)
	require.Equal(t, "env", c.Filter.TagKey)
	c = ok(SearchQuery{Family: "database", TagKey: "env", TagOp: "missing"})
	require.Equal(t, query.MatchFilters, c.Match)

	// Exactly one primary criterion.
	bad(SearchQuery{Family: "instance", Q: "a", IP: "10.0.0.1"})
	bad(SearchQuery{Family: "instance", Q: "a", CIDR: "10.0.0.0/8"})
	bad(SearchQuery{Family: "instance", IP: "10.0.0.1", CIDR: "10.0.0.0/8"})

	// q_mode applies only to a non-empty q.
	bad(SearchQuery{Family: "instance", IP: "10.0.0.1", QMode: "text"})
	bad(SearchQuery{Family: "instance", CIDR: "10.0.0.0/8", QMode: "auto"})
	bad(SearchQuery{Family: "instance", TagKey: "env", QMode: "text"})
	bad(SearchQuery{Family: "instance", Q: " ", TagKey: "env", QMode: "text"})

	// Explicit ip and cidr.
	c = ok(SearchQuery{Family: "instance", IP: "::ffff:10.0.0.9"})
	require.Equal(t, query.MatchIP, c.Match)
	require.Equal(t, "10.0.0.9", c.IP)
	bad(SearchQuery{Family: "instance", IP: "not-an-ip"})
	bad(SearchQuery{Family: "instance", IP: "fe80::1%eth0"})
	c = ok(SearchQuery{Family: "subnet", CIDR: "10.1.0.0/16"})
	require.Equal(t, query.MatchCIDR, c.Match)
	c = ok(SearchQuery{Family: "subnet", CIDR: "::ffff:10.1.0.0/112"})
	require.Equal(t, "10.1.0.0/16", c.CIDR)
	bad(SearchQuery{Family: "subnet", CIDR: "::ffff:10.1.0.1/112"})
	bad(SearchQuery{Family: "subnet", CIDR: "10.1.0.1/16"})
	bad(SearchQuery{Family: "subnet", CIDR: "10.1.0.1"})

	// Family, paging and filters.
	bad(SearchQuery{Q: "a"})
	bad(SearchQuery{Family: "network", Q: "a"})
	bad(SearchQuery{Family: "instance", Q: "a", Size: 51})
	bad(SearchQuery{Family: "instance", Q: "a", Size: -1})
	bad(SearchQuery{Family: "instance", Q: "a", Page: -1})
	c = ok(SearchQuery{Family: "instance", Q: "a", Size: 50, Page: 3})
	require.Equal(t, 50, c.Filter.Size)
	require.Equal(t, 3, c.Filter.Page)
	bad(SearchQuery{Family: "instance", Q: "a", Provider: "azure"})
	bad(SearchQuery{Family: "instance", Q: "a", TagOp: "exists"})
	bad(SearchQuery{Family: "instance", Q: "a", TagKey: "k", TagOp: "bogus"})
	bad(SearchQuery{Family: "instance", Q: strings.Repeat("a", 129)})
	c = ok(SearchQuery{Family: "vpc", Q: "a", Provider: " gcp ", AccountID: 4, ProjectID: " p ", Region: " us-east1 "})
	require.Equal(t, query.Filter{Provider: "gcp", AccountID: 4, ProjectID: "p", Region: "us-east1", Page: 1, Size: 10}, c.Filter)
}

type fakeRepo struct {
	calls int
	got   query.SearchCriteria
	rows  []query.SearchRow
	err   error
}

func (f *fakeRepo) Search(_ context.Context, _ scope.Grants, c query.SearchCriteria) ([]query.SearchRow, int64, error) {
	f.calls++
	f.got = c
	return f.rows, int64(len(f.rows)), f.err
}

func TestServiceSearch(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(repo)
	out, err := svc.Search(context.Background(), scope.System(), SearchQuery{Family: "instance", Q: "env=prod"})
	require.NoError(t, err)
	require.Equal(t, query.MatchTagPair, out.Match)
	require.NotNil(t, out.Items)
	require.Zero(t, out.Total)
	require.Equal(t, 1, repo.calls)

	// Validation never reaches the repository.
	_, err = svc.Search(context.Background(), scope.System(), SearchQuery{Family: "instance"})
	requireValidation(t, err)
	require.Equal(t, 1, repo.calls)

	repo.err = errors.New("boom")
	_, err = svc.Search(context.Background(), scope.System(), SearchQuery{Family: "instance", Q: "a"})
	be, ok := apperr.AsBiz(err)
	require.True(t, ok)
	require.Equal(t, apperr.CodeDBError, be.Code)
	require.NotContains(t, be.Message, "boom")
}
